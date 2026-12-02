package store

import (
	"testing"
	"time"
)

// These tests came out of a manual mutation run over RelayLegFindingOf and RelayOtherLeg.Due: each one fails when the line it
// names is changed (the table of mutants is in the report of the commit that added them). The rows of relay_leg_auto_test.go catch
// most of the other mutants; the boundaries and the evidence that is used in more than one place are pinned here.

// An hour is fresh to the second, and a record from the future is not: the same age for the leg check, the monitor round, the
// probe of the other family and (for a return) the leg check of the leg in use.
//
// mutants: relayLegFresh counts `<=` as `<`; the age is not bounded below (`age >= 0`); the freshness of the leg check, of the
// monitor round, of the probe of the other family or of the healthy leg is dropped.
func TestLegEvidenceFreshness(t *testing.T) {
	const hour = time.Hour
	ages := []struct {
		name string
		age  time.Duration
		ok   bool
	}{{"just made", 0, true}, {"59m59s", hour - time.Second, true}, {"exactly an hour", hour, true}, {"an hour and a second", hour + time.Second, false},
		{"a second in the future", -time.Second, false}}

	for _, a := range ages {
		t.Run("leg check, "+a.name, func(t *testing.T) {
			w := legDeadWorld()
			w.Check.Leg = legStage("fail", "timeout", a.age)
			want := legNothing
			if a.ok {
				want = legMoveToV6
			}
			want.check(t, w.find())
		})
		t.Run("monitor round, "+a.name, func(t *testing.T) {
			w := legDeadWorld()
			w.Check.Monitor = legMonitor(false, 2, a.age)
			want := legNothing
			if a.ok {
				want = legMoveToV6
			}
			want.check(t, w.find())
		})
		t.Run("probe of the other family, "+a.name, func(t *testing.T) {
			w := legDeadWorld()
			w.Other.Leg = legStage("ok", "", a.age)
			want := legProblemOnly
			if a.ok {
				want = legMoveToV6
			}
			want.check(t, w.find())
		})
		t.Run("probe of IPv4 for a return, "+a.name, func(t *testing.T) {
			w := legReturnWorld()
			w.Other.Leg = legStage("ok", "", a.age)
			want := legNothing
			if a.ok {
				want = legReturnToV4
			}
			want.check(t, w.find())
		})
		t.Run("leg check of a healthy IPv6, "+a.name, func(t *testing.T) {
			w := legReturnWorld()
			w.Check.Leg = legStage("ok", "", a.age)
			want := legNothing
			if a.ok {
				want = legReturnToV4
			}
			want.check(t, w.find())
		})
		t.Run("failed round of IPv6 that stops a return, "+a.name, func(t *testing.T) {
			w := legReturnWorld()
			w.Check.Monitor = legMonitor(false, 1, a.age)
			want := legReturnToV4
			if a.ok {
				want = legNothing
			}
			want.check(t, w.find())
		})
	}
}

// A leg that is dead and a monitor that fails are two sources, and the rule needs both; neither alone is a problem, and a stage
// that merely failed (not dead) with a failing monitor is not either.
//
// mutants: `curDead && monFail` becomes `||`; the monitor's own verdict (`!check.Monitor.OK`) is dropped; `legDead(code)` becomes
// `Status != "ok"` (every failure is a dead leg).
func TestLegProblemNeedsBothSources(t *testing.T) {
	w := legDeadWorld()
	w.Check.Monitor = legMonitor(true, 3, time.Minute) // passing, with a streak left over: the streak alone is nothing
	legNothing.check(t, w.find())

	w = legDeadWorld()
	w.Check.Leg = legStage("ok", "", time.Minute)
	legNothing.check(t, w.find())

	for _, code := range []string{"lossy", "busy", "node_offline", "agent_too_old", "exit_offline", "spec", "failed"} {
		w = legDeadWorld()
		w.Check.Leg = legStage("fail", code, time.Minute)
		if f := w.find(); f.Problem || f.Change != nil {
			t.Errorf("%s with a failing monitor is a problem: %+v", code, f)
		}
	}
	for _, status := range []string{"skipped", "", "running"} {
		w = legDeadWorld()
		w.Check.Leg = legStage(status, "timeout", time.Minute)
		if f := w.find(); f.Problem {
			t.Errorf("a %q stage with a dead code is a problem: %+v", status, f)
		}
	}
}

// What mode auto may act on is the evidence of two probes, or the code that withheld the forward; nothing else.
//
// mutants: `OKStreak >= 2` becomes `> 2` or `>= 1`, and the constant 2 becomes 1; `withheld ||` is dropped from Confirmed.
func TestLegConfirmedNeedsTwoProbes(t *testing.T) {
	for streak, confirmed := range map[uint32]bool{0: false, 1: false, 2: true, 3: true, 16: true} {
		w := legDeadWorld()
		w.Other.OKStreak = streak
		f := w.find()
		if f.Change == nil || f.Confirmed != confirmed {
			t.Errorf("a leg moved after %d passes: %+v", streak, f)
		}
		w = legDeadWorld() // on IPv6 the same, to IPv4
		legWorldOnIPv6(&w)
		w.Other.OKStreak = streak
		if f := w.find(); f.Change == nil || f.Confirmed != confirmed {
			t.Errorf("a leg moved back after %d passes: %+v", streak, f)
		}
	}
	for _, code := range []string{"no_ipv6_address", "agent_old"} {
		w := legDeadWorld()
		legWorldOnIPv6(&w)
		legWithheldWith(code)(&w)
		w.Other.OKStreak = 0
		if f := w.find(); !f.Problem || f.Change == nil || !f.Confirmed {
			t.Errorf("%s: a withheld forward is its own proof: %+v", code, f)
		}
	}
}

// A return needs three passes of IPv4, not two; the two-pass count that lets mode auto leave a failing leg is not enough to go back
// from a working one.
//
// mutants: the constant 3 becomes 2 (relayLegReturnStreak); `OKStreak >= 3` becomes `> 3`; the six hours (relayLegReturnHold)
// become 0; the hold's `>=` becomes `>`; `l.LegReturn &&` is dropped.
func TestLegReturnIsStricterThanALeave(t *testing.T) {
	w := legReturnWorld()
	w.Other.OKStreak = 2
	if f := w.find(); f.Problem {
		t.Errorf("a return after two passes: %+v", f)
	}
	w = legReturnWorld()
	w.Link.LegMovedAt = legNow.Add(-relayLegReturnHold + time.Second)
	if f := w.find(); f.Problem {
		t.Errorf("a return after 5h59m59s: %+v", f)
	}
	w = legReturnWorld()
	w.Link.LegMovedAt = legNow // just moved
	if f := w.find(); f.Problem {
		t.Errorf("a return the moment the relay moved: %+v", f)
	}
	w = legReturnWorld()
	w.Link.LegReturn = false
	if f := w.find(); f.Problem || f.Change != nil {
		t.Errorf("a return nobody asked for: %+v", f)
	}
	w = legReturnWorld()
	if f := w.find(); !f.Problem || !f.Confirmed || f.Reason != RelayLegReasonReturn || f.Change == nil || f.Change.To != "ipv4" {
		t.Errorf("a return: %+v", f)
	}
}

// The panel never moves a relay it does not own the leg of: a leg the owner pinned, a relay that is off, an exit that cannot be
// reached, and a TCP relay on the bridge.
//
// mutants: `l.Leg == RelayLegAuto` is dropped from LegAuto; `!l.BridgeServed()` is dropped; `!l.Enabled` is dropped; `!l.Live()` is
// dropped.
func TestLegOutsideTheAutomaton(t *testing.T) {
	for name, mod := range map[string]func(*legWorld){
		"pinned IPv4":     func(w *legWorld) { w.Link.Leg = RelayLegIPv4 },
		"pinned IPv6":     func(w *legWorld) { w.Link.Leg = RelayLegIPv6 },
		"off":             func(w *legWorld) { w.Link.Enabled = false },
		"exit off":        func(w *legWorld) { w.Link.ExitEnabled = false },
		"exit failed":     func(w *legWorld) { w.Link.ExitState = "failed" },
		"exit node gone":  func(w *legWorld) { w.Link.ExitNodeState = "offline" },
		"tcp on a bridge": func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeAuto },
		"tcp reverse":     func(w *legWorld) { w.Link.Network, w.Link.Mode = "tcp", RelayModeReverse },
	} {
		for _, base := range []func() legWorld{legDeadWorld, legReturnWorld, func() legWorld {
			w := legDeadWorld()
			legWorldOnIPv6(&w)
			legWithheldWith("agent_old")(&w)
			return w
		}} {
			w := base()
			mod(&w)
			if f := w.find(); f.Problem || f.Change != nil || f.Confirmed {
				t.Errorf("%s: %+v", name, f)
			}
		}
	}
}

// A move to IPv6 needs an entry that carries it; a move to IPv4 does not.
//
// mutant: the capability check (`slices.Contains(l.ViaNodeCaps, agentcap.RelayForwardV6)`) is dropped.
func TestLegIPv6NeedsTheCapability(t *testing.T) {
	w := legDeadWorld()
	w.Link.ViaNodeCaps = []string{"relay-forward/1", "relay-reverse/1"}
	if f := w.find(); !f.Problem || f.Change != nil || f.Confirmed {
		t.Errorf("an entry that cannot carry IPv6: %+v", f)
	}
	w = legDeadWorld()
	legWorldOnIPv6(&w)
	w.Link.ViaNodeCaps = nil
	if f := w.find(); f.Change == nil || f.Change.To != "ipv4" {
		t.Errorf("a move back to IPv4 needs no capability: %+v", f)
	}
}

// A leg that was lossy, busy or skipped is not proof of anything: only a pass is.
//
// mutant: `other.Leg.Status == "ok"` becomes `!= "fail"`.
func TestLegOnlyAPassProvesTheOtherFamily(t *testing.T) {
	for _, st := range []RelayStage{legStage("skipped", "unverifiable", time.Minute), legStage("", "", time.Minute), legStage("running", "", time.Minute),
		legStage("fail", "lossy", time.Minute), legStage("fail", "busy", time.Minute)} {
		w := legDeadWorld()
		w.Other.Leg = st
		if f := w.find(); f.Change != nil {
			t.Errorf("a probe that was %s/%s moved the leg: %+v", st.Status, st.Code, f)
		}
	}
}

// The evidence of a return is the leg's own, so it must be all there: a healthy relay needs a fresh passing check, a reported
// forward and no failing round.
//
// mutants: `l.State == "active"`, `!l.LegMovedAt.IsZero()` and `check.Leg.Status == "ok"` are dropped from the return; the monitor's
// verdict is dropped from `healthy`.
func TestLegReturnNeedsAHealthyReportedLeg(t *testing.T) {
	for name, mod := range map[string]func(*legWorld){
		"pending":            func(w *legWorld) { w.Link.State = "pending" },
		"failed":             func(w *legWorld) { w.Link.State = "failed" },
		"no move time":       func(w *legWorld) { w.Link.LegMovedAt = time.Time{} },
		"the check is lossy": func(w *legWorld) { w.Check.Leg = legStage("fail", "lossy", time.Minute) },
		"the check skipped":  func(w *legWorld) { w.Check.Leg = legStage("skipped", "unverifiable", time.Minute) },
		"a failing round":    func(w *legWorld) { w.Check.Monitor = legMonitor(false, 1, time.Minute) },
		"no check":           func(w *legWorld) { w.HasCheck = false },
		"IPv4 is the family": func(w *legWorld) { w.Link.ActiveLeg = RelayFamily4; w.Other.Family = RelayFamily6 },
		"the probe is of IPv6": func(w *legWorld) {
			w.Other.Family = RelayFamily6
		},
	} {
		w := legReturnWorld()
		mod(&w)
		if f := w.find(); f.Problem {
			t.Errorf("%s: a return was proposed: %+v", name, f)
		}
	}
}

// A probe of the family the leg is on is no proof of the other one.
//
// mutant: `other.Family == to` is dropped.
func TestLegProbeIsOfTheOtherFamily(t *testing.T) {
	w := legDeadWorld()
	w.Other.Family = RelayFamily4
	if f := w.find(); f.Change != nil {
		t.Errorf("a probe of IPv4 moved a relay on IPv4: %+v", f)
	}
}

// The pause between probes of the other family: to the second.
//
// mutants: `>=` becomes `>` in Due; the shift of the pause is not `FailStreak-1`; the six hours become twelve; the pause of a
// passing family is not the step of half an hour.
func TestRelayOtherLegDueBoundary(t *testing.T) {
	for _, tc := range []struct {
		fails uint32
		wait  time.Duration
	}{{0, 30 * time.Minute}, {1, 30 * time.Minute}, {2, time.Hour}, {3, 2 * time.Hour}, {4, 4 * time.Hour}, {5, 6 * time.Hour}, {9, 6 * time.Hour}, {16, 6 * time.Hour}} {
		o := RelayOtherLeg{Family: RelayFamily6, FailStreak: tc.fails, Leg: RelayStage{Status: "fail", Code: "timeout", At: legNow.Add(-tc.wait).Unix()}}
		if !o.Due(legNow) {
			t.Errorf("%d failures: not due after exactly %s", tc.fails, tc.wait)
		}
		o.Leg.At++
		if o.Due(legNow) {
			t.Errorf("%d failures: due a second before %s", tc.fails, tc.wait)
		}
	}
}
