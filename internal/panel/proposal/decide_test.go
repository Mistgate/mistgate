package proposal

import (
	"fmt"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

var tNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

var (
	awaitingProposal = &store.Proposal{ID: "prp_a", Status: store.ProposalAwaiting}
	applyingProposal = &store.Proposal{ID: "prp_b", Status: store.ProposalApplying}
	portChange       = &store.ProposalChange{Field: "port", From: "8443", To: "2087"}
)

// base is a problem the panel would propose a fix for: mode suggest, nothing open, nothing applied, port_move's limits.
func base() Input {
	return Input{Mode: ModeSuggest, AutoAllowed: true, Problem: true, Confirmed: true, Change: portChange,
		Limits: Kinds[KindPortMove].Limits, Now: tNow}
}

func ago(d time.Duration) time.Time { return tNow.Add(-d) }

func TestDecide(t *testing.T) {
	pause := Kinds[KindPortMove].Limits.Pause
	auto := func(in *Input) { in.Mode = ModeAuto }
	with := func(fs ...func(*Input)) func(*Input) {
		return func(in *Input) {
			for _, f := range fs {
				f(in)
			}
		}
	}
	open := func(p *store.Proposal) func(*Input) { return func(in *Input) { in.Open = p } }
	mode := func(m Mode) func(*Input) { return func(in *Input) { in.Mode = m } }
	applied := func(ts ...time.Time) func(*Input) { return func(in *Input) { in.Applied = ts } }
	snooze := func(until time.Time) func(*Input) { return func(in *Input) { in.SnoozedUntil = until } }
	noChange := func(in *Input) { in.Change = nil }
	noProblem := func(in *Input) { in.Problem = false }
	unconfirmed := func(in *Input) { in.Confirmed = false }
	closed := func(in *Input) { in.AutoAllowed = false }
	maxN := Kinds[KindPortMove].Limits.Max
	times := func(n int) []time.Time { // n changes long enough ago to be past the pause
		out := make([]time.Time, n)
		for i := range out {
			out[i] = ago(pause + time.Duration(i+1)*time.Hour)
		}
		return out
	}

	for _, tc := range []struct {
		name string
		set  func(*Input)
		want Verdict
	}{
		// rule 1: a proposal is applying
		{"1 applying, a problem in mode auto", with(auto, open(applyingProposal)), Verdict{}},
		{"1 applying, mode suggest", open(applyingProposal), Verdict{}},
		{"1 applying, the problem is gone", with(noProblem, open(applyingProposal)), Verdict{}},
		{"1 applying, mode off", with(mode(ModeOff), open(applyingProposal)), Verdict{}},
		{"1 applying, limits exhausted", with(open(applyingProposal), applied(times(maxN)...)), Verdict{}},
		{"1 applying, no target", with(noChange, open(applyingProposal)), Verdict{}},

		// rule 2: no problem
		{"2 no problem, nothing open", noProblem, Verdict{}},
		{"2 no problem, awaiting goes stale", with(noProblem, open(awaitingProposal)), Verdict{Do: Stale, StaleCode: "resolved"}},
		{"2 no problem, before mode off", with(noProblem, mode(ModeOff), open(awaitingProposal)), Verdict{Do: Stale, StaleCode: "resolved"}},
		{"2 no problem, before the limits", with(noProblem, open(awaitingProposal), applied(times(maxN)...)), Verdict{Do: Stale, StaleCode: "resolved"}},
		{"2 no problem, before no target", with(noProblem, noChange, open(awaitingProposal)), Verdict{Do: Stale, StaleCode: "resolved"}},
		{"2 a proposal that is not open is not staled", with(noProblem, open(&store.Proposal{ID: "prp_c", Status: store.ProposalApplied})), Verdict{}},
		{"2 no problem in mode auto", with(noProblem, auto), Verdict{}},

		// rule 3: mode off
		{"3 off, nothing open", mode(ModeOff), Verdict{Hold: HoldOff}},
		{"3 off, awaiting goes stale", with(mode(ModeOff), open(awaitingProposal)), Verdict{Do: Stale, StaleCode: "mode_off", Hold: HoldOff}},
		{"3 off, before the limits", with(mode(ModeOff), open(awaitingProposal), applied(times(maxN)...)), Verdict{Do: Stale, StaleCode: "mode_off", Hold: HoldOff}},
		{"3 off, before the cooldown", with(mode(ModeOff), applied(ago(time.Hour))), Verdict{Hold: HoldOff}},
		{"3 off, before no target", with(mode(ModeOff), noChange), Verdict{Hold: HoldOff}},
		{"3 off with auto allowed and confirmed does nothing", with(mode(ModeOff), unconfirmed), Verdict{Hold: HoldOff}},

		// rule 4: limits exhausted
		{"4 one change below the limit", applied(times(maxN - 1)...), Verdict{Do: Propose}},
		{"4 the limit reached", applied(times(maxN)...), Verdict{Hold: HoldExhausted}},
		{"4 above the limit", applied(times(maxN + 1)...), Verdict{Hold: HoldExhausted}},
		{"4 awaiting goes stale", with(open(awaitingProposal), applied(times(maxN)...)), Verdict{Do: Stale, StaleCode: "exhausted", Hold: HoldExhausted}},
		{"4 before the cooldown", applied(ago(time.Minute), ago(2*time.Hour), ago(3*time.Hour)), Verdict{Hold: HoldExhausted}},
		{"4 before no target", with(noChange, applied(times(maxN)...)), Verdict{Hold: HoldExhausted}},
		{"4 in mode auto, confirmed", with(auto, applied(times(maxN)...)), Verdict{Hold: HoldExhausted}},

		// rule 5: cooldown
		{"5 one second before the pause ends", applied(ago(pause - time.Second)), Verdict{Hold: HoldCooldown, Until: tNow.Add(time.Second)}},
		{"5 the pause ends now", applied(ago(pause)), Verdict{Do: Propose}},
		{"5 one second after the pause", applied(ago(pause + time.Second)), Verdict{Do: Propose}},
		{"5 the latest change counts, in any order", applied(ago(10*time.Hour), ago(time.Hour)), Verdict{Hold: HoldCooldown, Until: tNow.Add(pause - time.Hour)}},
		{"5 the latest change counts, in the other order", applied(ago(time.Hour), ago(10*time.Hour)), Verdict{Hold: HoldCooldown, Until: tNow.Add(pause - time.Hour)}},
		{"5 awaiting stays", with(open(awaitingProposal), applied(ago(time.Hour))), Verdict{Hold: HoldCooldown, Until: tNow.Add(pause - time.Hour)}},
		{"5 before no target", with(noChange, applied(ago(time.Hour))), Verdict{Hold: HoldCooldown, Until: tNow.Add(pause - time.Hour)}},
		{"5 in mode auto, confirmed", with(auto, applied(ago(time.Hour))), Verdict{Hold: HoldCooldown, Until: tNow.Add(pause - time.Hour)}},
		{"5 with no pause nothing holds, even a change that is ahead", with(applied(tNow.Add(time.Second)), func(in *Input) { in.Limits.Pause = 0 }), Verdict{Do: Propose}},
		{"5 a pause of one nanosecond still holds", func(in *Input) { in.Limits.Pause = time.Nanosecond; in.Applied = []time.Time{tNow} }, Verdict{Hold: HoldCooldown, Until: tNow.Add(time.Nanosecond)}},
		{"4 a limit of one is reached by one change", func(in *Input) { in.Limits = Limits{Max: 1}; in.Applied = []time.Time{ago(time.Hour)} }, Verdict{Hold: HoldExhausted}},
		{"4 a limit of one, nothing applied", func(in *Input) { in.Limits = Limits{Max: 1} }, Verdict{Do: Propose}},
		{"5 with no limits at all", func(in *Input) { in.Limits = Limits{}; in.Applied = times(10) }, Verdict{Do: Propose}},

		// rule 6: nothing to propose
		{"6 no target, nothing open", noChange, Verdict{Hold: HoldNoTarget}},
		{"6 no target, awaiting goes stale", with(noChange, open(awaitingProposal)), Verdict{Do: Stale, StaleCode: "no_target", Hold: HoldNoTarget}},
		{"6 no target in mode auto", with(noChange, auto), Verdict{Hold: HoldNoTarget}},
		{"6 no target, before snoozed", with(noChange, snooze(tNow.Add(time.Hour))), Verdict{Hold: HoldNoTarget}},
		{"6 no target, before not eligible", with(noChange, auto, closed), Verdict{Hold: HoldNoTarget}},

		// rule 7: suggest, or auto where it is closed
		{"7 suggest proposes", nil, Verdict{Do: Propose}},
		{"7 suggest proposes again over an awaiting one", open(awaitingProposal), Verdict{Do: Propose}},
		{"7 an empty mode is suggest", mode(""), Verdict{Do: Propose}},
		{"7 an unknown mode is suggest", mode("turbo"), Verdict{Do: Propose}},
		{"7 suggest, not confirmed, still proposes", unconfirmed, Verdict{Do: Propose}},
		{"7 snoozed", snooze(tNow.Add(time.Hour)), Verdict{Hold: HoldSnoozed, Until: tNow.Add(time.Hour)}},
		{"7 snoozed until one second ahead", snooze(tNow.Add(time.Second)), Verdict{Hold: HoldSnoozed, Until: tNow.Add(time.Second)}},
		{"7 snoozed until now is over", snooze(tNow), Verdict{Do: Propose}},
		{"7 snoozed until a second ago is over", snooze(ago(time.Second)), Verdict{Do: Propose}},
		{"7 auto closed for the protocol proposes", with(auto, closed), Verdict{Do: Propose, Hold: HoldNotEligible}},
		{"7 auto closed and confirmed still only proposes", with(auto, closed), Verdict{Do: Propose, Hold: HoldNotEligible}},
		{"7 auto closed, awaiting, is not accepted", with(auto, closed, open(awaitingProposal)), Verdict{Do: Propose, Hold: HoldNotEligible}},
		{"7 auto closed and snoozed", with(auto, closed, snooze(tNow.Add(time.Hour))), Verdict{Hold: HoldSnoozed, Until: tNow.Add(time.Hour)}},
		{"7 auto closed, not confirmed, is not eligible", with(auto, closed, unconfirmed), Verdict{Do: Propose, Hold: HoldNotEligible}},

		// rule 8: auto waits for the second source
		{"8 auto, not confirmed", with(auto, unconfirmed), Verdict{Hold: HoldAwaitingConfirm}},
		{"8 auto, not confirmed, awaiting stays", with(auto, unconfirmed, open(awaitingProposal)), Verdict{Hold: HoldAwaitingConfirm}},
		{"8 auto, not confirmed, snoozed", with(auto, unconfirmed, snooze(tNow.Add(time.Hour))), Verdict{Hold: HoldAwaitingConfirm}},

		// rule 9: auto, confirmed
		{"9 auto applies", auto, Verdict{Do: Apply}},
		{"9 auto accepts the awaiting one", with(auto, open(awaitingProposal)), Verdict{Do: Accept}},
		{"9 auto holds while the owner's not now lasts", with(auto, snooze(tNow.Add(time.Hour))), Verdict{Hold: HoldSnoozed, Until: tNow.Add(time.Hour)}},
		{"9 auto holds one second before the snooze ends", with(auto, snooze(tNow.Add(time.Second))), Verdict{Hold: HoldSnoozed, Until: tNow.Add(time.Second)}},
		{"9 auto acts when the snooze is over", with(auto, snooze(tNow)), Verdict{Do: Apply}},
		{"9 auto applies one change below the limit and past the pause", with(auto, applied(times(maxN-1)...)), Verdict{Do: Apply}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			if tc.set != nil {
				tc.set(&in)
			}
			if got := Decide(in); got != tc.want {
				t.Fatalf("Decide = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The property the whole design rests on: without the second source the panel never acts by itself. Every combination of
// the facts is tried; Apply and Accept need all of: mode auto, auto allowed, a problem, a confirmation, a change, and nothing
// applying.
func TestDecideAutoNeverActsWithoutConfirmation(t *testing.T) {
	modes := []Mode{ModeOff, ModeSuggest, ModeAuto, "", "turbo"}
	opens := []*store.Proposal{nil, awaitingProposal, applyingProposal}
	changes := []*store.ProposalChange{nil, portChange}
	snoozes := []time.Time{{}, ago(time.Hour), tNow, tNow.Add(time.Second), tNow.Add(time.Hour)}
	appliedSets := [][]time.Time{nil, {ago(time.Minute)}, {ago(8 * time.Hour)}, {ago(8 * time.Hour), ago(9 * time.Hour), ago(10 * time.Hour)}}
	limits := []Limits{{}, Kinds[KindPortMove].Limits, {Max: 1}, {Pause: time.Hour}}
	n, acted := 0, 0
	for _, m := range modes {
		for _, allowed := range []bool{false, true} {
			for _, problem := range []bool{false, true} {
				for _, confirmed := range []bool{false, true} {
					for _, ch := range changes {
						for _, op := range opens {
							for _, sn := range snoozes {
								for _, ap := range appliedSets {
									for _, lim := range limits {
										in := Input{Mode: m, AutoAllowed: allowed, Problem: problem, Confirmed: confirmed, Change: ch, Open: op,
											SnoozedUntil: sn, Applied: ap, Limits: lim, Now: tNow}
										v := Decide(in)
										n++
										label := fmt.Sprintf("%+v", in)
										if v.Do == Apply || v.Do == Accept {
											acted++
											if m != ModeAuto || !allowed || !problem || !confirmed || ch == nil || (op != nil && op.Status == store.ProposalApplying) {
												t.Fatalf("Decide acted (%d) without the right to: %s", v.Do, label)
											}
											if v.Do == Accept && (op == nil || op.Status != store.ProposalAwaiting) || v.Do == Apply && op != nil {
												t.Fatalf("Decide answered %d with Open = %v", v.Do, op)
											}
											if sn.After(tNow) {
												t.Fatalf("Decide acted during the owner's not now: %s", label)
											}
										}
										if v.Do == Propose && (!problem || ch == nil || m == ModeOff || (op != nil && op.Status == store.ProposalApplying)) {
											t.Fatalf("Decide proposed without the right to: %s", label)
										}
										if v.Do == Stale && (op == nil || op.Status != store.ProposalAwaiting || v.StaleCode == "") {
											t.Fatalf("Decide staled %v with code %q: %s", op, v.StaleCode, label)
										}
										if m == ModeAuto && !confirmed && (v.Do == Apply || v.Do == Accept) {
											t.Fatalf("auto acted without a confirmation: %s", label)
										}
										if (v.Hold == HoldCooldown || v.Hold == HoldSnoozed) != !v.Until.IsZero() {
											t.Fatalf("Until %v with hold %q: %s", v.Until, v.Hold, label)
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if n < 1000 || acted == 0 {
		t.Fatalf("the walk tried %d inputs and %d acted: it is broken", n, acted)
	}
}

func TestDecideAutoWithoutConfirmationNeverActs(t *testing.T) {
	for _, op := range []*store.Proposal{nil, awaitingProposal} {
		in := base()
		in.Mode, in.Confirmed, in.Open = ModeAuto, false, op
		if v := Decide(in); v.Do == Apply || v.Do == Accept || v.Hold != HoldAwaitingConfirm {
			t.Fatalf("auto, not confirmed, Open %v: %+v", op, v)
		}
		in.Confirmed = true
		if v := Decide(in); v.Do != Apply && v.Do != Accept {
			t.Fatalf("auto, confirmed, Open %v: %+v", op, v)
		}
	}
}
