package fleet

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const sessionStateVersion = 1

const prepareRetryDelay = 3 * time.Second

const (
	agentEventBurst          = 10
	agentEventRefillEvery    = time.Second
	reliableEventBurst       = 500
	reliableEventRefillEvery = 200 * time.Millisecond
)

// maxCertLife bounds the expiry an agent may report: the self-signed certificates the panel makes live 10 years.
const maxCertLife = 11 * 365 * 24 * time.Hour

// maxClockAhead is how far ahead of the panel's clock a moment a node reports as past (its boot, its build) may be.
const maxClockAhead = 24 * time.Hour

// subMirrorBatchBytes bounds the records of one SubMirrorRecords message (one larger record goes alone), and
// subMirrorEvery how often a session is answered: a node must not make the panel read that much with every frame.
const (
	subMirrorBatchBytes = 256 << 10
	subMirrorEvery      = time.Second
)

// SessionState is the compact connection protocol state. The live admin view is stored in node_live.
type SessionState struct {
	Version         uint8     `json:"v"`
	NodeID          string    `json:"n,omitempty"`
	LinkViaNodeID   string    `json:"lv,omitempty"`
	OwnerGeneration uint64    `json:"o,omitempty"`
	InstanceID      string    `json:"i,omitempty"`
	AgentCaps       []string  `json:"ac,omitempty"`
	LivenessNanos   int64     `json:"l,omitempty"`
	HelloDeadline   time.Time `json:"h,omitzero"`
	// LivenessDeadline keeps Go's monotonic reading on the VPS: a wall-clock step cannot close a live session.
	LivenessDeadline       time.Time                 `json:"d,omitzero"`
	AutoBandwidthDeadline  time.Time                 `json:"b,omitzero"`
	RetireAt               time.Time                 `json:"rt,omitzero"`
	NextAckTick            time.Time                 `json:"a,omitzero"`
	NextCertCheck          time.Time                 `json:"x,omitzero"`
	EventTokens            uint8                     `json:"evt,omitempty"`
	EventTokenAt           time.Time                 `json:"evta,omitzero"`
	ReliableEventTokens    uint16                    `json:"revt,omitempty"`
	ReliableEventTokenAt   time.Time                 `json:"revta,omitzero"`
	SubMirrorAt            time.Time                 `json:"sma,omitzero"` // the last SubMirrorSync that was taken
	DroppedEvents          uint64                    `json:"evd,omitempty"`
	DroppedEventLogAt      time.Time                 `json:"evdl,omitzero"`
	AckPending             uint64                    `json:"p,omitempty"`
	AckSent                uint64                    `json:"s,omitempty"`
	LastAck                time.Time                 `json:"k,omitzero"`
	LastReject             time.Time                 `json:"r,omitzero"`
	StatsBudgetLeftNanos   int64                     `json:"sbl,omitempty"`
	StatsBudgetAt          time.Time                 `json:"sba,omitzero"`
	FrameTokens            int                       `json:"ft,omitempty"` // the edge's frame budget (linkCall.frame);
	FrameAt                time.Time                 `json:"fta,omitzero"` // the VPS keeps its own in the session loop
	LastSeenAt             time.Time                 `json:"v_at,omitzero"`
	SentRevision           uint64                    `json:"q,omitempty"`
	SentStateHash          string                    `json:"sh,omitempty"`
	SentWithheld           []string                  `json:"wh,omitempty"`
	SentWithheldShare      []string                  `json:"whs,omitempty"`
	SentSettingsHash       string                    `json:"ss,omitempty"`
	SentSubHostMoveReceipt string                    `json:"smr,omitempty"`
	SentLogins             []string                  `json:"sl,omitempty"` // router sign-ins of the last DesiredState that wait for its ApplyResult
	OsStatusEnabled        bool                      `json:"os_status,omitempty"`
	DriftResent            bool                      `json:"dr,omitempty"`
	Drift                  bool                      `json:"dt,omitempty"`
	FullResendPending      bool                      `json:"fr,omitempty"`
	HelloAppliedRevision   uint64                    `json:"har,omitempty"`
	HelloAppliedStateHash  string                    `json:"hah,omitempty"`
	Preparing              bool                      `json:"prep,omitempty"`
	PrepareDirty           bool                      `json:"pd,omitempty"`
	PrepareRetryAt         time.Time                 `json:"pra,omitzero"`
	Poison                 *PoisonBatch              `json:"p_seq,omitempty"`
	PeerCertSerial         string                    `json:"cs,omitempty"`
	PeerCertNotAfter       time.Time                 `json:"ce,omitzero"`
	Pending                map[string]PendingRequest `json:"pr,omitempty"`
	L3                     l3MemoState               `json:"m,omitzero"`
	Failing                map[string]failingInbound `json:"fi,omitempty"` // inbounds the statistics reported as failed (inbound_failing.go)
	Disconnected           bool                      `json:"z,omitempty"`
	// Seal is a sealed session's keys (agentlink.SealKeys) and SealUp/SealDown the next frame number of the agent's and
	// the panel's direction. Only the edge keeps them here (Link opens and seals); the VPS keeps them in agentlink.Link.
	Seal     []byte `json:"sk,omitempty"`
	SealUp   uint64 `json:"su,omitempty"`
	SealDown uint64 `json:"sd,omitempty"`
}

// PoisonBatch identifies a stats batch refused by the store and when its first refusal happened.
type PoisonBatch struct {
	Instance       string    `json:"i"`
	Seq            uint64    `json:"s"`
	FirstFailureAt time.Time `json:"fa,omitzero"`
}

// PendingRequest is serialized request metadata. VPS channels remain in the adapter; edge delivery is a later round.
type PendingRequest struct {
	Kind     PendingRequestKind `json:"k,omitempty"`
	Deadline time.Time          `json:"d,omitzero"`
}

// PendingRequestKind identifies the agent result expected for a request.
type PendingRequestKind uint8

const (
	PendingCommand PendingRequestKind = iota + 1
	PendingDoctor
	PendingLog
	PendingAutoBandwidth
	PendingRetire
	PendingRecorded PendingRequestKind = 6
)

// EventKind identifies one input that the session core can process.
type EventKind uint8

const (
	EventOpen EventKind = iota + 1
	EventHello
	EventAgentFrame
	EventDesiredChanged
	EventDesiredPrepared
	EventAdminCommand
	EventLogStart
	EventLogCancel
	EventAlarm
	EventDisconnected
	EventOwnerSuperseded
)

// AdminRequest carries a request frame and its correlation metadata into the core.
type AdminRequest struct {
	RequestID string
	Deadline  time.Time
	Frame     *agentv1.ConnectResponse
	Record    bool // update/rollback command results are persisted instead of replied to the request adapter
}

// SessionEvent is a timestamped input to SessionCore.Step.
type SessionEvent struct {
	Kind     EventKind
	At       time.Time
	Frame    *agentv1.ConnectRequest
	Request  *AdminRequest
	Prepared *preparedDesiredState
	Err      error
}

// EffectKind identifies an adapter action requested by the session core.
type EffectKind uint8

const (
	EffectUsage EffectKind = iota + 1
	EffectReply
	EffectLogChunk
	EffectWarpAttention
	EffectPrepareDesired
	EffectConnectEvents
	EffectRecordAnswer
)

// SessionEffect asks the adapter to perform work requested by a core transition.
type SessionEffect struct {
	Kind         EffectKind
	RequestID    string
	Reply        *agentv1.ConnectRequest
	PreviousNode *store.NodeRow
	BootAt       time.Time
	At           time.Time
	LogChunk     *agentv1.LogChunk
	Users        []string
	WarpReason   string
	Instance     string // EffectConnectEvents: the agent process that said hello
	Result       *agentv1.CommandResult
}

// CloseClass identifies why a session should terminate.
type CloseClass uint8

const (
	CloseInvalidArgument CloseClass = iota + 1
	CloseFailedPrecondition
	CloseUnauthenticated
	CloseConflict
	CloseDeadline
	CloseInternal
	CloseCanceled
)

// SessionClose describes a protocol-level reason to end the connection.
type SessionClose struct {
	Class  CloseClass
	Reason string
}

// Transition contains the outputs produced by one session event.
type Transition struct {
	Frames    []*agentv1.ConnectResponse
	Effects   []SessionEffect
	NextAlarm *time.Time
	Close     *SessionClose
}

type preparedDesiredState struct {
	node    store.NodeRow
	desired *nodeState
	digest  *sentDigest
}

type coreTransition struct {
	Transition
	state *SessionState
}

// SessionCore processes one event at a time without owning goroutines, timers, channels, or transports.
type SessionCore struct{ f *Fleet }

// NewSessionCore creates a session transition engine backed by fleet services.
func NewSessionCore(f *Fleet) *SessionCore { return &SessionCore{f: f} }

// Step processes one event and writes the resulting protocol state back to the supplied session.
// On error the caller must end the session; state may already reflect work completed before the error.
func (c *SessionCore) Step(ctx context.Context, state *SessionState, event SessionEvent) (Transition, error) {
	if c == nil || c.f == nil {
		return Transition{}, errors.New("session core has no fleet")
	}
	if state == nil {
		return Transition{}, errors.New("session state is required")
	}
	if event.At.IsZero() {
		return Transition{}, errors.New("session event time is required")
	}
	if state.Version == 0 {
		state.Version = sessionStateVersion
	}
	tr := coreTransition{state: state}
	if tr.state.Disconnected {
		return tr.Transition, nil
	}
	// Retire revokes the certificate first: a due re-check must not swallow the frame that tells the agent to clean up.
	retire := event.Kind == EventAdminCommand && event.Request != nil && requestKind(event.Request.Frame) == PendingRetire
	if event.Kind != EventOpen && event.Kind != EventDisconnected && event.Kind != EventOwnerSuperseded && !retire && deadlineDue(tr.state.NextCertCheck, event.At) {
		cert := peerCert{serial: tr.state.PeerCertSerial, notAfter: tr.state.PeerCertNotAfter}
		if err := c.f.recheckCertAt(ctx, cert, event.At); err != nil {
			tr.Close = &SessionClose{Class: CloseUnauthenticated, Reason: err.Error()}
		} else {
			tr.state.NextCertCheck = advancePeriodic(tr.state.NextCertCheck, c.f.certCheck, event.At)
		}
		if tr.Close != nil {
			tr.NextAlarm = nextSessionAlarm(*tr.state, event.At)
			return tr.Transition, nil
		}
	}
	switch event.Kind {
	case EventOpen:
		if tr.state.HelloDeadline.IsZero() {
			tr.state.HelloDeadline = event.At.Add(helloTimeout)
		}
	case EventHello:
		if err := c.hello(ctx, &tr, event); err != nil {
			return tr.Transition, err
		}
	case EventAgentFrame:
		c.agentFrame(ctx, &tr, event)
	case EventDesiredChanged:
		c.requestDesiredPreparation(&tr)
	case EventDesiredPrepared:
		if err := c.desiredPrepared(ctx, &tr, event); err != nil {
			return tr.Transition, err
		}
	case EventAdminCommand:
		c.request(&tr, event.Request, event.At)
	case EventLogStart:
		c.request(&tr, event.Request, event.At)
	case EventLogCancel:
		id := ""
		if event.Request != nil {
			id = event.Request.RequestID
		}
		deletePending(tr.state, id)
		tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_LogCancel{LogCancel: &agentv1.LogCancel{RequestId: id}}})
	case EventAlarm:
		if err := c.alarm(ctx, &tr, event); err != nil {
			return tr.Transition, err
		}
	case EventDisconnected:
		if err := c.f.st.NodeDisconnected(ctx, tr.state.NodeID, tr.state.OwnerGeneration, tr.state.LastSeenAt, event.At); err != nil {
			return tr.Transition, err
		}
		tr.state.Disconnected = true
		tr.state.Pending = nil
		tr.state.AutoBandwidthDeadline = time.Time{}
		tr.state.RetireAt = time.Time{}
	case EventOwnerSuperseded:
		tr.Close = &SessionClose{Class: CloseConflict, Reason: "superseded by a newer stream"}
	default:
		return tr.Transition, fmt.Errorf("unknown session event kind %d", event.Kind)
	}
	tr.NextAlarm = nextSessionAlarm(*tr.state, event.At)
	return tr.Transition, nil
}

func (c *SessionCore) hello(ctx context.Context, tr *coreTransition, event SessionEvent) error {
	h := event.Frame.GetHello()
	if h == nil {
		tr.Close = &SessionClose{Class: CloseInvalidArgument, Reason: "the first message must be Hello"}
		return nil
	}
	if h.ApiVersion != APIVersion {
		tr.Close = &SessionClose{Class: CloseFailedPrecondition, Reason: fmt.Sprintf("unsupported api_version %d, this panel serves %d..%d", h.ApiVersion, APIVersion, APIVersion)}
		return nil
	}
	if h.InstanceId == "" || len(h.InstanceId) > 64 {
		tr.Close = &SessionClose{Class: CloseInvalidArgument, Reason: "instance_id is required (random per agent process, at most 64 bytes)"}
		return nil
	}
	if h.NodeId != "" && h.NodeId != tr.state.NodeID {
		c.f.log.Warn("hello names another node than the certificate", "code", "node_identity_mismatch", "cert_node", tr.state.NodeID)
	}
	info := helloInfo(h, c.f.cfg.Remote == nil, event.At)
	prev, acked, err := c.f.st.NodeHello(ctx, tr.state.NodeID, tr.state.OwnerGeneration, info, event.At)
	if errors.Is(err, store.ErrNodeRetired) {
		tr.Close = &SessionClose{Class: CloseFailedPrecondition, Reason: "node retired"}
		return nil
	}
	if err != nil {
		c.f.log.Error("hello", "code", "hello_failed", "node", tr.state.NodeID, "err", err)
		tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
		return nil
	}
	node, err := c.f.st.Node(ctx, tr.state.NodeID)
	if err != nil {
		tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
		return nil
	}
	tr.state.Version = sessionStateVersion
	tr.state.InstanceID = h.InstanceId
	tr.state.LinkViaNodeID = ""
	if bridgeNodeIDPattern.MatchString(h.LinkViaNodeId) && h.LinkViaNodeId != tr.state.NodeID {
		tr.state.LinkViaNodeID = h.LinkViaNodeId
	}
	tr.state.HelloDeadline = time.Time{}
	// The stats credit a node starts with: one minute plus the panel time since the node last reached the panel, so a
	// restart or an outage of the panel does not cost the node the batches it queued meanwhile (stats are committed
	// together with node.last_seen_at). A never-seen node gets the minute only. A bucket carried over from the previous
	// socket (the edge keeps it in the session's stored state) is kept when it holds more: reconnecting never adds credit.
	statsBucket := statsBudgetBucket{left: statsBudgetInitial, at: event.At}
	if !prev.LastSeenAt.IsZero() {
		statsBucket.at = prev.LastSeenAt
	}
	statsBucket = refillStatsBudget(statsBucket, event.At)
	if !tr.state.StatsBudgetAt.IsZero() {
		if carried := statsBudgetFromState(tr.state, event.At); carried.left > statsBucket.left {
			statsBucket = carried
		}
	}
	setStatsBudgetState(tr.state, statsBucket)
	tr.state.LivenessNanos = int64(time.Duration(node.LivenessTimeoutS) * c.f.unit)
	tr.state.LastSeenAt = event.At
	tr.state.LivenessDeadline = event.At.Add(time.Duration(tr.state.LivenessNanos))
	tr.state.NextCertCheck = event.At.Add(c.f.certCheck)
	tr.state.HelloAppliedRevision = h.AppliedRevision
	tr.state.HelloAppliedStateHash = h.AppliedStateHash
	tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectConnectEvents, PreviousNode: &prev, BootAt: info.BootAt, At: event.At, Instance: h.InstanceId})
	autoMeasure := prev.State == "pending" && node.BandwidthMbps == 0
	autoMeasure = autoMeasure && slices.Contains(info.Caps, agentcap.Bandwidth)
	tr.state.AgentCaps = slices.Clone(info.Caps)
	if !slices.Equal(prev.AgentCaps, info.Caps) {
		c.f.controlRelaysForNode(ctx, tr.state.NodeID)
	}
	settings, _, err := c.f.settingsFor(ctx, node, info.Caps)
	if err != nil {
		c.f.log.Error("hello", "code", "node_settings_failed", "node", tr.state.NodeID, "err", err)
		tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
		return nil
	}
	tr.state.OsStatusEnabled = settings.GetOsStatus()
	tr.state.SentSettingsHash = settingsSig(settings)
	tr.state.SentLogins = nil // a HelloAck is not acknowledged
	tr.state.SentSubHostMoveReceipt = subHostMoveReceipt(settings)
	if autoMeasure {
		tr.state.AutoBandwidthDeadline = event.At.Add(c.f.measureDelay)
	}
	tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_HelloAck{HelloAck: &agentv1.HelloAck{
		AckedSeq: acked, ServerTimeUnix: event.At.Unix(), Settings: settings, LinkSupported: c.f.cfg.LinkServed,
	}}})
	return nil
}

func requestKind(frame *agentv1.ConnectResponse) PendingRequestKind {
	if frame == nil {
		return 0
	}
	switch {
	case frame.GetRunDoctor() != nil:
		return PendingDoctor
	case frame.GetLogRequest() != nil:
		return PendingLog
	case frame.GetRestartInbound() != nil,
		frame.GetApplyFix() != nil,
		frame.GetUpdateAgent() != nil,
		frame.GetRollbackAgent() != nil,
		frame.GetMeasureBandwidth() != nil,
		frame.GetPrepareAwgKernel() != nil,
		frame.GetManageFirewall() != nil,
		frame.GetUpdateOs() != nil,
		frame.GetUdpCount() != nil,
		frame.GetUdpSend() != nil,
		frame.GetHttpMark() != nil,
		frame.GetTcpProbe() != nil,
		frame.GetCountryProbe() != nil,
		frame.GetNodeCheck() != nil,
		frame.GetPathTrace() != nil,
		frame.GetSpeedTest() != nil,
		frame.GetDebugCapture() != nil,
		frame.GetSetDecoy() != nil,
		frame.GetWarpReach() != nil,
		frame.GetSniScan() != nil:
		return PendingCommand
	case frame.GetRetire() != nil:
		return PendingRetire
	default:
		return 0
	}
}

func (c *SessionCore) request(tr *coreTransition, request *AdminRequest, at time.Time) {
	if request == nil || request.RequestID == "" {
		return
	}
	kind := requestKind(request.Frame)
	if kind == 0 || tr.state.InstanceID == "" {
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectReply, RequestID: request.RequestID})
		return
	}
	if request.Record && kind == PendingCommand && (request.Frame.GetUpdateAgent() != nil || request.Frame.GetRollbackAgent() != nil) {
		kind = PendingRecorded
	}
	deadline := request.Deadline
	if deadline.IsZero() {
		deadline = at
	}
	if kind != PendingRetire {
		if tr.state.Pending == nil {
			tr.state.Pending = map[string]PendingRequest{}
		}
		tr.state.Pending[request.RequestID] = PendingRequest{Kind: kind, Deadline: deadline}
	}
	tr.Frames = append(tr.Frames, request.Frame)
	if kind == PendingRetire {
		tr.state.RetireAt = at.Add(5 * time.Second)
		setStatsBudgetState(tr.state, statsBudgetBucket{left: retireStatsBudget, at: at})
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectReply, RequestID: request.RequestID})
	}
}

func deletePending(state *SessionState, id string) {
	delete(state.Pending, id)
	if len(state.Pending) == 0 {
		state.Pending = nil
	}
}

func (c *SessionCore) agentFrame(ctx context.Context, tr *coreTransition, event SessionEvent) {
	m := event.Frame
	if m == nil {
		return
	}
	tr.state.LastSeenAt = event.At
	if tr.state.LivenessNanos > 0 {
		tr.state.LivenessDeadline = event.At.Add(time.Duration(tr.state.LivenessNanos))
	}
	switch {
	case m.GetHello() != nil:
		tr.Close = &SessionClose{Class: CloseInvalidArgument, Reason: "unexpected Hello"}
	case m.GetStats() != nil:
		c.stats(ctx, tr, m.Seq, m.GetStats(), event.At)
	case m.GetEvent() != nil:
		c.agentEvent(ctx, tr, m.Seq, m.GetEvent(), event.At)
	case m.GetApplyResult() != nil:
		if err := c.applyResult(ctx, tr, m.GetApplyResult(), event.At); err != nil {
			c.f.log.Warn("apply result", "code", "apply_result_failed", "node", tr.state.NodeID, "err", err)
		}
	case m.GetCommandResult() != nil:
		r := m.GetCommandResult()
		pending, ok := tr.state.Pending[r.RequestId]
		if !ok {
			return
		}
		if pending.Kind == PendingAutoBandwidth {
			deletePending(tr.state, r.RequestId)
			c.f.storeAutoMeasureBandwidth(ctx, tr.state.NodeID, parseBandwidthResult(r))
			return
		}
		if pending.Kind == PendingRecorded {
			deletePending(tr.state, r.RequestId)
			tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectRecordAnswer, RequestID: r.RequestId, Result: r})
			return
		}
		if pending.Kind != PendingCommand {
			return
		}
		deletePending(tr.state, r.RequestId)
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectReply, RequestID: r.RequestId, Reply: event.Frame})
	case m.GetRenew() != nil:
		// Link-only agents and mTLS agents behind a subscription host can renew on their session. Its old serial
		// remains valid only during grace; then the recheck ends the session and the agent reconnects with its new cert.
		resp, err := c.f.renewNodeCert(ctx, tr.state.NodeID, tr.state.PeerCertSerial, m.GetRenew().CsrDer)
		var bad *badCSRError
		switch {
		case errors.As(err, &bad):
			tr.Close = &SessionClose{Class: CloseInvalidArgument, Reason: bad.Error()}
		case errors.Is(err, store.ErrRenewRefused):
			tr.Close = &SessionClose{Class: CloseFailedPrecondition, Reason: "certificate renewal refused"}
		case err != nil:
			tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
		default:
			tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_Renew{Renew: resp}})
		}
	case m.GetDebugReport() != nil:
		report := m.GetDebugReport()
		if c.f.recordDebugReport(ctx, tr.state.NodeID, report) {
			tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_DebugCaptureAck{
				DebugCaptureAck: &agentv1.DebugCaptureAck{CaptureId: report.GetRequestId(), ChunkSeq: report.GetChunkSeq()},
			}})
		}
	case m.GetLogChunk() != nil:
		chunk := m.GetLogChunk()
		pending, ok := tr.state.Pending[chunk.RequestId]
		if !ok || pending.Kind != PendingLog {
			return
		}
		if chunk.Eof {
			deletePending(tr.state, chunk.RequestId)
		}
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectLogChunk, RequestID: chunk.RequestId, LogChunk: chunk})
	case m.GetDoctorReport() != nil:
		r := m.GetDoctorReport()
		c.f.recordDoctorReport(ctx, tr.state.NodeID, r)
		if r.RequestId != "" {
			pending, ok := tr.state.Pending[r.RequestId]
			if !ok || pending.Kind != PendingDoctor {
				return
			}
			deletePending(tr.state, r.RequestId)
			tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectReply, RequestID: r.RequestId, Reply: event.Frame})
		}
	case m.GetOsStatus() != nil:
		if tr.state.OsStatusEnabled {
			c.f.recordOsStatus(ctx, tr.state.NodeID, m.GetOsStatus(), event.At)
		}
	case m.GetSubMirrorSync() != nil:
		c.subMirrorSync(ctx, tr, m.GetSubMirrorSync().HaveSeq, event.At)
	case m.GetUpdateProgress() != nil:
		if u := c.f.updates(); u != nil {
			if err := u.RecordProgress(ctx, tr.state.NodeID, m.GetUpdateProgress()); err != nil {
				c.f.log.Warn("record update progress", "code", "update_progress_store_failed", "node", tr.state.NodeID, "err", err)
			}
		}
	}
}

// subMirrorSync answers a mirror node with the records after the one it has; nothing new is no answer at all. An early
// question is ignored: the node asks again.
func (c *SessionCore) subMirrorSync(ctx context.Context, tr *coreTransition, have uint64, now time.Time) {
	if !store.CapabilityPresent(tr.state.AgentCaps, agentcap.SubMirror) || now.Sub(tr.state.SubMirrorAt) < subMirrorEvery {
		return
	}
	tr.state.SubMirrorAt = now
	batch, err := c.f.st.SubMirrorRecordsAfter(ctx, tr.state.NodeID, have, subMirrorBatchBytes)
	if err != nil {
		c.f.log.Warn("read mirror records", "code", "sub_mirror_read_failed", "node", tr.state.NodeID, "err", err)
		return
	}
	if !batch.Reset && batch.LastSeq == 0 {
		return
	}
	tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_SubMirrorRecords{
		SubMirrorRecords: &agentv1.SubMirrorRecords{AfterSeq: have, Records: batch.Records, LastSeq: batch.LastSeq,
			More: batch.More, Reset_: batch.Reset},
	}})
}

func (c *SessionCore) stats(ctx context.Context, tr *coreTransition, seq uint64, st *agentv1.StatsBatch, now time.Time) {
	hour, stale := bucketHour(time.Unix(st.IntervalEndUnix, 0), now)
	usedAt, _ := batchTime(time.Unix(st.IntervalEndUnix, 0), now)
	var budget statsBudgetLease
	if tr.state.RetireAt.IsZero() {
		budget = c.f.lockStatsBudget(tr.state, now)
	} else {
		budget = sessionStatsBudgetLease(tr.state, now)
	}
	defer budget.release()
	g := c.f.guardStatsForSession(st, tr.state.AgentCaps, budget.left)
	if g.rejected > 0 {
		c.rejectStats(ctx, tr.state, g, now)
	}
	trackFailing(tr.state, st.Health, now)
	projectionState := *tr.state
	projectionTooLarge := false
	in := store.FleetStatsIn{NodeID: tr.state.NodeID, Instance: tr.state.InstanceID, Session: tr.state.OwnerGeneration,
		Seq: seq, Now: now, UsedAt: usedAt, HourStart: hour, Traffic: g.traffic, Links: g.links, Networks: g.networks, PersonNetworks: g.personNetworks,
		NetworksDBSHA256: g.networksDBSHA256, Journal: g.journal, JournalSecrets: c.f.cfg.JournalSecrets, Span: g.creditedSpan,
		SessionsCut: len(st.Sessions) > maxStatsDeltas || g.rejected > 0}
	in.Live = func(refs map[string]store.FleetCredRef) store.FleetLive {
		live, _, tooLarge := buildFleetLive(projectionState, st, g.traffic, now, refs)
		projectionTooLarge = projectionTooLarge || tooLarge
		return live
	}
	for i, se := range st.Sessions {
		if i == maxStatsDeltas {
			break
		}
		var connectedAt time.Time
		if se.ConnectedAtUnix > 0 {
			connectedAt = time.Unix(se.ConnectedAtUnix, 0).UTC()
		}
		in.Sessions = append(in.Sessions, store.FleetSessionRef{CredID: se.CredId, InboundID: se.InboundId, ConnectedAt: connectedAt})
	}
	in.Certs = certStats(st, now)
	in.Keys = keyStats(st)
	in.Running = runningStats(st, now)
	in.Host = hostSample(st, stale)
	if st.ResolverCounters != nil && store.CapabilityPresent(tr.state.AgentCaps, agentcap.NodeResolverStandby) {
		in.Resolver = resolverCounts(st)
	}
	out, err := c.f.st.IngestStats(ctx, in)
	if projectionTooLarge {
		c.f.warnOversizedLiveProjection(projectionState.NodeID)
	}
	if err != nil {
		// Do not ack and do not go on: a later ack would cover this seq and lose the batch. The agent
		// reconnects and resends from HelloAck.acked_seq. Permanent failures cannot heal, and repeatedly
		// failing batches are eventually dropped so they cannot wedge this node's accounting.
		c.f.log.Error("ingest stats", "code", "stats_ingest_failed", "node", tr.state.NodeID, "err", err)
		if tr.state.Poison == nil || tr.state.Poison.Instance != tr.state.InstanceID || tr.state.Poison.Seq != seq {
			tr.state.Poison = &PoisonBatch{Instance: tr.state.InstanceID, Seq: seq, FirstFailureAt: now}
		} else if tr.state.Poison.FirstFailureAt.IsZero() {
			tr.state.Poison.FirstFailureAt = now
		}
		if !shouldDropStatsBatch(err, tr.state.Poison.FirstFailureAt, now) {
			tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
			return
		}
		if seq != 0 {
			if err := c.f.st.SkipSeq(ctx, tr.state.NodeID, tr.state.InstanceID, seq, now); err != nil {
				tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
				return
			}
			markCoreAck(tr, seq, now)
		}
		tr.state.Poison = nil
		c.f.log.Error("stats batch refused by the database and dropped", "code", "stats_batch_refused", "node", tr.state.NodeID, "seq", seq)
		c.f.event(ctx, 3, "stats_dropped", tr.state.NodeID, map[string]string{"reason": "database_refused", "seq": fmt.Sprint(seq)})
		return
	}
	tr.state.Poison = nil
	if !out.Duplicate {
		budget.spend(g.creditedSpan)
		c.l3Stats(ctx, tr.state, st, out.InboundIDs, now)
		c.resolverStats(ctx, tr.state, st, now)
		c.subMirrorStats(ctx, tr.state, st, now)
		c.routerGateStats(ctx, tr.state, st, now)
		c.f.recordBridgeReports(ctx, tr.state.NodeID, st.Bridges, now)
		c.f.recordSharedPorts(ctx, tr.state.NodeID, st.SharedPorts, now)
		c.f.recordSubHost(tr.state.NodeID, st.GetSubHost())
		if receipt := st.GetSubHostMoveReceipt(); seq != 0 && receipt != "" && receipt == tr.state.SentSubHostMoveReceipt {
			c.f.recordSubHostMoveReceipt(tr.state.NodeID, tr.state.OwnerGeneration, receipt)
		}
		if out.OffNode > 0 || out.Clamped > 0 {
			c.statsAdjusted(ctx, tr.state, out.OffNode, out.Clamped, now)
		}
		if out.Skipped > 0 {
			c.f.log.Warn("stats for unknown credentials or foreign inbounds dropped", "code", "stats_entries_dropped", "node", tr.state.NodeID, "count", out.Skipped)
		}
		if stale {
			c.f.event(ctx, 2, "stats_stale", tr.state.NodeID, map[string]string{"age_hours": fmt.Sprint(int(now.Sub(time.Unix(st.IntervalEndUnix, 0)).Hours()))})
		}
		if out.Returned {
			c.f.StateChanged() // it took a free place: the devices that lost it are parked before the nodes are told
		}
		if len(out.Healed) > 0 {
			c.relaysHealed(ctx, tr.state.NodeID)
		}
		if c.f.cfg.OnUsage != nil && len(out.Users) > 0 {
			tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectUsage, Users: slices.Clone(out.Users)})
		}
	}
	if seq != 0 {
		markCoreAck(tr, seq, now)
	}
}

type liveJSONView struct {
	IntervalEndUnix   int64             `json:"interval_end_unix"`
	MetricsAtUnix     int64             `json:"metrics_at_unix"`
	LinkViaNodeID     string            `json:"link_via_node_id,omitempty"`
	Metrics           *liveJSONMetrics  `json:"metrics,omitempty"`
	Health            []liveJSONHealth  `json:"health"`
	RunningInboundIDs []string          `json:"running_inbound_ids,omitempty"`
	Online            []liveJSONOnline  `json:"online"`
	UserDownBPS       map[string]uint64 `json:"user_down_bps"`
	UploadBPS         uint64            `json:"upload_bps"`
	// Inbounds that failed while they ran, or did not long ago (inbound_failing.go).
	Failing []store.InboundFailing `json:"failing,omitempty"`
}

type liveJSONMetrics struct {
	CPUPct         float64 `json:"cpu_pct"`
	SoftirqPct     float64 `json:"softirq_pct"`
	Load1          float64 `json:"load1"`
	RAMUsedBytes   uint64  `json:"ram_used_bytes"`
	RAMTotalBytes  uint64  `json:"ram_total_bytes"`
	DiskUsedBytes  uint64  `json:"disk_used_bytes"`
	DiskTotalBytes uint64  `json:"disk_total_bytes"`
	RxBPS          uint64  `json:"rx_bps"`
	TxBPS          uint64  `json:"tx_bps"`
	UptimeS        uint64  `json:"uptime_s"`
	// Present when the agent sends the resource fields (HostMetrics.agent); nil from older agents.
	Res *liveJSONResources `json:"res,omitempty"`
}

// liveJSONResources is what an agent with the resource fields adds to the live metrics.
type liveJSONResources struct {
	StealPct       float64 `json:"steal_pct"`
	IOWaitPct      float64 `json:"iowait_pct"`
	SwapUsed       uint64  `json:"swap_used"`
	SwapTotal      uint64  `json:"swap_total"`
	ConntrackCount uint64  `json:"ct_count"`
	ConntrackMax   uint64  `json:"ct_max"`
	TCPSockets     uint32  `json:"tcp"`
	UDPSockets     uint32  `json:"udp"`
	NICSpeedMbps   uint32  `json:"nic_mbps"`
	AgentCPUPct    float64 `json:"agent_cpu_pct"`
	AgentRSS       uint64  `json:"agent_rss"`
	AgentGoTotal   uint64  `json:"agent_go_total"`
	AgentGoHeap    uint64  `json:"agent_go_heap"`
	Goroutines     uint32  `json:"goroutines"`
	Threads        uint32  `json:"threads"`
	FDs            uint32  `json:"fds"`
	FDLimit        uint32  `json:"fd_limit"`
}

// liveResources clamps the agent's resource fields like the rest of the live metrics: a bogus agent cannot store a number a
// chart cannot hold. nil when the agent did not send them.
func liveResources(m *agentv1.HostMetrics) *liveJSONResources {
	a := m.GetAgent()
	if a == nil {
		return nil
	}
	pct := func(v float32) float64 { return clampLiveFloat(finiteLiveFloat(float64(v)), 0, 100) }
	const maxBytes = uint64(1 << 50)
	return &liveJSONResources{
		StealPct: pct(m.StealPct), IOWaitPct: pct(m.IowaitPct), SwapUsed: min(m.SwapUsedBytes, maxBytes), SwapTotal: min(m.SwapTotalBytes, maxBytes),
		ConntrackCount: min(m.ConntrackCount, 1<<40), ConntrackMax: min(m.ConntrackMax, 1<<40), TCPSockets: m.TcpSockets, UDPSockets: m.UdpSockets,
		NICSpeedMbps: min(m.NicSpeedMbps, 10_000_000), AgentCPUPct: pct(a.CpuPct), AgentRSS: min(a.RssBytes, maxBytes),
		AgentGoTotal: min(a.GoTotalBytes, maxBytes), AgentGoHeap: min(a.GoHeapBytes, maxBytes), Goroutines: a.Goroutines, Threads: a.Threads,
		FDs: a.OpenFds, FDLimit: a.FdLimit,
	}
}

type liveJSONHealth struct {
	InboundID string `json:"inbound_id"`
	RunState  string `json:"run_state"`
	Detail    string `json:"detail"`
}

type liveJSONOnline struct {
	UserID    string `json:"user_id"`
	DeviceID  string `json:"device_id"`
	Protocol  string `json:"protocol"`
	InboundID string `json:"inbound_id"`
	SinceUnix int64  `json:"since_unix"`
}

// buildFleetLive builds a new projection from an accepted stats batch. Every batch of the agent carries the host
// metrics, so nothing is carried over from the previous row (reading it would cost up to 1.5 MB per batch on D1).
func buildFleetLive(state SessionState, st *agentv1.StatsBatch, traffic []store.FleetTraffic,
	now time.Time, refs map[string]store.FleetCredRef) (store.FleetLive, int64, bool) {
	end := st.IntervalEndUnix
	// Clamp an implausibly future node timestamp to panel time so the live view cannot claim a far-future sample.
	if end > now.Add(maxFuture).Unix() {
		end = now.Unix()
	}
	const maxRate = uint64(1 << 50)
	view := liveJSONView{
		IntervalEndUnix:   end,
		LinkViaNodeID:     state.LinkViaNodeID,
		Health:            make([]liveJSONHealth, 0, min(len(st.Health), maxLiveHealth)),
		RunningInboundIDs: make([]string, 0, min(len(st.Health), maxLiveRunningInbounds)),
		Online:            make([]liveJSONOnline, 0, min(len(st.Sessions), 2000)),
		UserDownBPS:       make(map[string]uint64),
	}
	projection := store.FleetLive{Apply: true, Drift: state.Drift}
	if metrics := st.Host; metrics != nil {
		cpu := clampLiveFloat(float64(metrics.CpuPct), 0, 100)
		rxBPS, txBPS := min(metrics.NetRxBps, maxRate), min(metrics.NetTxBps, maxRate)
		view.MetricsAtUnix = now.Unix()
		view.Metrics = &liveJSONMetrics{
			CPUPct: cpu, SoftirqPct: finiteLiveFloat(float64(metrics.SoftirqPct)), Load1: finiteLiveFloat(float64(metrics.Load1)),
			RAMUsedBytes: metrics.RamUsedBytes, RAMTotalBytes: metrics.RamTotalBytes,
			DiskUsedBytes: metrics.DiskUsedBytes, DiskTotalBytes: metrics.DiskTotalBytes, RxBPS: rxBPS, TxBPS: txBPS, UptimeS: metrics.UptimeS,
			Res: liveResources(metrics),
		}
		projection.SampleAt, projection.RxBps, projection.TxBps = view.MetricsAtUnix, rxBPS, txBPS
		projection.CPUPct = int64(math.Round(cpu))
	}
	runningInboundIDs := make(map[string]struct{}, min(len(st.Health), maxLiveRunningInbounds))
	failingWhy := make(map[string]string, len(state.Failing))
	for _, h := range st.Health {
		if h == nil {
			continue
		}
		if f, ok := state.Failing[clip(h.InboundId, 64)]; ok && f.Up == 0 {
			failingWhy[clip(h.InboundId, 64)] = store.CleanClip(h.Detail, 256)
		}
		if (h.State == agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING || h.State == agentv1.InboundRunState_INBOUND_RUN_STATE_STARTING) &&
			h.InboundId != "" && len(view.RunningInboundIDs) < maxLiveRunningInbounds {
			id := clip(h.InboundId, 64)
			if _, exists := runningInboundIDs[id]; !exists {
				runningInboundIDs[id] = struct{}{}
				view.RunningInboundIDs = append(view.RunningInboundIDs, id)
			}
		}
		if len(view.Health) < maxLiveHealth {
			view.Health = append(view.Health, liveJSONHealth{InboundID: clip(h.InboundId, 64), RunState: runState(h.State), Detail: clip(h.Detail, 256)})
		}
	}
	users := make(map[string]int64)
	devices := make(map[string]int64) // device id -> its newest session: the same as users, one level down
	for i, se := range st.Sessions {
		if i == maxStatsDeltas {
			break
		}
		ref, ok := refs[se.CredId]
		if !ok {
			continue
		}
		since := time.Unix(se.ConnectedAtUnix, 0).UTC()
		if se.ConnectedAtUnix <= 0 || since.After(now) {
			since = now
		}
		sinceUnix := since.Unix()
		if previous, ok := users[ref.UserID]; !ok || sinceUnix > previous {
			users[ref.UserID] = sinceUnix
		}
		if previous, ok := devices[ref.DeviceID]; ref.DeviceID != "" && (!ok || sinceUnix > previous) {
			devices[ref.DeviceID] = sinceUnix
		}
		if len(view.Online) < 2000 {
			view.Online = append(view.Online, liveJSONOnline{UserID: ref.UserID, DeviceID: ref.DeviceID,
				Protocol: ref.Shown, InboundID: clip(se.InboundId, 64), SinceUnix: sinceUnix})
		}
	}
	secs := uint64(min(max(1, end-st.IntervalStartUnix), int64(maxBatchSpan/time.Second)))
	for _, d := range traffic {
		if ref, ok := refs[d.CredID]; ok {
			view.UserDownBPS[ref.UserID] = satAdd(view.UserDownBPS[ref.UserID], d.Down*8/secs)
			view.UploadBPS = satAdd(view.UploadBPS, d.Up*8/secs)
		}
	}
	for userID, rate := range view.UserDownBPS {
		view.UserDownBPS[userID] = min(rate, maxRate)
	}
	view.UserDownBPS = topRates(view.UserDownBPS, 2000)
	view.UploadBPS = min(view.UploadBPS, maxRate)
	for id, f := range state.Failing {
		view.Failing = append(view.Failing, store.InboundFailing{ID: id, Since: f.Since, Up: f.Up, Detail: failingWhy[id]})
	}
	slices.SortFunc(view.Failing, func(a, b store.InboundFailing) int { return cmp.Compare(a.ID, b.ID) })
	usersJSON, _ := json.Marshal(users)
	devicesJSON, _ := json.Marshal(devices)
	encoded, _ := json.Marshal(view)
	if len(usersJSON)+len(devicesJSON)+len(encoded) > maxFleetLiveJSONBytes {
		return store.FleetLive{}, end, true
	}
	projection.UsersJSON, projection.DevicesJSON, projection.LiveJSON = string(usersJSON), string(devicesJSON), string(encoded)
	return projection, end, false
}

const maxFleetLiveJSONBytes = 1_500_000

const (
	maxLiveRunningInbounds = 256
	maxLiveHealth          = 64
)

// maxNodeSentBytes is where the node_sent digest of a node is warned about: under D1's 2 MB per row, with the room a
// few more devices need. On the VPS edition the row has no such limit and the warning only says how big it has grown.
const maxNodeSentBytes = 1_500_000

func (f *Fleet) warnOversizedSent(nodeID string, size int) {
	if _, loaded := f.sentSizeWarnings.LoadOrStore(nodeID, struct{}{}); !loaded {
		f.log.Warn("node_sent digest of the node is close to the 2 MB row limit of Cloudflare D1: fewer devices or inbounds on it",
			"code", "sent_digest_near_limit", "node", nodeID, "bytes", size, "warn_at", maxNodeSentBytes)
	}
}

func (f *Fleet) warnOversizedLiveProjection(nodeID string) {
	if _, loaded := f.liveProjectionWarnings.LoadOrStore(nodeID, struct{}{}); !loaded {
		f.log.Warn("node live projection exceeds the row size limit; retaining the previous row", "code", "live_projection_too_large", "node", nodeID)
	}
}

// topRates keeps the n highest rates (ties by user id): a batch may carry up to maxStatsDeltas users, which would make
// the row larger than D1's 2 MB, and the admin view only ever shows the top consumers.
func topRates(rates map[string]uint64, n int) map[string]uint64 {
	if len(rates) <= n {
		return rates
	}
	ids := slices.Collect(maps.Keys(rates))
	slices.SortFunc(ids, func(a, b string) int {
		if c := cmp.Compare(rates[b], rates[a]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	top := make(map[string]uint64, n)
	for _, id := range ids[:n] {
		top[id] = rates[id]
	}
	return top
}

func finiteLiveFloat(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}

func clampLiveFloat(value, minValue, maxValue float64) float64 {
	return min(max(finiteLiveFloat(value), minValue), maxValue)
}

func (c *SessionCore) rejectStats(ctx context.Context, state *SessionState, g guardedStats, now time.Time) {
	if !state.LastReject.IsZero() && now.Sub(state.LastReject) < rejectEventEvery {
		return
	}
	state.LastReject = now
	c.f.log.Warn("stats batch failed the sanity check, traffic dropped", "code", "stats_sanity_rejected", "node", state.NodeID, "deltas", g.rejected, "reason", g.reason)
	if c.f.allowStatsRejectEvent(ctx, state.NodeID) {
		c.f.event(ctx, 3, "stats_rejected", state.NodeID, map[string]string{"reason": g.reason, "deltas": fmt.Sprint(g.rejected)})
	}
}

// statsAdjusted reports what the store left out of an accepted batch: traffic of users that do not belong on the node
// (dropped) and deltas above their credential's speed-limit ceiling (counted at the ceiling). Once a minute per node: a
// person who was just disabled is still known to the node, so an ordinary change never gets here.
func (c *SessionCore) statsAdjusted(ctx context.Context, state *SessionState, offNode, clamped int, now time.Time) {
	if !state.LastReject.IsZero() && now.Sub(state.LastReject) < rejectEventEvery {
		return
	}
	state.LastReject = now
	c.f.log.Warn("stats traffic outside the node's users dropped or capped at the speed limit", "code", "stats_credential_adjusted",
		"node", state.NodeID, "off_node", offNode, "capped", clamped)
	if offNode > 0 && c.f.allowStatsRejectEvent(ctx, state.NodeID) {
		c.f.event(ctx, 3, "stats_rejected", state.NodeID, map[string]string{"reason": "credential_not_on_node", "deltas": fmt.Sprint(offNode)})
	}
}

func markCoreAck(tr *coreTransition, seq uint64, now time.Time) {
	tr.state.AckPending = max(tr.state.AckPending, seq)
	last := tr.state.LastAck
	if now.Sub(last) >= ackEvery {
		flushCoreAck(tr, now)
	}
	if tr.state.AckPending > tr.state.AckSent && tr.state.NextAckTick.IsZero() {
		tr.state.NextAckTick = tr.state.LastAck.Add(ackEvery)
	}
}

func flushCoreAck(tr *coreTransition, now time.Time) {
	tr.state.NextAckTick = time.Time{}
	if tr.state.AckPending > tr.state.AckSent {
		tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_Ack{Ack: &agentv1.Ack{UpToSeq: tr.state.AckPending}}})
		tr.state.AckSent = tr.state.AckPending
		tr.state.LastAck = now
	}
}

// torrentEvidenceCode is a short snake_case code such as "tracker_connect".
func torrentEvidenceCode(s string) bool {
	if s == "" || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// torrentPortNumber is a port as decimal digits, 1 to 65535, without a sign or leading zero.
func torrentPortNumber(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0 && s == strconv.FormatUint(n, 10)
}

func allowAgentEvent(state *SessionState, now time.Time, seq uint64) bool {
	if seq == 0 {
		return allowEventBucket(&state.EventTokens, &state.EventTokenAt, agentEventBurst, agentEventRefillEvery, now)
	}
	return allowEventBucket(&state.ReliableEventTokens, &state.ReliableEventTokenAt, reliableEventBurst, reliableEventRefillEvery, now)
}

func allowEventBucket[T ~uint8 | ~uint16](tokens *T, tokenAt *time.Time, burst T, refillEvery time.Duration, now time.Time) bool {
	if tokenAt.IsZero() {
		*tokens = burst
		*tokenAt = now
	} else if now.After(*tokenAt) {
		refill := T(min(int64(burst), int64(now.Sub(*tokenAt)/refillEvery)))
		if refill > 0 {
			if *tokens > burst-refill {
				*tokens = burst
			} else {
				*tokens += refill
			}
			*tokenAt = tokenAt.Add(time.Duration(refill) * refillEvery)
			if *tokens == burst && tokenAt.Before(now) {
				*tokenAt = now
			}
		}
	}
	if *tokens == 0 {
		return false
	}
	*tokens--
	return true
}

func (c *SessionCore) dropAgentEvent(tr *coreTransition, seq uint64, now time.Time) {
	if !tr.state.DroppedEventLogAt.IsZero() && deadlineDue(tr.state.DroppedEventLogAt, now) {
		c.flushDroppedAgentEvents(tr.state)
	}
	if tr.state.DroppedEvents < math.MaxUint64 {
		tr.state.DroppedEvents++
	}
	if seq != 0 {
		markCoreAck(tr, seq, now)
	}
	if tr.state.DroppedEventLogAt.IsZero() {
		tr.state.DroppedEventLogAt = now.Add(time.Minute)
	}
}

func (c *SessionCore) flushDroppedAgentEvents(state *SessionState) {
	if state.DroppedEvents == 0 {
		state.DroppedEventLogAt = time.Time{}
		return
	}
	c.f.log.Warn("agent event entries dropped", "code", "agent_events_dropped", "node", state.NodeID, "count", state.DroppedEvents)
	state.DroppedEvents = 0
	state.DroppedEventLogAt = time.Time{}
}

func (c *SessionCore) nodeServesUser(ctx context.Context, nodeID, userID string) (bool, error) {
	return c.f.st.Access().HasUserCredentialOnNode(ctx, nodeID, userID)
}

func (c *SessionCore) agentEvent(ctx context.Context, tr *coreTransition, seq uint64, ev *agentv1.Event, now time.Time) {
	if seq != 0 && seq <= tr.state.AckPending {
		markCoreAck(tr, seq, now)
		return
	}
	if !allowAgentEvent(tr.state, now, seq) {
		c.dropAgentEvent(tr, seq, now)
		return
	}
	code := clipText(ev.Code, 64) // cleaned first: every comparison below is with the code that is stored
	if store.IsPanelEventCode(code) {
		c.dropAgentEvent(tr, seq, now)
		return
	}
	t := time.Unix(ev.TimeUnix, 0).UTC()
	if ev.TimeUnix <= 0 || t.After(now.Add(maxFuture)) || code == "update_committed" || osJobEventCode(code) {
		// update_committed and the events of an OS job: the panel compares them with when it sent the command, so a node clock
		// behind (or ahead, after the reboot) must not hide one
		t = now
	}
	sev := int(ev.Severity)
	if sev < 1 || sev > 3 {
		sev = 1
	}
	if code == "" {
		code = "agent_event"
	}
	row := store.EventRow{Time: t, Severity: sev, Code: code, InboundID: clipText(ev.InboundId, 64)}
	if row.Code == "torrent_attempt" {
		row.Params = map[string]string{}
		if userID := store.Clip(ev.Params["user_id"], 256); userID != "" {
			served, err := c.nodeServesUser(ctx, tr.state.NodeID, userID)
			if err != nil {
				c.f.log.Error("resolve event user", "code", "event_user_lookup_failed", "node", tr.state.NodeID, "err", err)
				c.dropAgentEvent(tr, seq, now)
				return
			}
			if !served {
				c.dropAgentEvent(tr, seq, now)
				return
			}
			row.Params["user_id"] = userID
			if user, err := c.f.st.Access().User(ctx, userID); err == nil && user.Name != "" {
				row.Params["user_name"] = store.Clip(user.Name, 256)
			}
		}
		for _, k := range []string{"protocol", "torrent_protocol"} {
			if v := ev.Params[k]; v != "" {
				row.Params[k] = clipText(v, 256)
			}
		}
		// What matched and the destination port, in the shape they have and nothing else: a value that could hold an
		// address (a dot, a colon, a letter in a port) is dropped, whatever the node put there.
		if v := ev.Params["evidence"]; torrentEvidenceCode(v) {
			row.Params["evidence"] = v
		}
		if v := ev.Params["dst_port"]; torrentPortNumber(v) {
			row.Params["dst_port"] = v
		}
	} else if len(ev.Params) > 0 {
		row.Params = map[string]string{}
		for k, v := range ev.Params {
			if len(row.Params) == maxEventParam {
				break
			}
			row.Params[clipText(k, 64)] = store.CleanClip(v, 256)
		}
	}
	dup, overLimit, err := c.f.st.IngestEventBounded(ctx, tr.state.NodeID, tr.state.InstanceID, seq, now, row)
	if err != nil {
		c.f.log.Error("ingest event", "code", "event_ingest_failed", "node", tr.state.NodeID, "err", err)
		tr.Close = &SessionClose{Class: CloseInternal, Reason: "internal error"}
		return
	}
	if overLimit {
		c.dropAgentEvent(tr, seq, now)
		return
	}
	if !dup && row.Code == "update_committed" {
		c.f.recordCommit(ctx, tr.state.NodeID, row)
	}
	if !dup {
		c.f.onAwgPrepareEvent(ctx, tr.state.NodeID, row)
		if row.Code == "os_update_done" || row.Code == "os_update_failed" || row.Code == "os_reboot_started" {
			c.f.osChanged(tr.state.NodeID)
		}
	}
	if seq != 0 {
		markCoreAck(tr, seq, now)
	}
	if code == eventWarpAttention {
		reason := store.Clip(ev.Params["reason"], 64)
		c.warpAttention(ctx, tr, reason, now)
	}
}

func (c *SessionCore) warpAttention(ctx context.Context, tr *coreTransition, reason string, now time.Time) {
	w := c.f.warpModule()
	if w == nil {
		return
	}
	if reason == warpReasonRefresh {
		if !tr.state.L3.WarpAsk.IsZero() && now.Sub(tr.state.L3.WarpAsk) < warpRefreshGap {
			return
		}
		tr.state.L3.WarpAsk = now
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectWarpAttention, WarpReason: reason})
		return
	}
	if err := w.NeedsAttention(ctx, tr.state.NodeID, reason); err != nil {
		c.f.log.Warn("record warp attention", "code", "warp_attention_failed", "node", tr.state.NodeID, "err", err)
		return
	}
	if reason == warpReasonLadder && (tr.state.L3.WarpCheck.IsZero() || now.Sub(tr.state.L3.WarpCheck) >= warpCheckGap) {
		tr.state.L3.WarpCheck = now
		tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectWarpAttention, WarpReason: reason})
	}
}

// applyResult records an ApplyResult and reacts: BASE_MISMATCH -> a full resend; a hash that differs from what was sent
// -> a state_drift event and one full resend (a second drift right after stays as an error event).
func (c *SessionCore) applyResult(ctx context.Context, tr *coreTransition, r *agentv1.ApplyResult, now time.Time) error {
	switch r.Status {
	case agentv1.ApplyStatus_APPLY_STATUS_BASE_MISMATCH:
		c.f.log.Info("agent reports base mismatch, resending full state", "node", tr.state.NodeID, "revision", r.Revision)
		tr.state.FullResendPending = true
		c.requestDesiredPreparation(tr)
		return nil
	case agentv1.ApplyStatus_APPLY_STATUS_REJECTED:
		c.f.event(ctx, 3, "apply_rejected", tr.state.NodeID, map[string]string{"revision": fmt.Sprint(r.Revision), "error": store.CleanClip(r.Error, 256)})
		return nil
	case agentv1.ApplyStatus_APPLY_STATUS_APPLIED, agentv1.ApplyStatus_APPLY_STATUS_PARTIAL:
	default:
		return nil
	}
	if tr.state.SentRevision != 0 && r.Revision == tr.state.SentRevision {
		c.confirmRouterLogins(ctx, tr.state, now)
	}
	var in []store.InboundApplied
	for _, ir := range r.Inbounds {
		ia := store.InboundApplied{ID: store.Clip(ir.InboundId, 64), State: runState(ir.State), Error: store.CleanClip(ir.Error, 512), SpecHash: store.Clip(ir.SpecHash, 128)}
		if ir.CertPinSha256 != "" {
			if pin, ok := protocols.NormalizePin(ir.CertPinSha256); ok {
				ia.CertPin = pin
			} else {
				c.f.log.Warn("node reported a malformed certificate pin, ignored", "code", "invalid_certificate_pin", "node", tr.state.NodeID, "inbound", ir.InboundId)
			}
		}
		if ir.CertNotAfterUnix > 0 && ir.CertNotAfterUnix <= now.Add(maxCertLife).Unix() { // the bound of certStats
			ia.CertNotAfter = time.Unix(ir.CertNotAfterUnix, 0).UTC()
		}
		in = append(in, ia)
	}
	in = append(in, withheldApplied(tr.state.SentWithheld, tr.state.SentWithheldShare)...)
	c.updateApplyDrift(ctx, tr, r)
	inboundStateChanged := relayInboundStateChanged(in,
		func() (bool, error) { return c.f.st.HasRelaysOnNode(ctx, tr.state.NodeID) },
		func() ([]store.FleetInboundRow, error) { return c.f.st.FleetInbounds(ctx, tr.state.NodeID, false) },
		func(code string, err error) {
			c.f.log.Warn("read apply state for relays", "code", code, "node", tr.state.NodeID, "err", err)
		})
	if err := c.f.st.NodeApplied(ctx, tr.state.NodeID, tr.state.OwnerGeneration, tr.state.Drift, r.Revision, r.StateHash, in, now); err != nil {
		c.f.log.Warn("record apply result", "code", "apply_result_failed", "node", tr.state.NodeID, "err", err)
	}
	status := "applied"
	if r.Status == agentv1.ApplyStatus_APPLY_STATUS_PARTIAL {
		status = "partial"
	}
	if err := c.f.st.RecordNodeApplyMeta(ctx, tr.state.NodeID, status, r.DurationMs, tr.state.Drift, now); err != nil {
		c.f.log.Warn("record apply time", "code", "apply_time_failed", "node", tr.state.NodeID, "err", err)
	}
	c.f.recordBridgeReports(ctx, tr.state.NodeID, r.Bridges, now)
	// A report of a revision the panel has since replaced speaks of forwards that may be gone or changed: it must not overwrite
	// what the newer state set (a forward left out, a leg moved and pending).
	current := tr.state.SentRevision == 0 || r.Revision == tr.state.SentRevision
	c.relaysApplied(ctx, tr.state.NodeID, r, current, len(in) > 0, inboundStateChanged, now)
	return nil
}

// relayInboundStateChanged checks for a relay before reading inbound rows and requests refresh when that read fails.
func relayInboundStateChanged(applied []store.InboundApplied, hasRelays func() (bool, error), readInbounds func() ([]store.FleetInboundRow, error), onError func(string, error)) bool {
	if len(applied) == 0 {
		return false
	}
	has, err := hasRelays()
	if err != nil {
		onError("read_relays_failed", err)
		return true
	}
	if !has {
		return false
	}
	previous, err := readInbounds()
	if err != nil {
		onError("read_inbound_states_failed", err)
		return true
	}
	return inboundRunStateChanged(previous, applied)
}

func (c *SessionCore) updateApplyDrift(ctx context.Context, tr *coreTransition, r *agentv1.ApplyResult) {
	if r.Status != agentv1.ApplyStatus_APPLY_STATUS_APPLIED || tr.state.SentRevision == 0 || r.Revision != tr.state.SentRevision {
		return
	}
	if r.StateHash == tr.state.SentStateHash {
		tr.state.DriftResent = false
		tr.state.Drift = false
		return
	}
	if !tr.state.DriftResent {
		tr.state.DriftResent = true
		tr.state.FullResendPending = true
		c.f.event(ctx, 2, "state_drift", tr.state.NodeID, map[string]string{"revision": fmt.Sprint(r.Revision)})
		c.requestDesiredPreparation(tr)
		return
	}
	tr.state.Drift = true
	c.f.event(ctx, 3, "state_drift", tr.state.NodeID, map[string]string{"revision": fmt.Sprint(r.Revision), "persists": "true"})
}

// helloInSync records a Hello whose applied state is exactly what the panel wants. Nothing is sent, so no ApplyResult will
// record the applied hash that the update gate compares with the desired one; without this, a node that drifted under an old
// agent build and runs a fixed one keeps the old build's hash and every update of it is rolled back. A failed write ends the
// session like a failed storeDesired, so the agent reconnects and the write is tried again.
func (c *SessionCore) helloInSync(ctx context.Context, nodeID string, state *SessionState) error {
	state.Drift, state.DriftResent = false, false
	if err := c.f.st.NodeInSync(ctx, nodeID, state.OwnerGeneration, state.HelloAppliedRevision, state.HelloAppliedStateHash); err != nil {
		return err
	}
	if err := c.f.st.RecordNodeApplyMeta(ctx, nodeID, "in_sync", 0, false, c.f.now()); err != nil {
		c.f.log.Warn("record in-sync time", "code", "in_sync_time_failed", "node", nodeID, "err", err)
	}
	return nil
}

// hostSample is the batch's HostMetrics for the hourly host rollup (nil: the agent sent none). Values are clamped like the
// live projection's: a bogus agent cannot write a number SQLite or a chart cannot hold.
func hostSample(st *agentv1.StatsBatch, stale bool) *store.HostSample {
	if stale {
		return nil
	}
	m := st.Host
	if m == nil {
		return nil
	}
	const maxRate = uint64(1 << 50)
	s := &store.HostSample{
		CPUPct: clampLiveFloat(float64(m.CpuPct), 0, 100), SoftirqPct: clampLiveFloat(finiteLiveFloat(float64(m.SoftirqPct)), 0, 100),
		Load1: max(finiteLiveFloat(float64(m.Load1)), 0), RAMUsed: m.RamUsedBytes, RAMTotal: m.RamTotalBytes,
		RxBps: min(m.NetRxBps, maxRate), TxBps: min(m.NetTxBps, maxRate), Sessions: min(len(st.Sessions), maxStatsDeltas),
	}
	if r := liveResources(m); r != nil {
		s.Ext = &store.HostSampleExt{StealPct: r.StealPct, IOWaitPct: r.IOWaitPct, SwapUsed: r.SwapUsed, ConntrackCount: r.ConntrackCount,
			ConntrackMax: r.ConntrackMax, TCPSockets: r.TCPSockets, NICSpeedMbps: r.NICSpeedMbps, AgentCPUPct: r.AgentCPUPct, AgentRSS: r.AgentRSS}
	}
	return s
}

func (c *SessionCore) requestDesiredPreparation(tr *coreTransition) {
	if tr.state.Preparing {
		tr.state.PrepareDirty = true
		return
	}
	tr.state.Preparing = true
	tr.state.PrepareDirty = false
	tr.state.PrepareRetryAt = time.Time{}
	tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectPrepareDesired})
}

func (c *SessionCore) desiredPrepared(ctx context.Context, tr *coreTransition, event SessionEvent) error {
	if !tr.state.Preparing {
		return nil
	}
	tr.state.Preparing = false
	if event.Err != nil {
		tr.state.PrepareRetryAt = event.At.Add(prepareRetryDelay)
		return nil
	}
	tr.state.PrepareRetryAt = time.Time{}
	if event.Prepared == nil {
		return errors.New("prepared desired state is required")
	}
	if event.Prepared.node.State != "retired" && event.Prepared.desired != nil && len(event.Prepared.desired.withheld) > 0 {
		d := event.Prepared.desired
		for _, held := range []struct {
			ids    []string
			reason string
		}{
			{slices.DeleteFunc(slices.Clone(d.withheld), func(id string) bool { return slices.Contains(d.withheldShare, id) }), withheldReason},
			{d.withheldShare, withheldShareReason},
		} {
			if len(held.ids) == 0 {
				continue
			}
			if err := c.f.st.FailWithheldInbounds(ctx, event.Prepared.node.ID, held.ids, held.reason, event.At); err != nil {
				c.f.log.Warn("mark withheld inbounds", "code", "withheld_inbounds_failed", "node", event.Prepared.node.ID, "err", err)
			}
		}
	}
	if err := c.applyPreparedDesired(ctx, tr, event.Prepared, event.At); err != nil {
		return err
	}
	if tr.state.PrepareDirty {
		tr.state.PrepareDirty = false
		c.requestDesiredPreparation(tr)
	}
	return nil
}

func (c *SessionCore) applyPreparedDesired(ctx context.Context, tr *coreTransition, prepared *preparedDesiredState, now time.Time) error {
	state := tr.state
	node, want := prepared.node, prepared.desired
	if node.State == "retired" {
		return nil
	}
	if want == nil {
		return errors.New("prepared desired state has no node state")
	}
	state.LivenessNanos = int64(time.Duration(node.LivenessTimeoutS) * c.f.unit)
	settings, waiting, err := c.f.settingsFor(ctx, node, node.AgentCaps)
	if err != nil {
		return err
	}
	state.OsStatusEnabled = settings.GetOsStatus()
	sig := settingsSig(settings)
	settingsSent := sig == state.SentSettingsHash && !unsentLogin(waiting, state.SentLogins)
	digest := prepared.digest
	if !state.FullResendPending && state.SentRevision == 0 {
		if state.HelloAppliedStateHash != "" && state.HelloAppliedStateHash == want.hash && state.HelloAppliedRevision > 0 {
			var raw []byte
			var err error
			digest, raw, err = marshalSentDigest(want, state.HelloAppliedRevision)
			if err != nil {
				return err
			}
			if err := c.storeDesired(ctx, node.ID, max(node.DesiredRevision, state.HelloAppliedRevision), want.hash, raw); err != nil {
				return err
			}
			state.SentRevision = digest.Revision
			state.SentStateHash = want.hash
			state.SentWithheld, state.SentWithheldShare = slices.Clone(want.withheld), slices.Clone(want.withheldShare)
			if err := c.helloInSync(ctx, node.ID, state); err != nil {
				return err
			}
			if settingsSent {
				return nil
			}
		} else if digest != nil && state.HelloAppliedRevision > 0 &&
			digest.Revision == state.HelloAppliedRevision && digest.Hash == state.HelloAppliedStateHash {
			state.SentRevision = digest.Revision
			state.SentStateHash = digest.Hash
			state.SentWithheld, state.SentWithheldShare = slices.Clone(want.withheld), slices.Clone(want.withheldShare)
		}
	}
	full := state.FullResendPending || state.SentRevision == 0 || digest == nil ||
		digest.Revision != state.SentRevision || digest.Hash != state.SentStateHash
	if !full && digest.Warp != "" && want.warp == nil {
		full = true
	}
	if !full && want.hash == digest.Hash && settingsSent {
		return nil
	}
	rev := max(node.DesiredRevision, state.SentRevision) + 1
	ds := &agentv1.DesiredState{Revision: rev, StateHash: want.hash, Settings: settings}
	if full {
		ds.Inbounds = fullInbounds(want)
		ds.Warp = warpProto(want.warp)
		ds.Relays = relaysProto(want.relays)
		ds.BridgeServe, ds.BridgeDials = bridgeServeProto(want.bridgeServe), bridgeDialsProto(want.bridgeDials)
	} else {
		ds.BaseRevision = state.SentRevision
		ds.Inbounds, ds.RemovedInboundIds = diffState(digest, want)
		if digest.Warp != warpHash(want.warp) {
			ds.Warp = warpProto(want.warp)
		}
		if digest.Relays != relaysHash(want.relays) {
			ds.Relays = relayProtoAlways(want.relays) // presence replaces the list; the empty wrapper clears it
		}
		if digest.Serve != serveHash(want.bridgeServe) {
			ds.BridgeServe = bridgeServeAlways(want.bridgeServe) // presence replaces the setting; the empty message stops the bridge
		}
		if digest.Dials != dialsHash(want.bridgeDials) {
			ds.BridgeDials = bridgeDialsAlways(want.bridgeDials) // the empty wrapper clears the list
		}
	}
	_, raw, err := marshalSentDigest(want, rev)
	if err != nil {
		return err
	}
	if err := c.storeDesired(ctx, node.ID, rev, want.hash, raw); err != nil {
		return err
	}
	tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_DesiredState{DesiredState: ds}})
	state.SentRevision = rev
	state.SentStateHash = want.hash
	state.SentWithheld, state.SentWithheldShare = slices.Clone(want.withheld), slices.Clone(want.withheldShare)
	state.SentSettingsHash = sig
	state.SentLogins = waiting
	state.SentSubHostMoveReceipt = subHostMoveReceipt(settings)
	if full {
		state.FullResendPending = false
	}
	return nil
}

// storeDesired records the desired revision and the digest of what was sent to the node (node_sent: one row per node, a
// fingerprint of every credential on every inbound). A device of its own for every app makes it grow with the devices, and
// D1 refuses a row of more than 2 MB: the size is checked against maxNodeSentBytes and warned about once per node.
func (c *SessionCore) storeDesired(ctx context.Context, nodeID string, rev uint64, hash string, raw []byte) error {
	if len(raw) > maxNodeSentBytes {
		c.f.warnOversizedSent(nodeID, len(raw))
	}
	return c.f.st.NodeDesired(ctx, nodeID, rev, hash, raw)
}

func (c *SessionCore) alarm(ctx context.Context, tr *coreTransition, event SessionEvent) error {
	now := event.At
	if deadlineDue(tr.state.HelloDeadline, now) {
		tr.Close = &SessionClose{Class: CloseDeadline, Reason: "no Hello"}
		return nil
	}
	if deadlineDue(tr.state.RetireAt, now) {
		tr.Close = &SessionClose{Class: CloseFailedPrecondition, Reason: "node retired"}
		return nil
	}
	if deadlineDue(tr.state.AutoBandwidthDeadline, now) {
		const requestID = "auto-bandwidth"
		tr.Frames = append(tr.Frames, &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_MeasureBandwidth{MeasureBandwidth: &agentv1.MeasureBandwidth{RequestId: requestID}}})
		if tr.state.Pending == nil {
			tr.state.Pending = map[string]PendingRequest{}
		}
		tr.state.Pending[requestID] = PendingRequest{Kind: PendingAutoBandwidth, Deadline: now.Add(c.f.measureWait)}
		tr.state.AutoBandwidthDeadline = time.Time{}
	}
	if deadlineDue(tr.state.NextAckTick, now) {
		flushCoreAck(tr, now)
	}
	if deadlineDue(tr.state.DroppedEventLogAt, now) {
		c.flushDroppedAgentEvents(tr.state)
	}
	pendingIDs := make([]string, 0, len(tr.state.Pending))
	for id := range tr.state.Pending {
		pendingIDs = append(pendingIDs, id)
	}
	slices.Sort(pendingIDs)
	for _, id := range pendingIDs {
		req := tr.state.Pending[id]
		if deadlineDue(req.Deadline, now) {
			if req.Kind == PendingAutoBandwidth {
				c.f.log.Info("first bandwidth measurement did not work", "node", tr.state.NodeID, "code", "timeout")
			}
			if req.Kind != PendingRecorded {
				tr.Effects = append(tr.Effects, SessionEffect{Kind: EffectReply, RequestID: id})
			}
			deletePending(tr.state, id)
		}
	}
	if deadlineDue(tr.state.LivenessDeadline, now) {
		tr.Close = &SessionClose{Class: CloseDeadline, Reason: fmt.Sprintf("no message from the agent for %d s", int(time.Duration(tr.state.LivenessNanos).Seconds()))}
	}
	if tr.Close == nil && !tr.state.Preparing && deadlineDue(tr.state.PrepareRetryAt, now) {
		c.requestDesiredPreparation(tr)
	}
	return nil
}

func deadlineDue(deadline, now time.Time) bool {
	return !deadline.IsZero() && !now.Before(deadline)
}

func advancePeriodic(deadline time.Time, period time.Duration, now time.Time) time.Time {
	if deadline.IsZero() || period <= 0 {
		return time.Time{}
	}
	if now.Before(deadline) {
		return deadline
	}
	missed := now.Sub(deadline)/period + 1
	return deadline.Add(missed * period)
}

func nextSessionAlarm(state SessionState, now time.Time) *time.Time {
	if state.Disconnected {
		return nil
	}
	var delay time.Duration
	var found bool
	add := func(deadline time.Time) {
		wait := deadline.Sub(now)
		if wait < 0 {
			wait = 0
		}
		if !found || wait < delay {
			delay, found = wait, true
		}
	}
	for _, deadline := range []time.Time{state.HelloDeadline, state.AutoBandwidthDeadline, state.RetireAt,
		state.NextAckTick, state.PrepareRetryAt, state.DroppedEventLogAt} {
		if !deadline.IsZero() {
			add(deadline)
		}
	}
	if !state.LivenessDeadline.IsZero() {
		add(state.LivenessDeadline)
	}
	for _, req := range state.Pending {
		if !req.Deadline.IsZero() {
			add(req.Deadline)
		}
	}
	if !found {
		return nil
	}
	t := now.Add(delay)
	return &t
}

// l3Stats stores the AWG and WARP health from a stats batch; the core writes its live view inline. A health
// write failure is logged but never fails the batch: health is a snapshot, and the next batch replaces it.
func (c *SessionCore) l3Stats(ctx context.Context, state *SessionState, st *agentv1.StatsBatch, inboundIDs []string, now time.Time) {
	nodeID := state.NodeID
	owned := make(map[string]struct{}, len(inboundIDs))
	for _, id := range inboundIDs {
		owned[id] = struct{}{}
	}
	for id := range state.L3.AWG {
		if _, ok := owned[id]; !ok {
			delete(state.L3.AWG, id)
		}
	}
	if len(state.L3.AWG) == 0 {
		state.L3.AWG = nil
	}
	for i, h := range st.Health {
		if i == maxLiveRunningInbounds {
			break
		}
		if h == nil {
			continue
		}
		if _, ok := owned[h.InboundId]; !ok {
			continue
		}
		if h.Awg == nil {
			continue
		}
		if state.L3.AWG == nil {
			state.L3.AWG = map[string]l3HealthMemo{}
		}
		awg := proto.Clone(h.Awg).(*agentv1.AwgHealth)
		awg.Backend = clipText(awg.Backend, 32)
		awg.BackendVersion = clipText(awg.BackendVersion, 128)
		m := state.L3.AWG[h.InboundId]
		if !m.due(l3ReportHash(awg), now, false) {
			continue
		}
		state.L3.AWG[h.InboundId] = m
		b, err := protojson.Marshal(awg)
		if err != nil {
			continue
		}
		if err := c.f.st.SetInboundAwgHealth(ctx, nodeID, h.InboundId, string(b), now); err != nil {
			c.f.log.Warn("store awg health", "code", "store_failed", "node", nodeID, "inbound", h.InboundId, "err", err)
		}
	}
	w := c.f.warpModule()
	if st.Warp == nil || w == nil {
		return
	}
	warp := proto.Clone(st.Warp).(*agentv1.WarpHealth)
	clipWarpHealth(warp)
	report, warpKey := l3ReportHash(warp), warpChangeKey(warp)
	warpMemo := state.L3.Warp
	if warpMemo.due(report, now, !state.L3.Warp.At.IsZero() && state.L3.WarpChangeKey != warpKey) {
		state.L3.Warp = warpMemo
		state.L3.WarpChangeKey = warpKey
		if err := w.StoreHealth(ctx, nodeID, warp); err != nil {
			c.f.log.Warn("store warp health", "code", "store_failed", "node", nodeID, "err", err)
		}
	}
	up := st.Warp.State == agentv1.WarpState_WARP_STATE_UP
	if up && !state.L3.WarpUp {
		// The tunnel is working again: whatever the node asked the owner to look at is over (the owner sees the badge
		// again, not a stale "needs attention").
		if a, err := c.f.st.WarpAccount(ctx, nodeID); err == nil && a.Attention != "" {
			if err := w.NeedsAttention(ctx, nodeID, ""); err != nil {
				c.f.log.Warn("clear warp attention", "code", "warp_attention_clear_failed", "node", nodeID, "err", err)
			}
		}
	}
	state.L3.WarpUp = up
}

func clipWarpHealth(h *agentv1.WarpHealth) {
	if h == nil {
		return
	}
	h.Backend = clipText(h.Backend, 32)
	h.Endpoint = clipText(h.Endpoint, 64)
	h.WarpFlag = clipText(h.WarpFlag, 16)
	h.Colo = clipText(h.Colo, 16)
	h.ExitCountry = clipText(h.ExitCountry, 16)
	h.LastError = store.CleanClip(h.LastError, 128)
	if h.ProbeCloudflare != nil {
		h.ProbeCloudflare.FailureCode = clipText(h.ProbeCloudflare.FailureCode, 64)
	}
	if h.ProbeOther != nil {
		h.ProbeOther.FailureCode = clipText(h.ProbeOther.FailureCode, 64)
	}
}

// keyStats builds the DNS tunnel keys to commit with this stats batch: the public half of the node's static key, which every device
// is given with its credential. Only a well-formed key is taken.
func keyStats(st *agentv1.StatsBatch) []store.FleetInboundKey {
	var keys []store.FleetInboundKey
	for i, h := range st.Health {
		if i == maxLiveRunningInbounds {
			break
		}
		if h == nil || h.ServerPublicKey == "" || !protocols.ValidDNSTunnelKey(h.ServerPublicKey) {
			continue
		}
		keys = append(keys, store.FleetInboundKey{InboundID: h.InboundId, Key: h.ServerPublicKey})
	}
	return keys
}

// certStats builds the inbound certificates to commit with this stats batch. An ACME certificate is issued after the
// ApplyResult was sent and renewed later, so the apply-time value alone stays empty. Only a well-formed pin is taken
// (it ends up in subscriptions of self-signed inbounds). An expiry beyond maxCertLife is not believed (the health
// check would never warn), so that value stays unchanged.
func certStats(st *agentv1.StatsBatch, now time.Time) []store.FleetInboundCert {
	var certs []store.FleetInboundCert
	for i, h := range st.Health {
		if i == maxLiveRunningInbounds {
			break
		}
		if h == nil {
			continue
		}
		if h.CertPinSha256 == "" || h.CertNotAfterUnix <= 0 || h.CertNotAfterUnix > now.Add(maxCertLife).Unix() {
			continue
		}
		pin, ok := protocols.NormalizePin(h.CertPinSha256)
		if !ok {
			continue
		}
		certs = append(certs, store.FleetInboundCert{InboundID: h.InboundId, Pin: pin, NotAfter: time.Unix(h.CertNotAfterUnix, 0).UTC()})
	}
	return certs
}
