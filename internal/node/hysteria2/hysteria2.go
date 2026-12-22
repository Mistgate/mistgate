// Package hysteria2 is the node's Hysteria2 engine (engine.Engine) on top of the hysteria core library
// (github.com/apernet/hysteria/core/v2).
//
// One Engine serves every hysteria2 inbound on the node; each inbound is one core server on its own UDP port.
//
//   - Users: an immutable credential index (sha256(token) -> credential) behind an atomic pointer. A users-only
//     Apply swaps it without touching the listener; a spec change restarts only that inbound.
//   - Kick: the core can only close a connection from inside LogTraffic, so dropping a credential from the index
//     (or an explicit Kick token, or an expired term) makes the next packet of that connection fail.
//   - Traffic: per-credential atomic counters, reported from the user's side (core tx = up, core rx = down).
//   - Masquerade: the decoy over HTTP/3 (core MasqHandler) and HTTPS on TCP (masq.go).
//   - Egress: Env.Egress (internal/node/egress), with an IP-preserving sniffing RequestHook; explicit domain
//     destinations are resolved by the node.
package hysteria2

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apernet/hysteria/core/v2/server"
	"github.com/apernet/hysteria/extras/v2/correctnet"
	"github.com/apernet/hysteria/extras/v2/obfs"
	quic "github.com/apernet/quic-go"

	agentpb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/node/torrentguard"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

// Protocol is the plugin id this engine serves.
const Protocol = "hysteria2"

// Factory is the engine.Factory the agent registers for "hysteria2".
var Factory engine.Factory = New

// BindIP is the local address the inbounds listen on (the QUIC UDP port and the TCP decoy). nil is all interfaces, which
// is what a node must do and the only value production ever has. Tests that run a real engine set it to a loopback
// address in TestMain: a test binary listening on every interface makes Windows ask for a firewall rule on each run.
var BindIP net.IP

// bindHost is BindIP as the host part of a listen address ("" for all interfaces).
func bindHost() string {
	if BindIP == nil {
		return ""
	}
	return BindIP.String()
}

type eng struct {
	env             engine.Env
	log             *slog.Logger
	now             func() time.Time
	out             func(name string) (engine.Egress, error)
	quicIdleTimeout time.Duration       // test seam; zero keeps the Hysteria default
	testCongestion  string              // test seam; empty keeps the production congestion controller
	users           *ratelimit.Registry // the person limit buckets (shared with the other engines of the agent)
	torrentEnabled  atomic.Bool
	torrentVersion  uint64 // guards inbound generations under mu so toggles replace existing outbound flows

	mu              sync.Mutex // guards everything below; never taken on the data path
	inbounds        map[string]*inbound
	tcpClaims       map[uint16]string
	retired         []*credState // dropped credentials with counters not yet reported
	retiredInbounds []*inbound   // dropped listeners whose inbound-level counters have not been reported
	closed          bool
}

var _ engine.Engine = (*eng)(nil)
var _ engine.TCPPortUser = (*eng)(nil)

// New builds the engine. Env.Certs is required; Env.Egress defaults to egress.New(Env.DNS) for "direct".
func New(env engine.Env) (engine.Engine, error) {
	if env.Certs == nil {
		return nil, errors.New("hysteria2: Env.Certs is required")
	}
	e := &eng{env: env, log: env.Log, now: env.Now, out: env.Egress, users: env.UserLimits, inbounds: map[string]*inbound{}, tcpClaims: map[uint16]string{}}
	if e.users == nil {
		e.users = ratelimit.NewRegistry()
	}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.out == nil {
		direct := egress.New(env.DNS)
		e.out = func(name string) (engine.Egress, error) {
			if name != "" && name != "direct" {
				return nil, fmt.Errorf("egress %q is not available", name)
			}
			return direct, nil
		}
	}
	return e, nil
}

func (e *eng) Protocol() string { return Protocol }

func (e *eng) Version() string {
	v := "v2.14.0"
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == "github.com/apernet/hysteria/core/v2" && d.Version != "" {
				v = d.Version
			}
		}
	}
	return "hysteria core " + v
}

func (e *eng) Capabilities() engine.Capabilities {
	return engine.Capabilities{RateLimitPerCred: true, RateLimitPerUser: true, HardExpiry: true}
}

// NodeSettings changes the protocol-level torrent detector. Reapplying inbounds closes outbound flows that
// were opened under the previous policy, so enabling the guard cannot leave old uninspected connections alive.
func (e *eng) NodeSettings(_ context.Context, st *agentpb.NodeSettings) bool {
	enabled := st != nil && st.GetTorrentBlockerEnabled()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.torrentEnabled.Load() == enabled {
		return false
	}
	e.torrentEnabled.Store(enabled)
	e.torrentVersion++
	return true
}

// inbound is one core server plus its credential index.
type inbound struct {
	e              *eng
	spec           plugin.InboundSpec
	specHash       string
	torrentVersion uint64
	cfg            settings
	creds          []plugin.UserCred // as delivered, for Observed (guarded by e.mu)

	idx    atomic.Pointer[index]
	ctx    context.Context // ends when the inbound stops; unblocks rate-limit waits
	cancel context.CancelFunc

	srv             server.Server
	tcp             *tcpMasq
	cert            engine.Cert
	certHeld        bool
	smu             sync.Mutex // guards sessions
	sessions        map[*quic.Conn]*session
	legacySessions  map[string]*session
	unknownKeys     atomic.Uint32
	hellos          atomic.Uint32
	handshakes      atomic.Uint32
	accepted        atomic.Uint32
	hellosForeign   atomic.Uint32
	hsUnfinished    atomic.Uint32 // links/3 (handshake.go)
	tlsAlertsSent   atomic.Uint32
	tlsAlertsRecv   atomic.Uint32
	tlsCertRefused  atomic.Uint32
	mu              sync.Mutex // guards the fields below
	state           plugin.RunState
	requestMu       sync.Mutex
	pendingRequests map[string]pendingRequest
	detail          string
	since           time.Time
	restarts        uint32
	stopping        bool
	everServe       bool // a listener was started at some point for this incarnation
}

var _ server.ConnEventLogger = (*inbound)(nil)

func (e *eng) Apply(ctx context.Context, spec plugin.InboundSpec, creds []plugin.UserCred) (engine.ApplyReport, error) {
	cfg, err := parseSpec(spec)
	if err != nil {
		return engine.ApplyReport{}, fmt.Errorf("hysteria2 inbound %q: %w", spec.ID, err)
	}
	creds = cloneCreds(creds)
	sh := statehash.Spec(spec)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return engine.ApplyReport{}, errors.New("hysteria2: engine is closed")
	}
	old := e.inbounds[spec.ID]
	var oldIdx *index
	if old != nil {
		oldIdx = old.idx.Load()
	}
	ix, skipped := buildIndex(spec.ID, oldIdx, creds, e.users)
	accepted := make(map[string]bool, len(ix.byID))
	for id := range ix.byID {
		accepted[id] = true
	}
	kept := creds[:0]
	for _, cred := range creds {
		if accepted[cred.CredID] {
			kept = append(kept, cred)
			delete(accepted, cred.CredID)
		}
	}
	creds = kept
	warnings := make([]string, len(skipped))
	for i, err := range skipped {
		warnings[i] = err.Error()
	}

	// Same spec, and either serving or deliberately stopped: a users-only change. Swap the index.
	if old != nil && old.specHash == sh && old.torrentVersion == e.torrentVersion && old.settled() {
		e.swapIndex(old, oldIdx, ix, creds)
		report := e.report(old, len(creds), false)
		report.Warnings = warnings
		return report, nil
	}

	// New inbound, changed spec, or a retry of one that failed: (re)build it.
	in := &inbound{
		e: e, spec: spec, specHash: sh, torrentVersion: e.torrentVersion, cfg: cfg, creds: creds,
		sessions: map[*quic.Conn]*session{}, legacySessions: map[string]*session{}, state: plugin.RunStarting, since: e.now(),
	}
	in.ctx, in.cancel = context.WithCancel(context.Background())
	in.idx.Store(ix)
	restarted := false
	if old != nil {
		restarted = old.serving()
		in.restarts = old.restarts
		if restarted {
			in.restarts++
		}
		// Not a users-only change, so the old listener goes first (same port), but the cert claim is kept.
		old.stop(!spec.Enabled)
		e.retireMissing(oldIdx, ix)
	}
	e.inbounds[spec.ID] = in

	if !spec.Enabled {
		in.setState(plugin.RunStopped, "disabled")
		report := e.report(in, len(creds), restarted)
		report.Warnings = warnings
		return report, nil
	}
	if err := in.start(ctx); err != nil {
		e.log.Error("hysteria2 inbound failed to start", "inbound", spec.ID, "err", err)
		in.stop(true)
		in.setState(plugin.RunFailed, err.Error())
		return engine.ApplyReport{SpecHash: sh, CredCount: len(creds)}, fmt.Errorf("hysteria2 inbound %q: %w", spec.ID, err)
	}
	report := e.report(in, len(creds), restarted)
	report.Warnings = warnings
	return report, nil
}

func (e *eng) report(in *inbound, n int, restarted bool) engine.ApplyReport {
	r := engine.ApplyReport{SpecHash: in.specHash, CredCount: n, Restarted: restarted}
	if in.cert.Info != nil {
		r.Cert = in.cert.Info()
	}
	return r
}

// swapIndex publishes ix for in; credentials that vanished are retired (kicked at their next packet, their
// unreported counters flushed by the next Collect).
func (e *eng) swapIndex(in *inbound, oldIdx, ix *index, creds []plugin.UserCred) {
	in.creds = creds
	in.idx.Store(ix)
	e.retireMissing(oldIdx, ix)
}

func (e *eng) retireMissing(oldIdx, ix *index) {
	if oldIdx == nil {
		return
	}
	for id, cs := range oldIdx.byID {
		if ix.byID[id] != cs {
			cs.removed.Store(true)
			e.retired = append(e.retired, cs)
		}
	}
}

// settled: nothing to (re)start for the current spec.
func (in *inbound) settled() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.state == plugin.RunRunning || (in.state == plugin.RunStopped && !in.spec.Enabled)
}

func (in *inbound) serving() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.everServe
}

func (in *inbound) setState(s plugin.RunState, detail string) {
	in.mu.Lock()
	in.state, in.detail, in.since = s, detail, in.e.now()
	in.mu.Unlock()
}

func (in *inbound) start(ctx context.Context) error {
	spec, cfg := in.spec, in.cfg

	cert, err := in.e.env.Certs.Acquire(ctx, spec.ID, spec.TLS)
	if err != nil {
		return err
	}
	in.cert, in.certHeld = cert, true

	egr, err := in.e.out(spec.Egress)
	if err != nil {
		return err
	}

	pc, err := correctnet.ListenUDP("udp", &net.UDPAddr{IP: BindIP, Port: int(spec.Listen.Port)})
	if err != nil {
		return fmt.Errorf("listen udp %d: %w", spec.Listen.Port, err)
	}
	var conn net.PacketConn = pc
	switch cfg.obfs {
	case obfsSalamander:
		conn, err = obfs.WrapPacketConnSalamander(pc, cfg.obfsKey)
	case obfsGecko:
		conn, err = obfs.WrapPacketConnGecko(pc, obfs.GeckoOptions{Password: cfg.obfsKey})
	}
	if err != nil {
		pc.Close()
		return fmt.Errorf("obfs: %w", err)
	}

	masq := in.masqHandler()
	congestionType := in.e.testCongestion
	if congestionType == "" {
		congestionType = "bbr"
	}
	serverCfg := &server.Config{
		TLSConfig: server.TLSConfig{GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			in.hellos.Add(1)
			if isForeignServerName(hello.ServerName, in.spec.TLS.ServerName) {
				in.hellosForeign.Add(1)
			}
			return cert.GetCertificate(hello)
		}},
		Conn:                  conn,
		RequestHook:           newRouteOnlyRequestHook(), // sniff all ports; keep a client-selected IP as the destination
		Outbound:              outbound{e: egr, in: in},
		CongestionConfig:      server.CongestionConfig{Type: congestionType, BBRProfile: cfg.bbrProfile},
		BandwidthConfig:       server.BandwidthConfig{MaxTx: cfg.maxTx, MaxRx: cfg.maxRx},
		IgnoreClientBandwidth: cfg.ignoreBW,
		DisableUDP:            !cfg.udp,
		Authenticator:         in,
		EventLogger:           in,
		TrafficLogger:         in,
		MasqHandler:           masq,
	}
	if in.e.quicIdleTimeout > 0 {
		serverCfg.QUICConfig.MaxIdleTimeout = in.e.quicIdleTimeout
	}
	serverCfg.QUICConfig.ConnContext = in.connContext
	srv, err := server.NewServer(serverCfg)
	if err != nil {
		conn.Close() // NewServer only closes it on some failures
		return err
	}
	in.srv = srv
	in.mu.Lock()
	in.everServe = true
	in.mu.Unlock()
	go func() {
		err := srv.Serve()
		in.mu.Lock()
		defer in.mu.Unlock()
		if !in.stopping {
			in.state, in.detail, in.since = plugin.RunFailed, fmt.Sprintf("serve: %v", err), in.e.now()
			in.e.log.Error("hysteria2 inbound stopped unexpectedly", "inbound", spec.ID, "err", err)
		}
	}()

	detail := ""
	if cfg.tcpPort != 0 {
		if claimant := in.e.tcpClaims[uint16(cfg.tcpPort)]; claimant != "" {
			detail = fmt.Sprintf("masq_tcp: port %d serves inbound %s", cfg.tcpPort, claimant)
		} else if owner := in.e.tcpMasqOwner(in, cfg.tcpPort); owner != "" {
			// Two profiles on one node (a WARP copy next to its original) both default to TCP 443: one decoy there is
			// enough, so the second does not fight for the port.
			// ponytail: if the owner is removed, this inbound takes the port over only at its next restart.
			in.e.log.Info("hysteria2 tcp masquerade served by another inbound", "inbound", spec.ID, "port", cfg.tcpPort, "by", owner)
		} else {
			// A busy TCP port must not take the VPN down: the inbound keeps serving QUIC, and the reason is in
			// Health().Detail so the panel can show that the decoy is degraded.
			m, err := startTCPMasq(cfg.tcpPort, cert.GetCertificate, masq, spec.Listen.Port)
			if err != nil {
				detail = fmt.Sprintf("masq_tcp: %v", err)
				in.e.log.Warn("hysteria2 tcp masquerade unavailable", "inbound", spec.ID, "port", cfg.tcpPort, "err", err)
			} else {
				in.tcp = m
			}
		}
	}
	in.setState(plugin.RunRunning, detail)
	return nil
}

func isForeignServerName(got, want string) bool {
	want = strings.TrimSuffix(want, ".")
	return want != "" && !strings.EqualFold(strings.TrimSuffix(got, "."), want)
}

// tcpMasqOwner is the id of another inbound of this engine already serving the HTTPS decoy on TCP port, "" when none
// (or port is 0). The caller holds e.mu.
func (e *eng) tcpMasqOwner(in *inbound, port int) string {
	if port == 0 {
		return ""
	}
	for id, other := range e.inbounds {
		if other != in && other.tcp != nil && other.cfg.tcpPort == port {
			return id
		}
	}
	return ""
}

// TCPClaims closes decoys covered by another protocol's listeners and restores them when those ports are released.
// An empty map before any claim is the common case and deliberately leaves today's decoy ownership unchanged.
func (e *eng) TCPClaims(_ context.Context, claimed map[uint16]string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || (len(claimed) == 0 && len(e.tcpClaims) == 0) {
		return
	}

	next := make(map[uint16]string, len(claimed))
	for port, id := range claimed {
		next[port] = id
	}
	e.tcpClaims = next

	for _, in := range e.sortedInbounds() {
		if !in.spec.Enabled || in.cfg.tcpPort == 0 {
			continue
		}
		port := uint16(in.cfg.tcpPort)
		if claimant := claimed[port]; claimant != "" {
			if in.tcp != nil {
				in.tcp.Close()
				in.tcp = nil
			}
			in.mu.Lock()
			if in.state == plugin.RunRunning {
				in.detail = fmt.Sprintf("masq_tcp: port %d serves inbound %s", port, claimant)
			}
			in.mu.Unlock()
			continue
		}

		in.mu.Lock()
		running := in.state == plugin.RunRunning
		previousDetail := in.detail
		if running && strings.HasPrefix(in.detail, "masq_tcp:") {
			in.detail = ""
		}
		in.mu.Unlock()
		if !running {
			continue
		}
		if in.tcp != nil || e.tcpMasqOwner(in, in.cfg.tcpPort) != "" {
			continue
		}
		m, err := startTCPMasq(in.cfg.tcpPort, in.cert.GetCertificate, in.masqHandler(), in.spec.Listen.Port)
		if err != nil {
			detail := fmt.Sprintf("masq_tcp: %v", err)
			in.mu.Lock()
			changed := in.state == plugin.RunRunning && previousDetail != detail
			if in.state == plugin.RunRunning {
				in.detail = detail
			}
			in.mu.Unlock()
			if changed {
				in.e.log.Warn("hysteria2 tcp masquerade unavailable", "inbound", in.spec.ID, "port", in.cfg.tcpPort, "err", err)
			}
			continue
		}
		in.tcp = m
	}
}

func (in *inbound) masqHandler() http.Handler {
	if in.cfg.masqNone {
		return decoy.NotFound()
	}
	if in.e.env.Masquerade != nil {
		if h := in.e.env.Masquerade(in.spec.ID); h != nil {
			return h
		}
	}
	return decoy.Handler()
}

// stop closes the listeners (sessions die with them) and optionally gives the certificate claim back.
func (in *inbound) stop(releaseCert bool) {
	in.mu.Lock()
	in.stopping = true
	in.mu.Unlock()
	in.cancel()
	if in.srv != nil {
		in.srv.Close()
	}
	if in.tcp != nil {
		in.tcp.Close()
		in.tcp = nil // the port is free for another inbound's decoy (tcpMasqOwner)
	}
	if releaseCert && in.certHeld {
		in.e.env.Certs.Release(in.spec.ID)
		in.certHeld = false
	}
	in.mu.Lock()
	in.state, in.since = plugin.RunStopped, in.e.now()
	in.mu.Unlock()
}

func (e *eng) Remove(ctx context.Context, inboundID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	in := e.inbounds[inboundID]
	if in == nil {
		return nil
	}
	e.drop(in)
	return nil
}

// drop stops an inbound for good and queues its counters. Caller holds e.mu.
func (e *eng) drop(in *inbound) {
	in.stop(true)
	e.users.Sync(in.spec.ID, nil)
	e.retiredInbounds = append(e.retiredInbounds, in)
	for _, cs := range in.idx.Load().byID {
		cs.removed.Store(true)
		e.retired = append(e.retired, cs)
	}
	delete(e.inbounds, in.spec.ID)
}

func (e *eng) Collect(ctx context.Context) (engine.Collected, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out engine.Collected
	flush := func(cs *credState) {
		up, down := cs.up.Swap(0), cs.down.Swap(0)
		cs.flushed.Add(up + down)
		if up != 0 || down != 0 {
			out.Traffic = append(out.Traffic, plugin.UserTraffic{CredID: cs.id, InboundID: cs.inboundID, Up: up, Down: down})
		}
	}
	links := func(stat plugin.LinkStat) {
		if !stat.Zero() {
			out.Links = append(out.Links, stat)
		}
	}
	for _, in := range e.sortedInbounds() {
		in.smu.Lock()
		for _, s := range in.sessions {
			s.sample()
			if !s.cs.removed.Load() {
				out.Sessions = append(out.Sessions, plugin.Session{CredID: s.cs.id, InboundID: in.spec.ID, Since: s.since})
			}
		}
		for _, s := range in.legacySessions {
			if !s.cs.removed.Load() {
				out.Sessions = append(out.Sessions, plugin.Session{CredID: s.cs.id, InboundID: in.spec.ID, Since: s.since})
			}
		}
		in.smu.Unlock()
		for _, cs := range in.idx.Load().byID {
			flush(cs)
			links(cs.takeLinkStats())
		}
		links(in.takeLinkStats())
	}
	kept := e.retired[:0]
	for _, cs := range e.retired {
		flush(cs)
		links(cs.takeLinkStats())
		if cs.inflight.Load() > 0 || cs.conns.Load() > 0 { // callbacks or open sessions can still add counters
			kept = append(kept, cs)
		}
	}
	e.retired = kept
	for _, in := range e.retiredInbounds {
		links(in.takeLinkStats())
	}
	e.retiredInbounds = nil
	sort.Slice(out.Traffic, func(i, j int) bool {
		a, b := out.Traffic[i], out.Traffic[j]
		return a.InboundID < b.InboundID || (a.InboundID == b.InboundID && a.CredID < b.CredID)
	})
	sort.Slice(out.Sessions, func(i, j int) bool {
		a, b := out.Sessions[i], out.Sessions[j]
		return a.InboundID < b.InboundID || (a.InboundID == b.InboundID && (a.CredID < b.CredID || (a.CredID == b.CredID && a.Since.Before(b.Since))))
	})
	sort.Slice(out.Links, func(i, j int) bool {
		a, b := out.Links[i], out.Links[j]
		return a.InboundID < b.InboundID || (a.InboundID == b.InboundID && a.CredID < b.CredID)
	})
	return out, nil
}

// Kick closes the open connections of these credentials at their next packet (Hysteria2 cannot do better).
// The credentials stay valid: a client that reconnects gets in.
func (e *eng) Kick(ctx context.Context, credIDs []string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hit := map[string]struct{}{}
	for _, in := range e.inbounds {
		ix := in.idx.Load()
		for _, id := range credIDs {
			if cs := ix.byID[id]; cs != nil {
				if n := cs.conns.Load(); n > 0 {
					cs.kick(n, time.Now())
					hit[id] = struct{}{}
				}
			}
		}
	}
	return len(hit), nil
}

func (e *eng) Observed() []statehash.Inbound {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]statehash.Inbound, 0, len(e.inbounds))
	for _, in := range e.sortedInbounds() {
		out = append(out, statehash.Inbound{Spec: in.spec, Creds: in.creds})
	}
	return out
}

func (e *eng) Health() []plugin.EngineHealth {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []plugin.EngineHealth
	for _, in := range e.sortedInbounds() {
		in.mu.Lock()
		h := plugin.EngineHealth{InboundID: in.spec.ID, State: in.state, Detail: in.detail, Restarts: in.restarts, Since: in.since}
		in.mu.Unlock()
		if in.cert.Info != nil { // ACME: only known once the certificate is issued, so Apply could not report it
			ci := in.cert.Info()
			h.CertPinSHA256, h.CertNotAfter = ci.PinSHA256, ci.NotAfter
		}
		out = append(out, h)
	}
	return out
}

func (e *eng) Close(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, in := range e.sortedInbounds() {
		e.drop(in)
	}
	return nil
}

func (e *eng) sortedInbounds() []*inbound {
	ids := make([]string, 0, len(e.inbounds))
	for id := range e.inbounds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*inbound, len(ids))
	for i, id := range ids {
		out[i] = e.inbounds[id]
	}
	return out
}

func cloneCreds(in []plugin.UserCred) []plugin.UserCred {
	out := make([]plugin.UserCred, len(in))
	for i, c := range in {
		out[i] = c
		out[i].Data = append([]byte(nil), c.Data...)
	}
	return out
}

// TraceStream/UntraceStream are part of server.TrafficLogger; per-stream stats are not used.
func (in *inbound) TraceStream(server.HyStream, *server.StreamStats) {}
func (in *inbound) UntraceStream(server.HyStream)                    {}

// outbound adapts engine.Egress to server.Outbound. The two UDP interfaces have the same methods but are
// distinct named types, so Go needs this shim.
type outbound struct {
	e  engine.Egress
	in *inbound
}

// forPerson is the egress for the person behind the connection: the node resolver counts its limits per person.
func (o outbound) forPerson(info *server.RequestInfo) engine.Egress {
	if info != nil && o.in != nil {
		if cs := o.in.idx.Load().byID[info.AuthID]; cs != nil {
			if owner := cs.owner.Load(); owner != nil {
				return engine.ForUser(o.e, owner.userID)
			}
		}
	}
	return o.e
}

func (o outbound) TCP(info *server.RequestInfo, addr string) (net.Conn, error) {
	var userID string
	if o.in != nil && o.in.e.torrentEnabled.Load() {
		userID = o.in.takeRequestUserID(addr)
	}
	c, err := o.forPerson(info).TCP(addr)
	if err != nil || o.in == nil || !o.in.e.torrentEnabled.Load() {
		return c, err
	}
	port := torrentPort(addr)
	return torrentguard.WrapTCP(c, func() {
		o.in.reportTorrent(torrentguard.ProtocolBitTorrentTCP, torrentguard.EvidenceTCPHandshake, "tcp", userID, port)
	}), nil
}
func (o outbound) CheckUDP(_ *server.RequestInfo, addr string) error { return o.e.CheckUDP(addr) }
func (o outbound) UDP(info *server.RequestInfo, addr string) (server.UDPConn, error) {
	var userID string
	if o.in != nil && o.in.e.torrentEnabled.Load() {
		userID = o.in.takeRequestUserID(addr)
	}
	c, err := o.forPerson(info).UDP(addr)
	if err != nil {
		return nil, err
	}
	if o.in != nil && o.in.e.torrentEnabled.Load() {
		return torrentguard.WrapUDP(c, func(protocol torrentguard.Protocol, evidence torrentguard.Evidence, addr string) {
			o.in.reportTorrent(protocol, evidence, "udp", userID, torrentPort(addr))
		}), nil
	}
	return c, nil
}

// reportTorrent names who tried, what matched and the destination port, never the destination address: that stays on the node.
func (in *inbound) reportTorrent(protocol torrentguard.Protocol, evidence torrentguard.Evidence, transport, userID, dstPort string) {
	if in == nil || in.e == nil || in.e.env.Event == nil {
		return
	}
	params := map[string]string{"protocol": transport, "torrent_protocol": string(protocol), "evidence": string(evidence)}
	if dstPort != "" {
		params["dst_port"] = dstPort
	}
	if userID != "" {
		params["user_id"] = userID
	}
	in.e.env.Event(engine.Event{Code: "torrent_attempt", InboundID: in.spec.ID, Warning: true, Params: params})
}
