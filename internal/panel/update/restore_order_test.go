//go:build !js

package update_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"filippo.io/age"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/backup"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The order check of the restore from a backup: the real backup service, updater and root helper on real directories and a
// real database, with systemd, GitHub and the clock played by the test. It tries every order of restoreOrderDepth events
// after each start, looks at the rules after every event, and then lets the host come up and the time pass: the panel must
// run, say truly how the restore ended, and take the next one. A state seen before is not expanded again.
// MISTGATE_ORDER_DEPTH goes deeper than the usual run.
//
// A tree of the panel's data is a directory with two files: "tree" names where it came from, "used" lists what the panel
// wrote while it ran on it. The database is one for all of them; "result"
// carries the one setting that must follow the tree, and "ends" the ends of restores in its log.

func restoreOrderDepth(t *testing.T) int {
	v := os.Getenv("MISTGATE_ORDER_DEPTH")
	if v == "" {
		return 2
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		t.Fatalf("MISTGATE_ORDER_DEPTH=%q", v)
	}
	return n
}

// What the search found and is not fixed yet. An order that ends in one of these alone is not a failure; a run without one of
// them is: its line then goes from here.
var restoreFlaws = map[string]string{
	flawNoData: "without an exchange of directories the restore was cut between its two renames: the panel cannot start",
}

const (
	flawNoData = "no data"

	restoreResultSetting = "backup.restore_result"
	orderPanelName       = "Northstar"
)

// restoreBase is what the orders of a test share.
type restoreBase struct {
	st         *store.Store
	vault      *vault.Vault
	key        []byte
	release    update.OrderRelease
	noExchange bool
	cuts       map[string]bool // the places where a helper did die
}

type restoreWorld struct {
	t    *testing.T
	b    *restoreBase
	root string
	host update.OrderHost

	upd     *update.Service // of the running panel; nil while it is down
	bkp     *backup.Service
	stop    context.CancelFunc
	stopped chan struct{}

	queued   atomic.Bool // systemd was asked for the helper and has not run it yet
	gone     atomic.Bool // the world is over: the watchers of its helpers may end
	asked    int         // restores the owner confirmed
	from     []string    // the tree the panel ran on when it accepted each of them
	marks    []string
	attempts atomic.Int64 // scheduled backups that began
	working  atomic.Bool  // the helper runs now, whatever its lock says
	mu       sync.Mutex   // of broken: a backup of the panel's own goroutine may break a rule
	broken   []string
	flaws    map[string]bool

	endsBefore int      // ends of restores in the database's log when the panel started
	endsOfTree []string // and in the log of the tree it started on
}

func (w *restoreWorld) bad(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.broken = append(w.broken, fmt.Sprintf(format, args...))
}

func (w *restoreWorld) must(err error) {
	if err != nil {
		w.t.Helper()
		w.t.Fatal(err)
	}
}

func (w *restoreWorld) data(name ...string) string {
	return filepath.Join(append([]string{w.host.DataDir}, name...)...)
}

func restoreFile(n int) string { return fmt.Sprintf("backup-%d.tar.gz.age", n) }
func restoreTree(n int) string { return fmt.Sprintf("backup %d", n) }

func newRestoreBase(t *testing.T, noExchange bool, cuts map[string]bool) *restoreBase {
	dir := t.TempDir()
	st, err := store.Open(t.Context(), filepath.Join(dir, "mistgate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	key, err := vault.LoadKey(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(t.Context(), `PRAGMA synchronous = OFF`); err != nil { // nothing here outlives the test
		t.Fatal(err)
	}
	if err := st.SavePanelBackupSettings(t.Context(), store.PanelBackupSettings{AccountID: strings.Repeat("a", 32), Jurisdiction: "default",
		Bucket: "bucket", AccessKeyID: "key", SecretAccessKey: []byte("sealed"), AgeRecipient: identity.Recipient().String(),
		Enabled: true, IntervalHours: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	return &restoreBase{st: st, vault: v, key: key, release: update.NewOrderRelease(t), noExchange: noExchange, cuts: cuts}
}

func newRestoreWorld(t *testing.T, b *restoreBase) *restoreWorld {
	root, err := os.MkdirTemp(t.TempDir(), "w")
	if err != nil {
		t.Fatal(err)
	}
	w := &restoreWorld{t: t, b: b, root: root, flaws: map[string]bool{}}
	w.host = update.OrderHost{DataDir: filepath.Join(root, "data"), Executable: filepath.Join(root, "mistgate"), Release: b.release, Runner: w.run}
	w.must(os.Mkdir(w.host.DataDir, 0o700))
	w.must(os.WriteFile(w.data("tree"), []byte("before"), 0o600))
	w.must(os.WriteFile(w.host.Executable, []byte("previous"), 0o755))
	w.must(w.start())
	w.use()
	return w
}

func (w *restoreWorld) close() {
	w.gone.Store(true)
	w.kill()
	time.Sleep(10 * time.Second) // the watchers look every 5
	w.must(os.RemoveAll(w.root))
}

// run is the systemd the panel talks to.
func (w *restoreWorld) run(_ context.Context, name string, args ...string) ([]byte, error) {
	switch {
	case name == "systemd-run":
		w.queued.Store(true)
		return nil, nil
	case w.queued.Load() && !w.gone.Load():
		return []byte("LoadState=loaded\nActiveState=inactive\nInactiveExitTimestampMonotonic=0\n"), nil
	}
	return []byte("LoadState=not-found\nActiveState=inactive\nInactiveExitTimestampMonotonic=0\n"), nil // a transient unit is gone when it ends
}

// poke is a private field of the backup service: a restore is prepared here without an archive, and its storage is not there.
func poke(ptr any, path ...string) reflect.Value {
	v := reflect.ValueOf(ptr).Elem()
	for _, name := range path {
		v = v.FieldByName(name)
	}
	return reflect.NewAt(v.Type(), v.Addr().UnsafePointer()).Elem()
}

var errNoDataDir = errors.New("the unit failed: no data directory")

// start is systemd starting the panel: without its data directory the unit cannot (ReadWritePaths).
func (w *restoreWorld) start() error {
	if w.upd != nil {
		return nil
	}
	if info, err := os.Lstat(w.host.DataDir); err != nil || !info.IsDir() {
		return errNoDataDir
	}
	ctx := context.Background()
	result, err := os.ReadFile(w.data("result"))
	if err == nil {
		w.must(w.b.st.SetSettings(ctx, map[string]string{restoreResultSetting: string(result)}))
	} else if _, err := w.b.st.W.ExecContext(ctx, `DELETE FROM setting WHERE k = ?`, restoreResultSetting); err != nil {
		w.t.Fatal(err)
	}
	w.clocks()
	ends, _ := os.ReadFile(w.data("ends"))
	w.endsBefore, w.endsOfTree = 0, nil
	w.endsBefore = len(w.ends())
	w.endsOfTree = strings.Fields(string(ends))
	if w.upd, err = update.NewOrderPanel(w.b.st, w.host); err != nil {
		w.t.Fatal(err)
	}
	upd := w.upd
	w.bkp, err = backup.New(backup.Config{Store: w.b.st, Vault: w.b.vault, DataDir: w.host.DataDir, MasterKey: w.b.key,
		StepUp: func(context.Context) error { return nil }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		RestorePanelData: func(ctx context.Context, r backup.RestoreRequest, beforeStart func() error) error {
			return upd.StartPanelRestore(ctx, update.PanelRestoreRequest{StageDir: r.StageDir, Source: r.Source, FileName: r.FileName,
				MadeByVersion: r.MadeByVersion, RequestedUnix: r.RequestedUnix}, beforeStart)
		},
		DeleteKeptData: upd.DeleteKeptData, RestoreHelperRunning: upd.PanelUpdateRunning})
	w.must(err)
	factory := poke(w.bkp, "r2Factory")
	factory.Set(reflect.MakeFunc(factory.Type(), func([]reflect.Value) []reflect.Value {
		w.attempts.Add(1)
		if w.busy() || w.working.Load() {
			w.bad("a scheduled backup began while the helper is at work")
		}
		return []reflect.Value{reflect.Zero(factory.Type().Out(0)), reflect.ValueOf(errors.New("no storage in this test"))}
	}))
	run, cancel := context.WithCancel(ctx)
	w.stop, w.stopped = cancel, make(chan struct{})
	go func(b *backup.Service, done chan struct{}) { b.Run(run); close(done) }(w.bkp, w.stopped)
	synctest.Wait()
	return nil
}

func (w *restoreWorld) kill() {
	if w.upd == nil {
		return
	}
	w.stop()
	<-w.stopped
	if result, err := w.b.st.Setting(context.Background(), restoreResultSetting); err == nil {
		w.must(os.WriteFile(w.data("result"), []byte(result), 0o600))
	}
	w.must(os.WriteFile(w.data("ends"), []byte(strings.Join(w.ends(), " ")), 0o600))
	w.upd, w.bkp = nil, nil
}

// use is the panel writing to the data it runs on.
func (w *restoreWorld) use() {
	if w.upd == nil {
		return
	}
	mark := fmt.Sprintf("work %d\n", len(w.marks)+1)
	f, err := os.OpenFile(w.data("used"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	w.must(err)
	_, err = f.WriteString(mark)
	w.must(errors.Join(err, f.Close()))
	w.marks = append(w.marks, mark)
}

// clocks gives what was just written the time of the test's clock: the disk knows only the real one.
func (w *restoreWorld) clocks() {
	entries, err := os.ReadDir(w.host.DataDir)
	if err != nil {
		return
	}
	paths := []string{update.OrderLockPath(w.host.DataDir)}
	for _, e := range entries {
		paths = append(paths, w.data(e.Name()))
	}
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.ModTime().Before(restoreOrderStart) {
			w.must(os.Chtimes(path, time.Now(), time.Now()))
		}
	}
}

func (w *restoreWorld) client() adminv1connect.BackupServiceClient {
	_, h := w.bkp.Handler()
	return adminv1connect.NewBackupServiceClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r.WithContext(auth.WithAdmin(r.Context(), store.Admin{ID: "owner", Role: store.RoleOwner})))
		return rec.Result(), nil
	})}, "http://panel.test")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const quarter = 15 * time.Minute // a helper silent for so long is dead

func written(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && time.Since(info.ModTime()) < quarter
}

// locked: a helper is at work, or died less than a quarter of an hour ago. The test reads the lock itself: the panel's own
// reading is what it checks.
func (w *restoreWorld) locked() bool {
	path := update.OrderLockPath(w.host.DataDir)
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var lock struct {
		Heartbeat int64 `json:"heartbeat_unix"`
	}
	if json.Unmarshal(b, &lock) != nil {
		return written(path)
	}
	return time.Since(time.Unix(lock.Heartbeat, 0)) < quarter
}

// busy: the helper is asked for, or its lock holds.
func (w *restoreWorld) busy() bool {
	return w.queued.Load() && (written(w.data("panel-restore.request")) || written(w.data("panel-update.request"))) || w.locked()
}

// confirm is the owner restoring the next backup: it is prepared, and the panel's name typed.
func (w *restoreWorld) confirm() error {
	n, busy := w.asked+1, w.busy() || w.working.Load()
	name := update.PanelRestoreStagePrefix + fmt.Sprintf("%032x", n)
	w.must(os.Mkdir(w.data(name), 0o700))
	w.must(os.WriteFile(w.data(name, "tree"), []byte(restoreTree(n)), 0o600))
	w.clocks()
	prepared := poke(w.bkp, "restore", "restores")
	record := reflect.New(prepared.Type().Elem())
	poke(record.Interface(), "stageDir").SetString(w.data(name))
	poke(record.Interface(), "request").Set(reflect.ValueOf(update.PanelRestoreRequest{StageDir: name, Source: "upload", FileName: restoreFile(n), MadeByVersion: "v1.2.3"}))
	poke(record.Interface(), "summary").Set(reflect.ValueOf(&adminv1.RestoreSummary{PanelName: orderPanelName}))
	poke(record.Interface(), "expires").Set(reflect.ValueOf(time.Now().Add(30 * time.Minute)))
	prepared.SetMapIndex(reflect.ValueOf(name), record.Elem())
	_, err := w.client().ConfirmRestore(context.Background(), connect.NewRequest(&adminv1.ConfirmRestoreRequest{RestoreId: name, TypedPanelName: orderPanelName}))
	if err != nil {
		_ = os.RemoveAll(w.data(name))
		return err
	}
	w.asked, w.from = n, append(w.from, w.live())
	if busy {
		w.bad("a restore was accepted while the helper is at work")
	}
	return nil
}

func (w *restoreWorld) install() {
	busy := w.busy() || w.working.Load()
	if err := w.upd.OrderInstall(context.Background(), w.b.release); err == nil && busy {
		w.bad("an update was accepted while the helper is at work")
	}
}

const (
	panelComesUp = iota
	panelDoesNot // the first start of this run does not hold
	panelIsSlow  // to stop
)

// helper is the root helper run once. cut is a journal phase, or "after systemctl …".
func (w *restoreWorld) helper(health int, cut string) {
	w.queued.Store(false)
	wasBusy := w.locked()
	before := w.disk()
	installed, _ := os.ReadFile(w.host.Executable)
	sick, boots := false, false
	// systemd does not wait for the panel to boot: the helper has gone on, or ended, by then, unless it stays to watch it
	boot := func() {
		if boots {
			boots = false
			w.must(w.start())
		}
	}
	systemctl := func(args ...string) (string, error) {
		switch args[0] {
		case "stop":
			if health == panelIsSlow {
				time.Sleep(quarter + time.Minute) // longer than a silent lock holds: only its heartbeat says that the helper is at work
				synctest.Wait()                   // the panel's own pass of this very minute goes first
				if w.upd != nil {
					_ = w.confirm() // both say themselves when they are accepted
					w.install()
				}
			}
			boots = false
			w.kill()
		case "start":
			if health == panelDoesNot {
				sick, health = true, panelComesUp
			} else {
				sick = false
			}
			if info, err := os.Lstat(w.host.DataDir); err != nil || !info.IsDir() {
				return "", errNoDataDir
			}
			boots = true
		case "is-active":
			boot()
			if w.upd == nil || sick {
				return "", errors.New("inactive")
			}
		case "show":
			return "0", nil
		}
		if cut == "after systemctl "+args[0] {
			panic(update.OrderCut{})
		}
		return "", nil
	}
	w.working.Store(true)
	died, err := update.OrderHelper(w.host, systemctl, cut, w.b.noExchange)
	w.working.Store(false)
	boot()
	if died {
		w.b.cuts[cut] = true
	}
	if after, _ := os.ReadFile(w.host.Executable); !bytes.Equal(after, installed) {
		w.host.Updated = true
	}
	if wasBusy && (err == nil || w.disk() != before) {
		w.bad("the helper ran beside another one (%v)", err)
	}
}

func (w *restoreWorld) has(name string) bool {
	_, err := os.Lstat(w.data(name))
	return err == nil
}

func (w *restoreWorld) restart() {
	w.queued.Store(false) // systemd forgets a job that was waiting
	w.kill()
	_ = w.start()
}

type restoreEvent struct {
	name string
	can  func(w *restoreWorld) bool
	do   func(w *restoreWorld)
}

const helperRuns = "the helper runs"

var (
	restoreCuts = []string{update.OrderCutInLock, "after systemctl stop", "prepared", "stage-moved", "exchange-intent", update.OrderCutInExchange,
		"old-kept", "swapped", "kept", "after systemctl start", "health", "committed"}
	rollbackCuts = []string{"rolling-back", "rolled-back"}
)

func restoreEvents() []restoreEvent {
	up := func(w *restoreWorld) bool { return w.upd != nil }
	queued := func(w *restoreWorld) bool { return w.queued.Load() }
	evs := []restoreEvent{
		{"the owner confirms a restore", up, func(w *restoreWorld) { _ = w.confirm() }},
		{"the owner updates the panel", func(w *restoreWorld) bool { return up(w) && !w.host.Updated }, (*restoreWorld).install},
		{helperRuns, queued, func(w *restoreWorld) { w.helper(panelComesUp, "") }},
		{"the helper runs and the new panel does not come up", queued, func(w *restoreWorld) { w.helper(panelDoesNot, "") }},
		{"the helper runs for a quarter of an hour", queued, func(w *restoreWorld) { w.helper(panelIsSlow, "") }},
		{"the helper is started again", func(w *restoreWorld) bool {
			return !w.queued.Load() && (w.has("panel-restore.request") || w.has("panel-update.request"))
		}, func(w *restoreWorld) { w.helper(panelComesUp, "") }},
		{"the host restarts", func(*restoreWorld) bool { return true }, (*restoreWorld).restart},
		{"5 minutes pass", func(*restoreWorld) bool { return true }, func(*restoreWorld) { time.Sleep(5 * time.Minute) }},
		{"20 minutes pass", func(*restoreWorld) bool { return true }, func(*restoreWorld) { time.Sleep(20 * time.Minute) }},
	}
	for _, cut := range restoreCuts {
		evs = append(evs, restoreEvent{"the helper dies at: " + cut, queued, func(w *restoreWorld) { w.helper(panelComesUp, cut) }})
	}
	for _, cut := range rollbackCuts {
		evs = append(evs, restoreEvent{"the new panel does not come up and the helper dies at: " + cut, queued, func(w *restoreWorld) { w.helper(panelDoesNot, cut) }})
	}
	return evs
}

func (w *restoreWorld) play(ev restoreEvent) {
	before := w.beside()
	ev.do(w)
	synctest.Wait()
	if after := w.beside(); !strings.Contains(ev.name, "the helper ") && after != before {
		w.bad("the panel changed what lies beside its data directory, where only root can write: %s, then %s", before, after)
	}
	w.clocks()
	w.use()
	w.check()
}

func (w *restoreWorld) beside() string {
	entries, err := os.ReadDir(w.root)
	w.must(err)
	var out []string
	for _, e := range entries {
		size := int64(0)
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			size = info.Size()
		}
		out = append(out, fmt.Sprintf("%s %d", e.Name(), size))
	}
	return strings.Join(out, ", ")
}

func (w *restoreWorld) live() string {
	b, _ := os.ReadFile(w.data("tree"))
	return string(b)
}

// trees are the directories that hold panel data, beside the data directory and staged in it.
func (w *restoreWorld) trees() (dirs []string) {
	for _, pattern := range []string{"*", filepath.Join("*", update.PanelRestoreStagePrefix+"*")} {
		found, err := filepath.Glob(filepath.Join(w.root, pattern, "tree"))
		w.must(err)
		for _, f := range found {
			dirs = append(dirs, filepath.Dir(f))
		}
	}
	return dirs
}

func (w *restoreWorld) result() *adminv1.GetRestoreResultResponse {
	r, err := w.client().GetRestoreResult(context.Background(), connect.NewRequest(&adminv1.GetRestoreResultRequest{}))
	w.must(err)
	return r.Msg
}

func (w *restoreWorld) check() {
	var written strings.Builder
	for _, dir := range w.trees() {
		b, _ := os.ReadFile(filepath.Join(dir, "used"))
		written.Write(b)
	}
	for _, mark := range w.marks {
		if !strings.Contains(written.String(), mark) {
			w.bad("what the panel wrote is gone: %s", strings.TrimSpace(mark))
			break
		}
	}
	if w.upd == nil {
		return
	}
	told := map[int]bool{}
	for _, end := range w.ends() {
		n := 1
		for n <= w.asked && !strings.HasSuffix(end, ":"+restoreFile(n)) {
			n++
		}
		if n > w.asked || told[n] {
			w.bad("of %d restores the log tells these ends: %s", w.asked, strings.Join(w.ends(), ", "))
			break
		}
		told[n] = true
		// the log is the tree's own: a restore that ended well is told in what it restored, a failed one in what it left alone
		want, tree := "backup.restored:", restoreTree(n)
		if w.live() != tree {
			want, tree = "backup.restore_failed:", w.from[n-1]
		}
		if !strings.HasPrefix(end, want) || w.live() != tree {
			w.bad("the log tells %s, and the panel runs on %q", end, w.live())
		}
	}
	if w.live() == "" {
		w.bad("the panel runs on a directory that is not its data")
	}
	for n := 1; n <= w.asked; n++ {
		switch r := w.result(); {
		case r.FileName != restoreFile(n):
		case r.Outcome == "failed" && w.live() != w.from[n-1]:
			w.bad("the panel says the restore of backup %d failed, and runs on %q, not on %q as before it", n, w.live(), w.from[n-1])
		case r.Outcome == "restored" && w.live() != restoreTree(n):
			w.bad("the panel says backup %d is restored, and runs on %q", n, w.live())
		}
	}
}

// ends are the ends of restores by the log of the data the panel runs on: the action and the backup's file.
func (w *restoreWorld) ends() (files []string) {
	rows, err := w.b.st.R.QueryContext(context.Background(), `SELECT action || ':' || json_extract(params, '$.file_name') FROM audit
		WHERE action IN ('backup.restored', 'backup.restore_failed') ORDER BY id LIMIT -1 OFFSET ?`, w.endsBefore)
	w.must(err)
	defer rows.Close()
	files = slices.Clone(w.endsOfTree)
	for rows.Next() {
		var file string
		w.must(rows.Scan(&file))
		files = append(files, file)
	}
	w.must(rows.Err())
	return files
}

// settle lets the host come up and an hour pass, and wants a panel that works and takes the next restore.
func (w *restoreWorld) settle() {
	pass := func(name string, do func(*restoreWorld)) {
		if len(w.broken) == 0 {
			w.play(restoreEvent{name: name, do: do})
		}
	}
	if w.queued.Load() {
		pass(helperRuns, func(w *restoreWorld) { w.helper(panelComesUp, "") })
	}
	if w.upd == nil {
		pass("the host restarts", (*restoreWorld).restart)
	}
	attempts := w.attempts.Load()
	pass("an hour passes", func(*restoreWorld) { time.Sleep(61 * time.Minute) })
	if len(w.broken) > 0 {
		return
	}
	phase := update.OrderJournalPhase(w.host.DataDir)
	if w.upd == nil {
		if w.b.noExchange && phase == "old-kept" {
			w.flaws[flawNoData] = true
		} else {
			w.bad("the panel does not start: there is no data directory")
		}
		return
	}
	if r := w.result(); w.asked > 0 && (r.FileName != restoreFile(w.asked) || r.Outcome != "restored" && r.Outcome != "failed") {
		w.bad("an hour later the panel has not said how the restore of backup %d ended, only %q about %q", w.asked, r.Outcome, r.FileName)
	}
	if w.asked > 0 && !strings.HasSuffix(strings.Join(w.ends(), " "), ":"+restoreFile(w.asked)) {
		w.bad("the log does not tell how the restore of backup %d ended", w.asked)
	}
	if w.attempts.Load() == attempts {
		w.bad("the scheduled backup did not run in an hour")
	}
	if err := w.confirm(); err != nil {
		w.bad("the next restore is refused: %v", err)
	}
	pass(helperRuns, func(w *restoreWorld) { w.helper(panelComesUp, "") })
	pass("a minute passes", func(*restoreWorld) { time.Sleep(time.Minute) })
	if len(w.broken) > 0 {
		return
	}
	if r := w.result(); w.live() != restoreTree(w.asked) || r.Outcome != "restored" || r.FileName != restoreFile(w.asked) {
		w.bad("the next restore, of backup %d, ended with the panel on %q, saying %q about %s", w.asked, w.live(), r.Outcome, r.FileName)
	}
	if ends := w.ends(); len(ends) != 1 || ends[0] != "backup.restored:"+restoreFile(w.asked) { // the log of the tree that has just been restored
		w.bad("after the next restore the log tells these ends: %s", strings.Join(ends, ", "))
	}
	if phase := update.OrderJournalPhase(w.host.DataDir); phase != "" {
		w.bad("the journal stayed at %s", phase)
	}
	if _, err := os.Lstat(update.OrderLockPath(w.host.DataDir)); err == nil {
		w.bad("the helper's lock stayed")
	}
	if left, _ := filepath.Glob(w.host.DataDir + ".restore-stage-*"); len(left) > 0 {
		w.bad("a staged copy stayed beside the data")
	}
}

// disk is what lies beside the data directory and in it, without times.
func (w *restoreWorld) disk() string {
	var out []string
	for _, dir := range w.trees() {
		tree, _ := os.ReadFile(filepath.Join(dir, "tree"))
		used, _ := os.Stat(filepath.Join(dir, "used"))
		marker, _ := filepath.Glob(filepath.Join(dir, ".mistgate-restore-marker-*"))
		name, _, dated := strings.Cut(filepath.Base(dir), "before-restore-")
		if dated {
			name += "kept"
		}
		out = append(out, fmt.Sprintf("%s=%s used %v marked %v", name, tree, used != nil, len(marker) > 0))
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// state is what the next events depend on.
func (w *restoreWorld) state() string {
	var b strings.Builder
	now := time.Now()
	lock, active, exists, err := update.ReadPanelOperationState(w.host.DataDir, now)
	fmt.Fprintf(&b, "%s\nup %v queued %v updated %v journal %q lock %v %v %v %s", w.disk(), w.upd != nil, w.queued.Load(), w.host.Updated,
		update.OrderJournalPhase(w.host.DataDir), active, exists, err != nil, lock.Kind)
	if exists {
		fmt.Fprintf(&b, " %s", now.Sub(time.Unix(lock.HeartbeatUnix, 0)))
	}
	for _, name := range []string{"panel-restore.request", "panel-update.request", update.PanelRestoreResultFileName} {
		if info, err := os.Lstat(w.data(name)); err == nil {
			fmt.Fprintf(&b, " %s %s", name, now.Sub(info.ModTime()).Round(time.Minute))
		}
	}
	if w.upd == nil {
		result, _ := os.ReadFile(w.data("result"))
		ends, _ := os.ReadFile(w.data("ends"))
		fmt.Fprintf(&b, " will say %s log %s", regexp.MustCompile(`_unix":\d+`).ReplaceAll(result, nil), ends)
	} else {
		r := w.result()
		mu := poke(w.bkp, "restore", "mu").Addr().Interface().(*sync.Mutex)
		mu.Lock()
		fmt.Fprintf(&b, " says %s %s, running %v pending %v active %d", r.Outcome, r.FileName, w.upd.PanelUpdateRunning(),
			poke(w.bkp, "restore", "pendingRestore").Interface().(update.PanelRestoreRequest).StageDir, poke(w.bkp, "restore", "activeStages").Len())
		mu.Unlock()
		fmt.Fprintf(&b, " log %s", strings.Join(w.ends(), " "))
	}
	return b.String()
}

// The clock of an order begins far from the disk's own, so that clocks can tell the two apart, and
// before 2038: XFS may not keep a later time.
var restoreOrderStart = time.Date(2037, 1, 1, 0, 0, 0, 0, time.UTC)

type restoreStart struct {
	name  string
	evs   []string
	swaps bool // what follows depends on how the directories are exchanged
}

func TestRestoreInEveryOrder(t *testing.T) {
	const confirm, dies, restarts, pass = "the owner confirms a restore", "the helper dies at: ", "the host restarts", "20 minutes pass"
	starts := []restoreStart{
		{"nothing yet", nil, false},
		{"confirmed", []string{confirm}, true},
		{"just cut", []string{confirm, dies + "swapped", restarts}, false},
		{"cut before the swap", []string{confirm, dies + "prepared", restarts, pass}, false},
		{"cut after the swap", []string{confirm, dies + "kept", restarts, pass}, true},
	}
	played, all, flaws, cuts := 0, 0, map[string]int{}, map[string]bool{}
	for _, noExchange := range []bool{false, true} {
		for _, start := range starts {
			if noExchange && !start.swaps {
				continue
			}
			name := start.name
			if noExchange {
				name += ", no exchange of directories"
			}
			all++
			t.Run(name, func(t *testing.T) {
				played++
				synctest.Test(t, func(t *testing.T) {
					time.Sleep(time.Until(restoreOrderStart))
					searchRestoreOrders(t, newRestoreBase(t, noExchange, cuts), start.evs, restoreOrderDepth(t), flaws)
				})
			})
		}
	}
	for _, cut := range append(slices.Clone(restoreCuts), rollbackCuts...) {
		if !cuts[cut] && played == all {
			t.Errorf("no helper died at %q: the place is gone, or has another name", cut)
		}
	}
	for flaw, what := range restoreFlaws {
		t.Logf("known, in %d orders: %s", flaws[flaw], what)
		if flaws[flaw] == 0 && played == all {
			t.Errorf("no order ends so any more: take %q off the list", flaw)
		}
	}
}

func searchRestoreOrders(t *testing.T, base *restoreBase, start []string, depth int, flaws map[string]int) {
	evs, tried, failures := restoreEvents(), 0, 0
	seen := map[string]bool{}
	type found struct{ path, next []restoreEvent }
	// try plays the start and the path. It returns the events possible after them, nothing when the state was seen before.
	try := func(path []restoreEvent) []found {
		tried++
		w := newRestoreWorld(t, base)
		defer w.close()
		var names []string
		play := func(ev restoreEvent) {
			names = append(names, ev.name)
			w.play(ev)
		}
		for _, name := range start {
			i := slices.IndexFunc(evs, func(e restoreEvent) bool { return e.name == name })
			if i < 0 || !evs[i].can(w) {
				t.Fatalf("the start cannot do %q", name)
			}
			if play(evs[i]); len(w.broken) > 0 {
				break
			}
		}
		for _, ev := range path {
			if len(w.broken) == 0 {
				play(ev)
			}
		}
		var f found
		if len(w.broken) == 0 {
			state := w.state()
			if seen[state] {
				return nil
			}
			seen[state] = true
			f.path = path
			for _, ev := range evs {
				if ev.can(w) {
					f.next = append(f.next, ev)
				}
			}
			w.settle()
		}
		for flaw := range w.flaws {
			flaws[flaw]++
		}
		if len(w.broken) > 0 {
			t.Errorf("%s\n  %s", strings.Join(w.broken, "; "), strings.Join(names, "\n  "))
			failures++
			return nil
		}
		return []found{f}
	}
	level := try(nil)
	for d := 1; d <= depth; d++ {
		var deeper []found
		for _, f := range level {
			for _, ev := range f.next {
				deeper = append(deeper, try(append(slices.Clone(f.path), ev))...)
				if failures >= 5 {
					return
				}
			}
		}
		level = deeper
		t.Logf("%d deep: %d orders tried, %d states", d, tried, len(seen))
	}
}
