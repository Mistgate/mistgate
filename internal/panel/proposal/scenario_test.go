//go:build !js

package proposal_test

import (
	"context"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposaltest"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The scenarios run a made-up kind (proposaltest.Kind: a value moved from one string to another) through Run and Execute on a
// fake clock that moves in ten-minute ticks, the way the panel's passes come. Nothing here is a real kind: the contracts of the
// real ones come with their steps.

const tick = 10 * time.Minute

type env struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	w   *proposaltest.World
	now time.Time

	problem, confirmed bool
	protocol           string
	to                 func() string // what the automaton would change the value to; nil answer = no target

	mu   sync.Mutex
	told []string // "created", "applied", "failed", in order
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	t.Cleanup(proposaltest.Register(proposal.Limits{Pause: 6 * time.Hour, Window: 48 * time.Hour, Max: 3}, true))
	e := &env{t: t, ctx: ctx, st: st, w: proposaltest.NewWorld("8443"), now: time.Unix(1_800_000_000, 0).UTC(), problem: true, protocol: "vless"}
	e.to = func() string { return "2087" }
	return e
}

func (e *env) notify(_ store.Proposal, what string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.told = append(e.told, what)
}

func (e *env) toldWhat() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.told...)
}

func (e *env) subjects() []proposal.Subject {
	s := proposal.Subject{NodeID: "nod_a", ProfileID: "prf_a", InboundID: "inb_1", Protocol: e.protocol, Subject: "inb_1", Reason: "silent_port",
		Problem: e.problem, Confirmed: e.confirmed}
	if to := e.to(); to != "" {
		s.Change = &store.ProposalChange{Field: "port", From: e.w.Get(), To: to}
	}
	return []proposal.Subject{s}
}

func (e *env) run() {
	e.t.Helper()
	if err := proposal.Run(e.ctx, e.st, proposaltest.Kind, e.subjects(), e.notify, e.now); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) exec() {
	e.t.Helper()
	appliers := map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}
	if err := proposal.Execute(e.ctx, e.st, appliers, e.notify, e.now); err != nil {
		e.t.Fatal(err)
	}
}

// pass is one tick of the world: time moves, the evaluator runs, the executor runs. confirm: the node accepts the value it was
// given before the executor looks.
func (e *env) pass(confirm bool) {
	e.t.Helper()
	e.now = e.now.Add(tick)
	if confirm {
		e.w.Confirm()
	}
	e.run()
	e.exec()
}

func (e *env) setMode(scope, id, mode string) {
	e.t.Helper()
	if err := e.st.SetAutomationMode(e.ctx, proposaltest.Kind, scope, id, mode, "adm_a", e.now); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) all() []store.Proposal {
	e.t.Helper()
	l, err := e.st.ListProposals(e.ctx, store.ProposalFilter{Limit: 200})
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func (e *env) only(status string) store.Proposal {
	e.t.Helper()
	var got []store.Proposal
	for _, p := range e.all() {
		if p.Status == status {
			got = append(got, p)
		}
	}
	if len(got) != 1 {
		e.t.Fatalf("%d proposals are %s, want one: %+v", len(got), status, e.all())
	}
	return got[0]
}

func (e *env) events() []string {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT code FROM event WHERE source = 'panel' AND substr(code, 1, 9) = 'proposal_' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (e *env) status() proposal.Status {
	e.t.Helper()
	m, err := proposal.ReadStatus(e.ctx, e.st, proposaltest.Kind)
	if err != nil {
		e.t.Fatal(err)
	}
	return m["inb_1"]
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (e *env) wantTold(want ...string) {
	e.t.Helper()
	if got := e.toldWhat(); !equal(got, want) {
		e.t.Fatalf("messages = %v, want %v", got, want)
	}
}

func (e *env) wantEvents(want ...string) {
	e.t.Helper()
	if got := e.events(); !equal(got, want) {
		e.t.Fatalf("events = %v, want %v", got, want)
	}
}

// suggest: a problem becomes one proposal, the owner accepts, two passes wait for the node, then it is applied: one event of each
// and one message (the one that asked for the decision; the owner knows what he accepted).
func TestSuggestFromProblemToApplied(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if p.Change.From != "8443" || p.Change.To != "2087" || p.DecidedBy != "" || p.Reason != "silent_port" {
		t.Fatalf("proposal = %+v", p)
	}
	for range 5 { // nobody answers: nothing new is made or said
		e.pass(false)
	}
	e.wantTold("created")
	e.wantEvents("proposal_created")
	if s := e.status(); s.ProposalID != p.ID || s.Hold != "" || s.Node != "nod_a" {
		t.Fatalf("status = %+v", s)
	}
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		t.Fatal(err)
	}
	e.pass(false) // the applier writes the value
	e.pass(false) // the node has not answered
	e.pass(false)
	if got := e.only(store.ProposalApplying); got.ID != p.ID || e.w.Get() != "2087" {
		t.Fatalf("after three passes: %+v, value %q", got, e.w.Get())
	}
	e.pass(true)
	got := e.only(store.ProposalApplied)
	if got.ID != p.ID || got.AppliedAt.IsZero() || got.DecidedBy != "adm_a" {
		t.Fatalf("applied = %+v", got)
	}
	e.problem = false
	e.pass(true)
	e.wantTold("created")
	e.wantEvents("proposal_created", "proposal_applied")
	if e.w.Writes != 1 {
		t.Fatalf("the value was written %d times, want once", e.w.Writes)
	}
	if s := e.status(); s.ProposalID != "" || s.Hold != "" || s.Node != "" {
		t.Fatalf("the problem is gone, the status is %+v", s)
	}
}

// auto waits for the second source, then acts exactly once for the episode, whatever the problem does after.
func TestAutoWaitsForConfirmationAndActsOncePerEpisode(t *testing.T) {
	e := newEnv(t)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	for range 4 {
		e.pass(true)
	}
	if n := len(e.all()); n != 0 {
		t.Fatalf("auto without a confirmation made %d proposals", n)
	}
	if s := e.status(); s.Hold != proposal.HoldAwaitingConfirm {
		t.Fatalf("hold = %q, want awaiting_confirm", s.Hold)
	}
	e.confirmed = true
	e.pass(false) // Run inserts it as applying, the executor writes the value
	e.pass(true)
	p := e.only(store.ProposalApplied)
	if p.DecidedBy != "" || p.Change.To != "2087" {
		t.Fatalf("applied = %+v", p)
	}
	// the problem stays (the checks have not caught up) and the confirmation flickers: still one change
	for i := range 30 {
		e.confirmed = i%2 == 0
		e.pass(true)
	}
	if n := len(e.all()); n != 1 || e.w.Writes != 1 {
		t.Fatalf("%d proposals, %d writes; want one of each", n, e.w.Writes)
	}
	if s := e.status(); s.Hold != proposal.HoldCooldown || s.Until == 0 {
		t.Fatalf("status = %+v, want a cooldown", s)
	}
	// only what the panel did itself is told, and no "waits for you": nothing waited
	e.wantTold("applied")
	e.wantEvents("proposal_created", "proposal_applied")
}

// An awaiting proposal that the mode turns auto is accepted by the panel (not created again), once the second source agrees.
func TestAutoAcceptsWhatWasAwaiting(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	waiting := e.only(store.ProposalAwaiting)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.pass(false) // not confirmed
	e.only(store.ProposalAwaiting)
	e.confirmed = true
	e.pass(false)
	got := e.only(store.ProposalApplying)
	if got.ID != waiting.ID || got.DecidedBy != "" {
		t.Fatalf("applying = %+v, want the awaiting one, accepted by the panel", got)
	}
	e.pass(true)
	e.only(store.ProposalApplied)
	e.wantTold("created", "applied")
	e.wantEvents("proposal_created", "proposal_applied")
}

// The pause between changes and the limit in the window: three changes, each after the pause, then the panel stops (exhausted).
func TestPauseAndExhaustionInTheWindow(t *testing.T) {
	e := newEnv(t)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.confirmed = true
	n := 0
	e.to = func() string { return strconv.Itoa(3000 + n) }
	first := e.now.Add(tick)
	applied := func() int {
		c := 0
		for _, p := range e.all() {
			if p.Status == store.ProposalApplied {
				c++
			}
		}
		return c
	}
	var sawCooldown bool
	for e.now.Before(first.Add(47 * time.Hour)) {
		before := applied()
		e.pass(true)
		if applied() > before {
			n++
		}
		if applied() > 3 {
			t.Fatalf("%d changes within the window, the limit is 3", applied())
		}
		if e.status().Hold == proposal.HoldCooldown {
			sawCooldown = true
		}
	}
	if applied() != 3 || !sawCooldown {
		t.Fatalf("applied %d (want 3), cooldown seen %v", applied(), sawCooldown)
	}
	if s := e.status(); s.Hold != proposal.HoldExhausted || s.Params["applied"] != "3" || s.Params["max"] != "3" {
		t.Fatalf("status = %+v, want exhausted 3 of 3", s)
	}
	// every change was separated by the pause
	var times []time.Time
	for _, p := range e.all() {
		times = append(times, p.AppliedAt)
	}
	for i := range times {
		for j := range times {
			if i != j {
				if d := times[i].Sub(times[j]); d > 0 && d < 6*time.Hour {
					t.Fatalf("two changes %v apart, the pause is 6h", d)
				}
			}
		}
	}
	// the window passes: the panel may change it again
	for i := 0; i < 12*6 && applied() == 3; i++ {
		e.pass(true)
	}
	if applied() != 4 {
		t.Fatalf("applied = %d after the window passed, want a fourth change", applied())
	}
}

// The problem goes away on its own: the awaiting proposal is stale (resolved), says nothing, and nothing new comes.
func TestProblemGoneStalesTheAwaitingProposal(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	e.problem = false
	e.pass(false)
	p := e.only(store.ProposalStale)
	if p.OutcomeCode != "resolved" || p.AppliedAt.IsZero() {
		t.Fatalf("stale = %+v", p)
	}
	e.pass(false)
	e.wantTold("created")
	if n := len(e.all()); n != 1 {
		t.Fatalf("%d proposals", n)
	}
}

// Another change while the owner has not answered replaces the awaiting proposal.
func TestAnotherChangeReplacesTheAwaitingProposal(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	e.to = func() string { return "2200" }
	e.pass(false)
	if p := e.only(store.ProposalAwaiting); p.Change.To != "2200" {
		t.Fatalf("awaiting = %+v", p)
	}
	if p := e.only(store.ProposalStale); p.OutcomeCode != "replaced" {
		t.Fatalf("stale = %+v", p)
	}
	e.wantTold("created", "created")
}

// No target (no free port): the awaiting proposal ends and the status says why.
func TestNoTarget(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	e.to = func() string { return "" }
	e.pass(false)
	if p := e.only(store.ProposalStale); p.OutcomeCode != "no_target" {
		t.Fatalf("stale = %+v", p)
	}
	if s := e.status(); s.Hold != proposal.HoldNoTarget {
		t.Fatalf("status = %+v", s)
	}
}

// The panel restarts between "accepted" and "done": a new executor over the same store carries on, the value is written once.
func TestRestartInTheMiddleOfApplying(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		t.Fatal(err)
	}
	e.pass(false) // written, not confirmed
	if e.w.Get() != "2087" {
		t.Fatal("not written")
	}
	// the process is gone: a new set of appliers, nothing in memory
	e.now = e.now.Add(tick)
	e.w.Confirm()
	if err := proposal.Execute(e.ctx, e.st, map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}, e.notify, e.now); err != nil {
		t.Fatal(err)
	}
	e.only(store.ProposalApplied)
	if e.w.Writes != 1 {
		t.Fatalf("written %d times", e.w.Writes)
	}
}

// Two executors on the same store at once: one winner, so one event and one message.
func TestTwoExecutorsOneNotification(t *testing.T) {
	e := newEnv(t)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.confirmed = true
	e.pass(false) // inserted as applying (decided by the panel), written
	e.w.Confirm()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			appliers := map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}
			if err := proposal.Execute(e.ctx, e.st, appliers, e.notify, e.now); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	e.only(store.ProposalApplied)
	e.wantTold("applied")
	e.wantEvents("proposal_created", "proposal_applied")
}

// Mode off ends what waits and holds the panel back; the owner's "not now" holds it for 24 hours.
func TestModeOffAndSnooze(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	e.setMode(store.AutomationScopeNode, "nod_a", store.AutomationOff)
	e.pass(false)
	if p := e.only(store.ProposalStale); p.OutcomeCode != "mode_off" {
		t.Fatalf("stale = %+v", p)
	}
	if s := e.status(); s.Hold != proposal.HoldOff {
		t.Fatalf("status = %+v", s)
	}
	e.setMode(store.AutomationScopeNode, "nod_a", "") // inherited again: suggest
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if _, err := e.st.RejectProposal(e.ctx, p.ID, "adm_a", false, e.now); err != nil {
		t.Fatal(err)
	}
	until := e.now.Add(store.ProposalRetryAfter)
	for e.now.Add(tick).Before(until) {
		e.pass(false)
		if n := len(e.all()); n != 2 {
			t.Fatalf("a proposal was made while the owner's \"not now\" lasts (%d)", n)
		}
	}
	if s := e.status(); s.Hold != proposal.HoldSnoozed || s.Until != until.Unix() {
		t.Fatalf("status = %+v, want snoozed until %v", s, until)
	}
	e.pass(false)
	e.pass(false)
	e.only(store.ProposalAwaiting)
}

// Where auto is closed for the protocol the mode auto still only proposes, and the status says not_eligible.
func TestAutoClosedProtocolOnlyProposes(t *testing.T) {
	e := newEnv(t)
	e.protocol = "closed"
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.confirmed = true
	e.pass(true)
	e.only(store.ProposalAwaiting)
	if s := e.status(); s.Hold != proposal.HoldNotEligible {
		t.Fatalf("status = %+v", s)
	}
	e.wantTold("created")
}

// An awaiting proposal whose object is no longer in the list ends as subject_gone; an applying one is not touched.
func TestSubjectGone(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	if err := proposal.Run(e.ctx, e.st, proposaltest.Kind, nil, e.notify, e.now.Add(tick)); err != nil {
		t.Fatal(err)
	}
	if p := e.only(store.ProposalStale); p.OutcomeCode != "subject_gone" {
		t.Fatalf("stale = %+v", p)
	}
}

// A node that never answers: the executor ends the proposal as failed (interrupted) at the deadline, once, and says so.
func TestDeadlineEndsAnApplyingProposal(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		t.Fatal(err)
	}
	for e.now.Sub(p.CreatedAt) < proposal.ApplyDeadline+tick {
		e.pass(false)
	}
	got := e.only(store.ProposalFailed)
	if got.OutcomeCode != "interrupted" {
		t.Fatalf("failed = %+v", got)
	}
	// the problem is still there: the failed try counts, so the panel pauses instead of proposing the same change again
	e.pass(false)
	e.pass(false)
	if n := len(e.all()); n != 1 {
		t.Fatalf("%d proposals after a failed one, want only that one", n)
	}
	if s := e.status(); s.Hold != proposal.HoldCooldown {
		t.Fatalf("status = %+v, want a cooldown", s)
	}
	e.wantTold("created", "failed")
	e.wantEvents("proposal_created", "proposal_failed")
}

// A node that refuses the new value: the old one is back, the proposal failed (node_rejected), told once.
func TestNodeRejectsTheValue(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		t.Fatal(err)
	}
	e.pass(false) // written
	e.w.Reject()
	e.pass(false)
	got := e.only(store.ProposalFailed)
	if got.OutcomeCode != "node_rejected" || e.w.Get() != "8443" {
		t.Fatalf("failed = %+v, value %q", got, e.w.Get())
	}
	e.wantTold("created", "failed")
}

// The value was changed by the owner by hand while the proposal applied: stale (changed_meanwhile), nothing is overwritten,
// and nobody is told.
func TestChangedMeanwhile(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		t.Fatal(err)
	}
	e.w.Set("9999")
	e.pass(false)
	if got := e.only(store.ProposalStale); got.OutcomeCode != "changed_meanwhile" || e.w.Get() != "9999" {
		t.Fatalf("stale = %+v, value %q", got, e.w.Get())
	}
	e.wantTold("created")
}

// A kind with no applier is left alone until the deadline (a newer panel may know it).
func TestUnknownKindWaitsForTheDeadline(t *testing.T) {
	e := newEnv(t)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.confirmed = true
	e.pass(false)
	for range 3 {
		e.now = e.now.Add(tick)
		if err := proposal.Execute(e.ctx, e.st, nil, e.notify, e.now); err != nil {
			t.Fatal(err)
		}
	}
	e.only(store.ProposalApplying)
	e.now = e.now.Add(2 * time.Hour)
	if err := proposal.Execute(e.ctx, e.st, nil, e.notify, e.now); err != nil {
		t.Fatal(err)
	}
	if got := e.only(store.ProposalFailed); got.OutcomeCode != "interrupted" {
		t.Fatalf("failed = %+v", got)
	}
}

// What the panel stores about the objects with a problem stays written once: a pass that changes nothing writes nothing.
func TestStatusIsWrittenOnlyWhenItChanges(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	s1 := e.status()
	if s1.Since == 0 {
		t.Fatalf("status = %+v", s1)
	}
	var before string
	read := func() string {
		v, err := e.st.Setting(e.ctx, proposal.StatusKey(proposaltest.Kind))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	before = read()
	for range 20 {
		e.pass(false)
	}
	if after := read(); after != before {
		t.Fatalf("the status changed while nothing did: %s -> %s", before, after)
	}
	// no problem and nothing stored for a subject that has none: nothing is written at all
	e2 := newEnv(t)
	e2.problem = false
	e2.pass(false)
	if _, err := e2.st.Setting(e2.ctx, proposal.StatusKey(proposaltest.Kind)); err == nil {
		t.Fatal("a status was written for a system with no problem")
	}
}
