package store

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
)

var legNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// legWorld is everything RelayLegFindingOf looks at. legDeadWorld is a UDP relay on IPv4 whose leg died: a fresh dead check, two
// failed monitor rounds, and IPv6 proven by a probe that passed twice.
type legWorld struct {
	Link     RelayLink
	Check    RelayCheck
	HasCheck bool
	Other    RelayOtherLeg
	HasOther bool
	Now      time.Time
}

func (w legWorld) find() RelayLegFinding {
	l := w.Link
	if w.HasCheck {
		b, _ := json.Marshal(w.Check)
		l.CheckJSON = string(b)
	} else {
		l.CheckJSON = "{}"
	}
	return RelayLegFindingOf(l, w.Other, w.HasOther, w.Now)
}

func legStage(status, code string, age time.Duration) RelayStage {
	return RelayStage{Status: status, Code: code, At: legNow.Add(-age).Unix()}
}

func legMonitor(ok bool, fails uint32, age time.Duration) *RelayMonitorCheck {
	return &RelayMonitorCheck{AtUnix: legNow.Add(-age).Unix(), OK: ok, FailStreak: fails}
}

func legBaseLink() RelayLink {
	return RelayLink{
		Relay: Relay{ID: "rly_a", Network: "udp", Mode: RelayModeAuto, Leg: RelayLegAuto, ActiveLeg: RelayFamily4, Enabled: true, State: "active",
			AppliedAt: legNow.Add(-24 * time.Hour)},
		ExitEnabled: true, ExitState: "active", ExitNodeState: "active",
		ViaNodeCaps: []string{agentcap.RelayForward, agentcap.RelayForwardV6},
	}
}

func legDeadWorld() legWorld {
	return legWorld{
		Link:     legBaseLink(),
		HasCheck: true,
		Check:    RelayCheck{At: legNow.Unix(), Leg: legStage("fail", "timeout", 10*time.Minute), Monitor: legMonitor(false, 2, time.Minute)},
		Other:    RelayOtherLeg{Family: RelayFamily6, Leg: legStage("ok", "", 10*time.Minute), OKStreak: 2, OKAt: legNow.Add(-10 * time.Minute).Unix()},
		HasOther: true,
		Now:      legNow,
	}
}

// legReturnWorld is a relay the panel moved to IPv6 six hours ago, healthy there, with the return on and IPv4 passing three probes.
func legReturnWorld() legWorld {
	w := legDeadWorld()
	w.Link.ActiveLeg, w.Link.LegReturn = RelayFamily6, true
	w.Link.LegMovedAt = legNow.Add(-relayLegReturnHold)
	w.Check = RelayCheck{At: legNow.Unix(), Leg: legStage("ok", "", 5*time.Minute), Monitor: legMonitor(true, 0, time.Minute)}
	w.Other = RelayOtherLeg{Family: RelayFamily4, Leg: legStage("ok", "", 5*time.Minute), OKStreak: 3, OKAt: legNow.Add(-5 * time.Minute).Unix()}
	return w
}

type legWant struct {
	problem, confirmed bool
	reason             string
	from, to           string // "" = no change
}

func (w legWant) check(t *testing.T, f RelayLegFinding) {
	t.Helper()
	var change string
	if f.Change != nil {
		if f.Change.Field != RelayLegChangeField {
			t.Errorf("the change is of the field %q", f.Change.Field)
		}
		change = f.Change.From + ">" + f.Change.To
	}
	want := ""
	if w.from != "" {
		want = w.from + ">" + w.to
	}
	if f.Problem != w.problem || f.Confirmed != w.confirmed || f.Reason != w.reason || change != want {
		t.Errorf("finding = problem %v, confirmed %v, reason %q, change %q; want problem %v, confirmed %v, reason %q, change %q",
			f.Problem, f.Confirmed, f.Reason, change, w.problem, w.confirmed, w.reason, want)
	}
}

var (
	legNothing      = legWant{}
	legMoveToV6     = legWant{problem: true, confirmed: true, reason: RelayLegReasonFailed, from: "ipv4", to: "ipv6"}
	legSuggestToV6  = legWant{problem: true, reason: RelayLegReasonFailed, from: "ipv4", to: "ipv6"}
	legMoveToV4     = legWant{problem: true, confirmed: true, reason: RelayLegReasonFailed, from: "ipv6", to: "ipv4"}
	legSuggestToV4  = legWant{problem: true, reason: RelayLegReasonFailed, from: "ipv6", to: "ipv4"}
	legProblemOnly  = legWant{problem: true, reason: RelayLegReasonFailed}
	legReturnToV4   = legWant{problem: true, confirmed: true, reason: RelayLegReasonReturn, from: "ipv6", to: "ipv4"}
	legWorldOnIPv6  = func(w *legWorld) { w.Link.ActiveLeg = RelayFamily6; w.Other.Family = RelayFamily4 }
	legWithheldWith = func(code string) func(*legWorld) {
		return func(w *legWorld) {
			w.Link.State, w.Link.LastError = "failed", code
			w.HasCheck = false
		}
	}
)

// The rule row by row. Every row changes one thing about the world it starts from.
func TestRelayLegFinding(t *testing.T) {
	cases := []struct {
		name  string
		world func() legWorld
		mod   func(*legWorld)
		want  legWant
	}{
		// outside the automaton
		{"a dead leg on IPv4 with IPv6 proven twice: move, confirmed", legDeadWorld, nil, legMoveToV6},
		{"the owner pinned IPv4", legDeadWorld, func(w *legWorld) { w.Link.Leg = RelayLegIPv4 }, legNothing},
		{"the owner pinned IPv6", legDeadWorld, func(w *legWorld) { w.Link.Leg = RelayLegIPv6 }, legNothing},
		{"the relay is switched off", legDeadWorld, func(w *legWorld) { w.Link.Enabled = false }, legNothing},
		{"the exit's server is off", legDeadWorld, func(w *legWorld) { w.Link.ExitEnabled = false }, legNothing},
		{"the exit's server failed", legDeadWorld, func(w *legWorld) { w.Link.ExitState = "failed" }, legNothing},
		{"the exit's node is offline", legDeadWorld, func(w *legWorld) { w.Link.ExitNodeState = "offline" }, legNothing},
		{"TCP in mode auto stands on the bridge", legDeadWorld, func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeAuto }, legNothing},
		{"TCP in mode reverse stands on the bridge", legDeadWorld, func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeReverse }, legNothing},
		{"TCP in mode dnat is the panel's to move", legDeadWorld, func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeDNAT }, legMoveToV6},
		{"UDP whatever the mode", legDeadWorld, func(w *legWorld) { w.Link.Mode = RelayModeReverse }, legMoveToV6},

		// what makes the leg in use dead
		{"a dead leg but the monitor passes", legDeadWorld, func(w *legWorld) { w.Check.Monitor = legMonitor(true, 0, time.Minute) }, legNothing},
		{"a dead leg and no monitor round yet", legDeadWorld, func(w *legWorld) { w.Check.Monitor = nil }, legNothing},
		{"a failing monitor but the leg check passed", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("ok", "", time.Minute) }, legNothing},
		{"a failing monitor and no leg check", legDeadWorld, func(w *legWorld) { w.Check.Leg = RelayStage{} }, legNothing},
		{"a failing monitor and a skipped leg check", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("skipped", "unverifiable", time.Minute) }, legNothing},
		{"no check at all", legDeadWorld, func(w *legWorld) { w.HasCheck = false }, legNothing},
		{"one failed monitor round", legDeadWorld, func(w *legWorld) { w.Check.Monitor = legMonitor(false, 1, time.Minute) }, legNothing},
		{"two failed monitor rounds", legDeadWorld, func(w *legWorld) { w.Check.Monitor = legMonitor(false, 2, time.Minute) }, legMoveToV6},
		{"many failed monitor rounds", legDeadWorld, func(w *legWorld) { w.Check.Monitor = legMonitor(false, 9, time.Minute) }, legMoveToV6},
		{"a passing monitor round with a streak left over", legDeadWorld, func(w *legWorld) { w.Check.Monitor = legMonitor(true, 5, time.Minute) }, legNothing},

		// the codes of a leg stage
		{"broken is dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "broken", time.Minute) }, legMoveToV6},
		{"refused is dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "refused", time.Minute) }, legMoveToV6},
		{"other is dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "other", time.Minute) }, legMoveToV6},
		{"no_route is dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "no_route", time.Minute) }, legMoveToV6},
		{"no_ipv6_address is dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "no_ipv6_address", time.Minute) }, legMoveToV6},
		{"lossy is not dead", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "lossy", time.Minute) }, legNothing},
		{"busy says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "busy", time.Minute) }, legNothing},
		{"an offline node says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "node_offline", time.Minute) }, legNothing},
		{"an old agent says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "agent_too_old", time.Minute) }, legNothing},
		{"an unknown code says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "never_seen", time.Minute) }, legNothing},
		{"a failure with no code says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("fail", "", time.Minute) }, legNothing},
		{"a dead code on a passing stage says nothing", legDeadWorld, func(w *legWorld) { w.Check.Leg = legStage("ok", "timeout", time.Minute) }, legNothing},

		// the other family
		{"IPv6 passed once: suggest, not confirmed", legDeadWorld, func(w *legWorld) { w.Other.OKStreak = 1 }, legSuggestToV6},
		{"IPv6 passed but no pass is counted yet", legDeadWorld, func(w *legWorld) { w.Other.OKStreak = 0 }, legSuggestToV6},
		{"IPv6 passed three times", legDeadWorld, func(w *legWorld) { w.Other.OKStreak = 3 }, legMoveToV6},
		{"IPv6 is dead too", legDeadWorld, func(w *legWorld) { w.Other.Leg = legStage("fail", "timeout", time.Minute) }, legProblemOnly},
		{"IPv6 is lossy: not proven", legDeadWorld, func(w *legWorld) { w.Other.Leg = legStage("fail", "lossy", time.Minute) }, legProblemOnly},
		{"IPv6 probe was busy", legDeadWorld, func(w *legWorld) { w.Other.Leg = legStage("fail", "busy", time.Minute) }, legProblemOnly},
		{"IPv6 probe skipped", legDeadWorld, func(w *legWorld) { w.Other.Leg = legStage("skipped", "unverifiable", time.Minute) }, legProblemOnly},
		{"IPv6 was never probed", legDeadWorld, func(w *legWorld) { w.HasOther, w.Other = false, RelayOtherLeg{} }, legProblemOnly},
		{"the probe is of the family in use", legDeadWorld, func(w *legWorld) { w.Other.Family = RelayFamily4 }, legProblemOnly},
		{"the entry's agent cannot carry IPv6", legDeadWorld, func(w *legWorld) { w.Link.ViaNodeCaps = []string{agentcap.RelayForward} }, legProblemOnly},
		{"an agent with no capabilities at all", legDeadWorld, func(w *legWorld) { w.Link.ViaNodeCaps = nil }, legProblemOnly},

		// IPv6 in use, IPv4 proven: no capability is asked for the way back to IPv4
		{"a dead IPv6 leg with IPv4 proven twice", legDeadWorld, func(w *legWorld) { legWorldOnIPv6(w) }, legMoveToV4},
		{"a dead IPv6 leg with IPv4 proven once", legDeadWorld, func(w *legWorld) { legWorldOnIPv6(w); w.Other.OKStreak = 1 }, legSuggestToV4},
		{"a dead IPv6 leg on an agent that lost the capability", legDeadWorld, func(w *legWorld) { legWorldOnIPv6(w); w.Link.ViaNodeCaps = nil }, legMoveToV4},

		// a forward the panel left out of the entry's desired state
		{"withheld: the exit has no IPv6 address", legDeadWorld, func(w *legWorld) { legWorldOnIPv6(w); legWithheldWith("no_ipv6_address")(w) }, legMoveToV4},
		{"withheld: the entry's agent is old", legDeadWorld, func(w *legWorld) { legWorldOnIPv6(w); legWithheldWith("agent_old")(w) }, legMoveToV4},
		{"withheld counts as confirmed with one pass of IPv4", legDeadWorld, func(w *legWorld) {
			legWorldOnIPv6(w)
			legWithheldWith("agent_old")(w)
			w.Other.OKStreak = 1
		}, legMoveToV4},
		{"withheld and IPv4 not proven", legDeadWorld, func(w *legWorld) {
			legWorldOnIPv6(w)
			legWithheldWith("agent_old")(w)
			w.HasOther = false
		}, legProblemOnly},
		{"withheld and IPv4 dead too", legDeadWorld, func(w *legWorld) {
			legWorldOnIPv6(w)
			legWithheldWith("no_ipv6_address")(w)
			w.Other.Leg = legStage("fail", "refused", time.Minute)
		}, legProblemOnly},
		{"failed for another reason is not withheld", legDeadWorld, func(w *legWorld) { legWithheldWith("refused")(w) }, legNothing},
		{"the code of a forward that is not failed", legDeadWorld, func(w *legWorld) { legWithheldWith("agent_old")(w); w.Link.State = "active" }, legNothing},
		{"withheld on a pinned leg", legDeadWorld, func(w *legWorld) { legWithheldWith("agent_old")(w); w.Link.Leg = RelayLegIPv6 }, legNothing},
		{"withheld on a relay that is off", legDeadWorld, func(w *legWorld) { legWithheldWith("agent_old")(w); w.Link.Enabled = false }, legNothing},

		// a healthy relay
		{"a healthy relay on IPv4", legReturnWorld, func(w *legWorld) { w.Link.ActiveLeg, w.Link.LegReturn = RelayFamily4, true }, legNothing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := tc.world()
			if tc.mod != nil {
				tc.mod(&w)
			}
			tc.want.check(t, w.find())
		})
	}
}

// The way back to IPv4 is the owner's option, and only for a healthy relay that the panel moved and that has stayed on IPv6.
func TestRelayLegReturn(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*legWorld)
		want legWant
	}{
		{"everything holds", nil, legReturnToV4},
		{"the option is off", func(w *legWorld) { w.Link.LegReturn = false }, legNothing},
		{"the owner pinned IPv6", func(w *legWorld) { w.Link.Leg = RelayLegIPv6 }, legNothing},
		{"the relay is on IPv4", func(w *legWorld) { w.Link.ActiveLeg = RelayFamily4; w.Other.Family = RelayFamily6 }, legNothing},
		{"held 5h59m59s", func(w *legWorld) { w.Link.LegMovedAt = legNow.Add(-relayLegReturnHold + time.Second) }, legNothing},
		{"held 6h exactly", func(w *legWorld) { w.Link.LegMovedAt = legNow.Add(-relayLegReturnHold) }, legReturnToV4},
		{"held 6h and a second", func(w *legWorld) { w.Link.LegMovedAt = legNow.Add(-relayLegReturnHold - time.Second) }, legReturnToV4},
		{"held 5h59m", func(w *legWorld) { w.Link.LegMovedAt = legNow.Add(-5*time.Hour - 59*time.Minute) }, legNothing},
		{"held for days", func(w *legWorld) { w.Link.LegMovedAt = legNow.Add(-72 * time.Hour) }, legReturnToV4},
		{"no move time: it stood on IPv6 before the column", func(w *legWorld) { w.Link.LegMovedAt = time.Time{} }, legNothing},
		{"the forward's applied time is not the hold", func(w *legWorld) { w.Link.AppliedAt = time.Time{} }, legReturnToV4},
		{"the forward was reported a minute ago, the move is old", func(w *legWorld) { w.Link.AppliedAt = legNow.Add(-time.Minute) }, legReturnToV4},
		{"the forward is pending", func(w *legWorld) { w.Link.State = "pending" }, legNothing},
		{"IPv4 passed twice", func(w *legWorld) { w.Other.OKStreak = 2 }, legNothing},
		{"IPv4 passed once", func(w *legWorld) { w.Other.OKStreak = 1 }, legNothing},
		{"IPv4 passed three times", func(w *legWorld) { w.Other.OKStreak = 3 }, legReturnToV4},
		{"IPv4 is dead now", func(w *legWorld) { w.Other.Leg = legStage("fail", "timeout", time.Minute) }, legNothing},
		{"IPv4 is lossy now", func(w *legWorld) { w.Other.Leg = legStage("fail", "lossy", time.Minute) }, legNothing},
		{"IPv4 was never probed", func(w *legWorld) { w.HasOther = false }, legNothing},
		{"IPv4's probe is old", func(w *legWorld) { w.Other.Leg = legStage("ok", "", time.Hour+time.Second) }, legNothing},
		{"IPv6 leg check is lossy", func(w *legWorld) { w.Check.Leg = legStage("fail", "lossy", time.Minute) }, legNothing},
		{"IPv6 leg check is old", func(w *legWorld) { w.Check.Leg = legStage("ok", "", time.Hour+time.Second) }, legNothing},
		{"IPv6 has no leg check", func(w *legWorld) { w.HasCheck = false }, legNothing},
		{"IPv6 monitor failed once", func(w *legWorld) { w.Check.Monitor = legMonitor(false, 1, time.Minute) }, legNothing},
		{"IPv6 monitor failed once but long ago", func(w *legWorld) { w.Check.Monitor = legMonitor(false, 1, time.Hour+time.Second) }, legReturnToV4},
		{"IPv6 has no monitor round", func(w *legWorld) { w.Check.Monitor = nil }, legReturnToV4},
		{"the relay is switched off", func(w *legWorld) { w.Link.Enabled = false }, legNothing},
		{"the exit's server is off", func(w *legWorld) { w.Link.ExitEnabled = false }, legNothing},
		{"TCP in mode auto stands on the bridge", func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeAuto }, legNothing},
		{"no capability is asked for the way back", func(w *legWorld) { w.Link.ViaNodeCaps = nil }, legReturnToV4},
		// IPv6 itself dead: the way back is a failed-leg move, not a return, and it needs no hold
		{"IPv6 dead: a move for the failed leg", func(w *legWorld) {
			w.Link.LegMovedAt = legNow.Add(-time.Minute)
			w.Check = RelayCheck{At: legNow.Unix(), Leg: legStage("fail", "timeout", time.Minute), Monitor: legMonitor(false, 2, time.Minute)}
		}, legMoveToV4},
		{"IPv6 dead and the option off: still a move for the failed leg", func(w *legWorld) {
			w.Link.LegReturn = false
			w.Check = RelayCheck{At: legNow.Unix(), Leg: legStage("fail", "timeout", time.Minute), Monitor: legMonitor(false, 2, time.Minute)}
		}, legMoveToV4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := legReturnWorld()
			if tc.mod != nil {
				tc.mod(&w)
			}
			tc.want.check(t, w.find())
		})
	}
}

// The evidence carries what the proposal will show.
func TestRelayLegEvidence(t *testing.T) {
	f := legDeadWorld().find()
	want := RelayLegEvidence{From: "4", To: "6", LegCode: "timeout", LegAt: legNow.Add(-10 * time.Minute).Unix(), MonitorFails: 2,
		OtherOKStreak: 2, OtherAt: legNow.Add(-10 * time.Minute).Unix()}
	if !reflect.DeepEqual(f.Evidence, want) {
		t.Errorf("evidence = %+v; want %+v", f.Evidence, want)
	}
	w := legReturnWorld()
	if e := w.find().Evidence; e.Held != relayLegReturnHold || e.From != "6" || e.To != "4" || e.OtherOKStreak != 3 {
		t.Errorf("return evidence = %+v", e)
	}
	w = legDeadWorld()
	legWorldOnIPv6(&w)
	legWithheldWith("agent_old")(&w)
	if e := w.find().Evidence; e.Withheld != "agent_old" || e.From != "6" || e.To != "4" {
		t.Errorf("withheld evidence = %+v", e)
	}
}

// LegAuto is the set of relays the panel may move.
func TestLegAuto(t *testing.T) {
	for _, tc := range []struct {
		leg, network, mode string
		want               bool
	}{
		{RelayLegAuto, "udp", RelayModeAuto, true}, {RelayLegAuto, "udp", RelayModeReverse, true}, {RelayLegAuto, "udp", RelayModeDNAT, true},
		{RelayLegAuto, "tcp", RelayModeDNAT, true}, {RelayLegAuto, "tcp", RelayModeAuto, false}, {RelayLegAuto, "tcp", RelayModeReverse, false},
		{RelayLegIPv4, "udp", RelayModeAuto, false}, {RelayLegIPv6, "udp", RelayModeAuto, false}, {RelayLegIPv6, "tcp", RelayModeDNAT, false},
		{"", "udp", RelayModeAuto, false},
	} {
		l := RelayLink{Relay: Relay{Leg: tc.leg, Network: tc.network, Mode: tc.mode}}
		if l.LegAuto() != tc.want {
			t.Errorf("leg %q, %s, mode %q: LegAuto = %v; want %v", tc.leg, tc.network, tc.mode, !tc.want, tc.want)
		}
	}
}

// When the other family is probed again.
func TestRelayOtherLegDue(t *testing.T) {
	at := legNow.Add(-time.Hour).Unix()
	probe := func(fails uint32, ok bool) RelayOtherLeg {
		o := RelayOtherLeg{Family: RelayFamily6, FailStreak: fails, Leg: RelayStage{Status: "ok", At: at}}
		if !ok {
			o.Leg = RelayStage{Status: "fail", Code: "timeout", At: at}
		}
		return o
	}
	if !(RelayOtherLeg{}).Due(legNow) {
		t.Error("no probe: due")
	}
	if !(RelayOtherLeg{Family: RelayFamily6}).Due(legNow) {
		t.Error("a probe with no time: due")
	}
	for _, tc := range []struct {
		name  string
		o     RelayOtherLeg
		since time.Duration // time since the probe at which it falls due
	}{
		{"passing", probe(0, true), 30 * time.Minute},
		{"lossy or busy: no failure counted", RelayOtherLeg{Family: RelayFamily6, Leg: RelayStage{Status: "fail", Code: "lossy", At: at}}, 30 * time.Minute},
		{"failed once", probe(1, false), 30 * time.Minute},
		{"failed twice", probe(2, false), time.Hour},
		{"failed three times", probe(3, false), 2 * time.Hour},
		{"failed four times", probe(4, false), 4 * time.Hour},
		{"failed five times", probe(5, false), 6 * time.Hour},
		{"failed sixteen times", probe(16, false), 6 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := tc.o
			o.Leg.At = legNow.Add(-tc.since + time.Second).Unix()
			if o.Due(legNow) {
				t.Errorf("due %s after the probe, a second early", tc.since)
			}
			o.Leg.At = legNow.Add(-tc.since).Unix()
			if !o.Due(legNow) {
				t.Errorf("not due %s after the probe", tc.since)
			}
			o.Leg.At = legNow.Add(-tc.since - time.Hour).Unix()
			if !o.Due(legNow) {
				t.Errorf("not due long after the probe")
			}
		})
	}
}
