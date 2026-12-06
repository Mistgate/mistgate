package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	relayLegPendingLimit = 15 * time.Minute // the entry has not reported the new forward: it is offline or too slow, the move is undone
	relayLegCheckBudget  = 90 * time.Second // the leg and path check of the new target; the VPS executor waits for it
	relayLegRecheckAfter = time.Minute      // a check that proved nothing (busy, skipped) is made again after this
)

// relayLegApplier carries a relay_leg proposal out: the leg of a relay on "auto" moves to the other address family, and the move
// stays only when the entry reports the new forward and a leg and path check of the new target passes; otherwise the leg goes back.
// The subject is the relay, the change the words "ipv4" and "ipv6". It is called on every executor pass, so each step reads the world:
//
//   - the relay is gone: stale (subject_gone); the owner pinned the leg or switched the relay off: stale (changed_meanwhile);
//   - the leg is on From: the move (store.MoveRelayLeg, guarded by From), unless To is IPv6 and the entry's agent cannot carry it
//     (failed, agent_old, nothing written); the answer is "still going" until the new forward is seen;
//   - the leg is on To: the entry reported a failure (back, node_rejected), reported nothing for 15 minutes (back, node_offline),
//     reported the forward but no check of the new target has been made since (one is made now, leg and path), or has one that
//     passed (applied) or failed (back, leg_failed or path_failed).
//
// A relay that left its subscriptions with the move comes back to them by itself: it has none until the new target has a leg and a path
// check, and the monitor and access modules read that, so nothing here touches a subscription. check is Fleet.CheckRelay for the leg
// and the path; stateChanged tells the fleet to build the entry's desired state again.
func relayLegApplier(st *store.Store, stateChanged func(), check func(ctx context.Context, relayID string) (store.RelayCheck, error)) proposal.Applier {
	return func(ctx context.Context, p store.Proposal, now time.Time) proposal.Result {
		from, to := relayLegFamily(p.Change.From), relayLegFamily(p.Change.To)
		if p.Change.Field != store.RelayLegChangeField || from == "" || to == "" || from == to {
			return proposal.Result{Status: store.ProposalStale, Code: "changed_meanwhile"}
		}
		link, err := st.RelayLink(ctx, p.Subject)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return proposal.Result{Status: store.ProposalStale, Code: "subject_gone"}
		case err != nil:
			return proposal.Result{} // the next pass reads again
		}
		if link.Leg != store.RelayLegAuto || !link.Enabled {
			return proposal.Result{Status: store.ProposalStale, Code: "changed_meanwhile"}
		}
		back := func(r proposal.Result) proposal.Result {
			// guarded by To: if the owner changed it since, nothing moves and the verdict stays
			if moved, err := st.MoveRelayLeg(ctx, link.ID, to, from, now); err != nil {
				return proposal.Result{}
			} else if moved {
				stateChanged()
			}
			return r
		}
		switch link.ActiveFamily() {
		case from:
			if to == store.RelayFamily6 && !slices.Contains(link.ViaNodeCaps, agentcap.RelayForwardV6) {
				return proposal.Result{Status: store.ProposalFailed, Code: relayLegAgentOld}
			}
			if moved, err := st.MoveRelayLeg(ctx, link.ID, from, to, now); err == nil && moved {
				stateChanged()
			}
			return proposal.Result{} // the entry has to report the new forward; the next pass looks
		case to:
		default:
			return proposal.Result{Status: store.ProposalStale, Code: "changed_meanwhile"}
		}

		started := p.DecidedAt
		if started.IsZero() {
			started = p.CreatedAt
		}
		overdue := !started.IsZero() && now.Sub(started) >= relayLegPendingLimit
		switch link.State {
		case "failed":
			return back(proposal.Result{Status: store.ProposalFailed, Code: "node_rejected", Params: relayLegCode(link.LastError)})
		case "active":
		default: // pending: the entry has not reported the new forward
			if overdue {
				return back(proposal.Result{Status: store.ProposalFailed, Code: "node_offline"})
			}
			return proposal.Result{}
		}

		c, ok := link.Check()
		if !ok || c.At <= link.AppliedAt.Unix() || relayLegFamily6(c.To) != (to == store.RelayFamily6) {
			// nothing was checked at the new target since the entry reported it: check once, the next pass reads the answer
			if overdue {
				return back(proposal.Result{Status: store.ProposalFailed, Code: "path_failed", Params: relayLegCode("unchecked")})
			}
			runCheck(ctx, check, link.ID)
			return proposal.Result{}
		}
		switch {
		case c.CanUse():
			return proposal.Result{Status: store.ProposalApplied}
		case c.Leg.Status == "fail":
			return back(proposal.Result{Status: store.ProposalFailed, Code: "leg_failed", Params: relayLegCode(c.Leg.Code)})
		case c.Path.Status == "fail":
			return back(proposal.Result{Status: store.ProposalFailed, Code: "path_failed", Params: relayLegCode(c.Path.Code)})
		case overdue:
			return back(proposal.Result{Status: store.ProposalFailed, Code: "path_failed", Params: relayLegCode("inconclusive")})
		case now.Unix()-c.At >= int64(relayLegRecheckAfter/time.Second):
			// the check could not tell (busy, skipped): once more
			runCheck(ctx, check, link.ID)
		}
		return proposal.Result{}
	}
}

// runCheck makes one leg and path check; what it finds is stored by the check itself, and the next pass reads it.
func runCheck(ctx context.Context, check func(context.Context, string) (store.RelayCheck, error), id string) {
	ctx, cancel := context.WithTimeout(ctx, relayLegCheckBudget)
	defer cancel()
	_, _ = check(ctx, id)
}

const relayLegAgentOld = "agent_old"

// relayLegFamily is the family ("4", "6") of the words of the change; "" for anything else.
func relayLegFamily(word string) string {
	switch word {
	case store.RelayLegIPv4:
		return store.RelayFamily4
	case store.RelayLegIPv6:
		return store.RelayFamily6
	}
	return ""
}

// relayLegFamily6 says a check's target ("host:port") is on IPv6: only an IPv6 literal is written in brackets.
func relayLegFamily6(target string) bool { return strings.HasPrefix(target, "[") }

// relayLegCode is the params of an outcome that names a code. A code the agent or a check wrote is passed on only when it looks like
// one (no text, so no address either); else the screen is told "error".
func relayLegCode(code string) map[string]string {
	ok := code != "" && len(code) <= 40
	for _, r := range code {
		ok = ok && (r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}
	if !ok {
		code = "error"
	}
	return map[string]string{"code": code}
}
