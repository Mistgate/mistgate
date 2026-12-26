package update

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The order check of the agent rollout: the real Service on a real database, two nodes and a clock played by the test. It
// tries every order of orderDepth events after each start, looks at the rules after every event, and then lets the nodes
// answer and the time pass: the rollout must come to an end or stand paused with a reason. A state seen before is not
// expanded again. MISTGATE_ORDER_DEPTH goes deeper than the usual run.

func orderDepth(t *testing.T) int {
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

// orderCall is a command a node has not answered yet.
type orderCall struct {
	node, rollout string
	rollback      bool
	reply         chan orderReply
}

type orderReply struct {
	res *agentv1.CommandResult
	err error
}

type orderWorld struct {
	*env
	nodes     []string
	calls     []*orderCall // of the running panel, oldest first
	dead      []*orderCall // of a panel that was restarted: nobody hears the answer
	sent      map[string]int
	was       map[string]store.StepRow    // rollout/node -> the step as last seen
	ro        map[string]store.RolloutRow // the rollouts as last seen
	order     []string                    // the rollout ids, oldest first
	resumed   map[string]bool             // the owner resumed the rollout after its canary went wrong
	rolled    map[string]int              // rollout/node -> rollbacks sent by the running panel
	committed map[string]time.Time        // when the node last kept its new build
	paused    bool                        // the owner paused in the middle of this pass
	cancelled map[string]bool             // the owner cancelled it and was not refused
	late      bool                        // the answer just given was to a command of an older rollout
	broken    []string
}

// orderBase is the database every order of a test starts from. Opening one takes ten times longer than playing an order, so
// one serves them all: wipe empties the tables that were empty when it was made.
type orderBase struct {
	*env
	usedSQL string // names the tables that have rows now and had none at the start
	start   time.Time
}

// ids are the rows of a rollout table; its name is one of two, never a caller's text.
func (e *env) ids(table string) (ids []string) {
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT id FROM `+table)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			e.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func newOrderBase(t *testing.T) *orderBase {
	b := &orderBase{env: newEnv(t)}
	b.start = b.clk.Now()
	b.exec(`PRAGMA synchronous = OFF`) // nothing here outlives the test
	b.defaultBundle()
	rows, err := b.st.R.QueryContext(b.ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	var all, empty []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		all = append(all, name)
	}
	rows.Close()
	for _, name := range all {
		var n int
		if err := b.st.R.QueryRowContext(b.ctx, `SELECT count(*) FROM "`+name+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			empty = append(empty, `SELECT '`+name+`' WHERE EXISTS (SELECT 1 FROM "`+name+`")`)
		}
	}
	b.usedSQL = strings.Join(empty, " UNION ALL ")
	return b
}

// wipe empties the tables the last order wrote to. One statement finds them: a DELETE from each of the rest costs more than an order.
func (b *orderBase) wipe() {
	var used []string
	rows, err := b.st.R.QueryContext(b.ctx, b.usedSQL)
	if err != nil {
		b.t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			b.t.Fatal(err)
		}
		used = append(used, name)
	}
	rows.Close()
	tx, err := b.st.W.BeginTx(b.ctx, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(b.ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		b.t.Fatal(err)
	}
	for _, name := range used {
		if _, err := tx.ExecContext(b.ctx, `DELETE FROM "`+name+`"`); err != nil {
			b.t.Fatalf("empty %s: %v", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.t.Fatal(err)
	}
}

// fresh is an empty panel on the shared database, at the same moment every time.
func (b *orderBase) fresh() *env {
	b.wipe()
	e := *b.env
	e.fl, e.hl, e.clk, e.built = newFakeFleet(), newFakeHealth(), &clock{t: b.start}, map[string]int64{}
	e.s = e.newService(e.pub)
	e.s.rescan()
	return &e
}

func newOrderWorld(b *orderBase) *orderWorld {
	w := &orderWorld{env: b.fresh(), sent: map[string]int{}, was: map[string]store.StepRow{}, ro: map[string]store.RolloutRow{}, resumed: map[string]bool{}, cancelled: map[string]bool{},
		rolled: map[string]int{}, committed: map[string]time.Time{}}
	w.nodes = []string{w.addNode("de1", nodeOpts{}), w.addNode("nl1", nodeOpts{online: 1})}
	command := func(rollback bool) func(string) (*agentv1.CommandResult, error) {
		return func(node string) (*agentv1.CommandResult, error) {
			c := &orderCall{node: node, rollback: rollback, reply: make(chan orderReply, 1)}
			w.fl.mu.Lock()
			w.calls = append(w.calls, c)
			w.fl.mu.Unlock()
			r := <-c.reply
			return r.res, r.err
		}
	}
	w.fl.onUpdate, w.fl.onRollback = command(false), command(true)
	return w
}

// close lets every command goroutine go: the bubble of a test ends only without them.
func (w *orderWorld) close() {
	for range 20 {
		for _, c := range append(w.calls, w.dead...) {
			c.reply <- orderReply{err: connect.NewError(connect.CodeCanceled, errors.New("the end"))}
		}
		w.calls, w.dead = nil, nil
		synctest.Wait()
		if len(w.calls) == 0 {
			return
		}
	}
}

func (w *orderWorld) faults() []string { return w.broken }

func (w *orderWorld) bad(format string, args ...any) {
	w.broken = append(w.broken, fmt.Sprintf(format, args...))
}

func (w *orderWorld) active() (store.RolloutRow, bool) {
	ro, err := w.st.ActiveRollout(w.ctx)
	return ro, err == nil
}

func (w *orderWorld) cancel(s *Service) {
	ro, ok := w.active()
	if _, err := s.cancel(w.ctx, ""); err == nil {
		w.cancelled[ro.ID] = true
	} else if ok {
		w.bad("the owner may not cancel: %v", err)
	}
}

// call is the oldest unanswered command of the node.
func (w *orderWorld) call(node string) int {
	return slices.IndexFunc(w.calls, func(c *orderCall) bool { return c.node == node })
}

func (w *orderWorld) answer(node string, r orderReply) {
	i := w.call(node)
	c := w.calls[i]
	w.calls = slices.Delete(w.calls, i, i+1)
	ro, ok := w.active()
	w.late = ok && c.rollout != ro.ID
	c.reply <- r
}

// healthy: the node serves its people on the build it runs and keeps it.
func (w *orderWorld) healthy(node string) {
	w.hl.set(node, 1, 1, 0)
	w.commit(node)
	w.committed[node] = w.clk.Now()
}

func (w *orderWorld) updated(node string) bool { return w.sent[node] > 0 }

func (w *orderWorld) built(node string) int64 {
	n, err := w.st.Node(w.ctx, node)
	if err != nil {
		w.t.Fatal(err)
	}
	return n.AgentBuilt
}

func (w *orderWorld) online(node string) bool {
	w.fl.mu.Lock()
	defer w.fl.mu.Unlock()
	return w.fl.live[node]
}

// midPass plays a pass and lets a second panel on the same database (the edge has several) act in the middle of it.
func (w *orderWorld) midPass(act func(s *Service)) {
	other := w.newService(w.pub)
	done := false
	w.fl.mu.Lock()
	w.fl.afterLive = func(f *fakeFleet) {
		if done {
			return
		}
		done = true
		f.mu.Unlock() // the owner's call may look at the fleet itself
		act(other)
		f.mu.Lock()
	}
	w.fl.mu.Unlock()
	w.s.tick(w.ctx)
	w.fl.mu.Lock()
	w.fl.afterLive = nil
	w.fl.mu.Unlock()
}

type orderEvent[W any] struct {
	name string
	can  func(w W) bool
	do   func(w W)
}

// orderPlayed is what the search needs of a world: play an event under the rules, name the state, let it end.
type orderPlayed[W any] interface {
	play(orderEvent[W])
	state() string
	settle()
	faults() []string
	close()
}

type orderStart struct {
	name string
	evs  []string
}

func orderEvents(nodes ...string) []orderEvent[*orderWorld] {
	running := func(status string) func(*orderWorld) bool {
		return func(w *orderWorld) bool { ro, ok := w.active(); return ok && (status == "" || ro.Status == status) }
	}
	evs := []orderEvent[*orderWorld]{
		{name: "pass", can: running(""), do: func(w *orderWorld) { w.s.tick(w.ctx) }},
		{name: "time passes", can: running(""), do: func(w *orderWorld) { w.clk.Advance(20 * time.Minute) }},
		{name: "owner pauses", can: running(store.RolloutRunning), do: func(w *orderWorld) { _, _ = w.s.pauseByOwner(w.ctx, "") }},
		{name: "owner resumes", can: running(store.RolloutPaused), do: func(w *orderWorld) {
			ro, _ := w.active()
			first := w.was[ro.ID+"/"+w.nodes[0]].State
			if _, err := w.s.resume(w.ctx, ""); err == nil && (first == store.StepFailed || first == store.StepRolledBack) {
				w.resumed[ro.ID] = true
			}
		}},
		{name: "owner cancels", can: running(""), do: func(w *orderWorld) { w.cancel(w.s) }},
		{name: "owner starts another", can: func(*orderWorld) bool { return true }, do: func(w *orderWorld) { _, _ = w.s.start(w.ctx, w.nodes, 0) }},
		{name: "panel restarts", can: running(""), do: func(w *orderWorld) {
			w.dead, w.calls = append(w.dead, w.calls...), nil
			clear(w.rolled) // it does not know of a rollback the old one sent
			w.restart()
		}},
		{name: "owner pauses in the middle of a pass", can: running(store.RolloutRunning), do: func(w *orderWorld) {
			w.midPass(func(s *Service) {
				_, err := s.pauseByOwner(w.ctx, "")
				w.paused = err == nil
			})
		}},
		{name: "owner cancels in the middle of a pass", can: running(""), do: func(w *orderWorld) {
			w.midPass(w.cancel)
		}},
	}
	for _, node := range nodes {
		name := strings.TrimPrefix(node, "nod_")
		waits := func(w *orderWorld) bool { return w.call(node) >= 0 }
		evs = append(evs,
			orderEvent[*orderWorld]{name: name + " accepts", can: waits, do: func(w *orderWorld) { w.answer(node, orderReply{res: okResult()}) }},
			orderEvent[*orderWorld]{name: name + " refuses", can: waits, do: func(w *orderWorld) {
				w.answer(node, orderReply{res: &agentv1.CommandResult{Error: "hash_mismatch"}})
			}},
			orderEvent[*orderWorld]{name: "the answer of " + name + " is lost", can: waits, do: func(w *orderWorld) {
				w.answer(node, orderReply{err: connect.NewError(connect.CodeUnavailable, errors.New("stream closed"))})
			}},
			orderEvent[*orderWorld]{name: name + " does not answer in time", can: waits, do: func(w *orderWorld) {
				w.answer(node, orderReply{err: connect.NewError(connect.CodeDeadlineExceeded, errors.New("no answer"))})
			}},
			orderEvent[*orderWorld]{name: name + " is back with the new build", can: func(w *orderWorld) bool { return w.updated(node) && (w.built(node) < newBuilt || !w.online(node)) },
				do: func(w *orderWorld) { w.upgrade(node) }},
			orderEvent[*orderWorld]{name: name + " is back with the old build", can: func(w *orderWorld) bool { return w.updated(node) && (w.built(node) == newBuilt || !w.online(node)) },
				do: func(w *orderWorld) {
					lu := store.LastUpdateRow{Outcome: "rolled_back", Reason: "not_confirmed", ToVersion: "0.2.0-new", ToBuilt: newBuilt, AtUnix: w.clk.Now().Unix()}
					w.hello(node, "0.1.0-old", oldBuilt, []string{"doctor/1", agentcap.Update, agentcap.UpdateGuard}, lu.JSON())
				}},
			orderEvent[*orderWorld]{name: name + " is gone", can: func(w *orderWorld) bool { return w.online(node) }, do: func(w *orderWorld) { w.drop(node) }},
			orderEvent[*orderWorld]{name: name + " is healthy", can: func(w *orderWorld) bool { return w.updated(node) }, do: func(w *orderWorld) { w.healthy(node) }},
			orderEvent[*orderWorld]{name: name + " fails its checks", can: func(w *orderWorld) bool { return w.updated(node) }, do: func(w *orderWorld) { w.hl.set(node, 1, 0, 1) }},
		)
	}
	return evs
}

// play does one event and looks at the rules.
func (w *orderWorld) play(ev orderEvent[*orderWorld]) {
	before, wasActive := w.active()
	ev.do(w)
	synctest.Wait()
	w.check(ev, before, wasActive)
	synctest.Wait()
}

func (w *orderWorld) check(ev orderEvent[*orderWorld], before store.RolloutRow, wasActive bool) {
	ids := w.ids("update_rollout")
	live := 0
	now := map[string]store.StepRow{}
	for _, id := range ids {
		ro, err := w.st.Rollout(w.ctx, id)
		if err != nil {
			w.t.Fatal(err)
		}
		if ro.Active() {
			live++
		}
		if !slices.Contains(w.order, id) {
			w.order = append(w.order, id)
		}
		steps, err := w.st.RolloutSteps(w.ctx, id)
		if err != nil {
			w.t.Fatal(err)
		}
		old, seen := w.ro[id]
		if seen && !old.Active() && (ro.Status != old.Status || ro.FinishedAt != old.FinishedAt) {
			w.bad("an ended rollout changed from %s to %s", old.Status, ro.Status)
		}
		if ro.Status == store.RolloutPaused && ro.PauseKey == "" {
			w.bad("paused without a reason")
		}
		if seen && old.Status == store.RolloutPaused && ro.Status == store.RolloutPaused && ro.PauseKey != old.PauseKey &&
			ro.PauseKey != pauseCancelWait && old.PauseKey != pauseOwner {
			w.bad("the pause %s was replaced by %s", old.PauseKey, ro.PauseKey)
		}
		if seen && !w.cancelled[id] {
			if why := pauseBroken(ev.name, old.Status, old.PauseKey, ro.Status, ro.PauseKey); why != "" {
				w.bad("%s", why)
			}
		}
		if w.cancelled[id] && ro.Status != store.RolloutCancelled && (ro.Status != store.RolloutPaused || ro.PauseKey != pauseCancelWait) {
			w.bad("the owner cancelled, and the rollout is %s %s", ro.Status, ro.PauseKey)
		}
		if key := ro.PauseKey; ro.Status == store.RolloutPaused && key != pauseOwner && key != pauseCancelWait &&
			!slices.ContainsFunc(steps, func(x store.StepRow) bool { return x.State == store.StepFailed || x.State == store.StepRolledBack }) {
			w.bad("paused for %s and no step failed", key)
		}
		for _, x := range steps {
			key := id + "/" + x.NodeID
			now[key] = x
			if w.cancelled[id] && x.State == store.StepPending {
				w.bad("the owner cancelled, and %s is queued", x.NodeName)
			}
			if o := w.was[key]; w.late && (x.State != o.State || !x.AckedAt.Equal(o.AckedAt)) {
				w.bad("an answer to the rollout before moved the step of %s from %s to %s", x.NodeName, o.State, x.State)
			}
			if o, ok := w.was[key]; ok && o.Decided() && (x.State != o.State || x.ErrorKey != o.ErrorKey) {
				w.bad("the decided step of %s changed from %s to %s", x.NodeName, o.State, x.State)
			}
		}
		w.ro[id] = ro
	}
	if live > 1 {
		w.bad("%d rollouts are active", live)
	}
	if got := w.ro[before.ID]; w.paused && (got.Status != store.RolloutPaused || got.PauseKey != pauseOwner) { // it was made in this pass, and stays
		w.bad("the owner's pause was replaced by %s %s", got.Status, got.PauseKey)
	}
	// the commands sent by this event
	for i, c := range w.calls {
		if c.rollout != "" {
			continue
		}
		ro, ok := w.active()
		if !ok {
			w.bad("a command went to %s and no rollout is active", c.node)
			ro.ID = "none"
		}
		w.calls[i].rollout = ro.ID
		key := ro.ID + "/" + c.node
		if c.rollback {
			if o := w.was[key]; o.State != store.StepSent && o.State != store.StepGating {
				w.bad("%s was told to roll back out of step %q", c.node, o.State)
			}
			if w.rolled[key]++; w.rolled[key] > 1 {
				w.bad("%s was told to roll back twice", c.node)
			}
			continue
		}
		w.sent[c.node]++
		w.sent[key]++
		if w.sent[key] > 1 {
			w.bad("%s got the update twice", c.node)
		}
		if wasActive && before.Status == store.RolloutPaused && before.ID == ro.ID && ro.Status == store.RolloutPaused {
			w.bad("%s got the update while the rollout was paused", c.node)
		}
		if w.cancelled[ro.ID] {
			w.bad("%s got the update after the owner cancelled", c.node)
		}
		if c.node == w.nodes[1] {
			first, listed := now[ro.ID+"/"+w.nodes[0]]
			switch {
			case listed && !first.Decided():
				w.bad("%s got the update before the canary was decided", c.node)
			case listed && (first.State == store.StepFailed || first.State == store.StepRolledBack) && !w.resumed[ro.ID]:
				w.bad("%s got the update after the canary failed", c.node)
			}
		}
	}
	w.was, w.late, w.paused = now, false, false
}

// pauseBroken: only the owner pauses for the owner and lets a paused rollout go on, and a pause nobody cancelled is not ended by
// itself. It is the rule of both rollouts.
func pauseBroken(event, oldStatus, oldKey, status, key string) string {
	switch {
	case oldStatus == store.RolloutPaused && status == store.RolloutRunning && !strings.Contains(event, "resumes"):
		return "the paused rollout went on without the owner"
	case oldStatus == store.RolloutPaused && status != store.RolloutPaused && status != store.RolloutRunning:
		return "the paused rollout ended without the owner as " + status
	case key == pauseOwner && oldKey != pauseOwner && !strings.Contains(event, "pauses"):
		return "paused for the owner, who did not pause"
	}
	return ""
}

// settle lets the nodes answer and the time pass, and wants an end or a pause with a reason.
func (w *orderWorld) settle() {
	for range 12 {
		if _, ok := w.active(); !ok {
			break
		}
		for _, node := range w.nodes {
			for w.call(node) >= 0 {
				rollback := w.calls[w.call(node)].rollback
				w.play(orderEvent[*orderWorld]{name: "the node answers", do: func(w *orderWorld) { w.answer(node, orderReply{res: okResult()}) }})
				if rollback {
					w.hello(node, "0.1.0-old", oldBuilt, []string{"doctor/1", agentcap.Update, agentcap.UpdateGuard}, "")
				} else {
					w.upgrade(node)
				}
			}
			if w.updated(node) && w.online(node) {
				w.healthy(node)
			}
		}
		w.play(orderEvent[*orderWorld]{name: "pass", do: func(w *orderWorld) { w.s.tick(w.ctx) }})
		w.clk.Advance(4 * time.Minute)
	}
	if ro, ok := w.active(); ok {
		if ro.Status != store.RolloutPaused || ro.PauseKey == pauseCancelWait {
			w.bad("the nodes answered, the time passed, and the rollout is still %s %s", ro.Status, ro.PauseKey)
		}
		if _, err := w.s.cancel(w.ctx, ""); err != nil {
			w.bad("a rollout that stands cannot be cancelled: %v", err)
		}
		synctest.Wait()
		if ro, ok := w.active(); ok {
			w.bad("cancelled with nothing in flight and still %s %s", ro.Status, ro.PauseKey)
		}
	}
	if err := w.s.beginPanelUpdate(w.ctx); err != nil {
		w.bad("the rollout is over and the panel may not be updated: %v", err)
	}
}

// state is what the next events depend on. Ids and absolute times are left out.
func (w *orderWorld) state() string {
	var b strings.Builder
	now := w.clk.Now()
	ago := func(t time.Time) string {
		if t.IsZero() || t.Unix() == 0 {
			return "-"
		}
		return now.Sub(t).String()
	}
	for _, id := range w.order {
		ro := w.ro[id]
		fmt.Fprintf(&b, "%s %s %v %v|", ro.Status, ro.PauseKey, w.resumed[id], w.cancelled[id])
		if !ro.Active() {
			for _, n := range w.nodes {
				fmt.Fprintf(&b, "%d ", w.sent[id+"/"+n])
			}
			continue
		}
		for _, n := range w.nodes {
			x := w.was[id+"/"+n]
			fmt.Fprintf(&b, "%s %s sent %s acked %s back %s ×%d rolled %d|", x.State, x.ErrorKey, ago(x.SentAt), ago(x.AckedAt), ago(x.ReconnectedAt), w.sent[id+"/"+n], w.rolled[id+"/"+n])
		}
	}
	for _, n := range w.nodes {
		row, err := w.st.Node(w.ctx, n)
		if err != nil {
			w.t.Fatal(err)
		}
		lu, ok := row.LastUpdate()
		fmt.Fprintf(&b, "\n%s %v %d last %v %s %s checks %d/%d/%d", n, w.online(n), row.AgentBuilt, ok, lu.Outcome, ago(time.Unix(lu.AtUnix, 0)), w.hl.probeable[n], w.hl.ok[n], w.hl.failed[n])
		fmt.Fprintf(&b, " committed %s", ago(w.committed[n]))
		fmt.Fprintf(&b, " inflight %v orphan %v failing %s", w.s.inflight[n], w.s.orphans[n], ago(w.s.failing[n]))
	}
	for _, c := range w.calls {
		fmt.Fprintf(&b, "\nwaits %s %v of rollout %d", c.node, c.rollback, slices.Index(w.order, c.rollout))
	}
	return b.String()
}

func TestAgentRolloutInEveryOrder(t *testing.T) {
	sent := []string{"owner starts another", "pass"}
	gate := append(slices.Clone(sent), "de1 accepts", "de1 is back with the new build", "pass")
	second := append(slices.Clone(gate), "de1 is healthy", "pass")
	late := append(slices.Clone(sent), "de1 is gone", "de1 is back with the old build", "pass", "owner cancels", "owner starts another", "pass")
	inEveryOrder(t, newOrderWorld, orderEvents("nod_de1", "nod_nl1"), []orderStart{
		{"just started", sent[:1]},
		{"the canary has the command", sent},
		{"the canary is being checked", gate},
		{"the canary is told to roll back", append(slices.Clone(gate), "time passes", "pass")},
		{"the canary is healthy", second[:len(second)-1]},
		{"the last node has the command", second},
		{"the canary owes an answer to the rollout before", late},
	})
}

// inEveryOrder plays every order of events after each start and reports the ones that break a rule.
func inEveryOrder[W orderPlayed[W]](t *testing.T, world func(*orderBase) W, evs []orderEvent[W], starts []orderStart) {
	depth := orderDepth(t)
	for _, start := range starts {
		t.Run(start.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { searchOrders(t, world, evs, start.evs, depth) })
		})
	}
}

func searchOrders[W orderPlayed[W]](t *testing.T, world func(*orderBase) W, evs []orderEvent[W], start []string, depth int) {
	base, tried, failures := newOrderBase(t), 0, 0
	seen := map[string]bool{}
	type found struct{ path, next []orderEvent[W] }
	// try plays the start and the path. It returns the events possible after them, nil when the state was seen before.
	try := func(path []orderEvent[W]) []found {
		tried++
		w := world(base)
		defer w.close()
		for _, name := range start {
			i := slices.IndexFunc(evs, func(e orderEvent[W]) bool { return e.name == name })
			if i < 0 || !evs[i].can(w) {
				t.Fatalf("the start cannot do %q", name)
			}
			w.play(evs[i])
		}
		for _, ev := range path {
			w.play(ev)
		}
		state := w.state()
		if len(w.faults()) == 0 && seen[state] {
			return nil
		}
		seen[state] = true
		f := found{path: path}
		for _, ev := range evs {
			if ev.can(w) {
				f.next = append(f.next, ev)
			}
		}
		if len(w.faults()) == 0 {
			w.settle()
		}
		if broken := w.faults(); len(broken) > 0 {
			names := slices.Clone(start)
			for _, ev := range path {
				names = append(names, ev.name)
			}
			t.Errorf("%s\n  %s", strings.Join(broken, "; "), strings.Join(names, "\n  "))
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
