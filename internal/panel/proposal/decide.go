package proposal

import (
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// What the panel does about one problem of one object at one moment.
const (
	// None: write nothing (the Hold, if any, says why).
	None Do = iota
	// Propose: make the proposal (store.InsertProposal; it writes nothing when the same one is open, and replaces an awaiting
	// one that has another change).
	Propose
	// Apply: mode auto and confirmed, nothing open: make the change at once (a proposal inserted as applying).
	Apply
	// Accept: mode auto and confirmed, a proposal awaits: accept it as the panel (store.AcceptProposal with no admin).
	Accept
	// Stale: the awaiting proposal no longer applies; StaleCode says why.
	Stale
)

// Do is what Decide tells the caller to do.
type Do int

// Hold says why the panel is not acting although there is a problem; Verdict.Hold is one of these or "".
const (
	HoldAwaitingConfirm = "awaiting_confirm" // mode auto, the second source has not confirmed yet
	HoldCooldown        = "cooldown"         // the last change was too recent (Until)
	HoldExhausted       = "exhausted"        // the limit of changes in the window is reached
	HoldNotEligible     = "not_eligible"     // mode auto, but auto is closed for the server (Input.AutoAllowed)
	HoldNoTarget        = "no_target"        // nothing suitable to change to
	HoldSnoozed         = "snoozed"          // the owner said "not now" (Until)
	HoldOff             = "off"              // mode off
)

// Input is what Decide looks at. Every field is a fact the caller has read; Decide reads nothing and keeps nothing.
type Input struct {
	Mode        Mode
	AutoAllowed bool // auto is not closed for the protocol of this server (Kinds[kind].AutoClosed)
	Problem     bool // the automaton would propose now
	Confirmed   bool // a second source (a probe, a check between nodes) agrees; the only thing that lets auto act
	// Change is what to change to; nil when nothing suitable exists (no free port, no candidate).
	Change *store.ProposalChange
	// Open is the awaiting or applying proposal of this kind and subject, if any.
	Open *store.Proposal
	// SnoozedUntil is the retry_after of the owner's last "not now"; the zero time or a past one holds nothing.
	SnoozedUntil time.Time
	// Applied are the times the kind was applied to this subject within Limits.Window (store.AppliedProposalsSince from
	// Now - Window); Decide counts them all.
	Applied []time.Time
	Limits  Limits
	Now     time.Time
}

// Verdict is Decide's answer.
type Verdict struct {
	Do        Do
	StaleCode string    // for Stale: "resolved", "mode_off", "exhausted" or "no_target"
	Hold      string    // why the panel holds back, or ""
	Until     time.Time // for HoldCooldown and HoldSnoozed: when it ends
}

// Decide is pure. The rules apply in this order and the first that fits answers:
//
//  1. a proposal is applying: nothing, the executor has it;
//  2. no problem: an awaiting proposal goes stale (resolved);
//  3. mode off: an awaiting proposal goes stale (mode_off), hold off;
//  4. as many applied changes in the window as Limits.Max: stale (exhausted), hold exhausted;
//  5. the last change plus Limits.Pause is still ahead: hold cooldown until then;
//  6. no change to propose: an awaiting proposal goes stale (no_target), hold no_target;
//  7. mode suggest, or mode auto where auto is closed (hold not_eligible): hold snoozed until SnoozedUntil, else Propose;
//  8. mode auto, not confirmed: hold awaiting_confirm, nothing;
//  9. mode auto, confirmed: hold snoozed while the owner's "not now" lasts, else Accept the awaiting proposal or Apply.
//
// It never answers Apply or Accept unless Mode is auto, AutoAllowed, Problem and Confirmed all hold and there is a Change: a
// mode that is empty or unknown is suggest.
func Decide(in Input) Verdict {
	auto := in.Mode == ModeAuto
	awaiting := in.Open != nil && in.Open.Status == store.ProposalAwaiting
	snoozed := in.SnoozedUntil.After(in.Now)
	// stale ends an awaiting proposal if there is one; with none it only says why the panel holds.
	stale := func(code, hold string) Verdict {
		if awaiting {
			return Verdict{Do: Stale, StaleCode: code, Hold: hold}
		}
		return Verdict{Hold: hold}
	}

	// rule 1
	if in.Open != nil && in.Open.Status == store.ProposalApplying {
		return Verdict{}
	}
	// rule 2
	if !in.Problem {
		return stale("resolved", "")
	}
	// rule 3
	if in.Mode == ModeOff {
		return stale("mode_off", HoldOff)
	}
	// rule 4
	if in.Limits.Max > 0 && len(in.Applied) >= in.Limits.Max {
		return stale("exhausted", HoldExhausted)
	}
	// rule 5
	if until := lastApplied(in.Applied).Add(in.Limits.Pause); in.Limits.Pause > 0 && until.After(in.Now) {
		return Verdict{Hold: HoldCooldown, Until: until}
	}
	// rule 6
	if in.Change == nil {
		return stale("no_target", HoldNoTarget)
	}
	// rule 7
	if !auto || !in.AutoAllowed {
		if snoozed {
			return Verdict{Hold: HoldSnoozed, Until: in.SnoozedUntil}
		}
		if auto {
			return Verdict{Do: Propose, Hold: HoldNotEligible}
		}
		return Verdict{Do: Propose}
	}
	// rule 8
	if !in.Confirmed {
		return Verdict{Hold: HoldAwaitingConfirm}
	}
	// rule 9
	if snoozed {
		return Verdict{Hold: HoldSnoozed, Until: in.SnoozedUntil}
	}
	if awaiting {
		return Verdict{Do: Accept}
	}
	return Verdict{Do: Apply}
}

// lastApplied is the latest of the times, or the zero time.
func lastApplied(ts []time.Time) time.Time {
	var last time.Time
	for _, t := range ts {
		if t.After(last) {
			last = t
		}
	}
	return last
}
