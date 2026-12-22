package hostctl

import (
	"net/netip"
	"strings"
	"testing"
)

func tun(port uint16, sub string, v6 string) Tunnel {
	p := netip.MustParsePrefix(sub)
	t := Tunnel{Iface: TunnelIface(port), Subnet4: p.Masked(), Addr4: p.Addr().Next(), UDPPort: port}
	if p.Addr().Is4() && p.Addr() != p.Masked().Addr() {
		t.Addr4 = p.Addr()
	}
	if v6 != "" {
		q := netip.MustParsePrefix(v6)
		t.Subnet6, t.Addr6 = q.Masked(), q.Masked().Addr().Next()
	}
	return t
}

func TestRenderTunnelsGolden(t *testing.T) {
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	b := tun(40001, "10.66.8.0/22", "")
	b.ViaWarp = true
	got, err := RenderTunnels([]Tunnel{a, b}, []PublishedPort{
		{Network: "tcp", Port: 8443},
		{Network: "udp", Port: 3478},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `add table inet mistgate_awg
delete table inet mistgate_awg
table inet mistgate_awg {
	counter udp_40001 {
	}
	counter udp_51842 {
	}
	chain input {
		type filter hook input priority filter; policy accept;
		udp dport 40001 counter name udp_40001
		udp dport 51842 counter name udp_51842
		iifname "mgawg40001" ip daddr 10.66.8.1 icmp type echo-request accept
		iifname "mgawg51842" ip daddr 10.66.4.1 icmp type echo-request accept
		iifname "mgawg51842" ip6 daddr fd66:66:0:1::1 icmpv6 type echo-request accept
		iifname "mgawg*" ip daddr { 10.66.8.1, 10.66.4.1 } drop
		iifname "mgawg*" ip6 daddr { fd66:66:0:1::1 } drop
		iifname "mgawg*" tcp dport { 443, 8443 } accept
		iifname "mgawg*" udp dport 3478 accept
		iifname "mgawg*" drop
	}
	chain isolate {
		type filter hook forward priority filter; policy accept;
		iifname "mgawg*" oifname "mgawg*" drop
		iifname != "mgawg*" oifname "mgawg*" ct state { new, invalid, untracked } drop
		iifname "mgawg*" oifname != "mgawg*" ip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/3, 168.63.129.16 } drop
		iifname "mgawg*" ip daddr { 192.0.2.53, 192.0.2.54 } drop
		iifname "mgawg*" oifname != "mgawg*" ip6 daddr { ::, ::1, ::ffff:0:0/96, fc00::/7, fe80::/10, ff00::/8, 2001::/32, 64:ff9b:1::/48, 64:ff9b::/104, 64:ff9b::a00:0/104, 64:ff9b::6440:0/106, 64:ff9b::7f00:0/104, 64:ff9b::a9fe:0/112, 64:ff9b::ac10:0/108, 64:ff9b::c0a8:0/112, 64:ff9b::e000:0/99, 64:ff9b::a83f:8110/128, 2002::/24, 2002:a00::/24, 2002:6440::/26, 2002:7f00::/24, 2002:a9fe::/32, 2002:ac10::/28, 2002:c0a8::/32, 2002:e000::/19, 2002:a83f:8110::/48 } drop
	}
	chain clamp {
		type filter hook forward priority mangle; policy accept;
		oifname "mgawg*" tcp flags syn tcp option maxseg size set rt mtu
		iifname "mgawg*" tcp flags syn tcp option maxseg size set rt mtu
	}
	chain post {
		type nat hook postrouting priority srcnat; policy accept;
		ip saddr 10.66.4.0/22 oifname != "mgawg*" masquerade
		ip6 saddr fd66:66:0:1::/64 oifname != "mgawg*" masquerade
	}
}
`
	if got != want {
		t.Fatalf("ruleset mismatch:\n%s", got)
	}
	// The resolver on adds the accept and drop rules of its two ports, and nothing else.
	a.DNSPorts, b.DNSPorts = [2]uint16{15353, 15354}, [2]uint16{15353, 15354}
	got, err = RenderTunnels([]Tunnel{a, b}, []PublishedPort{
		{Network: "tcp", Port: 8443},
		{Network: "udp", Port: 3478},
	})
	if err != nil {
		t.Fatal(err)
	}
	const off = `		iifname "mgawg40001" ip daddr 10.66.8.1 icmp type echo-request accept
		iifname "mgawg51842" ip daddr 10.66.4.1 icmp type echo-request accept
		iifname "mgawg51842" ip6 daddr fd66:66:0:1::1 icmpv6 type echo-request accept
`
	const on = `		iifname "mgawg40001" ip daddr 10.66.8.1 icmp type echo-request accept
		iifname "mgawg40001" ip daddr 10.66.8.1 udp dport { 15353, 15354 } accept
		iifname "mgawg40001" ip daddr 10.66.8.1 tcp dport { 15353, 15354 } accept
		iifname "mgawg51842" ip daddr 10.66.4.1 icmp type echo-request accept
		iifname "mgawg51842" ip daddr 10.66.4.1 udp dport { 15353, 15354 } accept
		iifname "mgawg51842" ip daddr 10.66.4.1 tcp dport { 15353, 15354 } accept
		iifname "mgawg51842" ip6 daddr fd66:66:0:1::1 icmpv6 type echo-request accept
		iifname != "lo" ip daddr { 10.66.8.1, 10.66.4.1 } udp dport { 15353, 15354 } drop
		iifname != "lo" ip daddr { 10.66.8.1, 10.66.4.1 } tcp dport { 15353, 15354 } drop
`
	if got != strings.Replace(want, off, on, 1) {
		t.Fatalf("ruleset with the resolver:\n%s", got)
	}
}

func TestRenderTunnelsAllowsHTTPSBeforeLocalDrop(t *testing.T) {
	rules, err := RenderTunnels([]Tunnel{tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")}, []PublishedPort{{Network: "tcp", Port: 8443}})
	if err != nil {
		t.Fatal(err)
	}
	allow := `iifname "mgawg*" tcp dport { 443, 8443 } accept`
	udpAllow := `iifname "mgawg*" udp dport {`
	drop := `iifname "mgawg*" drop`
	own4 := `iifname "mgawg*" ip daddr { 10.66.4.1 } drop`
	own6 := `iifname "mgawg*" ip6 daddr { fd66:66:0:1::1 } drop`
	allowAt, dropAt := strings.Index(rules, allow), strings.Index(rules, drop)
	own4At, own6At := strings.Index(rules, own4), strings.Index(rules, own6)
	if allowAt < 0 {
		t.Fatalf("published TCP access to the node is not allowed:\n%s", rules)
	}
	if strings.Contains(rules, udpAllow) {
		t.Fatalf("an empty UDP allowlist was rendered:\n%s", rules)
	}
	// the tunnel's own address stays closed: published ports are open only at the host's other addresses
	if own4At < 0 || own4At > allowAt || own6At < 0 || own6At > allowAt {
		t.Fatalf("the IPv4 and IPv6 tunnel addresses must be dropped before published ports are allowed:\n%s", rules)
	}
	if dropAt < 0 || allowAt > dropAt {
		t.Fatalf("published-port allow must precede the local-service drop:\n%s", rules)
	}
	for _, forbidden := range []string{`tcp dport 22 accept`, `tcp dport 18089 accept`, `tcp dport 18443 accept`} {
		if strings.Contains(rules, forbidden) {
			t.Fatalf("management port escaped the local-service drop: %s\n%s", forbidden, rules)
		}
	}
	if !strings.Contains(rules, `tcp dport { 443, 8443 } accept`) {
		t.Fatalf("TCP 443 was not retained with the configured TCP listener:\n%s", rules)
	}
}

func TestRenderTunnelsOrderAndEmpty(t *testing.T) {
	a, b := tun(51842, "10.66.4.0/22", ""), tun(40001, "10.66.8.0/22", "")
	portsA := []PublishedPort{{Network: "udp", Port: 9000}, {Network: "tcp", Port: 8443}, {Network: "tcp", Port: 8443}}
	portsB := []PublishedPort{{Network: "tcp", Port: 8443}, {Network: "udp", Port: 9000}}
	x, _ := RenderTunnels([]Tunnel{a, b}, portsA)
	y, _ := RenderTunnels([]Tunnel{b, a}, portsB)
	if x != y {
		t.Error("the script depends on the order of the tunnels")
	}
	got, err := RenderTunnels(nil, nil)
	if err != nil || got != "add table inet mistgate_awg\ndelete table inet mistgate_awg\n" {
		t.Fatalf("empty = %q, %v", got, err)
	}
	withTunnel, err := RenderTunnels([]Tunnel{a}, nil)
	if err != nil || !strings.Contains(withTunnel, `iifname "mgawg*" tcp dport 443 accept`) {
		t.Fatalf("no extra listeners must retain the TCP 443 exception:\n%s (%v)", withTunnel, err)
	}
	// Every tunnel through WARP: no postrouting chain at all.
	a.ViaWarp, b.ViaWarp = true, true
	if s, _ := RenderTunnels([]Tunnel{a, b}, nil); strings.Contains(s, "masquerade") || strings.Contains(s, "chain post") {
		t.Errorf("a WARP-only node masquerades here:\n%s", s)
	}
}

func TestRenderTunnelsRejects(t *testing.T) {
	ok := tun(51842, "10.66.4.0/22", "")
	bad := map[string]func(*Tunnel){
		"injection iface": func(x *Tunnel) { x.Iface = "mgawg1\"; flush ruleset; #" },
		"foreign iface":   func(x *Tunnel) { x.Iface = "eth0" },
		"long iface":      func(x *Tunnel) { x.Iface = "mgawg123456789012" },
		"v6 as subnet4":   func(x *Tunnel) { x.Subnet4 = netip.MustParsePrefix("fd00::/64") },
		"addr outside":    func(x *Tunnel) { x.Addr4 = netip.MustParseAddr("10.99.0.1") },
		"no port":         func(x *Tunnel) { x.UDPPort = 0 },
		"v6 addr only":    func(x *Tunnel) { x.Addr6 = netip.MustParseAddr("fd00::1") },
	}
	for name, mut := range bad {
		x := ok
		mut(&x)
		if s, err := RenderTunnels([]Tunnel{x}, nil); err == nil {
			t.Errorf("%s accepted:\n%s", name, s)
		}
	}
	for _, badPort := range []PublishedPort{
		{Network: "tcp", Port: 0},
		{Network: "udp", Port: 65536},
		{Network: "sctp", Port: 8443},
	} {
		if s, err := RenderTunnels([]Tunnel{ok}, []PublishedPort{badPort}); err == nil {
			t.Errorf("invalid published port %+v accepted:\n%s", badPort, s)
		}
	}
	dup := tun(51842, "10.66.8.0/22", "")
	if _, err := RenderTunnels([]Tunnel{ok, dup}, nil); err == nil {
		t.Error("two tunnels on one port accepted")
	}
	overlap := tun(40001, "10.66.5.0/24", "")
	if _, err := RenderTunnels([]Tunnel{ok, overlap}, nil); err == nil {
		t.Error("overlapping client subnets accepted")
	}
}

func TestTunnelsEqual(t *testing.T) {
	a, b := tun(51842, "10.66.4.0/22", ""), tun(40001, "10.66.8.0/22", "")
	if !TunnelsEqual([]Tunnel{a, b}, []Tunnel{b, a}) {
		t.Error("order matters")
	}
	c := a
	c.ViaWarp = true
	if TunnelsEqual([]Tunnel{a}, []Tunnel{c}) {
		t.Error("ViaWarp is part of the rules")
	}
	c = a
	c.RejectV6 = true
	if TunnelsEqual([]Tunnel{a}, []Tunnel{c}) {
		t.Error("RejectV6 is part of the rules")
	}
	if !TunnelsEqual(nil, nil) || TunnelsEqual([]Tunnel{a}, nil) {
		t.Error("empty")
	}
}

// "IPv6 for clients" off: a tunnel with an IPv6 subnet that exits directly gets two reject rules for IPv6 towards
// anything that is not a tunnel interface (a TCP reset for TCP, ICMPv6 admin-prohibited for the rest); nothing else in the
// table moves.
func TestRenderTunnelsRejectV6(t *testing.T) {
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	a.RejectV6 = true
	got, err := RenderTunnels([]Tunnel{a}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `	chain nov6rej {
		meta l4proto tcp reject with tcp reset
		reject with icmpx type admin-prohibited
	}
	chain nov6 {
		type filter hook forward priority filter; policy accept;
		iifname "mgawg51842" oifname != "mgawg*" meta nfproto ipv6 jump nov6rej
	}
`
	if !strings.Contains(got, want) {
		t.Fatalf("no reject rule:\n%s", got)
	}
	// Issue #73: the TCP reset never stands in a rule that also matches the family. nft lists such a rule without the
	// family, and a ruleset saved and loaded back would then reset IPv4 TCP too.
	for _, line := range strings.Split(got, "\n") {
		if strings.Contains(line, "tcp reset") && strings.TrimSpace(line) != "meta l4proto tcp reject with tcp reset" {
			t.Errorf("the TCP reset shares a rule with other matches: %q", line)
		}
	}
	// The client keeps its IPv6 inside the tunnel: the masquerade and the input policy are those of the "on" table.
	a.RejectV6 = false
	on, _ := RenderTunnels([]Tunnel{a}, nil)
	if strings.Contains(on, "nov6") || strings.Replace(got, want, "", 1) != on {
		t.Errorf("the switch changes more than the reject chain:\n%s\n---\n%s", got, on)
	}
	// Only the tunnel that asked gets a rule.
	b := tun(40001, "10.66.8.0/22", "fd66:66:0:2::/64")
	a.RejectV6 = true
	two, _ := RenderTunnels([]Tunnel{a, b}, nil)
	if strings.Count(two, "reject with") != 2 || strings.Contains(two, `iifname "mgawg40001" oifname`) ||
		!strings.Contains(two, `iifname "mgawg51842" oifname != "mgawg*" meta nfproto ipv6 jump nov6rej`) {
		t.Errorf("two tunnels, one off:\n%s", two)
	}
	// The drop fallback (a kernel without nft reject) is one rule: there is no RST to send.
	dropped, _ := renderTunnels([]Tunnel{a}, v6Drop, nil)
	if strings.Contains(dropped, "tcp reset") || strings.Count(dropped, "meta nfproto ipv6 drop") != 1 {
		t.Errorf("drop fallback:\n%s", dropped)
	}
	// Not for a WARP tunnel (the exit is Cloudflare's), not for one without IPv6.
	w, v4 := a, tun(40002, "10.66.12.0/22", "")
	w.ViaWarp, v4.RejectV6 = true, true
	if s, _ := RenderTunnels([]Tunnel{w, v4}, nil); strings.Contains(s, "reject") || strings.Contains(s, "nov6") {
		t.Errorf("a WARP or IPv4-only tunnel got the rule:\n%s", s)
	}
}

// The forward chain drops exactly what the userspace engines refuse (egress.vet: not global unicast, private, CGNAT),
// plus IPv4-mapped IPv6, and lets public addresses through.
func TestTunnelDropsNonPublicDestinations(t *testing.T) {
	rules, err := RenderTunnels([]Tunnel{tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`iifname "mgawg*" oifname != "mgawg*" ip daddr { ` + nonPublicV4 + ` } drop`,
		`iifname "mgawg*" oifname != "mgawg*" ip6 daddr { ` + nonPublicV6 + ` } drop`,
	} {
		if !strings.Contains(rules, line) {
			t.Fatalf("missing %q in:\n%s", line, rules)
		}
	}
	// the rules sit in a forward chain, never in input (the tunnel address ping and published ports stay input business)
	if i, j := strings.Index(rules, "chain isolate"), strings.Index(rules, "ip daddr { 0.0.0.0/8"); i < 0 || j < i || strings.Index(rules, "chain clamp") < j {
		t.Fatalf("the destination drop is not in the isolate chain:\n%s", rules)
	}
	var set []netip.Prefix
	for _, s := range strings.Split(nonPublicV4+", "+nonPublicV6, ", ") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, err := netip.ParseAddr(s)
			if err != nil {
				t.Fatalf("bad set entry %q", s)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		set = append(set, p)
	}
	dropped := func(a netip.Addr) bool {
		for _, p := range set {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	vet := func(a netip.Addr) bool { return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a) } // egress.vet
	for _, s := range []string{
		"0.0.0.0", "10.1.2.3", "100.64.0.1", "100.127.255.254", "127.0.0.1", "169.254.169.254", "172.16.0.1",
		"172.31.255.255", "192.168.1.1", "224.0.0.1", "239.255.255.250", "255.255.255.255",
		"::", "::1", "fc00::1", "fd00:ec2::254", "fe80::1", "ff02::1",
	} {
		a := netip.MustParseAddr(s)
		if !dropped(a) || vet(a) {
			t.Errorf("%s: dropped=%v, vet allows=%v; both must refuse it", s, dropped(a), vet(a))
		}
	}
	for _, s := range []string{
		"8.8.8.8", "1.1.1.1", "100.63.255.255", "100.128.0.1", "172.15.255.255", "172.32.0.1", "169.253.0.1", "192.167.0.1",
		"223.255.255.255", "2606:4700:4700::1111", "2001:4860:4860::8888", "2a00:1450::1",
	} {
		a := netip.MustParseAddr(s)
		if dropped(a) || !vet(a) {
			t.Errorf("%s: dropped=%v, vet allows=%v; both must pass it", s, dropped(a), vet(a))
		}
	}
	// Go's IsGlobalUnicast lets the rest of 0.0.0.0/8 and of 240.0.0.0/4 through (only 0.0.0.0 and 255.255.255.255 are
	// refused), so vet is looser there; no real host answers those, the nft sets drop them.
	for _, s := range []string{"0.1.2.3", "240.0.0.1", "250.1.2.3"} {
		if !dropped(netip.MustParseAddr(s)) {
			t.Errorf("%s is not dropped", s)
		}
	}
	// nft refuses a set whose intervals overlap, and then no tunnel table is installed at all.
	for i, p := range set {
		for _, o := range set[:i] {
			if p.Overlaps(o) {
				t.Errorf("set entries %s and %s overlap", o, p)
			}
		}
	}
	// What egress.vet refuses inside IPv6, and what it lets through there (the local-use NAT64 prefix is all dropped here).
	for _, s := range []string{
		"168.63.129.16", "64:ff9b::a9fe:a9fe", "64:ff9b::a00:1", "64:ff9b::7f00:1", "64:ff9b::a83f:8110", "64:ff9b:1::808:808",
		"2002:a9fe:a9fe::1", "2002:c0a8:101::1", "2001:0:808:808::1",
	} {
		if !dropped(netip.MustParseAddr(s)) {
			t.Errorf("%s is not dropped", s)
		}
	}
	for _, s := range []string{"168.63.129.17", "64:ff9b::808:808", "2002:808:808::1", "2001:1::1"} {
		if dropped(netip.MustParseAddr(s)) {
			t.Errorf("%s is dropped", s)
		}
	}
	// vet sees an IPv4-mapped address as its IPv4 self; on the wire it is not a valid destination at all, so the
	// whole /96 is dropped, a mapped public address included.
	if !dropped(netip.MustParseAddr("::ffff:10.0.0.1")) || !dropped(netip.MustParseAddr("::ffff:8.8.8.8")) {
		t.Error("IPv4-mapped IPv6 is not dropped")
	}
}

func TestRenderTunnelsResolverRules(t *testing.T) {
	a, b := tun(51842, "10.66.4.0/22", ""), tun(40001, "10.66.8.0/22", "")
	b.ViaWarp = true
	a.DNSPorts, b.DNSPorts = [2]uint16{15353, 15354}, [2]uint16{15353, 15354}
	a.RejectV6 = true
	for _, verdict := range []string{v6Reject, v6Drop} {
		rules, err := renderTunnels([]Tunnel{a, b}, verdict, nil)
		if err != nil {
			t.Fatal(err)
		}
		drop := strings.Index(rules, `iifname "mgawg*" ip daddr {`)
		if drop < 0 {
			t.Fatal("missing drop")
		}
		for _, needle := range []string{`iifname "mgawg51842" ip daddr 10.66.4.1 udp dport { 15353, 15354 } accept`, `iifname "mgawg40001" ip daddr 10.66.8.1 tcp dport { 15353, 15354 } accept`, `iifname != "lo" ip daddr { 10.66.8.1, 10.66.4.1 } udp dport { 15353, 15354 } drop`} {
			idx := strings.Index(rules, needle)
			if idx < 0 || idx > drop {
				t.Errorf("bad order: %s", needle)
			}
		}
		if strings.Contains(rules, "dnat") {
			t.Error("a dnat in the tunnel table: a kernel without it would stop every AmneziaWG inbound")
		}
	}
	const want = `add table inet mistgate_awg_dns
delete table inet mistgate_awg_dns
table inet mistgate_awg_dns {
	chain pre {
		type nat hook prerouting priority dstnat - 1; policy accept;
		iifname "mgawg51842" ip daddr 192.0.2.53 udp dport 53 dnat ip to 10.66.4.1:15353
		iifname "mgawg51842" ip daddr 192.0.2.54 udp dport 53 dnat ip to 10.66.4.1:15354
		iifname "mgawg51842" ip daddr 192.0.2.53 tcp dport 53 dnat ip to 10.66.4.1:15353
		iifname "mgawg51842" ip daddr 192.0.2.54 tcp dport 53 dnat ip to 10.66.4.1:15354
		iifname "mgawg40001" ip daddr 192.0.2.53 udp dport 53 dnat ip to 10.66.8.1:15353
		iifname "mgawg40001" ip daddr 192.0.2.54 udp dport 53 dnat ip to 10.66.8.1:15354
		iifname "mgawg40001" ip daddr 192.0.2.53 tcp dport 53 dnat ip to 10.66.8.1:15353
		iifname "mgawg40001" ip daddr 192.0.2.54 tcp dport 53 dnat ip to 10.66.8.1:15354
	}
}
`
	if got := renderTunnelDNS([]Tunnel{a, b}); got != want {
		t.Errorf("DNS table:\n%s", got)
	}
	if got := renderTunnelDNS(nil); strings.Contains(got, "chain") || !strings.Contains(got, "delete table inet mistgate_awg_dns") {
		t.Errorf("no tunnels must delete the table:\n%s", got)
	}
}

// The pair the agent took is the one both tables name.
func TestRenderTunnelsWithAnotherPair(t *testing.T) {
	a := tun(51842, "10.66.4.0/22", "")
	a.DNSPorts = [2]uint16{16353, 16354}
	rules, err := RenderTunnels([]Tunnel{a}, nil)
	if err != nil || strings.Count(rules, "{ 16353, 16354 }") != 4 || strings.Contains(rules, "15353") {
		t.Errorf("tunnel table: %v\n%s", err, rules)
	}
	dns := renderTunnelDNS([]Tunnel{a, tun(40001, "10.66.8.0/22", "")})
	if strings.Count(dns, "dnat ip to 10.66.4.1:16353") != 2 || strings.Count(dns, "dnat ip to 10.66.4.1:16354") != 2 || strings.Contains(dns, "10.66.8.1") {
		t.Errorf("DNS table:\n%s", dns)
	}
}

// Off is the default: no rule names the resolver's ports, and only a tunnel it is on for has them.
func TestRenderTunnelsWithoutTheResolver(t *testing.T) {
	a, b := tun(51842, "10.66.4.0/22", ""), tun(40001, "10.66.8.0/22", "")
	rules, err := RenderTunnels([]Tunnel{a, b}, nil)
	if err != nil || strings.Contains(rules, "1535") || strings.Contains(rules, "dport 53") {
		t.Errorf("off: %v\n%s", err, rules)
	}
	a.DNSPorts = [2]uint16{15353, 15354}
	if rules, err = RenderTunnels([]Tunnel{a, b}, nil); err != nil || strings.Count(rules, "{ 15353, 15354 }") != 4 || strings.Contains(rules, "10.66.8.1 udp dport") || !strings.Contains(rules, `iifname != "lo" ip daddr { 10.66.4.1 } udp dport { 15353, 15354 } drop`) {
		t.Errorf("on for one: %v\n%s", err, rules)
	}
}

// What a tunnel sends to the resolver's addresses is never forwarded, in any state: without the dnat it would leave as
// plain DNS. The rule stands in the forward chain, which a packet the dnat took does not reach.
func TestRenderTunnelsNeverForwardsTheResolverAddresses(t *testing.T) {
	const drop = `iifname "mgawg*" ip daddr { 192.0.2.53, 192.0.2.54 } drop`
	off := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	on, warp := off, tun(40001, "10.66.8.0/22", "")
	on.DNSPorts, on.RejectV6, warp.ViaWarp = [2]uint16{15353, 15354}, true, true
	for name, ts := range map[string][]Tunnel{"off": {off}, "on": {on}, "warp": {warp}, "several": {on, warp}} {
		for _, verdict := range []string{v6Reject, v6Drop} {
			rules, err := renderTunnels(ts, verdict, nil)
			if err != nil {
				t.Fatal(err)
			}
			chain, at := strings.Index(rules, "chain isolate {"), strings.Index(rules, drop)
			if chain < 0 || at < chain || at > chain+strings.Index(rules[chain:], "\t}") {
				t.Errorf("%s: no drop in the forward chain:\n%s", name, rules)
			}
		}
	}
}
