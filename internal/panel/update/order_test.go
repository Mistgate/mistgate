package update

import (
	"cmp"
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
		return 3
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
	cancelled map[string]bool             // the owner cancelled it and was not refused
	broken    []string
}

// orderBase is the database every order of a test starts from. Opening one takes ten times longer than playing an order, so
// one serves them all: wipe empties the tables that were empty when it was made.
type orderBase struct {
	*env
	tables []string
	start  time.Time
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
	var all []string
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
			b.tables = append(b.tables, name)
		}
	}
	return b
}

func (b *orderBase) wipe() {
	tx, err := b.st.W.BeginTx(b.ctx, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(b.ctx, `PRAGMA defer_foreign_keys = ON`); err != nil {
		b.t.Fatal(err)
	}
	for _, name := range b.tables {
		if _, err := tx.ExecContext(b.ctx, `DELETE FROM "`+name+`"`); err != nil {
			b.t.Fatalf("empty %s: %v", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		b.t.Fatal(err)
	}
}

func newOrderWorld(b *orderBase) *orderWorld {
	b.wipe()
	e := *b.env
	e.fl, e.hl, e.clk, e.built = newFakeFleet(), newFakeHealth(), &clock{t: b.start}, map[string]int64{}
	e.s = e.newService(e.pub)
	w := &orderWorld{env: &e, sent: map[string]int{}, was: map[string]store.StepRow{}, ro: map[string]store.RolloutRow{}, resumed: map[string]bool{}, cancelled: map[string]bool{}}
	w.s.rescan()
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

func (w *orderWorld) bad(format string, args ...any) {
	w.broken = append(w.broken, fmt.Sprintf(format, args...))
}

func (w *orderWorld) active() (store.RolloutRow, bool) {
	ro, err := w.st.ActiveRollout(w.ctx)
	return ro, err == nil
}

func (w *orderWorld) cancel(s *Service) {
	if ro, err := s.cancel(w.ctx, ""); err == nil {
		w.cancelled[ro.ID] = true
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
	c.reply <- r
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

// other is a second panel on the same database (the edge has several): it acts in the middle of a pass of the first.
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

type orderEvent struct {
	name string
	can  func(w *orderWorld) bool
	do   func(w *orderWorld)
	mid  bool // it happens inside a pass
}

func orderEvents(nodes ...string) []orderEvent {
	running := func(status string) func(*orderWorld) bool {
		return func(w *orderWorld) bool { ro, ok := w.active(); return ok && (status == "" || ro.Status == status) }
	}
	evs := []orderEvent{
		{name: "pass", can: running(""), do: func(w *orderWorld) { w.s.tick(w.ctx) }},
		{name: "time passes", can: running(""), do: func(w *orderWorld) { w.clk.Advance(20 * time.Minute) }},
		{name: "owner pauses", can: running(store.RolloutRunning), do: func(w *orderWorld) { _, _ = w.s.pauseByOwner(w.ctx, "") }},
		{name: "owner resumes", can: running(store.RolloutPaused), do: func(w *orderWorld) {
			ro, _ := w.active()
			if _, err := w.s.resume(w.ctx, ""); err == nil {
				w.resumed[ro.ID] = true
			}
		}},
		{name: "owner cancels", can: running(""), do: func(w *orderWorld) { w.cancel(w.s) }},
		{name: "owner starts another", can: func(*orderWorld) bool { return true }, do: func(w *orderWorld) { _, _ = w.s.start(w.ctx, w.nodes, 0) }},
		{name: "panel restarts", can: running(""), do: func(w *orderWorld) {
			w.dead, w.calls = append(w.dead, w.calls...), nil
			w.restart()
		}},
		{name: "owner pauses in the middle of a pass", mid: true, can: running(store.RolloutRunning), do: func(w *orderWorld) {
			w.midPass(func(s *Service) { _, _ = s.pauseByOwner(w.ctx, "") })
		}},
		{name: "owner cancels in the middle of a pass", mid: true, can: running(""), do: func(w *orderWorld) {
			w.midPass(w.cancel)
		}},
	}
	for _, node := range nodes {
		name := strings.TrimPrefix(node, "nod_")
		waits := func(w *orderWorld) bool { return w.call(node) >= 0 }
		evs = append(evs,
			orderEvent{name: name + " accepts", can: waits, do: func(w *orderWorld) { w.answer(node, orderReply{res: okResult()}) }},
			orderEvent{name: name + " refuses", can: waits, do: func(w *orderWorld) {
				w.answer(node, orderReply{res: &agentv1.CommandResult{Error: "hash_mismatch"}})
			}},
			orderEvent{name: "the answer of " + name + " is lost", can: waits, do: func(w *orderWorld) {
				w.answer(node, orderReply{err: connect.NewError(connect.CodeUnavailable, errors.New("stream closed"))})
			}},
			orderEvent{name: name + " is back with the new build", can: func(w *orderWorld) bool { return w.updated(node) && (w.built(node) < newBuilt || !w.online(node)) },
				do: func(w *orderWorld) { w.upgrade(node) }},
			orderEvent{name: name + " is back with the old build", can: func(w *orderWorld) bool { return w.updated(node) && (w.built(node) == newBuilt || !w.online(node)) },
				do: func(w *orderWorld) {
					lu := store.LastUpdateRow{Outcome: "rolled_back", Reason: "not_confirmed", ToVersion: "0.2.0-new", ToBuilt: newBuilt, AtUnix: w.clk.Now().Unix()}
					w.hello(node, "0.1.0-old", oldBuilt, []string{"doctor/1", agentcap.Update, agentcap.UpdateGuard}, lu.JSON())
				}},
			orderEvent{name: name + " is gone", can: func(w *orderWorld) bool { return w.online(node) }, do: func(w *orderWorld) { w.drop(node) }},
			orderEvent{name: name + " is healthy", can: func(w *orderWorld) bool { return w.updated(node) }, do: func(w *orderWorld) { w.hl.set(node, 1, 1, 0); w.commit(node) }},
			orderEvent{name: name + " fails its checks", can: func(w *orderWorld) bool { return w.updated(node) }, do: func(w *orderWorld) { w.hl.set(node, 1, 0, 1) }},
		)
	}
	return evs
}

// play does one event and looks at the rules.
func (w *orderWorld) play(ev orderEvent) {
	before, wasActive := w.active()
	sent := len(w.fl.sent()) + len(w.fl.rolledBack())
	ev.do(w)
	synctest.Wait()
	w.check(ev, before, wasActive, sent)
	synctest.Wait()
}

func (w *orderWorld) check(ev orderEvent, before store.RolloutRow, wasActive bool, sentBefore int) {
	var ids []string
	rows, err := w.st.R.QueryContext(w.ctx, `SELECT id FROM update_rollout`)
	if err != nil {
		w.t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			w.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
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
		if w.cancelled[id] && ro.Status != store.RolloutCancelled && (ro.Status != store.RolloutPaused || ro.PauseKey != pauseCancelWait) {
			w.bad("the owner cancelled, and the rollout is %s %s", ro.Status, ro.PauseKey)
		}
		for _, x := range steps {
			key := id + "/" + x.NodeID
			now[key] = x
			if o, ok := w.was[key]; ok && o.Decided() && (x.State != o.State || x.ErrorKey != o.ErrorKey) {
				w.bad("the decided step of %s changed from %s to %s", x.NodeName, o.State, x.State)
			}
		}
		w.ro[id] = ro
	}
	if live > 1 {
		w.bad("%d rollouts are active", live)
	}
	if ev.mid && wasActive { // what the owner did in the middle of the pass stays
		got := w.ro[before.ID]
		if strings.Contains(ev.name, "pauses") && got.Status == store.RolloutPaused && got.PauseKey != pauseOwner {
			w.bad("the owner's pause was replaced by %s", got.PauseKey)
		}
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
	if got := len(w.fl.sent()) + len(w.fl.rolledBack()); got != sentBefore && !slices.ContainsFunc(w.calls, func(c *orderCall) bool { return c.rollout != "" }) {
		w.bad("a command was sent and is not waited for")
	}
	w.was = now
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
				w.answer(node, orderReply{res: okResult()})
				synctest.Wait()
				if rollback {
					w.hello(node, "0.1.0-old", oldBuilt, []string{"doctor/1", agentcap.Update, agentcap.UpdateGuard}, "")
				} else {
					w.upgrade(node)
				}
			}
			if w.updated(node) && w.online(node) {
				w.hl.set(node, 1, 1, 0)
				w.commit(node)
			}
		}
		w.play(orderEvent{name: "pass", do: func(w *orderWorld) { w.s.tick(w.ctx) }})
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
		if t.IsZero() {
			return "-"
		}
		return now.Sub(t).String()
	}
	for _, id := range w.order {
		ro := w.ro[id]
		fmt.Fprintf(&b, "%s %s %v|", ro.Status, ro.PauseKey, w.resumed[id])
		if !ro.Active() {
			for _, n := range w.nodes {
				fmt.Fprintf(&b, "%d ", w.sent[id+"/"+n])
			}
			continue
		}
		for _, n := range w.nodes {
			x := w.was[id+"/"+n]
			fmt.Fprintf(&b, "%s %s sent %s acked %s back %s ×%d|", x.State, x.ErrorKey, ago(x.SentAt), ago(x.AckedAt), ago(x.ReconnectedAt), w.sent[id+"/"+n])
		}
	}
	for _, n := range w.nodes {
		row, err := w.st.Node(w.ctx, n)
		if err != nil {
			w.t.Fatal(err)
		}
		lu, ok := row.LastUpdate()
		fmt.Fprintf(&b, "\n%s %v %d last %v %s %s checks %d/%d/%d", n, w.online(n), row.AgentBuilt, ok, lu.Outcome, ago(time.Unix(lu.AtUnix, 0)), w.hl.probeable[n], w.hl.ok[n], w.hl.failed[n])
		if w.updated(n) {
			committed, _ := w.st.NodeEventSince(w.ctx, n, "update_committed", w.was[cmp.Or(w.last(), "")+"/"+n].SentAt, newBuilt)
			fmt.Fprintf(&b, " committed %v", committed)
		}
		fmt.Fprintf(&b, " inflight %v orphan %v failing %s", w.s.inflight[n], w.s.orphans[n], ago(w.s.failing[n]))
	}
	for _, c := range w.calls {
		fmt.Fprintf(&b, "\nwaits %s %v of rollout %d", c.node, c.rollback, slices.Index(w.order, c.rollout))
	}
	return b.String()
}

func (w *orderWorld) last() string {
	if len(w.order) == 0 {
		return ""
	}
	return w.order[len(w.order)-1]
}

func TestAgentRolloutInEveryOrder(t *testing.T) {
	evs := orderEvents("nod_de1", "nod_nl1")
	find := func(name string) orderEvent {
		i := slices.IndexFunc(evs, func(e orderEvent) bool { return e.name == name })
		if i < 0 {
			t.Fatalf("no event %q", name)
		}
		return evs[i]
	}
	sent := []string{"owner starts another", "pass"}
	gate := append(slices.Clone(sent), "de1 accepts", "de1 is back with the new build", "pass")
	second := append(slices.Clone(gate), "de1 is healthy", "pass")
	starts := []struct {
		name string
		evs  []string
	}{
		{"just started", sent[:1]},
		{"the canary has the command", sent},
		{"the canary is being checked", gate},
		{"the last node has the command", second},
	}
	depth := orderDepth(t)
	for _, start := range starts {
		t.Run(start.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				base, runs := newOrderBase(t), 0
				seen := map[string]bool{}
				// try plays the start and the path, and returns the state it ends in and the events possible there.
				try := func(path []orderEvent) (state string, next []orderEvent, broken []string) {
					runs++
					{
						w := newOrderWorld(base)
						defer w.close()
						for _, name := range start.evs {
							ev := find(name)
							if !ev.can(w) {
								t.Fatalf("the start cannot do %q", name)
							}
							w.play(ev)
						}
						for _, ev := range path {
							w.play(ev)
						}
						state = w.state()
						for _, ev := range evs {
							if ev.can(w) {
								next = append(next, ev)
							}
						}
						if len(w.broken) == 0 && !seen[state] { // the same state ends the same way
							w.settle()
						}
						broken = w.broken
					}
					return state, next, broken
				}
				type found struct{ path, next []orderEvent }
				states, next, broken := try(nil)
				seen[states] = true
				level := []found{{nil, next}}
				failures := 0
				report := func(path []orderEvent, broken []string) {
					names := append([]string(nil), start.evs...)
					for _, ev := range path {
						names = append(names, ev.name)
					}
					t.Errorf("%s\n  %s", strings.Join(broken, "; "), strings.Join(names, "\n  "))
					failures++
				}
				if len(broken) > 0 {
					report(nil, broken)
				}
				for d := 1; d <= depth && failures == 0; d++ {
					var deeper []found
					for _, f := range level {
						for _, ev := range f.next {
							path := append(slices.Clone(f.path), ev)
							state, next, broken := try(path)
							if len(broken) > 0 {
								report(path, broken)
								if failures >= 5 {
									return
								}
								continue
							}
							if !seen[state] {
								seen[state] = true
								deeper = append(deeper, found{path, next})
							}
						}
					}
					level = deeper
					t.Logf("depth %d: %d orders tried, %d states", d, runs, len(seen))
				}
			})
		})
	}
}
