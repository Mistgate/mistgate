//go:build !js

package app

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposaltest"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// legWorld is a real store with an exit de1 (an IPv6 address on its leg), an entry fi1 and a relay on leg "auto", on IPv4, that the
// entry reports as installed. The check of the leg and path is the test's: check stores what leg and path say.
type legWorld struct {
	t         *testing.T
	st        *store.Store
	proposal  store.Proposal
	leg, path store.RelayStage
	checks    int
	changed   int
	owner     string // what the owner's pin is called in the contract
	mu        sync.Mutex
}

var legBase = time.Unix(1_800_000_000, 0).UTC() // the time of the first pass of proposaltest.ApplierContract

func newLegWorld(t *testing.T, entryCaps string) *legWorld {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, q := range []string{
		`INSERT INTO node (id, name, address, ipv6_entry, state, created_at) VALUES ('nod_de1', 'de1', 'de1.example.com', '2001:db8::7', 'active', 1)`,
		`INSERT INTO node (id, name, address, state, created_at, agent_caps) VALUES ('nod_fi1', 'fi1', 'fi1.example.com', 'active', 1, '` + entryCaps + `')`,
		`INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES ('prf_hy', 'hysteria2', 'hy', '{}', 1, 1)`,
		`INSERT INTO inbound (id, profile_id, node_id, state, created_at, updated_at) VALUES ('inb_de1_hy', 'prf_hy', 'nod_de1', 'active', 1, 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	w := &legWorld{t: t, st: st, leg: store.RelayStage{Status: "ok"}, path: store.RelayStage{Status: "ok"}}
	if err := st.CreateRelay(ctx, store.Relay{ID: "rly_leg", InboundID: "inb_de1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 8443}, legBase.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	on := true
	if err := st.UpdateRelay(ctx, "rly_leg", store.RelayPatch{Enabled: &on}, legBase.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	w.reported(true, "", legBase.Add(-time.Hour))
	w.proposal = store.Proposal{ID: "prp_leg", Kind: proposal.KindRelayLeg, NodeID: "nod_fi1", Subject: "rly_leg", Status: store.ProposalApplying,
		Reason: store.RelayLegReasonFailed, DecidedAt: legBase, CreatedAt: legBase,
		Change: store.ProposalChange{Field: store.RelayLegChangeField, From: "ipv4", To: "ipv6"}}
	return w
}

func (w *legWorld) applier() proposal.Applier {
	return relayLegApplier(w.st, func() { w.mu.Lock(); w.changed++; w.mu.Unlock() }, w.check)
}

func (w *legWorld) link() store.RelayLink {
	w.t.Helper()
	l, err := w.st.RelayLink(context.Background(), "rly_leg")
	if err != nil {
		w.t.Fatal(err)
	}
	return l
}

// reported is what the entry's agent says of its forward, at the given time.
func (w *legWorld) reported(ok bool, msg string, at time.Time) {
	w.t.Helper()
	if err := w.st.RelaysApplied(context.Background(), "nod_fi1", []store.RelayApplied{{ID: "rly_leg", OK: ok, Error: msg, ToIP: "x"}}, at); err != nil {
		w.t.Fatal(err)
	}
}

// check is Fleet.CheckRelay: it stores what leg and path say for the target of the family the relay is on.
func (w *legWorld) check(ctx context.Context, id string) (store.RelayCheck, error) {
	w.mu.Lock()
	w.checks++
	w.mu.Unlock()
	return w.storeCheck(w.link().AppliedAt.Unix()+1, w.leg, w.path), nil
}

func (w *legWorld) storeCheck(at int64, leg, path store.RelayStage) store.RelayCheck {
	w.t.Helper()
	to := "de1.example.com:443"
	if w.link().ActiveFamily() == store.RelayFamily6 {
		to = "[2001:db8::7]:443"
	}
	c := store.RelayCheck{At: at, Network: "udp", Port: 8443, To: to, Leg: leg, Path: path}
	c.Settle()
	if err := w.st.SetRelayCheck(context.Background(), "rly_leg", c); err != nil {
		w.t.Fatal(err)
	}
	return c
}

// settle is the entry reporting the new forward and a check of it passing.
func (w *legWorld) settle() {
	w.reported(true, "", legBase.Add(30*time.Second))
	w.storeCheck(legBase.Add(31*time.Second).Unix(), store.RelayStage{Status: "ok"}, store.RelayStage{Status: "ok"})
}

func (w *legWorld) family() string { return legWordOf(w.link().ActiveFamily()) }

func legWordOf(family string) string {
	if family == store.RelayFamily6 {
		return "ipv6"
	}
	return "ipv4"
}

func (w *legWorld) pass(a proposal.Applier, at time.Time) proposal.Result {
	return a(context.Background(), w.proposal, at)
}

func TestRelayLegApplierContract(t *testing.T) {
	proposaltest.ApplierContract(t, func(t *testing.T) proposaltest.Case {
		w := newLegWorld(t, "relay-forward/1 relay-forward/2")
		ctx := context.Background()
		return proposaltest.Case{
			Proposal: w.proposal,
			Applier:  w.applier,
			Get: func() string {
				if l := w.link(); l.Leg != store.RelayLegAuto {
					return w.owner
				}
				return w.family()
			},
			Set: func(v string) {
				switch v {
				case "ipv6":
					if _, err := w.st.MoveRelayLeg(ctx, "rly_leg", store.RelayFamily4, store.RelayFamily6, legBase); err != nil {
						t.Fatal(err)
					}
				default: // the owner pins the leg
					w.owner = v
					pin := store.RelayLegIPv4
					if err := w.st.UpdateRelay(ctx, "rly_leg", store.RelayPatch{Leg: &pin}, legBase); err != nil {
						t.Fatal(err)
					}
				}
			},
			Settle: w.settle,
			Reject: func() { w.reported(false, "listen failed", legBase.Add(30*time.Second)) },
		}
	})
}

func TestRelayLegApplierMovesOnlyWhenTheEntryCanCarryIPv6(t *testing.T) {
	w := newLegWorld(t, "relay-forward/1")
	r := w.pass(w.applier(), legBase)
	if r.Status != store.ProposalFailed || r.Code != "agent_old" {
		t.Fatalf("the entry has no relay-forward/2: %+v", r)
	}
	if l := w.link(); l.ActiveFamily() != store.RelayFamily4 || l.State != "active" || w.changed != 0 {
		t.Fatalf("something was written: family %q state %q, %d state changes", l.ActiveFamily(), l.State, w.changed)
	}
	// the other way needs nothing of the entry
	w.proposal.Change.From, w.proposal.Change.To = "ipv6", "ipv4"
	if _, err := w.st.MoveRelayLeg(context.Background(), "rly_leg", "4", "6", legBase); err != nil {
		t.Fatal(err)
	}
	if r := w.pass(w.applier(), legBase); r.Status != "" || w.family() != "ipv4" {
		t.Fatalf("the move to IPv4 of an old entry: %+v, family %q", r, w.family())
	}
}

func TestRelayLegApplierPutsTheLegBackWhenTheEntryNeverReports(t *testing.T) {
	w := newLegWorld(t, "relay-forward/1 relay-forward/2")
	a := w.applier()
	if r := w.pass(a, legBase); r.Status != "" || w.family() != "ipv6" || w.changed != 1 {
		t.Fatalf("first pass: %+v, family %q, %d state changes", r, w.family(), w.changed)
	}
	if r := w.pass(a, legBase.Add(14*time.Minute)); r.Status != "" || w.family() != "ipv6" {
		t.Fatalf("after 14 minutes: %+v, family %q", r, w.family())
	}
	r := w.pass(a, legBase.Add(15*time.Minute))
	if r.Status != store.ProposalFailed || r.Code != "node_offline" || w.family() != "ipv4" || w.changed != 2 {
		t.Fatalf("after 15 minutes: %+v, family %q, %d state changes", r, w.family(), w.changed)
	}
}

func TestRelayLegApplierPutsTheLegBackWhenTheNewTargetFails(t *testing.T) {
	for _, tc := range []struct {
		name      string
		leg, path store.RelayStage
		code      string
		param     string
	}{
		{"the leg is dead", store.RelayStage{Status: "fail", Code: "timeout"}, store.RelayStage{Status: "skipped"}, "leg_failed", "timeout"},
		{"the path is dead", store.RelayStage{Status: "ok"}, store.RelayStage{Status: "fail", Code: "refused"}, "path_failed", "refused"},
		{"a code that is not a code", store.RelayStage{Status: "fail", Code: "dial 203.0.113.9:443 failed"}, store.RelayStage{}, "leg_failed", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newLegWorld(t, "relay-forward/1 relay-forward/2")
			w.leg, w.path = tc.leg, tc.path
			a := w.applier()
			w.pass(a, legBase)
			w.reported(true, "", legBase.Add(30*time.Second))
			if r := w.pass(a, legBase.Add(time.Minute)); r.Status != "" || w.checks != 1 {
				t.Fatalf("an installed forward with no check of its target: %+v, %d checks made, want one and still going", r, w.checks)
			}
			r := w.pass(a, legBase.Add(2*time.Minute))
			if r.Status != store.ProposalFailed || r.Code != tc.code || r.Params["code"] != tc.param {
				t.Fatalf("result %+v, want failed %s with %q", r, tc.code, tc.param)
			}
			if w.family() != "ipv4" || w.checks != 1 {
				t.Fatalf("family %q, %d checks", w.family(), w.checks)
			}
		})
	}
}

// A check that could not tell (busy) is made again after a minute and not before; when it still cannot tell after 15 minutes the leg
// goes back, the proposal never waits for its hour.
func TestRelayLegApplierDoesNotLeaveALegOnACheckThatCannotTell(t *testing.T) {
	w := newLegWorld(t, "relay-forward/1 relay-forward/2")
	w.leg, w.path = store.RelayStage{Status: "skipped", Code: "busy"}, store.RelayStage{}
	a := w.applier()
	w.pass(a, legBase)
	w.reported(true, "", legBase.Add(30*time.Second))
	for _, tc := range []struct {
		at     time.Duration
		checks int
	}{
		{time.Minute, 1},                  // no check of the new target yet: made, stored at 31 s
		{80 * time.Second, 1},             // 49 s after it: too soon
		{95 * time.Second, 2},             // 64 s after it: once more
		{14*time.Minute + time.Second, 3}, // still nothing the check can say
	} {
		if r := w.pass(a, legBase.Add(tc.at)); r.Status != "" || w.checks != tc.checks {
			t.Fatalf("at +%v: %+v, %d checks, want %d and still going", tc.at, r, w.checks, tc.checks)
		}
	}
	r := w.pass(a, legBase.Add(15*time.Minute))
	if r.Status != store.ProposalFailed || r.Code != "path_failed" || r.Params["code"] != "inconclusive" || w.family() != "ipv4" {
		t.Fatalf("after 15 minutes: %+v, family %q", r, w.family())
	}
}

func TestRelayLegApplierStaleCases(t *testing.T) {
	ctx := context.Background()
	t.Run("the relay is gone", func(t *testing.T) {
		w := newLegWorld(t, "relay-forward/1 relay-forward/2")
		if err := w.st.DeleteRelay(ctx, "rly_leg"); err != nil {
			t.Fatal(err)
		}
		if r := w.pass(w.applier(), legBase); r.Status != store.ProposalStale || r.Code != "subject_gone" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("the relay is switched off", func(t *testing.T) {
		w := newLegWorld(t, "relay-forward/1 relay-forward/2")
		off := false
		if err := w.st.UpdateRelay(ctx, "rly_leg", store.RelayPatch{Enabled: &off}, legBase); err != nil {
			t.Fatal(err)
		}
		if r := w.pass(w.applier(), legBase); r.Status != store.ProposalStale || r.Code != "changed_meanwhile" || w.family() != "ipv4" {
			t.Fatalf("%+v, family %q", r, w.family())
		}
	})
	t.Run("the change is not a leg move", func(t *testing.T) {
		w := newLegWorld(t, "relay-forward/1 relay-forward/2")
		w.proposal.Change.Field = "port"
		if r := w.pass(w.applier(), legBase); r.Status != store.ProposalStale {
			t.Fatalf("%+v", r)
		}
	})
}

// Two executors on the same applying proposal: one event, one result.
func TestRelayLegApplierTwoExecutorsEndTheProposalOnce(t *testing.T) {
	w := newLegWorld(t, "relay-forward/1 relay-forward/2")
	ctx := context.Background()
	p, _, err := w.st.InsertProposal(ctx, store.NewProposal{Kind: proposal.KindRelayLeg, NodeID: "nod_fi1", Subject: "rly_leg",
		Reason: store.RelayLegReasonFailed, Status: store.ProposalApplying, Change: w.proposal.Change}, legBase)
	if err != nil {
		t.Fatal(err)
	}
	appliers := map[string]proposal.Applier{proposal.KindRelayLeg: w.applier()}
	if err := proposal.Execute(ctx, w.st, appliers, nil, legBase); err != nil { // the move
		t.Fatal(err)
	}
	w.settle()
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := proposal.Execute(ctx, w.st, appliers, nil, legBase.Add(time.Minute)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got, _ := w.st.GetProposal(ctx, p.ID); got.Status != store.ProposalApplied {
		t.Fatalf("the proposal is %+v", got)
	}
	var n int
	if err := w.st.R.QueryRowContext(ctx, `SELECT count(*) FROM event WHERE code = 'proposal_applied'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("proposal_applied events = %d (%v), want 1", n, err)
	}
	if w.family() != "ipv6" {
		t.Fatalf("family %q", w.family())
	}
}
