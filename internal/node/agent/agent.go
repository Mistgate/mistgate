// Package agent is the node agent core: it enrolls with the panel, keeps ONE agent session open
// (mTLS Connect by default, or the signed WebSocket link when the agent has a link URL and the panel advertises
// it; a link that fails to establish falls back to mTLS and is retried after a hold period; reconnecting with backoff),
// applies desired state to engines, reports traffic reliably (seq + ack), executes commands and serves
// its own log. The wire protocol is specified in the
// comment block of proto/mistgate/agent/v1/agent.proto; this package implements it, nothing more.
//
// Concurrency model: one worker goroutine owns every mutation of engine and host state (desired-state
// apply, kick, restart, retire, credential-expiry sweep), so the engines see one caller for Apply/Remove/
// Kick as their contract demands. Each stream has a reader (the session goroutine) and one writer; the
// statistics collector, certificate renewal and the expiry timer run for the agent's whole life, across
// reconnects.
package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	core "github.com/mistgate/mistgate-dns/resolver"
	"google.golang.org/protobuf/proto"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/gen/mistgate/agent/v1/agentv1connect"
	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/awgprep"
	nodebridge "github.com/mistgate/mistgate/internal/node/bridge"
	"github.com/mistgate/mistgate/internal/node/doctor"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/nets"
	"github.com/mistgate/mistgate/internal/node/nftmissing"
	"github.com/mistgate/mistgate/internal/node/osupdate"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/node/relayfwd"
	"github.com/mistgate/mistgate/internal/node/speedtest"
	"github.com/mistgate/mistgate/internal/node/update"
	"github.com/mistgate/mistgate/internal/sysstat"
)

// Config is what the caller (cmd/mistgate-node, or a test) provides.
type Config struct {
	// ResolverListen keeps the node resolver's sockets open on exactly these tunnel addresses (each with the length of its
	// client subnet), on these two ports (without and with ad blocking), and returns the addresses it serves.
	ResolverListen func([]netip.Prefix, [2]uint16) ([]netip.Addr, error)
	// ResolverCheck asks the node resolver a name of its own (core.Resolver.Check) and ResolverTake is what it did since the
	// last call. nil = no resolver in this build: no check and no report.
	ResolverCheck func(context.Context) (core.Check, error)
	ResolverTake  func() core.Counters
	// ResolverRestart drops the resolver's core and closes its sockets; the reconcile that follows opens them again. nil = the
	// doctor does not offer the restart.
	ResolverRestart func()
	// SetBlocklist hands the node resolver the names to block at its blocking address; nil takes the list away. The agent
	// fetches the list only when this is set.
	SetBlocklist func(*core.Blocklist)
	// ResolverVersion is the mistgate-dns version reported in Hello; empty omits it.
	ResolverVersion string
	// StateDir holds the identity and the persisted desired state (created by Enroll).
	StateDir string
	// LinkURL is the full wss://host/<secret-prefix> base for the optional signed WebSocket transport.
	LinkURL string
	// Version is reported in Hello; defaults to buildinfo.Version.
	Version string
	// Built is the Unix time of the source commit (Hello.built); 0 = buildinfo.BuiltUnix().
	Built int64
	// Updater is the self-update machinery (internal/node/update). Nil = this agent never lists an update capability and
	// refuses UpdateAgent and RollbackAgent.
	Updater *update.Updater
	// Log receives the agent's records; every record also goes to the in-memory ring that LogRequest reads.
	// Nil = slog.Default().
	Log *slog.Logger
	// Level is the LevelVar behind Log's handler. A debug capture raises it for its duration and puts it back; nil = the agent keeps
	// a private one and the capture only gates what reaches its own buffer.
	Level *slog.LevelVar

	// Host-side services handed to the engines (engine.Env). Nil Certs means engines get no certificates,
	// nil Egress means only a "no egress configured" error. Nil Masquerade uses the persisted node decoy site.
	Certs      engine.CertSource
	Egress     func(name string) (engine.Egress, error)
	Masquerade func(inboundID string) http.Handler

	// DoctorEnv adjusts the doctor's view of the machine before the doctor is built (tests point it at a fake
	// root directory and fake commands). Nil = the real host.
	DoctorEnv func(doctor.Env) doctor.Env

	// Warp is the node-level WARP manager (internal/node/warp.Manager). Nil = this build has no WARP: the agent does not
	// list "warp/1", and an inbound whose egress is WARP is not started. The manager is also what Egress("warp") returns.
	Warp WarpManager
	// UnitGen is the generation of the systemd unit the agent runs from (MISTGATE_UNIT_GEN); 3 is listed as "unit/3".
	UnitGen int
	// UnitUnderSystemd detects the service manager environment even if this build cannot launch unit refresh.
	UnitUnderSystemd bool
	// UnitSkipReason is "other_unit" when the process belongs to systemd but not mistgate-node.service.
	UnitSkipReason string
	// UnitRefreshLauncher is available only in Linux systemd services; nil disables refresh_unit and its capability.
	UnitRefreshBusy     func(context.Context) error
	UnitRefreshReserve  func(context.Context) (release func(started bool), err error)
	UnitRefreshLauncher func(context.Context, func()) error
	// SecurityUpdatesLauncher starts the bounded apt configuration job in its own transient root systemd unit.
	// Nil disables the fix on builds or hosts that cannot launch it.
	SecurityUpdatesLauncher func(context.Context) error
	// NftInstallLauncher starts the job that installs the nftables package, the same way. Nil disables install_nftables.
	NftInstallLauncher func(context.Context) error
	// OSUpdateReader replaces the read-only operating-system snapshot source in tests.
	OSUpdateReader *osupdate.Reader
	// OSUpdateCapability replaces host detection in tests; nil uses Linux/root/systemd detection.
	OSUpdateCapability func() bool
	// OSUpdate runs OS jobs on request (internal/node/osupdate). Nil = this agent does not list "os-update/1".
	OSUpdate *osupdate.Controller
	// AwgPrepare builds the AmneziaWG kernel module on request (internal/node/awgprep). Nil = this agent does not list
	// "awg-prepare/1", and the admin UI keeps showing the manual command.
	AwgPrepare *awgprep.Controller
	// AwgKmod follows the apt-hook and agent-start module sync. Nil disables automatic sync.
	AwgKmod *awgprep.KmodController
	// AwgKmodRepair launches the doctor repair as a transient root unit.
	AwgKmodRepair func(context.Context) error
	// SpeedTest runs one bandwidth measurement (MeasureBandwidth). Nil = the real one against the public test servers; tests
	// give a fake, since they have no internet.
	SpeedTest func(ctx context.Context) (speedtest.Result, error)

	// MaxPending and MaxPendingBytes bound the queue of unacked reliable messages (defaults 2160 = 6 h of
	// 10 s batches, and 32 MiB).
	MaxPending      int
	MaxPendingBytes int
	kernelDebugOpts kernelDebugOptions // OS paths and the command runner are replaceable by package tests.
}

// Agent is the node agent. Build it with New and run it with Run.
type Agent struct {
	cfg              Config
	startedAt        time.Time
	log              *slog.Logger
	ring             *logRing
	journal          *journal
	debug            *debugState
	kernelDebug      *kernelDebugEnvironment
	host             hostctl.Host
	meta             Meta
	id               atomic.Pointer[identity]
	awgKmodAttempted atomic.Bool
	decoySite        *decoy.Site
	mirror           *subMirror // the subscription mirror's records (sub_mirror.go)

	// A new panel link address (panellink.go). meta.Link, meta.NextLink, meta.PrevLink, meta.PrevMTLS, meta.LinkSince and cfg.LinkURL
	// change at run time and are guarded by metaMu, as are the persisted subscription host role and routes.
	metaMu         sync.Mutex
	pendingSubHost *pb.NodeSettings // latest failed subscription host settings write; guarded by metaMu
	// leftLink (guarded by metaMu) is the link address this run rolled back from: it did not hold, and the node is on its
	// previous address again. The panel keeps sending that address in every HelloAck; it is saved as the pending next
	// address but does not end the session (applyPanelLink), or the node would switch there and back without ever
	// staying. It is forgotten when the panel sends another address, when an address is committed, and on restart (it
	// lives in memory only): a repaired address is tried again then.
	leftLink         string
	triedNext        bool             // connectLoop only: the last session tried meta.NextLink
	triedPrev        bool             // connectLoop only: the last turn tried prev; a pending next gets the following turn
	currentFailed    bool             // connectLoop only: the last session over the current link did not hold (panellink.go)
	panelLinkIgnored atomic.Bool      // an mTLS node has logged that it does not follow a panel link address
	nextAnswered     atomic.Bool      // a direct probe from the bridge reached meta.NextLink: the next session tries it
	linkClock        func() time.Time // the clock of meta.LinkSince; nil = a.now (tests move it days ahead)
	configLink       string           // the configured optional link restored when returning to mTLS

	engines            map[string]engine.Engine
	protocols          []string // sorted keys of engines
	closeOnce          sync.Once
	nets               *nets.Aggregator
	networkWake        chan struct{}
	networkTarget      atomic.Pointer[networkTableTarget]
	networkFetchMu     sync.Mutex
	networkFetchCancel context.CancelFunc
	blocklistWake      chan struct{}
	blocklistAfter     func(time.Duration) <-chan time.Time // time.After; tests fire the pauses themselves
	health             resolverHealth                       // the node resolver as the node sees it (resolver_health.go)
	resolverAfter      func(time.Duration) <-chan time.Time // time.After; tests fire the checks themselves
	osUpdateMonitor    *osupdate.Monitor
	osStatusWake       chan struct{}
	osStatusDelay      time.Duration
	osJobWake          chan struct{}
	osJobWatch         time.Duration // 0 = 5 s: how often the OS job's status file is read

	torrentEventsMu sync.Mutex
	torrentEvents   map[string]time.Time
	torrentUTPSyn   map[string]*torrentUTPSynWindow

	ownedV6 atomic.Pointer[[]doctor.OwnedAddr] // the states of the last SyncOwnedIPv6 (the doctor reads them)
	v6      ipv6AddrState                      // worker goroutine only

	instanceID              string
	out                     *outbox
	jobs                    chan job
	settings                atomic.Pointer[pb.NodeSettings]
	resolverGiven           atomic.Bool // NodeSettings.node_resolver_standby, latched (l3.go)
	clientIPv6DoctorPending atomic.Bool
	clientIPv6DoctorRunning atomic.Bool
	linkAdvertised          atomic.Bool                                             // the last HelloAck advertised the signed link
	fetchToken              atomic.Pointer[string]                                  // the last HelloAck's fetch_token (LINK FETCH); a secret, never logged
	linkRetryAt             atomic.Pointer[time.Time]                               // a link attempt failed before it was established: the link is not tried again before this
	linkHTTPClient          *http.Client                                            // test seam; nil uses normal system-root TLS verification
	updateRootCAs           *x509.CertPool                                          // test seam for loopback source-fetch servers
	updateDialContext       func(context.Context, string, string) (net.Conn, error) // test seam; production uses a bounded dialer
	linkPlain               bool                                                    // test seam: dial the link as an older agent that does not seal
	linkLegacy              atomic.Bool                                             // the last v2 link handshake failed after the proof: the next dial signs as v1
	offset                  atomic.Int64                                            // seconds: panel clock minus local clock, measured at Hello
	skewed                  atomic.Bool
	cur                     atomic.Pointer[session]
	cancel                  context.CancelCauseFunc
	runCtx                  context.Context                                  // agent lifetime; hosted and link-only updates outlive a panel session
	sessionEpoch            atomic.Uint64                                    // advances after each authenticated HelloAck
	sessionAckAt            time.Time                                        // connectLoop/runSession only: health starts at HelloAck, not dialing
	sessionEndedAt          *atomic.Pointer[time.Time]                       // per-session first receive failure/cancellation, before cleanup
	offsetAt                atomic.Pointer[time.Time]                        // when offset was measured, with its monotonic reading; nil = never
	elapsed                 func(since time.Time) (wall, mono time.Duration) // test seam: wall and monotonic time since offsetAt

	upd          *update.Updater
	helloOutcome atomic.Pointer[pb.LastUpdate] // the last_update the current Hello carried; acked by the HelloAck
	connAt       atomic.Int64                  // UnixNano of the current stream's HelloAck, 0 = not connected
	dsIn, dsDone atomic.Int64                  // DesiredState messages handed to the worker / finished by it
	dsOK         atomic.Bool                   // the last DesiredState on this stream was not refused
	exiting      atomic.Bool                   // a re-exec is under way: the worker takes no new jobs

	measuring     atomic.Bool // a bandwidth test is running (one at a time)
	udpMu         sync.Mutex
	udpArmed      *udpCountArm
	udpSends      int
	udpAfterFunc  func(time.Duration, func()) udpCountTimer
	sendUDP       func(context.Context, string, []uint16, [8]byte, int, int, int) (string, int, error)
	sendUDPDF     func(context.Context, string, []uint16, [8]byte, int, int, int, bool) (string, int, error) // test seam of a don't-fragment send
	tcp           tcpProbeState
	country       countryProbeState
	pathTrace     pathTraceState
	sniScan       sniScanState
	nodeCheck     nodeCheckState
	speed         speedState
	measure       measurePorts // TCP ports of the running speed measures, kept open in the host firewall (speed_port.go)
	linkCounterMu sync.Mutex
	linkVolumes   map[linkCounterKey]linkCounterVolume
	linkWindow    time.Duration // test seam; zero selects the production ten-minute window

	doc       *doctor.Doctor
	doctorRun func(context.Context, string, ...string) ([]byte, error)
	hostRing  doctor.Ring                          // host samples for the doctor's cpu_softirq, cpu_steal and idle-load rules
	self      sysstat.ProcSampler                  // the agent process's own CPU and memory, for HostMetrics.agent
	certNA    atomic.Pointer[map[string]time.Time] // certificate expiry per inbound at the last apply

	mu           sync.Mutex
	model        *model // applied desired state; replaced wholesale, never mutated once stored
	stateUnsaved bool   // guarded by mu; the current model has not been persisted successfully
	// Inbounds whose last reconcile result carried an error. A blocked inbound has no engine entry, so Health alone
	// cannot say it failed; the update's commit watch reads this too.
	failedApply atomic.Pointer[[]string]

	// The shared TCP ports (front.go). shared is read by the engines while they apply and by the stats goroutine, so frontMu
	// guards it; the rest is worker-owned like held.
	frontMu  sync.Mutex
	shared   map[uint16]*sharedPort
	place    map[string]uint32 // inbound id -> the shared port it runs behind, or placeOff; absent = alone
	noRun    map[string]string // (frontMu too) inbound id -> why it must not run in this reconcile (a name it lost, a port that cannot be bound)
	replaced map[string]bool   // inbounds removed because their place changed, applied again next: not a new profile

	// Owned by the worker goroutine (and by restore, which runs before the worker starts).
	held       map[string]*held
	hops       []hostctl.Hop
	hopsSet    bool
	nft        nftmissing.Watch // the server has no nft command: said once when it goes, once when it is back (nft.go)
	restoreErr string           // why the last look for removed tables failed, as last logged (nft.go)
	tablesGone string           // the tables the last look found removed, as last logged
	// warm: the persisted state was restored (or there was none), so an inbound that starts now was asked for, not
	// brought back by this process starting (the reason of engine_started). upMarker is the update marker of a new build.
	warm               bool
	upMarker           *update.Marker
	applyMarkers       map[string]string // inbound id -> spec hash: inside Apply now
	applyMarkersLoaded bool
	crashes            map[string]map[string]int // inbound, spec hash: crashes inside Apply of that spec, until one succeeds
	crashHeldTill      time.Time                 // the inbounds in crashes are not applied before this
	crashesUnsaved     bool                      // the last write of crashes failed
	uncounted          map[string]string         // the mark the last process left, while its crash is not on disk in crashes
	crashesGone        []string                  // inbounds with crashes that the panel took away, until that is on disk
	markTry, crashTry  uint64                    // applyMarks.Try on disk: of the mark, and in the file of crashes
	revivals           map[string]*revival       // inbounds that failed not long ago (revive.go)
	clock              func() time.Time          // time.Now; the pauses must not follow the panel's time as now() does
	// exitProbe reads how the previous run ended from systemd and the journals (nil = the real host; tests replace it).
	exitProbe exitProbe
	// prevKilled: the previous run was ended by SIGKILL, so an inbound that was inside Apply then did not crash it.
	prevKilled bool
	bootID     string
	hopRej     map[string]string // inbound id -> why its hop range was refused (F12), rebuilt by every syncHops

	// L3 (l3.go): inbounds that may not run in this reconcile (id -> why), the failures already reported (one event per
	// distinct message), and whether the tunnel table and the WARP subnet rules were ever installed (their removal is sent once).
	blocked             map[string]string
	warpErr, tunErr     string
	resolverErr         string    // why DNS on the tunnel addresses does not work, as last logged
	resolverUp          bool      // it is served on some tunnel address
	resolverPorts       [2]uint16 // the pair its sockets were last on, tried first; zero = none yet
	resolverUsed        bool      // sockets or the DNS table may be there; false = it never served, nothing to remove
	tunV6               string    // the IPv6 fallback of the tunnel table last reported (hostctl.V6FallbackHost)
	warpRouteErr        string
	warpNoted           bool
	tunUsed, warpRouted bool
	torrentGuardErr     string
	torrentGuardActive  bool
	hostFirewallErr     string           // Last reported host-firewall sync failure; worker-owned.
	firewallGuardErr    string           // Last reported managed-UFW guard sync failure; worker-owned.
	relay               relayRuntime     // relay forwards (relay.go); worker-owned
	relayFwd            *relayfwd.Server // forwards whose exit is on another address family
	bridgeEntry         *nodebridge.Entry
	hostEntry           *nodebridge.Entry // the subscription host's: the panel is its only exit (subhost.go)
	hostControlEntry    *nodebridge.Entry
	hostAgentEntry      *nodebridge.Entry
	hostMu              sync.Mutex // sh, sm, rg
	sh                  hostState
	sm                  mirrorHost // the subscription mirror's site (sub_mirror_site.go)
	rg                  gateHost   // the router gate (router_gate.go)
	bridgeDialer        *nodebridge.Dialer
	bridgeSite          *bridgeSiteServer
	bridgeServeError    string
	bridgeInfo          atomic.Pointer[bridgeInfo] // what the stats goroutine may read of the worker-owned bridge state
	bridgeCertSequence  atomic.Uint64

	// Timing knobs; tests shorten them.
	statsEvery   time.Duration // 0 = NodeSettings.stats_interval_s
	backoffMin   time.Duration
	backoffMax   time.Duration
	renewEvery   time.Duration
	doctorFirst  time.Duration // 0 = 30 s after connect
	doctorEvery  time.Duration // 0 = 10 min
	mirrorEvery  time.Duration // 0 = 1 min: how often a mirror node asks for records
	mirrorAgain  time.Duration // 0 = 2 s: how soon it asks again when there are more
	prepWatch    time.Duration // 0 = 5 s: how often the kernel-module job's status file is read
	kmodWatch    time.Duration // 0 = 1 s: how often kmod-sync status is checked
	sweepEvery   time.Duration
	helloTimeout time.Duration // 0 = twice the dial timeout
	commitTick   time.Duration // update commit watch poll, default 2 s
	commitSettle time.Duration // connected this long before a new build may commit, default 10 s
	linkHoldFor  time.Duration // 0 = defaultLinkHold: how long the link is left alone after a failed attempt
	linkBusyWait time.Duration // 0 = linkBusyRecheck: how long the end of a held session is put off while it has work in flight
	heldFlush    time.Duration // 0 = heldFlushWait: how long the end of a held session waits for each of its flush and drain
	resetAfter   time.Duration // 0 = 1 min: a session that lived this long resets the reconnect delay

	linkPingEvery          time.Duration                                           // 0 = NodeSettings.keepalive_interval_s (20 s): how often the link is pinged
	linkPingTimeout        time.Duration                                           // 0 = NodeSettings.keepalive_timeout_s (45 s): how long a pong may take
	updateLinkIdle         time.Duration                                           // test seam; 0 = the updater's common no-data timeout
	bridgeFallbackAfter    time.Duration                                           // 0 = 60 s without an authenticated panel session
	bridgeFallbackAttempts int                                                     // 0 = three consecutive direct failures
	bridgeProbeEvery       time.Duration                                           // 0 = 10 min between direct-path probes while on a bridge
	bridgeProbeTimeout     time.Duration                                           // 0 = dial timeout
	bridgeWait             func(context.Context, time.Duration) bool               // deterministic seam for fallback/probe timing tests
	directDialContext      func(context.Context, string, string) (net.Conn, error) // test seam for direct control-path failures
	mirrorRoots            *x509.CertPool                                          // test seam: the roots of a mirror's panel; production uses the system's
	sessionFn              func(context.Context) error                             // test seam: the direct control session
	bridgedFn              func(context.Context, string) error                     // test seam: the control session through an entry's bridge
	panelEntryFn           func() string                                           // test seam: the entry whose bridge is up
	probeFn                func(context.Context) error                             // test seam: one probe of the current direct path

	busy atomic.Int32 // operations started by a session that ending it would cut short (goBusy)

	renewMu      sync.Mutex
	renewReply   chan *pb.RenewResponse // the link renewal waiting for its answer (identity.go), nil = none
	renewTimeout time.Duration          // 0 = 2 min: how long a link renewal waits for the answer
	renewRetry   time.Duration          // 0 = 20 s: how soon a link renewal that found no session is tried again
	renewWake    chan struct{}          // ends renewLoop's wait: a session on the previous certificate is up

	certRefusals atomic.Int32 // refusals of the node certificate since the last session (identity_previous.go)
}

const (
	// defaultLinkHold is how long the link is left alone after a link attempt failed before it was established. The agent
	// runs over mTLS meanwhile; an mTLS session that the panel offers the link on ends when the period is over, so the
	// link is dialled again, and a failing link costs at most one attempt per period.
	defaultLinkHold = 10 * time.Minute
	// linkBusyRecheck is how long the end of a held session is put off while an operation is in flight on it.
	linkBusyRecheck = 30 * time.Second
	// heldFlushWait is how long ending a held session waits for the queued messages to be written, and then for the panel
	// to finish the stream.
	heldFlushWait = 3 * time.Second
)

// linkWait is how long the link must still be left alone after a failed attempt; zero or less means it may be tried now.
func (a *Agent) linkWait() time.Duration {
	if t := a.linkRetryAt.Load(); t != nil {
		return time.Until(*t)
	}
	return 0
}

// goBusy runs f in its own goroutine and counts it as work in flight, which a held session is not ended in the middle of.
func (a *Agent) goBusy(f func()) {
	a.busy.Add(1)
	go func() {
		defer a.busy.Add(-1)
		f()
	}()
}

// holdBusy reports whether ending s now would cut something short: an operation started by a command, a log stream,
// a retire or a re-exec (the last two answer and drain on the stream).
func (s *session) holdBusy() bool {
	s.mu.Lock()
	logs := len(s.logs)
	s.mu.Unlock()
	return s.a.busy.Load() > 0 || logs > 0 || s.a.exiting.Load()
}

// endHeldSession ends the mTLS session s after wait, once the failed link may be tried again, the way a session ends
// when its context is cancelled; expired tells the receive loop that this was the reason. Work in flight postpones it.
func (a *Agent) endHeldSession(s *session, wait time.Duration, expired *atomic.Bool) {
	recheck := a.linkBusyWait
	if recheck == 0 {
		recheck = linkBusyRecheck
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if !s.tryBeginRouteSwitch() {
			t.Reset(recheck)
			continue
		}
		a.log.Info("agent link hold over; retrying the link")
		expired.Store(true)
		a.finishRouteSwitch(s)
		return
	}
}

// endChangedRoute waits for a saved route change and then for a gap in session work.
// Reading the persisted preference here also picks up a metadata write retried after a transient failure.
func (a *Agent) endChangedRoute(s *session) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	linkChanged := false
	tlsStream, isMTLS := s.stream.(*connectAgentTransport)
	for {
		if (linkChanged || isMTLS && a.subHostAccess() != tlsStream.routeAccess) && s.tryBeginRouteSwitch() {
			a.finishRouteSwitch(s)
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.routeWake:
			linkChanged = true
		case <-t.C:
		}
	}
}

func (s *session) tryBeginRouteSwitch() bool {
	s.switchMu.Lock()
	defer s.switchMu.Unlock()
	if s.ctx.Err() != nil || s.routeSwitch.Load() || s.holdBusy() || s.workerJobs.Load() != 0 {
		return false
	}
	s.routeSwitch.Store(true)
	return true
}

func (a *Agent) finishRouteSwitch(s *session) {
	// Drain the last operation's replies before cancelling. If the panel stopped reading and Send holds
	// the writer lock, cancel after both waits at most so the writer and the drain can unwind.
	wait := a.heldFlush
	if wait == 0 {
		wait = heldFlushWait
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.flush(wait)
		s.drain(wait)
	}()
	select {
	case <-done:
	case <-time.After(2 * wait):
	}
	s.cancel()
}

// held remembers what was last handed to an engine so unchanged inbounds are not re-applied.
type held struct {
	spec    string // statehash.Spec
	creds   string // statehash.Creds of the ACTIVE credentials
	place   uint32 // Agent.place of the inbound when it was applied
	expired int    // credentials withheld because their term ended
	res     *pb.InboundResult
}

// New loads the identity from cfg.StateDir and builds the engines. The panel is not contacted.
// Returns ErrNotEnrolled when `enroll` has not been run.
func New(cfg Config, engines map[string]engine.Factory, host hostctl.Host) (*Agent, error) {
	if cfg.LinkURL != "" {
		if _, err := parseLinkBase(cfg.LinkURL); err != nil {
			return nil, fmt.Errorf("link URL: %w", err)
		}
	}
	if cfg.Version == "" {
		cfg.Version = buildinfo.Version
	}
	if cfg.Built == 0 {
		cfg.Built = buildinfo.BuiltUnix()
	}
	if cfg.MaxPending <= 0 {
		cfg.MaxPending = 2160
	}
	if cfg.MaxPendingBytes <= 0 {
		cfg.MaxPendingBytes = 32 << 20
	}
	if stateful, ok := host.(hostctl.StateDirSetter); ok {
		stateful.SetStateDir(cfg.StateDir)
	}
	id, err := loadIdentity(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	site, siteErr := decoy.OpenSite(cfg.StateDir)
	if siteErr != nil {
		site = decoy.BuiltinSite(cfg.StateDir)
	}
	configLink := cfg.LinkURL
	if id.meta.Link != "" { // enrolled over the link: that address is the only way to the panel
		if _, err := parseLinkBase(id.meta.Link); err != nil {
			return nil, fmt.Errorf("%s link: %w", fileMeta, err)
		}
		cfg.LinkURL = id.meta.Link
	}
	inst := make([]byte, 16)
	_, _ = rand.Read(inst)

	inner := slog.Default().Handler()
	if cfg.Log != nil {
		inner = cfg.Log.Handler()
	}
	ring := newLogRing()
	journal := newJournal()
	dbg := newDebugState(cfg.Level, time.Now)
	a := &Agent{
		cfg: cfg, configLink: configLink, startedAt: time.Now(), bootID: hostBootID(), ring: ring, journal: journal, debug: dbg, host: host, meta: id.meta,
		decoySite:     site,
		nets:          nets.New(0),
		networkWake:   make(chan struct{}, 1),
		blocklistWake: make(chan struct{}, 1), blocklistAfter: time.After,
		health: resolverHealth{wake: make(chan struct{}, 1), told: make(chan struct{})}, resolverAfter: time.After,
		osStatusWake:  make(chan struct{}, 1),
		osJobWake:     make(chan struct{}, 1),
		osStatusDelay: osStatusConnectDelay,
		log:           slog.New(&ringHandler{ring: ring, journal: journal, dbg: dbg, inner: inner}),
		engines:       map[string]engine.Engine{},
		torrentEvents: map[string]time.Time{},
		torrentUTPSyn: map[string]*torrentUTPSynWindow{},
		instanceID:    hex.EncodeToString(inst),
		out:           newOutbox(cfg.MaxPending, cfg.MaxPendingBytes),
		jobs:          make(chan job, 256),
		model:         newModel(),
		held:          map[string]*held{},
		revivals:      map[string]*revival{},
		clock:         time.Now,
		linkVolumes:   map[linkCounterKey]linkCounterVolume{},
		linkWindow:    defaultLinkCounterWindow,
		backoffMin:    time.Second, backoffMax: time.Minute,
		renewEvery: time.Hour, sweepEvery: 30 * time.Second, renewWake: make(chan struct{}, 1),
		commitTick: commitTick, commitSettle: commitSettle, upd: cfg.Updater,
	}
	reader := cfg.OSUpdateReader
	if reader == nil {
		reader = osupdate.NewReader()
	}
	if reader.StateDir == "" {
		reader.StateDir = cfg.StateDir
	}
	reader.Now = a.now
	a.osUpdateMonitor = osupdate.NewMonitor(reader)
	if siteErr != nil {
		a.log.Warn("persisted decoy site ignored", "code", "decoy_state_invalid", "err", siteErr)
	}
	a.id.Store(id)
	a.mirror = openSubMirror(cfg.StateDir, a.log, a.now)
	a.bridgeEntry = nodebridge.NewEntry()
	a.bridgeEntry.SetLogger(a.log.With("source", "bridge"))
	a.hostEntry = nodebridge.NewEntry()
	a.hostEntry.SetLogger(a.log.With("source", "sub-host"))
	a.hostControlEntry = nodebridge.NewEntry()
	a.hostControlEntry.SetLogger(a.log.With("source", "sub-host-control"))
	a.hostAgentEntry = nodebridge.NewEntry()
	a.hostAgentEntry.SetLogger(a.log.With("source", "sub-host-agent"))
	a.relayFwd = relayfwd.New()
	a.relayFwd.SetLogger(a.log.With("source", "relayfwd"))
	a.bridgeDialer = nodebridge.NewDialer(func() nodebridge.DialIdentity {
		current := a.id.Load()
		if current == nil || len(current.cert.Certificate) == 0 {
			return nodebridge.DialIdentity{}
		}
		key, _ := current.cert.PrivateKey.(*ecdsa.PrivateKey)
		return nodebridge.DialIdentity{NodeID: a.meta.NodeID, CertificateDER: append([]byte(nil), current.cert.Certificate[0]...), PrivateKey: key}
	})
	a.bridgeDialer.SetClock(a.now)
	a.settings.Store(&pb.NodeSettings{})

	userLimits := ratelimit.NewRegistry() // one per agent: a person's hysteria2 and vless credentials share their bucket
	for proto, f := range engines {
		e, err := f(engine.Env{
			UserLimits: userLimits,
			Log:        a.log.With("source", proto),
			Event:      a.engineEvent,
			Certs:      cfg.Certs,
			Egress:     a.egress,
			DNS:        a.DNS,
			Masquerade: a.masquerade,
			Now:        a.now,
			Nets:       a.nets,

			SharedListener: a.sharedListener,
		})
		if err != nil {
			a.closeEngines()
			return nil, fmt.Errorf("engine %s: %w", proto, err)
		}
		if e.Protocol() != proto {
			a.closeEngines()
			return nil, fmt.Errorf("engine registered as %q reports protocol %q", proto, e.Protocol())
		}
		a.engines[proto] = e
		a.protocols = append(a.protocols, proto)
	}
	sort.Strings(a.protocols)
	a.kernelDebug = newKernelDebugEnvironment(cfg.kernelDebugOpts)
	a.resetKernelDebugAtStart()
	doctorEnv := a.doctorEnv()
	a.doc = doctor.New(doctorEnv)
	a.doctorRun = doctorEnv.Run
	return a, nil
}

// DNS returns the resolvers from NodeSettings (empty = engine default). Engines call it per use.
func (a *Agent) DNS() []string {
	return append([]string(nil), a.settings.Load().DnsResolvers...)
}

func (a *Agent) egress(name string) (engine.Egress, error) {
	if a.cfg.Egress == nil {
		return nil, errors.New("no egress configured")
	}
	return a.cfg.Egress(name)
}

func (a *Agent) masquerade(inboundID string) http.Handler {
	var site http.Handler
	if a.cfg.Masquerade != nil {
		site = a.cfg.Masquerade(inboundID)
	} else {
		site = a.decoySite.Handler()
	}
	site = a.bridgeEntry.Handler(site)
	if a.hostEntry != nil {
		site = a.subHostHandler(site)
	}
	return site
}

// now is the agent clock corrected by the offset measured at Hello.
func (a *Agent) now() time.Time { return time.Now().Add(time.Duration(a.offset.Load()) * time.Second) }

// offsetNow is the panel clock minus the local clock as of now, in seconds: the offset measured at Hello, moved by how far
// the wall clock has jumped against the monotonic clock since (an NTP step on the node). The doctor's time_sync judges this.
// The agent's own clock (now) keeps the Hello offset: it stamps events and statistics the panel orders by its own time.
func (a *Agent) offsetNow() int64 {
	off, at := a.offset.Load(), a.offsetAt.Load()
	if at == nil {
		return off
	}
	elapsed := a.elapsed
	if elapsed == nil {
		elapsed = wallAndMonoSince
	}
	wall, mono := elapsed(*at)
	return jumpedOffset(off, wall, mono)
}

// panelTime puts a time of the host's clock on the panel's clock. The age is by the monotonic clock where t carries it, so
// neither an offset measured anew nor a step of the host's clock moves it. A handshake of the kernel carries none: one from
// before a step is off by the step until the next.
func (a *Agent) panelTime(t time.Time) time.Time {
	now := time.Now()
	return now.Add(time.Duration(a.offsetNow())*time.Second - now.Sub(t))
}

func wallAndMonoSince(at time.Time) (wall, mono time.Duration) {
	now := time.Now()
	return now.Round(0).Sub(at.Round(0)), now.Sub(at) // Round(0) drops the monotonic reading: wall difference only
}

// jumpedOffset moves an offset measured wallElapsed/monoElapsed ago by the wall clock's jump over that time. The panel
// clock is the reference: when the local clock steps forward by d, panel minus local shrinks by d.
func jumpedOffset(off int64, wallElapsed, monoElapsed time.Duration) int64 {
	return off - int64(math.Round((wallElapsed - monoElapsed).Seconds()))
}

func (a *Agent) knows(protocol string) bool { _, ok := a.engines[protocol]; return ok }

func (a *Agent) closeEngines() {
	a.closeOnce.Do(func() {
		a.debug.shutdown()
		if a.bridgeEntry != nil {
			a.bridgeEntry.Close()
		}
		a.hostMu.Lock()
		a.stopHost("")
		a.stopMirror("")
		a.stopGate("")
		a.hostMu.Unlock()
		a.hostTeardown()
		if a.hostEntry != nil {
			a.hostEntry.Close()
			a.hostControlEntry.Close()
			a.hostAgentEntry.Close()
		}
		if a.relayFwd != nil {
			a.relayFwd.Close()
		}
		if a.bridgeDialer != nil {
			a.bridgeDialer.Close()
		}
		if a.bridgeSite != nil {
			a.bridgeSite.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, p := range a.protocols {
			if err := a.engines[p].Close(ctx); err != nil {
				a.log.Warn("engine close", "code", "engine_close_failed", "protocol", p, "err", err)
			}
		}
		a.closeFronts()
	})
}

// Run blocks until ctx is cancelled (returns nil) or the panel retires the node (returns ErrRetired).
// On a normal stop the engines are closed but host state (hop rules, sysctl) is left in place so the node
// keeps its baseline across an agent restart.
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	a.cancel = cancel
	a.runCtx = ctx
	defer cancel(nil)
	defer a.debug.shutdown() // the capture lives in this process only: the level goes back to what it was

	if a.startUpdate(ctx) { // a rollback decided at start replaces this process before anything runs
		return context.Cause(ctx)
	}
	a.announceStart(ctx)
	if cleaner, ok := a.host.(hostctl.UDPCountCleaner); ok {
		if err := cleaner.CleanupUDPCount(ctx); err != nil {
			a.log.Warn("stale UDP check table not removed", "code", "udp_check_cleanup_failed", "err", err)
		}
	}
	if err := a.nftNote(a.host.ApplyBaseline(ctx)); err != nil {
		a.log.Warn("host baseline not fully applied", "code", "host_baseline_failed", "err", err)
	}
	a.restore(ctx)
	a.warm = true

	var wg sync.WaitGroup
	loops := []func(context.Context){a.worker, a.collectLoop, a.renewLoop, a.sweepLoop, a.networkTableLoop, a.osStatusLoop, a.subMirrorSweepLoop}
	if a.cfg.Warp != nil {
		loops = append(loops, a.cfg.Warp.Run)
	}
	if a.cfg.SetBlocklist != nil {
		loops = append(loops, a.blocklistLoop)
	}
	if a.cfg.AwgPrepare != nil {
		loops = append(loops, a.prepareLoop)
	}
	if a.cfg.OSUpdate != nil {
		a.cfg.OSUpdate.SetSettled(a.osSettled)
		loops = append(loops, a.osUpdateLoop)
	}
	if a.cfg.AwgKmod != nil {
		loops = append(loops, a.awgKmodLoop)
	}
	for _, f := range loops {
		wg.Add(1)
		go func() { defer wg.Done(); f(ctx) }()
	}
	a.connectLoop(ctx)
	cause := context.Cause(ctx)
	cancel(cause)
	wg.Wait()
	a.closeEngines()
	a.markCleanExit() // a crash or a kill never gets here: the next start reads the missing marker as an unclean end
	if errors.Is(cause, ErrRetired) {
		return ErrRetired
	}
	if errors.Is(cause, errExec) {
		return cause
	}
	return nil
}

// restore applies the persisted state so engines come back after a restart without the panel.
func (a *Agent) restore(ctx context.Context) {
	// If the agent restarts before an unsaved apply reaches disk, this restores the older state. On reconnect, a Hello
	// state-hash mismatch makes the panel send a full correction.
	a.loadApplyMarkers()
	m, err := loadState(a.cfg.StateDir, a.knows)
	if err != nil {
		var partial *partialStateError
		if errors.As(err, &partial) {
			a.log.Warn("persisted state has invalid items", "code", "persisted_state_partial", "err", err)
		} else {
			a.log.Warn("persisted state ignored", "code", "persisted_state_invalid", "err", err)
		}
	}
	a.loadResolverGiven()
	if m.settings != nil {
		a.keepResolverGiven(m.settings)
		a.settings.Store(m.settings)
		a.configureNetworks(m.settings)
	}
	a.kickResolverHealth() // also with no settings saved: the mark alone puts a node on standby
	a.startAwgKmod(ctx, m)
	// A subscription host freshly installed over SSH has its role in agent.json and no state yet: it must route at once,
	// since its first session runs through the role it serves. A mirror's role is kept apart from the state too.
	if m.revision == 0 && len(m.inbounds) == 0 && len(m.relays) == 0 && m.bridgeServe == nil && len(m.bridgeDials) == 0 && !a.ownFront() {
		return
	}
	a.syncOwnedIPv6(ctx) // the addresses come back with the agent, without the panel
	results := a.reconcile(ctx, m, nil)
	a.setModel(m)
	failed := 0
	for _, r := range results {
		if r.Error != "" {
			failed++
		}
	}
	a.log.Info("restored persisted state", "revision", m.revision, "inbounds", len(m.inbounds), "failed", failed)
}

func (a *Agent) snapshotModel() *model {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

func (a *Agent) setModel(m *model) {
	a.mu.Lock()
	a.model = m
	a.mu.Unlock()
}

// persistModel saves the current model. A retry does nothing unless the last applied model is known to be unsaved.
// Saving while holding mu keeps the persisted snapshot and stateUnsaved flag in step with model replacements.
func (a *Agent) persistModel(m *model, retryOnly bool) {
	a.mu.Lock()
	if m == nil || a.model != m {
		m = a.model
	}
	if retryOnly && !a.stateUnsaved {
		a.mu.Unlock()
		return
	}
	err := saveState(a.cfg.StateDir, m)
	wasUnsaved := a.stateUnsaved
	if err != nil {
		a.stateUnsaved = true
	} else {
		a.stateUnsaved = false
	}
	a.mu.Unlock()

	if err != nil {
		if !wasUnsaved {
			a.log.Error("could not persist the applied state", "code", "persisted_state_write_failed", "err", err)
		}
		return
	}
	if wasUnsaved {
		a.log.Info("applied state persisted", "revision", m.revision)
	}
	if len(a.crashesGone) != 0 {
		a.forgetCrash(slices.DeleteFunc(a.crashesGone, func(id string) bool { return m.inbounds[id] != nil })...) // one that came back keeps it
		a.crashesGone = nil
	}
}

func (a *Agent) stateNeedsPersist() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stateUnsaved
}

// ---------------------------------------------------------------------------------------------------
// Connection loop

// panelPath is the connect loop's memory of how the panel is reached: directly (mTLS or the link), or through the bridge of an entry
// node (reverse relay, plan section 6). The loop owns it; the probe goroutine of a bridge session uses it only while that session
// runs, and the loop reads it again after the goroutine is gone.
type panelPath struct {
	failures int       // direct attempts in a row that gave no healthy session
	since    time.Time // the end of the last established session; the start of the loop before the first one
	onBridge bool      // sessions run through a bridge until two direct probes pass in a row (or the bridge goes away)
	probeAt  time.Time // on a bridge: when the direct path is probed next, kept across the bridge sessions of one stay
	passed   int       // on a bridge: direct probes that passed in a row
	flaps    int       // returns to the direct path that failed in a row; each doubles the probe interval
	trial    bool      // the running direct session is a return from a bridge: if it is not healthy, straight back
}

const (
	bridgeProbesToReturn = 2
	bridgeMaxProbeGap    = time.Hour
)

func (a *Agent) connectLoop(ctx context.Context) {
	delay := a.backoffMin
	path := &panelPath{since: time.Now()}
	for ctx.Err() == nil {
		a.tryOtherIdentity()
		via := a.choosePanelPath(path)
		started := time.Now()
		epoch := a.sessionEpoch.Load()
		a.sessionAckAt = time.Time{}
		var err error
		switch {
		case via != "":
			err = a.bridgeSession(ctx, via, path)
		case a.sessionFn != nil:
			err = a.sessionFn(ctx)
		default:
			err = a.session(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		endedAt := time.Now()
		lived := endedAt.Sub(started)
		established := a.sessionEpoch.Load() != epoch
		// A session that authenticated but died within a couple of minutes is not a working path: a filter that lets the handshake
		// through and freezes the flow after a few KiB gives exactly this. Counting it as a success would hold the agent on a
		// direct path that never stays up.
		healthy := established && a.sessionHealthy()
		if errors.Is(err, errReturnDirect) {
			a.log.Info("the panel is reachable directly again; leaving the bridge", "code", "agent_panel_direct_back", "via", via)
			path.onBridge, path.failures, path.since, path.trial = false, 0, endedAt, true
			delay = a.backoffMin
			continue
		}
		switch {
		case via != "":
			if !established {
				// The bridge carried no session either. The direct path gets its turn, and the backoff below keeps growing:
				// a panel that is down for both must not be hammered at the minimum delay.
				path.onBridge, path.failures, path.since = false, 0, endedAt
			}
		case errors.Is(err, errSwitchTransport):
			// A mTLS session that only found out the panel offers the link: no verdict on the path.
		case healthy:
			path.failures, path.since, path.flaps, path.trial = 0, endedAt, 0, false
		case established:
			path.since = endedAt
			path.failures++
			a.returnFailed(path)
		case errors.Is(err, errLinkNotEstablished) && !a.linkOnly():
			// The link failed and mTLS follows at once: not a failure of the direct path yet.
		default:
			path.failures++
			a.returnFailed(path)
		}
		if lived >= a.backoffResetAfter() {
			delay = a.backoffMin // also when the loop goes on below without a wait: a long session ended
		}
		if errors.Is(err, errSwitchTransport) {
			continue
		}
		if errors.Is(err, errLinkNotEstablished) && !a.linkOnly() {
			// session() has noted the failure, so the next session is mTLS until the hold period is over: no backoff
			// wait, and none of the growth it would add to the delay of later real failures.
			a.log.Warn("agent link failed; falling back to mTLS", "code", "agent_link_fallback", "err", err)
			continue
		}
		due := false
		if via == "" && !path.onBridge {
			due = a.bridgeFallbackDue(path.failures, path.since, endedAt)
			if due && a.panelBridgeEntry() != "" {
				continue
			}
		}
		var wait time.Duration
		wait, delay = backoffStep(delay, lived, a.backoffMin, a.backoffMax)
		if via == "" && !path.onBridge {
			if !due {
				wait = min(wait, max(time.Duration(0), path.since.Add(a.bridgeFallbackDelay()).Sub(endedAt)))
			} else if a.hasPanelBridgeDesired() {
				wait = min(wait, time.Second)
			}
		}
		a.log.Warn("panel connection lost", "code", "panel_connection_lost", "err", err, "lived", lived.Round(time.Second), "retry_in", wait.Round(10*time.Millisecond))
		sleepCtx(ctx, wait)
	}
}

// returnFailed is called when a direct session did not hold: if it was a return from a bridge, the agent goes straight back to the
// bridge it left (it is still up, or the loop would be on the direct path anyway), and the next return waits twice as long.
func (a *Agent) returnFailed(p *panelPath) {
	if !p.trial {
		return
	}
	p.trial = false
	p.flaps++
	p.failures = max(p.failures, a.bridgeFallbackFailureLimit())
}

// choosePanelPath returns the entry node whose bridge the next session goes through, or "" for the direct path.
func (a *Agent) choosePanelPath(p *panelPath) string {
	now := time.Now()
	if p.onBridge {
		if via := a.panelBridgeEntry(); via != "" { // the bridge may have changed hands: any entry that is up will do
			return via
		}
		// Every bridge is gone: direct again, the counters start afresh.
		p.onBridge, p.failures, p.since = false, 0, now
		return ""
	}
	if !a.bridgeFallbackDue(p.failures, p.since, now) {
		return ""
	}
	via := a.panelBridgeEntry()
	if via == "" {
		return ""
	}
	p.onBridge, p.passed = true, 0
	p.probeAt = now.Add(a.bridgeProbeDelay(p.flaps))
	a.log.Warn("the panel is not reachable directly; the control session goes through the bridge of an entry node",
		"code", "agent_panel_via_bridge", "via", via, "failures", p.failures)
	return via
}

func (a *Agent) bridgeFallbackDue(directFailures int, noSessionSince, now time.Time) bool {
	return directFailures >= a.bridgeFallbackFailureLimit() || !now.Before(noSessionSince.Add(a.bridgeFallbackDelay()))
}

func (a *Agent) bridgeFallbackDelay() time.Duration {
	if a.bridgeFallbackAfter > 0 {
		return a.bridgeFallbackAfter
	}
	return time.Minute
}

func (a *Agent) bridgeFallbackFailureLimit() int {
	if a.bridgeFallbackAttempts > 0 {
		return a.bridgeFallbackAttempts
	}
	return 3
}

// healthyAfter is how long an authenticated session must live to count as proof that the path works.
func (a *Agent) healthyAfter() time.Duration { return 2 * a.backoffResetAfter() }

// sessionHealthy uses the captured transport lifetime, never the time spent waiting for teardown.
func (a *Agent) sessionHealthy() bool {
	if a.sessionAckAt.IsZero() || a.sessionEndedAt == nil {
		return false
	}
	end := a.sessionEndedAt.Load()
	return end != nil && end.Sub(a.sessionAckAt) >= a.healthyAfter()
}

func (a *Agent) bridgeProbeInterval() time.Duration {
	if a.bridgeProbeEvery > 0 {
		return a.bridgeProbeEvery
	}
	return 10 * time.Minute
}

// bridgeProbeDelay is the gap to the next direct probe: ten minutes, doubled for every failed return in a row (up to an hour), and
// spread by +-20% so that the exits that went to a bridge together do not probe together. An explicit test interval is exact.
func (a *Agent) bridgeProbeDelay(flaps int) time.Duration {
	base := a.bridgeProbeInterval()
	d := min(base<<min(flaps, 3), max(base, bridgeMaxProbeGap))
	if a.bridgeProbeEvery > 0 {
		return d
	}
	return jitter(d)
}

func (a *Agent) bridgeProbeDeadline() time.Duration {
	if a.bridgeProbeTimeout > 0 {
		return a.bridgeProbeTimeout
	}
	return dialTimeout(a.settings.Load())
}

func (a *Agent) waitBridgeProbe(ctx context.Context, d time.Duration) bool {
	if a.bridgeWait != nil {
		return a.bridgeWait(ctx, d)
	}
	sleepCtx(ctx, d)
	return ctx.Err() == nil
}

func (a *Agent) hasPanelBridgeDesired() bool {
	m := a.snapshotModel()
	if m == nil {
		return false
	}
	for _, dial := range m.bridgeDials {
		if dial.PanelVia {
			return true
		}
	}
	return false
}

func (a *Agent) panelBridgeEntry() string {
	if a.panelEntryFn != nil {
		return a.panelEntryFn()
	}
	if a.bridgeDialer == nil {
		return ""
	}
	m := a.snapshotModel()
	if m == nil {
		return ""
	}
	states := make(map[string]nodebridge.DialState)
	for _, state := range a.bridgeDialer.States() {
		states[state.PeerNodeID] = state
	}
	entries := make([]string, 0, len(m.bridgeDials))
	for _, dial := range m.bridgeDials {
		if dial.PanelVia {
			entries = append(entries, dial.EntryNodeID)
		}
	}
	sort.Strings(entries)
	for _, id := range entries {
		if state := states[id]; state.Conns > 0 {
			return id
		}
	}
	return ""
}

// bridgeSession runs one control session through the bridge of entryNodeID and, while it runs, probes the direct path on the
// schedule kept in p (so a reconnect through the bridge does not restart the ten minutes). Two probes in a row that pass end the
// session with errReturnDirect.
func (a *Agent) bridgeSession(ctx context.Context, entryNodeID string, p *panelPath) error {
	sctx, cancel := context.WithCancel(ctx)
	var recovered atomic.Bool
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		for {
			if d := time.Until(p.probeAt); d > 0 && !a.waitBridgeProbe(sctx, d) {
				return
			}
			if sctx.Err() != nil {
				return
			}
			err := a.probeDirectPanel(sctx)
			p.probeAt = time.Now().Add(a.bridgeProbeDelay(p.flaps))
			if err != nil {
				p.passed = 0
				continue
			}
			p.passed++
			if p.passed >= bridgeProbesToReturn {
				recovered.Store(true)
				cancel()
				return
			}
		}
	}()
	err := a.sessionViaBridge(sctx, entryNodeID)
	cancel()
	<-probeDone
	if recovered.Load() {
		return errReturnDirect
	}
	return err
}

func (a *Agent) sessionViaBridge(ctx context.Context, entryNodeID string) error {
	if a.bridgedFn != nil {
		return a.bridgedFn(ctx, entryNodeID)
	}
	if a.linkOnly() {
		return a.linkNodeSession(ctx, entryNodeID)
	}
	if a.subHostAccess() == nil && a.linkURL() != "" && a.linkAdvertised.Load() && a.linkWait() <= 0 {
		err := a.linkSessionVia(ctx, entryNodeID)
		if !errors.Is(err, errLinkNotEstablished) || ctx.Err() != nil {
			return err
		}
		hold := a.linkHoldFor
		if hold == 0 {
			hold = defaultLinkHold
		}
		retry := a.now().Add(hold)
		a.linkRetryAt.Store(&retry)
	}
	return a.mtlsSessionVia(ctx, entryNodeID)
}

// probeDirectPanel probes the direct path once. A link node with a new address probes that first, within a
// bridgeProbeDeadline of its own, and then, when it did not answer, the current address within another: a new address
// that does not answer cannot eat the time of the current one, which would keep the node on the bridge. Each budget is
// dial_timeout (15 s by default), and a link handshake stops at linkHandshakeTimeout (10 s) anyway: by default a probe
// of a link node with a new address takes at most 2 × 10 s = 20 s, any other probe at most 15 s, and probes run
// 10 minutes apart or more.
func (a *Agent) probeDirectPanel(ctx context.Context) error {
	if next := a.nextLink(); next != "" {
		// A bridged node whose current link is gone comes back over the new address: the session that follows tries
		// it first (session) and commits it after its HelloAck, like any session over a new address.
		nctx, stop := context.WithTimeout(ctx, a.bridgeProbeDeadline())
		err := a.probeLink(nctx, next)
		stop()
		if err == nil {
			a.nextAnswered.Store(true)
			return nil
		}
	}
	ctx, stop := context.WithTimeout(ctx, a.bridgeProbeDeadline())
	defer stop()
	if a.probeFn != nil {
		return a.probeFn(ctx)
	}
	if a.linkOnly() || (a.linkURL() != "" && a.linkAdvertised.Load() && a.linkWait() <= 0) {
		return a.probeLink(ctx, a.linkURL())
	}
	host, _, err := net.SplitHostPort(a.meta.Panel)
	if err != nil || host == "" {
		return errors.New("panel address unavailable")
	}
	address, config := a.meta.Panel, a.mtlsConfig()
	dialer := (&net.Dialer{Timeout: a.bridgeProbeDeadline(), KeepAlive: 30 * time.Second}).DialContext
	if a.directDialContext != nil {
		dialer = a.directDialContext
	}
	conn, err := dialer(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return err
	}
	if !a.linkOnly() && tlsConn.ConnectionState().NegotiatedProtocol != "h2" {
		return errors.New("panel did not negotiate h2")
	}
	return nil
}

// probeLink opens the signed link at the link base address raw and closes it at once: the panel answers there.
func (a *Agent) probeLink(ctx context.Context, raw string) error {
	stream, cleanup, err := a.dialLinkBase(ctx, raw, "")
	if err != nil {
		return err
	}
	_ = stream.Close()
	if cleanup != nil {
		cleanup()
	}
	return nil
}

func (a *Agent) backoffResetAfter() time.Duration {
	if a.resetAfter == 0 {
		return time.Minute
	}
	return a.resetAfter
}

var errSwitchTransport = errors.New("switch to advertised agent link")
var errLinkNotEstablished = errors.New("agent link session did not establish")
var errReturnDirect = errors.New("two direct path probes succeeded")

// backoffStep implements "1 s -> 60 s, factor 2, +-20% jitter, reset once a stream has lived 60 s".
// delay is the nominal delay for this wait; it returns the jittered wait and the nominal delay for the next.
func backoffStep(delay, lived, lo, hi time.Duration) (wait, next time.Duration) {
	if lived >= time.Minute {
		delay = lo
	}
	return jitter(delay), min(delay*2, hi)
}

func jitter(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*mrand.Float64()))
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func secs(v uint32, def time.Duration) time.Duration {
	if v == 0 {
		return def
	}
	return time.Duration(v) * time.Second
}

func durOr(v, def time.Duration) time.Duration {
	if v == 0 {
		return def
	}
	return v
}

func dialTimeout(st *pb.NodeSettings) time.Duration {
	return secs(st.GetDialTimeoutS(), 15*time.Second)
}

type ctlMsg struct {
	m    *pb.ConnectRequest
	done chan bool // reports whether the writer sent the message; optional
}

type agentTransport interface {
	Context() context.Context
	Send(*pb.ConnectRequest) error
	Receive() (*pb.ConnectResponse, error)
	CloseSend() error
	Close() error
}

type connectAgentTransport struct {
	ctx           context.Context
	stream        *connect.BidiStreamForClient[pb.ConnectRequest, pb.ConnectResponse]
	client        *http.Client
	hosted        bool
	routeAccess   *pb.SubHostAccess // saved preference at the start of this attempt
	sendOnce      sync.Once
	closeOnce     sync.Once
	onEstablished func() error // runs once the HelloAck arrived (the previous panel address is then current again: panellink.go)
}

func (s *connectAgentTransport) Context() context.Context              { return s.ctx }
func (s *connectAgentTransport) Send(m *pb.ConnectRequest) error       { return s.stream.Send(m) }
func (s *connectAgentTransport) Receive() (*pb.ConnectResponse, error) { return s.stream.Receive() }
func (s *connectAgentTransport) CloseSend() error {
	var err error
	s.sendOnce.Do(func() { err = s.stream.CloseRequest() })
	return err
}
func (s *connectAgentTransport) Close() error {
	var err error
	s.closeOnce.Do(func() {
		_ = s.CloseSend()
		err = s.stream.CloseResponse()
	})
	return err
}

// session is one agent stream. Its writer goroutine is the only caller of stream.Send after Hello.
type session struct {
	a      *Agent
	ctx    context.Context
	cancel context.CancelFunc
	stream agentTransport
	ctl    chan ctlMsg
	wake   chan struct{}
	sent   uint64 // highest reliable seq written on this stream; writer goroutine only
	epoch  uint64 // sessionEpoch of its HelloAck

	recv chan struct{} // closed when the receive loop ends: the panel has finished the stream (or it died)

	sendMu     sync.Mutex // serialises stream.Send with drain's half-close
	halfClosed bool       // guarded by sendMu: drain ran, nothing more may be sent

	switchMu    sync.Mutex // serializes starting a route switch with dispatch starting new work
	routeSwitch atomic.Bool
	routeWake   chan struct{}
	// mirrorRecords hands the panel's answer to subMirrorSync: the receive loop does no disk work.
	mirrorRecords chan *pb.SubMirrorRecords
	workerJobs    atomic.Int32 // session jobs queued or running in the worker

	mu   sync.Mutex
	logs map[string]context.CancelFunc
}

func (s *session) subHostHTTPClient() *http.Client {
	if s != nil {
		if t, ok := s.stream.(*connectAgentTransport); ok && t.hosted {
			return t.client
		}
	}
	return nil
}

func (s *session) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// send queues a non-reliable message; it is dropped if the stream dies first.
func (s *session) send(m *pb.ConnectRequest) {
	select {
	case s.ctl <- ctlMsg{m: m}:
	case <-s.ctx.Done():
	}
}

// sendSync waits until the message was written, for at most timeout.
func (s *session) sendSync(m *pb.ConnectRequest, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	s.sendWait(ctx, m)
}

func (s *session) sendWait(ctx context.Context, m *pb.ConnectRequest) bool {
	done := make(chan bool, 1)
	select {
	case s.ctl <- ctlMsg{m: m, done: done}:
	case <-s.ctx.Done():
		return false
	case <-ctx.Done():
		return false
	}
	select {
	case written := <-done:
		return written
	case <-s.ctx.Done():
	case <-ctx.Done():
	}
	select {
	case written := <-done:
		return written
	default:
		return false
	}
}

// flush returns once everything queued by send before it was written (the queue is in order), for at most timeout.
func (s *session) flush(timeout time.Duration) { s.sendSync(nil, timeout) }

// drain half-closes our side (queued data still goes out, then END_STREAM) and waits, for at most timeout,
// for the panel to finish the stream. Cancelling the context right after a write could reset the stream
// before the last frame left the transport, and the panel would never see it.
//
// It waits for the receive loop to end, not for the session context: a late write failing after the half-close
// cancels that context at once, which would send the caller on (into a re-exec) before the panel read the frame
// it was waiting for. After the half-close the writer sends nothing more.
func (s *session) drain(timeout time.Duration) {
	s.sendMu.Lock()
	s.halfClosed = true
	_ = s.stream.CloseSend()
	s.sendMu.Unlock()
	select {
	case <-s.recv:
	case <-time.After(timeout):
	}
}

func (s *session) writer() {
	write := func(m *pb.ConnectRequest) bool {
		s.sendMu.Lock()
		defer s.sendMu.Unlock()
		if s.halfClosed {
			return false
		}
		if err := s.stream.Send(m); err != nil {
			s.cancel()
			return false
		}
		return true
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case c := <-s.ctl:
			ok := c.m == nil || write(c.m) // nil: a marker (flush), nothing to write
			if c.done != nil {
				c.done <- ok
			}
			if !ok {
				return
			}
		case <-s.wake:
			for _, m := range s.a.out.after(s.sent) {
				if !write(m) {
					return
				}
				s.sent = m.Seq
			}
		}
	}
}

// linkOnly reports an agent that enrolled over the link: it always dials the link (no mTLS, no hold period, whatever
// the panel advertises).
func (a *Agent) linkOnly() bool {
	a.metaMu.Lock()
	defer a.metaMu.Unlock()
	return a.meta.Link != ""
}

// session runs one panel session: every other turn a new link address the panel sent (panellink.go), and at once when
// a direct probe from the bridge reached it; after a turn on which the current link did not hold (did not establish, or
// ended before healthyAfter), the previous panel address (panellink.go); else the link or mTLS as before.
func (a *Agent) session(ctx context.Context) error {
	if a.linkOnly() {
		return a.linkNodeSession(ctx, "")
	}
	if next := a.nextLink(); next != "" && !a.triedNext {
		a.triedNext = true
		return a.nextLinkSession(ctx, next, "")
	}
	a.triedNext = false
	if a.subHostAccess() != nil {
		return a.mtlsSession(ctx, nil)
	}
	if a.linkURL() != "" && a.linkAdvertised.Load() && a.linkWait() <= 0 {
		err := a.linkSession(ctx, a.dialLink)
		if errors.Is(err, errLinkNotEstablished) && ctx.Err() == nil {
			hold := a.linkHoldFor
			if hold == 0 {
				hold = defaultLinkHold
			}
			retry := time.Now().Add(hold)
			a.linkRetryAt.Store(&retry)
		}
		return err
	}
	return a.mtlsSession(ctx, nil)
}

// mtlsSession gives the alternate route a turn if the preferred route fails before it proves healthy.
// Both attempts share the connect loop's backoff; merely receiving HelloAck does not reset it.
func (a *Agent) mtlsSession(ctx context.Context, onEstablished func() error) error {
	access := a.subHostAccess()
	try := func(route *pb.SubHostAccess) error {
		var established func() error
		if onEstablished != nil {
			established = func() error {
				if err := onEstablished(); err != nil {
					return err
				}
				onEstablished = nil // rollback already committed; don't commit it again on the alternate route
				return nil
			}
		}
		return a.mtlsSessionOnRoute(ctx, "", established, route, access)
	}
	if access == nil {
		return try(nil)
	}
	preferred, alternate := access, (*pb.SubHostAccess)(nil)
	if access.GetReturnDirect() {
		preferred, alternate = alternate, preferred
	}
	err := try(preferred)
	if ctx.Err() != nil || errors.Is(err, errSwitchTransport) || a.sessionHealthy() {
		return err
	}
	return try(alternate)
}

func (a *Agent) mtlsSessionVia(ctx context.Context, viaNodeID string) error {
	return a.mtlsSessionOnRoute(ctx, viaNodeID, nil, nil, a.subHostAccess())
}

func (a *Agent) mtlsSessionOnRoute(ctx context.Context, viaNodeID string, onEstablished func() error, access, preference *pb.SubHostAccess) error {
	sctx, cancel := context.WithCancel(ctx)
	st := a.settings.Load()
	client := newHTTPClient(a.mtlsConfig(), dialTimeout(st), &http.HTTP2Config{
		SendPingTimeout: secs(st.KeepaliveIntervalS, 20*time.Second),
		PingTimeout:     secs(st.KeepaliveTimeoutS, 45*time.Second),
	})
	defer client.CloseIdleConnections()
	if transport, ok := client.Transport.(*http.Transport); ok {
		if access != nil {
			transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return a.dialSubHostAccess(ctx, sctx, access)
			}
		} else if viaNodeID != "" {
			transport.DialContext = a.panelBridgeDial(viaNodeID)
		} else if a.directDialContext != nil {
			transport.DialContext = a.directDialContext
		}
	}

	stream := agentv1connect.NewAgentServiceClient(client, "https://"+a.meta.Panel,
		connect.WithReadMaxBytes(64<<20)).Connect(sctx)
	transport := &connectAgentTransport{ctx: sctx, stream: stream, client: client, hosted: access != nil,
		routeAccess: preference, onEstablished: onEstablished}
	err := a.runSession(cancel, transport, viaNodeID)
	if certRefused(err) {
		a.certRefusals.Add(1)
	}
	return err
}

// linkSession runs a session over the signed WebSocket link that dial opens.
func (a *Agent) linkSession(ctx context.Context, dial func(context.Context) (*websocketAgentTransport, func(), error)) error {
	return a.linkSessionOn(ctx, dial, "")
}

// linkSessionVia runs a link session through the panel bridge of entry node viaNodeID.
func (a *Agent) linkSessionVia(ctx context.Context, viaNodeID string) error {
	return a.linkSessionOn(ctx, func(ctx context.Context) (*websocketAgentTransport, func(), error) {
		return a.dialLinkVia(ctx, viaNodeID)
	}, viaNodeID)
}

func (a *Agent) linkSessionOn(ctx context.Context, dial func(context.Context) (*websocketAgentTransport, func(), error), viaNodeID string) error {
	sctx, cancel := context.WithCancel(ctx)
	stream, cleanup, err := dial(sctx)
	if err != nil {
		cancel()
		return fmt.Errorf("%w: %w", errLinkNotEstablished, err)
	}
	if cleanup != nil {
		defer cleanup()
	}
	st := a.settings.Load()
	dead := make(chan error, 1)
	go stream.keepalive(durOr(a.linkPingEvery, secs(st.KeepaliveIntervalS, 20*time.Second)), durOr(a.linkPingTimeout, secs(st.KeepaliveTimeoutS, 45*time.Second)), cancel, dead)
	err = a.runSession(cancel, stream, viaNodeID)
	select {
	case kerr := <-dead:
		err = kerr
	default:
	}
	if !stream.established {
		if err == nil {
			return errLinkNotEstablished
		}
		return fmt.Errorf("%w: %w", errLinkNotEstablished, err)
	}
	return err
}

func (a *Agent) runSession(cancel context.CancelFunc, stream agentTransport, viaNodeID string) error {
	ended := new(atomic.Pointer[time.Time])
	a.sessionEndedAt = ended
	a.sessionAckAt = time.Time{}
	markEnded := func() {
		if ended.Load() != nil {
			return
		}
		now := time.Now()
		ended.CompareAndSwap(nil, &now)
	}
	cancelTransport := cancel
	cancel = func() {
		markEnded()
		cancelTransport()
	}
	defer stream.Close()
	defer cancel()
	ctx := stream.Context()
	// Closing the transport on cancellation wakes a blocked receive for both HTTP/2 and WebSocket sessions.
	go func() {
		<-ctx.Done()
		markEnded()
		_ = stream.Close()
	}()

	if err := stream.Send(a.helloVia(ctx, viaNodeID)); err != nil {
		if errors.Is(err, io.EOF) { // the real error is on the response side
			if _, rerr := stream.Receive(); rerr != nil {
				err = rerr
			}
		}
		return fmt.Errorf("hello: %w", err)
	}
	wait := a.helloTimeout
	if wait == 0 {
		wait = 2 * dialTimeout(a.settings.Load())
	}
	timedOut := atomic.Bool{}
	timer := time.AfterFunc(wait, func() {
		timedOut.Store(true)
		cancel()
	}) // a panel that never answers must not hold us forever
	resp, err := stream.Receive()
	timer.Stop()
	if err != nil {
		if timedOut.Load() {
			err = errors.New("no HelloAck in time")
		}
		return fmt.Errorf("hello ack: %w", err)
	}
	ack := resp.GetHelloAck()
	if ack == nil {
		return errors.New("first panel message is not HelloAck")
	}
	a.sessionEpoch.Add(1)
	a.certRefusals.Store(0)
	a.sessionAckAt = time.Now()
	switch t := stream.(type) {
	case *websocketAgentTransport:
		t.established = true
		if t.onEstablished != nil {
			if err := t.onEstablished(); err != nil {
				return err
			}
		}
	case *connectAgentTransport:
		if t.onEstablished != nil {
			if err := t.onEstablished(); err != nil {
				return err
			}
		}
	}
	a.linkAdvertised.Store(ack.LinkSupported)
	token := ack.FetchToken
	a.fetchToken.Store(&token)
	if a.onHelloAck(ack) {
		// The panel sent a new link address: the next session tries it. This one has not started: no job ran, and what
		// the HelloAck did not ack stays queued for the next session.
		cancel()
		_ = stream.Close()
		return errSwitchTransport
	}
	_, isConnect := stream.(*connectAgentTransport)
	var holdFor time.Duration // > 0: this mTLS session stays although the panel offers the link, for this long
	if isConnect && a.subHostAccess() == nil && a.linkURL() != "" && ack.LinkSupported {
		if holdFor = a.linkWait(); holdFor <= 0 {
			// This mTLS stream only discovered link support. Close it so the reconnect loop can choose the link.
			cancel()
			_ = stream.Close()
			return errSwitchTransport
		}
	}
	var holdExpired atomic.Bool
	a.dsOK.Store(true)
	a.connAt.Store(time.Now().UnixNano())
	defer a.connAt.Store(0)

	s := &session{
		a: a, ctx: ctx, cancel: cancel, stream: stream, epoch: a.sessionEpoch.Load(),
		ctl: make(chan ctlMsg, 64), wake: make(chan struct{}, 1), logs: map[string]context.CancelFunc{}, recv: make(chan struct{}),
		routeWake: make(chan struct{}, 1), mirrorRecords: make(chan *pb.SubMirrorRecords, 1),
	}
	a.cur.Store(s)
	defer a.cur.CompareAndSwap(s, nil)
	a.wakeBlocklist() // only now can the list be asked for: the settings of the HelloAck are in, and there is a session
	if id := a.id.Load(); id != nil && id.previous {
		select {
		case a.renewWake <- struct{}{}: // the panel knows the previous certificate: give it a current one now
		default:
		}
	}
	if a.settings.Load().GetOsStatus() {
		a.sendOsStatusSnapshot(s)
		a.wakeOsStatusReader()
	}
	a.goBusy(func() { a.debugResume(s) }) // a capture that ended while the link was down
	if a.clientIPv6DoctorPending.Load() || a.switchesUnsaved() {
		a.submit(s, job{sweep: true}) // apply HelloAck settings before their doctor re-check
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); s.writer() }()
	wg.Add(1)
	go func() { defer wg.Done(); a.doctorSchedule(s) }()
	wg.Add(1)
	go func() { defer wg.Done(); a.subMirrorSync(s) }()
	if holdFor > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); a.endHeldSession(s, holdFor, &holdExpired) }()
	}
	if isConnect && viaNodeID == "" || !isConnect && a.linkOnly() {
		wg.Add(1)
		go func() { defer wg.Done(); a.endChangedRoute(s) }()
	}
	defer wg.Wait()
	defer cancel()
	s.poke() // resend everything still unacked, in order
	a.log.Info("connected to panel", "acked_seq", ack.AckedSeq)

	defer close(s.recv)
	for {
		msg, err := stream.Receive()
		if err != nil {
			markEnded()
			if holdExpired.Load() || s.routeSwitch.Load() {
				return errSwitchTransport
			}
			if errors.Is(err, io.EOF) {
				err = errors.New("stream closed by the panel")
			}
			return err
		}
		s.switchMu.Lock()
		if !s.routeSwitch.Load() {
			a.dispatch(s, msg)
		}
		s.switchMu.Unlock()
	}
}

func (a *Agent) hello(ctx context.Context) *pb.ConnectRequest {
	return a.helloVia(ctx, "")
}

func (a *Agent) helloVia(ctx context.Context, viaNodeID string) *pb.ConnectRequest {
	next, first := a.out.hello()
	m := a.snapshotModel()
	var rev uint64
	var hash string
	if m.revision != 0 {
		rev, hash = m.revision, a.observedHash(m)
	}
	h := &pb.Hello{
		NodeId: a.meta.NodeID, AgentVersion: a.cfg.Version, ApiVersion: apiVersion, InstanceId: a.instanceID,
		NextSeq: next, FirstUnackedSeq: first, AppliedRevision: rev, AppliedStateHash: hash,
		Capabilities: a.capabilities(), Built: a.cfg.Built, LinkViaNodeId: viaNodeID,
		NetworksDbSha256: a.nets.LoadedSHA(),
	}
	h.DecoyMode, h.DecoySha256 = a.decoySite.State()
	if o := a.upd.Outcome(); o != nil {
		h.LastUpdate = o
	}
	a.helloOutcome.Store(h.LastUpdate)
	for _, p := range a.protocols {
		h.Engines = append(h.Engines, &pb.EngineInfo{Protocol: p, Version: a.engines[p].Version()})
	}
	if a.cfg.ResolverVersion != "" {
		h.Engines = append(h.Engines, &pb.EngineInfo{Protocol: "resolver", Version: "mistgate-dns " + a.cfg.ResolverVersion})
	}
	f := a.host.Facts(ctx)
	h.Facts = &pb.HostFacts{
		Hostname: f.Hostname, Os: f.OS, Kernel: f.Kernel, Arch: f.Arch, CpuCount: uint32(f.CPUCount),
		RamTotalBytes: f.RAMTotal, DiskTotalBytes: f.DiskTotal, Virt: f.Virt, HasIpv6: f.HasIPv6,
	}
	if !f.Boot.IsZero() {
		h.Facts.BootUnix = f.Boot.Unix()
	}
	return &pb.ConnectRequest{Message: &pb.ConnectRequest_Hello{Hello: h}}
}

func (a *Agent) panelBridgeDial(entryNodeID string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		if network != "tcp" || a.bridgeDialer == nil {
			return nil, errors.New("panel bridge unavailable")
		}
		return a.bridgeDialer.DialPanel(ctx, entryNodeID)
	}
}

// onHelloAck takes in what the HelloAck carries. reconnect: the panel sent a new link address to try now.
func (a *Agent) onHelloAck(ack *pb.HelloAck) (reconnect bool) {
	off := ack.ServerTimeUnix - time.Now().Unix()
	if ack.ServerTimeUnix == 0 {
		off = 0
	}
	a.offset.Store(off)
	if ack.ServerTimeUnix == 0 {
		a.offsetAt.Store(nil)
	} else {
		at := time.Now()
		a.offsetAt.Store(&at)
	}
	if ack.Settings != nil {
		// A switch changed while the node was offline reaches it only here: the panel sends no desired state when the
		// inbound hashes match, and the sweep is up to 30 s away. The tunnel firewall follows the switch at once.
		changed := ack.Settings.GetClientIpv6Disabled() != a.settings.Load().GetClientIpv6Disabled() ||
			ipv6AddrSettingsChanged(a.settings.Load(), ack.Settings) // the sweep that follows the connect puts the addresses right
		gateChanged := !proto.Equal(a.settings.Load().GetRouterGate(), ack.Settings.GetRouterGate())
		a.keepResolverGiven(ack.Settings) // latched before the store: a switch-off that marks the node leaves no moment without DNS
		a.settings.Store(ack.Settings)
		a.cutGateLogins(ack.Settings)
		a.kickResolverHealth()
		a.configureNetworks(ack.Settings)
		if a.mirror.set(ack.Settings.SubMirrorKey, ack.Settings.SubMirror) || gateChanged {
			a.subHostChanged()
		}
		if changed {
			a.clientIPv6DoctorPending.Store(true)
		}
		reconnect = a.applyPanelLink(ack.Settings)
		if a.applySubHost(ack.Settings) {
			a.subHostChanged()
		}
	}
	a.out.ack(ack.AckedSeq)
	a.upd.AckOutcome(a.helloOutcome.Swap(nil)) // the panel has this outcome now; stop repeating it
	if math.Abs(float64(off)) > 30 {
		if a.skewed.CompareAndSwap(false, true) {
			a.log.Warn("clock differs from the panel", "code", "clock_offset", "offset_s", off)
			a.event(pb.Severity_SEVERITY_WARNING, "clock_skew", "", map[string]string{"offset_s": strconv.FormatInt(off, 10)})
		}
	} else {
		a.skewed.Store(false)
	}
	return reconnect
}

func (a *Agent) dispatch(s *session, msg *pb.ConnectResponse) {
	switch m := msg.Message.(type) {
	case *pb.ConnectResponse_Ack:
		a.out.ack(m.Ack.UpToSeq)
	case *pb.ConnectResponse_SubMirrorRecords:
		select {
		case s.mirrorRecords <- m.SubMirrorRecords:
		default: // still at the one before: the next question brings these again
		}
	case *pb.ConnectResponse_DesiredState:
		a.dsIn.Add(1)
		a.cutGateLogins(m.DesiredState.GetSettings()) // a login that is gone does not wait for the worker
		if !a.submit(s, job{ds: m.DesiredState}) {
			a.dsIn.Add(-1)
		}
	case *pb.ConnectResponse_Kick:
		a.submit(s, job{kick: m.Kick})
	case *pb.ConnectResponse_RestartInbound:
		a.submit(s, job{restart: m.RestartInbound})
	case *pb.ConnectResponse_Retire:
		a.submit(s, job{retire: m.Retire})
	case *pb.ConnectResponse_RunDoctor:
		a.goBusy(func() { a.runDoctor(s, m.RunDoctor) })
	case *pb.ConnectResponse_ApplyFix:
		a.goBusy(func() { a.applyFix(s, m.ApplyFix) })
	case *pb.ConnectResponse_PrepareAwgKernel:
		a.goBusy(func() { a.prepareAwgKernel(s, m.PrepareAwgKernel) })
	case *pb.ConnectResponse_UpdateOs:
		a.goBusy(func() { a.updateOs(s, m.UpdateOs) })
	case *pb.ConnectResponse_MeasureBandwidth:
		a.goBusy(func() { a.measureBandwidth(s, m.MeasureBandwidth) })
	case *pb.ConnectResponse_UdpCount:
		a.goBusy(func() { a.udpCount(s, m.UdpCount) })
	case *pb.ConnectResponse_UdpSend:
		a.goBusy(func() { a.udpSend(s, m.UdpSend) })
	case *pb.ConnectResponse_HttpMark:
		a.goBusy(func() { a.httpMark(s, m.HttpMark) })
	case *pb.ConnectResponse_TcpProbe:
		a.goBusy(func() { a.tcpProbe(s, m.TcpProbe) })
	case *pb.ConnectResponse_SpeedTest:
		a.goBusy(func() { a.speedTest(s, m.SpeedTest) })
	case *pb.ConnectResponse_PathTrace:
		a.goBusy(func() { a.runPathTrace(s, m.PathTrace) })
	case *pb.ConnectResponse_SniScan:
		a.goBusy(func() { a.runSniScan(s, m.SniScan) })
	case *pb.ConnectResponse_NodeCheck:
		a.goBusy(func() { a.runNodeCheck(s, m.NodeCheck) })
	case *pb.ConnectResponse_ManageFirewall:
		a.goBusy(func() { a.manageFirewall(s, m.ManageFirewall) })
	case *pb.ConnectResponse_CountryProbe:
		a.goBusy(func() { a.countryProbe(s, m.CountryProbe) })
	case *pb.ConnectResponse_SetDecoy:
		a.goBusy(func() { a.setDecoy(s, m.SetDecoy) })
	case *pb.ConnectResponse_WarpReach:
		a.goBusy(func() { a.warpReach(s, m.WarpReach) })
	case *pb.ConnectResponse_UpdateAgent:
		a.goBusy(func() { a.applyUpdate(s, m.UpdateAgent) })
	case *pb.ConnectResponse_RollbackAgent:
		a.goBusy(func() { a.rollbackUpdate(s, m.RollbackAgent) })
	case *pb.ConnectResponse_DebugCapture:
		a.goBusy(func() { a.debugCapture(s, m.DebugCapture) })
	case *pb.ConnectResponse_DebugCaptureAck:
		a.debug.acknowledge(m.DebugCaptureAck.GetCaptureId(), m.DebugCaptureAck.GetChunkSeq())
	case *pb.ConnectResponse_LogRequest:
		s.startLog(m.LogRequest)
	case *pb.ConnectResponse_LogCancel:
		s.cancelLog(m.LogCancel.RequestId)
	case *pb.ConnectResponse_Ping:
		s.send(&pb.ConnectRequest{Message: &pb.ConnectRequest_Pong{Pong: &pb.Pong{Nonce: m.Ping.Nonce}}})
	case *pb.ConnectResponse_Renew:
		a.onRenewReply(m.Renew)
	case *pb.ConnectResponse_HelloAck:
		a.log.Warn("unexpected second HelloAck ignored", "code", "unexpected_hello_ack")
	default:
		a.log.Warn("unknown panel message ignored", "code", "unknown_panel_message")
	}
}

// push queues a reliable message and wakes the current stream's writer.
func (a *Agent) push(m *pb.ConnectRequest) {
	if a.out.push(m) == 0 {
		a.log.Warn("a message too large for the panel was dropped", "code", "panel_message_too_large", "bytes", proto.Size(m))
	}
	if s := a.cur.Load(); s != nil {
		s.poke()
	}
}

// event queues a reliable Event. Codes are listed in agent.proto.
func (a *Agent) event(sev pb.Severity, code, inboundID string, params map[string]string) {
	a.push(&pb.ConnectRequest{Message: &pb.ConnectRequest_Event{Event: &pb.Event{
		Severity: sev, Code: code, InboundId: inboundID, TimeUnix: a.now().Unix(), Params: params,
	}}})
}

// engineEvent accepts engine signals and rate-limits torrent detections before they enter the reliable event queue.
// uTP SYN reports wait for five detections to three destination ports within 10 minutes; all reported detections then
// use the existing one-per-inbound and user five-minute throttle (one per inbound without a known user). Only the fixed
// parameters leave the node: never a client address or a destination address.
func (a *Agent) engineEvent(ev engine.Event) {
	if ev.Code == awg.EventBackendFallback { // {reason, kernel}: no inbound, nothing but two short facts
		params := map[string]string{}
		for _, k := range []string{"reason", "kernel"} {
			if v := ev.Params[k]; v != "" {
				params[k] = v[:min(len(v), 200)]
			}
		}
		a.event(pb.Severity_SEVERITY_WARNING, ev.Code, "", params)
		return
	}
	if ev.Code != "torrent_attempt" {
		return
	}
	keyPart := ev.Params["user_id"]
	if keyPart == "" {
		keyPart = "unknown"
	}
	key := ev.InboundID + "\x00" + keyPart
	now := a.now()
	a.torrentEventsMu.Lock()
	for k, last := range a.torrentEvents {
		if now.Sub(last) >= 15*time.Minute {
			delete(a.torrentEvents, k)
		}
	}
	if ev.Params["evidence"] == "utp_syn" {
		if !a.recordUTPSynLocked(key, now, parseTorrentPort(ev.Params["dst_port"])) {
			a.torrentEventsMu.Unlock()
			return
		}
	}
	if last := a.torrentEvents[key]; !last.IsZero() && now.Sub(last) < 5*time.Minute {
		a.torrentEventsMu.Unlock()
		return
	}
	if len(a.torrentEvents) >= 4096 {
		// Keep the throttle map bounded even on a node with very many users.
		for k, last := range a.torrentEvents {
			if now.Sub(last) >= 5*time.Minute {
				delete(a.torrentEvents, k)
			}
		}
		if len(a.torrentEvents) >= 4096 {
			a.torrentEventsMu.Unlock()
			return
		}
	}
	a.torrentEvents[key] = now
	a.torrentEventsMu.Unlock()

	params := make(map[string]string, 5)
	for _, k := range []string{"protocol", "torrent_protocol", "evidence", "dst_port", "user_id"} {
		if v := ev.Params[k]; v != "" && len(v) <= 256 {
			params[k] = v
		}
	}
	sev := pb.Severity_SEVERITY_INFO
	if ev.Warning {
		sev = pb.Severity_SEVERITY_WARNING
	}
	a.event(sev, ev.Code, ev.InboundID, params)
}

const (
	torrentUTPSynWindowDuration = 10 * time.Minute // ponytail: starting point, calibrate.
	torrentUTPSynMinDetections  = 5                // ponytail: starting point, calibrate.
	torrentUTPSynMinPorts       = 3                // ponytail: starting point, calibrate.
	torrentUTPSynStateMapLimit  = 4096
)

type torrentUTPSynPort struct {
	port uint16
	at   time.Time
}

// torrentUTPSynWindow keeps only the last five detection times and the three most recently seen destination ports.
// Those are enough to decide the threshold while keeping per-user state bounded and free of addresses.
type torrentUTPSynWindow struct {
	events    [torrentUTPSynMinDetections]time.Time
	eventNext int
	eventUsed int
	ports     [torrentUTPSynMinPorts]torrentUTPSynPort
	portUsed  int
	last      time.Time
}

func (w *torrentUTPSynWindow) add(now time.Time, port uint16) {
	w.events[w.eventNext] = now
	w.eventNext = (w.eventNext + 1) % len(w.events)
	if w.eventUsed < len(w.events) {
		w.eventUsed++
	}
	w.last = now
	if port == 0 {
		return
	}
	for i := 0; i < w.portUsed; i++ {
		if w.ports[i].port == port {
			w.ports[i].at = now
			return
		}
	}
	if w.portUsed < len(w.ports) {
		w.ports[w.portUsed] = torrentUTPSynPort{port: port, at: now}
		w.portUsed++
		return
	}
	oldest := 0
	for i := 1; i < len(w.ports); i++ {
		if w.ports[i].at.Before(w.ports[oldest].at) {
			oldest = i
		}
	}
	w.ports[oldest] = torrentUTPSynPort{port: port, at: now}
}

func (w *torrentUTPSynWindow) qualifies(now time.Time) bool {
	if w.eventUsed < torrentUTPSynMinDetections {
		return false
	}
	recentEvents := 0
	for _, at := range w.events {
		if !at.IsZero() && !at.After(now) && now.Sub(at) <= torrentUTPSynWindowDuration {
			recentEvents++
		}
	}
	if recentEvents < torrentUTPSynMinDetections {
		return false
	}
	recentPorts := 0
	for i := 0; i < w.portUsed; i++ {
		if !w.ports[i].at.IsZero() && !w.ports[i].at.After(now) && now.Sub(w.ports[i].at) <= torrentUTPSynWindowDuration {
			recentPorts++
		}
	}
	return recentPorts >= torrentUTPSynMinPorts
}

// recordUTPSynLocked records weak evidence and returns true only once the window has enough detections and ports.
// The caller holds torrentEventsMu, which protects both maps.
func (a *Agent) recordUTPSynLocked(key string, now time.Time, port uint16) bool {
	if a.torrentUTPSyn == nil {
		a.torrentUTPSyn = map[string]*torrentUTPSynWindow{}
	}
	for k, state := range a.torrentUTPSyn {
		if now.Sub(state.last) > torrentUTPSynWindowDuration {
			delete(a.torrentUTPSyn, k)
		}
	}
	state := a.torrentUTPSyn[key]
	if state == nil {
		if len(a.torrentUTPSyn) >= torrentUTPSynStateMapLimit {
			return false
		}
		state = &torrentUTPSynWindow{}
		a.torrentUTPSyn[key] = state
	}
	state.add(now, port)
	return state.qualifies(now)
}

func parseTorrentPort(value string) uint16 {
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(port)
}

// ---------------------------------------------------------------------------------------------------
// Worker: everything that mutates engines or host state

type job struct {
	ctx           context.Context
	s             *session // where the reply goes; nil for internal jobs
	ds            *pb.DesiredState
	kick          *pb.Kick
	restart       *pb.RestartInbound
	reconnectWarp bool
	kmodReapply   bool // a boot or repair module unit ended and the kernel backend is available
	retire        *pb.Retire
	sweep         bool
	// restartResolver makes a sweep start the node resolver again; res hears of its end.
	restartResolver bool
	// res, when set, receives the restart's CommandResult instead of the stream (the doctor's restart_inbound).
	res chan *pb.CommandResult
}

func (a *Agent) submit(s *session, j job) bool {
	j.s = s
	s.workerJobs.Add(1)
	select {
	case a.jobs <- j:
		return true
	case <-s.ctx.Done():
		s.workerJobs.Add(-1)
		return false
	}
}

func (a *Agent) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-a.jobs:
			a.handle(ctx, j)
			if j.s != nil {
				j.s.workerJobs.Add(-1)
			}
		}
	}
}

func (a *Agent) handle(ctx context.Context, j job) {
	if a.exiting.Load() { // the engines are closed and the process is about to be replaced
		return
	}
	reply := func(m *pb.ConnectRequest) {
		if j.s != nil {
			j.s.send(m)
		}
	}
	switch {
	case j.ds != nil && j.s != nil && j.s.epoch != a.sessionEpoch.Load():
		// It waited here while a newer session began. The panel has compared what this node runs since then, so what is missing comes
		// again, and the settings of the HelloAck are newer than these.
		a.log.Info("a desired state of the previous session is not applied", "revision", j.ds.Revision)
		a.dsDone.Add(1)
	case j.ds != nil:
		clientIPv6Changed := j.ds.Settings != nil &&
			j.ds.Settings.GetClientIpv6Disabled() != a.settings.Load().GetClientIpv6Disabled()
		r := a.applyDesired(ctx, j.ds)
		a.syncOwnedIPv6(ctx)
		if r != nil {
			reply(&pb.ConnectRequest{Message: &pb.ConnectRequest_ApplyResult{ApplyResult: r}})
			if clientIPv6Changed && (r.Status == pb.ApplyStatus_APPLY_STATUS_APPLIED || r.Status == pb.ApplyStatus_APPLY_STATUS_PARTIAL) {
				a.clientIPv6SettingsChanged(j.s)
			}
		}
		// An ignored old delta (nil) and APPLIED/PARTIAL count as applied; REJECTED and BASE_MISMATCH do not (the panel resends).
		a.dsOK.Store(r == nil || r.Status == pb.ApplyStatus_APPLY_STATUS_APPLIED || r.Status == pb.ApplyStatus_APPLY_STATUS_PARTIAL)
		a.dsDone.Add(1)
	case j.kick != nil:
		reply(cmdResult(a.kick(ctx, j.kick)))
	case j.restart != nil:
		if r := a.restartInbound(ctx, j.restart); j.res != nil {
			j.res <- r
		} else {
			reply(cmdResult(r))
		}
	case j.reconnectWarp:
		reconnectCtx := j.ctx
		if reconnectCtx == nil {
			reconnectCtx = ctx
		}
		r := a.reconnectWarp(reconnectCtx)
		if j.res != nil {
			j.res <- r
		} else {
			reply(cmdResult(r))
		}
	case j.kmodReapply:
		a.reapplyAwgAfterKmod(ctx)
	case j.retire != nil:
		a.retire(ctx, j)
	case j.sweep:
		a.restoreTables(ctx)
		if forwardFix, ok := a.host.(hostctl.ForwardExceptionReassertor); ok {
			if err := forwardFix.ReassertForwardExceptions(ctx); err != nil {
				a.log.Warn("doctor forwarding exceptions could not be reasserted", "code", "doctor_forwarding_sync_failed", "err", err)
			}
		}
		a.syncOwnedIPv6(ctx)
		a.saveSwitches()
		a.persistModel(nil, true)
		if a.crashesUnsaved {
			a.saveApplyMarkers("")
		}
		if j.restartResolver { // here, so that the tunnels are without sockets only for as long as the reconcile takes
			if r, ok := a.host.(hostctl.Retrier); ok {
				r.RetryNow()
			}
			a.cfg.ResolverRestart()
			a.health.restarts.Add(1) // after it: a check under the new number is of the new core
		}
		// at revision 0 only a subscription host or mirror has something to run (its role, before the panel sent anything)
		if m := a.snapshotModel(); m != nil && m.revision != 0 {
			a.reconcile(ctx, m, nil)
		} else if a.ownFront() {
			if m == nil {
				m = &model{}
			}
			a.reconcile(ctx, m, nil)
			a.setModel(m)
		}
		if a.clientIPv6DoctorPending.Load() {
			a.startClientIPv6Doctor(j.s)
		}
		if j.restartResolver {
			a.kickResolverHealth()
			j.res <- &pb.CommandResult{Ok: true}
		}
	}
}

func cmdResult(r *pb.CommandResult) *pb.ConnectRequest {
	return &pb.ConnectRequest{Message: &pb.ConnectRequest_CommandResult{CommandResult: r}}
}

// sweepLoop makes the agent end credential terms by itself: the worker re-reconciles and only inbounds
// whose active credential set changed are touched.
func (a *Agent) sweepLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.sweepEvery):
		}
		select {
		case a.jobs <- job{sweep: true}:
		default: // the worker is busy; the next tick will do
		}
	}
}

// ---------------------------------------------------------------------------------------------------
// Commands

func (a *Agent) kick(ctx context.Context, k *pb.Kick) *pb.CommandResult {
	var n int
	var errs []error
	for _, p := range a.protocols {
		c, err := a.engines[p].Kick(ctx, k.CredIds)
		n += c
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
		}
	}
	a.log.Info("kick", "credentials", len(k.CredIds), "sessions", n, "reason", k.Reason)
	return &pb.CommandResult{RequestId: k.RequestId, Ok: len(errs) == 0, Error: errString(errs), Affected: uint32(n)}
}

func (a *Agent) restartInbound(ctx context.Context, r *pb.RestartInbound) *pb.CommandResult {
	m := a.snapshotModel()
	ids := m.ids()
	if r.InboundId != "" {
		if m.inbounds[r.InboundId] == nil {
			return &pb.CommandResult{RequestId: r.RequestId, Error: "unknown inbound " + r.InboundId}
		}
		ids = []string{r.InboundId}
	}
	force := map[string]bool{}
	var errs []error
	for _, id := range ids {
		if err := a.engines[m.inbounds[id].spec.Protocol].Remove(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", id, err))
			continue
		}
		delete(a.held, id)
		force[id] = true
	}
	var affected uint32
	for _, res := range a.reconcile(ctx, m, force) {
		if !force[res.InboundId] {
			continue
		}
		if res.Error != "" {
			errs = append(errs, fmt.Errorf("%s: %s", res.InboundId, res.Error))
		} else {
			affected++
		}
	}
	return &pb.CommandResult{RequestId: r.RequestId, Ok: len(errs) == 0, Error: errString(errs), Affected: affected}
}

// Each UFW rule of the cleanup is a run of ufw of its own, a second or more each; the state directory is wiped right after, so
// what is not removed in this time stays for good.
const retireCleanupTimeout = 2 * time.Minute

// retire stops the engines, removes what the agent installed on the host, answers, deletes its own state
// and key material and makes Run return ErrRetired. It always runs to the end: the panel has already
// revoked the certificate, so a half-retired node that keeps trying would only loop. Failures are
// reported in the CommandResult.
func (a *Agent) retire(ctx context.Context, j job) {
	a.log.Warn("retire requested by the panel", "code", "retire_requested")
	a.busy.Add(1) // the answer and the drain below are on the session: it is not to be ended meanwhile
	defer a.busy.Add(-1)
	a.closeEngines()
	var errs []error
	hctx, cancel := context.WithTimeout(context.Background(), retireCleanupTimeout)
	// The WARP tunnel, its routes and rules: an orphaned "unreachable default" would black-hole sockets. Only when this node
	// has (or routes into) WARP: the cleanup removes only our rules and routes, but its routing table number may also be
	// another tool's on the host (wg-quick: 51820), so a node that never had WARP does not run it on retire.
	if a.cfg.Warp != nil && (a.warpConfigured() || a.warpRouted) {
		if err := a.cfg.Warp.Cleanup(hctx); err != nil {
			errs = append(errs, fmt.Errorf("warp cleanup: %w", err))
		}
	}
	// A UFW the panel closed stays closed once the state that manages it is gone: hand it back as it was first (the same
	// path as the card's "turn off"), then Cleanup takes the port rules. Not managed by us is nothing to undo.
	if fm, ok := a.firewallManager(); ok {
		if err := fm.DisableFirewall(hctx); err != nil && !errors.Is(err, hostctl.ErrFirewallNotManaged) {
			errs = append(errs, fmt.Errorf("firewall restore: %w", err))
		}
	}
	cancel()
	hctx, cancel = context.WithTimeout(context.Background(), retireCleanupTimeout) // its own time, however long the steps above took
	if err := a.host.Cleanup(hctx); err != nil {
		errs = append(errs, fmt.Errorf("host cleanup: %w", err))
	}
	cancel()
	res := &pb.CommandResult{RequestId: j.retire.RequestId, Ok: len(errs) == 0, Error: errString(errs)}
	if j.s != nil {
		j.s.sendSync(cmdResult(res), 10*time.Second)
		j.s.drain(3 * time.Second)
	}
	a.mirror.close()
	if err := wipeState(a.cfg.StateDir); err != nil {
		a.log.Error("could not delete the state directory", "code", "state_directory_delete_failed", "err", err)
	}
	a.cancel(ErrRetired)
}

// wipeState deletes key material first, then everything else inside the state directory. It refuses to
// touch a directory that does not look like ours (no agent.json) or that is a filesystem root.
func wipeState(dir string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, fileMeta)); err != nil || filepath.Dir(root) == root {
		return fmt.Errorf("%s does not look like an agent state directory", root)
	}
	_ = os.Remove(filepath.Join(root, fileIdentity))
	_ = os.Remove(filepath.Join(root, filePrevIdentity))
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.Name() == hostctl.OwnedIPv6File { // retire removed it with the last address; while one is left it names it
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	_ = os.Remove(root) // fails harmlessly when the directory is a mount point
	return errors.Join(errs...)
}

func errString(errs []error) string {
	if len(errs) == 0 {
		return ""
	}
	return errors.Join(errs...).Error()
}
