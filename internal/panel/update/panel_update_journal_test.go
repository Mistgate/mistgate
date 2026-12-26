//go:build !js

package update

import (
	"context"
	"debug/elf"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type updateCut struct{}

// updateHost is a server with a panel under systemd: the binary decides how the panel behaves, a start of the new one migrates
// the data. It can lose its power after any step of the helper.
type updateHost struct {
	t                         *testing.T
	dataDir, target, database string
	digest                    string
	calls                     [][]string
	active                    bool
	broken                    bool // the new panel does not stay up
	flapping                  bool // it is up at any one look, and systemd restarts it all the time
	restarts                  int
	marks                     string // when the minute of a broken new panel ends: at its "start" or during its "stop"
	steps                     []string
	cutAt                     int    // the step after which the power goes, -1 = never
	disk                      string // what was on the disk at that moment: a dead helper runs none of its deferred clean-up
	journal                   bool
}

func newUpdateHost(t *testing.T, broken bool) *updateHost {
	t.Helper()
	h := &updateHost{t: t, active: true, broken: broken, cutAt: -1}
	h.dataDir, h.target, h.digest, h.database = stagedUpdate(t)
	if err := os.WriteFile(h.target, []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	// the copy of an earlier update, and what the panel said of itself before this one
	if err := errors.Join(os.WriteFile(panelUpdateBackupPath(h.dataDir), []byte("earlier copy"), 0o600), markPanelAlive(h.dataDir)); err != nil {
		t.Fatal(err)
	}
	window, step, boot := panelHealthWindow, panelUpdateStep, currentBootID
	panelHealthWindow = 0
	t.Cleanup(func() { panelHealthWindow, panelUpdateStep, currentBootID = window, step, boot })
	currentBootID = func() string { return "boot-1" }
	panelUpdateStep = func(name string) {
		h.steps = append(h.steps, name)
		if _, err := os.Stat(h.target); err != nil {
			t.Errorf("after %q there is no panel binary: %v", name, err)
		}
		if got, _ := os.ReadFile(panelUpdateBackupPath(h.dataDir)); name == "backup written" && string(got) != "earlier copy" {
			t.Error("the earlier copy of the data is gone before the new one is complete")
		}
		if len(h.steps)-1 == h.cutAt {
			_, err := os.Stat(panelUpdateJournalPath(h.dataDir))
			h.journal = err == nil
			h.disk = t.TempDir()
			if err := os.CopyFS(h.disk, os.DirFS(filepath.Dir(h.dataDir))); err != nil {
				t.Fatal(err)
			}
			panic(updateCut{})
		}
	}
	return h
}

func (h *updateHost) isNew() bool { return verifyFileSHA256(h.target, h.digest) == nil }

func (h *updateHost) systemctl(args ...string) (string, error) {
	h.calls = append(h.calls, args)
	if h.marks == args[0] && h.isNew() {
		if err := markPanelAlive(h.dataDir); err != nil {
			h.t.Fatal(err)
		}
	}
	switch args[0] {
	case "stop":
		h.active = false
	case "start":
		h.active = true
		if h.isNew() {
			if err := os.WriteFile(h.database, []byte("new database"), 0o600); err != nil {
				h.t.Fatal(err)
			}
			h.active = !h.broken
		} else if h.data() != "old database" {
			h.t.Error("the previous panel was started on the data of the new one")
		}
	case "is-active":
		if !h.active {
			return "", errors.New("inactive")
		}
	case "show":
		if args[1] == "--property=ActiveState" {
			if h.active {
				return "active", nil
			}
			return "inactive", nil
		}
		if h.flapping && h.isNew() {
			h.restarts++
		}
		return strconv.Itoa(h.restarts), nil
	}
	return "", nil
}

func (h *updateHost) data() string {
	got, err := os.ReadFile(h.database)
	if err != nil {
		h.t.Errorf("data: %v", err)
	}
	return string(got)
}

// run reports whether the power went during f.
func (h *updateHost) run(f func() error) (cut bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(updateCut); !ok {
				panic(r)
			}
			cut = true
			root := filepath.Dir(h.dataDir)
			entries, err := os.ReadDir(root)
			if err != nil {
				h.t.Fatal(err)
			}
			for _, e := range entries {
				if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
					h.t.Fatal(err)
				}
			}
			if err := os.CopyFS(root, os.DirFS(h.disk)); err != nil {
				h.t.Fatal(err)
			}
		}
	}()
	return false, f()
}

func (h *updateHost) update() (bool, error) {
	return h.run(func() error {
		return applyPanelUpdate(h.dataDir, h.target, "mistgate.service", h.digest, "amd64", h.systemctl)
	})
}

// boot is the server coming up: the recovery unit with its condition, then the panel.
func (h *updateHost) boot(id string) (bool, error) {
	currentBootID = func() string { return id }
	h.active = false
	if _, err := os.Stat(panelUpdateJournalPath(h.dataDir)); err == nil {
		cut, err := h.run(func() error { return recoverPanelUpdate(h.dataDir, "mistgate.service", h.systemctl) })
		if cut || err != nil {
			return cut, err
		}
	}
	_, err := h.systemctl("start", "mistgate.service")
	return false, err
}

func (h *updateHost) wantSettled(wantNew bool, when string) {
	h.t.Helper()
	data := map[bool]string{true: "new database", false: "old database"}[wantNew]
	if h.isNew() != wantNew || h.data() != data || !h.active {
		h.t.Errorf("%s: new binary %v, data %q, panel up %v; want new %v", when, h.isNew(), h.data(), h.active, wantNew)
	}
	entries, err := os.ReadDir(filepath.Dir(h.dataDir))
	if err != nil {
		h.t.Fatal(err)
	}
	allowed := map[string]bool{"data": true, "mistgate": true, "mistgate.prev": true, "mistgate.failed": true, panelUpdateRecoverUnit: true, "data.panel-update-backup.tar.gz": true}
	for _, e := range entries {
		if !allowed[e.Name()] {
			h.t.Errorf("%s: %s is left behind", when, e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(h.dataDir, "panel-update.new")); err == nil && len(h.calls) > 1 {
		h.t.Errorf("%s: the staged binary is left behind", when)
	}
}

// The power goes after every step of an update, of one whose new panel is broken too, and then once more after every step of
// the recovery. Each time the server ends with the previous panel on its data or with the new one on its own.
func TestPanelUpdateCutAtEveryStep(t *testing.T) {
	for _, exchange := range []bool{true, false} {
		for _, broken := range []bool{false, true} {
			prepare := func(t *testing.T) *updateHost {
				h := newUpdateHost(t, broken)
				if !exchange {
					previous := restoreRenameExchange
					restoreRenameExchange = unsupportedExchange
					t.Cleanup(func() { restoreRenameExchange = previous })
				}
				return h
			}
			whole := prepare(t)
			if _, err := whole.update(); (err != nil) != broken {
				t.Fatalf("broken %v: update = %v", broken, err)
			}
			whole.wantSettled(!broken, "uncut")
			for cut, name := range whole.steps {
				again := -1 // first a recovery that is not cut, which counts its steps
				for total := 0; again < total; again++ {
					h := prepare(t)
					h.cutAt = cut
					if died, err := h.update(); !died {
						t.Fatalf("not cut after %q: %v", name, err)
					}
					if !h.journal { // the panel was not stopped yet: the next update clears what is there
						_, _ = os.Remove(panelUpdateNewBinary(h.target)), os.Remove(panelUpdateLink(h.target))
					}
					h.steps, h.cutAt = nil, again
					when := name
					died, err := h.boot("boot-2")
					if err != nil {
						t.Fatalf("cut after %q: recovery = %v", name, err)
					}
					if again < 0 {
						total = len(h.steps)
					} else {
						when += ", then after " + h.steps[again]
						if !died {
							t.Fatalf("%s: not cut", when)
						}
						h.steps, h.cutAt = nil, -1
						if _, err := h.boot("boot-3"); err != nil {
							t.Fatalf("%s: second recovery = %v", when, err)
						}
					}
					h.wantSettled(false, when)
				}
			}
		}
	}
}

// A new panel that has proved itself is not undone when only its helper died, however late the server is rebooted.
func TestInterruptedUpdateKeepsAPanelInUse(t *testing.T) {
	cutAfterStart := func(t *testing.T) *updateHost {
		h := newUpdateHost(t, false)
		for i := 0; ; i++ { // the last step: the new panel has passed the check, the journal is still there
			h.cutAt = i
			if died, err := h.update(); !died {
				t.Fatalf("never cut: %v", err)
			}
			if h.steps[len(h.steps)-1] == "new panel healthy" {
				h.cutAt, h.steps = -1, nil
				return h
			}
			h = newUpdateHost(t, false)
		}
	}
	t.Run("boot after a day of use", func(t *testing.T) {
		h := cutAfterStart(t)
		if err := markPanelAlive(h.dataDir); err != nil {
			t.Fatal(err)
		}
		if _, err := h.boot("boot-2"); err != nil {
			t.Fatal(err)
		}
		h.wantSettled(true, "boot")
	})
	t.Run("the panel asks the helper for something", func(t *testing.T) {
		h := cutAfterStart(t)
		calls := len(h.calls)
		if err := settlePanelUpdate(h.dataDir, "mistgate.service", true, h.systemctl); err != nil {
			t.Fatal(err)
		}
		if len(h.calls) != calls {
			t.Errorf("the running panel was touched: %v", h.calls[calls:])
		}
		h.wantSettled(true, "next helper")
	})
	t.Run("the unit is started by hand", func(t *testing.T) {
		h := cutAfterStart(t)
		if err := recoverPanelUpdate(h.dataDir, "mistgate.service", h.systemctl); err != nil {
			t.Fatal(err)
		}
		h.wantSettled(true, "by hand")
	})
}

// The helper was killed while the panel was down, and the server stayed up: the unit started by hand brings the panel back.
func TestRecoveryByHandStartsThePanel(t *testing.T) {
	for _, step := range []string{"data backed up", "binary replaced"} {
		h := newUpdateHost(t, false)
		h.cutAfter(step, h.update)
		if h.active {
			t.Fatal("the panel is not down")
		}
		if err := recoverPanelUpdate(h.dataDir, "mistgate.service", h.systemctl); err != nil {
			t.Fatal(err)
		}
		h.wantSettled(false, step)
	}
}

// Started by hand beside a new panel that is up at this moment and crashes every few seconds, the recovery is not fooled.
func TestRecoveryByHandWatchesThePanel(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAfter("binary replaced", h.update)
	h.flapping = true
	if _, err := h.systemctl("start"); err != nil {
		t.Fatal(err)
	}
	if err := recoverPanelUpdate(h.dataDir, "mistgate.service", h.systemctl); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(false, "a panel that restarts")
}

// The helper died before its backup was complete and the owner put the new version in place by hand: under the backup's name is
// the copy of an earlier update, and it must not replace the data.
func TestRecoveryNeverUsesAnEarlierBackup(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAfter("backup written", h.update)
	if err := placeBinary(filepath.Join(h.dataDir, "panel-update.new"), h.target); err != nil {
		t.Fatal(err)
	}
	if _, err := h.systemctl("start"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.boot("boot-2"); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(true, "by hand")
	if got, _ := os.ReadFile(panelUpdateBackupPath(h.dataDir)); string(got) != "earlier copy" {
		t.Errorf("the earlier copy is %q", got)
	}
}

// The same with nothing at the binary's place: the power went while the owner was putting a binary there.
func TestRecoveryWithoutABinaryKeepsTheData(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAfter("backup written", h.update)
	if err := os.Remove(h.target); err != nil {
		t.Fatal(err)
	}
	panelUpdateStep = func(string) {}                 // the host's own step expects a binary at all times
	if err := markPanelAlive(h.dataDir); err != nil { // of the panel before the update
		t.Fatal(err)
	}
	previous := h.target + ".prev"
	if err := os.WriteFile(previous, []byte("damaged"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := h.boot("boot-2")
	if _, statErr := os.Lstat(h.target); err == nil || !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("recovery with a damaged previous binary = %v; it must not be put in place (%v)", err, statErr)
	}
	if err := os.WriteFile(previous, []byte("previous"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.boot("boot-2"); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(false, "no binary")
	if got, _ := os.ReadFile(h.target); string(got) != "previous" {
		t.Errorf("the binary is %q, want the previous one", got)
	}
	if got, _ := os.ReadFile(panelUpdateBackupPath(h.dataDir)); string(got) != "earlier copy" {
		t.Errorf("the earlier copy is %q", got)
	}
}

// The helper died with a complete backup and the owner went on with a version of their own choice, one too old to leave a mark.
func TestRecoveryKeepsTheOwnersBinary(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAfter("data backed up", h.update)
	if err := errors.Join(os.WriteFile(h.target, []byte("another version"), 0o755), os.WriteFile(h.database, []byte("weeks of use"), 0o600)); err != nil {
		t.Fatal(err)
	}
	down := func(args ...string) (string, error) { // at boot, before the panel
		if args[0] == "is-active" {
			return "", errors.New("inactive")
		}
		return "inactive", nil
	}
	if err := recoverPanelUpdate(h.dataDir, "mistgate.service", down); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(h.target); string(got) != "another version" || h.data() != "weeks of use" {
		t.Errorf("binary %q, data %q", got, h.data())
	}
}

// A panel that has been in use keeps its data, also when its binary is a link the owner has made, or is gone.
func TestRecoveryKeepsDataInUseWhateverTheBinary(t *testing.T) {
	for _, link := range []bool{true, false} {
		for _, asked := range []bool{true, false} {
			h := newUpdateHost(t, false)
			h.cutAfter("binary replaced", h.update)
			if err := os.WriteFile(h.database, []byte("weeks of use"), 0o600); err != nil {
				t.Fatal(err)
			}
			elsewhere := filepath.Join(t.TempDir(), "mistgate")
			if err := os.Rename(h.target, elsewhere); err != nil {
				t.Fatal(err)
			}
			if link {
				if err := os.Symlink(elsewhere, h.target); err != nil {
					t.Skip("no symbolic links here:", err)
				}
			}
			if !asked {
				if err := markPanelAlive(h.dataDir); err != nil {
					t.Fatal(err)
				}
			}
			calls := []string{}
			err := settlePanelUpdate(h.dataDir, "mistgate.service", asked, func(args ...string) (string, error) {
				calls = append(calls, args[0])
				return "active", nil
			})
			if err != nil || h.data() != "weeks of use" || slices.Contains(calls, "stop") {
				t.Errorf("link %v, asked %v: %v, data %q, calls %v", link, asked, err, h.data(), calls)
			}
			if _, err := os.Stat(panelUpdateJournalPath(h.dataDir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("link %v, asked %v: the journal stays (%v)", link, asked, err)
			}
		}
	}
}

// While the helper of this same boot is at work, the recovery leaves everything to it; the lock of another boot holds nobody.
func TestUpdateRecoveryAndTheLock(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAt = 5 // the binary is replaced
	if died, _ := h.update(); !died || !h.isNew() {
		t.Fatalf("cut after %v, new binary %v", h.steps, h.isNew())
	}
	h.cutAt = -1
	lock, err := acquirePanelOperationLock(h.dataDir, "update", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	if err := recoverPanelUpdate(h.dataDir, "mistgate.service", h.systemctl); err == nil || !h.isNew() {
		t.Fatalf("recovery beside a live helper = %v, new binary %v", err, h.isNew())
	}
	if _, err := h.boot("boot-2"); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(false, "after the boot")
}

// A failed panel that cannot be stopped is left alone, and undone by the next boot.
func TestUpdateThatCannotBeRolledBackIsUndoneAtBoot(t *testing.T) {
	h := newUpdateHost(t, true)
	stops := 0
	err := applyPanelUpdate(h.dataDir, h.target, "mistgate.service", h.digest, "amd64", func(args ...string) (string, error) {
		if args[0] == "stop" {
			if stops++; stops == 2 {
				return "", errors.New("still running")
			}
		}
		return h.systemctl(args...)
	})
	if err == nil || !h.isNew() || h.data() != "new database" {
		t.Fatalf("update = %v, new binary %v, data %q", err, h.isNew(), h.data())
	}
	if _, err := h.boot("boot-2"); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(false, "boot")
}

// A new version that ran for its minute and then failed the watch is undone, also when the power goes in the middle of that.
// A cut before the verdict keeps it: it had proved itself.
func TestPanelUpdateCutAfterAMarkedPanelFailed(t *testing.T) {
	for marks, unmarked := range map[string]string{"start": "failed panel unmarked", "stop": "failed panel stopped"} {
		whole := newUpdateHost(t, true)
		whole.marks = marks
		if _, err := whole.update(); err == nil {
			t.Fatal("a panel that does not stay up passed")
		}
		whole.wantSettled(false, "uncut")
		first := slices.Index(whole.steps, unmarked)
		if first < 0 {
			t.Fatalf("steps = %v", whole.steps)
		}
		if marks == "stop" {
			first++ // the mark is taken away right after this step
		}
		for cut := first; cut < len(whole.steps); cut++ {
			h := newUpdateHost(t, true)
			h.marks, h.cutAt = marks, cut
			if died, err := h.update(); !died {
				t.Fatalf("not cut after %q: %v", whole.steps[cut], err)
			}
			h.steps, h.cutAt, h.marks = nil, -1, ""
			if _, err := h.boot("boot-2"); err != nil {
				t.Fatalf("marked at the %s, cut after %q: recovery = %v", marks, whole.steps[cut], err)
			}
			h.wantSettled(false, "marked at the "+marks+", cut after "+whole.steps[cut])
		}
	}
}

// The same with a panel that works after all and marks itself again: it has been in use, and the next boot keeps it.
func TestUpdateThatCouldNotStopAWorkingPanelIsKept(t *testing.T) {
	h := newUpdateHost(t, false)
	h.marks = "start"
	started := false
	err := applyPanelUpdate(h.dataDir, h.target, "mistgate.service", h.digest, "amd64", func(args ...string) (string, error) {
		if started && args[0] != "start" { // systemd answers no more
			return "", errors.New("timed out")
		}
		started = started || args[0] == "start"
		return h.systemctl(args...)
	})
	if err == nil || regularRequestExists(filepath.Join(h.dataDir, panelUpdateAliveName)) {
		t.Fatalf("update = %v; the mark must be gone", err)
	}
	if err := errors.Join(markPanelAlive(h.dataDir), os.WriteFile(h.database, []byte("weeks of use"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := recoverPanelUpdate(h.dataDir, "mistgate.service", func(...string) (string, error) { return "inactive", errors.New("inactive") }); err == nil {
		t.Error("the start of the panel failed without a word")
	}
	if !h.isNew() || h.data() != "weeks of use" {
		t.Errorf("new binary %v, data %q", h.isNew(), h.data())
	}
}

// With a damaged previous binary or backup nothing is moved: half a rollback is worse than none.
func TestUpdateRecoveryNeedsBothHalves(t *testing.T) {
	for _, damaged := range []string{"binary", "backup"} {
		h := newUpdateHost(t, false)
		h.cutAt = 5
		_, _ = h.update()
		if last := h.steps[len(h.steps)-1]; last != "binary replaced" {
			t.Fatalf("cut after %q", last)
		}
		h.cutAt = -1
		if _, err := h.systemctl("start"); err != nil {
			t.Fatal(err)
		}
		path := map[string]string{"binary": h.target + ".prev", "backup": panelUpdateBackupPath(h.dataDir)}[damaged]
		if err := os.WriteFile(path, []byte("damaged"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := h.boot("boot-2"); err == nil || !h.isNew() || h.data() != "new database" {
			t.Errorf("damaged %s: recovery = %v, new binary %v, data %q", damaged, err, h.isNew(), h.data())
		}
		if _, err := os.Stat(panelUpdateJournalPath(h.dataDir)); err != nil {
			t.Errorf("damaged %s: the journal is gone: %v", damaged, err)
		}
	}
}

func TestPanelUpdateRecoveryUnit(t *testing.T) {
	j := panelUpdateJournal{DataDir: "/var/lib/mistgate", Target: "/usr/local/bin/mistgate", Service: "mistgate.service"}
	for _, bad := range []string{"/var/lib/mist gate", "/var/lib/%n", "/var/lib/a\nExecStart=/bin/sh"} {
		x := j
		x.DataDir = bad
		if err := installPanelUpdateRecovery(x, nil); err == nil {
			t.Errorf("a unit was written for %q", bad)
		}
	}
	if runtime.GOOS == "windows" {
		return // its paths are not a unit's
	}
	dir := t.TempDir()
	j.Target, j.DataDir = filepath.Join(dir, "mistgate"), filepath.Join(dir, "data")
	var calls [][]string
	if err := installPanelUpdateRecovery(j, systemctlRecorder(&calls, nil)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, panelUpdateRecoverUnit)
	if len(calls) != 1 || strings.Join(calls[0], " ") != "enable "+path {
		t.Errorf("systemctl calls: %v", calls)
	}
	unit, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Before=mistgate.service", "ConditionPathExists=" + panelUpdateJournalPath(j.DataDir),
		"ExecStart=" + j.Target + ".prev panel-update-helper --recover --data-dir " + j.DataDir + " --service mistgate.service", "WantedBy=multi-user.target"} {
		if !strings.Contains(string(unit), "\n"+line+"\n") {
			t.Errorf("the unit has no line %q:\n%s", line, unit)
		}
	}
}

func TestPlaceBinaryOverTheSameFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "mistgate"), filepath.Join(dir, "mistgate.prev")
	if err := os.WriteFile(src, minimalELF(elf.EM_X86_64), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := placeBinary(src, dst); err != nil {
			t.Fatal(err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("left in the directory: %v", entries)
	}
}

type noNetwork struct{}

func (noNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no network")
}

// cutAfter runs update or boot until the named step, and the power goes there.
func (h *updateHost) cutAfter(name string, f func() (bool, error)) {
	h.t.Helper()
	hook := panelUpdateStep
	defer func() { panelUpdateStep = hook }()
	panelUpdateStep = func(step string) {
		if step == name {
			h.cutAt = len(h.steps)
		}
		hook(step)
	}
	if died, err := f(); !died {
		h.t.Fatalf("not cut after %q: %v", name, err)
	}
	h.cutAt = -1
}

// The recovery itself was cut and could not go on, and the panel was put to work all the same: closing the journal still
// leaves no copy of the data under a temporary name.
func TestClosedUpdateLeavesNoCopies(t *testing.T) {
	h := newUpdateHost(t, false)
	h.cutAfter("binary replaced", h.update)
	h.cutAfter("data exchanged", func() (bool, error) { return h.boot("boot-2") })
	for _, path := range []string{h.dataDir + ".panel-update-failed", h.dataDir + ".panel-update-restore"} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// the lock of the dead recovery goes stale and is the next helper's to remove
	if err := errors.Join(os.Remove(panelOperationLockPath(h.dataDir)), os.WriteFile(panelUpdateLink(h.target), nil, 0o755)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.systemctl("start"); err != nil {
		t.Fatal(err)
	}
	if err := settlePanelUpdate(h.dataDir, "mistgate.service", true, h.systemctl); err != nil {
		t.Fatal(err)
	}
	h.wantSettled(true, "closed")
}

// Without the exchange there is a moment with no data directory. If the backup cannot be unpacked again after a cut there, the
// data that was set aside comes back.
func TestRollbackCutWithoutADataDirectory(t *testing.T) {
	h := newUpdateHost(t, false)
	exchange := restoreRenameExchange
	restoreRenameExchange = unsupportedExchange
	t.Cleanup(func() { restoreRenameExchange = exchange })
	h.cutAfter("binary replaced", h.update)
	if _, err := h.systemctl("start"); err != nil {
		t.Fatal(err)
	}
	h.cutAfter("data set aside", func() (bool, error) { return h.boot("boot-2") })
	if err := os.WriteFile(panelUpdateBackupPath(h.dataDir), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.boot("boot-3"); err == nil || !h.isNew() || h.data() != "new database" {
		t.Errorf("recovery = %v, new binary %v, data %q", err, h.isNew(), h.data())
	}
}

// A panel that has run for a while says so in its data, again when the mark was taken away; one that ends before that does not.
func TestRunningPanelMarksItself(t *testing.T) {
	after := panelAliveAfter
	t.Cleanup(func() { panelAliveAfter = after })
	for _, wait := range []time.Duration{time.Millisecond, time.Hour} {
		panelAliveAfter = wait
		dir := t.TempDir()
		u := NewGitHubPanelUpdater(PanelUpdateConfig{DataDir: dir})
		u.cfg.DataDir = dir
		u.client = &http.Client{Transport: noNetwork{}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { u.Run(ctx); close(done) }()
		marked := func() bool { return regularRequestExists(filepath.Join(dir, panelUpdateAliveName)) }
		for _, when := range []string{"started", "unmarked"} {
			for end := time.Now().Add(10 * time.Second); wait < time.Second && !marked() && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			if marked() != (wait < time.Second) {
				t.Errorf("%s, after %v: marked %v", when, wait, marked())
			}
			if err := os.Remove(filepath.Join(dir, panelUpdateAliveName)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
		cancel()
		<-done
	}
}
