package proposal

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// Subject is one object an automaton looks at in a pass: the facts Run needs to decide, and what to propose if it comes to that.
type Subject struct {
	NodeID, ProfileID, InboundID string // the levels the mode is looked up at (Resolve); ProfileID and InboundID may be ""
	Protocol                     string // for Kinds[kind].AutoClosed
	Subject                      string // the id the proposal is about (the inbound, or the relay); the key of the open proposal
	Reason                       string // silent_port | target_failed | leg_failed
	Problem                      bool   // the automaton would propose now
	Confirmed                    bool   // a second source agrees; only this lets mode auto act
	Change                       *store.ProposalChange
	Facts                        []store.Fact
	Why                          []store.Evidence
}

// Run is one pass of the automaton of kind over subjects: every object of the kind that exists, Problem false for the ones
// that are fine. A pass that could not see the objects (a failed read) must not call it: an object missing from the list is
// taken as gone. It reads the modes, the open proposals, the changes attempted in the limits' window (made, or failed: a
// change the node refuses is not tried again at every pass), the owner's "not now"s and the last status (five reads), decides each subject with Decide and writes what the verdict says:
//
//   - Propose: store.InsertProposal as awaiting (an equal open one is left as it was, another change replaces it);
//   - Apply: the same, inserted as applying, decided by the panel;
//   - Accept: the awaiting one becomes applying, decided by the panel;
//   - Stale: the awaiting one ends (resolved, mode_off, exhausted, no_target).
//
// An awaiting proposal whose subject is not in the list ends as subject_gone. An applying one is the executor's (Execute).
// Whoever wins a write sends the event and the message; a loser (the owner decided in the same moment) does nothing. The
// holds and the open proposals' ids are stored in the setting auto.status.<kind> for the admin. A store failure on one subject
// does not stop the others; the errors come back joined. The limits are Kinds[kind].Limits.
func Run(ctx context.Context, st *store.Store, kind string, subjects []Subject, notify Notify, now time.Time) error {
	info, ok := Kinds[kind]
	if !ok {
		return fmt.Errorf("proposal: unknown kind %q", kind)
	}
	modes, err := st.ListAutomationModes(ctx, kind)
	if err != nil {
		return err
	}
	open, err := st.OpenProposals(ctx, kind)
	if err != nil {
		return err
	}
	var applied []store.Proposal
	if span := max(info.Limits.Window, info.Limits.Pause); span > 0 {
		if applied, err = st.AttemptedProposalsSince(ctx, kind, now.Add(-span)); err != nil {
			return err
		}
	}
	snoozed, err := st.SnoozedProposals(ctx, kind, now)
	if err != nil {
		return err
	}
	rawStatus, was, err := readStatus(ctx, st, kind)
	if err != nil {
		return err
	}

	openBy := map[string]store.Proposal{}
	for _, p := range open {
		openBy[p.Subject] = p
	}
	appliedBy := map[string][]time.Time{}
	for _, p := range applied {
		appliedBy[p.Subject] = append(appliedBy[p.Subject], p.AppliedAt)
	}

	var errs []error
	status := map[string]Status{}
	seen := map[string]bool{}
	for _, s := range subjects {
		if s.Subject == "" || seen[s.Subject] {
			continue
		}
		seen[s.Subject] = true
		mode, _ := Resolve(modes, kind, s.NodeID, s.ProfileID, s.InboundID)
		in := Input{
			Mode: mode, AutoAllowed: info.AutoClosed[s.Protocol] == "", Problem: s.Problem, Confirmed: s.Confirmed, Change: s.Change,
			SnoozedUntil: snoozed[s.Subject], Applied: appliedBy[s.Subject], Limits: info.Limits, Now: now,
		}
		proposalID := ""
		if p, ok := openBy[s.Subject]; ok {
			in.Open, proposalID = &p, p.ID
		}
		v := Decide(in)
		if err := act(ctx, st, kind, s, v, in.Open, notify, now, &proposalID); err != nil {
			errs = append(errs, fmt.Errorf("proposal: %s %s: %w", kind, s.Subject, err))
		}
		if v.Do == Stale {
			proposalID = ""
		}
		if s.Problem || v.Hold != "" {
			entry := Status{Node: s.NodeID, Hold: v.Hold, Until: unixOrZero(v.Until), ProposalID: proposalID}
			if prev, ok := was[s.Subject]; ok && prev.Hold == v.Hold && prev.Since > 0 {
				entry.Since = prev.Since
			} else {
				entry.Since = now.Unix()
			}
			if v.Hold == HoldExhausted {
				entry.Params = map[string]string{"applied": strconv.Itoa(len(in.Applied)), "max": strconv.Itoa(info.Limits.Max)}
			}
			status[s.Subject] = entry
		}
	}
	// the awaiting proposals of objects that are gone
	var gone []string
	for subject, p := range openBy {
		if !seen[subject] && p.Status == store.ProposalAwaiting {
			gone = append(gone, subject)
		}
	}
	sort.Strings(gone)
	for _, subject := range gone {
		if _, err := st.StaleProposal(ctx, openBy[subject].ID, "subject_gone", nil, now); err != nil && !errors.Is(err, store.ErrProposalState) {
			errs = append(errs, fmt.Errorf("proposal: %s %s: %w", kind, subject, err))
		}
	}
	if err := writeStatus(ctx, st, kind, rawStatus, status); err != nil {
		errs = append(errs, fmt.Errorf("proposal: %s status: %w", kind, err))
	}
	return errors.Join(errs...)
}

// act carries out one verdict. A lost race (*store.ProposalStateError, the snooze, an open proposal) is not an error: the
// state the other side wrote is the answer, and the next pass sees it. *id is the open proposal of the subject after the act.
func act(ctx context.Context, st *store.Store, kind string, s Subject, v Verdict, open *store.Proposal, notify Notify, now time.Time, id *string) error {
	insert := func(status string) error {
		p, created, err := st.InsertProposal(ctx, store.NewProposal{
			Kind: kind, NodeID: s.NodeID, Subject: s.Subject, Reason: s.Reason, Status: status,
			Change: *s.Change, Facts: s.Facts, Why: s.Why,
		}, now)
		switch {
		case errors.Is(err, store.ErrProposalSnoozed), errors.Is(err, store.ErrProposalOpen):
			if p.ID != "" {
				*id = p.ID
			}
			return nil
		case err != nil:
			return err
		}
		*id = p.ID
		if !created {
			return nil
		}
		err = emit(ctx, st, p, EventCreated, 1, now)
		if p.Status == store.ProposalAwaiting && notify != nil {
			notify(p, NotifyCreated)
		}
		return err
	}
	switch v.Do {
	case Propose:
		return insert(store.ProposalAwaiting)
	case Apply:
		return insert(store.ProposalApplying)
	case Accept:
		if _, err := st.AcceptProposal(ctx, open.ID, "", now); err != nil && !errors.Is(err, store.ErrProposalState) {
			return err
		}
	case Stale:
		if _, err := st.StaleProposal(ctx, open.ID, v.StaleCode, nil, now); err != nil && !errors.Is(err, store.ErrProposalState) {
			return err
		}
	}
	return nil
}
