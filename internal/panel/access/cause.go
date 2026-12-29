package access

import (
	"context"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/cause"
)

// causeHours is the window of the counters behind GetUserCause.
const causeHours = 24

// SetCauseSources plugs in what GetUserCause reads outside this module; its own part, the person's counters, needs no plug. A source
// that is not set counts as one that did not answer.
func (s *Service) SetCauseSources(src cause.Sources) {
	s.causeSources = src
}

// GetUserCause says why a person cannot connect: the rules are package cause, shared with the MCP tool user_diagnose. It reads what
// the caller may read anyway (GetUser, GetUserConnection, Overview, GetChecks, ListAlerts are open to every role) and stores nothing.
func (s *Service) GetUserCause(ctx context.Context, req *connect.Request[adminv1.GetUserCauseRequest]) (*connect.Response[adminv1.GetUserCauseResponse], error) {
	user, err := s.GetUser(ctx, connect.NewRequest(&adminv1.GetUserRequest{UserId: req.Msg.UserId}))
	if err != nil {
		return nil, err
	}
	now, src := s.now().Unix(), s.causeSources
	src.Connection = s.GetUserConnection
	w := cause.Diagnose(cause.Read(ctx, src, user.Msg, causeHours, now)).Why
	resp := &adminv1.GetUserCauseResponse{Certain: w.Certain, Because: w.Because, NoCause: w.NoCause, NowUnix: now}
	if w.Cause != nil {
		resp.Cause = causeItem(*w.Cause)
	}
	for _, it := range w.Also {
		resp.Also = append(resp.Also, causeItem(it))
	}
	for _, g := range w.NotChecked {
		resp.NotChecked = append(resp.NotChecked, &adminv1.CauseGap{What: g.What, NodeId: g.NodeID, NodeName: g.NodeName, Reason: g.Reason})
	}
	return connect.NewResponse(resp), nil
}

func causeItem(it cause.Item) *adminv1.CauseItem {
	m := &adminv1.CauseItem{Code: it.Code, DeviceIds: it.Devices, Count: it.Count, Value: it.Value}
	for _, n := range it.Nodes {
		node := &adminv1.CauseNode{NodeId: n.ID, NodeName: n.Name}
		switch it.Code {
		case "node_down":
			node.SinceUnix = n.SinceUnix
		case "node_blocked_in_country", "node_partly_in_country":
			node.Country = n.Country
		}
		m.Nodes, m.NodesTotal = append(m.Nodes, node), uint32(it.NodesTotal)
	}
	return m
}
