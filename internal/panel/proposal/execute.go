package proposal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// Result is what an Applier says about an applying proposal this pass. Status "" means it is still going (the node has not
// answered yet); store.ProposalApplied, ProposalFailed and ProposalStale end it, Code and Params being the outcome the screen
// words (no address of a server in a param: store.ErrProposalAddress).
type Result struct {
	Status, Code string
	Params       map[string]string
}

// Applier carries a proposal of one kind out. The executor calls it on every pass while the proposal is applying, so it must be
// idempotent (proposaltest.ApplierContract holds every applier to it):
//
//  1. write the change guarded by From (for a port: the write that compares the old value);
//  2. when the value already is To, write nothing;
//  3. when it is neither From nor To, the owner changed it meanwhile: Result{Stale, "changed_meanwhile"};
//  4. then check the node works with the new value; until it does, Result{} (still going);
//  5. if the node refuses the new value, put From back (guarded) and answer Failed ("node_rejected").
//
// It finishes by itself well before ApplyDeadline (for example node_offline after 15 minutes).
type Applier func(ctx context.Context, p store.Proposal, now time.Time) Result

// ApplyDeadline is how long a proposal may stay applying; past it the executor ends it as failed (interrupted).
const ApplyDeadline = time.Hour

// Execute is one pass of the executor: every applying proposal goes to the applier of its kind. Of any number of executors that
// end the same proposal one wins the write and sends the event and the message; the others find *store.ProposalStateError and
// send nothing. A kind with no applier is left alone until ApplyDeadline. Errors of the store come back joined; the proposal
// stays applying and the next pass takes it up again.
func Execute(ctx context.Context, st *store.Store, appliers map[string]Applier, notify Notify, now time.Time) error {
	rows, err := st.ApplyingProposals(ctx)
	if err != nil {
		return err
	}
	return ExecuteRows(ctx, st, rows, appliers, notify, now)
}

// ExecuteRows is Execute for rows the caller has read (ApplyingProposals): the edge reads them first and takes its lease only
// when there are any, so an empty system costs one read.
func ExecuteRows(ctx context.Context, st *store.Store, rows []store.Proposal, appliers map[string]Applier, notify Notify, now time.Time) error {
	var errs []error
	for _, p := range rows {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		var r Result
		if apply := appliers[p.Kind]; apply != nil {
			r = apply(ctx, p, now)
		}
		if r.Status == "" && !p.DecidedAt.IsZero() && now.Sub(p.DecidedAt) >= ApplyDeadline {
			r = Result{Status: store.ProposalFailed, Code: "interrupted"}
		}
		switch r.Status {
		case "":
			continue
		case store.ProposalApplied, store.ProposalFailed, store.ProposalStale:
		default:
			errs = append(errs, fmt.Errorf("proposal: the applier of %s answered %q", p.Kind, r.Status))
			continue
		}
		done, err := st.FinishProposal(ctx, p.ID, r.Status, r.Code, r.Params, now)
		if errors.Is(err, store.ErrProposalState) {
			continue // another executor ended it first
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("proposal: %s %s: %w", p.Kind, p.ID, err))
			continue
		}
		switch done.Status {
		case store.ProposalApplied:
			if err := emit(ctx, st, done, EventApplied, 1, now); err != nil {
				errs = append(errs, err)
			}
			if notify != nil && done.DecidedBy == "" {
				notify(done, NotifyApplied)
			}
		case store.ProposalFailed:
			if err := emit(ctx, st, done, EventFailed, 2, now); err != nil {
				errs = append(errs, err)
			}
			if notify != nil {
				notify(done, NotifyFailed)
			}
		}
	}
	return errors.Join(errs...)
}
