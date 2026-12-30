// Package update is the panel side of the node-agent updates: it reads the
// release bundle the owner signed and dropped into <data-dir>/dist, shows whether it is trusted, serves its files to
// the node agents (only through the agent mTLS endpoint, see fleet.Updates), runs owner-triggered node updates (with a
// health gate and automatic rollback) whose state lives in the database, and serves the admin
// UpdateService.
//
// The panel is a courier, not an authority: the agents verify the signature with the release key compiled into
// their own binary. Everything here that looks like a trust decision (TRUSTED) is for display and for refusing to
// start a pointless rollout.
//
// It imports neither the fleet nor the health module except for one data type: the fleet is reached through the Fleet
// interface below (implemented by *fleet.Fleet), health through Health, and cmd/mistgate wires all directions.
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/asndb"
	"github.com/mistgate/mistgate/internal/node/osupdate"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/release"
)

// Fleet is what the module needs from the fleet module (*fleet.Fleet implements it).
type Fleet interface {
	// Live reads the durable liveness projection for the fleet in one statement.
	Live(ctx context.Context) ([]store.NodeLiveRow, error)
	// NodeLive reads one node's durable liveness projection.
	NodeLive(ctx context.Context, nodeID string) (store.NodeLiveRow, error)
	// HasSession reports whether this panel process currently owns the node's agent stream.
	HasSession(nodeID string) bool
	// UpdateAgent sends a signed manifest and waits for the CommandResult (the download is part of it).
	// FAILED_PRECONDITION when the node is not connected or did not list "update/1": nothing was sent.
	UpdateAgentWithRequestID(ctx context.Context, nodeID, requestID string, manifest, signature []byte, wait, downloadTimeout time.Duration, options UpdateAgentOptions) (*agentv1.CommandResult, error)
	// RollbackAgent asks the node to put its previous binary back; same preconditions.
	RollbackAgent(ctx context.Context, nodeID string, wait time.Duration) (*agentv1.CommandResult, error)
	// SendUpdateAgent hands an edge update command to the live node link without waiting for its result.
	SendUpdateAgent(ctx context.Context, nodeID, requestID string, manifest, signature []byte, downloadToken string, deadline time.Time, downloadTimeout time.Duration) error
	// SendRollbackAgent hands an edge rollback command to the live node link without waiting for its result.
	SendRollbackAgent(ctx context.Context, nodeID, requestID string, deadline time.Time) error
	// UpdateOs sends one OS job and waits up to wait for the CommandResult (params.state: started, running, finished or
	// unsupported). FAILED_PRECONDITION when the node is offline or did not list "os-update/1": nothing was sent.
	UpdateOs(ctx context.Context, nodeID string, req OsJobRequest, wait time.Duration) (*agentv1.CommandResult, error)
	// CheckPortsForGate is the gate's second vantage point: the system port check of a node from another node (never the panel or
	// the target itself). code is "" for a finished run, else the check's own error code ("no_sender", "same_host", ...).
	CheckPortsForGate(ctx context.Context, nodeID string) (sender string, udp []store.PortCheck, tcp []store.TCPCheck, code string)
}

// UpdateAgentOptions carries optional fields for an agent that advertised the matching capability.
type UpdateAgentOptions struct {
	Sources []string
}

const bundleSendStallTimeout = 120 * time.Second

// bundleNodeSlotWait is how long a request waits when another file is live or a zombie cap blocks hand-over.
// A same-file resume otherwise takes over immediately.
const bundleNodeSlotWait = 5 * time.Second

// Health is what the rollout gate needs from the health module (*health.Service implements it); nil = no probe gate.
type Health interface {
	// RunChecksNow schedules an immediate synthetic round for the inbounds of a node (rate limited to one per 30 s).
	RunChecksNow(ctx context.Context, nodeID string) (scheduled, skipped int, retry time.Duration, err error)
	// NodeChecksSince counts probeable inbounds and rounds ended at or after since; read errors are returned to the gate.
	// timeoutsOnly: something failed and every failed round since was a timeout; failedFor: how long the failures have lasted.
	NodeChecksSince(ctx context.Context, nodeID string, since time.Time) (probeable, ok, failed int, timeoutsOnly bool, failedFor time.Duration, err error)
	// NodeChecksPending lists the probeable inbounds NodeChecksSince does not count as ok (no OK round ended at or after since).
	NodeChecksPending(ctx context.Context, nodeID string, since time.Time) ([]string, error)
	// NodeLastRounds returns the newest stored round of each probeable inbound of the node: what was failing before an update, and why.
	NodeLastRounds(ctx context.Context, nodeID string) ([]store.CheckSample, error)
}

// Timing of the module. The zero value is production; tests shorten what they need.
type Timing struct {
	Tick              time.Duration // worker period; default 5 s
	Rescan            time.Duration // bundle directory poll; default 60 s
	BundlePoll        time.Duration // GitHub agent bundle poll; default 10 min
	BundleSyncWait    time.Duration // RescanBundle waits this long for the GitHub check before it says the download goes on; default 10 s
	GitHubSourceCheck time.Duration // bound for the optional GitHub manifest check; default 10 s
	AnswerWait        time.Duration // UpdateAgent: the agent's CommandResult, download included; default 10 min
	ReconnectWait     time.Duration // after the answer: the node is back with the new build; default 3 min
	GateWait          time.Duration // after the reconnect: the gate passes or fails; default 5 min
	RollbackWait      time.Duration // RollbackAgent answer; default 60 s
	InboundGrace      time.Duration // an inbound FAILED that long (two evaluations) fails the gate at once; default 30 s
	Prune             time.Duration // retention sweep period; default 6 h
	OsAnswerWait      time.Duration // UpdateOs: the node's CommandResult; default 45 s
	OsResendAfter     time.Duration // an unanswered, unseen job id is sent again after this, then after twice this; default 90 s
	OsJobWait         time.Duration // a job that shows nothing for this long after it was sent fails the step; default 90 min (the unit lives 75 min, then 10 of waiting and 2 of settling)
	OsBackWait        time.Duration // after the reboot began: the node is back on a new boot; default 15 min
	OsGateWait        time.Duration // after it is back (or the job ended): the checks pass; default 8 min, the node's own settling takes up to 5
	OsRefreshGap      time.Duration // one refresh of the package lists per node in this time; default 30 min
}

func (t *Timing) defaults() {
	for p, d := range map[*time.Duration]time.Duration{
		&t.Tick: 5 * time.Second, &t.Rescan: time.Minute, &t.BundlePoll: 10 * time.Minute, &t.BundleSyncWait: 10 * time.Second,
		&t.GitHubSourceCheck: 10 * time.Second,
		&t.AnswerWait:        10 * time.Minute, &t.ReconnectWait: 3 * time.Minute,
		&t.GateWait: 5 * time.Minute, &t.RollbackWait: time.Minute, &t.InboundGrace: 30 * time.Second, &t.Prune: 6 * time.Hour,
		&t.OsAnswerWait: 45 * time.Second, &t.OsResendAfter: 90 * time.Second, &t.OsJobWait: 90 * time.Minute, &t.OsBackWait: 15 * time.Minute,
		&t.OsGateWait: 8 * time.Minute, &t.OsRefreshGap: 30 * time.Minute,
	} {
		if *p <= 0 {
			*p = d
		}
	}
}

// Retention of finished rollouts: the newest keepRollouts are always kept, older ones go after rolloutAge.
const (
	keepRollouts = 20
	rolloutAge   = 90 * 24 * time.Hour
)

// UpdateChannelSetting is the setting key that controls panel and node-bundle release discovery.
const UpdateChannelSetting = "update_channel"

// Config configures Service.
type Config struct {
	// DataDir holds dist/ (the bundle). Empty = no bundle directory at all (tests).
	DataDir string
	// Key is the release public key of this build (buildinfo.ReleasePublicKey); nil = an unsigned build: bundles are
	// shown but never TRUSTED and no rollout can start.
	Key ed25519.PublicKey
	// PanelVersion and PanelBuilt describe this panel's own build (buildinfo.Version, buildinfo.BuiltUnix()).
	PanelVersion string
	PanelBuilt   int64
	// InitialChannel is seeded only when update_channel is unset, as by the installer's systemd environment.
	InitialChannel string
	// PanelUpdater checks official GitHub releases and schedules a checked panel binary replacement when available.
	PanelUpdater PanelUpdater
	// NodeBundleSource polls the official GitHub release for a bundle signed by this installation's release key.
	// A trusted newer bundle is installed into dist and made available for owner-triggered node updates.
	NodeBundleSource NodeBundleSource
	// OSStatusReader enables the read-only panel-host snapshot on the VPS edition. Nil disables the reader (tests/edge).
	OSStatusReader *osupdate.Reader
	// Edge uses the panel's own signed release and link-only commands for node updates. RPC availability is edition policy.
	Edge bool
	// StepUp is auth.Service.RequireStepUp: every change calls it first. Required.
	StepUp func(context.Context) error
	// Actor returns the admin id for audit rows and for the rollout's created_by. Default: the signed-in admin.
	Actor func(context.Context) string
	Timing
	Log *slog.Logger
	Now func() time.Time // the clock (tests)
}

// Service is the updates module.
type Service struct {
	st   *store.Store
	fl   Fleet
	hl   Health
	cfg  Config
	log  *slog.Logger
	now  func() time.Time
	dist string

	sourceMu    sync.Mutex
	sourceCheck releaseSourceCheck

	bmu          sync.Mutex // guards the bundle state and the file hash cache
	scanMu       sync.Mutex // serializes scans and their follow-up table reloads
	bundle       *bundleState
	hashes       map[string]hashEntry
	serves       int                   // live downloads, guarded by bmu
	servingNodes map[string]*serveSlot // each node's live download, guarded by bmu
	zombies      map[string]int        // per node: handlers a resume replaced that have not returned yet, guarded by bmu
	zombieTotal  int                   // the same for the whole fleet, guarded by bmu
	nodeSlotWait time.Duration         // how long a request that cannot take the node's slot waits before it is refused
	dataFiles    map[string]dataFile   // SetDataFile, guarded by bmu
	sendTimeout  time.Duration

	networkTableMu       sync.Mutex
	networkTableSHA      string
	networkTable         atomic.Pointer[asndb.DB]
	networkTableRejected atomic.Pointer[string]
	parseNetworkTable    func(io.Reader) (*asndb.DB, error)
	networkChangedMu     sync.RWMutex
	networkBundleChanged func()

	releaseCacheUntil time.Time
	edgeBundle        *bundleState

	mu              sync.Mutex // serialises every change of a rollout: the worker pass and the admin calls
	panelInstalling bool       // an InstallPanelUpdate call is running (afterwards PanelUpdater.Status().Installing holds)
	bundleSyncing   bool
	bundleWaits     string    // why the last sync could not start (syncBlock...), "" when none waits
	bundleFails     int       // syncs that failed in a row
	bundleRetryAt   time.Time // when a failed sync is tried again before the next poll; zero = the poll does it
	runCtx          context.Context
	wg              sync.WaitGroup
	osInflight      map[string]bool      // node id -> an UpdateOs goroutine owns its step
	osMu            sync.Mutex           // guards osRefreshes
	bootHash        string               // this panel host's boot id as the agents hash it, "" when unknown
	inflight        map[string]bool      // node id -> a command goroutine owns its step (UpdateAgent or RollbackAgent)
	preparing       map[string]string    // node id -> rollout id while a source check runs before the step is SENT
	orphans         map[string]bool      // node id -> its step was SENT when this process started (nobody waits for the answer)
	failing         map[string]time.Time // node id -> since when a new FAILED inbound has been seen in the gate
	vantageMu       sync.Mutex           // guards vantage
	vantage         map[vantageKey]*vantageRun
	progressMu      sync.RWMutex
	progress        map[string]progressState // node id -> latest update progress
	progressActive  map[string]progressExpectation
	osStatusMonitor *osupdate.Monitor
	osRefreshes     map[string]osRefresh // node id -> its last refresh of the package lists, guarded by osMu
	hostname        string               // this panel's host name, "" when unknown

	updMu             sync.RWMutex
	updating          map[string]bool // node id -> has a SENT or GATING step (fleet.Updates.Updating)
	osUpdating        map[string]bool // node id -> has an OS step in flight (sent, rebooting, gating)
	updatingCheckedAt time.Time
	updRefreshMu      sync.Mutex

	wake chan struct{}
}

type progressState struct {
	RequestID   string
	Phase       string
	Downloaded  uint64
	Total       uint64
	Speed       uint64
	UpdatedUnix int64
	Source      string
}

// New builds the module and reads the bundle directory once. Call Run to start the worker, fleet.SetUpdates and
// health.AddConditionSource (Conditions) to connect it.
func New(st *store.Store, fl Fleet, hl Health, cfg Config) (*Service, error) {
	if cfg.StepUp == nil {
		return nil, errors.New("update: StepUp is required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.InitialChannel != "" {
		if _, ok := release.ParseChannel(cfg.InitialChannel); !ok {
			return nil, fmt.Errorf("update: invalid initial update channel %q", cfg.InitialChannel)
		}
		if _, err := st.SetSettingsIfAbsent(context.Background(), map[string]string{UpdateChannelSetting: cfg.InitialChannel}); err != nil {
			return nil, fmt.Errorf("update: seed initial update channel: %w", err)
		}
	}
	if cfg.Actor == nil {
		cfg.Actor = func(ctx context.Context) string {
			if a, ok := auth.AdminFrom(ctx); ok {
				return a.ID
			}
			return "unknown"
		}
	}
	// An interrupted bundle swap is finished before dist/ is first read. A directory that cannot be recovered must not
	// keep the panel down: the next sync tries again and reports the same error.
	if preparer, ok := cfg.NodeBundleSource.(interface{ Prepare() error }); ok {
		if err := preparer.Prepare(); err != nil {
			cfg.Log.Warn("update: prepare node bundle directory", "code", "node_bundle_prepare_failed", "err", err)
		}
	}
	cfg.Timing.defaults()
	s := &Service{st: st, fl: fl, hl: hl, cfg: cfg, log: cfg.Log, now: cfg.Now,
		hashes: map[string]hashEntry{}, runCtx: context.Background(),
		servingNodes: map[string]*serveSlot{}, zombies: map[string]int{}, nodeSlotWait: bundleNodeSlotWait, sendTimeout: bundleSendStallTimeout,
		parseNetworkTable: asndb.Parse,
		inflight:          map[string]bool{}, preparing: map[string]string{}, orphans: map[string]bool{}, failing: map[string]time.Time{}, vantage: map[vantageKey]*vantageRun{},
		updating: map[string]bool{}, osUpdating: map[string]bool{}, osInflight: map[string]bool{}, osRefreshes: map[string]osRefresh{}, progress: map[string]progressState{}, progressActive: map[string]progressExpectation{}, wake: make(chan struct{}, 1)}
	if shouldReadPanelHostStatus(cfg.Edge, osupdate.IsRoot(), cfg.OSStatusReader != nil) {
		s.osStatusMonitor = osupdate.NewMonitor(cfg.OSStatusReader)
	}
	if cfg.DataDir != "" { // without one there is no bundle (and no relative "dist" in whatever the working directory is)
		s.dist = filepath.Join(cfg.DataDir, "dist")
	}
	s.hostname, _ = os.Hostname()
	if !cfg.Edge { // no root is needed to read it
		if b, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil && len(bytes.TrimSpace(b)) > 0 {
			s.bootHash = osupdate.BootIDHash(string(b))
		}
	}
	s.rescan()
	s.loadUpdating(context.Background())
	s.loadOsUpdating(context.Background())
	return s, nil
}

func (s *Service) updateChannel(ctx context.Context) (release.Channel, error) {
	value, err := s.st.Setting(ctx, UpdateChannelSetting)
	if errors.Is(err, store.ErrNotFound) {
		return release.ChannelStable, nil
	}
	if err != nil {
		return "", err
	}
	channel, ok := release.ParseChannel(value)
	if !ok {
		return "", fmt.Errorf("stored update channel %q is invalid", value)
	}
	return channel, nil
}

// Handler is the admin UpdateService (see fleet.NodeHandler for how it is mounted behind the session).
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return adminv1connect.NewUpdateServiceHandler(rpc{s}, append([]connect.HandlerOption{connect.WithReadMaxBytes(64 << 10)}, opts...)...)
}

// Run drives the worker, the bundle poll and the retention sweep until ctx ends, then waits for the command
// goroutines it started.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.runCtx = ctx
	s.mu.Unlock()
	s.recover(ctx)
	s.recoverOs(ctx)
	s.startNodeBundleSync(ctx)
	s.processScheduledNodeUpdates(ctx)
	if s.cfg.PanelUpdater != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.cfg.PanelUpdater.Run(ctx)
		}()
	}
	if s.osStatusMonitor != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.osStatusMonitor.Run(ctx, nil)
		}()
	}
	tick := time.NewTicker(s.cfg.Tick)
	defer tick.Stop()
	poll := time.NewTicker(s.cfg.Rescan)
	defer poll.Stop()
	bundlePoll := time.NewTicker(s.cfg.BundlePoll)
	defer bundlePoll.Stop()
	prune := time.NewTicker(s.cfg.Prune)
	defer prune.Stop()
	s.pruneOld(ctx)
	for {
		select {
		case <-ctx.Done():
			s.wg.Wait()
			return
		case <-tick.C:
			s.tick(ctx)
			s.tickOs(ctx)
			s.processScheduledNodeUpdates(ctx)
			s.startWaitingNodeBundleSync(ctx) // after the schedules: a due one goes with the bundle it was made for
		case <-s.wake:
			s.tick(ctx)
			s.tickOs(ctx)
			s.processScheduledNodeUpdates(ctx)
			s.startWaitingNodeBundleSync(ctx)
		case <-poll.C:
			s.rescanIfChanged()
			s.processScheduledNodeUpdates(ctx)
		case <-bundlePoll.C:
			s.startNodeBundleSync(ctx)
			s.processScheduledNodeUpdates(ctx)
		case <-prune.C:
			s.pruneOld(ctx)
		}
	}
}

func (s *Service) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) pruneOld(ctx context.Context) {
	s.pruneOsOld(ctx)
	if n, err := s.st.PruneRollouts(ctx, keepRollouts, s.now().Add(-rolloutAge)); err != nil {
		if ctx.Err() == nil {
			s.log.Warn("update: prune rollouts", "err", err)
		}
	} else if n > 0 {
		s.log.Info("update: old rollouts removed", "count", n)
	}
}

func (s *Service) audit(ctx context.Context, action string, params map[string]string) {
	s.auditAs(ctx, s.cfg.Actor(ctx), action, params)
}

func (s *Service) auditAs(ctx context.Context, actor, action string, params map[string]string) {
	b := jsonString(params)
	if err := s.st.Audit(ctx, s.now(), store.AuditEntry{Actor: actor, Action: action, Params: b, Result: "ok"}); err != nil {
		s.log.Warn("update: audit", "code", "update_audit_failed", "action", action, "err", err)
	}
}

// Updating is fleet.Updates.Updating: a SENT or GATING step of an active rollout exists for the node, or an OS step is in
// flight (sent, rebooting, gating): the stream drops when the agent re-executes or the host reboots, neither a blip nor an outage.
func (s *Service) Updating(nodeID string) bool {
	if s.cfg.Edge {
		s.refreshUpdatingIfStale()
	}
	s.updMu.RLock()
	defer s.updMu.RUnlock()
	return s.updating[nodeID] || s.osUpdating[nodeID]
}

func (s *Service) refreshUpdatingIfStale() {
	now := s.now()
	s.updMu.RLock()
	checkedAt := s.updatingCheckedAt
	s.updMu.RUnlock()
	if !checkedAt.IsZero() && !now.Before(checkedAt) && now.Sub(checkedAt) < updatingTTL {
		return
	}
	if !s.updRefreshMu.TryLock() {
		return
	}
	defer s.updRefreshMu.Unlock()

	s.updMu.Lock()
	checkedAt = s.updatingCheckedAt
	if !checkedAt.IsZero() && !now.Before(checkedAt) && now.Sub(checkedAt) < updatingTTL {
		s.updMu.Unlock()
		return
	}
	s.updatingCheckedAt = now // throttle repeated lookups if D1 is unavailable
	s.updMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s.loadUpdating(ctx)
}

func (s *Service) setUpdating(ids map[string]bool) {
	s.updMu.Lock()
	s.updating = ids
	s.updatingCheckedAt = s.now()
	s.updMu.Unlock()
}

// loadUpdating rebuilds the in-memory "updating" set from the database (start, and after every change).
func (s *Service) loadUpdating(ctx context.Context) {
	ro, err := s.st.ActiveRollout(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) { // a brief database failure keeps the previous set
			return
		}
		s.setUpdating(map[string]bool{})
		return
	}
	steps, err := s.st.RolloutSteps(ctx, ro.ID)
	if err != nil {
		return
	}
	s.setUpdating(updatingSet(steps))
}

func updatingSet(steps []store.StepRow) map[string]bool {
	out := map[string]bool{}
	for _, x := range steps {
		if x.State == store.StepSent || x.State == store.StepGating {
			out[x.NodeID] = true
		}
	}
	return out
}
