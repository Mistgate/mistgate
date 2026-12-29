package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/doctor"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/warp"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The L3 side of the agent (agent.proto "AWG AND WARP"): the node-level WARP manager,
// the firewall of the tunnel interfaces, the AWG health, and the capability list. Everything here runs on the
// worker goroutine like the rest of the reconcile, except the health readers, which are safe from any goroutine.
const (
	egressWarp = "warp"
	// errWarpNotConfigured is InboundResult.error of an inbound whose egress is WARP on a node without a WARP
	// configuration: it is not started, there is never a silent direct exit (agent.proto "AWG AND WARP").
	errWarpNotConfigured = "egress warp: not configured on this node"
)

// WarpManager is what the agent needs of internal/node/warp.Manager (the real one implements it; tests use a fake).
// The manager is handed to the engines through Config.Egress; the agent owns its lifecycle and feeds it the spec.
type WarpManager interface {
	// Apply makes the node match the spec: nil removes WARP, Enabled=false pauses it. Idempotent and cheap for a
	// spec it already runs (it only re-asserts the routing).
	Apply(ctx context.Context, spec *plugin.WarpSpec) error
	// Reconnect rebuilds a down tunnel without changing its account or routed subnets. False means it recovered already.
	Reconnect(ctx context.Context) (bool, error)
	// CheckNow retries one current failed check and reports whether WARP is down at its failure threshold.
	CheckNow(ctx context.Context) (checked, thresholdDown bool, err error)
	// SetRoutedSubnets sets the client subnets of the awg inbounds with egress "warp".
	SetRoutedSubnets(ctx context.Context, subnets []netip.Prefix) error
	// Configured says whether the node has a WARP configuration (paused included).
	Configured() bool
	// Health is the last measured state; ok=false when the node has no WARP.
	Health() (warp.Health, bool)
	// Preflight lists clashes with the host (routing table, rule preferences, a FORWARD drop policy); the doctor shows them.
	Preflight(ctx context.Context) []warp.Finding
	// Run drives the health checks until ctx ends.
	Run(ctx context.Context)
	// Cleanup removes everything the manager installed on the host.
	Cleanup(ctx context.Context) error
	// Reach fetches the sites through the tunnel and says which show a block page (agent.proto "WARP REACH").
	Reach(ctx context.Context, domains []string) (warp.ReachReport, error)
}

// SettingsAware is implemented by an engine whose configuration comes from NodeSettings (awg: the backend). The worker
// calls NodeSettings before every reconcile with the settings the agent holds; an engine that dropped its inbounds
// because of a change returns reset=true and every inbound of its protocol is applied again in the same reconcile.
type SettingsAware interface {
	NodeSettings(ctx context.Context, st *pb.NodeSettings) (reset bool)
}

// AwgBackend returns NodeSettings.awg_backend ("" = auto). The awg engine factory asks for it when it builds its
// backend, like the engines ask for DNS.
func (a *Agent) AwgBackend() string { return a.settings.Load().AwgBackend }

// ClientIPv6Disabled returns NodeSettings.client_ipv6_disabled: "IPv6 for clients" is off. The direct egress of the
// protocol engines asks for it on every dial, like the engines ask for DNS.
func (a *Agent) ClientIPv6Disabled() bool { return a.settings.Load().GetClientIpv6Disabled() }

// NodeResolverEnabled returns NodeSettings.node_resolver_enabled: the owner switched the node resolver on. The resolver asks
// for it on every session and query.
func (a *Agent) NodeResolverEnabled() bool { return a.settings.Load().GetNodeResolverEnabled() }

// NodeResolverStandby says this node is marked: a subscription may carry the address of its resolver, so switched off the
// resolver still forwards what comes to it. Once true it stays true.
func (a *Agent) NodeResolverStandby() bool { return a.resolverGiven.Load() }

// keepResolverGiven latches NodeSettings.node_resolver_standby. Every settings message goes through it before it is used or
// saved: none takes the latch back, an absent field included. It also writes the latch into st, for the saved model.
func (a *Agent) keepResolverGiven(st *pb.NodeSettings) {
	if st.GetNodeResolverStandby() {
		a.resolverGiven.Store(true)
	}
	if st == nil || !a.resolverGiven.Load() {
		return
	}
	st.NodeResolverStandby = true
	path := filepath.Join(a.cfg.StateDir, fileResolverGiven)
	if _, err := os.Stat(path); err == nil {
		return
	}
	// A failed write is tried again with the next settings.
	if err := writeFileAtomic(path, nil, 0o600); err != nil {
		a.log.Warn("the given resolver address is not saved", "code", "resolver_standby_store_failed", "err", err)
	}
}

// loadResolverGiven reads the latch back at start.
func (a *Agent) loadResolverGiven() {
	if _, err := os.Stat(filepath.Join(a.cfg.StateDir, fileResolverGiven)); err == nil {
		a.resolverGiven.Store(true)
	}
}

// switchesUnsaved says that the switch or the standby of the node resolver or the router gate came with a HelloAck and is not in the
// saved model yet.
func (a *Agent) switchesUnsaved() bool {
	m := a.snapshotModel()
	return m != nil && m.revision != 0 && (m.settings.GetNodeResolverEnabled() != a.NodeResolverEnabled() ||
		m.settings.GetNodeResolverStandby() != a.NodeResolverStandby() ||
		!proto.Equal(m.settings.GetRouterGate(), a.gateRole()))
}

// saveSwitches puts those into the saved model: a restart would bring back the old ones otherwise, a router's ended sign-in
// among them, for as long as the panel cannot be reached. Runs on the worker.
func (a *Agent) saveSwitches() {
	if !a.switchesUnsaved() {
		return
	}
	m := a.snapshotModel().clone()
	st := &pb.NodeSettings{}
	if m.settings != nil {
		st = proto.Clone(m.settings).(*pb.NodeSettings)
	}
	st.NodeResolverEnabled, st.NodeResolverStandby = a.NodeResolverEnabled(), a.NodeResolverStandby()
	st.RouterGate = a.gateRole()
	m.settings = st
	a.setModel(m)
	a.persistModel(m, false)
}

// WarpEvent turns an event of the WARP manager into an agent Event (warp_state, warp_needs_attention). The manager
// is built before the agent, so its Emit option calls this through a closure.
func (a *Agent) WarpEvent(ev warp.Event) {
	sev := pb.Severity_SEVERITY_INFO
	if ev.Warn {
		sev = pb.Severity_SEVERITY_WARNING
	}
	a.event(sev, ev.Code, "", ev.Params)
	if ev.Code == "warp_state" && a.doc != nil {
		// The doctor's warp_path would otherwise keep the old state for up to doctorEvery (a red line for minutes after
		// WARP is back up). The manager calls this with its lock held and the doctor reads the manager: hence the goroutine.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			a.recheck(ctx, warpPathChecks)
		}()
	}
}

// warpPathChecks are the doctor checks that describe the WARP tunnel; they run again on every WARP state change.
var warpPathChecks = []string{doctor.CheckWarpPath}

func (a *Agent) warpConfigured() bool { return a.cfg.Warp != nil && a.cfg.Warp.Configured() }

func (a *Agent) reconnectWarp(ctx context.Context) *pb.CommandResult {
	if a.cfg.Warp == nil {
		return &pb.CommandResult{Error: "unsupported_host"}
	}
	reconnected, err := a.cfg.Warp.Reconnect(ctx)
	if err != nil {
		return &pb.CommandResult{Error: err.Error()}
	}
	var affected uint32
	if reconnected {
		affected = 1
	}
	return &pb.CommandResult{Ok: true, Affected: affected}
}

// capabilities is the Hello.capabilities list of this build.
func (a *Agent) capabilities() []string {
	// Updates first: a panel that keeps 64 strings of a Hello cuts the tail, and without these it cannot update the agent.
	caps := a.upd.Capabilities()
	// A link-only agent updates over the link; a VPS panel derives update/1 and nets/1 from link-fetch/1.
	if a.linkOnly() {
		var link []string
		if slices.Contains(caps, agentcap.Update) {
			link = append(link, agentcap.UpdateLink)
			if slices.Contains(caps, agentcap.UpdateTimeout) {
				link = append(link, agentcap.UpdateTimeout)
			}
			if slices.Contains(caps, agentcap.UpdateGuard) {
				link = append(link, agentcap.UpdateGuard)
			}
		}
		caps = link
	}
	caps = append(caps, agentcap.Doctor, agentcap.Bandwidth, agentcap.ClientIPv6, agentcap.WSLink, agentcap.TCPCheck, agentcap.Decoy, agentcap.Links, agentcap.Links2, agentcap.Links3, agentcap.Journal, agentcap.Probe, agentcap.SNIScan, agentcap.Speed, agentcap.SpeedChannel, agentcap.SpeedMeter, agentcap.Debug, agentcap.LinkFetch, agentcap.SubHostControl, agentcap.SubMirror)
	if a.cfg.ResolverListen != nil && runtime.GOOS == "linux" {
		caps = append(caps, agentcap.NodeResolver, agentcap.NodeResolverStandby, agentcap.NodeResolverOpinion)
		if a.cfg.SetBlocklist != nil {
			caps = append(caps, agentcap.ResolverBlock)
		}
	}
	caps = append(caps, ipRegionCaps...)
	caps = append(caps, siteReachCaps...)
	if a.canOSUpdate() {
		caps = append(caps, agentcap.OSStatus)
		if a.cfg.OSUpdate != nil {
			caps = append(caps, agentcap.OSUpdate)
		}
	}
	if a.linkOnly() {
		caps = append(caps, agentcap.PanelLink) // an mTLS node ignores a panel link address (panellink.go)
	} else {
		caps = append(caps, agentcap.Nets)
	}
	if kernelDebugSupported() {
		caps = append(caps, agentcap.Debug2)
	}
	if _, ok := a.engines[awg.Protocol]; ok {
		caps = append(caps, agentcap.AWG, agentcap.AWGFallback)
	}
	if _, ok := a.engines["vless"]; ok {
		caps = append(caps, agentcap.VLESS, agentcap.VLESSUnknownKeys, agentcap.VLESSHelloKex, agentcap.VLESSTarget)
		if a.cfg.Certs != nil { // the site needs the certificate source
			caps = append(caps, agentcap.VLESSSelf, agentcap.VLESSTLS)
		}
	}
	if _, ok := a.engines["trusttunnel"]; ok {
		caps = append(caps, agentcap.TrustTunnel, agentcap.TrustTunnelH3, agentcap.TrustTunnelRefusals, agentcap.TrustTunnelTCPStalls)
	}
	if _, ok := a.engines["dnstunnel"]; ok {
		caps = append(caps, agentcap.DNSTunnel)
	}
	if _, ok := a.engines["mist"]; ok && a.cfg.Certs != nil {
		caps = append(caps, agentcap.Mist)
	}
	if a.sharesTCP() {
		caps = append(caps, agentcap.TCPShare)
		if a.cfg.Certs != nil { // the host's own site and a mirror's need the certificate source
			caps = append(caps, agentcap.SubHost, agentcap.SubMirrorServe, agentcap.RouterGate)
		}
	}
	if a.appliesUserRateLimit() {
		caps = append(caps, agentcap.UserRateLimit)
	}
	if a.cfg.Warp != nil {
		caps = append(caps, agentcap.Warp, agentcap.WarpReach)
	}
	if rh, ok := a.host.(hostctl.RelayHost); ok && rh.RelaySupported() {
		caps = append(caps, agentcap.RelayForward)
		if a.relayFwd != nil {
			caps = append(caps, agentcap.RelayForwardV6)
		}
	}
	if a.bridgeEntry != nil {
		caps = append(caps, agentcap.RelayReverse)
	}
	if hostctl.TorrentGuardSupported() {
		caps = append(caps, agentcap.TorrentGuard)
	}
	if _, ok := a.host.(hostctl.UDPCounter); ok {
		caps = append(caps, agentcap.UDPCheck)
	}
	if _, ok := a.firewallManager(); ok {
		caps = append(caps, agentcap.Firewall)
	}
	if a.country.canProbe() {
		caps = append(caps, agentcap.CountryProbe)
	}
	if a.ownedIPv6Host() != nil {
		caps = append(caps, agentcap.IPv6Addr)
	}
	if a.cfg.UnitGen >= 3 {
		caps = append(caps, agentcap.Unit3)
	}
	if a.cfg.UnitRefreshLauncher != nil {
		caps = append(caps, agentcap.UnitRefresh)
	}
	if a.cfg.AwgPrepare != nil && a.engines[awg.Protocol] != nil {
		caps = append(caps, agentcap.AWGPrepare)
	}
	return caps
}

// sharesTCP: the four engines that hold a TCP port or give up its site (VLESS, TrustTunnel, MTProto and Hysteria2) are all
// built in, so a port the panel puts two of them on is one this agent can share.
func (a *Agent) sharesTCP() bool {
	for _, p := range []string{"vless", "trusttunnel", "mtproto", "hysteria2"} {
		if _, ok := a.engines[p]; !ok {
			return false
		}
	}
	return true
}

// appliesUserRateLimit: some engine shares a bucket per person and none that shapes per credential cannot (an engine that
// shapes nothing, like awg, does not count: it ignores the device limit too). Otherwise the panel folds the person limit
// into the device limit for this agent.
func (a *Agent) appliesUserRateLimit() bool {
	found := false
	for _, e := range a.engines {
		c := e.Capabilities()
		if c.RateLimitPerUser {
			found = true
		} else if c.RateLimitPerCred {
			return false
		}
	}
	return found
}

// engineSettings hands NodeSettings to the engines that follow it.
func (a *Agent) engineSettings(ctx context.Context, next *model) {
	st := a.settings.Load()
	for _, p := range a.protocols {
		sa, ok := a.engines[p].(SettingsAware)
		if !ok || !sa.NodeSettings(ctx, st) {
			continue
		}
		a.log.Info("engine settings changed, inbounds are applied again", "protocol", p)
		for id, in := range next.inbounds {
			if in.spec.Protocol == p {
				delete(a.held, id)
			}
		}
	}
}

// syncWarp hands the WARP configuration of the model to the manager. It runs on every reconcile: the manager
// compares with what it runs and only re-asserts the routing for an unchanged spec (repairing a vanished device).
func (a *Agent) syncWarp(ctx context.Context, next *model) {
	if a.cfg.Warp == nil {
		if next.warp != nil && !a.warpNoted {
			a.warpNoted = true
			a.log.Warn("the panel sent a WARP configuration, this build has no WARP manager", "code", "warp_manager_unavailable")
		}
		return
	}
	err := a.cfg.Warp.Apply(ctx, next.warp)
	switch {
	case err == nil:
		a.warpErr = ""
	case a.warpErr != shortMsg(err):
		a.warpErr = shortMsg(err)
		a.log.Error("warp configuration not applied", "code", "warp_apply_failed", "err", err)
		a.event(pb.Severity_SEVERITY_ERROR, "warp_needs_attention", "", map[string]string{"reason": "apply_failed", "error": a.warpErr})
	}
}

func shortMsg(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// tunnelOf derives what the firewall needs from an enabled inbound that has a Tunnel.
func tunnelOf(spec plugin.InboundSpec) (hostctl.Tunnel, error) {
	t := spec.Tunnel
	if !t.AddrV4.IsValid() || !t.AddrV4.Addr().Is4() {
		return hostctl.Tunnel{}, errors.New("tunnel has no IPv4 address")
	}
	out := hostctl.Tunnel{
		Iface: hostctl.TunnelIface(spec.Listen.Port), Subnet4: t.AddrV4.Masked(), Addr4: t.AddrV4.Addr(),
		UDPPort: spec.Listen.Port, ViaWarp: spec.Egress == egressWarp,
	}
	if t.AddrV6.IsValid() {
		out.Subnet6, out.Addr6 = t.AddrV6.Masked(), t.AddrV6.Addr()
	}
	return out, hostctl.ValidateTunnel(out)
}

// tunnelPublishedPorts returns the enabled inbound listeners that a tunnel client may reach on the host's other
// addresses. TCP 443 is added by hostctl; SSH and the node's own AWG UDP ports stay behind the terminal drop.
func tunnelPublishedPorts(next *model, sshPorts []uint16) []hostctl.PublishedPort {
	ssh := map[uint16]bool{22: true} // the host falls back to 22 if sshd detection has no answer
	for _, port := range sshPorts {
		if port != 0 {
			ssh[port] = true
		}
	}
	awgUDP := map[uint16]bool{}
	for _, id := range next.ids() {
		spec := next.inbounds[id].spec
		if spec.Enabled && spec.Protocol == awg.Protocol && spec.Listen.Network == "udp" && spec.Listen.Port != 0 {
			awgUDP[spec.Listen.Port] = true
		}
	}
	seen := map[hostctl.PublishedPort]bool{}
	for _, id := range next.ids() {
		spec := next.inbounds[id].spec
		listen := spec.Listen
		if !spec.Enabled || listen.Port == 0 || (listen.Network != "tcp" && listen.Network != "udp") {
			continue
		}
		if listen.Network == "tcp" && ssh[listen.Port] || listen.Network == "udp" && awgUDP[listen.Port] {
			continue
		}
		seen[hostctl.PublishedPort{Network: listen.Network, Port: uint32(listen.Port)}] = true
		for _, side := range plugin.SideListens(spec) { // TrustTunnel's HTTP/3 socket, when h3 is on
			if side.Port != 0 && (side.Network == "tcp" || side.Network == "udp") &&
				!(side.Network == "tcp" && ssh[side.Port]) && !(side.Network == "udp" && awgUDP[side.Port]) {
				seen[hostctl.PublishedPort{Network: side.Network, Port: uint32(side.Port)}] = true
			}
		}
		// the HTTPS site of Hysteria2 (TCP 443 is also kept unconditionally by hostctl)
		if port := plugin.Hy2SitePort(spec); port != 0 && !ssh[port] {
			seen[hostctl.PublishedPort{Network: "tcp", Port: uint32(port)}] = true
		}
	}
	ports := make([]hostctl.PublishedPort, 0, len(seen))
	for port := range seen {
		ports = append(ports, port)
	}
	slices.SortFunc(ports, func(a, b hostctl.PublishedPort) int {
		return cmp.Or(strings.Compare(a.Network, b.Network), cmp.Compare(a.Port, b.Port))
	})
	return ports
}

// syncTunnels installs the firewall of the tunnel interfaces and the WARP routes of their client subnets. It runs
// BEFORE the engines are applied: an interface must never exist for a moment without its isolation rules, and an
// inbound whose egress is WARP must never serve while its subnet is not routed into the WARP table (its clients would
// leave directly). When a step fails, the inbounds that depend on it are blocked for this reconcile: they are not
// started (or are removed) and say why in InboundResult.error, which is what "fail closed" means for them.
func (a *Agent) syncTunnels(ctx context.Context, next *model) {
	a.blocked = map[string]string{}
	resolverOn := a.cfg.ResolverListen != nil && (a.NodeResolverEnabled() || a.NodeResolverStandby())
	var ts []hostctl.Tunnel
	var warpSubnets []netip.Prefix
	warpOf := map[string]bool{}
	for _, id := range next.ids() {
		spec := next.inbounds[id].spec
		if !spec.Enabled {
			continue
		}
		if spec.Egress == egressWarp && !a.warpConfigured() {
			a.blocked[id] = errWarpNotConfigured
			continue
		}
		if spec.Tunnel.IsZero() {
			continue
		}
		t, err := tunnelOf(spec)
		if err != nil {
			continue // the engine reports the bad spec itself
		}
		t.RejectV6 = a.settings.Load().GetClientIpv6Disabled() // "IPv6 for clients" off (renders only for a direct tunnel with IPv6)
		// Two tunnels may not share an interface or overlap in client subnets (the firewall could not tell their clients
		// apart, and one would reach the other). The panel prevents it; if it happens anyway only the later inbound (ids
		// are visited in order) is blocked, not every tunnel of the node.
		if other := overlapping(ts, t); other != "" {
			a.blocked[id] = "tunnel overlaps " + other + ": client subnets and interfaces must be distinct"
			continue
		}
		ts = append(ts, t)
		if t.ViaWarp {
			warpOf[id] = true
			warpSubnets = append(warpSubnets, t.Subnet4)
			if t.Subnet6.IsValid() {
				warpSubnets = append(warpSubnets, t.Subnet6)
			}
		}
	}

	if a.cfg.Warp != nil && (len(warpSubnets) > 0 || a.warpRouted) {
		if err := a.cfg.Warp.SetRoutedSubnets(ctx, warpSubnets); err != nil {
			msg := "warp routing: " + shortMsg(err)
			a.log.Error("warp routing of the client subnets failed", "code", "warp_client_routes_failed", "err", err)
			for id := range warpOf {
				a.blocked[id] = msg
			}
			if a.warpRouteErr != msg {
				a.event(pb.Severity_SEVERITY_ERROR, "warp_needs_attention", "", map[string]string{"reason": "routing_failed", "error": msg})
			}
			a.warpRouteErr = msg
		} else {
			a.warpRouteErr = ""
			a.warpRouted = len(warpSubnets) > 0
		}
	}

	th, ok := a.host.(hostctl.TunnelHost)
	if !ok {
		a.noteResolverTunnels(false, false)
		a.syncTorrentGuard(ctx, next, nil, false)
		return
	}
	// The resolver's sockets come before the tables: the tables name the ports that opened. Switched off, nothing is done
	// here, and the sockets are closed after the table (syncResolver).
	var listenErr error
	if resolverOn {
		listenErr = a.openResolver(next, ts)
	}
	if len(ts) == 0 && !a.tunUsed {
		// the redirect of the last tunnel was not deleted, or sockets are open behind a table that never stood
		if a.resolverErr != "" || a.resolverUp {
			a.syncResolver(ctx, nil, resolverOn, listenErr)
		}
		a.noteResolverTunnels(false, false)
		a.syncTorrentGuard(ctx, next, nil, true)
		return
	}
	if err := th.SetTunnels(ctx, ts, tunnelPublishedPorts(next, a.host.SSHPorts())); err != nil {
		msg := "tunnel firewall: " + shortMsg(err)
		if a.nftNote(err) != nil { // a missing nft is said once (nft.go), not at every sweep
			a.log.Error("tunnel firewall not installed", "code", "tunnel_firewall_failed", "err", err)
		}
		for _, t := range ts {
			for _, id := range next.ids() {
				if hostctl.TunnelIface(next.inbounds[id].spec.Listen.Port) == t.Iface && !next.inbounds[id].spec.Tunnel.IsZero() {
					a.blocked[id] = msg
				}
			}
		}
		if a.tunErr != msg {
			a.event(pb.Severity_SEVERITY_ERROR, "tunnel_failed", "", map[string]string{"error": msg})
		}
		a.tunErr = msg
		a.noteResolverTunnels(listenErr != nil && len(ts) > 0, resolverOn && len(ts) > 0)
		if !resolverOn {
			a.syncResolver(ctx, nil, false, nil) // the switch-off does not wait for the firewall
		}
		a.syncTorrentGuard(ctx, next, nil, false)
		return
	}
	a.tunErr = ""
	redirectErr := a.syncResolver(ctx, ts, resolverOn, listenErr)
	// Without a tunnel nobody misses the sockets or the redirect: the log says what failed, the report does not.
	a.noteResolverTunnels(listenErr != nil && len(ts) > 0, redirectErr != nil && resolverOn && len(ts) > 0)
	if h, ok := a.host.(hostctl.V6FallbackHost); ok {
		if mode := h.TunnelV6Fallback(); mode != a.tunV6 {
			previous := a.tunV6
			a.tunV6 = mode
			if mode != "" {
				a.log.Warn("the kernel refused nft reject: IPv6 from the tunnels is not rejected", "code", "tunnel_v6_reject_unsupported", "fallback", mode)
				a.event(pb.Severity_SEVERITY_WARNING, "tunnel_v6_fallback", "", map[string]string{"mode": mode})
			} else if previous != "" && tunnelRejectRequested(ts) {
				a.event(pb.Severity_SEVERITY_INFO, "tunnel_v6_recovered", "", nil)
			}
		}
	}
	a.tunUsed = len(ts) > 0
	a.syncTorrentGuard(ctx, next, ts, true)
}

// openResolver keeps the resolver's sockets on the addresses of ts and writes their ports into the tunnels that are served.
// The tables are rendered from those, so a socket that did not open leaves its tunnel without DNS rules, never without its
// table. A node whose resolver never served and has no tunnel is not touched.
func (a *Agent) openResolver(next *model, ts []hostctl.Tunnel) error {
	if a.cfg.ResolverListen == nil || (len(ts) == 0 && !a.resolverUsed) {
		return nil
	}
	served, err := a.listenResolver(next, ts)
	a.resolverUp = len(served) > 0
	a.resolverUsed = true
	for i := range ts {
		if slices.Contains(served, ts[i].Addr4) {
			ts[i].DNSPorts = a.resolverPorts
		}
	}
	return err
}

// listenResolver opens the sockets on the first pair of ports that nothing of the desired state listens on and that opens on
// a tunnel address, trying the pair the agent holds before the others: while that one opens, the rules of nft and UFW do not
// move with every port that comes free.
func (a *Agent) listenResolver(next *model, ts []hostctl.Tunnel) ([]netip.Addr, error) {
	want := make([]netip.Prefix, 0, len(ts))
	for _, t := range ts {
		want = append(want, netip.PrefixFrom(t.Addr4, t.Subnet4.Bits()))
	}
	if len(want) == 0 {
		return a.cfg.ResolverListen(want, a.resolverPorts)
	}
	pairs := slices.Clone(dnsdefaults.NodeResolverPortPairs[:])
	if i := slices.Index(pairs, a.resolverPorts); i > 0 {
		pairs = slices.Insert(slices.Delete(pairs, i, i+1), 0, a.resolverPorts)
	}
	var errs []error
	for _, pair := range pairs {
		// Our sockets would come first and the wildcard bind of the other one would fail: the owner's port wins.
		if err := pairUser(next, pair); err != nil {
			errs = append(errs, err)
			continue
		}
		served, err := a.cfg.ResolverListen(want, pair)
		if len(served) > 0 {
			if a.resolverPorts != pair {
				a.log.Info("the node resolver's ports", "port", pair[0], "blocking_port", pair[1])
				a.resolverPorts = pair
			}
			return served, err
		}
		errs = append(errs, err)
	}
	_, err := a.cfg.ResolverListen(nil, a.resolverPorts) // the held pair may be a listener's of the node by now
	return nil, errors.Join(append(errs, err)...)
}

// pairUser says which port of pair the desired state listens on, and what does; nil = none.
func pairUser(next *model, pair [2]uint16) error {
	for _, port := range pair {
		if by := portUser(next, port); by != "" {
			return fmt.Errorf("port %d is used by %s", port, by)
		}
	}
	return nil
}

// syncResolver redirects DNS to the sockets openResolver left, once the tunnel table stands. Port 53 is redirected and UFW
// opened only for sockets that are open. A failure costs the tunnels the node's DNS, never the VPN: no inbound is blocked
// for it. on says the resolver serves: switched on, or on standby. Otherwise it does nothing at all, except to close the
// sockets and take down once what it had put up. It returns what the redirect failed with.
func (a *Agent) syncResolver(ctx context.Context, ts []hostctl.Tunnel, on bool, listenErr error) (redirectErr error) {
	if a.cfg.ResolverListen == nil || (!on && !a.resolverUsed) {
		return nil
	}
	errs := []error{listenErr}
	if !on {
		ts = nil
		_, err := a.cfg.ResolverListen(nil, a.resolverPorts)
		errs = append(errs, err)
		a.resolverUp = false
	}
	up := slices.DeleteFunc(slices.Clone(ts), func(t hostctl.Tunnel) bool { return t.DNSPorts == [2]uint16{} })
	if h, ok := a.host.(hostctl.TunnelDNSHost); ok {
		redirectErr = h.SetTunnelDNS(ctx, up)
		errs = append(errs, redirectErr)
	}
	msg := ""
	if err := errors.Join(errs...); err != nil {
		msg = shortMsg(err)
	}
	if msg != a.resolverErr {
		if msg != "" {
			a.log.Warn("the node resolver does not answer on every tunnel address", "code", "resolver_listen_failed", "err", msg)
		} else {
			a.log.Info("the node resolver is as asked on the tunnel addresses", "tunnels", len(up))
		}
		a.resolverErr = msg
	}
	a.resolverUsed = on || msg != ""
	return redirectErr
}

// portUser names what the desired state listens with on port, TCP or UDP; "" = nothing.
func portUser(next *model, port uint16) string {
	for _, id := range next.ids() {
		s := next.inbounds[id].spec
		if !s.Enabled {
			continue
		}
		if s.Listen.Port == port || plugin.Hy2SitePort(s) == port || slices.ContainsFunc(plugin.SideListens(s), func(l plugin.Listen) bool { return l.Port == port }) {
			return "inbound " + id
		}
	}
	for _, f := range next.relays {
		if f.Port == port {
			return "relay " + f.ID
		}
	}
	if next.bridgeServe != nil && next.bridgeServe.Port == port {
		return "bridge-site"
	}
	return ""
}

func tunnelRejectRequested(ts []hostctl.Tunnel) bool {
	for _, t := range ts {
		if t.RejectV6 && t.Subnet6.IsValid() && !t.ViaWarp {
			return true
		}
	}
	return false
}

// blockedFail is the failure of an inbound that may not run now. A running one is stopped: no engine keeps serving
// when the host side of its path is gone. Remove is idempotent and runs whatever the held result says: a failed live
// update leaves the old interface up.
func (a *Agent) blockedFail(ctx context.Context, spec plugin.InboundSpec, why string) error {
	if e := a.engines[spec.Protocol]; e != nil {
		if err := a.removeEngine(ctx, spec.Protocol, e, spec.ID); err != nil {
			a.log.Warn("remove blocked inbound", "code", "blocked_inbound_remove_failed", "inbound", spec.ID, "err", err)
		}
	}
	return errors.New(why)
}

// awgHealth fills InboundHealth.awg from the awg engine and the UDP counters of the tunnel table. It resets the
// engine's unknown_peer_events, so it runs exactly once per batch.
func (a *Agent) awgHealth(ctx context.Context, byInbound map[string]*pb.InboundHealth) {
	e, ok := a.engines[awg.Protocol].(awg.HealthReporter)
	if !ok {
		return
	}
	rows := e.AwgHealth()
	if len(rows) == 0 {
		return
	}
	var counters map[uint16]uint64
	if th, ok := a.host.(hostctl.TunnelHost); ok {
		c, err := th.TunnelCounters(ctx)
		if err != nil {
			a.log.Debug("tunnel counters", "err", err)
		}
		counters = c
	}
	m := a.snapshotModel()
	for _, r := range rows {
		ih := byInbound[r.InboundID]
		if ih == nil {
			continue
		}
		h := &pb.AwgHealth{
			Backend: r.Backend, BackendVersion: r.BackendVersion, IfaceUp: r.IfaceUp, Peers: r.Peers,
			PeersHandshaken: r.PeersHandshaken, PeersOnline: r.PeersOnline, UnknownPeerEvents: r.UnknownPeerEvents,
		}
		if r.NewestHandshakeUnix > 0 {
			h.NewestHandshakeUnix = a.panelTime(time.Unix(r.NewestHandshakeUnix, 0)).Unix()
		}
		if in := m.inbounds[r.InboundID]; in != nil {
			h.UdpRxPackets = counters[in.spec.Listen.Port]
		}
		ih.Awg = h
	}
}

// l3Health adds the AWG health of the inbounds and the node-level WARP health to a stats batch.
func (a *Agent) l3Health(ctx context.Context, b *pb.StatsBatch, off time.Duration) {
	byID := make(map[string]*pb.InboundHealth, len(b.Health))
	for _, h := range b.Health {
		byID[h.InboundId] = h
	}
	a.awgHealth(ctx, byID)
	if a.cfg.Warp != nil {
		if h, ok := a.cfg.Warp.Health(); ok {
			b.Warp = warpHealthToPB(h, off)
		}
	}
}

// AwgPeers counts the AmneziaWG devices of the enabled awg inbounds: the userspace fallback's memory ceiling asks for it
// when it builds the engine (awg.Options.Peers).
func (a *Agent) AwgPeers() int {
	m := a.snapshotModel()
	n := 0
	for _, id := range m.ids() {
		if in := m.inbounds[id]; in.spec.Protocol == awg.Protocol && in.spec.Enabled {
			n += len(in.creds)
		}
	}
	return n
}

// AwgModuleReprober is what the awg engine offers the doctor fix awg_module_repair (cmd/mistgate-node's wrapper does):
// when the engine runs on the userspace fallback and the kernel backend is usable now, drop the engine and say so.
type AwgModuleReprober interface {
	ReprobeKernel(ctx context.Context) (moved bool, err error)
}

// backendStatuser is what an awg engine offers the doctor (awg.Engine and the lazy wrapper of cmd/mistgate-node do).
type backendStatuser interface{ BackendStatus() awg.BackendStatus }

// awgStatuser returns the awg engine's status source without asking it anything: asking may make a lazy engine probe for
// its backend, which belongs to the first awg inbound (or the doctor check of a node that has one), not to the startup.
func (a *Agent) awgStatuser() (backendStatuser, bool) {
	s, ok := a.engines[awg.Protocol].(backendStatuser)
	return s, ok
}

// isBackendUnavailable says whether an engine error is the awg "no usable backend" failure.
func isBackendUnavailable(err error) bool {
	return err != nil && strings.Contains(err.Error(), awg.ReasonBackendUnavailable)
}

// overlapping returns the interface of the first accepted tunnel that t clashes with, or "".
func overlapping(accepted []hostctl.Tunnel, t hostctl.Tunnel) string {
	for _, o := range accepted {
		if o.Iface == t.Iface || o.Subnet4.Overlaps(t.Subnet4) || (o.Subnet6.IsValid() && t.Subnet6.IsValid() && o.Subnet6.Overlaps(t.Subnet6)) {
			return o.Iface
		}
	}
	return ""
}
