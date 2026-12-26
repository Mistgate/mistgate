//go:build !js

package fleet

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/store/storetest"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The order check of a person's access: the real access service, fleet sessions and database, with the nodes, the apps and
// the clock played by the test. It tries every order of accessOrderDepth events after each start and looks at the rules after
// every event: what the database says of the person and what the nodes let in are both what the events add up to.
// An event can also land inside another one, between what that one read and the first thing it writes; such a pair counts as
// two events. A state seen before is not expanded again. MISTGATE_ORDER_DEPTH goes deeper than the usual run; the job
// `race` goes one event deep, for the panel is one goroutine here.

func accessOrderDepth(t *testing.T) int {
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

const (
	orderQuota   = 1000
	orderTraffic = 600
	orderTerm    = 20                  // days
	orderKeep    = 90 * 24 * time.Hour // health.deviceKeep: how long a removed device answers "removed"
	orderIdle    = 30 * 24 * time.Hour // the idle term: a device silent for it fills no place
	phoneX       = "phonexphonex"      // the Mistgate app: a device with a key of its own
	phoneY       = "phoneyphoney"      // an app that takes the link
)

// orderProto is a protocol whose credentials a node can hold.
type orderProto struct{ fakeProto }

func (orderProto) IssueCredential(protocols.IssueInput) (protocols.Issued, error) {
	return protocols.Issued{Secret: "secret", NodeData: json.RawMessage(`{"v":"x"}`)}, nil
}

// accessBase is what the orders of one start share: a database with alice, two groups, two profiles and two nodes.
type accessBase struct {
	t *testing.T
	// call is the store of a call that another event may land in, st the store of everything else: two connections to one
	// file, so the test can hold the writer of the first and let the rest of the panel go on.
	st, call    *store.Store
	v           *vault.Vault
	reg         *protocols.Registry
	nodes       []string
	groups      [2]string // with both profiles, with the first one only
	profiles    [2]string
	user, token string
	filled      string // the query for the tables that hold rows, now or in the base
}

func orderMust[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
		return v
	}
}

// keptStatements opens connections to the database that keep the statements they prepared twice: the orders ask the same few queries thousands of
// times, and SQLite took half of the search to parse them.
type keptStatements struct {
	driver driver.Driver
	dsn    string
}

func (k *keptStatements) Driver() driver.Driver { return k.driver }

func (k *keptStatements) Connect(context.Context) (driver.Conn, error) {
	c, err := k.driver.Open(k.dsn)
	if err != nil {
		return nil, err
	}
	return &keptConn{c.(sqliteConn), map[string]*keptStmt{}}, nil
}

// sqliteConn leaves out the queries without a statement, so database/sql prepares each one.
type sqliteConn interface {
	driver.Conn
	driver.ConnPrepareContext
	driver.ConnBeginTx
	driver.SessionResetter
	driver.Validator
}

type keptConn struct {
	sqliteConn
	kept map[string]*keptStmt // nil: asked once so far
}

type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type keptStmt struct {
	sqliteStmt
	used bool
}

func (s *keptStmt) Close() error { s.used = false; return nil }

func (c *keptConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	s, again := c.kept[query]
	if s != nil && !s.used {
		s.used = true
		return s, nil
	}
	p, err := c.sqliteConn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	if !again { // a text with the time written into it never comes back
		c.kept[query] = nil
		return p, nil
	}
	if s != nil { // the kept one is being read
		return p, nil
	}
	s = &keptStmt{p.(sqliteStmt), true}
	c.kept[query] = s
	return s, nil
}

func (c *keptConn) Close() error {
	var errs []error
	for _, s := range c.kept {
		if s != nil {
			errs = append(errs, s.sqliteStmt.Close())
		}
	}
	return errors.Join(append(errs, c.sqliteConn.Close())...)
}

func newAccessBase(t *testing.T) *accessBase {
	path := storetest.Path(t)
	b := &accessBase{t: t}
	for _, st := range []**store.Store{&b.st, &b.call} {
		*st = orderMust[*store.Store](t)(store.OpenExisting(t.Context(), path))
		s := *st
		t.Cleanup(func() { s.Close() })
		for _, db := range []**sql.DB{&s.W, &s.R} {
			// synchronous(OFF): nothing here outlives the test.
			dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=synchronous(OFF)&_pragma=foreign_keys(1)"
			if db == &s.R {
				dsn += "&_pragma=query_only(1)"
			}
			kept := sql.OpenDB(&keptStatements{(*db).Driver(), dsn})
			conns := (*db).Stats().MaxOpenConnections
			kept.SetMaxOpenConns(conns)
			kept.SetMaxIdleConns(conns)
			orderMust[any](t)(nil, (*db).Close())
			*db = kept
		}
	}
	b.v = orderMust[*vault.Vault](t)(vault.New(make([]byte, vault.KeySize)))
	b.reg = orderMust[*protocols.Registry](t)(protocols.NewRegistry(
		orderProto{fakeProto{"fakehy", plugin.ClientHapp}}, orderProto{fakeProto{"fakews", plugin.ClientHapp}}))
	w := &accessWorld{t: t, b: b}
	w.boot()
	e := &env{t: t, ctx: t.Context(), st: b.st, v: b.v, f: w.f}
	for _, name := range []string{"de1", "nl1"} {
		id, _, _ := e.createEnrollment(name, name+".example.com")
		b.nodes = append(b.nodes, id)
	}
	now := time.Now().Unix()
	b.profiles, b.groups = [2]string{"prf_1", "prf_2"}, [2]string{"grp_1", "grp_2"}
	e.exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_1', 'both', ?), ('grp_2', 'one', ?)`, now, now)
	for i, proto := range orderProtos {
		e.exec(`INSERT INTO profile (id, protocol, name, settings_json, version, created_at, updated_at) VALUES (?, ?, ?, ?, 1, ?, ?)`,
			b.profiles[i], proto, proto, fmt.Sprintf(`{"port":%d}`, 443+i), now, now)
		for n, node := range b.nodes {
			e.exec(`INSERT INTO inbound (id, profile_id, node_id, spec_version, created_at, updated_at) VALUES (?,?,?,1,?,?)`,
				orderInbound(i, n), b.profiles[i], node, now, now)
		}
	}
	e.exec(`INSERT INTO user_group_profile (group_id, profile_id) VALUES ('grp_1','prf_1'), ('grp_1','prf_2'), ('grp_2','prf_1')`)
	e.exec(`INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, store.SettingLinkDeviceLimit, store.LinkModeEnforce)
	created := orderMust[*connect.Response[adminv1.CreateUserResponse]](t)(w.bg.CreateUser(t.Context(), connect.NewRequest(&adminv1.CreateUserRequest{
		Name: "alice", GroupId: b.groups[0], QuotaBytes: orderQuota, QuotaReset: adminv1.QuotaReset_QUOTA_RESET_ROLLING_MONTH, TermDays: orderTerm, DeviceLimit: 1,
		Nodes: &adminv1.NodeSelection{All: true}})))
	b.user = created.Msg.User.Id
	b.token = created.Msg.SubscriptionUrl[strings.LastIndex(created.Msg.SubscriptionUrl, "/")+1:]

	rows := orderMust[[]string](t)(orderStrings(t.Context(), b.st, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'goose_%' ORDER BY name`))
	var filled []string
	for _, name := range rows {
		filled = append(filled, fmt.Sprintf(`SELECT '%s' WHERE EXISTS (SELECT 1 FROM "%s") OR EXISTS (SELECT 1 FROM "order_%s")`, name, name, name))
		e.exec(`CREATE TABLE "order_` + name + `" AS SELECT * FROM "` + name + `"`)
	}
	b.filled = strings.Join(filled, " UNION ALL ")
	return b
}

var orderProtos = []string{"fakehy", "fakews"} // of the two profiles

func orderInbound(profile, node int) string { return fmt.Sprintf("inb_%d%d", profile, node) }

func orderStrings(ctx context.Context, st *store.Store, q string, args ...any) ([]string, error) {
	rows, err := st.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// reset puts the database back to what newAccessBase left. Most tables were empty then and still are: they are passed over.
func (b *accessBase) reset() {
	used := orderMust[[]string](b.t)(orderStrings(b.t.Context(), b.st, b.filled))
	q := []string{"PRAGMA foreign_keys = OFF", "BEGIN"} // one by one, on the only connection that writes: a script is parsed each time
	for _, name := range used {
		q = append(q, `DELETE FROM "`+name+`"`, `INSERT INTO "`+name+`" SELECT * FROM "order_`+name+`"`)
	}
	for _, q := range append(q, "COMMIT", "PRAGMA foreign_keys = ON") {
		orderMust[any](b.t)(b.st.W.ExecContext(b.t.Context(), q))
	}
}

// orderNow is the time as the database keeps it, in whole seconds. The clock of the test does not stay on them: on Windows SQLite
// waits by time.Sleep when two connections meet, and that moves the clock by a millisecond.
func orderNow() time.Time { return time.Now().Truncate(time.Second) }

// accessTruth is what the events add up to, kept by the test alone.
type accessTruth struct {
	disabled bool
	ends     time.Time
	used     uint64
	resets   time.Time // when the quota period ends
	group    int
	lost     bool // the groups lost the first profile
	blocked  map[string]bool
	keys     []*orderKey
	mode     string // of the device limit
	limit    int
	last     map[string]time.Time // the last use of a phone: it was served, enrolled, or a node carried its traffic
	parked   map[string]bool      // by device: the nodes must not let it in, for it is silent and every place is taken
	holds    map[string][2]bool   // by phone: the profiles it was served, so it has a key of each until its device is removed
	over     bool                 // more devices in use than places
}

func (a *accessTruth) idle(phone string) bool { return time.Since(a.last[phone]) >= orderIdle }

// orderKey is a key the Mistgate app of phone X was given. The app holds the last one.
type orderKey struct {
	hash   []byte
	device string
	state  error     // nil, store.ErrDeviceRevoked or store.ErrAccessBlocked
	since  time.Time // of the state
}

// period begins the next traffic period once it is due. The panel does it every minute, and at a fetch before it answers.
func (a *accessTruth) period() {
	for !time.Now().Before(a.resets) {
		a.used = 0
		a.resets = a.resets.AddDate(0, 0, 30)
	}
}

func (a *accessTruth) status() string {
	switch {
	case a.disabled:
		return access.StatusDisabled
	case !time.Now().Before(a.ends):
		return access.StatusExpired
	case a.used >= orderQuota:
		return access.StatusLimited
	}
	return access.StatusActive
}

// gives: the person's group holds the profile.
func (a *accessTruth) gives(profile int) bool {
	if profile == 0 {
		return !a.lost
	}
	return a.group == 0
}

type orderNode struct {
	id    string
	s     *session // nil: the link is down
	held  *model   // what the node runs
	late  bool     // the node takes its commands and answers later
	queue []*agentv1.DesiredState
	seq   uint64
	// What the panel may take from the silence of the node: when it last reported, when it last missed something, and when it
	// last missed more than a day.
	heard, gap, blind time.Time
}

// reports is a report of the node now.
func (n *orderNode) reports() {
	now := time.Now()
	if away := now.Sub(n.heard); away > 10*time.Minute {
		if n.gap = now; !n.heard.IsZero() && away > 24*time.Hour {
			n.blind = now
		}
	}
	n.heard = now
}

// believed: the silence of the node proves that a device was silent for the whole idle term.
func (n *orderNode) believed() bool {
	return time.Since(n.heard) <= 10*time.Minute && time.Since(n.gap) >= 24*time.Hour && time.Since(n.blind) >= orderIdle
}

type accessWorld struct {
	t        *testing.T
	b        *accessBase
	f        *Fleet
	bg, cut  *access.Service // the panel's own; the one whose call another event lands in
	settings *subs.Service
	nodes    []*orderNode
	truth    accessTruth
	inside   bool // an event lands in another one now
	broken   []string
	landed   bool   // an event landed in the last call
	starting bool   // the events of the start are being played
	replays  bool   // a shorter order checked this place already
	excused  bool   // this event may leave more devices in use than places
	returned bool   // the access came back inside this fetch of a silent phone, see lingers
	afterCut func() // set while a call is to be cut: runs the event that lands in it
}

func (w *accessWorld) bad(format string, args ...any) {
	w.broken = append(w.broken, fmt.Sprintf(format, args...))
}

func (w *accessWorld) must(err error) {
	if err != nil {
		w.t.Helper()
		w.t.Fatal(err)
	}
}

// boot starts the panel on the database.
func (w *accessWorld) boot() {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := func(work func()) { work() }
	cfg := access.Config{SubscriptionBaseURL: "https://sub.example.com/x", AfterResponse: now, Log: quiet}
	notify := &orderNotify{}
	w.bg = orderMust[*access.Service](w.t)(access.New(w.b.st, w.b.v, w.b.reg, notify, nil, cfg))
	w.cut = orderMust[*access.Service](w.t)(access.New(w.b.call, w.b.v, w.b.reg, notify, nil, cfg))
	w.f = orderMust[*Fleet](w.t)(New(w.b.st, w.b.v, w.b.reg, Config{AgentSNI: testSNI, PanelAddr: "panel.example.com:443", Desired: desiredFrom(w.bg),
		Actor: func(context.Context) string { return "adm_test" }, AfterResponse: now, Log: quiet,
		OnUsage: func(ctx context.Context, ids []string) { w.must(w.bg.Recompute(ctx, ids)) }}))
	w.settings = subs.NewService(w.b.st, subsettings.NewCache(w.b.st, quiet), w.b.reg, nil, nil, quiet)
	w.settings.NotifyWith(notify)
	w.f.certCheck = 1 << 62 // the certificates of the nodes are not looked at here
	notify.f = w.f
}

type orderNotify struct{ f *Fleet }

func (n *orderNotify) StateChanged() { n.f.StateChanged() }

func newAccessWorld(b *accessBase) *accessWorld {
	b.reset()
	w := &accessWorld{t: b.t, b: b}
	w.boot()
	now := orderNow()
	w.must(func() error { // the person was made when the base was: their term and period begin with the order
		_, err := b.st.W.ExecContext(b.t.Context(), `UPDATE user SET expires_at = ?, period_start = ?, created_at = ?`,
			now.AddDate(0, 0, orderTerm).Unix(), now.Unix(), now.Unix())
		return err
	}())
	w.truth = accessTruth{ends: now.AddDate(0, 0, orderTerm), resets: now.AddDate(0, 0, 30), blocked: map[string]bool{},
		mode: store.LinkModeEnforce, limit: 1, last: map[string]time.Time{}, parked: map[string]bool{}, holds: map[string][2]bool{}}
	for _, id := range b.nodes {
		n := &orderNode{id: id, held: newModel()}
		w.nodes = append(w.nodes, n)
		w.link(n)
	}
	w.flush()
	return w
}

func (w *accessWorld) close() {
	for _, n := range w.nodes {
		w.unlink(n)
	}
	synctest.Wait()
}

// link is a node's agent reaching the panel: it says what it runs.
func (w *accessWorld) link(n *orderNode) {
	if n.s != nil {
		return
	}
	hash := ""
	if n.held.rev > 0 {
		hash = n.held.hash()
	}
	owner, ctx := w.f.claimOwner(n.id, w.t.Context())
	core := NewSessionCore(w.f)
	state := SessionState{Version: sessionStateVersion, NodeID: n.id, OwnerGeneration: owner}
	m := hello("instance-1", n.held.rev, hash)
	m.GetHello().NextSeq = n.seq + 1
	for _, ev := range []SessionEvent{{Kind: EventOpen}, {Kind: EventHello, Frame: m}} {
		ev.At = w.f.now()
		tr, err := core.Step(ctx, &state, ev)
		if err != nil || tr.Close != nil {
			w.t.Fatalf("hello: close %v, err %v", tr.Close, err)
		}
	}
	sctx, cancel := context.WithCancelCause(ctx)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	n.s = &session{f: w.f, nodeID: n.id, owner: owner, ctx: sctx, cancel: cancel, done: make(chan struct{}),
		out: make(chan *agentv1.ConnectResponse, outQueue), replies: map[string]chan *agentv1.ConnectRequest{}, logs: map[string]*logSub{},
		core: core, coreState: state, alarmTimer: timer}
	if !w.f.register(n.s) {
		w.t.Fatal("the session was not registered")
	}
	w.f.reconcile(sctx, n.s)
	w.report(n, nil, nil)
}

func (w *accessWorld) report(n *orderNode, traffic []*agentv1.TrafficDelta, sessions []*agentv1.Session) {
	now := time.Now().Unix()
	m := statsBatch(now-10, now, traffic, sessions)
	n.seq++
	m.Seq = n.seq
	w.tell(n, m)
	n.reports()
}

func (w *accessWorld) unlink(n *orderNode) {
	if n.s == nil {
		return
	}
	n.s.cancel(nil)
	w.f.unregister(n.s)
	_, err := n.s.stepCore(context.Background(), SessionEvent{Kind: EventDisconnected, At: w.f.now()})
	w.must(err)
	n.s.alarmTimer.Stop()
	close(n.s.done)
	n.s, n.late, n.queue = nil, false, nil // what was on its way is lost with the link
}

// flush is the fleet's own loop (Run) up to the moment nothing is left to send, with the nodes doing what they are told.
func (w *accessWorld) flush() {
	for range 50 {
		synctest.Wait()
		moved := false
		select {
		case <-w.f.kick:
			w.f.recomputeAll(w.t.Context())
			moved = true
		default:
		}
		for _, n := range w.nodes {
			moved = w.take(n) || moved
		}
		if !moved {
			return
		}
	}
	w.bad("the panel and the nodes never stop talking")
}

// take gives a node what was sent to it.
func (w *accessWorld) take(n *orderNode) (moved bool) {
	for n.s != nil {
		select {
		case m := <-n.s.out:
			moved = true
			if ds := m.GetDesiredState(); ds != nil {
				if n.queue = append(n.queue, ds); !n.late {
					w.answer(n)
				}
			}
			continue
		default:
		}
		if n.s.ctx.Err() != nil {
			w.t.Fatalf("the panel ended the session of a node: %v", context.Cause(n.s.ctx))
		}
		break
	}
	return moved
}

// answer applies what waits at the node and tells the panel, in the order the commands came.
func (w *accessWorld) answer(n *orderNode) {
	queue := n.queue
	n.queue = nil
	for _, ds := range queue {
		reply := applied(ds, "")
		if n.held.apply(ds) {
			reply = applied(ds, n.held.hash())
			if n.held.hash() != ds.StateHash {
				w.bad("a node ends up with another state than the panel meant")
			}
		} else {
			reply.GetApplyResult().Status = agentv1.ApplyStatus_APPLY_STATUS_BASE_MISMATCH
		}
		w.tell(n, reply)
	}
}

func (w *accessWorld) tell(n *orderNode, m *agentv1.ConnectRequest) {
	tr, err := n.s.stepCore(w.t.Context(), SessionEvent{Kind: EventAgentFrame, At: w.f.now(), Frame: m})
	if err != nil || tr.Close != nil {
		w.t.Fatalf("a node's frame: close %v, err %v", tr.Close, err)
	}
}

// ---- events ----

// change runs a call of the panel. While a call is to be cut it runs on a store whose writer the test holds: the call reads,
// comes to its first write and waits there; the other event happens; then the call goes on. false: the call wrote nothing.
func (w *accessWorld) change(do func(s *access.Service) error) (err error) {
	land := w.afterCut
	w.landed = false
	if land == nil || w.inside {
		return do(w.bg)
	}
	conn := orderMust[interface{ Close() error }](w.t)(w.b.call.W.Conn(w.t.Context()))
	done := make(chan error, 1)
	go func() { done <- do(w.cut) }()
	synctest.Wait()
	select {
	case err = <-done:
		w.must(conn.Close())
		return err
	default:
	}
	w.afterCut, w.inside = nil, true
	land()
	w.flush()
	w.places()
	w.inside, w.landed = false, true
	w.must(conn.Close())
	return <-done
}

// stale: "the person changed meanwhile", the owner is told and nothing is written. Only an event that landed in the call is a
// reason for it.
func (w *accessWorld) stale(err error) bool {
	return w.landed && err != nil && connect.CodeOf(err) == connect.CodeAborted
}

func users(w *accessWorld) []string { return []string{w.b.user} }

func (w *accessWorld) enable(on bool) {
	w.must(w.change(func(s *access.Service) error {
		_, err := s.SetUsersEnabled(w.t.Context(), connect.NewRequest(&adminv1.SetUsersEnabledRequest{UserIds: users(w), Enabled: on}))
		return err
	}))
	w.truth.disabled = !on
}

func (w *accessWorld) extend() {
	w.must(w.change(func(s *access.Service) error {
		_, err := s.ExtendUsers(w.t.Context(), connect.NewRequest(&adminv1.ExtendUsersRequest{UserIds: users(w), Days: 30}))
		return err
	}))
	if now := orderNow(); w.truth.ends.Before(now) {
		w.truth.ends = now
	}
	w.truth.ends = w.truth.ends.Add(30 * 24 * time.Hour)
}

func (w *accessWorld) resetTraffic() {
	before := w.truth.used
	w.must(w.change(func(s *access.Service) error {
		_, err := s.ResetUserTraffic(w.t.Context(), connect.NewRequest(&adminv1.ResetUserTrafficRequest{UserIds: users(w)}))
		return err
	}))
	if before > 0 { // with nothing to reset the call writes nothing: traffic that landed in it came after it
		w.truth.used = 0
	}
}

func (w *accessWorld) move(group int) {
	err := w.change(func(s *access.Service) error {
		_, err := s.UpdateUser(w.t.Context(), connect.NewRequest(&adminv1.UpdateUserRequest{UserId: w.b.user, GroupId: &w.b.groups[group]}))
		return err
	})
	if w.stale(err) {
		return
	}
	w.must(err)
	w.truth.group = group
}

// limit is the owner giving alice two places, or one again.
func (w *accessWorld) limit(places int) {
	n := uint32(places)
	err := w.change(func(s *access.Service) error {
		_, err := s.UpdateUser(w.t.Context(), connect.NewRequest(&adminv1.UpdateUserRequest{UserId: w.b.user, DeviceLimit: &n}))
		return err
	})
	if w.stale(err) {
		return
	}
	w.must(err)
	w.truth.limit, w.excused = places, true
}

var orderModes = []string{store.LinkModeEnforce, store.LinkModeTrack, store.LinkModeStrict}

// nextMode is the owner saving the settings with the next mode of the device limit.
func (w *accessWorld) nextMode() {
	next := (slices.Index(orderModes, w.truth.mode) + 1) % len(orderModes)
	ctx := auth.WithAdmin(w.t.Context(), store.Admin{ID: "adm_test", Role: store.RoleOwner})
	set := orderMust[*adminv1.SubscriptionSettings](w.t)(subsettings.Load(ctx, w.b.st))
	set.LinkDeviceLimit = []adminv1.LinkDeviceLimit{adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_ENFORCE,
		adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_TRACK, adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_STRICT}[next].Enum()
	_, err := w.settings.UpdateSubscriptionSettings(ctx, connect.NewRequest(&adminv1.UpdateSubscriptionSettingsRequest{Settings: set}))
	w.must(err)
	w.truth.mode, w.excused = orderModes[next], true
}

func (w *accessWorld) profile(give bool) {
	w.must(w.change(func(s *access.Service) error {
		for _, group := range w.b.groups {
			m := &adminv1.UpdateGroupRequest{GroupId: group}
			if give {
				m.AddProfileIds = w.b.profiles[:1]
			} else {
				m.RemoveProfileIds = w.b.profiles[:1]
			}
			if _, err := s.UpdateGroup(w.t.Context(), connect.NewRequest(m)); err != nil {
				return err
			}
		}
		return nil
	}))
	w.truth.lost = !give
}

// device is the device of the phone the owner sees in the panel, "" when there is none.
func (w *accessWorld) device(phone, cond string) string {
	ids := orderMust[[]string](w.t)(orderStrings(w.t.Context(), w.b.st, `SELECT id FROM device WHERE hwid_hash = ? AND `+cond+` ORDER BY created_at DESC, id`,
		store.HWIDHash(w.b.user, phone)))
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func (w *accessWorld) remove(phone string, block bool) {
	id := w.device(phone, "revoked_at IS NULL")
	err := w.change(func(s *access.Service) error {
		_, err := s.RevokeDevice(w.t.Context(), connect.NewRequest(&adminv1.RevokeDeviceRequest{DeviceId: id, Block: block}))
		return err
	})
	if err != nil && connect.CodeOf(err) == connect.CodeNotFound && w.device(phone, "id = '"+id+"' AND revoked_at IS NULL") == "" {
		return // another event took the device away first
	}
	w.must(err)
	delete(w.truth.holds, phone)
	state := store.ErrDeviceRevoked
	if block {
		w.truth.blocked[phone], state = true, store.ErrAccessBlocked
	}
	w.keyState(id, state)
}

func (w *accessWorld) keyState(device string, state error) {
	for _, k := range w.truth.keys {
		if k.device == device {
			k.state, k.since = state, orderNow()
		}
	}
}

func (w *accessWorld) unblock(phone string) {
	id := w.device(phone, "blocked_at IS NOT NULL")
	w.must(w.change(func(s *access.Service) error {
		_, err := s.UnblockDevice(w.t.Context(), connect.NewRequest(&adminv1.UnblockDeviceRequest{DeviceId: id}))
		return err
	}))
	w.truth.blocked[phone] = false
	w.keyState(id, store.ErrDeviceRevoked)
}

// comes is the app of a phone asking for its servers.
func (w *accessWorld) comes(phone string) {
	hint := access.NewDeviceHint(phone, "android", "15", "Phone", "app/1")
	outer := w.afterCut != nil && !w.inside
	refused, cut := "", w.inside || outer
	w.truth.period()
	devices, status := w.devices(), w.truth.status()
	d := devices[phone]
	back := d != nil && d.counts() && w.truth.idle(phone) // a silent device takes a place back, if there is one
	taken := w.truth.mode != store.LinkModeTrack && w.inUse(devices) >= w.truth.limit
	fetch := func(dev *store.AccessDevice) error {
		return w.change(func(s *access.Service) error {
			v, err := s.SubscriptionWith(w.t.Context(), w.b.token, access.SubOptions{Device: hint, EnrolledDevice: dev, NoPageData: true})
			refused = v.Refusal
			return err
		})
	}
	var err error
	if phone == phoneY {
		err = fetch(nil)
	} else if k := w.lastKey(); k != nil && k.state == nil {
		var dev store.AccessDevice
		if dev, _, err = w.b.st.Access().LinkDeviceByKeyHash(w.t.Context(), k.hash); err == nil {
			err = fetch(&dev)
		}
		if errors.Is(err, store.ErrAccessExists) && k.state != nil {
			return // the device was taken away meanwhile
		}
	} else if w.truth.status() == access.StatusActive { // the app enrols; subs refuses a person without access before this call
		hash := sha256.Sum256([]byte(fmt.Sprint("key ", len(w.truth.keys))))
		var res store.LinkDeviceResult
		err = w.change(func(s *access.Service) (err error) {
			res, err = s.EnrolLinkDevice(w.t.Context(), w.b.user, w.b.token, hint, hash[:])
			return err
		})
		var limit *store.AccessLimitError
		switch {
		case errors.As(err, &limit):
			refused, err = access.RefusalDeviceLimit, nil
		case errors.Is(err, store.ErrAccessBlocked):
			refused, err = access.RefusalDeviceBlocked, nil
		case errors.Is(err, store.ErrAccessExists) && cut:
			return
		case err == nil:
			w.truth.keys = append(w.truth.keys, &orderKey{hash: hash[:], device: res.Device.ID, since: orderNow()})
		}
	}
	w.must(err)
	// The fetch of a person without access is a use as well, but it takes no place back from another device.
	if refused == "" && (status == access.StatusActive || d != nil && !(back && taken)) {
		w.truth.last[phone] = orderNow()
		// Another device may have taken the place between the look at it and the write: both stay (an accepted limit).
		w.excused = w.excused || cut && back
	}
	w.returned = outer && w.landed && back && status != access.StatusActive && w.truth.status() == access.StatusActive
	if cut || w.truth.status() != access.StatusActive {
		return
	}
	switch {
	case w.truth.blocked[phone]:
		if refused != access.RefusalDeviceBlocked {
			w.bad("the app of a blocked phone is told %q", refused)
		}
	case refused == access.RefusalDeviceLimit && !(taken && (d == nil || back)):
		w.bad("an app is refused for the device limit while there is a place, or it has one")
	case refused == "" && taken && (d == nil || back):
		w.bad("an app is served while every place is taken")
	case refused != "" && refused != access.RefusalDeviceLimit:
		w.bad("an app is refused: %s", refused)
	case refused == "" && w.device(phone, "revoked_at IS NULL") == "":
		w.bad("an app is served and has no device")
	case refused == "":
		holds := w.truth.holds[phone]
		for p := range holds {
			holds[p] = holds[p] || w.truth.gives(p)
		}
		w.truth.holds[phone] = holds
	}
}

func (w *accessWorld) lastKey() *orderKey {
	if len(w.truth.keys) == 0 {
		return nil
	}
	return w.truth.keys[len(w.truth.keys)-1]
}

// orderDevice is a device the owner sees in the panel.
type orderDevice struct {
	id        string
	protocols string // of its live keys
	parked    bool   // the panel keeps its keys off the nodes
}

// counts: a device without keys fills no place.
func (d *orderDevice) counts() bool { return d.protocols != "" }

func (w *accessWorld) devices() map[string]*orderDevice {
	out := map[string]*orderDevice{}
	for _, row := range orderMust[[]string](w.t)(orderStrings(w.t.Context(), w.b.st, `SELECT CASE d.hwid_hash WHEN ? THEN ? WHEN ? THEN ? END || ' ' || d.id || ' ' || (d.parked_at <> 0) || ' ' ||
		coalesce((SELECT group_concat(c.protocol) FROM device_credential c WHERE c.device_id = d.id AND c.revoked_at IS NULL), '') FROM device d WHERE d.revoked_at IS NULL`,
		store.HWIDHash(w.b.user, phoneX), phoneX, store.HWIDHash(w.b.user, phoneY), phoneY)) {
		f := strings.Split(row, " ")
		out[f[0]] = &orderDevice{id: f[1], parked: f[2] == "1", protocols: f[3]}
	}
	return out
}

// inUse is how many places are filled.
func (w *accessWorld) inUse(devices map[string]*orderDevice) (n int) {
	for phone, d := range devices {
		if d.counts() && !w.truth.idle(phone) {
			n++
		}
	}
	return n
}

// places works out whose keys the nodes must not have now. A silent device is parked when every place is taken and every node
// that should let it in was heard for the whole idle term; from then on it stays parked, whatever is heard of the nodes, until
// it is used, has a free place or the limit is off.
func (w *accessWorld) places() {
	devices := w.devices()
	n, on := w.inUse(devices), w.truth.mode != store.LinkModeTrack
	if over := on && n > w.truth.limit; over != w.truth.over {
		if w.truth.over = over; over && !w.excused {
			w.bad("%d devices are in use, the limit is %d", n, w.truth.limit)
		}
	}
	parked := map[string]bool{}
	for phone, d := range devices {
		if !on || n < w.truth.limit || !d.counts() || !w.truth.idle(phone) {
			continue
		}
		served := false
		for p, proto := range orderProtos {
			served = served || w.truth.gives(p) && strings.Contains(d.protocols, proto)
		}
		if w.truth.parked[d.id] || !served || !slices.ContainsFunc(w.nodes, func(n *orderNode) bool { return !n.believed() }) {
			parked[d.id] = true
		}
	}
	w.truth.parked = parked
}

// pass lets the time go by, with the linked nodes reporting all along. The minute's work and the hourly cleanup run at its
// end: nothing else of the panel depends on the clock here.
func (w *accessWorld) pass(d time.Duration) {
	time.Sleep(d)
	for _, n := range w.nodes {
		if n.s != nil {
			n.heard = time.Now()
			orderMust[any](w.t)(w.b.st.W.ExecContext(w.t.Context(), `UPDATE node SET stats_at = ? WHERE id = ?`, n.heard.Unix(), n.id))
		}
	}
	w.must(w.change(func(s *access.Service) error {
		ctx, stop := context.WithTimeout(w.t.Context(), time.Second) // one round of its loop
		defer stop()
		s.Run(ctx)
		return nil
	}))
	w.truth.period()
	if d >= time.Hour {
		_, err := w.b.st.PruneRevokedDevices(w.t.Context(), time.Now().Add(-orderKeep), 100)
		w.must(err)
	}
}

// carrying is a node that is linked and lets the phone in, with the credential it does it by.
func (w *accessWorld) carrying(phone string) (*orderNode, string, string) {
	held := orderMust[[]string](w.t)(orderStrings(w.t.Context(), w.b.st, `SELECT id FROM device_credential WHERE device_id = ?`, w.device(phone, "revoked_at IS NULL")))
	for i, n := range w.nodes {
		if n.s == nil {
			continue
		}
		for p := range w.b.profiles {
			for _, id := range w.admitted(n, orderInbound(p, i)) {
				if slices.Contains(held, id) {
					return n, orderInbound(p, i), id
				}
			}
		}
	}
	return nil, "", ""
}

func (w *accessWorld) traffic(phone string) {
	n, inbound, cred := w.carrying(phone)
	w.report(n, []*agentv1.TrafficDelta{{CredId: cred, InboundId: inbound, BytesUp: orderTraffic}},
		[]*agentv1.Session{{CredId: cred, InboundId: inbound, ConnectedAtUnix: time.Now().Unix()}})
	w.truth.used += orderTraffic
	// A node that has not heard yet still lets a silent device in: it is over the limit then, and is not cut off.
	w.excused = w.excused || w.truth.idle(phone)
	w.truth.last[phone] = orderNow()
}

func (w *accessWorld) restart() {
	for _, n := range w.nodes {
		w.unlink(n)
	}
	w.boot()
	for _, n := range w.nodes {
		w.link(n)
	}
}

type accessEvent struct {
	name string
	can  func(w *accessWorld) bool
	do   func(w *accessWorld)
	// outer: another event may land in it; inner: it may land in another one.
	outer, inner bool
}

func accessEvents() []accessEvent {
	always := func(*accessWorld) bool { return true }
	live := func(phone string) func(*accessWorld) bool {
		return func(w *accessWorld) bool { return w.device(phone, "revoked_at IS NULL") != "" }
	}
	carried := func(phone string) func(*accessWorld) bool {
		return func(w *accessWorld) bool { n, _, _ := w.carrying(phone); return n != nil }
	}
	return []accessEvent{
		{"the owner switches alice off", func(w *accessWorld) bool { return !w.truth.disabled }, func(w *accessWorld) { w.enable(false) }, true, true},
		{"the owner switches alice on", func(w *accessWorld) bool { return w.truth.disabled }, func(w *accessWorld) { w.enable(true) }, true, true},
		{"the owner extends the term", always, (*accessWorld).extend, true, true},
		{"the owner resets the traffic", always, (*accessWorld).resetTraffic, true, true},
		{"the owner moves alice to the other group", always, func(w *accessWorld) { w.move(1 - w.truth.group) }, true, false},
		{"the owner gives alice a second place, or takes it back", always, func(w *accessWorld) { w.limit(3 - w.truth.limit) }, true, true},
		{"the owner changes the mode of the limit", always, (*accessWorld).nextMode, false, true},
		{"the groups lose a profile", func(w *accessWorld) bool { return !w.truth.lost }, func(w *accessWorld) { w.profile(false) }, true, true},
		{"the groups get the profile back", func(w *accessWorld) bool { return w.truth.lost }, func(w *accessWorld) { w.profile(true) }, true, true},
		{"the owner removes phone X", live(phoneX), func(w *accessWorld) { w.remove(phoneX, false) }, true, true},
		{"the owner blocks phone X", live(phoneX), func(w *accessWorld) { w.remove(phoneX, true) }, true, true},
		{"the owner unblocks phone X", func(w *accessWorld) bool { return w.truth.blocked[phoneX] }, func(w *accessWorld) { w.unblock(phoneX) }, true, true},
		{"phone X comes", always, func(w *accessWorld) { w.comes(phoneX) }, true, true},
		{"phone Y comes", always, func(w *accessWorld) { w.comes(phoneY) }, true, true},
		{"phone X uses traffic", carried(phoneX), func(w *accessWorld) { w.traffic(phoneX) }, false, true},
		{"phone Y uses traffic", carried(phoneY), func(w *accessWorld) { w.traffic(phoneY) }, false, true},
		{"an hour passes", always, func(w *accessWorld) { w.pass(time.Hour) }, false, false},
		{"two days pass", func(w *accessWorld) bool { return w.starting }, func(w *accessWorld) { w.pass(48 * time.Hour) }, false, false},
		{"40 days pass", always, func(w *accessWorld) { w.pass(40 * 24 * time.Hour) }, true, false},
		{"node de1 loses the link", func(w *accessWorld) bool { return w.nodes[0].s != nil }, func(w *accessWorld) { w.unlink(w.nodes[0]) }, false, false},
		{"node de1 links again", func(w *accessWorld) bool { return w.nodes[0].s == nil }, func(w *accessWorld) { w.link(w.nodes[0]) }, false, false},
		{"node de1 begins to answer late", func(w *accessWorld) bool { return w.nodes[0].s != nil && !w.nodes[0].late }, func(w *accessWorld) { w.nodes[0].late = true }, false, false},
		{"node de1 catches up", func(w *accessWorld) bool { return w.nodes[0].late }, func(w *accessWorld) { w.nodes[0].late = false; w.answer(w.nodes[0]) }, false, false},
		{"the panel restarts", always, (*accessWorld).restart, false, false},
	}
}

// ---- rules ----

func (w *accessWorld) admitted(n *orderNode, inbound string) (creds []string) {
	x := n.held.in[inbound]
	if x == nil {
		return nil
	}
	for id, c := range x.creds {
		if c.ValidUntil.IsZero() || time.Now().Before(c.ValidUntil) { // the node ends a term by its own clock
			creds = append(creds, id)
		}
	}
	slices.Sort(creds)
	return creds
}

// wrong says what is not as the events add up to.
func (w *accessWorld) wrong() (out []string) {
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	ctx, a := w.t.Context(), w.b.st.Access()
	st := orderMust[[]store.AccessUserState](w.t)(a.UserStates(ctx, users(w)))[0]
	want := w.truth.status()
	if st.Status != want {
		say("the panel shows alice as %s, she is %s", st.Status, want)
	}
	if st.Disabled != w.truth.disabled || st.UsedBytes != w.truth.used || !st.ExpiresAt.Equal(w.truth.ends) {
		say("the panel has off %v, used %d, until %s; it is off %v, used %d, until %s", st.Disabled, st.UsedBytes, st.ExpiresAt.UTC().Format(time.DateTime),
			w.truth.disabled, w.truth.used, w.truth.ends.UTC().Format(time.DateTime))
	}
	devices := w.devices()
	for _, d := range orderMust[[]store.AccessDevice](w.t)(a.Devices(ctx, w.b.user, time.Now())) {
		for phone, x := range devices {
			if x.id == d.ID && d.Idle != w.truth.idle(phone) {
				say("the panel has %s as silent: %v, last used %s ago", phone, d.Idle, time.Since(w.truth.last[phone]))
			}
		}
	}
	for phone, d := range devices { // without access no node has a key, and the mark may come a minute later
		if want == access.StatusActive && d.parked != w.truth.parked[d.id] {
			say("the keys of %s are kept off the nodes: %v, it should be %v", phone, d.parked, w.truth.parked[d.id])
		}
	}
	for phone, holds := range w.truth.holds {
		for p, proto := range orderProtos {
			if d := devices[phone]; holds[p] && w.truth.gives(p) && (d == nil || strings.Count(d.protocols, proto) != 1) {
				say("%s was served profile %d and has no key of it, or two", phone, p+1)
			}
		}
	}
	for phone, blocked := range w.truth.blocked {
		if blocked && w.device(phone, "revoked_at IS NULL") != "" {
			say("a blocked phone is back")
		}
	}
	for i, k := range w.truth.keys {
		_, _, err := a.LinkDeviceByKeyHash(ctx, k.hash)
		if errors.Is(k.state, store.ErrDeviceRevoked) && time.Since(k.since) >= orderKeep && errors.Is(err, store.ErrNotFound) {
			continue
		}
		if !errors.Is(err, k.state) || (err == nil) != (k.state == nil) {
			say("key %d of phone X is answered %v, it is %v", i, err, k.state)
		}
	}
	for i, n := range w.nodes {
		if n.s == nil || n.late {
			continue
		}
		for p, proto := range orderProtos {
			var creds []string
			if want == access.StatusActive && w.truth.gives(p) {
				for _, row := range orderMust[[]string](w.t)(orderStrings(ctx, w.b.st, `SELECT c.id || ' ' || d.id FROM device_credential c JOIN device d ON d.id = c.device_id
					WHERE c.protocol = ? AND c.revoked_at IS NULL AND d.revoked_at IS NULL ORDER BY c.id`, proto)) {
					if cred, device, _ := strings.Cut(row, " "); !w.truth.parked[device] {
						creds = append(creds, cred)
					}
				}
			}
			if got := w.admitted(n, orderInbound(p, i)); !slices.Equal(got, creds) {
				say("node %d lets %d devices in by profile %d, it should be %d", i+1, len(got), p+1, len(creds))
			}
			if x := n.held.in[orderInbound(p, i)]; x != nil {
				for _, id := range creds {
					if c, ok := x.creds[id]; ok && !c.ValidUntil.Equal(w.truth.ends) {
						say("node %d holds another end of the term", i+1)
					}
				}
			}
		}
	}
	return out
}

// check looks at the rules, and tells a fault that the next minute mends from one that stays.
func (w *accessWorld) check() {
	out := w.wrong()
	if len(out) == 0 {
		return
	}
	w.pass(time.Minute)
	w.flush()
	w.places()
	if left := w.wrong(); len(left) > 0 {
		w.bad("STAYS: %s", strings.Join(left, "; "))
	} else {
		w.bad("FOR A MINUTE: %s", strings.Join(out, "; "))
	}
}

// lingers is an accepted limit. A silent phone asks for its servers while the person has no access, and between the read and the
// write of that fetch the access comes back. The fetch believed that no node has a key of the person, so it takes the place and
// does not have the other silent phone parked: both work until the panel's next pass, a minute away (up to ten on Cloudflare).
// Nothing else may be wrong then, and after the pass the nodes must let in no more devices than there are places.
func (w *accessWorld) lingers() {
	parked := w.truth.parked
	w.truth.parked = nil // nobody is parked yet
	only := len(w.wrong()) == 0
	w.truth.parked = parked
	if !only || len(parked) == 0 {
		return
	}
	w.pass(time.Minute)
	w.flush()
	w.places()
	for i, n := range w.nodes {
		for p := range w.b.profiles {
			if in := len(w.admitted(n, orderInbound(p, i))); in > w.truth.limit {
				w.bad("STAYS: node %d lets %d devices in by profile %d after the pass, there are %d places", i+1, in, p+1, w.truth.limit)
			}
		}
	}
}

func (w *accessWorld) play(ev accessEvent) {
	w.excused, w.returned = false, false
	ev.do(w)
	w.flush()
	w.places()
	if w.returned && len(w.broken) == 0 {
		w.lingers() // in a replay too: its minute is a part of the order
	}
	if len(w.broken) == 0 && !w.replays {
		w.check()
	}
}

// settle ends an order: the nodes link again and catch up, a minute passes, the owner puts everything right, and phone X
// must work on both nodes.
func (w *accessWorld) settle() {
	step := func(do func()) {
		if len(w.broken) == 0 {
			w.excused = false
			do()
			w.flush()
			w.places()
			w.check()
		}
	}
	if slices.ContainsFunc(w.nodes, func(n *orderNode) bool { return n.s == nil || n.late }) {
		step(func() {
			for _, n := range w.nodes {
				w.link(n)
				n.late = false
				w.answer(n)
			}
		})
	}
	step(func() { w.pass(time.Minute) })
	step(func() {
		w.enable(true)
		w.extend()
		w.resetTraffic()
		w.move(0)
		w.profile(true)
		if w.truth.blocked[phoneX] {
			w.unblock(phoneX)
		}
		if w.device(phoneY, "revoked_at IS NULL") != "" {
			w.remove(phoneY, false)
		}
	})
	step(func() { w.comes(phoneX) })
	if len(w.broken) > 0 {
		return
	}
	for i, n := range w.nodes {
		for p := range w.b.profiles {
			if len(w.admitted(n, orderInbound(p, i))) != 1 {
				w.bad("the owner has put everything right and node %d does not let phone X in", i+1)
			}
		}
	}
}

// state is everything that can tell two worlds apart, without the ids the panel makes up.
func (w *accessWorld) state() string {
	var b strings.Builder
	now, a := time.Now(), w.truth
	atMost := func(t time.Time, d time.Duration) time.Duration { return min(now.Sub(t), d) } // longer ago makes no difference
	fmt.Fprintf(&b, "mode %s limit %d holds %v ", a.mode, a.limit, a.holds)
	fmt.Fprintf(&b, "off %v ends %s used %d resets %s group %d lost %v blocked %v keys", a.disabled, a.ends.Sub(now), a.used, a.resets.Sub(now), a.group, a.lost, a.blocked[phoneX])
	for _, k := range a.keys {
		fmt.Fprintf(&b, " %v %s", k.state, now.Sub(k.since))
	}
	names := map[string]string{}
	rows := orderMust[[]string](w.t)(orderStrings(w.t.Context(), w.b.st, `SELECT d.id || ' ' || lower(hex(d.hwid_hash)) || ' ' || coalesce(? - d.revoked_at, 'live') || ' ' || (d.blocked_at IS NOT NULL) || ' ' || (d.parked_at <> 0)
		|| ' ' || (? - max(d.last_seen_at, d.last_connected_at)) || ' ' || coalesce((SELECT group_concat(c.id) FROM device_credential c WHERE c.device_id = d.id AND c.revoked_at IS NULL), '')
		FROM device d ORDER BY d.hwid_hash, d.created_at, d.id`, now.Unix(), now.Unix()))
	for i, row := range rows {
		f := strings.Split(row, " ")
		for _, id := range strings.Split(f[6], ",") {
			names[id] = fmt.Sprint(i)
		}
		fmt.Fprintf(&b, "\n%s keys %d", strings.Join(f[1:6], " "), len(strings.Split(f[6], ",")))
	}
	for i, n := range w.nodes {
		fmt.Fprintf(&b, "\nnode linked %v late %v waits %d heard %s gap %s blind %s", n.s != nil, n.late, len(n.queue),
			atMost(n.heard, 25*time.Hour), atMost(n.gap, 24*time.Hour), atMost(n.blind, orderIdle))
		for p := range w.b.profiles {
			x := n.held.in[orderInbound(p, i)]
			if x == nil {
				b.WriteString(" -")
				continue
			}
			var creds []string
			for _, id := range slices.Sorted(maps.Keys(x.creds)) {
				creds = append(creds, fmt.Sprint(names[id], x.creds[id].ValidUntil.Sub(now)))
			}
			slices.Sort(creds)
			fmt.Fprintf(&b, " %v", creds)
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// ---- search ----

// The orders of a base follow each other on one clock. It must not come near 2262, where Go's time ends: from accessOrderEnd on
// the search goes on with a new base and a new clock. It looks only between two states, and the orders tried from one state take
// more than a century at three events: from 2250 they went over the end, and the runtime died.
var (
	accessOrderStart = time.Date(2027, 3, 15, 12, 0, 0, 0, time.UTC)
	accessOrderEnd   = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

const (
	orderChild  = "MISTGATE_ORDER_CHILD" // set: this process searches the start it was asked for
	orderLanded = "something landed inside: "
)

func TestAccessInEveryOrder(t *testing.T) {
	const x, y, traffic, block = "phone X comes", "phone Y comes", "phone X uses traffic", "the owner blocks phone X"
	const late, extend, mode = "node de1 begins to answer late", "the owner extends the term", "the owner changes the mode of the limit"
	const loses, links = "node de1 loses the link", "node de1 links again"
	starts := []struct {
		name string
		evs  []string
		less int // events after it, fewer than after the others
	}{
		{"phone X in use, half of the traffic gone", []string{x, traffic}, 0},
		{"over the traffic", []string{x, traffic, traffic}, 0},
		{"the term is over", []string{x, "40 days pass"}, 0},
		{"both phones are silent, the term is over", []string{x, "40 days pass", extend, y, "40 days pass"}, 0},
		{"switched off", []string{x, "the owner switches alice off"}, 0},
		{"phone X blocked long ago, a profile lost", []string{x, block, "40 days pass", "40 days pass", "40 days pass", extend, "the groups lose a profile"}, 0},
		{"phone Y took the place of the silent phone X", []string{x, "40 days pass", extend, y}, 0},
		{"phone Y took the place of phone X, a node was out of reach", []string{x, loses, "40 days pass", extend, y}, 0},
		{"both phones are silent, the strict mode", []string{x, "40 days pass", extend, y, "40 days pass", extend, mode, mode}, 0},
		{"a node answers late", []string{x, traffic, late, "the owner moves alice to the other group"}, 0},
		{"a node was out of reach for long, two days ago", []string{x, loses, "40 days pass", extend, y, links, "two days pass"}, 1},
		{"a node was out of reach for an hour, just now", []string{x, "40 days pass", extend, loses, "an hour passes", links, y}, 1},
	}
	storetest.Path(t) // the template database is built before the clock of the orders starts
	var mu sync.Mutex
	landed, searched := map[string]bool{}, 0
	t.Cleanup(func() { // when all the starts are through
		if os.Getenv(orderChild) != "" || searched < len(starts) || accessOrderDepth(t) < 2 { // -run chose some of them, or nothing lands inside another event
			return
		}
		for _, ev := range accessEvents() {
			if ev.outer && !landed[ev.name] {
				t.Errorf("nothing ever landed inside %q", ev.name)
			}
		}
	})
	for _, start := range starts {
		t.Run(start.name, func(t *testing.T) {
			if os.Getenv(orderChild) != "" {
				for name := range searchAccessOrders(t, start.evs, max(1, accessOrderDepth(t)-start.less)) {
					t.Log(orderLanded + name)
				}
				return
			}
			// Each start is a process of its own: SQLite in Go has one lock for all the memory of a process, and four searches in
			// one process were hardly faster than one after another.
			t.Parallel()
			name := strings.Split(t.Name(), "/")
			args := []string{"-test.count=1", "-test.v", "-test.run=^" + name[0] + "$/^" + regexp.QuoteMeta(name[1]) + "$"}
			if end, ok := t.Deadline(); ok { // it ends before this process does, and says where it was
				args = append(args, "-test.timeout="+max(time.Second, time.Until(end)-10*time.Second).String())
			}
			child := exec.CommandContext(t.Context(), orderMust[string](t)(os.Executable()), args...)
			child.Env = append(os.Environ(), orderChild+"=1")
			out, err := child.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			found := map[string]bool{}
			for line := range strings.Lines(string(out)) {
				if _, name, ok := strings.Cut(line, orderLanded); ok {
					found[strings.TrimSpace(name)] = true
				}
			}
			if !strings.Contains(string(out), "orders tried") {
				t.Fatalf("the search did not run:\n%s", out)
			}
			t.Logf("%s", out)
			mu.Lock()
			defer mu.Unlock()
			searched++
			maps.Copy(landed, found)
		})
	}
}

// accessStep is an event, or an event and the one that lands in it.
type accessStep struct{ ev, in *accessEvent }

func (s accessStep) name() string {
	if s.in == nil {
		return s.ev.name
	}
	return s.ev.name + ", and between its read and its write " + s.in.name
}

// searchAccessOrders returns the events that another one landed inside.
func searchAccessOrders(t *testing.T, start []string, depth int) map[string]bool {
	evs, tried, failures := accessEvents(), 0, map[string]bool{}
	seen, landed := map[string]bool{}, map[string]bool{}
	type found struct {
		path []accessStep
		cost int
		next []*accessEvent
	}
	var base *accessBase
	noPlace := false // the last order tried to land inside a call that writes nothing
	try := func(path []accessStep, cost int) []found {
		tried++
		time.Sleep(time.Second)
		w := newAccessWorld(base)
		defer w.close()
		var names []string
		play := func(s accessStep) bool {
			names = append(names, s.name())
			if s.in != nil {
				w.afterCut = func() {
					if s.in.can(w) {
						s.in.do(w)
						landed[s.ev.name] = true
					}
				}
			}
			w.play(*s.ev)
			if s.in != nil && w.afterCut != nil { // the call wrote nothing: there is no such place
				w.afterCut, noPlace = nil, true
				return false
			}
			return true
		}
		w.replays = len(path) > 0
		w.starting = true
		for _, name := range start {
			i := slices.IndexFunc(evs, func(e accessEvent) bool { return e.name == name })
			if i < 0 || !evs[i].can(w) {
				t.Fatalf("the start cannot do %q", name)
			}
			play(accessStep{ev: &evs[i]})
		}
		w.starting = false
		for i, s := range path {
			w.replays = i < len(path)-1
			if len(w.broken) == 0 && !play(s) {
				return nil
			}
		}
		f := found{path: path, cost: cost}
		if len(w.broken) == 0 {
			state := w.state()
			if seen[state] {
				return nil
			}
			seen[state] = true
			for i := range evs {
				if evs[i].can(w) {
					f.next = append(f.next, &evs[i])
				}
			}
			w.settle()
		}
		if len(w.broken) > 0 {
			failures[strings.Join(w.broken, "; ")+"\n  "+strings.Join(names, "\n  ")] = true
			return nil
		}
		return []found{f}
	}
	expand := func(f found) (out []found) {
		for _, ev := range f.next {
			if f.cost+1 <= depth {
				out = append(out, try(append(slices.Clone(f.path), accessStep{ev: ev}), f.cost+1)...)
			}
			if !ev.outer || f.cost+2 > depth {
				continue
			}
			for _, in := range f.next {
				if in.inner && in != ev {
					noPlace = false
					out = append(out, try(append(slices.Clone(f.path), accessStep{ev, in}), f.cost+2)...)
					if noPlace { // nor is there one for the other events: the call is the same up to its first write
						break
					}
				}
			}
		}
		return out
	}
	var queue []found
	for tried == 0 || len(queue) > 0 {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(time.Until(accessOrderStart))
			base = newAccessBase(t)
			if tried == 0 {
				queue = try(nil, 0)
			}
			for len(queue) > 0 && time.Now().Before(accessOrderEnd) {
				queue = append(queue[1:], expand(queue[0])...)
			}
		})
	}
	for _, f := range slices.Sorted(maps.Keys(failures)) {
		t.Error(f)
	}
	t.Logf("%d orders tried, %d states", tried, len(seen))
	return landed
}
