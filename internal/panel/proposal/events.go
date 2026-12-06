package proposal

import (
	"context"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The events of the panel's proposals (source panel; the codes are in store.panelEventCodes). The params carry ids and codes, and
// the values of the change only for a kind whose values are public (KindInfo.PublicValues: a port yes, the name of a REALITY
// target no); no address of a server is in a proposal at all (store.ErrProposalAddress).
const (
	EventCreated = "proposal_created" // severity 1: a proposal was made (it waits, or the panel is making it)
	EventApplied = "proposal_applied" // severity 1: it is done; by = panel | owner
	EventFailed  = "proposal_failed"  // severity 2: the change did not happen; code says why
)

// What a Notify is told, the second argument.
const (
	NotifyCreated = "created" // a proposal waits for the owner
	NotifyApplied = "applied" // the panel made a change itself
	NotifyFailed  = "failed"  // a change did not happen
)

// Notify tells the owner. It is called only by the caller that won the write of the transition, and only for what the owner
// should hear: a proposal that waits for a decision (created), a change the panel made on its own (applied: what the owner
// accepted or reverted himself he knows), and any change that failed. The events are written either way.
type Notify func(p store.Proposal, what string)

// serverKind says whether the subject of the kind is an inbound (the event then carries it as inbound_id).
func serverKind(kind string) bool { return kind != KindRelayLeg }

// emit writes the event of a proposal. A failed write is the caller's error to report: the row is the truth, the event only
// the feed's line.
func emit(ctx context.Context, st *store.Store, p store.Proposal, code string, severity int, now time.Time) error {
	params := map[string]string{"proposal_id": p.ID, "kind": p.Kind, "reason": p.Reason}
	if p.OutcomeCode != "" {
		params["code"] = p.OutcomeCode
	}
	if code != EventCreated {
		params["by"] = "owner"
		if p.DecidedBy == "" {
			params["by"] = "panel"
		}
	}
	if Kinds[p.Kind].PublicValues {
		params["from"], params["to"] = p.Change.From, p.Change.To
	}
	e := store.EventRow{Time: now, Severity: severity, Code: code, Source: "panel", NodeID: p.NodeID, Params: params}
	if serverKind(p.Kind) {
		e.InboundID = p.Subject
	}
	return st.InsertEvent(ctx, e)
}
