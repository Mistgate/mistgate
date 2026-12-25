package update

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/release"
	"google.golang.org/protobuf/encoding/protojson"
)

// The rollout state machine. Everything a rollout knows lives in the database; the
// worker pass (tick) looks at it every few seconds, advances what can advance and starts what may start. A
// command (UpdateAgent, RollbackAgent) runs in its own goroutine because it waits for the agent's answer, and only
// records what it got; decisions about reconnects and gates are made by the pass from observable state alone, so a
// panel restart in any step loses nothing.

// Pause codes (Rollout.pause_key is "updates.pause.<code>").
const (
	pauseOwner         = "owner"
	pauseStepFailed    = "step_failed"
	pauseGateFailed    = "gate_failed"
	pauseBundleChanged = "bundle_changed"
	pausePanelRestart  = "panel_restart_ambiguous"
)

// Step error codes the panel itself produces (the agent's own codes come through as they are).
const (
	errNoAnswer        = "no_answer"
	errNotReconnected  = "not_reconnected"
	errNotCommitted    = "not_committed"     // the new build sent no update_committed
	errStateNotApplied = "state_not_applied" // drift, or the applied hash is not the desired one (before 0.1.47 it also meant the other two)
	errInboundsUnread  = "inbounds_unreadable"
	errInboundFailed   = "inbound_failed"
	errProbeFailed     = "probe_failed"
	errWarpDown        = "warp_down"
	errRolledBackAgent = "rolled_back_by_agent"
	errAgentFailed     = "agent_failed"
	errManual          = "manual"
	errRollbackFailed  = "rollback_failed"
	errOffline         = "offline"
	errUnsupported     = "unsupported"
	errUpToDate        = "up_to_date"
	errCancelled       = "cancelled"
)

const maxBatch = 10

func precondition(msg string) error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
}

func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, errors.New("no such "+what))
}

var errInternal = connect.NewError(connect.CodeInternal, errors.New("internal error"))

func (s *Service) internal(what string, err error) error {
	s.log.Error("update: "+what, "code", "update_internal_error", "err", err)
	return errInternal
}

func jsonString(m map[string]string) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func lowerLess(a, b string) bool { return strings.ToLower(a) < strings.ToLower(b) }

// ---------------------------------------------------------------------------------------------------
// Start, pause, resume, cancel

// bundleMatches reports whether the bundle on disk is trusted and is the release the rollout ships.
func (s *Service) bundleMatches(ro store.RolloutRow) bool {
	if s.cfg.Edge {
		manifest, err := release.Parse(ro.Manifest)
		return err == nil && ro.ToVersion == s.cfg.PanelVersion && manifest.Version == ro.ToVersion &&
			manifest.Built == ro.ToBuilt && s.now().Unix() <= manifest.Expires
	}
	b := s.current()
	return b != nil && b.trusted && bytes.Equal(b.raw, ro.Manifest)
}

// defaultBatch is the number of nodes updated at the same time after the canary when the owner gave none.
func defaultBatch(nodes int) int {
	if nodes < 5 {
		return 1
	}
	return 2
}

// SortRolloutCandidates applies the canary order used by StartRollout and returns its default batch size.
func SortRolloutCandidates(nodes []*adminv1.NodeUpdate) int {
	byID := make(map[string]*adminv1.NodeUpdate, len(nodes))
	views := make([]nodeView, 0, len(nodes))
	for _, n := range nodes {
		byID[n.GetNodeId()] = n
		views = append(views, nodeView{
			row:    store.NodeRow{ID: n.GetNodeId(), Name: n.GetName()},
			online: int(n.GetOnlineUsers()), inbounds: int(n.GetInbounds()),
		})
	}
	canaryOrder(views)
	for i, view := range views {
		nodes[i] = byID[view.row.ID]
	}
	return defaultBatch(len(nodes))
}

// canaryOrder puts the node with the fewest online users first, then the fewest inbounds, then by name.
func canaryOrder(v []nodeView) {
	sort.SliceStable(v, func(i, j int) bool {
		a, b := v[i], v[j]
		switch {
		case a.online != b.online:
			return a.online < b.online
		case a.inbounds != b.inbounds:
			return a.inbounds < b.inbounds
		}
		return lowerLess(a.row.Name, b.row.Name)
	})
}

// skipKey is why a node that cannot be updated is skipped.
func skipKey(st adminv1.NodeUpdateState) string {
	switch st {
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_UP_TO_DATE:
		return errUpToDate
	case adminv1.NodeUpdateState_NODE_UPDATE_STATE_UNSUPPORTED:
		return errUnsupported
	}
	return errOffline
}

func updatable(st adminv1.NodeUpdateState) bool {
	return st == adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED ||
		st == adminv1.NodeUpdateState_NODE_UPDATE_STATE_ROLLED_BACK || st == adminv1.NodeUpdateState_NODE_UPDATE_STATE_FAILED
}

// beginPanelUpdate reserves the same mutex used by rollout creation so the panel cannot begin an agent rollout
// while a panel binary replacement is being checked and scheduled.
func (s *Service) beginPanelUpdate(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bundleSyncing {
		return precondition("a GitHub node bundle is being installed")
	}
	if s.panelBusy() {
		return precondition("a panel update is already being installed")
	}
	if _, err := s.st.ActiveRollout(ctx); err == nil {
		return precondition("finish or cancel the active node rollout before updating the panel")
	} else if !errors.Is(err, store.ErrNotFound) {
		return s.internal("check active rollout before panel update", err)
	}
	if active, err := s.osRolloutRunning(ctx); err != nil {
		return s.internal("check OS rollout before panel update", err)
	} else if active {
		return precondition("an OS update of a node is running; wait for it to finish before updating the panel")
	}
	s.panelInstalling = true
	return nil
}

// finishPanelUpdate ends the reservation of the Install call. An accepted install is then held by the updater's
// "installing" state, which ends when its helper unit finishes without replacing the panel (or after its timeout).
func (s *Service) finishPanelUpdate() {
	s.mu.Lock()
	s.panelInstalling = false
	s.mu.Unlock()
}

// panelBusy reports a panel update being scheduled or run by its helper. The caller holds s.mu.
func (s *Service) panelBusy() bool {
	return s.panelInstalling || (s.cfg.PanelUpdater != nil && s.cfg.PanelUpdater.Status().Installing)
}

// bundlePin is the release a caller approved: the rollout starts only while it is still the trusted bundle.
type bundlePin struct {
	version string
	built   int64
}

// start creates a rollout of the trusted bundle. nodeIDs empty = every OUTDATED node.
func (s *Service) start(ctx context.Context, nodeIDs []string, batch int) (store.RolloutRow, error) {
	return s.startWithActorAndSchedule(ctx, nodeIDs, batch, s.cfg.Actor(ctx), nil, nil)
}

// startPinned is start for the bundle the owner approved (StartRollout's expected version and build time).
func (s *Service) startPinned(ctx context.Context, nodeIDs []string, batch int, version string, built int64) (store.RolloutRow, error) {
	return s.startWithActorAndSchedule(ctx, nodeIDs, batch, s.cfg.Actor(ctx), &bundlePin{version, built}, nil)
}

func (s *Service) startWithActorAndSchedule(ctx context.Context, nodeIDs []string, batch int, actor string, pin *bundlePin, scheduled *store.NodeUpdateScheduleRow) (store.RolloutRow, error) {
	if batch < 0 || batch > maxBatch {
		return store.RolloutRow{}, connect.NewError(connect.CodeInvalidArgument, errors.New("batch_size must be 0 to 10"))
	}
	if s.cfg.Key == nil {
		return store.RolloutRow{}, precondition("no release key in this build")
	}
	var b *bundleState
	if s.cfg.Edge {
		b = s.releaseBundle(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bundleSyncing {
		return store.RolloutRow{}, precondition("the GitHub node bundle is being installed")
	}
	if s.panelBusy() {
		return store.RolloutRow{}, precondition("a panel update is being installed")
	}
	if !s.cfg.Edge {
		b = s.rescanForRequest() // what is on disk now is what ships; ASN parsing stays off the request path
	}
	if !b.trusted {
		return store.RolloutRow{}, precondition("no trusted bundle")
	}
	if scheduled != nil && (scheduled.ToBuilt != b.manifest.Built || scheduled.ToVersion != b.manifest.Version) {
		return store.RolloutRow{}, precondition("scheduled bundle is no longer available")
	}
	if pin != nil && (pin.version != b.manifest.Version || pin.built != b.manifest.Built) {
		return store.RolloutRow{}, precondition("the update bundle changed; review the new version")
	}
	if active, err := s.osRolloutRunning(ctx); err != nil {
		return store.RolloutRow{}, s.internal("check OS rollout", err)
	} else if active {
		return store.RolloutRow{}, precondition("an OS update of a node is running; wait for it to finish")
	}
	active, activeErr := s.st.ActiveRollout(ctx)
	if activeErr == nil {
		if scheduled != nil || len(nodeIDs) != 1 {
			return store.RolloutRow{}, precondition("a rollout is already active")
		}
		if active.Status != store.RolloutRunning {
			return store.RolloutRow{}, precondition("the active rollout is paused; resume or cancel it before adding a node")
		}
		if active.ToVersion != b.manifest.Version || active.ToBuilt != b.manifest.Built || !bytes.Equal(active.Manifest, b.raw) {
			return store.RolloutRow{}, precondition("the active rollout uses a different release; finish it before updating this node")
		}
		return s.addNodeToRunningRollout(ctx, active, b, nodeIDs[0], actor)
	} else if !errors.Is(activeErr, store.ErrNotFound) {
		return store.RolloutRow{}, s.internal("active rollout", activeErr)
	}
	views, err := s.nodes(ctx, b, nil)
	if err != nil {
		return store.RolloutRow{}, s.internal("list nodes", err)
	}
	var cands []nodeView
	var skipped []nodeView
	if len(nodeIDs) == 0 {
		for _, v := range views {
			if v.state == adminv1.NodeUpdateState_NODE_UPDATE_STATE_OUTDATED {
				cands = append(cands, v)
			}
		}
	} else {
		seen := map[string]bool{}
		for _, id := range nodeIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			i := slices.IndexFunc(views, func(v nodeView) bool { return v.row.ID == id })
			switch {
			case i < 0:
				return store.RolloutRow{}, notFound("node")
			case updatable(views[i].state):
				cands = append(cands, views[i])
			default:
				skipped = append(skipped, views[i])
			}
		}
	}
	if len(cands) == 0 {
		return store.RolloutRow{}, precondition("no node to update")
	}
	canaryOrder(cands)
	if batch == 0 {
		batch = defaultBatch(len(cands))
	}
	now := s.now()
	ro := store.RolloutRow{ID: store.NewID("rol_"), Status: store.RolloutRunning, ToVersion: b.manifest.Version, ToBuilt: b.manifest.Built,
		Manifest: b.raw, Signature: b.sig, BatchSize: batch, CreatedBy: actor, CreatedAt: now}
	var steps []store.StepRow
	lastStage := 0
	for i, v := range cands {
		stage := 0
		if i > 0 {
			stage = 1 + (i-1)/batch
		}
		lastStage = stage
		steps = append(steps, store.StepRow{NodeID: v.row.ID, NodeName: v.row.Name, Stage: stage, State: store.StepPending,
			FromVersion: v.row.AgentVersion, FromBuilt: v.row.AgentBuilt})
	}
	for _, v := range skipped { // decided from the start: a bucket after the last batch, so the canary stays alone in stage 0
		steps = append(steps, store.StepRow{NodeID: v.row.ID, NodeName: v.row.Name, Stage: lastStage + 1, State: store.StepSkipped,
			FromVersion: v.row.AgentVersion, FromBuilt: v.row.AgentBuilt, FinishedAt: now, ErrorKey: skipKey(v.state)})
	}
	var createErr error
	if scheduled != nil {
		createErr = s.st.CreateScheduledRollout(ctx, ro, steps, *scheduled)
	} else {
		updateIDs := make([]string, 0, len(cands))
		for _, v := range cands {
			updateIDs = append(updateIDs, v.row.ID)
		}
		createErr = s.st.CreateRolloutAndClearSchedules(ctx, ro, steps, updateIDs)
	}
	if createErr != nil {
		if errors.Is(createErr, store.ErrConflict) {
			if scheduled != nil {
				return store.RolloutRow{}, precondition("scheduled update changed or was cancelled")
			}
			return store.RolloutRow{}, precondition("a rollout is already active")
		}
		return store.RolloutRow{}, s.internal("create rollout", createErr)
	}
	s.auditAs(ctx, actor, "update_rollout_start", map[string]string{"rollout_id": ro.ID, "version": ro.ToVersion, "nodes": fmt.Sprint(len(cands)),
		"batch_size": fmt.Sprint(batch)})
	s.loadUpdating(ctx)
	s.kick()
	return ro, nil
}

// addNodeToRunningRollout lets an owner update a specific second node without waiting for the whole fleet rollout to
// finish. The node gets a new stage directly after the stage in progress, so the canary and batch order stay intact.
func (s *Service) addNodeToRunningRollout(ctx context.Context, ro store.RolloutRow, b *bundleState, nodeID, actor string) (store.RolloutRow, error) {
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return store.RolloutRow{}, s.internal("load active rollout steps", err)
	}
	for _, step := range steps {
		if step.NodeID == nodeID {
			return store.RolloutRow{}, precondition("this node is already included in the active rollout")
		}
	}
	views, err := s.nodes(ctx, b, steps)
	if err != nil {
		return store.RolloutRow{}, s.internal("list nodes to add to rollout", err)
	}
	i := slices.IndexFunc(views, func(v nodeView) bool { return v.row.ID == nodeID })
	if i < 0 {
		return store.RolloutRow{}, notFound("node")
	}
	v := views[i]
	if !updatable(v.state) {
		return store.RolloutRow{}, precondition("no node to update")
	}
	stage := stageAfterCurrent(steps)
	step := store.StepRow{NodeID: v.row.ID, NodeName: v.row.Name, Stage: stage, State: store.StepPending,
		FromVersion: v.row.AgentVersion, FromBuilt: v.row.AgentBuilt}
	if err := s.st.AddNodeToRunningRollout(ctx, ro.ID, ro.ToVersion, ro.ToBuilt, stage, step); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.RolloutRow{}, precondition("the active rollout changed; refresh the page and try again")
		}
		return store.RolloutRow{}, s.internal("add node to rollout", err)
	}
	s.auditAs(ctx, actor, "update_rollout_add_node", map[string]string{"rollout_id": ro.ID, "node_id": nodeID, "node": v.row.Name,
		"version": ro.ToVersion, "stage": fmt.Sprint(stage)})
	s.loadUpdating(ctx)
	s.kick()
	return ro, nil
}

// stageAfterCurrent inserts an explicit node update after the earliest unfinished stage and before later batches.
func stageAfterCurrent(steps []store.StepRow) int {
	current, last := -1, -1
	for _, step := range steps {
		if step.Stage > last {
			last = step.Stage
		}
		if !step.Decided() && (current < 0 || step.Stage < current) {
			current = step.Stage
		}
	}
	if current < 0 {
		current = last
	}
	return current + 1
}

// activeByID loads the rollout the caller named (empty id = the active one) and requires it to be active.
func (s *Service) activeByID(ctx context.Context, id string) (store.RolloutRow, error) {
	var ro store.RolloutRow
	var err error
	if id == "" {
		ro, err = s.st.ActiveRollout(ctx)
	} else {
		ro, err = s.st.Rollout(ctx, id)
	}
	if errors.Is(err, store.ErrNotFound) {
		if id == "" {
			return ro, precondition("rollout is not active")
		}
		return ro, notFound("rollout")
	}
	if err != nil {
		return ro, s.internal("load rollout", err)
	}
	if !ro.Active() {
		return ro, precondition("rollout is not active")
	}
	return ro, nil
}

func (s *Service) pauseByOwner(ctx context.Context, id string) (store.RolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ro, err := s.activeByID(ctx, id)
	if err != nil {
		return ro, err
	}
	if ro.Status == store.RolloutPaused {
		return ro, nil // idempotent
	}
	actor := s.cfg.Actor(ctx)
	ok, err := s.st.SetRolloutStatus(ctx, ro.ID, []string{store.RolloutRunning}, store.RolloutPaused, pauseOwner, nil, time.Time{})
	if err != nil {
		return ro, s.internal("pause rollout", err)
	}
	if !ok {
		return s.lostWrite(ctx, ro.ID, store.RolloutPaused)
	}
	s.auditAs(ctx, actor, "update_rollout_pause", map[string]string{"rollout_id": ro.ID})
	return s.reload(ctx, ro.ID)
}

// lostWrite answers an owner whose write was not taken: the rollout changed after it was read, which on the edge a pass or
// another owner does from another process. It is a success only when the rollout is in the status the owner wanted anyway.
func (s *Service) lostWrite(ctx context.Context, id, wanted string) (store.RolloutRow, error) {
	ro, err := s.reload(ctx, id)
	switch {
	case err != nil || ro.Status == wanted:
		return ro, err
	case !ro.Active():
		return ro, precondition("rollout is not active")
	case isCancelWait(ro.PauseKey, nil):
		return ro, precondition("rollout cancellation is waiting for a node to finish")
	}
	return ro, precondition("the active rollout changed; refresh the page and try again")
}

// stepOnNode: the node was told to update, or is being checked after it.
func stepOnNode(x store.StepRow) bool {
	return x.State == store.StepSent || x.State == store.StepGating
}

// agentRolloutGoing is osRolloutRunning for the agent rollout: it is running, or a stopped one still has a step on a node.
func (s *Service) agentRolloutGoing(ctx context.Context) (bool, error) {
	ro, err := s.st.ActiveRollout(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || ro.Status == store.RolloutRunning {
		return err == nil, err
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	return slices.ContainsFunc(steps, stepOnNode), err
}

func (s *Service) resume(ctx context.Context, id string) (store.RolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ro, err := s.activeByID(ctx, id)
	if err != nil {
		return ro, err
	}
	if ro.Status != store.RolloutPaused {
		return ro, precondition("rollout is not paused")
	}
	if isCancelWait(ro.PauseKey, nil) {
		return ro, precondition("rollout cancellation is waiting for a node to finish")
	}
	if active, err := s.osRolloutRunning(ctx); err != nil {
		return ro, s.internal("check OS rollout", err)
	} else if active {
		return ro, precondition("an OS update of a node is running; wait for it to finish")
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return ro, s.internal("load steps", err)
	}
	if slices.ContainsFunc(steps, func(x store.StepRow) bool { return x.State == store.StepPending }) && !s.bundleMatches(ro) {
		return ro, precondition("the bundle differs from this rollout: cancel it and start again")
	}
	actor := s.cfg.Actor(ctx)
	ok, err := s.st.ResumeRollout(ctx, ro)
	if err != nil {
		return ro, s.internal("resume rollout", err)
	}
	if !ok {
		return s.lostWrite(ctx, ro.ID, store.RolloutRunning)
	}
	s.auditAs(ctx, actor, "update_rollout_resume", map[string]string{"rollout_id": ro.ID})
	s.kick()
	return s.reload(ctx, ro.ID)
}

func (s *Service) cancel(ctx context.Context, id string) (store.RolloutRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ro, err := s.activeByID(ctx, id)
	if err != nil {
		return ro, err
	}
	actor := s.cfg.Actor(ctx)
	ok, err := s.st.CancelRollout(ctx, ro.ID, errCancelled, pauseCancelWait, s.now())
	if err != nil {
		return ro, s.internal("cancel rollout", err)
	}
	if !ok {
		return s.lostWrite(ctx, ro.ID, store.RolloutCancelled)
	}
	s.auditAs(ctx, actor, "update_rollout_cancel", map[string]string{"rollout_id": ro.ID})
	s.loadUpdating(ctx)
	if ro, err = s.reload(ctx, ro.ID); err == nil && ro.Status == store.RolloutCancelled {
		s.startNodeBundleSyncLocked()
	}
	return ro, err
}

func (s *Service) reload(ctx context.Context, id string) (store.RolloutRow, error) {
	ro, err := s.st.Rollout(ctx, id)
	if err != nil {
		return ro, s.internal("reload rollout", err)
	}
	return ro, nil
}

// finishIfDone ends a rollout that has nothing left to do: DONE, FAILED (a step failed or was rolled back) or
// CANCELLED (the owner cancelled). A PAUSED rollout is only ended this way after a cancel: otherwise the pause (and
// its alert) waits for the owner.
func (s *Service) finishIfDone(ctx context.Context, ro store.RolloutRow, steps []store.StepRow) bool {
	cancelled, bad := ro.Status == store.RolloutPaused && isCancelWait(ro.PauseKey, nil), false
	for _, x := range steps {
		switch {
		case !x.Decided():
			return false
		case x.State == store.StepFailed || x.State == store.StepRolledBack:
			bad = true
		case x.State == store.StepSkipped && x.ErrorKey == errCancelled:
			cancelled = true
		}
	}
	if ro.Status == store.RolloutPaused && !cancelled {
		return false
	}
	status := store.RolloutDone
	switch {
	case cancelled:
		status = store.RolloutCancelled
	case bad:
		status = store.RolloutFailed
	}
	ok, err := s.st.FinishRollout(ctx, ro, status, s.now()) // changed meanwhile: the next pass decides from that
	if err != nil {
		s.log.Warn("update: finish rollout", "rollout", ro.ID, "err", err)
		return false
	}
	if ok {
		s.startNodeBundleSyncLocked() // the bundle the rollout kept waiting is fetched now, not at the next poll
	}
	return ok
}

// ---------------------------------------------------------------------------------------------------
// The worker pass

// pass is one look at the active rollout.
type pass struct {
	s     *Service
	ctx   context.Context
	ro    store.RolloutRow
	steps []store.StepRow
	live  map[string]store.NodeLiveRow
	now   time.Time
	// downloadWait is loaded once per worker pass so an in-flight edge step and
	// the command deadline use the same panel setting without one database read
	// per node.
	downloadWait time.Duration
}

func (s *Service) tick(ctx context.Context) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("update: load rollout", "err", err)
		} else {
			s.setUpdating(map[string]bool{})
		}
		return
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		s.log.Warn("update: load steps", "err", err)
		return
	}
	if ro.Status == store.RolloutPaused && isCancelWait(ro.PauseKey, nil) &&
		slices.ContainsFunc(steps, func(x store.StepRow) bool { return x.State == store.StepPending }) {
		// A step went back to the queue after the cancel (its node refused a rollback): nobody launches it, so it is cancelled too.
		if _, err := s.st.CancelRollout(ctx, ro.ID, errCancelled, pauseCancelWait, now); err != nil {
			s.log.Warn("update: cancel a queued step", "code", "update_cancel_queued_step_failed", "rollout", ro.ID, "err", err)
		}
		s.loadUpdating(ctx)
		return // the next pass goes on from the new state
	}
	liveRows, err := s.fl.Live(ctx)
	if err != nil {
		s.log.Warn("update: load live nodes", "err", err)
		return
	}
	live := make(map[string]store.NodeLiveRow, len(liveRows))
	for _, row := range liveRows {
		live[row.NodeID] = row
	}
	p := &pass{s: s, ctx: ctx, ro: ro, steps: steps, live: live, now: now, downloadWait: s.downloadTimeoutOrDefault(ctx)}
	for i := range p.steps {
		switch p.steps[i].State {
		case store.StepSent:
			p.advanceSent(i)
		case store.StepGating:
			p.advanceGate(i)
		}
	}
	if p.ro.Status == store.RolloutRunning {
		p.launch()
	}
	s.finishIfDone(ctx, p.ro, p.steps)
	s.loadUpdating(ctx)
}

// save writes a step, logging a failure (the next pass sees the old row and tries again).
func (p *pass) save(x *store.StepRow) bool {
	if err := p.s.st.SaveStep(p.ctx, x); err != nil {
		if errors.Is(err, store.ErrConflict) {
			p.s.log.Debug("update: step changed concurrently", "node", x.NodeID)
			return false
		}
		p.s.log.Warn("update: save step", "node", x.NodeID, "err", err)
		return false
	}
	return true
}

// finish records the outcome of a step.
func (p *pass) finish(x *store.StepRow, state, key string, params map[string]string) bool {
	updated := *x
	updated.State, updated.ErrorKey, updated.Params, updated.FinishedAt = state, key, params, p.now
	updated.RequestID, updated.RequestAt, updated.Answer, updated.DownloadSHA, updated.AnswerWait = "", time.Time{}, "", "", 0
	updated.ProgressPhase, updated.ProgressRank, updated.ProgressDownloaded, updated.ProgressTotal, updated.ProgressSpeed, updated.ProgressUpdatedUnix, updated.ProgressError, updated.ProgressSource = "", -1, 0, 0, 0, 0, "", ""
	if !p.save(&updated) {
		return false
	}
	*x = updated
	p.s.clearProgress(x.NodeID)
	delete(p.s.failing, x.NodeID)
	p.event(x, state, key)
	if state == store.StepPassed {
		// An agent that raises update_committed with to_built records this itself (fleet); this covers an older one, so the
		// node shows its last update at once, not after its next Hello.
		lu := store.LastUpdateRow{Outcome: "ok", FromVersion: x.FromVersion, FromBuilt: x.FromBuilt, ToVersion: p.ro.ToVersion, ToBuilt: p.ro.ToBuilt, AtUnix: p.now.Unix()}
		if err := p.s.st.SetLastUpdateIfNewer(p.ctx, x.NodeID, lu); err != nil {
			p.s.log.Warn("update: record last update", "node", x.NodeID, "err", err)
		}
	}
	return true
}

// finishAndPause ends a step and pauses the rollout for it. A pass that did not win the write of its step (the step was
// decided meanwhile) pauses nothing.
func (p *pass) finishAndPause(x *store.StepRow, state, key string, params map[string]string, pauseCode, reason string) {
	if p.finish(x, state, key, params) {
		p.pause(pauseCode, x, reason)
	}
}

// event puts the outcome of a step on the node's event list (the node page says "updated to ..." or why not). A skipped
// step is not an event: nothing happened to the node.
func (p *pass) event(x *store.StepRow, state, key string) {
	code, sev := "update_step_passed", 1
	switch state {
	case store.StepFailed:
		code, sev = "update_step_failed", 3
	case store.StepRolledBack:
		code, sev = "update_step_rolled_back", 2
	case store.StepPassed:
	default:
		return
	}
	params := map[string]string{"from_version": x.FromVersion, "to_version": p.ro.ToVersion}
	if key != "" {
		params["reason"] = key
	}
	maps.Copy(params, failedProfileNotes(x.Params))
	if err := p.s.st.InsertEvent(p.ctx, store.EventRow{Time: p.now, Severity: sev, Code: code, Source: "panel", NodeID: x.NodeID, Params: params}); err != nil {
		p.s.log.Warn("update: step event", "node", x.NodeID, "err", err)
	}
}

// pause stops the rollout because of a step; a pause by the owner gives way to a failure, a failure stays as the first said it.
func (p *pass) pause(code string, x *store.StepRow, reason string) {
	if p.ro.Status != store.RolloutRunning && !(p.ro.Status == store.RolloutPaused && p.ro.PauseKey == pauseOwner) {
		return
	}
	params := map[string]string{"node": x.NodeName, "node_id": x.NodeID, "reason": reason}
	maps.Copy(params, failedProfileNotes(x.Params)) // the profiles that did not pass: the owner reads them on the pause too
	// A second writer must keep a pause it recorded unless an owner resumed after this pass read the old one.
	ro, ok, err := pauseOverRead(p.ctx, p.ro.ID, p.ro, code, params, rolloutPauseState, rolloutPauseCAS{p.s.st})
	if err != nil {
		p.s.log.Warn("update: pause rollout", "rollout", p.ro.ID, "err", err)
		return
	}
	p.ro = ro
	if ok {
		p.ro.Status, p.ro.PauseKey, p.ro.PauseParams = store.RolloutPaused, code, params
		p.s.log.Warn("update: rollout paused", "rollout", p.ro.ID, "reason", code, "node", x.NodeName, "detail", reason)
	}
}

func (p *pass) node(x *store.StepRow) (n store.NodeRow, live store.NodeLiveRow, ok bool) {
	n, err := p.s.st.Node(p.ctx, x.NodeID)
	if err != nil {
		p.s.log.Warn("update: load node", "node", x.NodeID, "err", err)
		return n, store.NodeLiveRow{}, false
	}
	return n, p.live[x.NodeID], true
}

// recentLast returns the node's reported last update when it is about this rollout's build and newer than the step.
func (p *pass) recentLast(n store.NodeRow, x *store.StepRow) (store.LastUpdateRow, bool) {
	lu, ok := n.LastUpdate()
	if !ok || lu.ToBuilt != p.ro.ToBuilt || lu.AtUnix < x.SentAt.Unix() {
		return store.LastUpdateRow{}, false
	}
	return lu, true
}

// advanceSent watches a step whose command went out: the node comes back with the new build (gate), or rolled
// itself back, or the deadline passes.
func (p *pass) advanceSent(i int) {
	x := &p.steps[i]
	n, live, ok := p.node(x)
	if !ok {
		return
	}
	connected := live.Connected
	if connected && n.AgentBuilt >= p.ro.ToBuilt {
		updated := *x
		updated.State, updated.ReconnectedAt = store.StepGating, p.now
		updated.RequestID, updated.RequestAt, updated.Answer, updated.DownloadSHA, updated.AnswerWait = "", time.Time{}, "", "", 0
		if p.save(&updated) {
			*x = updated
			p.s.clearProgress(x.NodeID)
		}
		return
	}
	if connected {
		if lu, ok := p.recentLast(n, x); ok && lu.Outcome == "rolled_back" {
			p.finishAndPause(x, store.StepRolledBack, errRolledBackAgent, map[string]string{"reason": lu.Reason}, pauseGateFailed, errRolledBackAgent)
			return
		} else if ok && lu.Outcome == "failed" {
			p.finishAndPause(x, store.StepFailed, errAgentFailed, map[string]string{"reason": lu.Reason}, pauseStepFailed, errAgentFailed)
			return
		}
	}
	if p.s.cfg.Edge && x.Answer != "" && x.AckedAt.IsZero() {
		var result agentv1.CommandResult
		if err := protojson.Unmarshal([]byte(x.Answer), &result); err != nil {
			p.s.log.Warn("update: decode recorded update answer", "node", x.NodeID, "err", err)
		} else {
			p.s.applyUpdateAnswer(p, x, &result, nil)
			if x.State != store.StepSent {
				return
			}
		}
	}
	if p.s.inflight[x.NodeID] {
		return // the command goroutine is still waiting for the answer (its own timeout ends that)
	}
	cfg := p.s.cfg
	switch {
	case !x.AckedAt.IsZero():
		if p.now.After(x.AckedAt.Add(cfg.ReconnectWait)) {
			p.finishAndPause(x, store.StepFailed, errNotReconnected, nil, pauseGateFailed, errNotReconnected)
		}
	case p.now.After(x.SentAt.Add(p.stepAnswerWait(x) + cfg.ReconnectWait)):
		pauseCode := pauseGateFailed
		if p.s.orphans[x.NodeID] { // nobody has been waiting for this answer since the panel restarted
			pauseCode = pausePanelRestart
		}
		p.finishAndPause(x, store.StepFailed, errNoAnswer, nil, pauseCode, errNoAnswer)
	}
}

func (p *pass) configuredAnswerWait(n store.NodeRow) time.Duration {
	wait := p.s.cfg.AnswerWait
	if p.downloadTimeoutFor(n) > 0 && wait < p.downloadWait+time.Minute {
		wait = p.downloadWait + time.Minute
	}
	return wait
}

func (p *pass) downloadTimeoutFor(n store.NodeRow) time.Duration {
	if !slices.Contains(n.AgentCaps, agentcap.UpdateTimeout) {
		return 0
	}
	return p.downloadWait
}

func (p *pass) stepAnswerWait(x *store.StepRow) time.Duration {
	if x.AnswerWait > 0 {
		return x.AnswerWait
	}
	// Steps created before answer_wait_seconds was introduced have no snapshot.
	// Keep their historical behavior while all newly sent steps persist one.
	return p.s.cfg.AnswerWait
}

// gateResult is the outcome of one evaluation of the gate.
type gateResult struct {
	pass bool
	hard string // a failure that ends the gate now
	soft string // what is still missing; it fails the gate only at the deadline
	with map[string]string
	wait bool // the second vantage runs: do not fail at the deadline yet (it ends within its own timeout)
	// waiting are the names of the profiles that have not passed yet (failed since the start, or without an OK round of the
	// checker): the OS update shows them while it waits.
	waiting []string
}

// gate evaluates the rollout gate for a node that is back with the new build: the new build confirmed itself (update_committed),
// and the node is healthy (healthGate).
func (p *pass) gate(x *store.StepRow, n store.NodeRow, drift bool) gateResult {
	s := p.s
	committed := false
	if lu, ok := p.recentLast(n, x); ok && lu.Outcome == "ok" {
		committed = true
	}
	if !committed {
		// Only an event newer than this step's command, for this build: the one of an earlier update of the same node (rolled
		// back and started again) must not pass the gate. No slack here: a commit comes minutes after the command.
		if ok, err := s.st.NodeEventSince(p.ctx, x.NodeID, "update_committed", x.SentAt, p.ro.ToBuilt); err == nil && ok {
			committed = true
		}
	}
	g := s.healthGate(p.ctx, x.NodeID, n, drift, x.ReconnectedAt, x.PreFailed, p.now, committed)
	if g.hard == "" && !committed { // the first thing missing is what the owner reads
		g.pass, g.soft = false, errNotCommitted
	}
	return g
}

// healthGate is the part of the gate that looks at what the node does, shared by the agent rollout and the OS rollout: the
// desired state is applied, no profile that worked before is failed (30 s of grace), WARP is up where a profile leaves through
// it, and the synthetic probes have run since `since` (the node was back). preFailed are the profiles that were already failed
// before the change. settled: the node's own word that the job is done (the OS job) or the update committed; with it the probes may
// pass on the relaxed rule of vantage.go when only the panel's own path is lossy.
func (s *Service) healthGate(ctx context.Context, nodeID string, n store.NodeRow, drift bool, since time.Time, preFailed []string, now time.Time, settled bool) gateResult {
	var soft string
	with := map[string]string{}
	miss := func(key string) {
		if soft == "" {
			soft = key
		}
	}
	if drift || (n.DesiredHash != "" && n.AppliedHash != n.DesiredHash) {
		miss(errStateNotApplied)
	}
	inbounds, err := s.st.FleetInbounds(ctx, nodeID, true)
	if err != nil {
		miss(errInboundsUnread)
	}
	var newlyFailed, pending []string
	label := map[string]string{} // inbound id -> the name of its profile
	warpEgress := false
	for _, in := range inbounds {
		label[in.ID] = cmp.Or(in.ProfileName, in.Protocol)
		var settings struct {
			Egress string `json:"egress"`
		}
		// the panel wrote these settings itself: one it cannot read says nothing about the node, so it only skips the WARP look
		if json.Unmarshal([]byte(in.Settings), &settings) == nil && in.Enabled && settings.Egress == "warp" {
			warpEgress = true
		}
		if in.State == "failed" && !slices.Contains(preFailed, in.ID) {
			newlyFailed = append(newlyFailed, in.ID)
		}
	}
	if warpEgress && !s.warpUpSince(ctx, nodeID, since) {
		miss(errWarpDown)
	}
	if len(newlyFailed) > 0 {
		with["inbound"] = newlyFailed[0]
		first, seen := s.failing[nodeID]
		if !seen {
			s.failing[nodeID] = now
		} else if now.Sub(first) >= s.cfg.InboundGrace {
			return gateResult{hard: errInboundFailed, with: with}
		}
		miss(errInboundFailed)
	} else {
		delete(s.failing, nodeID)
	}
	pathLooksLossy := false // T of vantage.go
	if s.hl != nil {
		probeable, ok, failed, timeoutsOnly, failedFor, err := s.hl.NodeChecksSince(ctx, nodeID, since)
		if err != nil {
			miss(errProbeFailed)
		} else if probeable > 0 && ok < probeable {
			listed := false
			if ids, err := s.hl.NodeChecksPending(ctx, nodeID, since); err == nil {
				pending, listed = ids, true
			}
			// A profile whose check was already failing when the step was sent is not what this update broke: it is left out of the
			// count, and when nothing else fails the step passes and says which profiles it did not hold against the update.
			var skipped []string
			pending, skipped = withoutProbeSick(pending, preFailed)
			if listed && len(pending) == 0 && len(skipped) > 0 {
				skippedProfileParams(with, skipped, label)
			} else {
				miss(errProbeFailed)
				pathLooksLossy = ok+failed == probeable && timeoutsOnly && failedFor >= vantageMinFailing
				if _, _, _, err := s.hl.RunChecksNow(ctx, nodeID); err != nil {
					s.log.Warn("update: run checks", "node", nodeID, "err", err)
				}
			}
		}
	}
	wait := false
	// P: probe_failed is the last thing checked above, so when it is the first miss it is the only one.
	if soft == errProbeFailed && pathLooksLossy && settled && s.nodeSelfGood(ctx, nodeID, inbounds, since) {
		v := s.vantageOf(nodeID, since)
		for k, val := range v.params() {
			with[k] = val
		}
		wait = v.verdict == ""
		if v.verdict == vantageOK {
			soft = ""
		}
	}
	if soft == errProbeFailed { // what the owner reads: which profiles did not pass, and the error of the last round of each
		for k, v := range s.failedProfileParams(ctx, nodeID, pending, label, since) {
			with[k] = v
		}
	}
	var waiting []string
	for _, id := range append(newlyFailed, pending...) {
		if name := label[id]; name != "" && !slices.Contains(waiting, name) {
			waiting = append(waiting, name)
		}
	}
	slices.Sort(waiting)
	return gateResult{pass: soft == "", soft: soft, with: with, wait: wait, waiting: waiting}
}

// warpUpSince requires a WARP health report from this connection and a usable tunnel. Without a report, or while it is
// starting/down/unavailable, WARP-egress profiles remain a soft gate miss until the gate deadline.
func (s *Service) warpUpSince(ctx context.Context, nodeID string, since time.Time) bool {
	account, err := s.st.WarpAccount(ctx, nodeID)
	if err != nil || account.HealthAt.Before(since) {
		return false
	}
	var health agentv1.WarpHealth
	if err := protojson.Unmarshal([]byte(account.HealthJSON), &health); err != nil {
		return false
	}
	return health.State == agentv1.WarpState_WARP_STATE_UP
}

// advanceGate runs the gate of a node that reconnected with the new build.
func (p *pass) advanceGate(i int) {
	x := &p.steps[i]
	s := p.s
	if s.cfg.Edge && x.RequestID != "" {
		gateKey, with := rollbackParams(x.Params)
		if x.Answer != "" {
			var result agentv1.CommandResult
			if err := protojson.Unmarshal([]byte(x.Answer), &result); err != nil {
				s.log.Warn("update: decode recorded rollback answer", "node", x.NodeID, "err", err)
			} else {
				s.applyRollbackAnswer(p, x, gateKey, with, &result, nil)
				return
			}
		}
		if p.now.Before(x.RequestAt.Add(edgeRollbackTimeout)) {
			return
		}
		n, live, ok := p.node(x)
		if !ok {
			return
		}
		if with["manual"] == "1" {
			if live.Connected && n.AgentBuilt < p.ro.ToBuilt {
				p.finishAndPause(x, store.StepRolledBack, errManual, nil, pauseOwner, errManual)
			} else {
				p.finishAndPause(x, store.StepFailed, errRollbackFailed, map[string]string{"reason": errNoAnswer}, pauseOwner, errManual)
			}
			return
		}
		if live.Connected && n.AgentBuilt < p.ro.ToBuilt {
			p.finishAndPause(x, store.StepRolledBack, gateKey, with, pauseGateFailed, gateKey)
		} else {
			params := make(map[string]string, len(with)+2)
			for k, v := range with {
				params[k] = v
			}
			params["reason"], params["gate"] = errNoAnswer, gateKey
			p.finishAndPause(x, store.StepFailed, errRollbackFailed, params, pauseGateFailed, gateKey)
		}
		return
	}
	if s.inflight[x.NodeID] {
		return // a RollbackAgent is on its way
	}
	n, live, ok := p.node(x)
	if !ok {
		return
	}
	connected := live.Connected
	deadline := !p.now.Before(x.ReconnectedAt.Add(s.cfg.GateWait))
	if connected && n.AgentBuilt < p.ro.ToBuilt { // the old build is running again: it rolled itself back (or the guard did)
		if lu, ok := p.recentLast(n, x); ok && lu.Outcome == "rolled_back" {
			p.finishAndPause(x, store.StepRolledBack, errRolledBackAgent, map[string]string{"reason": lu.Reason}, pauseGateFailed, errRolledBackAgent)
			return
		}
		if deadline {
			p.finishAndPause(x, store.StepFailed, errNotReconnected, nil, pauseGateFailed, errNotReconnected)
		}
		return
	}
	if !connected { // gone again after coming back with the new build: nothing to roll back over the stream
		if deadline {
			p.finishAndPause(x, store.StepFailed, errNotReconnected, nil, pauseGateFailed, errNotReconnected)
		}
		return
	}
	g := p.gate(x, n, live.Drift)
	if !g.pass && g.hard == "" && deadline && !g.wait {
		// The node and its live row were read when this pass began; a Hello or an ApplyResult that landed since may have put
		// the node in order. Look once more before undoing anything: a failed look decides nothing (the next pass looks
		// again), and a node that is gone by now is not sent a rollback.
		n2, live2, ok := p.reread(x)
		if !ok {
			return
		}
		if !live2.Connected {
			p.finishAndPause(x, store.StepFailed, errNotReconnected, nil, pauseGateFailed, errNotReconnected)
			return
		}
		g = p.gate(x, n2, live2.Drift)
	}
	switch {
	case g.pass:
		var note map[string]string // the second vantage's words, when the pass needed it
		if len(g.with) > 0 {
			note = g.with
		}
		p.finish(x, store.StepPassed, "", note)
	case g.hard != "":
		p.failGate(x, g.hard, g.with)
	case deadline && !g.wait:
		p.failGate(x, g.soft, g.with)
	}
}

// reread loads the node and its live row afresh, for the last look before a soft gate failure is acted on.
func (p *pass) reread(x *store.StepRow) (store.NodeRow, store.NodeLiveRow, bool) {
	n, err := p.s.st.Node(p.ctx, x.NodeID)
	if err != nil {
		return n, store.NodeLiveRow{}, false
	}
	live, err := p.s.fl.NodeLive(p.ctx, x.NodeID)
	if err != nil {
		return n, store.NodeLiveRow{}, false
	}
	return n, live, true
}

// failGate undoes a node whose gate failed: RollbackAgent (in its own goroutine), then the step ends ROLLED_BACK and
// the rollout pauses.
func (p *pass) failGate(x *store.StepRow, key string, with map[string]string) {
	s := p.s
	if s.cfg.Edge {
		updated := *x
		updated.RequestID = store.NewID("req_")
		updated.RequestAt = p.now
		updated.Answer = ""
		updated.DownloadSHA = ""
		params := make(map[string]string, len(with)+1)
		for k, v := range with {
			params[k] = v
		}
		params["gate"] = key
		updated.Params = params
		if !p.save(&updated) {
			return
		}
		*x = updated
		if err := s.fl.SendRollbackAgent(p.ctx, x.NodeID, x.RequestID, x.RequestAt.Add(edgeRollbackTimeout)); err != nil {
			s.applyRollbackAnswer(p, x, key, with, nil, err)
		}
		return
	}
	s.inflight[x.NodeID] = true
	rolloutID, nodeID, runCtx := p.ro.ID, x.NodeID, s.runCtx
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		res, err := s.fl.RollbackAgent(runCtx, nodeID, s.cfg.RollbackWait)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.inflight, nodeID)
		s.onRollbackDone(rolloutID, nodeID, key, with, res, err)
	}()
}

// onRollbackDone ends the step of a gate failure once the agent answered (the lock is held).
func (s *Service) onRollbackDone(rolloutID, nodeID, gateKey string, with map[string]string, res *agentv1.CommandResult, err error) {
	ctx := s.runCtx
	p, x := s.stepPass(ctx, rolloutID, nodeID)
	if p == nil {
		return
	}
	defer s.settled(ctx, p)
	s.applyRollbackAnswer(p, x, gateKey, with, res, err)
}

// applyRollbackAnswer contains the shared outcome handling for the VPS reply goroutine and an edge tick's recorded reply.
func (s *Service) applyRollbackAnswer(p *pass, x *store.StepRow, gateKey string, with map[string]string, res *agentv1.CommandResult, err error) {
	params := map[string]string{}
	for k, v := range with {
		params[k] = v
	}
	switch {
	case err == nil && res.Ok:
		p.finishAndPause(x, store.StepRolledBack, gateKey, params, pauseGateFailed, gateKey)
	default: // the node could not be rolled back (no_previous, gone): it needs a look
		if err != nil {
			params["reason"] = errText(err)
		} else {
			params["reason"] = agentCode(res.Error)
		}
		params["gate"] = gateKey
		p.finishAndPause(x, store.StepFailed, errRollbackFailed, params, pauseGateFailed, gateKey)
	}
}

func rollbackParams(params map[string]string) (string, map[string]string) {
	gate := params["gate"]
	with := make(map[string]string, len(params))
	for k, v := range params {
		if k != "gate" {
			with[k] = v
		}
	}
	return gate, with
}

// settled runs after a command goroutine recorded its result (the lock is held): the rollout may be over, the
// updating set changed, and the worker has a next stage to look at.
func (s *Service) settled(ctx context.Context, p *pass) {
	s.finishIfDone(ctx, p.ro, p.steps)
	s.loadUpdating(ctx)
	s.kick()
}

// stepPass loads the active rollout and one of its steps if it is still the one the goroutine started with.
func (s *Service) stepPass(ctx context.Context, rolloutID, nodeID string) (*pass, *store.StepRow) {
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil || ro.ID != rolloutID {
		return nil, nil
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return nil, nil
	}
	p := &pass{s: s, ctx: ctx, ro: ro, steps: steps, now: s.now()}
	for i := range p.steps {
		if p.steps[i].NodeID == nodeID {
			return p, &p.steps[i]
		}
	}
	return nil, nil
}

// errText is the short message of an error from the fleet (a Connect error carries one).
func errText(err error) string {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return store.Clip(ce.Message(), 120)
	}
	return store.Clip(err.Error(), 120)
}

var codeRe = regexp.MustCompile(`^[a-z][a-z_]{0,31}`)

// agentCode is the error code at the start of a CommandResult.error ("no_previous", "failed: exec" -> "failed").
func agentCode(e string) string {
	if c := codeRe.FindString(e); c != "" {
		return c
	}
	return "failed"
}

// launch starts the next stage when every step of the earlier ones is decided.
func (p *pass) launch() {
	s := p.s
	stage := -1
	for _, x := range p.steps {
		if x.State == store.StepPending && (stage < 0 || x.Stage < stage) {
			stage = x.Stage
		}
	}
	if stage < 0 {
		return
	}
	for _, x := range p.steps {
		if x.Stage < stage && !x.Decided() {
			return
		}
	}
	if !s.bundleMatches(p.ro) { // the owner replaced the bundle under a running rollout
		for i := range p.steps {
			if p.steps[i].State == store.StepPending {
				p.pause(pauseBundleChanged, &p.steps[i], "bundle_changed")
				return
			}
		}
	}
	for i := range p.steps {
		x := &p.steps[i]
		if x.State != store.StepPending || x.Stage != stage {
			continue
		}
		n, live, ok := p.node(x)
		if !ok {
			continue
		}
		switch {
		case !live.Connected:
			p.finish(x, store.StepSkipped, errOffline, nil)
			continue
		case !slices.Contains(live.AgentCaps, s.updateCap()):
			p.finish(x, store.StepSkipped, errUnsupported, nil)
			continue
		case n.AgentBuilt >= p.ro.ToBuilt:
			p.finish(x, store.StepSkipped, errUpToDate, nil)
			continue
		}
		p.send(x, n)
	}
}

// send marks the step SENT (with the inbounds that are FAILED right now) and hands the command to its goroutine.
func (p *pass) send(x *store.StepRow, n store.NodeRow) {
	s := p.s
	if s.cfg.Edge {
		p.sendLink(x, n, p.preFailed(x))
		return
	}
	if slices.Contains(n.AgentCaps, agentcap.UpdateSources) {
		if s.preparing[x.NodeID] == p.ro.ID {
			return
		}
		s.preparing[x.NodeID] = p.ro.ID
		rolloutID, nodeID, manifest, runCtx := p.ro.ID, x.NodeID, p.ro.Manifest, s.runCtx
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			sources := s.sourcesForStep(runCtx, manifest, true)
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.preparing[nodeID] != rolloutID {
				return
			}
			delete(s.preparing, nodeID)
			prepared, step := s.stepPass(runCtx, rolloutID, nodeID)
			if prepared != nil {
				prepared.downloadWait = s.downloadTimeoutOrDefault(runCtx) // stepPass leaves it zero; sendPrepared needs the owner's setting
			}
			if prepared == nil || prepared.ro.Status != store.RolloutRunning || step.State != store.StepPending {
				return
			}
			currentNode, err := s.st.Node(runCtx, nodeID)
			if err != nil {
				return
			}
			if !slices.Contains(currentNode.AgentCaps, agentcap.UpdateSources) {
				sources = nil
			}
			prepared.sendPrepared(step, currentNode, sources)
		}()
		return
	}
	p.sendPrepared(x, n, nil)
}

func (p *pass) sendPrepared(x *store.StepRow, n store.NodeRow, sources []string) {
	s := p.s
	preFailed := p.preFailed(x)
	x.PreFailed = preFailed
	s.clearProgress(x.NodeID)
	x.State, x.SentAt, x.FromVersion, x.FromBuilt = store.StepSent, p.now, n.AgentVersion, n.AgentBuilt
	x.RequestID, x.RequestAt = store.NewID("req_"), p.now
	x.AnswerWait = p.configuredAnswerWait(n)
	x.ProgressPhase, x.ProgressRank, x.ProgressDownloaded, x.ProgressTotal, x.ProgressSpeed, x.ProgressUpdatedUnix, x.ProgressError, x.ProgressSource = "", -1, 0, 0, 0, 0, "", ""
	if !p.save(x) {
		return
	}
	delete(s.orphans, x.NodeID)
	s.inflight[x.NodeID] = true
	s.beginProgress(x.NodeID, x.RequestID, x.SentAt)
	s.setUpdatingAdd(x.NodeID) // before the agent re-executes: its dropped stream must not look like an outage
	rolloutID, nodeID, manifest, sig, runCtx := p.ro.ID, x.NodeID, p.ro.Manifest, p.ro.Signature, s.runCtx
	downloadTimeout := p.downloadTimeoutFor(n)
	answerWait := x.AnswerWait
	requestID := x.RequestID
	sources = slices.Clone(sources)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		res, err := s.fl.UpdateAgentWithRequestID(runCtx, nodeID, requestID, manifest, sig, answerWait, downloadTimeout,
			UpdateAgentOptions{Sources: sources})
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.inflight, nodeID)
		s.onUpdateAnswer(rolloutID, nodeID, res, err)
	}()
}

func (p *pass) preFailed(x *store.StepRow) []string {
	return p.s.preFailedOf(p.ctx, x.NodeID, p.now, x.PreFailed)
}

func (p *pass) sendLink(x *store.StepRow, n store.NodeRow, preFailed []string) {
	s := p.s
	token, digest, err := newDownloadToken()
	if err != nil {
		s.log.Warn("update: create link download token", "node", x.NodeID, "err", err)
		return
	}
	updated := *x
	updated.PreFailed = preFailed
	s.clearProgress(x.NodeID)
	updated.State, updated.SentAt, updated.FromVersion, updated.FromBuilt = store.StepSent, p.now, n.AgentVersion, n.AgentBuilt
	updated.RequestID, updated.RequestAt, updated.Answer, updated.DownloadSHA = store.NewID("req_"), p.now, "", digest
	updated.AnswerWait = p.configuredAnswerWait(n)
	updated.ProgressPhase, updated.ProgressRank, updated.ProgressDownloaded, updated.ProgressTotal, updated.ProgressSpeed, updated.ProgressUpdatedUnix, updated.ProgressError, updated.ProgressSource = "", -1, 0, 0, 0, 0, "", ""
	ok, err := s.st.MarkStepSent(p.ctx, &updated)
	if err != nil {
		s.log.Warn("update: mark link update sent", "node", x.NodeID, "err", err)
		return
	}
	if !ok {
		return // the rollout was cancelled or another tick already changed the pending row
	}
	*x = updated
	s.beginProgress(x.NodeID, x.RequestID, x.SentAt)
	s.setUpdatingAdd(x.NodeID)
	downloadTimeout := p.downloadTimeoutFor(n)
	answerWait := x.AnswerWait
	deadline := p.now.Add(answerWait + s.cfg.ReconnectWait)
	if err := s.fl.SendUpdateAgent(p.ctx, x.NodeID, x.RequestID, p.ro.Manifest, p.ro.Signature, token, deadline, downloadTimeout); err != nil {
		if !p.finish(x, store.StepSkipped, errOffline, nil) {
			return // a recorded answer or another tick won the step CAS
		}
	}
}

func (s *Service) setUpdatingAdd(nodeID string) {
	s.updMu.Lock()
	s.updating[nodeID] = true
	s.updMu.Unlock()
}

// onUpdateAnswer records what UpdateAgent returned (the lock is held). The reconnect and the gate are decided by the
// pass, not here.
func (s *Service) onUpdateAnswer(rolloutID, nodeID string, res *agentv1.CommandResult, err error) {
	ctx := s.runCtx
	p, x := s.stepPass(ctx, rolloutID, nodeID)
	if p == nil || x.State != store.StepSent {
		return
	}
	defer s.settled(ctx, p)
	s.applyUpdateAnswer(p, x, res, err)
}

// applyUpdateAnswer contains the shared outcome handling for the VPS reply goroutine and an edge tick's recorded reply.
func (s *Service) applyUpdateAnswer(p *pass, x *store.StepRow, res *agentv1.CommandResult, err error) {
	if res != nil && !s.cfg.Edge {
		p.recordDownloadSourceEvent(x, res)
	}
	switch {
	case err != nil:
		switch connect.CodeOf(err) {
		case connect.CodeFailedPrecondition: // nothing was sent: it went offline or cannot update
			key := errUnsupported
			var ce *connect.Error
			if errors.As(err, &ce) && strings.Contains(ce.Message(), "offline") {
				key = errOffline
			}
			p.finish(x, store.StepSkipped, key, nil)
		case connect.CodeDeadlineExceeded: // no answer in AnswerWait: the node may still have updated; look before judging
			n, nodeErr := s.st.Node(p.ctx, x.NodeID)
			if nodeErr != nil {
				return // the next pass can decide with a fresh node row
			}
			live, liveErr := s.fl.NodeLive(p.ctx, x.NodeID)
			if liveErr != nil {
				return // the next pass can decide with a fresh projection
			}
			if live.Connected && n.AgentBuilt >= p.ro.ToBuilt {
				return
			}
			p.finishAndPause(x, store.StepFailed, errNoAnswer, nil, pauseGateFailed, errNoAnswer)
		default: // the link dropped after the send, or shutdown: the pass decides from what it sees
			return
		}
	case !res.Ok:
		code := agentCode(res.Error)
		params := map[string]string{}
		if code == "download_failed" {
			if failed := safeSourcesFailed(res.GetParams()["sources_failed"]); failed != "" {
				params["sources_failed"] = failed
			}
		}
		if code == "failed" && res.Error != "" {
			params["detail"] = store.CleanClip(res.Error, 200)
		}
		p.finishAndPause(x, store.StepFailed, code, params, pauseStepFailed, code)
	case res.Params["noop"] == "1":
		p.finish(x, store.StepSkipped, errUpToDate, nil)
	default:
		x.AckedAt = p.now
		p.save(x)
	}
}

func (p *pass) recordDownloadSourceEvent(x *store.StepRow, result *agentv1.CommandResult) {
	used := safeSourcesUsed(result.GetParams()["sources_used"])
	if used == "" || used == "panel" {
		return
	}
	if err := p.s.st.InsertEvent(p.ctx, store.EventRow{
		Time: p.now, Severity: 1, Code: "update_download_source", Source: "panel", NodeID: x.NodeID,
		Params: map[string]string{"to_version": store.Clip(p.ro.ToVersion, 60), "sources_used": used},
	}); err != nil {
		p.s.log.Warn("update: download source event", "code", "update_download_source_event_failed", "node", x.NodeID, "err", err)
	}
}

// ---------------------------------------------------------------------------------------------------
// Start-up and manual rollback

// recover prepares a rollout found in the database after a restart: a step in SENT has nobody waiting for its
// answer, a step in GATING gets its window again.
func (s *Service) recover(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil {
		return
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return
	}
	now := s.now()
	for i := range steps {
		switch steps[i].State {
		case store.StepSent:
			s.orphans[steps[i].NodeID] = true
			s.beginProgress(steps[i].NodeID, steps[i].RequestID, steps[i].SentAt)
		case store.StepGating:
			steps[i].ReconnectedAt = now
			if err := s.st.SaveStep(ctx, &steps[i]); err != nil {
				s.log.Warn("update: restart gate window", "node", steps[i].NodeID, "err", err)
			}
		}
	}
	s.setUpdating(updatingSet(steps))
}

// rollbackNode asks one node to put its previous binary back and records it in a running rollout.
func (s *Service) rollbackNode(ctx context.Context, nodeID string) (nodeView, error) {
	n, err := s.st.Node(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.State != "active") {
		return nodeView{}, notFound("node")
	}
	if err != nil {
		return nodeView{}, s.internal("load node", err)
	}
	s.mu.Lock()
	if s.inflight[nodeID] {
		s.mu.Unlock()
		return nodeView{}, precondition("a command is already running on this node")
	}
	if s.osInflight[nodeID] {
		s.mu.Unlock()
		return nodeView{}, precondition("node_updating")
	}
	s.updMu.RLock()
	osBusy := s.osUpdating[nodeID]
	s.updMu.RUnlock()
	if osBusy { // an OS job is on this node: the agent does not restart under it
		s.mu.Unlock()
		return nodeView{}, precondition("node_updating")
	}
	s.inflight[nodeID] = true // the pass leaves the step of this node alone meanwhile
	s.mu.Unlock()
	if s.cfg.Edge {
		defer func() {
			s.mu.Lock()
			delete(s.inflight, nodeID)
			s.mu.Unlock()
		}()
		return s.rollbackNodeEdge(ctx, n)
	}

	res, err := s.fl.RollbackAgent(ctx, nodeID, s.cfg.RollbackWait)

	s.mu.Lock()
	delete(s.inflight, nodeID)
	defer s.mu.Unlock()
	if err != nil {
		return nodeView{}, err
	}
	if !res.Ok {
		return nodeView{}, precondition("agent refused: " + agentCode(res.Error))
	}
	s.audit(ctx, "update_rollback_node", map[string]string{"node_id": nodeID, "node": n.Name})
	if ro, err := s.st.ActiveRollout(ctx); err == nil {
		if steps, err := s.st.RolloutSteps(ctx, ro.ID); err == nil {
			p := &pass{s: s, ctx: ctx, ro: ro, steps: steps, now: s.now()}
			for i := range steps {
				if steps[i].NodeID == nodeID && (steps[i].State == store.StepSent || steps[i].State == store.StepGating || steps[i].State == store.StepPassed) {
					p.finishAndPause(&steps[i], store.StepRolledBack, errManual, nil, pauseOwner, errManual)
				}
			}
		}
	}
	s.loadUpdating(ctx)
	views, err := s.nodes(ctx, s.bundleFor(ctx), nil)
	if err != nil {
		return nodeView{}, s.internal("list nodes", err)
	}
	for _, v := range views {
		if v.row.ID == nodeID {
			return v, nil
		}
	}
	return nodeView{}, notFound("node")
}

// rollbackNodeEdge asks the node to put its previous binary back, like the VPS path: the answer is awaited here (the agent
// answers before it re-executes), so a refusal such as no_previous reaches the owner. A step of the active rollout is
// claimed first with the compare-and-set that the admin and jobs isolates share: an EdgeTick holding an older GATING
// step cannot send a second rollback frame, and the claim keeps the tick away. If this call dies before it settles the
// claim, advanceGate ends the step after edgeRollbackTimeout.
func (s *Service) rollbackNodeEdge(ctx context.Context, n store.NodeRow) (nodeView, error) {
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nodeView{}, s.internal("load active rollout before rollback", err)
	}
	var claim *store.StepRow
	var orig store.StepRow
	if err == nil {
		steps, loadErr := s.st.RolloutSteps(ctx, ro.ID)
		if loadErr != nil {
			return nodeView{}, s.internal("load active rollout steps before rollback", loadErr)
		}
		for i := range steps {
			x := &steps[i]
			if x.NodeID != n.ID {
				continue
			}
			if x.State == store.StepSent || (x.State == store.StepGating && (x.RequestID != "" || x.Answer != "")) {
				return nodeView{}, precondition("a command is already running on this node")
			}
			if x.State == store.StepPending || x.State == store.StepGating || x.State == store.StepPassed {
				orig = *x
				c := *x
				c.State = store.StepGating
				c.RequestID = store.NewID("req_")
				c.RequestAt = s.now()
				c.Answer = ""
				c.Params = map[string]string{"gate": errManual, "manual": "1"}
				if err := s.st.SaveStep(ctx, &c); err != nil {
					if errors.Is(err, store.ErrConflict) {
						return nodeView{}, precondition("the update step changed; retry the rollback")
					}
					return nodeView{}, s.internal("claim manual rollback", err)
				}
				claim = &c
				s.setUpdatingAdd(n.ID)
			}
			break
		}
	}
	res, err := s.fl.RollbackAgent(ctx, n.ID, s.cfg.RollbackWait)
	if claim != nil {
		// The request context may have run out waiting for the agent: settle the claim on a context of its own.
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err == nil && res.Ok {
			p := &pass{s: s, ctx: settleCtx, ro: ro, now: s.now()}
			p.finishAndPause(claim, store.StepRolledBack, errManual, nil, pauseOwner, errManual)
		} else {
			// Refused or unanswered: the step goes back to what it was, as on the VPS where nothing was recorded.
			claim.State, claim.RequestID, claim.RequestAt, claim.Answer = orig.State, orig.RequestID, orig.RequestAt, orig.Answer
			claim.Params, claim.ErrorKey = orig.Params, orig.ErrorKey
			if saveErr := s.st.SaveStep(settleCtx, claim); saveErr != nil {
				s.log.Warn("update: restore step after failed manual rollback", "node", n.ID, "err", saveErr)
			}
		}
		s.loadUpdating(settleCtx)
	}
	if err != nil {
		return nodeView{}, err
	}
	if !res.Ok {
		return nodeView{}, precondition("agent refused: " + agentCode(res.Error))
	}
	s.audit(ctx, "update_rollback_node", map[string]string{"node_id": n.ID, "node": n.Name})
	return s.rollbackNodeView(ctx, n.ID)
}

func (s *Service) rollbackNodeView(ctx context.Context, nodeID string) (nodeView, error) {
	views, err := s.nodes(ctx, s.bundleFor(ctx), nil)
	if err != nil {
		return nodeView{}, s.internal("list nodes", err)
	}
	for _, v := range views {
		if v.row.ID == nodeID {
			return v, nil
		}
	}
	return nodeView{}, notFound("node")
}
