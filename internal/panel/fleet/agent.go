package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/agentlink"
	"github.com/mistgate/mistgate/internal/panel/store"
	"google.golang.org/protobuf/proto"
)

const (
	helloTimeout  = 15 * time.Second
	ackEvery      = time.Second
	outQueue      = 256
	maxFuture     = 5 * time.Minute // agent timestamps further ahead are clamped to the receive time
	maxStatsAge   = 48 * time.Hour  // older batches are attributed to the receive hour
	maxEventParam = 16
	maxEngines    = 32 // engines listed in one Hello
)

type agentService struct{ f *Fleet }

type logSub struct {
	ch      chan *agentv1.LogChunk
	dropped atomic.Uint32
}

// session is the one live agent session of a node.
type session struct {
	f          *Fleet
	nodeID     string
	endpoint   string // signed-link authority; empty for mTLS
	tunneled   bool
	owner      uint64
	instanceID string
	ctx        context.Context
	cancel     context.CancelCauseFunc
	done       chan struct{} // closed when the Connect handler returns
	out        chan *agentv1.ConnectResponse
	alarmTimer *time.Timer

	coreMu    sync.Mutex
	core      *SessionCore
	coreState SessionState

	// Only request waiters need their own lock; core state is protected by coreMu.
	waitMu  sync.Mutex
	replies map[string]chan *agentv1.ConnectRequest
	logs    map[string]*logSub
}

func (s *session) stepCore(ctx context.Context, event SessionEvent) (Transition, error) {
	return s.step(ctx, event, 0)
}

// step runs one core step. The effect of kind inline (0 for none) is not dispatched: the caller runs it itself.
func (s *session) step(ctx context.Context, event SessionEvent, inline EffectKind) (Transition, error) {
	s.coreMu.Lock()
	var oldPoison *PoisonBatch
	if s.coreState.Poison != nil {
		poison := *s.coreState.Poison
		oldPoison = &poison
	}
	tr, err := s.core.Step(ctx, &s.coreState, event)
	if !samePoison(oldPoison, s.coreState.Poison) {
		s.persistPoison(s.coreState.Poison)
	}
	resetSessionAlarm(s.alarmTimer, tr.NextAlarm, event.At)
	if err != nil {
		s.coreMu.Unlock()
		s.endOnError(err)
		return Transition{}, err
	}
	if tr.Close != nil {
		s.coreMu.Unlock()
		s.cancel(sessionCloseError(tr.Close))
		return tr, nil
	}
	err = s.enqueueFrames(tr.Frames)
	s.coreMu.Unlock()
	effects := tr.Effects
	if inline != 0 {
		effects = slices.DeleteFunc(slices.Clone(effects), func(e SessionEffect) bool { return e.Kind == inline })
	}
	s.dispatchCoreEffects(ctx, effects)
	if err != nil {
		s.endOnError(err)
	}
	return tr, err
}

// stepDesired is the only place that creates EventDesiredChanged: it runs the first preparation round inline, and the
// core's follow-up rounds start in the background.
func (s *session) stepDesired(ctx context.Context) (Transition, error) {
	tr, err := s.step(ctx, SessionEvent{Kind: EventDesiredChanged, At: s.f.now()}, EffectPrepareDesired)
	if err != nil {
		return Transition{}, err
	}
	if !transitionHasEffect(tr, EffectPrepareDesired) || tr.Close != nil {
		return tr, nil
	}
	return s.runDesiredPreparation(ctx)
}

// runDesiredPreparation performs one read and hands the result (or the error) to the core. The resulting step starts
// another round in the background if the core still has a dirty preparation.
func (s *session) runDesiredPreparation(ctx context.Context) (Transition, error) {
	if !s.canApplyPrepared() {
		return Transition{}, nil
	}
	event := s.f.preparedEvent(ctx, s.nodeID)
	if !s.canApplyPrepared() {
		return Transition{}, nil
	}
	prepareErr := event.Err
	event.At = s.f.now()
	tr, err := s.stepCore(ctx, event)
	if prepareErr != nil && ctx.Err() == nil {
		s.f.log.Warn("prepare desired state", "code", "prepare_desired_state_failed", "node", s.nodeID, "err", prepareErr)
	}
	return tr, err
}

func (s *session) canApplyPrepared() bool {
	return s.ctx.Err() == nil && s.f.ownsSession(s.nodeID, s.owner)
}

func (s *session) startDesiredPreparation() {
	go func() {
		_, _ = s.runDesiredPreparation(s.ctx)
	}()
}

// endOnError ends the session on a step's error and logs the cause once, while the session was still live (a failed
// background preparation would otherwise end it as a bare "stream closed").
func (s *session) endOnError(err error) {
	if s.ctx.Err() == nil {
		s.f.log.Error("session step", "code", "session_step_failed", "node", s.nodeID, "err", err)
	}
	var ce *connect.Error
	switch {
	case errors.Is(err, errAgentQueueFull):
		err = connect.NewError(connect.CodeResourceExhausted, errors.New("agent does not keep up"))
	case !errors.As(err, &ce):
		err = connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	s.cancel(err)
}

func transitionHasEffect(tr Transition, kind EffectKind) bool {
	for _, effect := range tr.Effects {
		if effect.Kind == kind {
			return true
		}
	}
	return false
}

func samePoison(a, b *PoisonBatch) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// enqueueFrames queues one step's frames. The caller holds coreMu, so the agent receives frames in the order the core
// recorded them as sent (a delta never overtakes its base). Sent state is recorded before enqueue; queue overflow
// cancels the session and teardown discards that state.
func (s *session) enqueueFrames(frames []*agentv1.ConnectResponse) error {
	for _, frame := range frames {
		if !s.enqueue(frame) {
			return errAgentQueueFull
		}
	}
	return nil
}

// dispatchCoreEffects runs one step's effects after its frames are queued, outside coreMu.
func (s *session) dispatchCoreEffects(ctx context.Context, effects []SessionEffect) {
	for _, effect := range effects {
		s.dispatchCoreEffect(ctx, effect)
	}
}

func (s *session) dispatchCoreEffect(ctx context.Context, effect SessionEffect) {
	switch effect.Kind {
	case EffectReply:
		s.deliverReply(effect.RequestID, effect.Reply)
	case EffectLogChunk:
		s.deliverLog(effect.LogChunk)
	case EffectPrepareDesired:
		s.startDesiredPreparation()
	default:
		s.f.runSharedEffect(ctx, s.nodeID, effect)
	}
}

// runSharedEffect performs the effects that both adapters (the VPS session and the edge driver) run the same way:
// usage, WARP attention and the connect events. Replies, log chunks and desired-state preparation depend on the adapter.
func (f *Fleet) runSharedEffect(ctx context.Context, nodeID string, effect SessionEffect) {
	switch effect.Kind {
	case EffectUsage:
		if f.cfg.OnUsage != nil {
			f.cfg.OnUsage(ctx, effect.Users)
		}
	case EffectWarpAttention:
		if w := f.warpModule(); w != nil {
			f.dispatchWarpAttention(w, nodeID, effect.WarpReason)
		}
	case EffectConnectEvents:
		if effect.PreviousNode != nil {
			f.connectEvents(ctx, nodeID, *effect.PreviousNode, effect.Instance, effect.BootAt.UTC(), effect.At.UTC())
		}
	case EffectRecordAnswer:
		if u := f.updates(); u != nil {
			if err := u.RecordAnswer(ctx, nodeID, effect.RequestID, effect.Result); err != nil {
				f.log.Warn("record update answer", "code", "update_answer_store_failed", "node", nodeID, "err", err)
			}
		}
	}
}

// preparedEvent reads the node's desired state and wraps the result, or the error, as the core's EventDesiredPrepared.
// The caller sets At.
func (f *Fleet) preparedEvent(ctx context.Context, nodeID string) SessionEvent {
	prepared, err := f.prepareDesiredState(ctx, nodeID)
	return SessionEvent{Kind: EventDesiredPrepared, Prepared: prepared, Err: err}
}

func (s *session) persistPoison(poison *PoisonBatch) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.owners[s.nodeID].generation != s.owner {
		return
	}
	if poison == nil {
		delete(s.f.stuck, s.nodeID)
		return
	}
	s.f.stuck[s.nodeID] = stuckSeq{instance: poison.Instance, seq: poison.Seq, firstFailureAt: poison.FirstFailureAt}
}

func resetSessionAlarm(timer *time.Timer, next *time.Time, now time.Time) {
	timer.Stop()
	if next == nil {
		return
	}
	delay := next.Sub(now)
	if delay < 0 {
		delay = 0
	}
	timer.Reset(delay)
}

func (f *Fleet) poisonFor(nodeID string) *PoisonBatch {
	f.mu.Lock()
	defer f.mu.Unlock()
	poison, ok := f.stuck[nodeID]
	if !ok {
		return nil
	}
	return &PoisonBatch{Instance: poison.instance, Seq: poison.seq, FirstFailureAt: poison.firstFailureAt}
}

// enqueue queues a message for the stream goroutine. A full queue means the agent does not keep up: drop the stream
// (it reconnects and resyncs) rather than block the fleet.
func (s *session) enqueue(m *agentv1.ConnectResponse) bool {
	select {
	case s.out <- m:
		return true
	default:
		return false
	}
}

// claimOwner gives an authenticated transport the right to register after Hello and closes its predecessor.
func (f *Fleet) claimOwner(nodeID string, parent context.Context) (uint64, context.Context) {
	ctx, cancel := context.WithCancelCause(parent)
	f.mu.Lock()
	old := f.owners[nodeID]
	owner := old.generation + 1
	f.owners[nodeID] = sessionOwner{generation: owner, cancel: cancel}
	f.mu.Unlock()
	if old.cancel != nil {
		old.cancel(connect.NewError(connect.CodeAborted, errors.New("superseded by a newer stream")))
	}
	return owner, ctx
}

func (f *Fleet) ownsSession(nodeID string, owner uint64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owners[nodeID].generation == owner
}

// register makes s the node's stream if no newer authenticated transport has claimed ownership.
func (f *Fleet) register(s *session) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owners[s.nodeID].generation != s.owner {
		return false
	}
	f.sessions[s.nodeID] = s
	return true
}

// unregister removes s if it is still registered and reports whether it still owned the node.
func (f *Fleet) unregister(s *session) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions[s.nodeID] != s {
		return false
	}
	delete(f.sessions, s.nodeID)
	return f.owners[s.nodeID].generation == s.owner
}

func errOrCause(ctx context.Context) error {
	cause := context.Cause(ctx)
	var ce *connect.Error
	if errors.As(cause, &ce) {
		return ce
	}
	return connect.NewError(connect.CodeCanceled, errors.New("stream closed"))
}

// Connect is the long-lived stream of one node (agent.proto "ONE STREAM, ONE OWNER").
func (a agentService) Connect(ctx context.Context, stream *connect.BidiStream[agentv1.ConnectRequest, agentv1.ConnectResponse]) error {
	id, ok := nodeID(ctx)
	if !ok {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("no node certificate"))
	}
	pc, _ := peerCertFrom(ctx)
	owner, ownerCtx := a.f.claimOwner(id, ctx)
	return a.runSession(ownerCtx, id, pc, owner, connectSessionStream{ctx: ownerCtx, stream: stream})
}

func (a agentService) runSession(ctx context.Context, id string, pc peerCert, owner uint64, stream agentSessionStream) error {
	f := a.f
	ctx = stream.Context()
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	msgs := make(chan *agentv1.ConnectRequest, 16)
	rerr := make(chan error, 1)
	go func() {
		defer close(msgs)
		for {
			m, err := stream.Receive()
			if err != nil {
				rerr <- err
				return
			}
			select {
			case msgs <- m:
			case <-sctx.Done():
				return
			}
		}
	}()
	endErr := func() error {
		if sctx.Err() != nil {
			return errOrCause(sctx)
		}
		select {
		case err := <-rerr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		default:
			return errOrCause(sctx)
		}
	}

	core := NewSessionCore(f)
	state := SessionState{Version: sessionStateVersion, NodeID: id, OwnerGeneration: owner, Poison: f.poisonFor(id)}
	if pc.serial != "" {
		state.PeerCertSerial = pc.serial
	}
	if !pc.notAfter.IsZero() {
		state.PeerCertNotAfter = pc.notAfter
	}
	opened, err := core.Step(sctx, &state, SessionEvent{Kind: EventOpen, At: f.now()})
	if err != nil {
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	delay := time.Duration(0)
	if opened.NextAlarm != nil {
		delay = opened.NextAlarm.Sub(f.now())
	}
	if delay < 0 {
		delay = 0
	}
	alarmTimer := time.NewTimer(delay)
	defer alarmTimer.Stop()
	var first *agentv1.ConnectRequest
	select {
	case m, ok := <-msgs:
		if !ok {
			return endErr()
		}
		first = m
	case alarmAt := <-alarmTimer.C:
		now := f.now()
		if alarmAt.After(now) {
			now = alarmAt
		}
		tr, alarmErr := core.Step(sctx, &state, SessionEvent{Kind: EventAlarm, At: now})
		resetSessionAlarm(alarmTimer, tr.NextAlarm, now)
		if alarmErr == nil && tr.Close != nil {
			return sessionCloseError(tr.Close)
		}
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("no Hello"))
	case <-sctx.Done():
		return errOrCause(sctx)
	}

	if sctx.Err() != nil {
		return errOrCause(sctx)
	}
	if !f.ownsSession(id, owner) {
		return connect.NewError(connect.CodeAborted, errors.New("superseded by a newer stream"))
	}
	helloAt := f.now()
	f.own.heard(id, helloAt, f.keepaliveEvery()) // before the Step: a returning node's connectEvents asks about this gap
	tr, stepErr := core.Step(sctx, &state, SessionEvent{Kind: EventHello, At: helloAt, Frame: first})
	resetSessionAlarm(alarmTimer, tr.NextAlarm, helloAt)
	if tr.Close != nil && state.InstanceID == "" {
		return sessionCloseError(tr.Close)
	}
	if stepErr != nil && state.InstanceID == "" {
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	if state.InstanceID == "" {
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}

	s := &session{f: f, nodeID: id, owner: owner, ctx: sctx, cancel: cancel,
		endpoint: sessionAudience(ctx), tunneled: agentlink.TunnelHost(ctx) != "",
		done: make(chan struct{}), out: make(chan *agentv1.ConnectResponse, outQueue),
		instanceID: state.InstanceID,
		replies:    map[string]chan *agentv1.ConnectRequest{},
		logs:       map[string]*logSub{}, core: core, coreState: state, alarmTimer: alarmTimer}
	s.coreMu.Lock()
	if !f.register(s) {
		s.coreMu.Unlock()
		return connect.NewError(connect.CodeAborted, errors.New("superseded by a newer stream"))
	}
	helloErr := s.enqueueFrames(tr.Frames)
	s.coreMu.Unlock()
	defer func() {
		cancel(nil)
		if f.unregister(s) {
			// the end is written to the store (NodeDisconnected) before the waiters are released: bound it
			dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
			if _, err := s.stepCore(dctx, SessionEvent{Kind: EventDisconnected, At: f.now()}); err != nil {
				f.log.Warn("disconnect session core", "code", "session_disconnect_failed", "node", id, "err", err)
			}
			dcancel()
		}
		close(s.done)
	}()
	if helloErr != nil {
		f.log.Error("hello response", "code", "hello_response_failed", "node", id, "err", helloErr)
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	s.dispatchCoreEffects(sctx, tr.Effects)
	// Core-mediated admin frames wait until HelloAck is queued.
	tr, err = s.stepDesired(sctx)
	if err != nil {
		return errOrCause(sctx)
	}
	if tr.Close != nil {
		return sessionCloseError(tr.Close)
	}
	f.scheduleDecoySync(id)

	var frameBucket agentFrameBucket
	for {
		select {
		case <-sctx.Done():
			var ce *connect.Error
			if errors.As(context.Cause(sctx), &ce) && ce.Code() == connect.CodeAborted {
				_, _ = s.stepCore(sctx, SessionEvent{Kind: EventOwnerSuperseded, At: f.now()})
			}
			return errOrCause(sctx)
		case alarmAt := <-alarmTimer.C:
			now := f.now()
			if alarmAt.After(now) {
				now = alarmAt
			}
			tr, err := s.stepCore(sctx, SessionEvent{Kind: EventAlarm, At: now})
			if err != nil {
				return errOrCause(sctx)
			}
			if tr.Close != nil {
				return sessionCloseError(tr.Close)
			}
		case m := <-s.out:
			// Only this goroutine writes to the stream (after the handler returns nobody may).
			if err := stream.Send(m); err != nil {
				return err
			}
		case m, ok := <-msgs:
			if !ok {
				return endErr()
			}
			now := f.now()
			f.own.heard(id, now, f.keepaliveEvery())
			if !frameBucket.allow(now) {
				if m.Seq != 0 {
					// A reliable frame is never skipped: the ack of a later one would cover it and the batch would be lost.
					// The agent reconnects and replays from the last ack.
					f.log.Warn("agent reliable frames exceeded the per-session rate, session closed", "code", "agent_frames_rate_limited",
						"node", id, "seq", m.Seq)
					return connect.NewError(connect.CodeResourceExhausted, errors.New("agent exceeded the session frame rate"))
				}
				closeSession, report := frameBucket.drop(now)
				if report {
					f.log.Warn("agent frames exceeded the per-session rate and were dropped", "code", "agent_frames_rate_limited",
						"node", id, "dropped", frameBucket.totalDrops, "closing", closeSession)
				}
				if closeSession {
					return connect.NewError(connect.CodeResourceExhausted, errors.New("agent exceeded the session frame rate"))
				}
				continue
			}
			tr, err := s.stepCore(sctx, SessionEvent{Kind: EventAgentFrame, At: now, Frame: m})
			if err != nil {
				return errOrCause(sctx)
			}
			if tr.Close != nil {
				return sessionCloseError(tr.Close)
			}
			if s.endpoint == "" && m.GetCommandResult() != nil {
				f.deliverHostedUpdateResult(s, m)
			}
		}
	}
}

var errAgentQueueFull = errors.New("agent queue full")

func sessionCloseError(close *SessionClose) error {
	if close == nil {
		return nil
	}
	code := connect.CodeInternal
	switch close.Class {
	case CloseInvalidArgument:
		code = connect.CodeInvalidArgument
	case CloseFailedPrecondition:
		code = connect.CodeFailedPrecondition
	case CloseUnauthenticated:
		code = connect.CodeUnauthenticated
	case CloseConflict:
		code = connect.CodeAborted
	case CloseDeadline:
		code = connect.CodeDeadlineExceeded
	case CloseCanceled:
		code = connect.CodeCanceled
	case CloseInternal:
		code = connect.CodeInternal
	}
	return connect.NewError(code, errors.New(close.Reason))
}

// helloInfo takes what the node says about itself. Every string is bounded: they are stored and shown in the UI. vps: this
// panel serves the link fetch route (LINK FETCH), so a link-only agent that lists link-fetch/1 gets the network table and
// VPS updates over it, as if it listed nets/1 and update/1 (the ad block list comes that way too, by resolver-block/1). The agent does not list those itself: an older VPS panel would
// then send it updates it cannot fetch.
func helloInfo(h *agentv1.Hello, vps bool, now time.Time) store.HelloInfo {
	latest := now.Add(maxClockAhead).Unix()
	info := store.HelloInfo{AgentVersion: clipText(h.AgentVersion, 64), APIVersion: h.ApiVersion, Instance: h.InstanceId,
		Caps: capabilities(h), LastUpdateJSON: lastUpdateJSON(h.LastUpdate, latest)}
	if h.Built <= latest {
		info.Built = h.Built
	}
	if vps && slices.Contains(info.Caps, agentcap.LinkFetch) {
		info.Caps = linkFetchCaps(info.Caps)
	}
	if slices.Contains(info.Caps, agentcap.Nets) {
		info.NetworksDBSHA256 = validNetworksDigest(h.NetworksDbSha256)
	}
	if slices.Contains(info.Caps, agentcap.Decoy) {
		switch h.DecoyMode {
		case "builtin":
			if h.DecoySha256 == "" {
				info.DecoyMode = "builtin"
			}
		case "panel", "own":
			if len(h.DecoySha256) == 64 && strings.ToLower(h.DecoySha256) == h.DecoySha256 {
				if _, err := hex.DecodeString(h.DecoySha256); err == nil {
					info.DecoyMode, info.DecoyHash = h.DecoyMode, h.DecoySha256
				}
			}
		}
	}
	if ft := h.Facts; ft != nil {
		if ft.BootUnix > 0 && ft.BootUnix <= latest {
			info.BootAt = time.Unix(ft.BootUnix, 0).UTC()
		}
		info.Facts = store.NodeFactsRow{Hostname: clipText(ft.Hostname, 128), OS: clipText(ft.Os, 128), Kernel: clipText(ft.Kernel, 128), Arch: clipText(ft.Arch, 32),
			CPUCount: ft.CpuCount, RAMTotal: min(ft.RamTotalBytes, 1<<62), DiskTotal: min(ft.DiskTotalBytes, 1<<62), Virt: clipText(ft.Virt, 64), HasIPv6: ft.HasIpv6}
	}
	for i, e := range h.Engines {
		if i == maxEngines {
			break
		}
		info.Facts.Engines = append(info.Facts.Engines, store.EngineRow{Protocol: clipText(e.Protocol, 64), Version: clipText(e.Version, 64)})
	}
	return info
}

// linkFetchCaps adds what a link-fetch/1 agent can do on a VPS panel: nets/1, and update/1 when it can update itself over the
// link (update-link/1).
func linkFetchCaps(caps []string) []string {
	out := slices.Clone(caps)
	if !slices.Contains(out, agentcap.Nets) {
		out = append(out, agentcap.Nets)
	}
	if slices.Contains(out, agentcap.UpdateLink) && !slices.Contains(out, agentcap.Update) {
		out = append(out, agentcap.Update)
	}
	return out
}

// connectEvents records a blip (short gap) or a recovery (after node_down) when a node comes back.
func (f *Fleet) connectEvents(ctx context.Context, id string, prev store.NodeRow, instance string, boot, now time.Time) {
	if prev.State != "active" || f.updating(id) { // the re-exec of a self-update is neither a blip nor an outage
		return
	}
	last := latest(prev.LastSeenAt, prev.LastDisconnectedAt)
	if last.IsZero() {
		return
	}
	gap := now.Sub(last)
	params := map[string]string{"minutes": fmt.Sprint(int(gap.Minutes()))}
	// Boot time is derived by the agent from uptime and jitters by a second or two: only a real
	// difference means the host rebooted (same boot time = the hoster blipped).
	if !prev.BootAt.IsZero() && !boot.IsZero() {
		d := boot.Sub(prev.BootAt)
		params["rebooted"] = fmt.Sprint(d > time.Minute || d < -time.Minute)
	}
	lastCode, err := f.st.LastNodeEventCode(ctx, id, "node_down", "node_recovered")
	if err != nil { // read as "no node_down": the return is then told as a blip or a restart
		f.log.Warn("read the last down event of a node", "code", "node_event_read_failed", "node", id, "err", err)
	}
	if lastCode == "node_down" {
		f.event(ctx, 1, "node_recovered", id, params)
	} else if gap >= time.Minute && gap < blipWindow {
		if secs, hit, first := f.own.gapAt(prev.LastSeenAt, f.keepaliveEvery()); hit {
			// The panel heard nobody for a while: that is its own silence, not a blip of this node. One event per silence, none per node.
			if first {
				f.event(ctx, 1, "panel_link_gap", "", map[string]string{"seconds": fmt.Sprint(secs)})
			}
			return
		}
		f.event(ctx, 1, "node_blip", id, params)
		if h := f.hooks(); h != nil && params["rebooted"] != "true" {
			h.NodeReturned(ctx, id, last, now) // the history record of the blip
		}
	} else if prev.AgentInstanceID != "" && instance != prev.AgentInstanceID && now.Sub(prev.LastConnectedAt) < crashLoopWindow {
		// a new agent process soon after the last connect (too quick for a blip): Health counts these, a crash loop is a string of them
		f.event(ctx, 2, "agent_restarted", id, params)
	}
}

func bucketHour(end, now time.Time) (hour int64, stale bool) {
	t, stale := batchTime(end, now)
	h := t.Unix()
	return h - h%3600, stale
}

// batchTime is when a batch was made, as far as the node's clock can be believed: an end that is well ahead of the receive time
// or older than any queue holds comes from a wrong clock and is the receive time instead.
func batchTime(end, now time.Time) (at time.Time, stale bool) {
	switch {
	case end.After(now.Add(maxFuture)):
		return now, false
	case end.Before(now.Add(-maxStatsAge)):
		return now, true
	}
	return end, false
}

func clip(s string, n int) string { return store.Clip(s, n) }

// clipText is clip for text an admin reads as a name or a version (host facts, engines, update results): direction
// and invisible-space characters go first.
func clipText(s string, n int) string { return store.Clip(store.CleanDisplayText(s, n), n) }

func runState(s agentv1.InboundRunState) string {
	switch s {
	case agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING:
		return "active"
	case agentv1.InboundRunState_INBOUND_RUN_STATE_FAILED:
		return "failed"
	}
	return "pending"
}

// nodeSettings is what the agent of a stream with these capabilities is told. The AWG, torrent blocker, client IPv6, node resolver and own IPv6 address settings
// are sent only to agents that advertise the capability, keeping old-agent settings signatures unchanged.
// An empty resolver list stays empty: the node then uses the server's own resolver (some hosters allow only theirs);
// country defaults are a preset the owner picks, never a silent substitute.
func nodeSettings(n store.NodeRow, caps []string) *agentv1.NodeSettings {
	return nodeSettingsFor(n, caps, true)
}

func nodeSettingsFor(n store.NodeRow, caps []string, allowOSStatus bool) *agentv1.NodeSettings {
	s := &agentv1.NodeSettings{StatsIntervalS: defaultStatsIntervalS, KeepaliveIntervalS: defaultKeepaliveInterval,
		KeepaliveTimeoutS: defaultKeepaliveTimeout, DialTimeoutS: uint32(n.DialTimeoutS), DnsResolvers: slices.Clone(n.DNSResolvers),
		CountryCode: n.CountryCode}
	if slices.Contains(caps, agentcap.AWG) {
		s.AwgBackend = n.AwgBackend
	}
	if slices.Contains(caps, agentcap.TorrentGuard) {
		s.TorrentBlockerEnabled = n.TorrentBlockerEnabled
	}
	if slices.Contains(caps, agentcap.ClientIPv6) {
		s.ClientIpv6Disabled = !n.ClientIPv6
	}
	if slices.Contains(caps, agentcap.NodeResolver) {
		s.NodeResolverEnabled = n.NodeResolver
	}
	if slices.Contains(caps, agentcap.NodeResolverStandby) { // with the switch on too: it must be on disk before it goes off
		s.NodeResolverStandby = !n.ResolverGivenAt.IsZero()
	}
	if slices.Contains(caps, agentcap.IPv6Addr) {
		// "managed" says the list is the truth, an empty one too; a settings message without it (an older panel) leaves the
		// agent's addresses alone.
		s.Ipv6AddressesManaged = true
		s.Ipv6Addresses = ownedIPv6Addresses(n)
	}
	if allowOSStatus && slices.Contains(caps, agentcap.OSStatus) {
		s.OsStatus = true
	}
	return s
}

// ownedIPv6Addresses are the addresses the node's agent holds on its uplink (NodeSettings.ipv6_addresses). Nothing puts one
// there yet: the state machine of the address change fills the list from n.IPv6() (ipv6_json), so for now the list is
// always empty (an agent with the capability is told it manages an empty list, which removes only what it added itself).
// A variable so that the tests can stand in for that source.
var ownedIPv6Addresses = func(n store.NodeRow) []string { return nil }

func settingsSig(s *agentv1.NodeSettings) string {
	sig := fmt.Sprint(s.StatsIntervalS, s.KeepaliveIntervalS, s.KeepaliveTimeoutS, s.DialTimeoutS, s.DnsResolvers, s.CountryCode, s.AwgBackend)
	if s.TorrentBlockerEnabled {
		sig += "|torrentguard=enabled"
	}
	if s.ClientIpv6Disabled {
		sig += "|client-ipv6=off"
	}
	if s.NodeResolverEnabled { // off adds nothing: the signatures of every other node stay what they were
		sig += "|node-resolver=on"
	}
	if s.NodeResolverStandby { // only true adds: a node whose address was never given keeps its signature
		sig += "|node-resolver-standby=on"
	}
	if s.ResolverBlocklistSha256 != "" { // absent without a list, an agent that blocks and a resolver: other signatures stay
		sig += "|resolver-blocklist=" + s.ResolverBlocklistSha256
	}
	if s.Ipv6AddressesManaged { // absent for an agent without ipv6-addr/1: its signature stays what it was
		sig += "|ipv6-addr=" + strings.Join(s.Ipv6Addresses, ",")
	}
	if s.Networks != 0 {
		sig += fmt.Sprintf("|networks=%d", s.Networks)
	}
	if s.NetworksDbName != "" {
		sig += "|networks-db-name=" + s.NetworksDbName
	}
	if s.NetworksDbSha256 != "" {
		sig += "|networks-db-sha256=" + s.NetworksDbSha256
	}
	if s.GetOsStatus() {
		sig += "|os-status=1"
	}
	if s.PanelLinkUrl != "" { // absent unless a panel link address is set: other signatures stay as they were
		h := sha256.Sum256([]byte(s.PanelLinkUrl)) // the address holds a secret prefix; the signature stays in session state
		sig += "|panel-link=" + hex.EncodeToString(h[:])
	}
	if r := s.GetSubHost(); r != nil { // absent unless the node is a host; the role holds the secret bridge path: only its hash
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(r)
		h := sha256.Sum256(b)
		sig += "|sub-host=" + hex.EncodeToString(h[:])
	}
	if r := s.GetSubHostAccess(); r != nil {
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(r)
		h := sha256.Sum256(b)
		sig += "|sub-host-access=" + hex.EncodeToString(h[:])
	}
	if s.GetSubHostPending() {
		sig += "|sub-host-pending"
	}
	if len(s.SubMirrorKey) != 0 { // absent unless the node is a mirror: other signatures stay as they were
		sig += "|sub-mirror=" + hex.EncodeToString(s.SubMirrorKey)
	}
	if r := s.GetSubMirror(); r != nil { // the role holds the mirror's pass and the secret prefix: only its hash
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(r)
		h := sha256.Sum256(b)
		sig += "|sub-mirror-role=" + hex.EncodeToString(h[:])
	}
	if r := s.GetRouterGate(); r != nil { // the role holds the gate's secret path and names: only its hash
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(r)
		h := sha256.Sum256(b)
		sig += "|router-gate=" + hex.EncodeToString(h[:])
	}
	return sig
}

// reconcile computes the node's desired state and sends what the agent lacks. Revisions are per node,
// strictly increasing and persisted; every message that is sent gets a fresh one.
// A failed step or a close ends the session itself (endOnError, the step's cancel), so there is no result to return.
func (f *Fleet) reconcile(ctx context.Context, s *session) {
	_, _ = s.stepDesired(ctx)
}

// --- commands and logs ---

var (
	errNoAnswer = connect.NewError(connect.CodeDeadlineExceeded, errors.New("the node did not answer in time"))
	errLinkLost = connect.NewError(connect.CodeUnavailable, errors.New("the node link dropped"))
)

// ask sends one allowlisted request and waits for the agent's whole reply frame.
func (s *session) ask(ctx context.Context, id string, wait time.Duration, frame *agentv1.ConnectResponse) (*agentv1.ConnectRequest, error) {
	ch := make(chan *agentv1.ConnectRequest, 1)
	s.waitMu.Lock()
	s.replies[id] = ch
	s.waitMu.Unlock()
	defer func() {
		s.waitMu.Lock()
		delete(s.replies, id)
		s.waitMu.Unlock()
	}()
	requestAt := s.f.now()
	tr, err := s.stepCore(ctx, SessionEvent{Kind: EventAdminCommand, At: requestAt, Request: &AdminRequest{
		RequestID: id, Deadline: requestAt.Add(wait), Frame: frame,
	}})
	if err != nil {
		return nil, errLinkLost
	}
	if tr.Close != nil {
		return nil, sessionCloseError(tr.Close)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case r := <-ch:
		if r == nil {
			return nil, errNoAnswer
		}
		return r, nil
	case <-t.C:
		return nil, errNoAnswer
	case <-s.done:
		select { // an answer that arrived just before the stream ended (UpdateAgent: the agent re-executes) still counts
		case r := <-ch:
			if r == nil {
				return nil, errNoAnswer
			}
			return r, nil
		default:
		}
		return nil, errLinkLost
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *Fleet) ask(ctx context.Context, nodeID string, wait time.Duration, build func(reqID string) *agentv1.ConnectResponse) (*agentv1.ConnectRequest, error) {
	return f.askWithLive(ctx, nodeID, wait, build, nil)
}

func (f *Fleet) askWithLive(ctx context.Context, nodeID string, wait time.Duration, build func(reqID string) *agentv1.ConnectResponse, knownLive *store.NodeLiveRow) (*agentv1.ConnectRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := store.NewID("req_")
	var frame *agentv1.ConnectResponse
	if build != nil {
		frame = build(id)
	}
	return f.askFrame(ctx, nodeID, id, frame, wait, knownLive)
}

func (f *Fleet) askFrame(ctx context.Context, nodeID, id string, frame *agentv1.ConnectResponse, wait time.Duration, knownLive *store.NodeLiveRow) (*agentv1.ConnectRequest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if requestKind(frame) == 0 {
		return nil, errNoAnswer
	}
	if _, err := f.readyForRequest(ctx, nodeID, frame, knownLive); err != nil {
		return nil, err
	}
	deadline := f.now().Add(wait)
	if f.cfg.Remote != nil {
		reply, err := f.cfg.Remote.Ask(ctx, nodeID, id, frame, deadline)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if remoteTimedOut(err) {
				return nil, errNoAnswer
			}
			return nil, errLinkLost
		}
		if reply == nil {
			return nil, errNoAnswer
		}
		return reply, nil
	}
	s := f.session(nodeID)
	if s == nil {
		return nil, requestOfflineError(frame)
	}
	if s.tunneled && s.endpoint == "" && frame.GetUpdateAgent() != nil {
		return f.askHostedUpdate(ctx, s, id, wait, frame)
	}
	return s.ask(ctx, id, wait, frame)
}

func (f *Fleet) command(ctx context.Context, nodeID string, wait time.Duration, build func(reqID string) *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	return f.commandWithLive(ctx, nodeID, wait, build, nil)
}

func (f *Fleet) commandWithLive(ctx context.Context, nodeID string, wait time.Duration, build func(reqID string) *agentv1.ConnectResponse, live *store.NodeLiveRow) (*agentv1.CommandResult, error) {
	reply, err := f.askWithLive(ctx, nodeID, wait, build, live)
	if err != nil {
		return nil, err
	}
	if result := reply.GetCommandResult(); result != nil {
		return result, nil
	}
	return nil, errLinkLost
}

func (f *Fleet) commandWithRequestID(ctx context.Context, nodeID, requestID string, wait time.Duration, frame *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	reply, err := f.askFrame(ctx, nodeID, requestID, frame, wait, nil)
	if err != nil {
		return nil, err
	}
	if result := reply.GetCommandResult(); result != nil {
		return result, nil
	}
	return nil, errLinkLost
}

func requestOfflineError(frame *agentv1.ConnectResponse) error {
	if frame != nil && (frame.GetUpdateAgent() != nil || frame.GetRollbackAgent() != nil) {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("node is offline"))
	}
	return errNodeOffline
}

func requestCapability(frame *agentv1.ConnectResponse, linkOnly bool) (capability, message string) {
	updateCapability := agentcap.Update
	if linkOnly {
		updateCapability = agentcap.UpdateLink
	}
	switch {
	case frame == nil:
		return "", ""
	case frame.GetRunDoctor() != nil, frame.GetApplyFix() != nil:
		return agentcap.Doctor, "agent too old"
	case frame.GetUpdateAgent() != nil, frame.GetRollbackAgent() != nil:
		return updateCapability, "node cannot update itself"
	case frame.GetMeasureBandwidth() != nil:
		return agentcap.Bandwidth, "agent too old"
	case frame.GetPrepareAwgKernel() != nil:
		return agentcap.AWGPrepare, "agent too old"
	case frame.GetManageFirewall() != nil:
		return agentcap.Firewall, "agent too old"
	case frame.GetUpdateOs() != nil:
		return agentcap.OSUpdate, "agent too old"
	case frame.GetUdpCount() != nil, frame.GetUdpSend() != nil:
		return agentcap.UDPCheck, "agent too old"
	case frame.GetHttpMark() != nil, frame.GetTcpProbe() != nil:
		return agentcap.TCPCheck, "agent too old"
	case frame.GetPathTrace() != nil:
		return agentcap.Probe, "agent too old"
	case frame.GetSpeedTest() != nil:
		if frame.GetSpeedTest().GetSize() >= speedStepServeMeter {
			return agentcap.SpeedMeter, "agent too old"
		}
		if frame.GetSpeedTest().GetSize() >= speedStepServeChannel {
			return agentcap.SpeedChannel, "agent too old"
		}
		return agentcap.Speed, "agent too old"
	case frame.GetDebugCapture() != nil:
		for _, source := range frame.GetDebugCapture().GetSources() {
			if source == "kernel" {
				return agentcap.Debug2, "this node's agent is too old for the kernel source: update the node"
			}
		}
		return agentcap.Debug, "agent too old"
	case frame.GetCountryProbe() != nil:
		return agentcap.CountryProbe, "agent too old"
	case frame.GetNodeCheck() != nil:
		if frame.GetNodeCheck().GetCheck() == "site_reach" {
			return agentcap.SiteReach, "agent too old"
		}
		return agentcap.IPRegion, "agent too old"
	case frame.GetSetDecoy() != nil:
		return agentcap.Decoy, "agent too old"
	case frame.GetWarpReach() != nil:
		return agentcap.WarpReach, "agent too old"
	case frame.GetSniScan() != nil:
		return agentcap.SNIScan, "agent too old"
	default:
		return "", ""
	}
}

func (f *Fleet) readyForRequest(ctx context.Context, nodeID string, frame *agentv1.ConnectResponse, knownLive *store.NodeLiveRow) (store.NodeLiveRow, error) {
	var live store.NodeLiveRow
	if knownLive != nil {
		live = *knownLive
	} else {
		var err error
		live, err = f.liveRowsForNode(ctx, nodeID, false)
		if err != nil {
			return store.NodeLiveRow{}, internalErr(f.log.Error, "read node live projection", err)
		}
	}
	if !live.Connected {
		return live, requestOfflineError(frame)
	}
	if capability, message := requestCapability(frame, f.cfg.Remote != nil); capability != "" && !slices.Contains(live.AgentCaps, capability) {
		return live, connect.NewError(connect.CodeFailedPrecondition, errors.New(message))
	}
	if update := frame.GetUpdateAgent(); update != nil && len(update.Sources) > 0 && !slices.Contains(live.AgentCaps, agentcap.UpdateSources) {
		update.Sources = nil
	}
	if fix := frame.GetApplyFix(); fix != nil && fix.GetFixId() == "refresh_unit" && !slices.Contains(live.AgentCaps, agentcap.UnitRefresh) {
		return live, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
	}
	return live, nil
}

func remoteTimedOut(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeDeadlineExceeded
}

func (s *session) deliverReply(id string, reply *agentv1.ConnectRequest) {
	s.waitMu.Lock()
	ch := s.replies[id]
	s.waitMu.Unlock()
	if ch != nil {
		select {
		case ch <- reply:
		default:
		}
	}
}

func (s *session) deliverLog(c *agentv1.LogChunk) {
	s.waitMu.Lock()
	sub := s.logs[c.RequestId]
	s.waitMu.Unlock()
	if sub == nil {
		return
	}
	select {
	case sub.ch <- c:
	default:
		sub.dropped.Add(uint32(len(c.Lines)))
	}
}
