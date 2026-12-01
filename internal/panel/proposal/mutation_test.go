//go:build !js

package proposal_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposaltest"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// These tests came out of a manual mutation run over Run and Execute: each one fails when the line it names is changed (the table
// of mutants is in the report of the commit that added them). A branch that only a lost race reaches is driven by a hook in the
// notify callback, which runs between two writes of one pass; a failing store is a trigger that refuses a write.

func subj(id string, mod func(*proposal.Subject)) proposal.Subject {
	s := proposal.Subject{NodeID: "nod_a", ProfileID: "prf_a", InboundID: id, Protocol: "vless", Subject: id, Reason: "silent_port", Problem: true,
		Change: &store.ProposalChange{Field: "port", From: "8443", To: "2087"}}
	if mod != nil {
		mod(&s)
	}
	return s
}

func (e *env) runSubjects(notify proposal.Notify, subjects ...proposal.Subject) error {
	return proposal.Run(e.ctx, e.st, proposaltest.Kind, subjects, notify, e.now)
}

func (e *env) sql(q string) {
	e.t.Helper()
	if _, err := e.st.W.ExecContext(e.ctx, q); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

func (e *env) accept(p store.Proposal) {
	e.t.Helper()
	if _, err := e.st.AcceptProposal(e.ctx, p.ID, "adm_a", e.now); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) auto() {
	e.t.Helper()
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto)
	e.confirmed = true
}

// An unknown kind is an error, and nothing is written for it.
func TestRunRefusesAnUnknownKind(t *testing.T) {
	e := newEnv(t)
	err := proposal.Run(e.ctx, e.st, "no_such_kind", []proposal.Subject{subj("inb_1", nil)}, e.notify, e.now)
	if err == nil || !strings.Contains(err.Error(), "unknown kind") {
		t.Fatalf("err = %v", err)
	}
	if n := len(e.all()); n != 0 {
		t.Fatalf("%d proposals for an unknown kind", n)
	}
}

// The pause is read from the changes of the last max(Pause, Window): a window shorter than the pause must not shorten it.
func TestPauseHoldsWhenTheWindowIsShorter(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(proposaltest.Register(proposal.Limits{Pause: 6 * time.Hour, Window: time.Hour, Max: 3}, true))
	e.auto()
	e.pass(true)
	e.pass(true)
	e.only(store.ProposalApplied)
	e.to = func() string { return "3000" }
	for range 12 { // two hours: the window of one hour has passed, the pause of six has not
		e.pass(true)
	}
	if n := len(e.all()); n != 1 {
		t.Fatalf("%d proposals, the pause of 6h was cut short by the window", n)
	}
	if s := e.status(); s.Hold != proposal.HoldCooldown {
		t.Fatalf("status = %+v, want a cooldown", s)
	}
}

// A subject with no id is skipped (the store would refuse it), and a subject listed twice counts once: the first one wins.
func TestSubjectsWithoutIDAndDuplicates(t *testing.T) {
	e := newEnv(t)
	second := subj("inb_1", func(s *proposal.Subject) { s.Change.To = "2200" })
	if err := e.runSubjects(e.notify, subj("", nil), subj("inb_1", nil), second); err != nil {
		t.Fatal(err)
	}
	p := e.only(store.ProposalAwaiting)
	if p.Change.To != "2087" || len(e.all()) != 1 {
		t.Fatalf("proposals = %+v", e.all())
	}
	e.wantTold("created")
}

// The mode is looked up at the profile and at the server of the subject, each at its own level (the most careful one wins).
func TestModesAtProfileAndServerLevelReachTheSubject(t *testing.T) {
	e := newEnv(t)
	for _, level := range []struct{ scope, id string }{{store.AutomationScopeProfile, "prf_a"}, {store.AutomationScopeServer, "inb_1"}} {
		e.setMode(level.scope, level.id, store.AutomationOff)
		e.pass(false)
		if n := len(e.all()); n != 0 || e.status().Hold != proposal.HoldOff {
			t.Fatalf("%s: %d proposals, status %+v: the off was not read", level.scope, n, e.status())
		}
		e.setMode(level.scope, level.id, "")
	}
	e.pass(false)
	e.only(store.ProposalAwaiting)
}

// The status keeps the id of the open proposal, drops it when the proposal ended, keeps "since" while the hold stays and starts it
// again when the hold changes, and fills it in when a stored one has none.
func TestStatusProposalIDAndSince(t *testing.T) {
	e := newEnv(t)
	e.pass(false)
	waiting := e.only(store.ProposalAwaiting)
	e.setMode(store.AutomationScopePanel, "", store.AutomationAuto) // not confirmed: the proposal waits, the panel holds
	e.pass(false)
	s1 := e.status()
	if s1.Hold != proposal.HoldAwaitingConfirm || s1.ProposalID != waiting.ID {
		t.Fatalf("status = %+v, want awaiting_confirm of %s", s1, waiting.ID)
	}
	e.pass(false)
	if s := e.status(); s.Since != s1.Since {
		t.Fatalf("since moved from %d to %d while the hold stayed", s1.Since, s.Since)
	}
	e.setMode(store.AutomationScopePanel, "", store.AutomationOff)
	e.pass(false)
	s2 := e.status()
	if s2.Hold != proposal.HoldOff || s2.ProposalID != "" || s2.Since != e.now.Unix() {
		t.Fatalf("status = %+v, want off, no proposal, since %d", s2, e.now.Unix())
	}

	e = newEnv(t)
	e.sql(`INSERT INTO setting (k, v) VALUES ('` + proposal.StatusKey(proposaltest.Kind) + `', '{"inb_1":{"node":"nod_a"}}')`)
	e.pass(false)
	if s := e.status(); s.Since != e.now.Unix() {
		t.Fatalf("status = %+v, a stored status with no since gets the time of this pass %d", s, e.now.Unix())
	}
}

// Several Runs at once over one store: one inserts, one event, one message; the others find the proposal open and say nothing.
func TestConcurrentRunsOneWinner(t *testing.T) {
	for _, auto := range []bool{false, true} {
		e := newEnv(t)
		if auto {
			e.auto()
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := e.runSubjects(e.notify, subj("inb_1", func(s *proposal.Subject) { s.Confirmed = auto })); err != nil {
					t.Errorf("auto=%v: %v", auto, err)
				}
			}()
		}
		wg.Wait()
		if n := len(e.all()); n != 1 {
			t.Fatalf("auto=%v: %d proposals", auto, n)
		}
		if auto {
			e.wantTold() // the panel acts silently until it is done
		} else {
			e.wantTold("created")
		}
		e.wantEvents("proposal_created")
	}
}

// Between two writes of one pass the owner (or another pass) may change a row the pass has read. The hook runs in the notify of the
// first subject, so the row changes after the pass read it and before it acts on it: none of this is an error.
func TestLostRacesInARunAreNotErrors(t *testing.T) {
	reject := func(e *env, id string) {
		if _, err := e.st.RejectProposal(e.ctx, id, "adm_a", false, e.now); err != nil {
			e.t.Fatal(err)
		}
	}
	type setup struct {
		subjects func() []proposal.Subject
		hook     func(e *env, p2 store.Proposal)
		check    func(e *env, p2 store.Proposal)
	}
	cases := map[string]setup{
		"accept lost": {
			subjects: func() []proposal.Subject {
				return []proposal.Subject{subj("inb_1", nil), subj("inb_2", func(s *proposal.Subject) { s.Confirmed = true })}
			},
			hook:  func(e *env, p2 store.Proposal) { reject(e, p2.ID) },
			check: func(e *env, p2 store.Proposal) {},
		},
		"stale lost": {
			subjects: func() []proposal.Subject {
				return []proposal.Subject{subj("inb_1", nil), subj("inb_2", func(s *proposal.Subject) { s.Problem = false })}
			},
			hook:  func(e *env, p2 store.Proposal) { reject(e, p2.ID) },
			check: func(e *env, p2 store.Proposal) {},
		},
		"subject gone lost": {
			subjects: func() []proposal.Subject { return []proposal.Subject{subj("inb_1", nil)} },
			hook:     func(e *env, p2 store.Proposal) { reject(e, p2.ID) },
			check:    func(e *env, p2 store.Proposal) {},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			if err := e.runSubjects(e.notify, subj("inb_2", nil)); err != nil {
				t.Fatal(err)
			}
			p2 := e.only(store.ProposalAwaiting)
			if name == "accept lost" {
				e.setMode(store.AutomationScopeServer, "inb_2", store.AutomationAuto)
			}
			once := sync.Once{}
			notify := func(p store.Proposal, what string) {
				if p.Subject == "inb_1" {
					once.Do(func() { c.hook(e, p2) })
				}
			}
			if err := e.runSubjects(notify, c.subjects()...); err != nil {
				t.Fatalf("a lost race is an error: %v", err)
			}
			got, err := e.st.GetProposal(e.ctx, p2.ID)
			if err != nil || got.Status != store.ProposalRejected {
				t.Fatalf("the owner's rejection was overwritten: %+v, %v", got, err)
			}
		})
	}

	t.Run("insert meets an applying proposal", func(t *testing.T) {
		e := newEnv(t)
		var other store.Proposal
		notify := func(p store.Proposal, what string) {
			if p.Subject != "inb_1" {
				return
			}
			var err error
			other, _, err = e.st.InsertProposal(e.ctx, store.NewProposal{Kind: proposaltest.Kind, NodeID: "nod_a", Subject: "inb_2", Reason: "silent_port",
				Status: store.ProposalApplying, Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}}, e.now)
			if err != nil {
				e.t.Error(err)
			}
		}
		if err := e.runSubjects(notify, subj("inb_1", nil), subj("inb_2", nil)); err != nil {
			t.Fatalf("an open proposal found at the insert is an error: %v", err)
		}
		m, err := proposal.ReadStatus(e.ctx, e.st, proposaltest.Kind)
		if err != nil || other.ID == "" || m["inb_2"].ProposalID != other.ID {
			t.Fatalf("status of inb_2 = %+v, want the open proposal %s (%v)", m["inb_2"], other.ID, err)
		}
	})
	t.Run("insert meets a snooze", func(t *testing.T) {
		e := newEnv(t)
		notify := func(p store.Proposal, what string) {
			if p.Subject != "inb_1" {
				return
			}
			q, _, err := e.st.InsertProposal(e.ctx, store.NewProposal{Kind: proposaltest.Kind, NodeID: "nod_a", Subject: "inb_2", Reason: "silent_port",
				Status: store.ProposalAwaiting, Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}}, e.now)
			if err == nil {
				_, err = e.st.RejectProposal(e.ctx, q.ID, "adm_a", false, e.now)
			}
			if err != nil {
				e.t.Error(err)
			}
		}
		if err := e.runSubjects(notify, subj("inb_1", nil), subj("inb_2", nil)); err != nil {
			t.Fatalf("a snooze found at the insert is an error: %v", err)
		}
		if n := len(e.all()); n != 2 {
			t.Fatalf("%d proposals, want the awaiting one of inb_1 and the rejected one of inb_2", n)
		}
	})
}

// Run and Execute work with no notify at all (the edge before the owner's channel is wired, tests): nothing dereferences it.
func TestNoNotifyIsFine(t *testing.T) {
	e := newEnv(t)
	if err := e.runSubjects(nil, subj("inb_1", nil)); err != nil { // created, awaiting
		t.Fatal(err)
	}
	e.only(store.ProposalAwaiting)

	e = newEnv(t)
	e.auto()
	appliers := map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}
	if err := e.runSubjects(nil, subj("inb_1", func(s *proposal.Subject) { s.Confirmed = true })); err != nil { // applying, by the panel
		t.Fatal(err)
	}
	if err := proposal.Execute(e.ctx, e.st, appliers, nil, e.now); err != nil {
		t.Fatal(err)
	}
	e.w.Confirm()
	if err := proposal.Execute(e.ctx, e.st, appliers, nil, e.now); err != nil { // applied by the panel
		t.Fatal(err)
	}
	e.only(store.ProposalApplied)

	e = newEnv(t)
	e.auto()
	if err := e.runSubjects(nil, subj("inb_1", func(s *proposal.Subject) { s.Confirmed = true })); err != nil {
		t.Fatal(err)
	}
	if err := proposal.Execute(e.ctx, e.st, nil, nil, e.now.Add(2*time.Hour)); err != nil { // failed (interrupted)
		t.Fatal(err)
	}
	e.only(store.ProposalFailed)
}

const refuse = `SELECT RAISE(ABORT, 'refused by the test')`

// A store that refuses a write is reported, never swallowed.
func TestStoreFailuresAreReported(t *testing.T) {
	t.Run("event of a new proposal", func(t *testing.T) {
		e := newEnv(t)
		e.sql(`CREATE TRIGGER no_events BEFORE INSERT ON event BEGIN ` + refuse + `; END`)
		if err := e.runSubjects(e.notify, subj("inb_1", nil)); err == nil {
			t.Fatal("a failed event write was not reported")
		}
		e.only(store.ProposalAwaiting) // the row is the truth
	})
	t.Run("ending an object that is gone", func(t *testing.T) {
		e := newEnv(t)
		e.pass(false)
		e.sql(`CREATE TRIGGER no_updates BEFORE UPDATE ON proposal BEGIN ` + refuse + `; END`)
		if err := e.runSubjects(e.notify); err == nil {
			t.Fatal("a failed stale write was not reported")
		}
	})
	t.Run("the status", func(t *testing.T) {
		e := newEnv(t)
		e.sql(`CREATE TRIGGER no_status BEFORE INSERT ON setting BEGIN ` + refuse + `; END`)
		err := e.runSubjects(e.notify, subj("inb_1", nil))
		if err == nil || !strings.Contains(err.Error(), "status") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("event of an applied proposal", func(t *testing.T) {
		e := newEnv(t)
		e.pass(false)
		e.accept(e.only(store.ProposalAwaiting))
		e.pass(false)
		e.w.Confirm()
		e.sql(`CREATE TRIGGER no_events BEFORE INSERT ON event BEGIN ` + refuse + `; END`)
		appliers := map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}
		if err := proposal.Execute(e.ctx, e.st, appliers, e.notify, e.now); err == nil {
			t.Fatal("a failed event write was not reported")
		}
		e.only(store.ProposalApplied)
	})
	t.Run("event of a failed proposal", func(t *testing.T) {
		e := newEnv(t)
		e.pass(false)
		e.accept(e.only(store.ProposalAwaiting))
		e.sql(`CREATE TRIGGER no_events BEFORE INSERT ON event BEGIN ` + refuse + `; END`)
		if err := proposal.Execute(e.ctx, e.st, nil, e.notify, e.now.Add(2*time.Hour)); err == nil {
			t.Fatal("a failed event write was not reported")
		}
		e.only(store.ProposalFailed)
	})
	t.Run("ending a proposal", func(t *testing.T) {
		e := newEnv(t)
		e.pass(false)
		e.accept(e.only(store.ProposalAwaiting))
		e.pass(false)
		e.w.Confirm()
		e.sql(`CREATE TRIGGER no_updates BEFORE UPDATE ON proposal BEGIN ` + refuse + `; END`)
		appliers := map[string]proposal.Applier{proposaltest.Kind: e.w.Applier()}
		if err := proposal.Execute(e.ctx, e.st, appliers, e.notify, e.now); err == nil {
			t.Fatal("a failed write was not reported")
		}
		e.only(store.ProposalApplying)
		e.wantTold("created") // and nobody was told it was done
	})
}

type eventRow struct {
	code     string
	severity int
	node     sql.NullString
	inbound  sql.NullString
	params   map[string]string
}

func (e *env) eventRows() []eventRow {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT code, severity, node_id, inbound_id, params_json FROM event WHERE source = 'panel' AND substr(code, 1, 9) = 'proposal_' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []eventRow
	for rows.Next() {
		var r eventRow
		var raw string
		if err := rows.Scan(&r.code, &r.severity, &r.node, &r.inbound, &raw); err != nil {
			e.t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &r.params); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func wantEvent(t *testing.T, got eventRow, code string, severity int, params map[string]string) {
	t.Helper()
	if got.code != code || got.severity != severity || got.node.String != "nod_a" || len(got.params) != len(params) {
		t.Fatalf("event = %+v, want %s severity %d params %v", got, code, severity, params)
	}
	for k, v := range params {
		if got.params[k] != v {
			t.Fatalf("event %s: param %s = %q, want %q (%v)", code, k, got.params[k], v, got.params)
		}
	}
}

// What each event carries: severity, who decided, the outcome code, the values of a public kind, the inbound of a server kind.
func TestEventsCarryTheirParameters(t *testing.T) {
	base := func(p store.Proposal) map[string]string {
		return map[string]string{"proposal_id": p.ID, "kind": proposaltest.Kind, "reason": "silent_port", "from": "8443", "to": "2087"}
	}
	with := func(m map[string]string, kv ...string) map[string]string {
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}

	// the owner accepted: created (no "by"), applied by the owner
	e := newEnv(t)
	e.pass(false)
	p := e.only(store.ProposalAwaiting)
	e.accept(p)
	e.pass(false)
	e.pass(true)
	ev := e.eventRows()
	if len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
	wantEvent(t, ev[0], "proposal_created", 1, base(p))
	wantEvent(t, ev[1], "proposal_applied", 1, with(base(p), "by", "owner"))
	if ev[0].inbound.String != "inb_1" || ev[1].inbound.String != "inb_1" {
		t.Fatalf("a server kind's events carry the inbound: %+v", ev)
	}

	// the panel did it itself and the node refused: failed, severity 2, by the panel, with the code
	e = newEnv(t)
	e.auto()
	e.pass(false)
	e.w.Reject()
	e.pass(false)
	f := e.only(store.ProposalFailed)
	if f.OutcomeParams["value"] != "2087" { // what the applier said is stored with the outcome
		t.Fatalf("outcome params = %v", f.OutcomeParams)
	}
	ev = e.eventRows()
	if len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
	wantEvent(t, ev[1], "proposal_failed", 2, with(base(f), "by", "panel", "code", "node_rejected"))

	// the panel applied it: applied, severity 1, by the panel
	e = newEnv(t)
	e.auto()
	e.pass(true)
	e.pass(true)
	a := e.only(store.ProposalApplied)
	ev = e.eventRows()
	wantEvent(t, ev[1], "proposal_applied", 1, with(base(a), "by", "panel"))

	// a kind whose values are not public: no from and to in the events
	e = newEnv(t)
	t.Cleanup(proposaltest.Register(proposal.Limits{Pause: 6 * time.Hour, Window: 48 * time.Hour, Max: 3}, false))
	e.pass(false)
	q := e.only(store.ProposalAwaiting)
	ev = e.eventRows()
	wantEvent(t, ev[0], "proposal_created", 1, map[string]string{"proposal_id": q.ID, "kind": proposaltest.Kind, "reason": "silent_port"})

	// a relay leg is not an inbound: its events have none
	e = newEnv(t)
	if err := proposal.Run(e.ctx, e.st, proposal.KindRelayLeg, []proposal.Subject{subj("rly_1", nil)}, e.notify, e.now); err != nil {
		t.Fatal(err)
	}
	ev = e.eventRows()
	if len(ev) != 1 || ev[0].inbound.Valid {
		t.Fatalf("events of a relay leg = %+v", ev)
	}
}

func applyingAt(t *testing.T) (*env, store.Proposal) {
	t.Helper()
	e := newEnv(t)
	e.pass(false)
	e.accept(e.only(store.ProposalAwaiting))
	return e, e.only(store.ProposalApplying)
}

func still(_ context.Context, _ store.Proposal, _ time.Time) proposal.Result {
	return proposal.Result{}
}

// A proposal that stays applying for an hour ends as failed (interrupted): at the hour, not before; an answer that comes with the
// deadline is the answer; one with no time of decision is never ended by the clock.
func TestDeadlineOfAnApplyingProposal(t *testing.T) {
	if proposal.ApplyDeadline != time.Hour {
		t.Fatalf("ApplyDeadline = %v", proposal.ApplyDeadline)
	}
	going := map[string]proposal.Applier{proposaltest.Kind: still}
	t.Run("at the hour", func(t *testing.T) {
		e, p := applyingAt(t)
		d := p.DecidedAt
		if err := proposal.Execute(e.ctx, e.st, going, nil, d.Add(time.Hour-time.Nanosecond)); err != nil {
			t.Fatal(err)
		}
		e.only(store.ProposalApplying)
		if err := proposal.Execute(e.ctx, e.st, going, nil, d.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if got := e.only(store.ProposalFailed); got.OutcomeCode != "interrupted" {
			t.Fatalf("failed = %+v", got)
		}
	})
	t.Run("the node answered late", func(t *testing.T) {
		e, p := applyingAt(t)
		done := map[string]proposal.Applier{proposaltest.Kind: func(context.Context, store.Proposal, time.Time) proposal.Result {
			return proposal.Result{Status: store.ProposalApplied}
		}}
		if err := proposal.Execute(e.ctx, e.st, done, nil, p.DecidedAt.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		e.only(store.ProposalApplied)
	})
	t.Run("no time of decision", func(t *testing.T) {
		e, p := applyingAt(t)
		rows, err := e.st.ApplyingProposals(e.ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%v %v", rows, err)
		}
		rows[0].DecidedAt = time.Time{}
		if err := proposal.ExecuteRows(e.ctx, e.st, rows, going, nil, p.DecidedAt.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		e.only(store.ProposalApplying)
	})
	t.Run("an applier answers with a status it may not", func(t *testing.T) {
		e, _ := applyingAt(t)
		bogus := map[string]proposal.Applier{proposaltest.Kind: func(context.Context, store.Proposal, time.Time) proposal.Result {
			return proposal.Result{Status: "bogus"}
		}}
		err := proposal.Execute(e.ctx, e.st, bogus, nil, e.now)
		if err == nil || !strings.Contains(err.Error(), `answered "bogus"`) {
			t.Fatalf("err = %v", err)
		}
		e.only(store.ProposalApplying)
	})
	t.Run("a cancelled pass applies nothing", func(t *testing.T) {
		e, _ := applyingAt(t)
		rows, err := e.st.ApplyingProposals(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(e.ctx)
		cancel()
		calls := 0
		counting := map[string]proposal.Applier{proposaltest.Kind: func(context.Context, store.Proposal, time.Time) proposal.Result {
			calls++
			return proposal.Result{}
		}}
		if err := proposal.ExecuteRows(ctx, e.st, rows, counting, nil, e.now); !errors.Is(err, context.Canceled) || calls != 0 {
			t.Fatalf("err = %v, %d calls", err, calls)
		}
	})
}

// The status holds at most 2000 objects, the ones that sort first.
func TestStatusIsBoundedTo2000Objects(t *testing.T) {
	e := newEnv(t)
	var subjects []proposal.Subject
	for i := range 2100 {
		subjects = append(subjects, subj(fmt.Sprintf("inb_%04d", i), func(s *proposal.Subject) { s.Change = nil })) // no target: a hold each
	}
	if err := e.runSubjects(e.notify, subjects...); err != nil {
		t.Fatal(err)
	}
	m, err := proposal.ReadStatus(e.ctx, e.st, proposaltest.Kind)
	if err != nil {
		t.Fatal(err)
	}
	if _, last := m["inb_1999"]; len(m) != 2000 || !last {
		t.Fatalf("%d entries, last kept present: %v", len(m), last)
	}
	if _, over := m["inb_2000"]; over {
		t.Fatal("an object past the limit is listed")
	}
}

// An applying proposal whose object is no longer in the list is the executor's: the pass does not touch it.
func TestApplyingProposalOfAGoneSubjectIsLeftAlone(t *testing.T) {
	e, p := applyingAt(t)
	if err := e.runSubjects(e.notify); err != nil {
		t.Fatal(err)
	}
	if got := e.only(store.ProposalApplying); got.ID != p.ID {
		t.Fatalf("applying = %+v", got)
	}
}
