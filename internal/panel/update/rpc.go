package update

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/release"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// rpc is the admin UpdateService (update.proto). Roles are decided by auth/policy.go before a call gets here;
// every change also needs a fresh step-up (Config.StepUp), checked first, before anything is read or written.
type rpc struct{ s *Service }

const edgeAdminRPCTimeout = 20 * time.Second

func (r rpc) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if !r.s.cfg.Edge {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, edgeAdminRPCTimeout)
}

var rolloutStatusProto = map[string]adminv1.RolloutStatus{
	store.RolloutRunning: adminv1.RolloutStatus_ROLLOUT_STATUS_RUNNING, store.RolloutPaused: adminv1.RolloutStatus_ROLLOUT_STATUS_PAUSED,
	store.RolloutDone: adminv1.RolloutStatus_ROLLOUT_STATUS_DONE, store.RolloutCancelled: adminv1.RolloutStatus_ROLLOUT_STATUS_CANCELLED,
	store.RolloutFailed: adminv1.RolloutStatus_ROLLOUT_STATUS_FAILED,
}

var stepStateProto = map[string]adminv1.StepState{
	store.StepPending: adminv1.StepState_STEP_STATE_PENDING, store.StepSent: adminv1.StepState_STEP_STATE_SENT,
	store.StepGating: adminv1.StepState_STEP_STATE_GATING, store.StepPassed: adminv1.StepState_STEP_STATE_PASSED,
	store.StepFailed: adminv1.StepState_STEP_STATE_FAILED, store.StepRolledBack: adminv1.StepState_STEP_STATE_ROLLED_BACK,
	store.StepSkipped: adminv1.StepState_STEP_STATE_SKIPPED,
}

func unixOrZero(t interface {
	IsZero() bool
	Unix() int64
}) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// rolloutMsg converts a rollout with its steps. Keys are sent whole ("updates.pause.<code>", "updates.step.err.<code>").
func rolloutMsg(ro store.RolloutRow, steps []store.StepRow) *adminv1.Rollout {
	return rolloutMsgWithProgress(ro, steps, nil)
}

func rolloutMsgWithProgress(ro store.RolloutRow, steps []store.StepRow, progress map[string]progressState) *adminv1.Rollout {
	m := &adminv1.Rollout{Id: ro.ID, Status: rolloutStatusProto[ro.Status], ToVersion: ro.ToVersion, ToBuilt: ro.ToBuilt,
		BatchSize: uint32(ro.BatchSize), CreatedUnix: ro.CreatedAt.Unix(), FinishedUnix: unixOrZero(ro.FinishedAt)}
	if ro.Status == store.RolloutPaused && ro.PauseKey != "" {
		m.PauseKey = "updates.pause." + ro.PauseKey
		m.PauseParams = map[string]string{}
		for k, v := range ro.PauseParams {
			if k != "node_id" { // internal: the alert uses it
				m.PauseParams[k] = v
			}
		}
	}
	for _, x := range steps {
		st := &adminv1.RolloutStep{NodeId: x.NodeID, NodeName: x.NodeName, Stage: uint32(x.Stage), State: stepStateProto[x.State],
			FromVersion: x.FromVersion, FromBuilt: x.FromBuilt, StartedUnix: unixOrZero(x.SentAt), FinishedUnix: unixOrZero(x.FinishedAt)}
		if x.ErrorKey != "" {
			st.ErrorKey = "updates.step.err." + x.ErrorKey
		}
		if len(x.Params) > 0 {
			st.Params = x.Params
		}
		p, ok := progress[x.NodeID]
		if !ok && x.ProgressPhase != "" {
			p, ok = progressState{RequestID: x.RequestID, Phase: x.ProgressPhase, Downloaded: x.ProgressDownloaded,
				Total: x.ProgressTotal, Speed: x.ProgressSpeed, UpdatedUnix: x.ProgressUpdatedUnix, Source: x.ProgressSource}, true
		}
		if ok && x.State == store.StepSent && x.RequestID != "" && p.RequestID == x.RequestID {
			st.DownloadPhase, st.DownloadedBytes, st.TotalBytes, st.BytesPerSecond = p.Phase, p.Downloaded, p.Total, p.Speed
			st.DownloadSource = reportedDownloadSource(p.Source)
		}
		m.Steps = append(m.Steps, st)
	}
	return m
}

func (r rpc) rolloutResp(ctx context.Context, ro store.RolloutRow) (*adminv1.Rollout, error) {
	steps, err := r.s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return nil, r.s.internal("load steps", err)
	}
	return rolloutMsg(ro, steps), nil
}

func (r rpc) GetUpdates(ctx context.Context, _ *connect.Request[adminv1.GetUpdatesRequest]) (*connect.Response[adminv1.GetUpdatesResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	s := r.s
	b := s.bundleFor(ctx)
	resp := &adminv1.GetUpdatesResponse{NowUnix: s.now().Unix(), Bundle: b.view, Panel: &adminv1.PanelBuild{
		Version: s.cfg.PanelVersion, Built: s.cfg.PanelBuilt, HasReleaseKey: s.cfg.Key != nil}}
	channel, err := s.updateChannel(ctx)
	if err != nil {
		return nil, s.internal("load update channel", err)
	}
	resp.UpdateChannel = string(channel)
	if runningChannel, ok := release.ChannelOf(s.cfg.PanelVersion); ok {
		resp.RunningVersionChannel = string(runningChannel)
	}
	offset, err := s.scheduleTimezoneOffset(ctx)
	if err != nil {
		return nil, s.internal("load update timezone", err)
	}
	resp.ScheduleTimezoneOffsetMinutes = offset
	var panelStatus PanelUpdateStatus
	if s.cfg.PanelUpdater != nil {
		panelStatus = s.cfg.PanelUpdater.Status()
		resp.Panel.Update = panelUpdateProto(panelStatus)
	}
	if panelStatus.Version != "" {
		if offeredChannel, ok := release.ChannelOf(panelStatus.Version); ok {
			resp.OfferedReleaseChannel = string(offeredChannel)
		}
	}
	resp.RunningNewerThanChannelOffers = panelStatus.RunningNewer
	if s.cfg.Key != nil {
		resp.Panel.ReleaseKeyFingerprint = fingerprint(s.cfg.Key)
	}
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil {
		ro, err = s.st.LatestRollout(ctx)
	}
	var steps []store.StepRow
	switch {
	case err == nil:
		if steps, err = s.st.RolloutSteps(ctx, ro.ID); err != nil {
			return nil, s.internal("load steps", err)
		}
		resp.Rollout = rolloutMsg(ro, steps)
	case err != store.ErrNotFound:
		return nil, s.internal("load rollout", err)
	}
	timeout, err := s.updateDownloadTimeout(ctx)
	if err != nil {
		return nil, s.internal("load update download timeout", err)
	}
	resp.UpdateDownloadTimeoutSeconds = uint32(timeout / time.Second)
	if !s.cfg.Edge {
		sources, err := s.updateDownloadSources(ctx)
		if err != nil {
			return nil, s.internal("load update download sources", err)
		}
		resp.UpdateDownloadSources = sources
	}
	if !ro.Active() {
		steps = nil // only an active rollout makes a node UPDATING
	}
	views, err := s.nodes(ctx, b, steps)
	if err != nil {
		return nil, s.internal("list nodes", err)
	}
	schedules, err := s.st.NodeUpdateSchedules(ctx)
	if err != nil {
		return nil, s.internal("load node update schedules", err)
	}
	senders, err := s.rollbackSenders(ctx)
	if err != nil {
		return nil, s.internal("rollback senders", err)
	}
	sortNodeViews(views)
	for _, v := range views {
		m := v.protoFor(ctx)
		if schedule, ok := schedules[v.row.ID]; ok {
			m.ScheduledUnix = schedule.ScheduledAt
			m.ScheduledVersion = schedule.ToVersion
			m.ScheduledBuilt = schedule.ToBuilt
			m.ScheduledTimezoneOffsetMinutes = schedule.TimezoneOffsetMinutes
			m.ScheduledMissed = schedule.MissedAt > 0
		}
		if lu, ok := currentLastUpdate(v.row); ok && m.LastUpdate != nil {
			m.LastUpdate.Reason = senders.reason(v.row.ID, lu)
		}
		resp.Nodes = append(resp.Nodes, m)
	}
	if s.dist != "" {
		resp.DistDir = s.dist
		if abs, err := filepath.Abs(s.dist); err == nil {
			resp.DistDir = abs
		}
	}
	resp.AgentNotes, resp.PanelNotes = s.releaseNotes(b, views, resp.Panel.Update)
	return connect.NewResponse(resp), nil
}

func (r rpc) GetOsUpdates(ctx context.Context, _ *connect.Request[adminv1.GetOsUpdatesRequest]) (*connect.Response[adminv1.GetOsUpdatesResponse], error) {
	s := r.s
	if err := edition.Check(!s.OSUpdatesEnabled(), edition.OSUpdates); err != nil {
		return nil, err
	}
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		return nil, s.internal("load OS update nodes", err)
	}
	liveRows, err := s.fl.Live(ctx)
	if err != nil {
		return nil, s.internal("load OS update liveness", err)
	}
	live := make(map[string]store.NodeLiveRow, len(liveRows))
	for _, row := range liveRows {
		live[row.NodeID] = row
	}
	stored, err := s.st.OsStatuses(ctx)
	if err != nil {
		return nil, s.internal("load OS update snapshots", err)
	}
	host := s.PanelHostOsStatus()
	resp := &adminv1.GetOsUpdatesResponse{NowUnix: s.now().Unix(), Nodes: []*adminv1.NodeOs{}, PanelHost: host}
	g, err := s.osGlobalNow(ctx)
	if err != nil {
		return nil, s.internal("check running rollouts", err)
	}
	if resp.Rollout, err = s.osRolloutOrLast(ctx); err != nil {
		return nil, s.internal("load OS rollout", err)
	}
	resp.ScheduleTimezoneOffsetMinutes, err = s.scheduleTimezoneOffset(ctx)
	if err != nil {
		return nil, s.internal("load update timezone", err)
	}
	reboots, _ := s.osReboots(ctx, s.now()) // a read that fails leaves the reboot limits unknown, not the page empty
	for _, node := range nodes {
		if node.State != "active" {
			continue
		}
		row := live[node.ID]
		var status *agentv1.OsStatus
		if saved, ok := stored[node.ID]; ok {
			status = &agentv1.OsStatus{}
			if err := protojson.Unmarshal([]byte(saved.StatusJSON), status); err != nil {
				s.log.Warn("stored OS status is invalid", "code", "os_status_decode_failed", "node", node.ID)
				status = nil
			}
		}
		var online uint32
		if row.Connected && row.UsersJSON != "" {
			var users map[string]int64
			if json.Unmarshal([]byte(row.UsersJSON), &users) == nil {
				online = uint32(len(users))
			}
		}
		capable := slices.Contains(node.AgentCaps, agentcap.OSStatus)
		facts, err := s.st.NodeFacts(ctx, node.ID)
		if err != nil {
			return nil, s.internal("read node facts", err)
		}
		inbounds, err := s.st.FleetInbounds(ctx, node.ID, true)
		if err != nil {
			return nil, s.internal("read node inbounds", err)
		}
		// Containers on one kernel share the boot id, so a match alone only means "same kernel": see onPanelServer.
		osn := s.osNodeOf(node, row.Connected, status, host, facts.Hostname, resp.NowUnix, reboots[node.ID])
		resp.Nodes = append(resp.Nodes, &adminv1.NodeOs{NodeId: node.ID, Name: node.Name, Connected: row.Connected,
			Supported: osn.supported, OnlineUsers: online, OnPanelServer: osn.onPanel, State: osUpdateState(capable, row.Connected, status, resp.NowUnix), Status: status,
			UpdateCapable: osn.updateCap, UpdateBlock: osBlockForMode(g, osn, store.OsModeSecurity),
			UpdateBlockAll: osBlockForMode(g, osn, store.OsModeAll), RebootBlock: osBlock(g, osn, true),
			RebootPossibleUnix: unixOrZero(osn.rebootAt), Inbounds: uint32(len(inbounds))})
	}
	return connect.NewResponse(resp), nil
}

// releaseNotes picks "What's new" for the two cards: the releases a node update would bring (newer than the oldest agent
// among the nodes, up to the trusted bundle) and the ones a panel update would bring (newer than this panel, up to the
// release it can install). The notes are informational and unsigned; without a verified release to go to, nothing is shown.
func (s *Service) releaseNotes(b *bundleState, views []nodeView, panel *adminv1.PanelUpdate) (agent, pnl []*adminv1.ReleaseNote) {
	src, ok := s.cfg.PanelUpdater.(interface{ ReleaseNotes() []ReleaseNote })
	if !ok {
		return nil, nil
	}
	all := src.ReleaseNotes()
	if len(all) == 0 {
		return nil, nil
	}
	if b != nil && b.trusted && b.manifest != nil {
		versions := make([]string, 0, len(views))
		for _, v := range views {
			versions = append(versions, v.row.AgentVersion)
		}
		agent = releaseNoteMsgs(notesBetween(all, oldestVersion(versions), b.manifest.Version))
	}
	if panel != nil && panel.Available {
		pnl = releaseNoteMsgs(notesBetween(all, s.cfg.PanelVersion, panel.Version))
	}
	return agent, pnl
}

func releaseNoteMsgs(notes []ReleaseNote) []*adminv1.ReleaseNote {
	out := make([]*adminv1.ReleaseNote, 0, len(notes))
	for _, n := range notes {
		out = append(out, &adminv1.ReleaseNote{Version: n.Version, Url: n.URL, PublishedUnix: n.PublishedUnix,
			En: n.En, Ru: n.Ru, Zh: n.Zh, Security: n.Security, Channel: string(n.Channel)})
	}
	return out
}

func panelUpdateProto(s PanelUpdateStatus) *adminv1.PanelUpdate {
	return &adminv1.PanelUpdate{
		Version: s.Version, Url: s.URL, PublishedUnix: s.PublishedUnix, CheckedUnix: s.CheckedUnix,
		Available: s.Available, Supported: s.Supported, Installable: s.Installable, Installing: s.Installing, ErrorKey: s.ErrorKey,
		Built: s.Built, Sha256: s.SHA256,
	}
}

func (r rpc) CheckPanelUpdate(ctx context.Context, _ *connect.Request[adminv1.CheckPanelUpdateRequest]) (*connect.Response[adminv1.CheckPanelUpdateResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if r.s.cfg.PanelUpdater == nil {
		return connect.NewResponse(&adminv1.CheckPanelUpdateResponse{Update: &adminv1.PanelUpdate{ErrorKey: "unsupported"}}), nil
	}
	status := r.s.cfg.PanelUpdater.Check(ctx)
	return connect.NewResponse(&adminv1.CheckPanelUpdateResponse{Update: panelUpdateProto(status)}), nil
}

func (r rpc) InstallPanelUpdate(ctx context.Context, req *connect.Request[adminv1.InstallPanelUpdateRequest]) (*connect.Response[adminv1.InstallPanelUpdateResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := edition.Check(r.s.cfg.Edge, edition.PanelUpdate); err != nil {
		return nil, err
	}
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	if r.s.cfg.PanelUpdater == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, ErrPanelUnsupported)
	}
	if err := r.s.beginPanelUpdate(ctx); err != nil {
		return nil, err
	}
	err := r.s.cfg.PanelUpdater.Install(ctx, req.Msg.ExpectedVersion, req.Msg.ExpectedSha256)
	r.s.finishPanelUpdate() // from here the updater's own "installing" state holds the reservation
	if err != nil {
		switch {
		case errors.Is(err, ErrPanelUnsupported), errors.Is(err, ErrNoPanelRelease), errors.Is(err, ErrNoPanelUpdate), errors.Is(err, ErrPanelAssetMissing),
			errors.Is(err, ErrPanelUnsigned), errors.Is(err, ErrPanelExpired), errors.Is(err, ErrPanelNoKey), errors.Is(err, ErrPanelChanged),
			errors.Is(err, ErrPanelUpdateChannelNotAllowed), errors.Is(err, ErrPanelUpdateChannelConfig):
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		default:
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
	}
	status := r.s.cfg.PanelUpdater.Status()
	r.s.audit(ctx, "panel_update", map[string]string{"version": status.Version, "sha256": status.SHA256})
	status.Installing = true // The helper is detached; this process will exit when systemd restarts the panel.
	return connect.NewResponse(&adminv1.InstallPanelUpdateResponse{Update: panelUpdateProto(status)}), nil
}

func (r rpc) StartRollout(ctx context.Context, req *connect.Request[adminv1.StartRolloutRequest]) (*connect.Response[adminv1.StartRolloutResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	ro, err := r.s.startPinned(ctx, req.Msg.NodeIds, int(req.Msg.BatchSize), req.Msg.ExpectedVersion, req.Msg.ExpectedBuilt)
	if err != nil {
		return nil, err
	}
	m, err := r.rolloutResp(ctx, ro)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.StartRolloutResponse{Rollout: m}), nil
}

func (r rpc) PauseRollout(ctx context.Context, req *connect.Request[adminv1.PauseRolloutRequest]) (*connect.Response[adminv1.PauseRolloutResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	ro, err := r.s.pauseByOwner(ctx, req.Msg.RolloutId)
	if err != nil {
		return nil, err
	}
	m, err := r.rolloutResp(ctx, ro)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.PauseRolloutResponse{Rollout: m}), nil
}

func (r rpc) ResumeRollout(ctx context.Context, req *connect.Request[adminv1.ResumeRolloutRequest]) (*connect.Response[adminv1.ResumeRolloutResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	ro, err := r.s.resume(ctx, req.Msg.RolloutId)
	if err != nil {
		return nil, err
	}
	m, err := r.rolloutResp(ctx, ro)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ResumeRolloutResponse{Rollout: m}), nil
}

func (r rpc) CancelRollout(ctx context.Context, req *connect.Request[adminv1.CancelRolloutRequest]) (*connect.Response[adminv1.CancelRolloutResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	ro, err := r.s.cancel(ctx, req.Msg.RolloutId)
	if err != nil {
		return nil, err
	}
	m, err := r.rolloutResp(ctx, ro)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.CancelRolloutResponse{Rollout: m}), nil
}

func (r rpc) RollbackNode(ctx context.Context, req *connect.Request[adminv1.RollbackNodeRequest]) (*connect.Response[adminv1.RollbackNodeResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	v, err := r.s.rollbackNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.RollbackNodeResponse{Node: v.protoFor(ctx)}), nil
}

func (r rpc) RescanBundle(ctx context.Context, _ *connect.Request[adminv1.RescanBundleRequest]) (*connect.Response[adminv1.RescanBundleResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	var b *bundleState
	if r.s.cfg.Edge {
		b = r.s.refreshReleaseBundle(ctx)
	} else {
		b = r.s.rescanForRequest()
	}
	view := b.view
	audit := map[string]string{"status": b.view.Status.String()}
	if !r.s.cfg.Edge {
		// Reading the folder is not all: the bundle of a new release also has to be fetched from its source, and the owner is told
		// honestly whether that is done, going on, or waiting for something (Bundle.params "sync", "sync_wait").
		if outcome, wait := r.s.syncBundleOnRequest(ctx); outcome != "" {
			if cur := r.s.current(); cur != nil {
				b = cur // a bundle installed by the sync is the one to show
			}
			view = proto.Clone(b.view).(*adminv1.Bundle)
			if view.Params == nil {
				view.Params = map[string]string{}
			}
			view.Params["sync"] = outcome
			audit["sync"] = outcome
			if wait != "" {
				view.Params["sync_wait"], audit["sync_wait"] = wait, wait
			}
		}
	}
	r.s.audit(ctx, "update_rescan", audit)
	return connect.NewResponse(&adminv1.RescanBundleResponse{Bundle: view}), nil
}

func (r rpc) ScheduleNodeUpdate(ctx context.Context, req *connect.Request[adminv1.ScheduleNodeUpdateRequest]) (*connect.Response[adminv1.ScheduleNodeUpdateResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	row, err := r.s.scheduleNodeUpdate(ctx, req.Msg.NodeId, req.Msg.LocalDatetime, req.Msg.TimezoneOffsetMinutes, req.Msg.ExpectedVersion, req.Msg.ExpectedBuilt)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ScheduleNodeUpdateResponse{
		ScheduledUnix: row.ScheduledAt, Version: row.ToVersion, Built: row.ToBuilt, TimezoneOffsetMinutes: row.TimezoneOffsetMinutes,
	}), nil
}

func (r rpc) CancelNodeUpdateSchedule(ctx context.Context, req *connect.Request[adminv1.CancelNodeUpdateScheduleRequest]) (*connect.Response[adminv1.CancelNodeUpdateScheduleResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	cancelled, err := r.s.st.DeleteNodeUpdateSchedule(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, r.s.internal("cancel node update schedule", err)
	}
	if cancelled {
		r.s.audit(ctx, "node_update_schedule_cancel", map[string]string{"node_id": req.Msg.NodeId})
		r.s.kick()
	}
	return connect.NewResponse(&adminv1.CancelNodeUpdateScheduleResponse{Cancelled: cancelled}), nil
}

func (r rpc) SetUpdateTimezone(ctx context.Context, req *connect.Request[adminv1.SetUpdateTimezoneRequest]) (*connect.Response[adminv1.SetUpdateTimezoneResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	if err := r.s.setScheduleTimezone(ctx, req.Msg.TimezoneOffsetMinutes); err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.SetUpdateTimezoneResponse{TimezoneOffsetMinutes: req.Msg.TimezoneOffsetMinutes}), nil
}

func (r rpc) SetUpdateChannel(ctx context.Context, req *connect.Request[adminv1.SetUpdateChannelRequest]) (*connect.Response[adminv1.SetUpdateChannelResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	channel, ok := release.ParseChannel(req.Msg.Channel)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("channel must be stable, testing or dev"))
	}
	old, err := r.s.updateChannel(ctx)
	if err != nil {
		return nil, r.s.internal("load update channel", err)
	}
	if channel != old {
		if err := r.s.st.SetSettingIfChanged(ctx, UpdateChannelSetting, string(channel)); err != nil {
			return nil, r.s.internal("save update channel", err)
		}
		r.s.audit(ctx, "update.channel", map[string]string{"old": string(old), "new": string(channel)})
		if invalidator, ok := r.s.cfg.PanelUpdater.(interface{ Invalidate() }); ok {
			invalidator.Invalidate()
		}
	}
	return connect.NewResponse(&adminv1.SetUpdateChannelResponse{Channel: string(channel)}), nil
}

func (r rpc) SetUpdateDownloadTimeout(ctx context.Context, req *connect.Request[adminv1.SetUpdateDownloadTimeoutRequest]) (*connect.Response[adminv1.SetUpdateDownloadTimeoutResponse], error) {
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	if err := r.s.setUpdateDownloadTimeout(ctx, req.Msg.TimeoutSeconds); err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.SetUpdateDownloadTimeoutResponse{TimeoutSeconds: req.Msg.TimeoutSeconds}), nil
}

func (r rpc) SetUpdateDownloadSources(ctx context.Context, req *connect.Request[adminv1.SetUpdateDownloadSourcesRequest]) (*connect.Response[adminv1.SetUpdateDownloadSourcesResponse], error) {
	if r.s.cfg.Edge {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("optional update download sources are not available in this edition"))
	}
	ctx, cancel := r.requestContext(ctx)
	defer cancel()
	if err := r.s.cfg.StepUp(ctx); err != nil {
		return nil, err
	}
	sources, err := r.s.setUpdateDownloadSources(ctx, req.Msg.GetSources())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.SetUpdateDownloadSourcesResponse{Sources: sources}), nil
}

// Conditions is the health condition source (health.Service.AddConditionSource): while the active rollout is paused
// because a step failed, the gate failed or the panel lost track of a step, UPDATE_FAILED is raised; resuming,
// cancelling or a new rollout makes it go away. A pause by the owner or by a changed bundle raises nothing.
func (s *Service) Conditions(ctx context.Context) []health.ExtCond {
	return append(s.agentConditions(ctx), s.osConditions(ctx)...)
}

func (s *Service) agentConditions(ctx context.Context) []health.ExtCond {
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return []health.ExtCond{{Kind: "update_failed", Hold: true}}
	}
	if err != nil || ro.Status != store.RolloutPaused {
		return nil
	}
	switch ro.PauseKey {
	case pauseStepFailed, pauseGateFailed, pausePanelRestart:
	default:
		return nil
	}
	params := map[string]string{"rollout_id": ro.ID, "node": ro.PauseParams["node"], "reason": ro.PauseParams["reason"]}
	return []health.ExtCond{{Kind: "update_failed", NodeID: ro.PauseParams["node_id"], Subject: ro.ID, Severity: 2,
		Why: "health.alert.update_failed.why." + ro.PauseKey, Params: params}}
}
