//go:build !js

package nodecheck

import (
	"context"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// GetNodeSpeed reads what the weekly speed check stored for a node: the newest run that finished well, the history of the last weeks, the
// state, and what the fleet offers as the measuring point. The answer holds no address: the stored rows have none, and the target is
// named by the name its node has.
func (s *Service) GetNodeSpeed(ctx context.Context, req *connect.Request[nodecheckv1.GetNodeSpeedRequest]) (*connect.Response[nodecheckv1.GetNodeSpeedResponse], error) {
	node, err := s.node(ctx, req.Msg.GetNodeId())
	if err != nil {
		return nil, err
	}
	weeks := req.Msg.GetWeeks()
	if weeks == 0 {
		weeks = speedDefaultWeeks
	}
	weeks = min(weeks, speedMaxWeeks)
	now := s.now()
	history, err := s.st.NodeSpeeds(ctx, node.ID, now.Add(-time.Duration(weeks)*7*24*time.Hour).Unix(), speedHistoryRows)
	if err != nil {
		return nil, s.readFailed(ctx, "read node speeds", err)
	}
	done, err := s.st.LatestNodeSpeedDone(ctx, node.ID)
	if err != nil {
		return nil, s.readFailed(ctx, "read node speed", err)
	}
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

	usable, offer := speedTargets(node, nodes, live)
	out := &nodecheckv1.GetNodeSpeedResponse{NodeId: node.ID, NodeName: reachText(node.Name, 200), Target: offer}
	switch {
	case len(usable) > 0:
		out.TargetName = reachText(usable[0].Name, 200)
	case len(history) > 0:
		out.TargetName = history[0].TargetName // the one of the last run
	}
	newest, err := s.st.NodeSpeeds(ctx, node.ID, 0, 1) // the newest of all, older than the weeks asked for or not
	if err != nil {
		return nil, s.readFailed(ctx, "read node speed", err)
	}
	var head *store.NodeSpeedRow
	if len(newest) > 0 {
		head = &newest[0]
	}
	out.Head = s.speedHead(node, head, offer, live[node.ID], now)
	if done != nil {
		out.Last = speedResult(*done)
	}
	for _, r := range history {
		out.History = append(out.History, speedResult(r))
	}
	return connect.NewResponse(out), nil
}

// speedHead is the common head: the state a reader sees. The order is node_offline, unsupported, running, queued, no_target, error,
// stale, done (backend-checks-plan, section 0); target_offline is not a state of its own, it shows in the answer's target.
func (s *Service) speedHead(node store.NodeRow, newest *store.NodeSpeedRow, offer string, live store.NodeLiveRow, now time.Time) *nodecheckv1.CheckState {
	s.mu.Lock()
	var a activeRun
	if r := s.active[node.ID]; r != nil && r.kind == kindNodeSpeed {
		a = *r
	}
	s.mu.Unlock()
	head := &nodecheckv1.CheckState{Check: kindNodeSpeed, AgentCap: agentcap.SpeedMeter}
	switch {
	case !live.Connected:
		head.State = "node_offline"
	case !speedCapable(live):
		head.State = "unsupported"
	case a.kind != "" && a.running:
		head.State = "running"
	case a.kind != "":
		head.State = "queued"
	case offer == targetNone:
		head.State = targetNone
	case newest == nil:
		head.State = "never_run"
	case newest.State == "error":
		head.State = "error"
		head.Error = newest.Error
	case isStale(newest.AtUnix, now, speedStale):
		head.State = "stale"
	default:
		head.State = "done"
	}
	if a.kind != "" {
		head.StartedUnix = a.started.Unix()
	}
	if newest != nil {
		if a.kind == "" {
			head.StartedUnix = newest.StartedUnix
		}
		head.FinishedUnix, head.Trigger = newest.AtUnix, newest.Trigger
		head.DurationMs = uint32(max(0, newest.AtUnix-newest.StartedUnix) * 1000)
	}
	if wait := s.speedPause(node.ID, newest, now); wait > 0 {
		head.RetryAfterS = uint32((wait + time.Second - 1) / time.Second)
	}
	return head
}

// speedPause is how long the button is paused for a node: the cooldown counted from the start of the last run that reached the agents,
// whether it is kept in the database (a run's start, so a restart keeps it) or in memory (a run that has not finished).
func (s *Service) speedPause(nodeID string, newest *store.NodeSpeedRow, now time.Time) time.Duration {
	var last time.Time
	if newest != nil {
		last = time.Unix(newest.StartedUnix, 0)
	}
	s.mu.Lock()
	if t := s.startedAt[key(nodeID, kindNodeSpeed)]; t.After(last) {
		last = t
	}
	s.mu.Unlock()
	if last.IsZero() {
		return 0
	}
	return max(0, speedCooldown-now.Sub(last))
}

// speedResult is a stored run as the answer shows it: rates in megabits a second, times in milliseconds.
func speedResult(r store.NodeSpeedRow) *nodecheckv1.SpeedResult {
	return &nodecheckv1.SpeedResult{AtUnix: r.AtUnix, State: r.State, Error: r.Error, Trigger: r.Trigger, TargetName: r.TargetName,
		DownMbitS: float32(r.DownKbit) / 1000, UpMbitS: float32(r.UpKbit) / 1000, PingMs: float32(r.PingUS) / 1000, JitterMs: float32(r.JitterUS) / 1000,
		VolumeMb: uint32(r.Bytes >> 20), DurationMs: uint32(max(0, r.AtUnix-r.StartedUnix) * 1000)}
}
