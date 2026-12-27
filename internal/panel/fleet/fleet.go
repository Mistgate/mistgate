// Package fleet is the panel side of the node fleet: the panel CA and the agent endpoint (mTLS), node
// enrollment, the agent stream (liveness, reliable stats/events ingestion), desired-state computation and
// push, and the admin NodeService / FleetService handlers backed by that data.
package fleet

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/gen/mistgate/agent/v1/agentv1connect"
	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/statehash"
	"github.com/mistgate/mistgate/internal/tcpcheck"
)

// APIVersion is the agent wire API version this panel serves (Hello.api_version, EnrollRequest.api_version).
const APIVersion = 1

// Defaults of NodeSettings that are not stored per node (agent.proto).
const (
	defaultStatsIntervalS    = 10
	defaultKeepaliveInterval = 20
	defaultKeepaliveTimeout  = 45
	blipWindow               = 10 * time.Minute // stream lost for less than this is a "blip", not an outage
	crashLoopWindow          = 10 * time.Minute // a new agent process within this of the previous connect is a restart
)

// Remote sends requests through the edge edition's external node link. Ask receives an absolute deadline so a queued
// request can be refused before it reaches the session core. A request that got no answer is (nil, nil) or an error
// that is context.DeadlineExceeded or carries connect.CodeDeadlineExceeded ("no answer"); any other error is "link lost".
type Remote interface {
	Ask(ctx context.Context, nodeID, requestID string, frame *agentv1.ConnectResponse, deadline time.Time) (*agentv1.ConnectRequest, error)
	// Send writes one frame to the node's live link and returns immediately; any error means the frame was not sent.
	Send(ctx context.Context, nodeID, requestID string, frame *agentv1.ConnectResponse, deadline time.Time) error
	Close(ctx context.Context, nodeID, reason string) error
	Poke(ctx context.Context, nodeIDs []string) error
}

// Config configures Fleet.
type Config struct {
	// AgentSNI is the secret server name of the agent endpoint (e.g. "q3m8x2kd7w.invalid"). Required.
	AgentSNI string
	// PanelAddr overrides the host:port agents dial for direct mTLS. Empty derives it from the current public URL.
	PanelAddr string
	// LinkURL is the base link-only agents are given (wss://host/<secret-prefix>/): the install command of an edge panel
	// (Remote set) carries it instead of PanelAddr and the agent SNI. Empty = no link install command.
	LinkURL string
	// JournalSecrets are this panel's secret SNI and path prefixes; the journal writer scrubs them from node-provided text.
	JournalSecrets []string
	// LinkServed reports whether the signed WebSocket agent link is mounted on the public listener.
	LinkServed bool
	// Remote sends admin requests through the edge edition's node link. Nil uses the VPS stream adapter.
	Remote Remote
	// AfterResponse starts work that must not delay a request response. Nil uses a goroutine.
	AfterResponse func(func())
	// ExpectedAgentVersion is the newest agent version this panel ships (ListNodes marks older agents).
	ExpectedAgentVersion string
	// DecoyDir is the panel's own --decoy-dir bundle. Empty means new nodes default to builtin.
	DecoyDir string
	// PublicURL is the panel's public address (its public listener shows the panel's decoy site there). Empty = not known.
	PublicURL string
	// PublicURLNow and LinkURLNow, when set, are PublicURL and LinkURL of the moment and win over them: a panel whose public
	// address changes while it runs (a subscription host, design/adr/0018-panel-behind-nat.md).
	PublicURLNow, LinkURLNow func() string
	// Debounce is the StateChanged coalescing window. Default 200 ms.
	Debounce time.Duration
	// SubMirrorKey is the public key of the mirror records (mirror.Service.PublicKey): a mirror node is told it in its
	// settings. Empty = no node is told it is a mirror.
	SubMirrorKey []byte
	// SubMirrorRole is what a mirror node with a name needs to serve it (NodeSettings.sub_mirror); nil = no node serves one.
	SubMirrorRole func(ctx context.Context, n store.NodeRow) (*agentv1.SubMirrorRole, error)
	// RouterGateRole is what the node that is the routers' gate needs (NodeSettings.router_gate), and the sign-ins in it that wait
	// for the node's confirmation; nil = no node is a gate.
	RouterGateRole func(ctx context.Context, n store.NodeRow) (*agentv1.RouterGateRole, []string, error)
	// AddressRefusal, when set, says why the node may not get this address (access.Service.MirrorAddressRefusal); nil error = it may.
	AddressRefusal func(ctx context.Context, n store.NodeRow, address string) error
	// Desired is the desired-state source, required: it returns the enabled inbounds of a node with their
	// complete credential sets (the access module's effective-access rule, so it exists once). Spec.ID must
	// be set. This module owns revisions, hashes, deltas and push.
	Desired func(ctx context.Context, nodeID string) ([]statehash.Inbound, error)
	// MaxNodeBytesPerSec is the most traffic one node may report in total per second of a stats interval; a batch
	// above it is dropped (see statsguard.go). Default 1.25e9 bytes/s (10 Gbit/s).
	MaxNodeBytesPerSec uint64
	// OnUsage is called after a stats batch added usage to these users (new used_bytes are committed), e.g.
	// access.Service.Recompute, so a quota overrun takes effect within one stats interval.
	OnUsage func(ctx context.Context, userIDs []string)
	// OnAwgPrepareFailed is called once when a panel-requested AmneziaWG build transitions from running to failed. at is
	// the panel time. Must not block.
	OnAwgPrepareFailed func(nodeID, code string, at int64)
	// StepUp is auth.Service.RequireStepUp: the firewall changes that close or open the server ask for a fresh sign-in
	// factor. Nil denies them.
	StepUp func(context.Context) error
	// GlobalpingTCP6 asks Globalping for a TCP ping of port on an IPv6 address from probes around the world, and says how many
	// probes answered and how many of them connected. It is the last resort of CheckIPv6, when no node can send over IPv6. Nil means
	// there is no Globalping source; ErrGlobalpingOff distinguishes an explicitly disabled source from a failed check.
	GlobalpingTCP6 func(ctx context.Context, addr string, port uint16) (answered, connected int, err error)
	// Actor returns the admin id for audit rows. Default: the signed-in admin from the auth interceptor.
	Actor func(context.Context) string
	Log   *slog.Logger
	// Now is the clock (tests). Default time.Now.
	Now func() time.Time
	// Limiter is the shared backend for security-sensitive limits. Nil uses bounded in-memory state.
	Limiter securitylimit.Limiter
}

type sessionOwner struct {
	generation uint64
	cancel     context.CancelCauseFunc
}

type networkASNCacheEntry struct {
	address   string
	bundleSHA string
	builtUnix int64
	asn       uint32
	expires   time.Time
}

// Fleet is the fleet module.
type Fleet struct {
	st  *store.Store
	v   *vault.Vault
	reg *protocols.Registry
	cfg Config
	log *slog.Logger
	now func() time.Time
	ca  *ca

	panelLink            atomic.Pointer[string]         // SetPanelLink; nil or "" = agents are sent no link address
	fetchTokens          linkFetchTokens                // link_fetch.go
	panelID              panelIdentity                  // panel_identity.go
	subHostRouting       atomic.Pointer[subHostRouting] // SetSubHostSettings
	sub                  subHostHooks                   // subhost.go
	returnEnrollment     atomic.Bool                    // SetReturnEnrollment
	networkMode          atomic.Uint32
	networkOperator      func(string, uint32) string // optional test seam; production uses health.NetworkOperator
	networkTableOverride networkTableReader          // optional test seam for names that need output cleaning
	networkASNMu         sync.Mutex
	networkASNs          map[string]networkASNCacheEntry

	tlsMu  sync.Mutex
	tlsCfg *tls.Config
	tlsExp time.Time

	mu                     sync.Mutex
	statsBudgetMapMu       sync.Mutex
	statsBudgets           map[string]*statsBudgetEntry         // node id -> panel-time traffic budget, retained across sessions
	health                 Health                               // set by SetHealth (health.go); guarded by mu
	upd                    Updates                              // set by SetUpdates (update.go); guarded by mu
	hostedUpdates          map[hostedUpdateKey]hostedUpdateWait // in-flight VPS updates; guarded by mu
	warp                   Warp                                 // set by SetWarp (l3.go); guarded by mu
	sessions               map[string]*session                  // node id -> the one live agent session
	own                    ownGap                               // frames the panel itself heard: tells a silence of the panel from a blip of a node (own_gap.go)
	owners                 map[string]sessionOwner              // authenticated streams claim a generation before Hello
	stuck                  map[string]stuckSeq                  // node id -> the stats batch the database refused last (statsguard.go)
	liveProjectionWarnings sync.Map                             // node id -> struct{}; avoids repeating oversized projection warnings
	sentSizeWarnings       sync.Map                             // node id -> struct{}; the same for the node_sent digest

	kick                 chan struct{}
	pokeMu               sync.Mutex
	pokeRunning          bool
	pokeDirty            bool
	enrollLim            securitylimit.Limiter
	unit                 time.Duration // one "second" of per-node timeouts; a test seam, time.Second otherwise
	certCheck            time.Duration // how often a running stream rechecks its client certificate
	linkHandshakeTimeout time.Duration // bounds the signed WebSocket handshake; tests may shorten it
	linkWriteTimeout     time.Duration // bounds one frame to the agent (0 = defaultLinkWriteTimeout); tests shorten it
	// The bandwidth test (bandwidth.go): how long a request waits for the node's answer, and how long after a node's first
	// start the automatic measurement waits. Test seams.
	measureWait, measureDelay time.Duration

	portCheckMu     sync.Mutex
	portCheckLocks  map[string]*portCheckLock
	bridgeSeenMu    sync.Mutex
	bridgeSeen      map[string]bridgeSeen
	sharedSeenMu    sync.Mutex
	sharedSeen      map[string]sharedSeen
	bridgeControlMu sync.RWMutex
	relayControl    func(context.Context, string)
	decoySyncMu     sync.Mutex
	decoySyncing    map[string]bool
	decoySyncDirty  map[string]bool
	decoyAttempts   map[string]decoyAttempt

	// The previews of sites made from templates and the photo maker for Pexels and Pixabay (decoy_templates.go; nothing is made in the Cloudflare edition,
	// so the state is an any here). Guarded by panelDecoyMu. photoTransport carries the client's requests: a test seam.
	decoyTemplates any
	photoTransport http.RoundTripper
	panelDecoyMu   sync.Mutex
	panelDecoyDir  string
	panelDecoyAt   time.Time
	panelDecoyB    *decoy.Bundle
	panelDecoyErr  error
	sendUDP        func(context.Context, string, []uint16, [8]byte, int, int, int) (string, int, error)
	probeTCP       func(context.Context, string, []tcpcheck.Target) (string, map[uint16]string, error)
	settleUDP      func(context.Context) error
	probes         probeState                 // on-demand probes between nodes (path_probe.go); its zero value is ready
	ownProbes      ownProbes                  // the panel's own TLS checks of REALITY ports, taken off the counters (ports_tcp.go)
	panelIPv6      func(context.Context) bool // tests: whether the panel itself can send over IPv6; default panelHasIPv6
}

// SetRelayControl attaches the access module's mode controller after both services are built.
func (f *Fleet) SetRelayControl(control func(context.Context, string)) {
	f.bridgeControlMu.Lock()
	f.relayControl = control
	f.bridgeControlMu.Unlock()
}

// controlRelayLater asks the mode controller to look at a relay after the work of the session that found something new (a bridge
// report, a change of capabilities). It never runs in the session's own path: the controller may check, or run a minute long proof.
func (f *Fleet) controlRelayLater(relayID string) {
	f.bridgeControlMu.RLock()
	control := f.relayControl
	f.bridgeControlMu.RUnlock()
	if control == nil {
		return
	}
	f.afterResponse(func() {
		ctx, cancel := context.WithTimeout(context.Background(), relayControlBudget)
		defer cancel()
		control(ctx, relayID)
	})
}

// relayControlBudget bounds one pass of the controller, the 8 MB proof of the direct way included.
const relayControlBudget = 3 * time.Minute

func (f *Fleet) controlRelaysForNode(ctx context.Context, nodeID string) {
	links, err := f.st.RelayLinks(ctx, store.RelayFilter{NodeID: nodeID, EnabledOnly: true})
	if err != nil {
		f.log.Warn("read relays after agent capability change", "code", "relay_capability_read_failed", "node", nodeID, "err", err)
		return
	}
	for _, link := range links {
		f.controlRelayLater(link.ID)
	}
}

// HasSession reports whether this process currently owns the node's agent stream.
func (f *Fleet) HasSession(nodeID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[nodeID] != nil
}

// New builds the module: it loads (or creates) the panel CA. Call Run to start the background work.
func New(st *store.Store, v *vault.Vault, reg *protocols.Registry, cfg Config) (*Fleet, error) {
	if cfg.AgentSNI == "" {
		return nil, errors.New("fleet: AgentSNI is required")
	}
	if cfg.Desired == nil {
		return nil, errors.New("fleet: Desired is required")
	}
	cfg.AgentSNI = strings.ToLower(strings.TrimSuffix(cfg.AgentSNI, "."))
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Limiter == nil {
		cfg.Limiter = securitylimit.NewMemory(cfg.Now, 0)
	}
	if cfg.Debounce <= 0 {
		cfg.Debounce = 200 * time.Millisecond
	}
	if cfg.Actor == nil {
		cfg.Actor = func(ctx context.Context) string {
			if a, ok := auth.AdminFrom(ctx); ok {
				return a.ID
			}
			return "unknown"
		}
	}
	f := &Fleet{
		st: st, v: v, reg: reg, cfg: cfg, log: cfg.Log, now: cfg.Now,
		sessions:             map[string]*session{},
		owners:               map[string]sessionOwner{},
		stuck:                map[string]stuckSeq{},
		statsBudgets:         map[string]*statsBudgetEntry{},
		portCheckLocks:       map[string]*portCheckLock{},
		bridgeSeen:           map[string]bridgeSeen{},
		sharedSeen:           map[string]sharedSeen{},
		decoySyncing:         map[string]bool{},
		decoySyncDirty:       map[string]bool{},
		decoyAttempts:        map[string]decoyAttempt{},
		kick:                 make(chan struct{}, 1),
		enrollLim:            cfg.Limiter,
		unit:                 time.Second,
		certCheck:            30 * time.Second,
		linkHandshakeTimeout: defaultLinkHandshakeTimeout,
		// A measurement is about ten seconds and forty at most (the agent's own limit), and the admin's request must be
		// answered within the panel's 60 s write timeout. The first measurement waits until the node has applied its first
		// state and settled: it saturates the link for a moment.
		measureWait: 50 * time.Second, measureDelay: 45 * time.Second,
	}
	mode := uint32(0)
	if cfg.Remote != nil {
		mode = 0
	} else if stored, err := st.NetworkMode(context.Background()); err != nil {
		cfg.Log.Error("fleet: read network setting; network statistics are disabled", "code", "network_setting_read_failed", "err", err)
	} else {
		mode = stored
	}
	f.networkMode.Store(mode)
	c, err := loadCA(context.Background(), st, v, cfg.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("fleet: panel CA: %w", err)
	}
	f.ca = c
	return f, nil
}

// agentCompressMinBytes: a message of the long Connect stream shorter than this goes out as it is, even to a node that
// accepts gzip (pings, acks, deltas). Every compressed message takes a gzip writer from connect's pool and the pool keeps
// those writers until the GC lets go, which across many streams was memory held for nothing. A full desired state of a
// busy node is far above it and is still compressed; a node that asks for gzip gets it as before, an older node never
// notices the difference because the body of a stream message says per message whether it is compressed.
const agentCompressMinBytes = 16 << 10

// AgentHandler serves EnrollmentService and AgentService. Mount it on the agent endpoint only (TLS with
// AgentTLSConfig); it refuses requests that did not arrive with the agent SNI.
func (f *Fleet) AgentHandler() http.Handler {
	mux := http.NewServeMux()
	p, h := agentv1connect.NewEnrollmentServiceHandler(enrollmentService{f}, connect.WithReadMaxBytes(16<<10))
	mux.Handle(p, h)
	p, h = agentv1connect.NewAgentServiceHandler(agentService{f}, connect.WithReadMaxBytes(4<<20), connect.WithCompressMinBytes(agentCompressMinBytes))
	mux.Handle(p, h)
	return f.agentMiddleware(mux)
}

// NodeHandler is the admin NodeService. Pass connect.WithInterceptors(auth.Interceptor()) so that it is
// behind the admin session; the path is the Connect prefix to mount it on.
func (f *Fleet) NodeHandler(opts ...connect.HandlerOption) (string, http.Handler) {
	path, h := adminv1connect.NewNodeServiceHandler(nodeService{f}, append([]connect.HandlerOption{connect.WithReadMaxBytes(3 << 20)}, opts...)...)
	// Only the two calls that carry a decoy bundle (2 MiB, 2.7 MiB as base64 JSON) may be large: every other node call
	// keeps the small request cap of the rest of the admin API.
	return path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/SetNodeDecoyMode") && !strings.HasSuffix(r.URL.Path, "/UploadNodeDecoy") {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		}
		h.ServeHTTP(w, r)
	})
}

// FleetHandler is the admin FleetService (Overview, ListEvents); see NodeHandler for opts.
func (f *Fleet) FleetHandler(opts ...connect.HandlerOption) (string, http.Handler) {
	return adminv1connect.NewFleetServiceHandler(fleetService{f}, adminOpts(opts)...)
}

// adminOpts puts a small request size cap first, so that the caller's options can still override it.
func adminOpts(opts []connect.HandlerOption) []connect.HandlerOption {
	return append([]connect.HandlerOption{connect.WithReadMaxBytes(64 << 10)}, opts...)
}

// StateChanged tells the module that something that feeds desired state changed (users, profiles,
// inbounds, nodes). It returns at once; a debounced recompute pushes the result to connected nodes.
func (f *Fleet) StateChanged() {
	if f.cfg.Remote != nil {
		f.pokeConnected()
		return
	}
	select {
	case f.kick <- struct{}{}:
	default: // one is already pending
	}
}

// GiveResolver is store.GiveResolver followed by telling the nodes: a node marked just now is sent
// node_resolver_standby at once. A repeat writes nothing and wakes nobody. As there, success does not allow giving the
// address out.
func (f *Fleet) GiveResolver(ctx context.Context, nodeIDs []string) error {
	marked, err := f.st.GiveResolver(ctx, nodeIDs)
	if marked {
		f.StateChanged()
	}
	return err
}

func (f *Fleet) afterResponse(work func()) {
	if f.cfg.AfterResponse != nil {
		f.cfg.AfterResponse(work)
		return
	}
	go work()
}

func (f *Fleet) pokeConnected() {
	f.pokeMu.Lock()
	if f.pokeRunning {
		f.pokeDirty = true
		f.pokeMu.Unlock()
		return
	}
	f.pokeRunning = true
	f.pokeMu.Unlock()
	f.afterResponse(f.runPokeConnected)
}

func (f *Fleet) runPokeConnected() {
	for {
		f.pokeMu.Lock()
		f.pokeDirty = false
		f.pokeMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		f.parkIdleDevices(ctx)
		// ponytail: D1 allows 10,000 subrequests per invocation (~9,000 nodes per fan-out). Live also reads the `users`
		// column; switch to a `ConnectedNodeIDs` query if that read becomes limiting.
		rows, err := f.Live(ctx)
		if err != nil {
			f.log.Warn("read live nodes for remote fan-out", "code", "remote_fanout_live_read_failed", "err", err)
		} else {
			nodeIDs := make([]string, 0, len(rows))
			for _, row := range rows {
				if row.Connected {
					nodeIDs = append(nodeIDs, row.NodeID)
				}
			}
			if err := f.cfg.Remote.Poke(ctx, nodeIDs); err != nil {
				f.log.Warn("poke connected remote nodes", "code", "remote_node_poke_failed", "err", err)
			}
		}
		cancel()

		f.pokeMu.Lock()
		if f.pokeDirty {
			f.pokeMu.Unlock()
			continue
		}
		f.pokeRunning = false
		f.pokeMu.Unlock()
		return
	}
}

// Run drives the debounced recompute and the node-down sweeper until ctx ends, then closes all streams.
func (f *Fleet) Run(ctx context.Context) error {
	sweep := time.NewTicker(30 * time.Second)
	defer sweep.Stop()
	for {
		select {
		case <-ctx.Done():
			f.closeAll()
			return nil
		case <-f.kick:
			t := time.NewTimer(f.cfg.Debounce)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				f.closeAll()
				return nil
			}
			select { // a kick that arrived during the window is covered by this recompute
			case <-f.kick:
			default:
			}
			f.recomputeAll(ctx)
		case <-sweep.C:
			f.sweep(ctx)
		}
	}
}

// OnlineSession is one open client session as last reported by a node.
type OnlineSession struct {
	NodeID, UserID, DeviceID, Protocol, InboundID string
	ConnectedAt                                   time.Time
}

// Online returns the open sessions reported by connected nodes' live projections.
func (f *Fleet) Online(ctx context.Context) []OnlineSession {
	var out []OnlineSession
	rows, err := f.liveView(ctx)
	if err != nil {
		f.log.Warn("read live nodes", "code", "live_nodes_read_failed", "err", err)
		return nil
	}
	for _, row := range rows {
		if !row.Connected {
			continue
		}
		for _, o := range decodeLiveView(row).Online {
			out = append(out, OnlineSession{NodeID: row.NodeID, UserID: o.UserID, DeviceID: o.DeviceID, Protocol: o.Protocol,
				InboundID: o.InboundID, ConnectedAt: time.Unix(o.SinceUnix, 0).UTC()})
		}
	}
	return out
}

// OnlineUsers maps each user with an open session to the node of the newest one (access.OnlineSource).
func (f *Fleet) OnlineUsers() map[string]string {
	out := map[string]string{}
	newest := map[string]int64{}
	rows, err := f.Live(context.Background())
	if err != nil {
		f.log.Warn("read live nodes", "code", "live_nodes_read_failed", "err", err)
		return out
	}
	for _, row := range rows {
		if !row.Connected || row.UsersJSON == "" {
			continue
		}
		var users map[string]int64
		if err := json.Unmarshal([]byte(row.UsersJSON), &users); err != nil {
			continue
		}
		for userID, since := range users {
			if previous, ok := newest[userID]; !ok || since > previous {
				out[userID], newest[userID] = row.NodeID, since
			}
		}
	}
	return out
}

// OnlineDevices maps each device with an open session to the connected nodes it has one on, in node order
// (access.OnlineSource). Two nodes: the same keys are in use on two servers at once.
func (f *Fleet) OnlineDevices() map[string][]string {
	out := map[string][]string{}
	pairs, err := f.st.OnlineDevices(context.Background(), f.now().UTC())
	if err != nil {
		f.log.Warn("read online devices", "code", "online_devices_read_failed", "err", err)
		return out
	}
	for _, p := range pairs {
		out[p[0]] = append(out[p[0]], p[1])
	}
	return out
}

func (f *Fleet) snapshotSessions() []*session {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*session, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out
}

func (f *Fleet) session(nodeID string) *session {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[nodeID]
}

func (f *Fleet) drop(ctx context.Context, nodeID, reason string) {
	if f.cfg.Remote != nil {
		if err := f.cfg.Remote.Close(ctx, nodeID, reason); err != nil {
			f.log.Warn("close remote node link", "code", "remote_node_close_failed", "node", nodeID, "err", err)
		}
		return
	}
	if s := f.session(nodeID); s != nil {
		s.cancel(connect.NewError(connect.CodeAborted, errors.New(reason)))
	}
}

func (f *Fleet) closeAll() {
	for _, s := range f.snapshotSessions() {
		s.cancel(connect.NewError(connect.CodeUnavailable, errors.New("panel shutting down")))
	}
}

// parkIdleDevices decides whose keys the desired state leaves out, before it is built: every change that can take or free a
// place ends in StateChanged. When it fails the nodes keep what they had, and the next change or the minute's pass repeats it.
func (f *Fleet) parkIdleDevices(ctx context.Context) {
	if _, err := f.st.Access().ParkIdleDevices(ctx, f.now()); err != nil && ctx.Err() == nil {
		f.log.Warn("park idle devices", "code", "device_park_failed", "err", err)
	}
}

// recomputeAll rebuilds desired state for every connected node and pushes deltas (4 nodes at a time: the
// read pool has 4 connections).
// A full rebuild per connected node on every change; per-user dirty tracking if 50 nodes x 5000
// users make this slow.
func (f *Fleet) recomputeAll(ctx context.Context) {
	f.parkIdleDevices(ctx)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, s := range f.snapshotSessions() {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			f.reconcile(ctx, s)
		}()
	}
	wg.Wait()
}

// Sweep runs one node-down pass for scheduled callers.
func (f *Fleet) Sweep(ctx context.Context) { f.sweep(ctx) }

// sweep emits node_down once per outage for nodes that have been silent for longer than the blip window.
func (f *Fleet) sweep(ctx context.Context) {
	nodes, err := f.st.Nodes(ctx, false)
	if err != nil {
		f.log.Warn("sweep", "code", "node_sweep_failed", "err", err)
		return
	}
	liveRows, err := f.Live(ctx)
	if err != nil {
		f.log.Warn("sweep live nodes", "code", "live_nodes_sweep_read_failed", "err", err)
		return
	}
	liveByID := liveRowsByID(liveRows)
	now := f.now().UTC()
	for _, n := range nodes {
		live := liveByID[n.ID]
		f.decoySweep(n, live)
		if n.State != "active" || live.Connected {
			continue
		}
		last := latest(live.LastSeenAt, n.LastSeenAt, n.LastDisconnectedAt, n.LastConnectedAt)
		if last.IsZero() || now.Sub(last) < blipWindow {
			continue
		}
		code, err := f.st.LastNodeEventCode(ctx, n.ID, "node_down", "node_recovered")
		if err != nil || code == "node_down" {
			continue
		}
		params := map[string]string{"minutes": fmt.Sprint(int(now.Sub(last).Minutes()))}
		_ = f.st.AddTrafficParams(ctx, n.ID, now, params) // how busy the node was when it went silent, as the node_down alert says
		f.event(ctx, 3, "node_down", n.ID, params)
	}
}

func latest(ts ...time.Time) time.Time {
	var m time.Time
	for _, t := range ts {
		if t.After(m) {
			m = t
		}
	}
	return m
}

// event writes a panel event about a node.
func (f *Fleet) event(ctx context.Context, sev int, code, nodeID string, params map[string]string) {
	err := f.st.InsertEvent(ctx, store.EventRow{Time: f.now(), Severity: sev, Code: code, Source: "panel", NodeID: nodeID, Params: params})
	if err != nil {
		f.log.Warn("write event", "code", code, "err", err)
	}
}

func (f *Fleet) allowStatsRejectEvent(ctx context.Context, nodeID string) bool {
	d, err := f.cfg.Limiter.Take(ctx, securitylimit.Bucket{Name: "fleet-stats-reject-event", Burst: 1, Refill: rejectEventEvery}, nodeID)
	if err != nil {
		f.log.Warn("stats rejection event limiter failed", "code", "stats_reject_limiter_failed", "node", nodeID, "err", err)
		return false
	}
	return d.Allowed
}

// publicURL is the panel's public address of the moment (Config.PublicURLNow, else Config.PublicURL).
func (f *Fleet) publicURL() string {
	if f.cfg.PublicURLNow != nil {
		return f.cfg.PublicURLNow()
	}
	return f.cfg.PublicURL
}

// linkURL is the link base of the moment (Config.LinkURLNow, else Config.LinkURL).
func (f *Fleet) linkURL() string {
	if f.cfg.LinkURLNow != nil {
		return f.cfg.LinkURLNow()
	}
	return f.cfg.LinkURL
}
