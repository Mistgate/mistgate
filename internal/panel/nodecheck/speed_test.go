//go:build !js

package nodecheck

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/prototext"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The weekly speed check: who measures to whom and when, what is stored and shown, and what is never in an answer, a log or a row.

// The addresses of the nodes of the tests (the regionEnv has nod_1 at nodeAddr); none may be in an answer, a log or a stored row.
const (
	fraAddr = "203.0.113.20"
	ruAddr  = "203.0.113.30"
	ru2Addr = "203.0.113.31"
)

// fakeSpeed is the fleet's meter: it records who measured to whom, how many ran at once on a node, and answers with what the test says.
type fakeSpeed struct {
	mu       sync.Mutex
	calls    [][2]string
	inFlight map[string]int // node id -> runs it is in now
	overlap  bool           // a node was in two runs at once
	handler  func(ctx context.Context, from, to string) fleet.NodeSpeedResult
}

func (f *fakeSpeed) NodeSpeed(ctx context.Context, from, to string) fleet.NodeSpeedResult {
	f.mu.Lock()
	f.calls = append(f.calls, [2]string{from, to})
	if f.inFlight == nil {
		f.inFlight = map[string]int{}
	}
	for _, id := range []string{from, to} {
		f.inFlight[id]++
		if f.inFlight[id] > 1 {
			f.overlap = true
		}
	}
	h := f.handler
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.inFlight[from]--
		f.inFlight[to]--
		f.mu.Unlock()
	}()
	if h == nil {
		return honestSpeed()
	}
	return h(ctx, from, to)
}

func (f *fakeSpeed) asked() [][2]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]string(nil), f.calls...)
}

func honestSpeed() fleet.NodeSpeedResult {
	return fleet.NodeSpeedResult{DownMbitS: 412.3, UpMbitS: 380, PingMS: 38.5, JitterMS: 1.2, DownBytes: 64 << 20, UpBytes: 60 << 20, DurationMS: 2628}
}

// speedEnv is a fleet of three nodes: two to measure (nod_1 ams1, nod_2 fra1) and one in Russia (ru_1 msk1), all connected with agents
// that can run the meter. The other checks have no capability here, so they never start.
func newSpeedEnv(t *testing.T) (*regionEnv, *fakeSpeed) {
	t.Helper()
	e := newRegionEnv(t)
	e.addNode("nod_2", "fra1", fraAddr, "DE")
	e.addNode("ru_1", "msk1", ruAddr, "RU")
	for _, id := range []string{"nod_1", "nod_2", "ru_1"} {
		e.setLive(id, true, agentcap.SpeedMeter)
	}
	f := &fakeSpeed{}
	e.svc.speed = f
	return e, f
}

// ticks runs n ticks of the scheduler, each to the end of its runs: a node that finds its target held waits for the next one.
func (e *regionEnv) ticks(n int) {
	e.t.Helper()
	for range n {
		e.svc.tick(e.ctx)
		e.svc.Wait()
	}
}

func (e *regionEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(e.ctx, q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *regionEnv) speedRPC(id string, weeks uint32) *nodecheckv1.GetNodeSpeedResponse {
	e.t.Helper()
	r, err := e.svc.GetNodeSpeed(e.ctx, connect.NewRequest(&nodecheckv1.GetNodeSpeedRequest{NodeId: id, Weeks: weeks}))
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Msg
}

func (e *regionEnv) runSpeed(id string) *nodecheckv1.RunNodeCheckResponse {
	e.t.Helper()
	r, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: id, Check: kindNodeSpeed}))
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Msg
}

// noAddresses fails when any address of the nodes is in the text (an answer, a log, a stored row or an audit row).
func noAddresses(t *testing.T, what, text string) {
	t.Helper()
	for _, a := range []string{nodeAddr, fraAddr, ruAddr, ru2Addr, egressAddr} {
		if strings.Contains(text, a) {
			t.Errorf("%s holds the address %s: %s", what, a, text)
		}
	}
}

func (e *regionEnv) dump(query string) string {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, query)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			e.t.Fatal(err)
		}
		fmt.Fprintln(&b, vals...)
	}
	return b.String()
}

func TestSpeedWeeklyRunIsStoredShownAndKeepsTheAddressesOut(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.ticks(2) // one run at a time on the node in Russia: the second node follows on the next tick
	// both nodes under test measured, one after the other, against the node in Russia and no other
	calls := f.asked()
	if len(calls) != 2 || calls[0][1] != "ru_1" || calls[1][1] != "ru_1" || calls[0][0] == calls[1][0] {
		t.Fatalf("calls = %v", calls)
	}
	if f.overlap {
		t.Error("a node was in two runs at once")
	}
	got := e.speedRPC("nod_1", 0)
	if got.Head.State != "done" || got.Head.Check != kindNodeSpeed || got.Head.Trigger != "schedule" || got.Head.FinishedUnix != e.clock().Unix() || got.Head.AgentCap != agentcap.SpeedMeter {
		t.Fatalf("head = %v", got.Head)
	}
	if got.Target != "ok" || got.TargetName != "msk1" || got.NodeName != "ams1" {
		t.Errorf("target = %q %q, node %q", got.Target, got.TargetName, got.NodeName)
	}
	l := got.Last
	if l == nil || l.DownMbitS != 412.3 || l.UpMbitS != 380 || l.PingMs != 38.5 || l.JitterMs != 1.2 || l.VolumeMb != 124 || l.State != "done" || l.TargetName != "msk1" || l.Trigger != "schedule" {
		t.Fatalf("last = %v", l)
	}
	if len(got.History) != 1 {
		t.Errorf("history = %v", got.History)
	}
	// the node in Russia is no source for itself: it has no run (no other node of Russia to measure to)
	if ru := e.speedRPC("ru_1", 0); ru.Head.State != "no_target" || ru.Target != "no_target" {
		t.Errorf("the only node in Russia = %v target %q", ru.Head, ru.Target)
	}

	// not due again: nothing runs on the next tick, nor a day later
	e.advance(24 * time.Hour)
	e.ticks(2)
	if n := len(f.asked()); n != 2 {
		t.Errorf("a run that is not due started: %d calls", n)
	}
	// a week after the first, both are due again and the history has two weeks, newest first
	e.advance(6*24*time.Hour + time.Minute)
	e.ticks(2)
	if n := len(f.asked()); n != 4 {
		t.Fatalf("a weekly run did not start: %d calls", n)
	}
	got = e.speedRPC("nod_1", 4)
	if len(got.History) != 2 || got.History[0].AtUnix <= got.History[1].AtUnix {
		t.Errorf("history = %v, want two weeks newest first", got.History)
	}
	// a window of one week holds the newest run only; the last good one is the newest anyway
	if short := e.speedRPC("nod_1", 1); len(short.History) != 1 || short.Last == nil {
		t.Errorf("one week = %v", short)
	}

	// no address anywhere: the answers, the logs, the stored rows and the audit
	for _, id := range []string{"nod_1", "nod_2", "ru_1"} {
		noAddresses(t, "the answer of "+id, prototext.Format(e.speedRPC(id, 0)))
	}
	fleetOut, err := e.svc.fleetChecks(e.ctx, e.svc)
	if err != nil {
		t.Fatal(err)
	}
	noAddresses(t, "the fleet summary", prototext.Format(fleetOut))
	noAddresses(t, "the log", e.logs.String())
	noAddresses(t, "the node_speed rows", e.dump(`SELECT * FROM node_speed`))
	noAddresses(t, "the audit", e.dump(`SELECT * FROM audit`))
	// the fleet summary takes the speed of the node and the name of its target
	for _, row := range fleetOut.Rows {
		if row.NodeId != "nod_1" {
			continue
		}
		if row.SpeedDownMbitS != 412.3 || row.SpeedUpMbitS != 380 || row.SpeedPingMs != 38.5 || row.SpeedTarget != "msk1" || row.SpeedAtUnix == 0 {
			t.Errorf("fleet row speed = %v", row)
		}
		last := row.States[len(row.States)-1]
		if last.Check != kindNodeSpeed || last.State != "done" {
			t.Errorf("fleet row states = %v", row.States)
		}
	}
}

func TestSpeedWithNoNodeInRussia(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.setCountry("ru_1", "NL") // the fleet has no node of country RU
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if len(f.asked()) != 0 {
		t.Fatalf("a run started without a measuring point: %v", f.asked())
	}
	got := e.speedRPC("nod_1", 0)
	if got.Head.State != "no_target" || got.Target != "no_target" || got.TargetName != "" || got.Last != nil || len(got.History) != 0 {
		t.Errorf("answer = %v", got)
	}
	if r := e.runSpeed("nod_1"); r.State != "" || r.Error != "no_target" {
		t.Errorf("the button = %v, want no_target", r)
	}
	if rows := e.dump(`SELECT * FROM node_speed`); rows != "" {
		t.Errorf("rows stored without a run: %s", rows)
	}
	// the declared country is read in any case and with spaces
	e.setCountry("ru_1", " ru ")
	e.ticks(2)
	if len(f.asked()) != 2 {
		t.Errorf("a node of country ru was not used: %v", f.asked())
	}
}

func TestSpeedWhenTheNodeInRussiaIsOfflineOrOld(t *testing.T) {
	for name, set := range map[string]func(e *regionEnv){
		"offline":       func(e *regionEnv) { e.setLive("ru_1", false) },
		"an old agent":  func(e *regionEnv) { e.setLive("ru_1", true, agentcap.Speed, agentcap.SpeedChannel) },
		"a retired one": nil,
	} {
		e, f := newSpeedEnv(t)
		if set != nil {
			set(e)
		} else {
			e.exec(`UPDATE node SET state = 'retired' WHERE id = 'ru_1'`)
		}
		e.svc.tick(e.ctx)
		e.svc.Wait()
		if len(f.asked()) != 0 {
			t.Fatalf("%s: a run started without a node to measure to: %v", name, f.asked())
		}
		got := e.speedRPC("nod_1", 0)
		want, button := "target_offline", "target_offline"
		if name == "a retired one" {
			want, button = "no_target", "no_target"
		}
		if got.Target != want {
			t.Errorf("%s: target = %q, want %q", name, got.Target, want)
		}
		if want == "target_offline" && got.Head.State != "never_run" { // the node itself is fine: it has not measured yet
			t.Errorf("%s: state = %q", name, got.Head.State)
		}
		if want == "no_target" && got.Head.State != "no_target" {
			t.Errorf("%s: state = %q", name, got.Head.State)
		}
		if r := e.runSpeed("nod_1"); r.State != "" || r.Error != button {
			t.Errorf("%s: the button = %v, want %s", name, r, button)
		}
		// it comes back: the run follows
		e.setLive("ru_1", true, agentcap.SpeedMeter)
		e.exec(`UPDATE node SET state = 'active' WHERE id = 'ru_1'`)
		e.ticks(2)
		if len(f.asked()) != 2 {
			t.Errorf("%s: no run after the node in Russia came back: %v", name, f.asked())
		}
	}
}

func TestSpeedOldAgentAndOfflineNode(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.setLive("nod_1", true, agentcap.Speed, agentcap.SpeedChannel) // the agent before the meter
	e.setLive("nod_2", false)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if len(f.asked()) != 0 {
		t.Fatalf("a run started on a node that cannot: %v", f.asked())
	}
	if got := e.speedRPC("nod_1", 0); got.Head.State != "unsupported" || got.Head.AgentCap != "speed-meter/1" {
		t.Errorf("old agent: %v", got.Head)
	}
	if r := e.runSpeed("nod_1"); r.State != "" || r.Error != "agent_too_old" {
		t.Errorf("old agent, the button = %v", r)
	}
	if got := e.speedRPC("nod_2", 0); got.Head.State != "node_offline" {
		t.Errorf("offline: %v", got.Head)
	}
	if r := e.runSpeed("nod_2"); r.State != "" || r.Error != "node_offline" {
		t.Errorf("offline, the button = %v", r)
	}
	if r, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: "nod_x", Check: kindNodeSpeed})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown node = %v, %v", r, err)
	}
}

func TestSpeedButtonHasACooldownThatSurvivesARestart(t *testing.T) {
	e, f := newSpeedEnv(t)
	if r := e.runSpeed("nod_1"); r.State != "queued" || r.Error != "" {
		t.Fatalf("the button = %v", r)
	}
	e.svc.Wait()
	if calls := f.asked(); len(calls) != 1 || calls[0] != [2]string{"nod_1", "ru_1"} {
		t.Fatalf("calls = %v", calls)
	}
	got := e.speedRPC("nod_1", 0)
	if got.Head.State != "done" || got.Head.Trigger != "button" || got.Head.RetryAfterS == 0 || got.Head.RetryAfterS > 3600 {
		t.Errorf("head after the button = %v", got.Head)
	}
	e.advance(10 * time.Minute)
	r := e.runSpeed("nod_1")
	if r.State != "" || r.Error != "too_soon" || r.RetryAfterS < 49*60 || r.RetryAfterS > 50*60 {
		t.Errorf("a second press after 10 minutes = %v, want too_soon in 50 minutes", r)
	}
	// the other node is not held back by the first one's pause
	if r := e.runSpeed("nod_2"); r.State != "queued" {
		t.Errorf("another node's button = %v", r)
	}
	e.svc.Wait()
	// a panel that restarted keeps the pause: it is counted from the stored run
	e.svc = e.newService()
	e.svc.speed = f
	if r := e.runSpeed("nod_1"); r.Error != "too_soon" {
		t.Errorf("after a restart = %v, want too_soon", r)
	}
	e.advance(51 * time.Minute)
	if r := e.runSpeed("nod_1"); r.State != "queued" {
		t.Errorf("after the pause = %v, want queued", r)
	}
	e.svc.Wait()
	// the button's run is in the audit with the node's id and no address
	audit := e.dump(`SELECT action, params FROM audit WHERE action = 'node.check_run'`)
	if !strings.Contains(audit, `"check":"node_speed"`) || !strings.Contains(audit, `"node":"nod_1"`) {
		t.Errorf("audit = %q", audit)
	}
	noAddresses(t, "the audit", audit)
}

func TestSpeedNeverTwoRunsOnATargetAndTheNodesFollowOneAnother(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.addNode("nod_3", "par1", "203.0.113.40", "FR")
	e.setLive("nod_3", true, agentcap.SpeedMeter)
	release := make(chan struct{})
	entered := make(chan string, 8)
	f.handler = func(ctx context.Context, from, to string) fleet.NodeSpeedResult {
		entered <- from
		select {
		case <-release:
		case <-ctx.Done():
		}
		return honestSpeed()
	}
	// three nodes are due and one node in Russia is there: one run starts, the others wait for the target
	e.svc.tick(e.ctx)
	first := <-entered
	e.svc.tick(e.ctx)
	e.svc.tick(e.ctx)
	if n := len(f.asked()); n != 1 {
		t.Fatalf("%d runs on one target at once: %v", n, f.asked())
	}
	// the target is held in the run's state as well: a check of its own kind does not start on it
	if !e.svc.isActive("ru_1") || !e.svc.isActive(first) {
		t.Error("the pair of a run is not held")
	}
	if r := e.runSpeed(otherThan(first)); r.State != "" || r.Error != "busy" {
		t.Errorf("the button while the target is held = %v, want busy", r)
	}
	// each release lets the next node start; they never overlap
	for done := 1; done < 3; done++ {
		release <- struct{}{}
		e.svc.Wait()
		e.svc.tick(e.ctx)
		<-entered
		if n := len(f.asked()); n != done+1 {
			t.Fatalf("after %d runs there are %d calls", done, n)
		}
	}
	close(release)
	e.svc.Wait()
	if f.overlap {
		t.Error("a node or the target was in two runs at once")
	}
	if e.svc.isActive("ru_1") || e.svc.isActive("nod_1") {
		t.Error("the nodes stay held after the runs")
	}
	seen := map[string]bool{}
	for _, c := range f.asked() {
		seen[c[0]] = true
	}
	if len(seen) != 3 {
		t.Errorf("the three nodes were not all measured: %v", f.asked())
	}
}

func otherThan(id string) string {
	if id == "nod_1" {
		return "nod_2"
	}
	return "nod_1"
}

// With two nodes in Russia two runs may be at once (one on each) but never two on the same.
func TestSpeedTwoTargetsTwoRunsAtOnce(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.addNode("ru_2", "spb1", ru2Addr, "RU")
	e.setLive("ru_2", true, agentcap.SpeedMeter)
	release := make(chan struct{})
	entered := make(chan [2]string, 8)
	f.handler = func(ctx context.Context, from, to string) fleet.NodeSpeedResult {
		entered <- [2]string{from, to}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return honestSpeed()
	}
	e.svc.tick(e.ctx)
	a, b := <-entered, <-entered
	if a[1] == b[1] || a[0] == b[0] {
		t.Errorf("two runs share a node: %v %v", a, b)
	}
	close(release)
	e.svc.Wait()
	if f.overlap {
		t.Error("overlap")
	}
}

func TestSpeedCancelStopsTheRunAndStoresNothing(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.setLive("nod_2", false)
	entered := make(chan struct{}, 1)
	f.handler = func(ctx context.Context, from, to string) fleet.NodeSpeedResult {
		entered <- struct{}{}
		<-ctx.Done() // the agents are told to stop; the answer is "canceled"
		return fleet.NodeSpeedResult{Error: "canceled"}
	}
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the service did not stop when its context ended")
	}
	if rows := e.dump(`SELECT * FROM node_speed`); rows != "" {
		t.Errorf("a cancelled run was stored: %s", rows)
	}
	if e.svc.isActive("nod_1") || e.svc.isActive("ru_1") {
		t.Error("the nodes stay held after a cancel")
	}
	// the panel after a restart measures again: nothing was marked as done
	e.svc = e.newService()
	e.svc.speed = &fakeSpeed{}
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if rows := e.dump(`SELECT node_id, state FROM node_speed`); !strings.Contains(rows, "nod_1") {
		t.Errorf("no run after the cancel: %q", rows)
	}
}

func TestSpeedTimeoutIsAnErrorThatKeepsTheEarlierDataAndIsRetried(t *testing.T) {
	e, f := newSpeedEnv(t)
	e.setLive("nod_2", false)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	f.handler = func(context.Context, string, string) fleet.NodeSpeedResult {
		return fleet.NodeSpeedResult{Error: "timeout"}
	}
	e.advance(7*24*time.Hour + time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	got := e.speedRPC("nod_1", 0)
	if got.Head.State != "error" || got.Head.Error != "timeout" || got.Last == nil || got.Last.DownMbitS != 412.3 || len(got.History) != 2 || got.History[0].State != "error" || got.History[0].Error != "timeout" {
		t.Fatalf("after a timeout: head %v, last %v, history %v", got.Head, got.Last, got.History)
	}
	if got.History[0].DownMbitS != 0 {
		t.Errorf("a failed run shows figures: %v", got.History[0])
	}
	// a failure is retried after 12 hours, not on the next tick
	n := len(f.asked())
	e.advance(time.Hour)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if len(f.asked()) != n {
		t.Error("a failed run was retried within the hour")
	}
	f.handler = nil
	e.advance(12 * time.Hour)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if len(f.asked()) != n+1 {
		t.Fatalf("a failed run was not retried after 12 hours: %d calls", len(f.asked()))
	}
	if got := e.speedRPC("nod_1", 0); got.Head.State != "done" || len(got.History) != 3 {
		t.Errorf("after the retry: %v, %d runs", got.Head, len(got.History))
	}
	// an odd word of the fleet is stored as "failed", never as it came
	f.handler = func(context.Context, string, string) fleet.NodeSpeedResult {
		return fleet.NodeSpeedResult{Error: "dial tcp " + ruAddr + ": refused"}
	}
	e.advance(7*24*time.Hour + time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := e.speedRPC("nod_1", 0); got.Head.Error != "failed" {
		t.Errorf("error = %q, want failed", got.Head.Error)
	}
	noAddresses(t, "the rows", e.dump(`SELECT * FROM node_speed`))
	noAddresses(t, "the log", e.logs.String())
}

func TestSpeedRunThatDidNotReachAnAgentStoresNothingAndWaits(t *testing.T) {
	for _, word := range []string{"busy", "node_offline", "agent_too_old"} {
		e, f := newSpeedEnv(t)
		e.setLive("nod_2", false)
		f.handler = func(context.Context, string, string) fleet.NodeSpeedResult { return fleet.NodeSpeedResult{Error: word} }
		e.svc.tick(e.ctx)
		e.svc.Wait()
		if rows := e.dump(`SELECT * FROM node_speed`); rows != "" {
			t.Errorf("%s: a run that did not happen was stored: %s", word, rows)
		}
		n := len(f.asked())
		e.svc.tick(e.ctx) // not at once
		e.svc.Wait()
		if len(f.asked()) != n {
			t.Errorf("%s: tried again at once", word)
		}
		e.advance(61 * time.Minute)
		e.svc.tick(e.ctx)
		e.svc.Wait()
		if len(f.asked()) != n+1 {
			t.Errorf("%s: not tried again after an hour (%d calls)", word, len(f.asked()))
		}
	}
}

func TestSpeedRunsOfTwoWeeksAreNotKeptForever(t *testing.T) {
	e, _ := newSpeedEnv(t)
	for i := 0; i < 3; i++ {
		e.exec(`INSERT INTO node_speed (node_id, at_unix, started_unix, trigger, state, target_id, target_name, down_kbit, up_kbit) VALUES ('nod_1', ?, ?, 'schedule', 'done', 'ru_1', 'msk1', 1000, 1000)`,
			e.clock().Add(-time.Duration(i)*100*24*time.Hour).Unix(), e.clock().Add(-time.Duration(i)*100*24*time.Hour).Unix()-20)
	}
	e.svc.prune(e.ctx)
	// 26 weeks are kept: the run of 200 days ago is gone, the ones of now and 100 days ago stay
	if got := e.speedRPC("nod_1", 26); len(got.History) != 2 {
		t.Errorf("history after the prune = %d runs", len(got.History))
	}
}

func TestSpeedTargetsOrderAndCountry(t *testing.T) {
	e, _ := newSpeedEnv(t)
	e.addNode("ru_0", "ams-ru", ru2Addr, "ru")
	e.setLive("ru_0", true, agentcap.SpeedMeter)
	nodes, err := e.st.Nodes(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	live := map[string]store.NodeLiveRow{}
	rows, _ := e.st.NodeLive(e.ctx, e.clock(), "", false)
	for _, l := range rows {
		live[l.NodeID] = l
	}
	usable, offer := speedTargets(e.node("nod_1"), nodes, live)
	if offer != targetOK || len(usable) != 2 || usable[0].Name != "ams-ru" || usable[1].Name != "msk1" {
		t.Errorf("targets = %v %q", usable, offer)
	}
	// a node of Russia is not its own target
	if usable, _ := speedTargets(e.node("ru_1"), nodes, live); len(usable) != 1 || usable[0].ID != "ru_0" {
		t.Errorf("targets of ru_1 = %v", usable)
	}
}

func TestRunNodeCheckStillKnowsOnlyItsChecks(t *testing.T) {
	e, _ := newSpeedEnv(t)
	if r := func() *nodecheckv1.RunNodeCheckResponse {
		r, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: "nod_1", Check: "iperf"}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}(); r.Error != "unsupported_check" {
		t.Errorf("an unknown check = %v", r)
	}
}
