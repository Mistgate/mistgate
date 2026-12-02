package health

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The relay_leg automaton on a real store: the evaluator reads the relay, the rule (store.RelayLegFindingOf) judges it, proposal.Run
// writes what the owner's mode and the limits allow.

// legAuto is otherLegEnv with the automaton on; notified collects what Run tells the owner.
type legAuto struct {
	*env
	id       string
	notified []string
}

func newLegAuto(t *testing.T) *legAuto {
	t.Helper()
	e, id := otherLegEnv(t)
	a := &legAuto{env: e, id: id}
	e.s.EnableRelayLegProposals(func(p store.Proposal, what string) { a.notified = append(a.notified, p.ID+":"+what) })
	return a
}

// scene is the world the rule needs: the leg in use has a fresh dead check and a monitor that failed twice, the other family has
// passed the probes it was made to pass (each 30 minutes after the one before), and the leg and monitor are fresh again at the end.
func (a *legAuto) scene(probes int) {
	a.t.Helper()
	for i := 0; i < probes; i++ {
		if i > 0 {
			a.clock.Advance(relayOtherLegStep())
		}
		a.probe()
	}
	a.deadLeg()
}

func relayOtherLegStep() time.Duration { return 30 * time.Minute }

func (a *legAuto) probe() {
	a.t.Helper()
	if _, err := a.fl.otherLeg(a.ctx, a.id); err != nil {
		a.t.Fatal(err)
	}
}

// target is the address:port of the exit on the leg in use and the key of the monitor of that target.
func (a *legAuto) target() (to, key string) {
	a.t.Helper()
	a.s.invalidateSnapshot()
	sn, err := a.s.snapshot(a.ctx)
	if err != nil {
		a.t.Fatal(err)
	}
	t := sn.relayTargets[relayTargetID(a.id)]
	if t == nil {
		a.t.Fatalf("no target for %s", a.id)
	}
	link, err := a.st.RelayLink(a.ctx, a.id)
	if err != nil {
		a.t.Fatal(err)
	}
	doctors, err := a.st.IPv6Doctors(a.ctx)
	if err != nil {
		a.t.Fatal(err)
	}
	exit := sn.targets[link.InboundID] // the relay target's own listen port is the entry's
	host, _ := exit.node.Addrs(doctors).LegHost(link.ActiveFamily())
	return exit.in.RelayExit(host, exit.spec.Listen.Port).String(), t.relay.key
}

// deadLeg stores the check and the two failed rounds of the leg in use, made now.
func (a *legAuto) deadLeg() {
	a.t.Helper()
	to, key := a.target()
	now := a.clock.Now()
	c := store.RelayCheck{At: now.Unix(), Network: "udp", Port: 8443, To: to,
		Leg: store.RelayStage{Status: "fail", Code: "timeout", At: now.Unix()}, Path: store.RelayStage{Status: "skipped"}}
	c.Settle()
	if err := a.st.SetRelayCheck(a.ctx, a.id, c); err != nil {
		a.t.Fatal(err)
	}
	m := store.RelayMonitorCheck{AtUnix: now.Unix(), OK: false, Stage: "leg", Code: "timeout", FailStreak: 2, TargetKey: key}
	if err := a.st.SetRelayMonitorCheck(a.ctx, a.id, m); err != nil {
		a.t.Fatal(err)
	}
}

// healthyLeg stores a passing check and round of the leg in use, made now.
func (a *legAuto) healthyLeg() {
	a.t.Helper()
	to, key := a.target()
	now := a.clock.Now()
	c := store.RelayCheck{At: now.Unix(), Network: "udp", Port: 8443, To: to,
		Leg: store.RelayStage{Status: "ok", At: now.Unix()}, Path: store.RelayStage{Status: "ok", At: now.Unix()}}
	c.Settle()
	if err := a.st.SetRelayCheck(a.ctx, a.id, c); err != nil {
		a.t.Fatal(err)
	}
	if err := a.st.SetRelayMonitorCheck(a.ctx, a.id, store.RelayMonitorCheck{AtUnix: now.Unix(), OK: true, TargetKey: key}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *legAuto) proposals() []store.Proposal {
	a.t.Helper()
	list, err := a.st.ListProposals(a.ctx, store.ProposalFilter{Kind: proposal.KindRelayLeg, Limit: 200})
	if err != nil {
		a.t.Fatal(err)
	}
	return list
}

// only is the one proposal of the relay, or fails.
func (a *legAuto) only(status string) store.Proposal {
	a.t.Helper()
	list := a.proposals()
	if len(list) != 1 || list[0].Status != status {
		a.t.Fatalf("proposals = %+v, want one %s", list, status)
	}
	return list[0]
}

func (a *legAuto) mode(scope, id, mode string) {
	a.t.Helper()
	if err := a.st.SetAutomationMode(a.ctx, proposal.KindRelayLeg, scope, id, mode, "", a.clock.Now()); err != nil {
		a.t.Fatal(err)
	}
}

func (a *legAuto) hold() string {
	a.t.Helper()
	m, err := proposal.ReadStatus(a.ctx, a.st, proposal.KindRelayLeg)
	if err != nil {
		a.t.Fatal(err)
	}
	return m[a.id].Hold
}

func TestDeadIPv4WithALiveIPv6IsProposedOnce(t *testing.T) {
	a := newLegAuto(t)
	a.scene(1)
	a.evaluate()
	p := a.only(store.ProposalAwaiting)
	if p.Subject != a.id || p.NodeID != "fi1" || p.Reason != store.RelayLegReasonFailed ||
		p.Change.Field != store.RelayLegChangeField || p.Change.From != "ipv4" || p.Change.To != "ipv6" {
		t.Fatalf("proposal = %+v", p)
	}
	if len(p.Facts) == 0 || p.Facts[0].Code != "relay_leg_reconnect" {
		t.Fatalf("facts = %+v", p.Facts)
	}
	sources := map[string]store.Evidence{}
	for _, w := range p.Why {
		sources[w.Source] = w
	}
	if sources["relay_leg_check"].Params["code"] != "timeout" || sources["relay_leg_check"].Params["family"] != "ipv4" ||
		sources["relay_monitor"].Count != 2 || sources["relay_other_leg"].Params["family"] != "ipv6" || sources["relay_other_leg"].Verdict != "reach" {
		t.Fatalf("evidence = %+v", p.Why)
	}
	if len(a.notified) != 1 || a.notified[0] != p.ID+":"+proposal.NotifyCreated {
		t.Fatalf("the owner was told %v, want one created", a.notified)
	}
	// and not again, however often the evaluator runs
	a.evaluate()
	a.clock.Advance(time.Minute)
	a.evaluate()
	a.only(store.ProposalAwaiting)
	if len(a.notified) != 1 {
		t.Fatalf("the owner was told again: %v", a.notified)
	}
}

func TestNoProposalWithoutAProvenOtherFamily(t *testing.T) {
	for _, tc := range []struct{ name, why string }{
		{"nothing probed", "no_target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newLegAuto(t)
			a.deadLeg()
			a.evaluate()
			if list := a.proposals(); len(list) != 0 {
				t.Fatalf("proposals = %+v", list)
			}
			if got := a.hold(); got != tc.why {
				t.Fatalf("hold = %q, want %q", got, tc.why)
			}
		})
	}
	t.Run("the other family is dead too", func(t *testing.T) {
		a := newLegAuto(t)
		a.fl.otherLeg = a.storingProbe(store.RelayStage{Status: "fail", Code: "timeout"})
		a.scene(1)
		a.evaluate()
		if list := a.proposals(); len(list) != 0 || a.hold() != "no_target" {
			t.Fatalf("proposals = %+v, hold %q", list, a.hold())
		}
	})
	t.Run("the entry cannot carry IPv6", func(t *testing.T) {
		a := newLegAuto(t)
		a.exec(`UPDATE node SET agent_caps = 'relay-forward/1' WHERE id = 'fi1'`)
		a.scene(1)
		a.evaluate()
		if list := a.proposals(); len(list) != 0 || a.hold() != "no_target" {
			t.Fatalf("proposals = %+v, hold %q", list, a.hold())
		}
	})
	t.Run("a relay the owner pinned", func(t *testing.T) {
		a := newLegAuto(t)
		a.exec(`UPDATE relay SET leg = 'ipv4' WHERE id = ?`, a.id)
		a.scene(1)
		a.evaluate()
		if list := a.proposals(); len(list) != 0 {
			t.Fatalf("proposals = %+v", list)
		}
	})
	t.Run("a TCP relay the bridge serves", func(t *testing.T) {
		a := newLegAuto(t)
		a.exec(`UPDATE relay SET network = 'tcp' WHERE id = ?`, a.id)
		a.scene(1)
		a.evaluate()
		if list := a.proposals(); len(list) != 0 {
			t.Fatalf("proposals = %+v", list)
		}
	})
}

func TestAwaitingProposalEndsWhenTheRelayChanges(t *testing.T) {
	stale := func(t *testing.T, a *legAuto, code string) {
		t.Helper()
		list := a.proposals()
		if len(list) != 1 || list[0].Status != store.ProposalStale || list[0].OutcomeCode != code {
			t.Fatalf("proposals = %+v, want one stale %s", list, code)
		}
	}
	t.Run("the owner moved it", func(t *testing.T) {
		a := newLegAuto(t)
		a.scene(1)
		a.evaluate()
		a.only(store.ProposalAwaiting)
		six := store.RelayLegIPv6
		if err := a.st.UpdateRelay(a.ctx, a.id, store.RelayPatch{Leg: &six}, a.clock.Now()); err != nil {
			t.Fatal(err)
		}
		a.evaluate()
		stale(t, a, "resolved")
	})
	t.Run("the relay is switched off", func(t *testing.T) {
		a := newLegAuto(t)
		a.scene(1)
		a.evaluate()
		a.only(store.ProposalAwaiting)
		off := false
		if err := a.st.UpdateRelay(a.ctx, a.id, store.RelayPatch{Enabled: &off}, a.clock.Now()); err != nil {
			t.Fatal(err)
		}
		a.evaluate()
		stale(t, a, "subject_gone")
	})
	t.Run("the relay is deleted", func(t *testing.T) {
		a := newLegAuto(t)
		a.scene(1)
		a.evaluate()
		a.only(store.ProposalAwaiting)
		if err := a.st.DeleteRelay(a.ctx, a.id); err != nil {
			t.Fatal(err)
		}
		a.evaluate()
		stale(t, a, "subject_gone")
	})
	t.Run("the relay works again", func(t *testing.T) {
		a := newLegAuto(t)
		a.scene(1)
		a.evaluate()
		a.only(store.ProposalAwaiting)
		a.clock.Advance(time.Minute)
		a.healthyLeg()
		a.evaluate()
		stale(t, a, "resolved")
	})
	t.Run("the owner switched the automaton off for this relay", func(t *testing.T) {
		a := newLegAuto(t)
		a.scene(1)
		a.evaluate()
		a.only(store.ProposalAwaiting)
		a.mode(store.AutomationScopeServer, a.id, store.AutomationOff)
		a.evaluate()
		stale(t, a, "mode_off")
		if a.hold() != proposal.HoldOff {
			t.Fatalf("hold = %q", a.hold())
		}
	})
}

// "off" on the relay's id (scope server, as GetAutomation resolves the subject of a relay) keeps the panel from proposing at all.
func TestAutomationOffForTheRelayProposesNothing(t *testing.T) {
	a := newLegAuto(t)
	a.mode(store.AutomationScopeServer, a.id, store.AutomationOff)
	a.scene(1)
	a.evaluate()
	if list := a.proposals(); len(list) != 0 || a.hold() != proposal.HoldOff {
		t.Fatalf("proposals = %+v, hold %q", list, a.hold())
	}
	// the mode of the entry node does the same for all its relays
	a.mode(store.AutomationScopeServer, a.id, "")
	a.mode(store.AutomationScopeNode, "fi1", store.AutomationOff)
	a.evaluate()
	if list := a.proposals(); len(list) != 0 {
		t.Fatalf("proposals = %+v", list)
	}
}

// In mode auto the panel acts only when the other family passed twice, 30 minutes apart; one probe is a hold, not a move.
func TestAutoModeActsOnTheSecondProbe(t *testing.T) {
	a := newLegAuto(t)
	a.mode(store.AutomationScopePanel, "", store.AutomationAuto)
	a.scene(1)
	a.evaluate()
	if list := a.proposals(); len(list) != 0 || a.hold() != proposal.HoldAwaitingConfirm {
		t.Fatalf("after one probe: proposals = %+v, hold %q", list, a.hold())
	}
	a.clock.Advance(relayOtherLegStep())
	a.probe()
	a.deadLeg()
	a.evaluate()
	p := a.only(store.ProposalApplying)
	if p.DecidedBy != "" || p.Change.From != "ipv4" || p.Change.To != "ipv6" || p.Reason != store.RelayLegReasonFailed {
		t.Fatalf("proposal = %+v", p)
	}
	// the executor has it now: another pass changes nothing
	a.evaluate()
	a.only(store.ProposalApplying)
}

// A relay the panel moved is not moved again within the hour, or more than four times in a day.
func TestRelayLegLimits(t *testing.T) {
	a := newLegAuto(t)
	a.scene(2)
	a.evaluate()
	p := a.only(store.ProposalAwaiting)
	if _, err := a.st.AcceptProposal(a.ctx, p.ID, "", a.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.FinishProposal(a.ctx, p.ID, store.ProposalApplied, "", nil, a.clock.Now()); err != nil {
		t.Fatal(err)
	}
	a.clock.Advance(20 * time.Minute)
	a.scene(1) // the relay is dead on its new family too, and the old one passes: the panel waits out the hour
	a.evaluate()
	if open, _ := a.st.OpenProposals(a.ctx, proposal.KindRelayLeg); len(open) != 0 || a.hold() != proposal.HoldCooldown {
		t.Fatalf("within the hour: %+v, hold %q", open, a.hold())
	}
}

// With leg_return on, a relay held on IPv6 for six hours whose IPv4 passed three probes is proposed back; with it off, never.
func TestReturnToIPv4IsProposedOnlyWhenTheOwnerAsked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ret    string
		want   int
		moved  time.Duration
		probes int
	}{
		{"on", "1", 1, 6 * time.Hour, 3},
		{"off", "0", 0, 6 * time.Hour, 3},
		{"held too short", "1", 0, 2 * time.Hour, 3},
		{"two probes", "1", 0, 6*time.Hour + time.Minute, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newLegAuto(t)
			a.exec(`UPDATE relay SET active_leg = '6', leg_return = ?, leg_moved_at = ? WHERE id = ?`, tc.ret, a.clock.Now().Add(-tc.moved).Unix(), a.id)
			a.fl.otherLeg = a.storingProbe(store.RelayStage{Status: "ok"})
			for i := 0; i < tc.probes; i++ {
				if i > 0 {
					a.clock.Advance(relayOtherLegStep())
				}
				a.probe()
			}
			a.healthyLeg()
			a.evaluate()
			list := a.proposals()
			if len(list) != tc.want {
				t.Fatalf("proposals = %+v, want %d", list, tc.want)
			}
			if tc.want == 1 {
				p := list[0]
				if p.Status != store.ProposalAwaiting || p.Reason != store.RelayLegReasonReturn || p.Change.From != "ipv6" || p.Change.To != "ipv4" {
					t.Fatalf("proposal = %+v", p)
				}
				if len(p.Facts) != 2 || p.Facts[1].Code != "relay_leg_return" || p.Facts[1].Params["hours"] != "7" {
					t.Fatalf("facts = %+v", p.Facts)
				}
				for _, w := range p.Why {
					for _, v := range w.Params {
						if strings.Contains(v, ".") || strings.Contains(v, ":") {
							t.Fatalf("evidence %+v carries something that looks like an address", w)
						}
					}
				}
			}
		})
	}
}

// A relay whose exit has no address on its leg is withheld: it has no target, and the automaton still sees it.
func TestWithheldRelayReachesTheAutomaton(t *testing.T) {
	a := newLegAuto(t)
	a.exec(`UPDATE node SET ipv6_entry = '' WHERE id = 'de1'`)
	// a leg on IPv6 with no address is how a withheld relay looks: the panel did not send its forward
	a.exec(`UPDATE relay SET active_leg = '6', state = 'failed', last_error = 'no_ipv6_address', leg_moved_at = ? WHERE id = ?`, a.clock.Now().Unix(), a.id)
	a.fl.otherLeg = a.storingProbe(store.RelayStage{Status: "ok"})
	a.probe() // IPv4 passes
	a.evaluate()
	p := a.only(store.ProposalAwaiting)
	if p.Change.From != "ipv6" || p.Change.To != "ipv4" || p.Reason != store.RelayLegReasonFailed {
		t.Fatalf("proposal = %+v", p)
	}
	found := false
	for _, w := range p.Why {
		found = found || w.Source == "relay_leg_withheld" && w.Params["code"] == "no_ipv6_address"
	}
	if !found {
		t.Fatalf("evidence = %+v", p.Why)
	}
}

// A process that did not turn the automaton on probes nothing, reads no probe and makes no proposal.
func TestWithoutTheHookTheProcessDoesNotTakePartInTheAutomaton(t *testing.T) {
	e, id := otherLegEnv(t)
	e.s.otherLeg, e.s.legScan, e.s.relayLeg = nil, nil, nil
	a := &legAuto{env: e, id: id}
	a.scene(1)
	a.evaluate()
	e.relayRound(t, id)
	if list := a.proposals(); len(list) != 0 || e.probes() != 0 {
		t.Fatalf("proposals = %+v, probes %d", list, e.probes())
	}
	if sn, _ := e.s.snapshot(e.ctx); len(sn.legs) != 0 {
		t.Fatalf("the snapshot read the probes: %+v", sn.legs)
	}
	if e.s.RelayLegProposals() {
		t.Fatal("the hook is on")
	}
	e.s.EnableRelayLegProposals(nil)
	if !e.s.RelayLegProposals() {
		t.Fatal("the hook is off")
	}
}

// With no relay and nothing left of an earlier pass the automaton costs no store call: the status it needs came with the settings the
// evaluator reads anyway. The store is closed here, so any call of the pass would fail and be logged.
func TestNoRelayAndNoStatusCostsNoStoreCall(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	e.s.log = slog.New(slog.NewTextHandler(&buf, nil))
	e.s.EnableRelayLegProposals(nil)
	e.st.Close()
	statusKey := proposal.StatusKey(proposal.KindRelayLeg)
	run := func(ctx context.Context) bool {
		buf.Reset()
		e.s.runRelayLegProposals(ctx, e.clock.Now(), nil, nil, nil, nil)
		return buf.Len() > 0 // the pass ran and its first store call failed
	}
	pass := func(v map[string]string) context.Context { return context.WithValue(e.ctx, passSettingsKey{}, v) }
	for name, c := range map[string]struct {
		ctx context.Context
		ran bool
	}{
		"empty status":           {pass(map[string]string{}), false},
		"empty object":           {pass(map[string]string{statusKey: "{}"}), false},
		"a status entry is left": {pass(map[string]string{statusKey: `{"r":{}}`}), true},
		"the read failed":        {e.ctx, true},
	} {
		if got := run(c.ctx); got != c.ran {
			t.Errorf("%s: the pass ran = %v, want %v (log %q)", name, got, c.ran, buf.String())
		}
	}
}
