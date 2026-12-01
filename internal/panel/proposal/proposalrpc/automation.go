package proposalrpc

import (
	"context"
	"errors"
	"sort"

	"connectrpc.com/connect"

	proposalv1 "github.com/mistgate/mistgate/gen/mistgate/proposal/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

var modeToProto = map[string]proposalv1.AutomationMode{
	store.AutomationOff:     proposalv1.AutomationMode_AUTOMATION_MODE_OFF,
	store.AutomationSuggest: proposalv1.AutomationMode_AUTOMATION_MODE_SUGGEST,
	store.AutomationAuto:    proposalv1.AutomationMode_AUTOMATION_MODE_AUTO,
}

var modeFromProto = map[proposalv1.AutomationMode]string{
	proposalv1.AutomationMode_AUTOMATION_MODE_UNSPECIFIED: "",
	proposalv1.AutomationMode_AUTOMATION_MODE_OFF:         store.AutomationOff,
	proposalv1.AutomationMode_AUTOMATION_MODE_SUGGEST:     store.AutomationSuggest,
	proposalv1.AutomationMode_AUTOMATION_MODE_AUTO:        store.AutomationAuto,
}

func sortedKinds() []string {
	kinds := make([]string, 0, len(proposal.Kinds))
	for k := range proposal.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return kinds
}

func settingsOf(rows []store.AutomationMode) []*proposalv1.AutomationSetting {
	out := make([]*proposalv1.AutomationSetting, 0, len(rows))
	for _, m := range rows {
		out = append(out, &proposalv1.AutomationSetting{Kind: m.Kind, Scope: m.Scope, ScopeId: m.ScopeID, Mode: modeToProto[m.Mode],
			SetByName: m.SetByName, SetUnix: m.SetAt.Unix()})
	}
	return out
}

// GetAutomation is the modes in force. Settings are the lines set (every one for node_id "", the ones that reach the node's
// objects for a node); subjects are the objects of the node (its servers, and what the panel holds back for it) with the mode
// that applies and where it comes from, and why the panel is not acting if it is not. For node_id "" the subjects are the ones
// the panel holds back or has a proposal for, on any node.
func (r rpc) GetAutomation(ctx context.Context, req *connect.Request[proposalv1.GetAutomationRequest]) (*connect.Response[proposalv1.GetAutomationResponse], error) {
	s, m := r.s, req.Msg
	if len(m.NodeId) > maxIDLen {
		return nil, fail(connect.CodeInvalidArgument, "a node id that is too long")
	}
	kinds := sortedKinds()
	if m.Kind != "" {
		if _, ok := proposal.Kinds[m.Kind]; !ok {
			return nil, fail(connect.CodeInvalidArgument, "unknown kind")
		}
		kinds = []string{m.Kind}
	}
	st := s.cfg.Store
	var rows []store.AutomationMode
	status := map[string]map[string]proposal.Status{}
	for _, kind := range kinds {
		kindRows, err := st.ListAutomationModes(ctx, kind)
		if err != nil {
			return nil, s.internal("get automation", "proposal_automation_failed", err)
		}
		rows = append(rows, kindRows...)
		if status[kind], err = proposal.ReadStatus(ctx, st, kind); err != nil {
			return nil, s.internal("get automation", "proposal_automation_failed", err)
		}
	}

	// the objects: the servers of the node, and everything the panel holds back or proposes for (on the node, or anywhere)
	type object struct{ nodeID, subject string }
	objects := map[object]bool{}
	var inboundIDs []string
	if m.NodeId != "" {
		ins, err := st.Access().InboundsOfNode(ctx, m.NodeId)
		if err != nil {
			return nil, s.internal("get automation", "proposal_automation_failed", err)
		}
		for _, in := range ins {
			objects[object{m.NodeId, in.ID}] = true
		}
	}
	for _, byKind := range status {
		for subject, e := range byKind {
			if m.NodeId == "" || e.Node == m.NodeId {
				objects[object{e.Node, subject}] = true
			}
		}
	}
	for o := range objects {
		inboundIDs = append(inboundIDs, o.subject)
	}
	briefs, err := st.InboundBriefs(ctx, inboundIDs)
	if err != nil {
		return nil, s.internal("get automation", "proposal_automation_failed", err)
	}
	profiles := map[string]bool{}
	for _, b := range briefs {
		if m.NodeId != "" && b.NodeID == m.NodeId {
			profiles[b.ProfileID] = true
		}
	}

	var subjects []*proposalv1.AutomationSubject
	ordered := make([]object, 0, len(objects))
	for o := range objects {
		ordered = append(ordered, o)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].nodeID != ordered[j].nodeID {
			return ordered[i].nodeID < ordered[j].nodeID
		}
		return ordered[i].subject < ordered[j].subject
	})
	for _, kind := range kinds {
		for _, o := range ordered {
			brief, isInbound := briefs[o.subject]
			entry, held := status[kind][o.subject]
			if kind == proposal.KindRelayLeg && !held {
				continue // a relay is known by what the panel holds back for it; there is no list of them here
			}
			if kind != proposal.KindRelayLeg && !isInbound {
				continue
			}
			mode, source := proposal.Resolve(rows, kind, o.nodeID, brief.ProfileID, o.subject)
			closed := proposal.Kinds[kind].AutoClosed[brief.Protocol]
			sub := &proposalv1.AutomationSubject{Kind: kind, NodeId: o.nodeID, SubjectId: o.subject, Mode: modeToProto[string(mode)], Source: source, AutoClosed: closed}
			if held {
				sub.Hold, sub.HoldSinceUnix, sub.HoldUntilUnix, sub.ProposalId, sub.HoldParams = entry.Hold, entry.Since, entry.Until, entry.ProposalID, entry.Params
			} else if mode == proposal.ModeAuto && closed != "" {
				sub.Hold = proposal.HoldNotEligible // auto where it is closed only proposes, before the first pass says so
			}
			subjects = append(subjects, sub)
		}
	}

	// the lines: every one for the panel view, the ones that reach this node's objects for a node
	var lines []store.AutomationMode
	for _, row := range rows {
		switch {
		case m.NodeId == "", row.Scope == store.AutomationScopePanel:
		case row.Scope == store.AutomationScopeNode:
			if row.ScopeID != m.NodeId {
				continue
			}
		case row.Scope == store.AutomationScopeProfile:
			if !profiles[row.ScopeID] {
				continue
			}
		default:
			if !objects[object{m.NodeId, row.ScopeID}] && !heldOnNode(status, row.Kind, row.ScopeID, m.NodeId) {
				continue
			}
		}
		lines = append(lines, row)
	}
	return connect.NewResponse(&proposalv1.GetAutomationResponse{Settings: settingsOf(lines), Subjects: subjects, NowUnix: s.cfg.Now().Unix()}), nil
}

func heldOnNode(status map[string]map[string]proposal.Status, kind, subject, nodeID string) bool {
	e, ok := status[kind][subject]
	return ok && e.Node == nodeID
}

// SetAutomationMode sets or clears (mode UNSPECIFIED) the mode of a kind at one level. Choosing AUTO asks for a fresh step-up:
// it lets the panel act on its own; every other change needs the owner's session only. AUTO is refused for a profile or a
// server whose protocol is closed to it (a change there would reach people only through new keys).
func (r rpc) SetAutomationMode(ctx context.Context, req *connect.Request[proposalv1.SetAutomationModeRequest]) (*connect.Response[proposalv1.SetAutomationModeResponse], error) {
	admin, err := auth.OwnerSession(ctx)
	if err != nil {
		return nil, err
	}
	s, m := r.s, req.Msg
	if _, ok := proposal.Kinds[m.Kind]; !ok {
		return nil, fail(connect.CodeInvalidArgument, "unknown kind")
	}
	mode, ok := modeFromProto[m.Mode]
	if !ok {
		return nil, fail(connect.CodeInvalidArgument, "unknown mode")
	}
	switch m.Scope {
	case store.AutomationScopePanel:
		if m.ScopeId != "" {
			return nil, fail(connect.CodeInvalidArgument, "the panel level has no id")
		}
	case store.AutomationScopeNode, store.AutomationScopeProfile, store.AutomationScopeServer:
		if m.ScopeId == "" || len(m.ScopeId) > maxIDLen {
			return nil, fail(connect.CodeInvalidArgument, "this level needs an id")
		}
	default:
		return nil, fail(connect.CodeInvalidArgument, "unknown level")
	}
	var protocol string
	if mode != "" { // clearing a level needs no object: the server may be gone
		if protocol, err = s.levelProtocol(ctx, m.Kind, m.Scope, m.ScopeId); err != nil {
			return nil, err
		}
	}
	if mode == store.AutomationAuto {
		if reason := proposal.Kinds[m.Kind].AutoClosed[protocol]; reason != "" {
			return nil, fail(connect.CodeFailedPrecondition, "automation is closed for this protocol: "+reason)
		}
		if err := s.cfg.StepUp(ctx); err != nil {
			return nil, err
		}
	}
	if err := s.cfg.Store.SetAutomationMode(ctx, m.Kind, m.Scope, m.ScopeId, mode, admin.ID, s.cfg.Now()); err != nil {
		return nil, s.internal("set automation mode", "proposal_mode_set_failed", err)
	}
	s.audit(ctx, admin, "automation.mode_set", map[string]any{"kind": m.Kind, "scope": m.Scope, "scope_id": m.ScopeId, "mode": mode})
	rows, err := s.cfg.Store.ListAutomationModes(ctx, m.Kind)
	if err != nil {
		return nil, s.internal("set automation mode", "proposal_mode_set_failed", err)
	}
	return connect.NewResponse(&proposalv1.SetAutomationModeResponse{Settings: settingsOf(rows)}), nil
}

// levelProtocol checks that the object a level names exists and returns the protocol of its servers when it names one profile
// or one server ("" for the panel and a node, whose servers differ).
func (s *Service) levelProtocol(ctx context.Context, kind, scope, id string) (string, error) {
	st := s.cfg.Store
	notFound := fail(connect.CodeNotFound, "no such "+scope)
	switch scope {
	case store.AutomationScopeNode:
		if _, err := st.Node(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", notFound
			}
			return "", s.internal("set automation mode", "proposal_mode_set_failed", err)
		}
	case store.AutomationScopeProfile:
		p, err := st.Access().Profile(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return "", notFound
		}
		if err != nil {
			return "", s.internal("set automation mode", "proposal_mode_set_failed", err)
		}
		return p.Protocol, nil
	case store.AutomationScopeServer:
		if kind == proposal.KindRelayLeg {
			return "", nil // the subject of a relay leg is a relay, which has no profile
		}
		briefs, err := st.InboundBriefs(ctx, []string{id})
		if err != nil {
			return "", s.internal("set automation mode", "proposal_mode_set_failed", err)
		}
		b, ok := briefs[id]
		if !ok {
			return "", notFound
		}
		return b.Protocol, nil
	}
	return "", nil
}
