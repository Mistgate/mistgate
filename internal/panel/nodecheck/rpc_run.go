//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The answers of RunNodeCheck that are not a start (the response's error word). errSourcesOff (switches.go) is one too: every source
// of the check is switched off.
const (
	errUnsupportedCheck = "unsupported_check"
	errNodeOffline      = "node_offline"
	errAgentTooOld      = "agent_too_old"
	errBusy             = "busy"
	errTooSoon          = "too_soon"
	errNoTarget         = "no_target"      // node_speed: the fleet has no node of country RU to measure against
	errTargetOffline    = "target_offline" // node_speed: none of them is connected with an agent that can serve
)

// RunNodeCheck starts a check of a node from the button (owner only). The checks are in this order: the check is known, the node is
// connected, its agent can run it, nothing runs on the node, the pause since the last run is over. A start is a background run and
// the answer is "queued"; nothing is sent to the agent before then.
func (s *Service) RunNodeCheck(ctx context.Context, req *connect.Request[nodecheckv1.RunNodeCheckRequest]) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error) {
	reply := func(state, errWord string, retry uint32) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error) {
		return connect.NewResponse(&nodecheckv1.RunNodeCheckResponse{State: state, Error: errWord, RetryAfterS: retry}), nil
	}
	kind, id := req.Msg.GetCheck(), req.Msg.GetNodeId()
	if kind == kindNodeSpeed {
		return s.runSpeedButton(ctx, id, reply)
	}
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
	kv, err := s.switchValues(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errReadFailed)
	}
	if checkOff(kind, offSet(kind, kv)) {
		return reply("", errSourcesOff, 0) // the owner switched off what the check asks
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
	s.auditRun(ctx, now, id, kind)
	return reply("queued", "", 0)
}

// auditRun records a run of the button: the node's id and the check, no address.
func (s *Service) auditRun(ctx context.Context, now time.Time, id, kind string) {
	params, _ := json.Marshal(map[string]string{"node": id, "check": kind})
	if err := s.st.Audit(ctx, now, store.AuditEntry{Actor: auth.ActorID(ctx), Action: "node.check_run", Params: string(params), Result: "ok"}); err != nil {
		s.log.Warn("node checks: audit failed", "code", "node_check_audit_failed", "err", err)
	}
}

// runSpeedButton starts the speed measurement of a node from the button. The order is the others': the node is connected, its agent
// can run the meter, nothing runs on it, the pause since the last run is over; then the fleet must have a node in Russia that is
// connected and free. A start is a background run and the answer is "queued".
func (s *Service) runSpeedButton(ctx context.Context, id string, reply func(state, errWord string, retry uint32) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error)) (*connect.Response[nodecheckv1.RunNodeCheckResponse], error) {
	node, err := s.node(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.speed == nil {
		return reply("", errUnsupportedCheck, 0)
	}
	now := s.now()
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		return nil, s.readFailed(ctx, "list the nodes", err)
	}
	liveRows, err := s.st.NodeLive(ctx, now, "", false)
	if err != nil {
		return nil, s.readFailed(ctx, "read live nodes", err)
	}
	live := map[string]store.NodeLiveRow{}
	for _, l := range liveRows {
		live[l.NodeID] = l
	}
	switch {
	case !live[id].Connected:
		return reply("", errNodeOffline, 0)
	case !speedCapable(live[id]):
		return reply("", errAgentTooOld, 0)
	case s.isActive(id):
		return reply("", errBusy, 0)
	}
	last, err := s.st.NodeSpeeds(ctx, id, 0, 1)
	if err != nil {
		return nil, s.readFailed(ctx, "read node speeds", err)
	}
	var newest *store.NodeSpeedRow
	if len(last) > 0 {
		newest = &last[0]
	}
	if wait := s.speedPause(id, newest, now); wait > 0 {
		return reply("", errTooSoon, uint32((wait+999_999_999)/1_000_000_000))
	}
	targets, offer := speedTargets(node, nodes, live)
	switch offer {
	case targetNone:
		return reply("", errNoTarget, 0)
	case targetOffline:
		return reply("", errTargetOffline, 0)
	}
	target, ok := s.claimSpeed(id, targets, now)
	if !ok {
		return reply("", errBusy, 0) // the node or every target is in another run
	}
	s.launchSpeed(node, target, "button", now)
	s.auditRun(ctx, now, id, kindNodeSpeed)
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
	rows, err := s.st.NodeLive(ctx, s.now(), id, false)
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
