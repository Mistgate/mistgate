package hostctl

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

// The host side of the L3 tunnel protocols (AmneziaWG). The engine builds the
// interface, its address and MTU; everything around it belongs to the agent and lives in ONE nft table of its own,
// "inet mistgate_awg", that is replaced as a whole, exactly like the hop table:
//
//   - masquerade of the client subnets (not for a tunnel whose egress is WARP: the WARP table masquerades to the
//     WARP address, two source-NAT rules for one flow would race by priority);
//   - an MSS clamp to the route MTU towards and from a tunnel interface;
//   - client isolation: a forwarded packet may not leave through another (or the same) tunnel interface, so client
//     A never reaches client B, not even across profiles (found on a test stand); and a forwarded packet from a tunnel
//     is dropped when its destination is not public unicast (private, CGNAT, loopback, link-local, multicast), as the
//     userspace engines do (egress.vet): no cloud metadata, no host-provider LAN. Towards a tunnel only the answers of
//     what a client began pass: nothing from another interface opens a connection to a client's device (the node's own
//     packets are not forwarded ones);
//   - an input policy for packets that arrive on a tunnel interface and are for the node itself: an echo request to the
//     tunnel's own address is answered, every other packet to a tunnel address (its own or another profile's) is
//     dropped, TCP 443 and the enabled client inbounds' ports are allowed at the host's other (public) addresses, and
//     everything else is dropped. The agent leaves SSH and its own AWG UDP listeners out of the allowlist;
//   - with "IPv6 for clients" off (Tunnel.RejectV6): IPv6 from a tunnel towards the uplink is rejected (chain nov6), not
//     dropped, so apps move to IPv4 immediately: TCP gets a RST (the only answer every stack and every userspace TCP
//     stack, Mihomo's included, turns into an instant failure; an ICMP error alone makes a Linux client wait for the first
//     SYN retransmission), the rest an ICMPv6 admin-prohibited (a fatal error for UDP sockets, unlike no-route);
//   - the node resolver's two ports, open on a tunnel's own address to that tunnel only (the dnat of port 53 of the
//     resolver's addresses to them is a table of its own, NftTunnelDNSTable);
//   - what a tunnel sends to the resolver's addresses (dnsdefaults.NodeResolver and NodeResolverBlock) is never
//     forwarded, whether the resolver is on or not: without the dnat it would reach the host's provider as plain DNS;
//   - one named counter per UDP port, AwgHealth.udp_rx_packets: 0 = the provider or a firewall, > 0 without a
//     handshake = the obfuscation parameters.

const (
	// NftTunnelTable is the table of the tunnel rules. The doctor treats it as ours.
	NftTunnelTable = "mistgate_awg"
	// NftTunnelDNSTable sends what a tunnel asks at the resolver's addresses (dnsdefaults.NodeResolver and
	// NodeResolverBlock) to the node resolver. It is apart from the tunnel table on purpose: a kernel without nft dnat then loses this DNS only, while a
	// refused tunnel table stops every AmneziaWG inbound.
	NftTunnelDNSTable = "mistgate_awg_dns"
	// NftWarpTable is the table of the WARP manager (internal/node/warp.NftTable, a test in cmd/mistgate-node keeps
	// the two equal); the doctor treats it as ours too, and the two tables are the only ones besides NftTable.
	NftWarpTable = "mistgate_warp"
	// TunnelIfacePrefix is the name prefix of every interface the AWG engine creates (awg.IfaceName, a test in
	// internal/node/awg keeps the two equal). Cleanup deletes links that carry it.
	TunnelIfacePrefix = "mgawg"
	// WarpIface is the WARP tunnel device (warp.DefaultIface, same test).
	WarpIface = "mgwarp"
)

// TunnelIface is the interface name of a tunnel inbound on a UDP port.
func TunnelIface(port uint16) string { return fmt.Sprintf("%s%d", TunnelIfacePrefix, port) }

// Tunnel is one tunnel interface as the firewall sees it.
type Tunnel struct {
	Iface            string // mgawg<port>
	Subnet4, Subnet6 netip.Prefix
	Addr4, Addr6     netip.Addr // the node's own addresses inside the subnets (.1)
	UDPPort          uint16
	// ViaWarp: the egress of this tunnel is WARP. No masquerade here, the WARP table does it.
	ViaWarp bool
	// RejectV6: "IPv6 for clients" is off on this node. IPv6 forwarded from this tunnel to anything but a tunnel
	// interface is answered with a TCP RST (TCP) or ICMPv6 admin-prohibited (the rest), so the app falls back to IPv4 at
	// once. The panel gives a client no IPv6 address of the tunnel here, but a config issued earlier still has one: it
	// keeps the ::/0 route (without it its real IPv6 would leave outside the tunnel). Not rendered for a ViaWarp
	// tunnel (the exit is Cloudflare's, not this node's uplink) or one without an IPv6 subnet.
	RejectV6 bool
	// DNSPorts are where the node resolver listens on Addr4, without blocking and with it: they are open to this tunnel and
	// the resolver's addresses lead to them. Zeros = no DNS for this tunnel, and no rule names a port.
	DNSPorts [2]uint16
}

func (t Tunnel) hasDNS() bool { return t.DNSPorts[0] != 0 && t.DNSPorts[1] != 0 }

// PublishedPort is a client-facing listener that packets from a tunnel may reach on the host's other addresses.
// Network must be "tcp" or "udp"; Port is uint32 so the renderer can reject values outside 1..65535.
type PublishedPort struct {
	Network string
	Port    uint32
}

// TunnelHost is the part of the host that the L3 protocols need beyond Host. The Linux host implements it, the stub
// accepts and does nothing; a caller type-asserts (`th, ok := host.(TunnelHost)`).
type TunnelHost interface {
	// SetTunnels atomically replaces the tunnel table with the rules of ts and the published listeners (no tunnels =
	// the table is deleted), and turns forwarding on: net.ipv4.ip_forward, and IPv6 forwarding when a tunnel has an IPv6
	// subnet. A call with the set that is already installed does nothing (the counters keep counting).
	SetTunnels(ctx context.Context, ts []Tunnel, published []PublishedPort) error
	// TunnelCounters returns, per UDP port of an installed tunnel, the datagrams received since the tunnel was first
	// installed by this process (a replacement of the table does not reset them).
	TunnelCounters(ctx context.Context) (map[uint16]uint64, error)
}

// V6FallbackHost is implemented by a host that can tell the IPv6 rule of the tunnel table is not the one asked for:
// the kernel refused nft reject, so IPv6 from the tunnels is dropped ("drop") or not filtered at all ("none"); "" = as asked.
type V6FallbackHost interface {
	TunnelV6Fallback() string
}

// TunnelDNSHost is implemented by a host that can send the DNS of the tunnels to the node resolver.
type TunnelDNSHost interface {
	// SetTunnelDNS replaces the DNS redirect table with one for ts (no tunnels = the table is deleted). An installed set is
	// left alone; a refused one is tried again at most every tunnelDNSRetryInterval and keeps returning its error.
	SetTunnelDNS(ctx context.Context, ts []Tunnel) error
}

// renderTunnelDNS renders the DNS table of tunnels that RenderTunnels accepted. It runs just before the usual dstnat
// chains, so a redirect of port 53 that something else on the host installed does not take the tunnels' DNS. dnat names the
// address: redirect would take the first one of the interface. Port 53 of dnsdefaults.NodeResolver goes to the resolver
// without blocking, port 53 of NodeResolverBlock to the one with it. A tunnel without ports has no rule; with no rule at all
// the script only deletes the table.
func renderTunnelDNS(ts []Tunnel) string {
	var b, rules strings.Builder
	fmt.Fprintf(&b, "add table %s %s\ndelete table %s %s\n", nftFamily, NftTunnelDNSTable, nftFamily, NftTunnelDNSTable)
	for _, t := range ts {
		if !t.hasDNS() {
			continue
		}
		for _, proto := range []string{"udp", "tcp"} {
			fmt.Fprintf(&rules, "\t\tiifname %q ip daddr %s %s dport 53 dnat ip to %s:%d\n", t.Iface, dnsdefaults.NodeResolver, proto, t.Addr4, t.DNSPorts[0])
			fmt.Fprintf(&rules, "\t\tiifname %q ip daddr %s %s dport 53 dnat ip to %s:%d\n", t.Iface, dnsdefaults.NodeResolverBlock, proto, t.Addr4, t.DNSPorts[1])
		}
	}
	if rules.Len() > 0 {
		fmt.Fprintf(&b, "table %s %s {\n\tchain pre {\n\t\ttype nat hook prerouting priority dstnat - 1; policy accept;\n%s\t}\n}\n", nftFamily, NftTunnelDNSTable, rules.String())
	}
	return b.String()
}

// ValidateTunnel checks one tunnel before it reaches nft. The strings that get into the script are interface names and
// address literals rendered by the netip package; the name is additionally restricted.
func ValidateTunnel(t Tunnel) error {
	switch {
	case !strings.HasPrefix(t.Iface, TunnelIfacePrefix) || len(t.Iface) > 15 || !ifaceNameOK(t.Iface):
		return fmt.Errorf("tunnel %q: interface name must be %s<port>", t.Iface, TunnelIfacePrefix)
	case !t.Subnet4.IsValid() || !t.Subnet4.Addr().Is4() || !t.Addr4.IsValid() || !t.Addr4.Is4() || !t.Subnet4.Contains(t.Addr4):
		return fmt.Errorf("tunnel %s: need an IPv4 subnet and the node address inside it", t.Iface)
	case t.Subnet6.IsValid() && (!t.Subnet6.Addr().Is6() || !t.Addr6.IsValid() || !t.Addr6.Is6() || !t.Subnet6.Contains(t.Addr6)):
		return fmt.Errorf("tunnel %s: bad IPv6 subnet or node address", t.Iface)
	case !t.Subnet6.IsValid() && t.Addr6.IsValid():
		return fmt.Errorf("tunnel %s: IPv6 node address without a subnet", t.Iface)
	case t.UDPPort == 0:
		return fmt.Errorf("tunnel %s: no UDP port", t.Iface)
	}
	return nil
}

func ifaceNameOK(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// Destinations a tunnel client may not reach through the node: what egress.vet refuses for the userspace engines as nft
// sets. 224.0.0.0/3 is multicast, class E and 255.255.255.255; 168.63.129.16 is Azure's address for its own machines.
const nonPublicV4 = "0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/3, 168.63.129.16"

// ::ffff:0:0/96 (IPv4-mapped) has no business on the wire, 2001::/32 is Teredo. NAT64 and 6to4 carry the IPv4 address
// they lead to, so only those with a refused one are dropped: a node without IPv4 reaches the rest through NAT64. The
// local-use NAT64 prefix is dropped whole: its operator chooses where the address sits in it.
var nonPublicV6 = "::, ::1, ::ffff:0:0/96, fc00::/7, fe80::/10, ff00::/8, 2001::/32, 64:ff9b:1::/48, " + inIPv6(nonPublicV4)

// inIPv6 is a list of IPv4 prefixes as they stand inside NAT64 (64:ff9b::/96) and 6to4 (2002::/16) addresses.
func inIPv6(list string) string {
	var nat64, sixToFour []string
	for _, s := range strings.Split(list, ", ") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			p = netip.PrefixFrom(netip.MustParseAddr(s), 32)
		}
		a := p.Addr().As4()
		n := netip.AddrFrom16([16]byte{1: 0x64, 2: 0xff, 3: 0x9b, 12: a[0], 13: a[1], 14: a[2], 15: a[3]})
		f := netip.AddrFrom16([16]byte{0: 0x20, 1: 0x02, 2: a[0], 3: a[1], 4: a[2], 5: a[3]})
		nat64 = append(nat64, netip.PrefixFrom(n, 96+p.Bits()).String())
		sixToFour = append(sixToFour, netip.PrefixFrom(f, 16+p.Bits()).String())
	}
	return strings.Join(append(nat64, sixToFour...), ", ")
}

// The verdict of the nov6 chain: reject answers at once (a RST for TCP, ICMPv6 admin-prohibited for the rest; icmpx maps
// to the ICMPv6 code for an IPv6 packet), drop is the fallback for a kernel without nft reject.
const (
	v6Reject = "reject with icmpx type admin-prohibited"
	v6Drop   = "drop"
)

// RenderTunnels returns the nft script that atomically replaces the tunnel table. `add` + `delete` first makes it work
// whether or not the table exists; nft applies a whole -f file as one transaction. No tunnels renders the delete only.
// TCP 443 is always included for a panel that shares the node's address; other published listeners are explicit.
func RenderTunnels(ts []Tunnel, published []PublishedPort) (string, error) {
	return renderTunnels(ts, v6Reject, published)
}

func normalizePublishedPorts(ports []PublishedPort) ([]PublishedPort, error) {
	seen := map[PublishedPort]bool{{Network: "tcp", Port: 443}: true}
	for _, p := range ports {
		if p.Port < 1 || p.Port > 65535 {
			return nil, fmt.Errorf("published %s port %d: port must be 1..65535", p.Network, p.Port)
		}
		if p.Network != "tcp" && p.Network != "udp" {
			return nil, fmt.Errorf("published port %d: network must be tcp or udp", p.Port)
		}
		seen[p] = true
	}
	out := make([]PublishedPort, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Network != out[j].Network {
			return out[i].Network < out[j].Network
		}
		return out[i].Port < out[j].Port
	})
	return out, nil
}

func publishedPortList(ports []PublishedPort, network string) string {
	var values []string
	for _, p := range ports {
		if p.Network == network {
			values = append(values, fmt.Sprint(p.Port))
		}
	}
	if len(values) < 2 {
		return strings.Join(values, "") // one port needs no set: 443 alone renders as before
	}
	return "{ " + strings.Join(values, ", ") + " }"
}

func equalPublishedPorts(a, b []PublishedPort) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func renderTunnels(ts []Tunnel, v6verdict string, published []PublishedPort) (string, error) {
	ports, err := normalizePublishedPorts(published)
	if err != nil {
		return "", err
	}
	sorted := append([]Tunnel(nil), ts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Iface < sorted[j].Iface })
	for i, t := range sorted {
		if err := ValidateTunnel(t); err != nil {
			return "", err
		}
		for _, o := range sorted[:i] {
			if o.Iface == t.Iface || o.UDPPort == t.UDPPort {
				return "", fmt.Errorf("tunnels %s and %s share an interface or a UDP port", o.Iface, t.Iface)
			}
			if o.Subnet4.Overlaps(t.Subnet4) || (o.Subnet6.IsValid() && t.Subnet6.IsValid() && o.Subnet6.Overlaps(t.Subnet6)) {
				return "", fmt.Errorf("tunnels %s and %s have overlapping client subnets", o.Iface, t.Iface)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "add table %s %s\ndelete table %s %s\n", nftFamily, NftTunnelTable, nftFamily, NftTunnelTable)
	if len(sorted) == 0 {
		return b.String(), nil
	}
	wild := fmt.Sprintf("%q", TunnelIfacePrefix+"*")
	fmt.Fprintf(&b, "table %s %s {\n", nftFamily, NftTunnelTable)
	for _, t := range sorted {
		fmt.Fprintf(&b, "\tcounter udp_%d {\n\t}\n", t.UDPPort)
	}

	// Input: count the datagrams at the UDP port (from anywhere), then the policy for packets arriving on a tunnel.
	b.WriteString("\tchain input {\n\t\ttype filter hook input priority filter; policy accept;\n")
	for _, t := range sorted {
		fmt.Fprintf(&b, "\t\tudp dport %d counter name udp_%d\n", t.UDPPort, t.UDPPort)
	}
	for _, t := range sorted {
		fmt.Fprintf(&b, "\t\tiifname %q ip daddr %s icmp type echo-request accept\n", t.Iface, t.Addr4)
		if t.hasDNS() {
			for _, proto := range []string{"udp", "tcp"} {
				fmt.Fprintf(&b, "\t\tiifname %q ip daddr %s %s dport %s accept\n", t.Iface, t.Addr4, proto, portPair(t.DNSPorts))
			}
		}
		if t.Subnet6.IsValid() {
			fmt.Fprintf(&b, "\t\tiifname %q ip6 daddr %s icmpv6 type echo-request accept\n", t.Iface, t.Addr6)
		}
	}
	// Only echo and DNS reach a tunnel's own address; other interfaces cannot reach its DNS sockets.
	addrs4, addrs6 := make([]string, 0, len(sorted)), []string{}
	var pairs [][2]uint16 // the agent gives every tunnel the same one
	dns4 := map[[2]uint16][]string{}
	for _, t := range sorted {
		addrs4 = append(addrs4, t.Addr4.String())
		if t.hasDNS() {
			if dns4[t.DNSPorts] == nil {
				pairs = append(pairs, t.DNSPorts)
			}
			dns4[t.DNSPorts] = append(dns4[t.DNSPorts], t.Addr4.String())
		}
		if t.Subnet6.IsValid() {
			addrs6 = append(addrs6, t.Addr6.String())
		}
	}
	for _, pair := range pairs {
		for _, proto := range []string{"udp", "tcp"} {
			fmt.Fprintf(&b, "\t\tiifname != \"lo\" ip daddr { %s } %s dport %s drop\n", strings.Join(dns4[pair], ", "), proto, portPair(pair))
		}
	}
	fmt.Fprintf(&b, "\t\tiifname %s ip daddr { %s } drop\n", wild, strings.Join(addrs4, ", "))
	if len(addrs6) > 0 {
		fmt.Fprintf(&b, "\t\tiifname %s ip6 daddr { %s } drop\n", wild, strings.Join(addrs6, ", "))
	}
	// Only listeners published to clients on the host's other addresses are reachable through a tunnel. TCP 443 stays
	// available for a panel that shares the node's address; the agent passes enabled inbounds, except SSH and AWG UDP ports.
	fmt.Fprintf(&b, "\t\tiifname %s tcp dport %s accept\n", wild, publishedPortList(ports, "tcp"))
	if udp := publishedPortList(ports, "udp"); udp != "" {
		fmt.Fprintf(&b, "\t\tiifname %s udp dport %s accept\n", wild, udp)
	}
	fmt.Fprintf(&b, "\t\tiifname %s drop\n\t}\n", wild)

	// Forward: no client-to-client traffic, no private or link-local destination beyond the node (cloud metadata at
	// 169.254.169.254, the host provider's LAN), and the MSS clamp in both directions of a tunnel. The destination rules
	// cover every tunnel, WARP-egress ones included (the WARP table has no filter chain of its own). The resolver's addresses
	// are dropped whatever the resolver's state: a packet the dnat took is a local one by now and does not come here.
	fmt.Fprintf(&b, "\tchain isolate {\n\t\ttype filter hook forward priority filter; policy accept;\n\t\tiifname %s oifname %s drop\n", wild, wild)
	fmt.Fprintf(&b, "\t\tiifname != %s oifname %s ct state { new, invalid, untracked } drop\n", wild, wild)
	fmt.Fprintf(&b, "\t\tiifname %s oifname != %s ip daddr { %s } drop\n", wild, wild, nonPublicV4)
	fmt.Fprintf(&b, "\t\tiifname %s ip daddr { %s, %s } drop\n", wild, dnsdefaults.NodeResolver, dnsdefaults.NodeResolverBlock)
	fmt.Fprintf(&b, "\t\tiifname %s oifname != %s ip6 daddr { %s } drop\n\t}\n", wild, wild, nonPublicV6)
	// "IPv6 for clients" off: reject (not drop) what a tunnel sends to the uplink over IPv6. icmpx maps to ICMPv6
	// "communication administratively prohibited" for IPv6 packets. TCP gets its RST first.
	//
	// The two rejects live in a chain of their own that only IPv6 is sent to. The TCP reset must not stand in one rule with
	// the family match: `nft list` prints "meta nfproto ipv6 meta l4proto tcp reject with tcp reset" without the family
	// (issue #73), so anything on the host that saves the ruleset and loads it back (netfilter-persistent, a reload of
	// nftables.service) would put a rule in the kernel that resets every IPv4 TCP connection of the tunnel too.
	var noV6 strings.Builder
	verdict := v6verdict
	if v6verdict == v6Reject {
		verdict = "jump nov6rej"
	}
	for _, t := range sorted {
		if t.RejectV6 && t.Subnet6.IsValid() && !t.ViaWarp {
			fmt.Fprintf(&noV6, "\t\tiifname %q oifname != %s meta nfproto ipv6 %s\n", t.Iface, wild, verdict)
		}
	}
	if noV6.Len() > 0 {
		if v6verdict == v6Reject {
			fmt.Fprintf(&b, "\tchain nov6rej {\n\t\tmeta l4proto tcp reject with tcp reset\n\t\t%s\n\t}\n", v6Reject)
		}
		fmt.Fprintf(&b, "\tchain nov6 {\n\t\ttype filter hook forward priority filter; policy accept;\n%s\t}\n", noV6.String())
	}
	fmt.Fprintf(&b, "\tchain clamp {\n\t\ttype filter hook forward priority mangle; policy accept;\n"+
		"\t\toifname %s tcp flags syn tcp option maxseg size set rt mtu\n"+
		"\t\tiifname %s tcp flags syn tcp option maxseg size set rt mtu\n\t}\n", wild, wild)

	var nat strings.Builder
	for _, t := range sorted {
		if t.ViaWarp {
			continue
		}
		fmt.Fprintf(&nat, "\t\tip saddr %s oifname != %s masquerade\n", t.Subnet4.Masked(), wild)
		if t.Subnet6.IsValid() {
			fmt.Fprintf(&nat, "\t\tip6 saddr %s oifname != %s masquerade\n", t.Subnet6.Masked(), wild)
		}
	}
	if nat.Len() > 0 {
		fmt.Fprintf(&b, "\tchain post {\n\t\ttype nat hook postrouting priority srcnat; policy accept;\n%s\t}\n", nat.String())
	}
	b.WriteString("}\n")
	return b.String(), nil
}

func portPair(p [2]uint16) string { return fmt.Sprintf("{ %d, %d }", p[0], p[1]) }

// TunnelsEqual reports whether two tunnel sets install the same rules (order does not matter).
func TunnelsEqual(a, b []Tunnel) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]Tunnel(nil), a...), append([]Tunnel(nil), b...)
	sort.Slice(x, func(i, j int) bool { return x[i].Iface < x[j].Iface })
	sort.Slice(y, func(i, j int) bool { return y[i].Iface < y[j].Iface })
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// NeedsV6 reports whether any tunnel has an IPv6 subnet (IPv6 forwarding is wanted).
func NeedsV6(ts []Tunnel) bool {
	for _, t := range ts {
		if t.Subnet6.IsValid() {
			return true
		}
	}
	return false
}
