//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"slices"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The answers of RunNodeCheck that are not a start (the response's error word).
const (
	errUnsupportedCheck = "unsupported_check"
	errNodeOffline      = "node_offline"
	errAgentTooOld      = "agent_too_old"
	errBusy             = "busy"
	errTooSoon          = "too_soon"
)

// RunNodeCheck starts a check of a node from the button (owner only). The checks are in this order: the check is known, the node is
// connected, its agent can run it, nothing runs on the node, the pause since the last run is over. A start is a background run and
// the answer is "queued"; nothing is sent to the agent before then.
func (s *Service) RunNodeCheck(ctx context.Context, req *connect.Request[nodecheckv1.RunNodeCheckRequest]) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error) {
	reply := func(state, errWord string, retry uint32) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error) {
		return connect.NewResponse(&nodecheckv1.RunNodeCheckResponse{State: state, Error: errWord, RetryAfterS: retry}), nil
	}
	kind, id := req.Msg.GetCheck(), req.Msg.GetNodeId()
	spec := kinds[kind]
	if spec == nil {
		return reply("", errUnsupportedCheck, 0)
	}
	node, err := s.node(ctx, id)
	if err != nil {
		return nil, err
	}
	live, err := s.liveOf(ctx, id)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	switch {
	case !live.Connected:
		return reply("", errNodeOffline, 0)
	case !slices.Contains(live.AgentCaps, spec.cap):
		return reply("", errAgentTooOld, 0)
	}
	now := s.now()
	if s.isActive(id) {
		return reply("", errBusy, 0)
	}
	rows, err := s.st.NodeChecks(ctx, id)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	if wait := s.pause(spec, id, kind, rows, now); wait > 0 {
		return reply("", errTooSoon, uint32((wait+999_999_999)/1_000_000_000))
	}
	if !s.start(node, kind, "button", now) {
		return reply("", errBusy, 0)
	}
	params, _ := json.Marshal(map[string]string{"node": id, "check": kind}) // the node's id and the check: no address
	if err := s.st.Audit(ctx, now, store.AuditEntry{Actor: auth.ActorID(ctx), Action: "node.check_run", Params: string(params), Result: "ok"}); err != nil {
		s.log.Warn("node checks: audit failed", "code", "node_check_audit_failed", "err", err)
	}
	return reply("queued", "", 0)
}

// isActive says a run holds the node.
func (s *Service) isActive(nodeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, held := s.active[nodeID]
	return held
}

// node reads one node; a node that is not there (or is retired) is not found.
func (s *Service) node(ctx context.Context, id string) (store.NodeRow, error) {
	if id == "" {
		return store.NodeRow{}, connect.NewError(connect.CodeInvalidArgument, errNodeRequired)
	}
	n, err := s.st.Node(ctx, id)
	switch {
	case err == nil && n.State != "retired":
		return n, nil
	case err == nil || isNotFound(err):
		return store.NodeRow{}, connect.NewError(connect.CodeNotFound, errNoSuchNode)
	}
	return store.NodeRow{}, connect.NewError(connect.CodeInternal, errReadFailed)
}

// liveOf is the live row of one node; a node with no live row is offline.
func (s *Service) liveOf(ctx context.Context, id string) (store.NodeLiveRow, error) {
	if s.link == nil {
		return store.NodeLiveRow{}, nil
	}
	rows, err := s.link.Live(ctx)
	if err != nil {
		return store.NodeLiveRow{}, err
	}
	for _, r := range rows {
		if r.NodeID == id {
			return r, nil
		}
	}
	return store.NodeLiveRow{}, nil
}
