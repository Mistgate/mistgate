package doctor

// Detail codes: the stable name of the fact line of a Result ("<check id>.<variant>", agent.proto
// DoctorResult.detail_code). The admin UI writes a localized sentence per code from Result.Params (the English
// Detail stays for logs, old panels and codes the UI does not know). A code is never renamed; add new ones.
// Params named in the comments are what the sentence of that code uses; numbers are plain decimal strings.
const (
	// disk_space: mount, used_pct, free_mb, inode_pct
	CodeDiskUsage      = "disk_space.usage"
	CodeDiskUnreadable = "disk_space.unreadable"
	// journald_size: journal_mb, cap_mb
	CodeJournalSize = "journald_size.size"
	CodeJournalNone = "journald_size.none"
	// dstate_tasks: stuck, tasks
	CodeDstateNone      = "dstate_tasks.none"
	CodeDstateStuck     = "dstate_tasks.stuck"
	CodeDstateLoadIdle  = "dstate_tasks.load_idle"
	CodeDstateStuckLoad = "dstate_tasks.stuck_load_idle"
	CodeDstateNoProc    = "dstate_tasks.no_proc"
	CodeDstateCut       = "dstate_tasks.interrupted"
	// time_sync: offset_s, ntp_synced (yes | no | unknown)
	CodeTimeOffset = "time_sync.offset"
	// resolver: domains, failed_count, failed, median_ms, p50_ms, p95_ms (lookup timings of the control domains)
	CodeResolverOK     = "resolver.ok"
	CodeResolverFailed = "resolver.failed"
	// ipv6: ipv6 (yes | no), connect (ok | failed), warp_inbounds, client_ipv6 (off), suggest (client_ipv6_off);
	// with a global address also iface (interface of the main-table ::/0 route; never mg*, wg*, awg* or other tunnels),
	// addrs (its stable global addresses "addr/plen", comma-separated, at most 4) and src (the kernel's source address
	// for an outbound IPv6 connection); each is omitted when unknown. An agent that holds addresses for the panel adds
	// owned ("addr=state", comma-separated: ok | missing | tentative | dad_failed | denied); a DAD failure or a missing
	// or denied one warns (owned_dad_failed, owned_missing) unless the result already warns
	CodeIPv6None           = "ipv6.none"
	CodeIPv6NoneWarp       = "ipv6.none_warp"
	CodeIPv6OK             = "ipv6.ok"
	CodeIPv6Stalls         = "ipv6.connect_failed"
	CodeIPv6ClientOff      = "ipv6.client_off" // outbound IPv6 fails, but "IPv6 for clients" is off: clients use IPv4
	CodeIPv6OwnedMissing   = "ipv6.owned_missing"
	CodeIPv6OwnedDADFailed = "ipv6.owned_dad_failed"
	// foreign_vpn: names, count, on_our_ports
	CodeVPNNone  = "foreign_vpn.none"
	CodeVPNFound = "foreign_vpn.found"
	CodeVPNClash = "foreign_vpn.clash"
	// foreign_nft: table_count, rules, tables, nat_tables, ports
	CodeNftClean = "foreign_nft.clean"
	CodeNftFound = "foreign_nft.found"
	CodeNftNat   = "foreign_nft.nat"
	CodeNftHits  = "foreign_nft.hits_ports"
	CodeNftNone  = "foreign_nft.no_nft"
	CodeNftError = "foreign_nft.unreadable"
	// port_conflicts: checked, inbound_id, port, network, process, hop_from, hop_to, hop_holders
	CodePortsOK        = "port_conflicts.ok"
	CodePortsNone      = "port_conflicts.none"
	CodePortsHop       = "port_conflicts.hop"
	CodePortsTLS       = "port_conflicts.tls"
	CodePortsFailedBnd = "port_conflicts.bind_failed"
	CodePortsHeld      = "port_conflicts.held"
	CodePortsNoTable   = "port_conflicts.no_table"
	// net_baseline: differs, notes (comma separated tokens, see baselineDiff)
	CodeBaselineOK    = "net_baseline.ok"
	CodeBaselineNotes = "net_baseline.ok_notes"
	CodeBaselineDiff  = "net_baseline.differs"
	// cert_expiry: checked, reason, days_left, inbound_id, server_name
	CodeCertOK         = "cert_expiry.ok"
	CodeCertAgent      = "cert_expiry.agent"
	CodeCertInbound    = "cert_expiry.inbound"
	CodeCertUnreadable = "cert_expiry.unreadable"
	CodeCertNone       = "cert_expiry.none"
	// memory_pressure: avail_pct, swap_pct, oom_kills (a number or "unknown")
	CodeMemUsage  = "memory_pressure.usage"
	CodeMemNoInfo = "memory_pressure.no_meminfo"
	// cpu_softirq: softirq_pct, cpu_pct, samples, need
	CodeCPULoad       = "cpu_softirq.load"
	CodeCPUCollecting = "cpu_softirq.collecting"
	// cpu_steal: steal_pct (mean), steal_max_pct, samples, need
	CodeStealLoad       = "cpu_steal.load"
	CodeStealCollecting = "cpu_steal.collecting"
	// conntrack_fill: count, max, fill_pct
	CodeConntrackFill      = "conntrack_fill.fill"
	CodeConntrackNotLoaded = "conntrack_fill.not_loaded"
	// agent_fds: fds, limit, used_pct
	CodeFDsUsage   = "agent_fds.usage"
	CodeFDsUnknown = "agent_fds.unknown"
	// kernel_headers: kernel, missing, mode (auto | kernel | userspace), virt
	CodeHeadersNoAwg     = "kernel_headers.no_awg"
	CodeHeadersContainer = "kernel_headers.container"
	CodeHeadersReady     = "kernel_headers.ready"
	CodeHeadersUserspace = "kernel_headers.userspace"
	CodeHeadersOptional  = "kernel_headers.optional"
	CodeHeadersMissing   = "kernel_headers.missing"
	// awg_backend: backend, version, mode, reason, hint
	CodeAwgNone        = "awg_backend.none"
	CodeAwgNoEngine    = "awg_backend.no_engine"
	CodeAwgRunning     = "awg_backend.running"
	CodeAwgForwardDrop = "awg_backend.forward_drop"
	CodeAwgUnavailable = "awg_backend.unavailable"
	// awg_backend.fallback: backend, version, mode, kernel, reason
	CodeAwgFallback = "awg_backend.fallback"
	// warp_path: state, backend, colo, inbounds, hint, error
	CodeWarpNoManager   = "warp_path.no_manager"
	CodeWarpUnused      = "warp_path.unused"
	CodeWarpNoAccount   = "warp_path.not_configured"
	CodeWarpHostClash   = "warp_path.host_clash"
	CodeWarpUp          = "warp_path.up"
	CodeWarpCheckFailed = "warp_path.check_failed"
	CodeWarpStarting    = "warp_path.starting"
	CodeWarpNoBackend   = "warp_path.no_backend"
	CodeWarpPausedUsed  = "warp_path.paused_used"
	CodeWarpPaused      = "warp_path.paused"
	CodeWarpDown        = "warp_path.down"
	CodeWarpUnknown     = "warp_path.unknown_state"
	// unit_generation: unit_gen, current, reason, from_gen, to_gen
	CodeUnitCurrent       = "unit_generation.current"
	CodeUnitOutdated      = "unit_generation.outdated"
	CodeUnitManual        = "unit_generation.not_systemd"
	CodeUnitOtherUnit     = "unit_generation.other_unit"
	CodeUnitUnknown       = "unit_generation.unknown"
	CodeUnitRefreshFailed = "unit_generation.refresh_failed"
	// security_updates: off (raw settings and timer states)
	CodeSecurityUpdatesOn           = "security_updates.on"
	CodeSecurityUpdatesNotInstalled = "security_updates.not_installed"
	CodeSecurityUpdatesOff          = "security_updates.off"
	CodeSecurityUpdatesNotAPT       = "security_updates.not_apt"
	CodeSecurityUpdatesNoSystemd    = "security_updates.no_systemd"
	CodeSecurityUpdatesEnabling     = "security_updates.enabling"
	CodeSecurityUpdatesEnableFailed = "security_updates.enable_failed"
	CodeSecurityUpdatesAutoReboot   = "security_updates.auto_reboot"
	// nftables: reason
	CodeNftablesOn            = "nftables.on"
	CodeNftablesMissing       = "nftables.missing"
	CodeNftablesInstalling    = "nftables.installing"
	CodeNftablesInstallFailed = "nftables.install_failed"
	// reality_target: hint (= the code's tail), inbound_id (the worst one), inbounds (every one with a bad target), target
	// (host:port), server_name, checked, days_left (expiring)
	CodeRealityOK           = "reality_target.ok"
	CodeRealityNone         = "reality_target.none"
	CodeRealityUnreachable  = "reality_target.unreachable"
	CodeRealityNoTLS13      = "reality_target.no_tls13"
	CodeRealityNoMLKEM      = "reality_target.no_mlkem"
	CodeRealityNameMismatch = "reality_target.name_mismatch"
	CodeRealityUntrusted    = "reality_target.untrusted"
	CodeRealityExpired      = "reality_target.expired"
	CodeRealityExpiring     = "reality_target.expiring"
	// host_firewall: ports (ours, "443/tcp,20000-30000/udp", at most 16); with UFW also policy (deny | reject | allow, incoming),
	// ours and foreign (rule counts), and on blocks denied (our ports another rule denies) and/or closed (nothing opens them),
	// blocked (both together). off also has ufw=1 when UFW is installed (it can be managed). When Mistgate manages UFW
	// (issue #82): managed=1, exceptions_json (the owner's exceptions), armed_until (unix, the rollback is waiting for a
	// confirm); after a rollback ran: rolled_back (unix), on whatever code then fits.
	CodeFirewallOff        = "host_firewall.off"
	CodeFirewallUFW        = "host_firewall.ufw"
	CodeFirewallManaged    = "host_firewall.managed"
	CodeFirewallBlocks     = "host_firewall.ufw_blocks"
	CodeFirewallFirewalld  = "host_firewall.firewalld"
	CodeFirewallUnreadable = "host_firewall.unreadable"
	// ssh_guard: ports (on: the SSH ports it limits, comma separated); hint (no_nft)
	CodeSSHGuardOn         = "ssh_guard.on"
	CodeSSHGuardOff        = "ssh_guard.off"
	CodeSSHGuardNoNft      = "ssh_guard.no_nft"
	CodeSSHGuardUnreadable = "ssh_guard.unreadable"
	// node_resolver: mode (self | servers | standby), latency_ms, error_code (probe_timeout | probe_failed | listen_failed |
	// firewall_failed), hint (fallback | tunnels_down)
	CodeNodeResolverOK       = "node_resolver.ok"
	CodeNodeResolverServers  = "node_resolver.ok_servers" // through the servers the owner gave the node
	CodeNodeResolverStandby  = "node_resolver.standby"    // off, forwards for those whose DNS it is
	CodeNodeResolverFallback = "node_resolver.fallback"
	CodeNodeResolverDown     = "node_resolver.down"
	CodeNodeResolverTunnels  = "node_resolver.tunnels_down" // no way in from the AmneziaWG tunnels; the other protocols are fine
	CodeNodeResolverPending  = "node_resolver.pending"
	CodeNodeResolverOff      = "node_resolver.off"
	// Any check: why it did not run. skip.unsupported has reason (English, from the host probe).
	CodeSkipUnsupported = "skip.unsupported"
	CodeSkipTimeout     = "skip.timeout"
	CodeSkipInternal    = "skip.internal"
	CodeSkipUnknown     = "skip.unknown_check"
)

// Codes lists every detail code, for the test that keeps the admin UI's wording in step.
var Codes = []string{
	CodeDiskUsage, CodeDiskUnreadable, CodeJournalSize, CodeJournalNone,
	CodeDstateNone, CodeDstateStuck, CodeDstateLoadIdle, CodeDstateStuckLoad, CodeDstateNoProc, CodeDstateCut,
	CodeTimeOffset, CodeResolverOK, CodeResolverFailed,
	CodeIPv6None, CodeIPv6NoneWarp, CodeIPv6OK, CodeIPv6Stalls, CodeIPv6ClientOff, CodeIPv6OwnedMissing, CodeIPv6OwnedDADFailed,
	CodeVPNNone, CodeVPNFound, CodeVPNClash,
	CodeNftClean, CodeNftFound, CodeNftNat, CodeNftHits, CodeNftNone, CodeNftError,
	CodePortsOK, CodePortsNone, CodePortsHop, CodePortsTLS, CodePortsFailedBnd, CodePortsHeld, CodePortsNoTable,
	CodeBaselineOK, CodeBaselineNotes, CodeBaselineDiff,
	CodeCertOK, CodeCertAgent, CodeCertInbound, CodeCertUnreadable, CodeCertNone,
	CodeMemUsage, CodeMemNoInfo, CodeCPULoad, CodeCPUCollecting,
	CodeHeadersNoAwg, CodeHeadersContainer, CodeHeadersReady, CodeHeadersUserspace, CodeHeadersOptional, CodeHeadersMissing,
	CodeAwgNone, CodeAwgNoEngine, CodeAwgRunning, CodeAwgForwardDrop, CodeAwgUnavailable, CodeAwgFallback,
	CodeWarpNoManager, CodeWarpUnused, CodeWarpNoAccount, CodeWarpHostClash, CodeWarpUp, CodeWarpCheckFailed, CodeWarpStarting,
	CodeWarpNoBackend, CodeWarpPausedUsed, CodeWarpPaused, CodeWarpDown, CodeWarpUnknown,
	CodeUnitCurrent, CodeUnitOutdated, CodeUnitManual, CodeUnitOtherUnit, CodeUnitUnknown, CodeUnitRefreshFailed,
	CodeSecurityUpdatesOn, CodeSecurityUpdatesNotInstalled, CodeSecurityUpdatesOff, CodeSecurityUpdatesNotAPT, CodeSecurityUpdatesNoSystemd,
	CodeSecurityUpdatesEnabling, CodeSecurityUpdatesEnableFailed, CodeSecurityUpdatesAutoReboot,
	CodeNftablesOn, CodeNftablesMissing, CodeNftablesInstalling, CodeNftablesInstallFailed,
	CodeStealLoad, CodeStealCollecting, CodeConntrackFill, CodeConntrackNotLoaded, CodeFDsUsage, CodeFDsUnknown,
	CodeRealityOK, CodeRealityNone, CodeRealityUnreachable, CodeRealityNoTLS13, CodeRealityNoMLKEM, CodeRealityNameMismatch,
	CodeRealityUntrusted, CodeRealityExpired, CodeRealityExpiring,
	CodeFirewallOff, CodeFirewallUFW, CodeFirewallManaged, CodeFirewallBlocks, CodeFirewallFirewalld, CodeFirewallUnreadable,
	CodeSSHGuardOn, CodeSSHGuardOff, CodeSSHGuardNoNft, CodeSSHGuardUnreadable,
	CodeNodeResolverOK, CodeNodeResolverServers, CodeNodeResolverStandby, CodeNodeResolverFallback, CodeNodeResolverDown, CodeNodeResolverTunnels,
	CodeNodeResolverPending, CodeNodeResolverOff,
	CodeSkipUnsupported, CodeSkipTimeout, CodeSkipInternal, CodeSkipUnknown,
}
