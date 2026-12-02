package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram"
)

// The panel's proposals are carried out by one executor: the VPS runs it in a loop of its own, the edge in EdgeTick under a
// lease. What accepts a proposal is the admin API (proposalrpc): it only moves the row to applying, and wakes the VPS loop. The
// automatons that make proposals (one per kind) call proposal.Run from the evaluator of their own; this file is the executor and
// the way the owner is told.

// appliers is the applier of each kind of proposal: a kind adds its line in the step that adds the kind (the port move, the
// REALITY target, the relay leg), together with its automaton and a proposaltest.ApplierContract test. A proposal of a kind without
// one stays applying until proposal.ApplyDeadline and ends as failed.
func (k *core) appliers() map[string]proposal.Applier {
	return map[string]proposal.Applier{
		proposal.KindRelayLeg: relayLegApplier(k.st, k.fl.StateChanged, func(ctx context.Context, id string) (store.RelayCheck, error) {
			return k.fl.CheckRelay(ctx, id, store.RelayStageLeg, store.RelayStagePath)
		}),
	}
}

const (
	proposalEvery    = 15 * time.Second // the VPS executor's tick; an accepted proposal wakes it at once
	proposalLease    = "proposals"
	proposalLeaseTTL = 50 * time.Second
)

// proposalWork is the executor of a process that carries proposals out (Build and BuildJobs; no other role has one).
type proposalWork struct {
	st       *store.Store
	log      *slog.Logger
	appliers map[string]proposal.Applier
	notify   proposal.Notify
	// lease is the edge's round lease (EdgeRoundLease): of two isolates whose cron ticks overlap, only one executes. Nil on the VPS.
	lease func(ctx context.Context, name string, ttl time.Duration) bool
	kick  chan struct{}
}

// newProposalWork builds the executor. Only Build and BuildJobs call it, so the other Workers carry none of it.
func (k *core) newProposalWork() *proposalWork {
	w := &proposalWork{st: k.st, log: k.log, appliers: k.appliers(), notify: proposalNotify(k.tg), kick: make(chan struct{}, 1)}
	if k.edge {
		w.lease = EdgeRoundLease(k.st, k.log)
	}
	return w
}

// Kick wakes the VPS loop; on the edge nothing waits for it (the next cron tick takes the proposal up). It never blocks.
func (w *proposalWork) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// edgeTick is the edge's pass: one read for the proposals that apply, and while there are none that is all it costs. With some,
// the round lease first (a failed read counts as taken by another), then the executor.
func (w *proposalWork) edgeTick(ctx context.Context, now time.Time) error {
	rows, err := w.st.ApplyingProposals(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	if w.lease != nil && !w.lease(ctx, proposalLease, proposalLeaseTTL) {
		return nil
	}
	return proposal.ExecuteRows(ctx, w.st, rows, w.appliers, w.notify, now)
}

// run is the VPS loop: a pass every proposalEvery and at every kick.
func (w *proposalWork) run(ctx context.Context, clock func() time.Time) {
	t := time.NewTicker(proposalEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		if err := proposal.Execute(ctx, w.st, w.appliers, w.notify, clock()); err != nil && ctx.Err() == nil {
			w.log.Warn("proposals: carrying them out", "code", "proposal_execute_failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.kick:
		}
	}
}

// proposalNews is what a message about p is made from. The values of the change are in it only when the kind's values are public
// (a port; never the name of a REALITY target), and the subject only when it is an inbound (a profile gives its name).
func proposalNews(p store.Proposal) telegram.ProposalNews {
	n := telegram.ProposalNews{ID: p.ID, Kind: p.Kind, NodeID: p.NodeID, Code: p.OutcomeCode}
	if p.Kind != proposal.KindRelayLeg {
		n.SubjectID = p.Subject
	}
	if proposal.Kinds[p.Kind].PublicValues {
		n.From, n.To = p.Change.From, p.Change.To
	}
	return n
}

// proposalNotify tells the owner in Telegram what proposal.Execute and proposal.Run say.
func proposalNotify(tg *telegram.Service) proposal.Notify {
	return func(p store.Proposal, what string) {
		switch what {
		case proposal.NotifyCreated:
			tg.ProposalWaiting(proposalNews(p))
		case proposal.NotifyApplied:
			tg.ProposalApplied(proposalNews(p))
		case proposal.NotifyFailed:
			tg.ProposalFailed(proposalNews(p))
		}
	}
}
