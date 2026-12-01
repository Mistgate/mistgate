package proposaltest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func widgetCase(applier func(w *World) proposal.Applier) Case {
	w := NewWorld("8443")
	return Case{
		Proposal: store.Proposal{ID: "prp_1", Kind: Kind, Status: store.ProposalApplying, Change: store.ProposalChange{Field: "port", From: "8443", To: "2087"}},
		Applier:  func() proposal.Applier { return applier(w) },
		Get:      w.Get, Set: w.Set, Settle: w.Confirm, Reject: w.Reject,
	}
}

// The made-up applier is what the contract is written against: it passes. A real kind's applier is held to the same cases with
// ApplierContract in its own package's tests.
func TestFakeApplierKeepsTheContract(t *testing.T) {
	ApplierContract(t, func(*testing.T) Case { return widgetCase((*World).Applier) })
}

// An applier that breaks one rule is caught by the case for that rule.
func TestContractCatchesAnApplierThatBreaksARule(t *testing.T) {
	overwrites := func(w *World) proposal.Applier { // no guard by From: the owner's change is lost
		return func(_ context.Context, p store.Proposal, _ time.Time) proposal.Result {
			w.Set(p.Change.To)
			w.Confirm()
			return proposal.Result{Status: store.ProposalApplied}
		}
	}
	forgets := func(w *World) proposal.Applier { // answers applied once, and "changed" when it is asked again
		return func(_ context.Context, p store.Proposal, _ time.Time) proposal.Result {
			if w.Get() == p.Change.From {
				w.Set(p.Change.To)
				w.Confirm()
				return proposal.Result{Status: store.ProposalApplied}
			}
			return proposal.Result{Status: store.ProposalStale, Code: "changed_meanwhile"}
		}
	}
	drifts := func(w *World) proposal.Applier { // writes again after the end: the value keeps changing under a finished proposal
		inner := w.Applier()
		calls := 0
		return func(ctx context.Context, p store.Proposal, now time.Time) proposal.Result {
			r := inner(ctx, p, now)
			if r.Status == store.ProposalApplied {
				if calls++; calls > 1 {
					w.Set(p.Change.To)
					w.Confirm()
					w.Set(p.Change.To + "+")
					w.Confirm()
				}
			}
			return r
		}
	}
	for name, tc := range map[string]struct {
		applier func(w *World) proposal.Applier
		want    string
	}{
		"overwrites the owner's value": {overwrites, "overwrote the owner's value"},
		"forgets what it did":          {forgets, "call 1 after the end"},
		"keeps writing after the end":  {drifts, "changed the world"},
	} {
		got := strings.Join(Violations(widgetCase(tc.applier)), "\n")
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: violations %q do not say %q", name, got, tc.want)
		}
	}
}
