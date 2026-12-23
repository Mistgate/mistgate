//go:build linux

package hostctl

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/resolver"
)

var labDNSPorts = [2]uint16{15353, 15354}

// Tunnel A is a direct one, tunnel B a WARP one (no masquerade in the tunnel table).
func labDNSTunnels() []Tunnel {
	return []Tunnel{
		{Iface: labIfA, Subnet4: netip.MustParsePrefix("10.66.4.0/22"), Addr4: netip.MustParseAddr("10.66.4.1"), UDPPort: labPortA, DNSPorts: labDNSPorts},
		{Iface: labIfB, Subnet4: netip.MustParsePrefix("10.66.8.0/22"), Addr4: netip.MustParseAddr("10.66.8.1"), UDPPort: labPortB, DNSPorts: labDNSPorts, ViaWarp: true},
	}
}
func TestLabDNSNodeHelper(t *testing.T) {
	if os.Getenv("MG3_LAB_DNS") != "1" {
		t.Skip("lab helper")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.ParseIP("198.51.100.7")}}
		_ = w.WriteMsg(m)
	})}
	go srv.ActivateAndServe()
	defer srv.Shutdown()
	ts := labDNSTunnels()
	h := New(slog.New(slog.DiscardHandler))
	if err := h.(TunnelHost).SetTunnels(context.Background(), ts, labPublished); err != nil {
		t.Fatal(err)
	}
	if err := h.(TunnelDNSHost).SetTunnelDNS(context.Background(), ts); err != nil {
		t.Fatal(err)
	}
	r := resolver.New(func() []string { return []string{ln.Addr().String()} }, func() bool { return true }, nil, slog.New(slog.DiscardHandler))
	list, err := core.ReadBlocklist(strings.NewReader("# mistgate blocklist 1\nads.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	r.SetBlocklist(list)
	// Tunnel A answers any source, so that only nft can refuse the uplink there; tunnel B is as in production.
	if _, err := r.Listen([]netip.Prefix{netip.PrefixFrom(ts[0].Addr4, 0), netip.PrefixFrom(ts[1].Addr4, ts[1].Subnet4.Bits())}, labDNSPorts); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, labDNSPorts)
	fmt.Println("READY")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
func TestLabDNSCleanupHelper(t *testing.T) {
	if os.Getenv("MG3_LAB_CLEAN") != "1" {
		t.Skip("lab helper")
	}
	if err := CleanupTunnels(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestLabDNSQueryHelper(t *testing.T) {
	fields := strings.Fields(os.Getenv("MG3_LAB_Q"))
	if len(fields) == 0 {
		t.Skip("lab helper")
	}
	if len(fields) != 2 && len(fields) != 3 {
		t.Fatal("bad query")
	}
	name, want := os.Getenv("MG3_LAB_NAME"), os.Getenv("MG3_LAB_A")
	if name == "" {
		name, want = "lab.example.", "198.51.100.7"
	}
	q := new(dns.Msg)
	q.SetQuestion(name, dns.TypeA)
	c := &dns.Client{Net: fields[0], Timeout: time.Second}
	if len(fields) == 3 { // the source address
		if c.Dialer = (&net.Dialer{Timeout: time.Second, LocalAddr: &net.UDPAddr{IP: net.ParseIP(fields[2])}}); fields[0] == "tcp" {
			c.Dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(fields[2])}
		}
	}
	m, _, err := c.Exchange(q, fields[1])
	if err != nil || m.Rcode != dns.RcodeSuccess {
		t.Fatalf("query failed: %v", err)
	}
	for _, rr := range m.Answer {
		if a, ok := rr.(*dns.A); ok && a.A.Equal(net.ParseIP(want)) {
			return
		}
	}
	t.Fatal("missing answer")
}
func TestLabTunnelDNS(t *testing.T) {
	if os.Getenv("MG_ROOT_TESTS") != "1" || os.Geteuid() != 0 {
		t.Skip("set MG_ROOT_TESTS=1 and run as root")
	}
	for _, tool := range []string{"ip", "nft", "ping"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	n, a, b, i := labTopology(t, fmt.Sprintf("mg3-d3-%d", os.Getpid()))
	sh := func(args ...string) {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	cmd := exec.Command("ip", "netns", "exec", n, os.Args[0], "-test.run=^TestLabDNSNodeHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "MG3_LAB_DNS=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); cmd.Process.Kill(); cmd.Wait() }()
	ready := make(chan bool, 1)
	go func() {
		s := bufio.NewScanner(stdout)
		for s.Scan() {
			if s.Text() == "READY" {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("node helper failed")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("node helper timeout")
	}
	ask := func(ns, network, addr string, env ...string) bool {
		c := exec.Command("ip", "netns", "exec", ns, os.Args[0], "-test.run=^TestLabDNSQueryHelper$")
		c.Env = append(append(os.Environ(), "MG3_LAB_Q="+network+" "+addr), env...)
		return c.Run() == nil
	}
	check := func(ns, network, addr string, want bool) {
		t.Helper()
		if got := ask(ns, network, addr); got != want {
			t.Errorf("%s %s %s: got %v", ns, network, addr, got)
		}
	}
	// listed asks for a name on the node's blocklist: 0.0.0.0 through the list, the upstream's address past it.
	listed := func(ns, network, addr, ip string) {
		t.Helper()
		if !ask(ns, network, addr, "MG3_LAB_NAME=ads.example.", "MG3_LAB_A="+ip) {
			t.Errorf("%s %s %s: the listed name is not answered with %s", ns, network, addr, ip)
		}
	}
	load := func(ns, script string) {
		t.Helper()
		c := exec.Command("ip", "netns", "exec", ns, "nft", "-f", "-")
		c.Stdin = strings.NewReader(script)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("nft: %v %s", err, out)
		}
	}
	// The far side of the uplink owns the resolver's addresses and counts what reaches it for them.
	for _, addr := range []string{dnsdefaults.NodeResolver, dnsdefaults.NodeResolverBlock} {
		sh("ip", "-n", i, "addr", "add", addr+"/32", "dev", "mg3-dn")
	}
	const counter = "add table inet lab_leak\ndelete table inet lab_leak\ntable inet lab_leak {\n chain pre {\n" +
		"  type filter hook prerouting priority -300; policy accept;\n  ip daddr { 192.0.2.53, 192.0.2.54 } counter\n }\n}\n"
	load(i, counter)
	leaked := func() bool {
		t.Helper()
		out, err := exec.Command("ip", "netns", "exec", i, "nft", "list", "table", "inet", "lab_leak").CombinedOutput()
		if err != nil {
			t.Fatalf("nft: %v %s", err, out)
		}
		return !strings.Contains(string(out), "counter packets 0 ")
	}
	rules, err := RenderTunnels(labDNSTunnels(), labPublished)
	if err != nil {
		t.Fatal(err)
	}
	off := labDNSTunnels()
	off[0].DNSPorts, off[1].DNSPorts = [2]uint16{}, [2]uint16{}
	offRules, err := RenderTunnels(off, labPublished)
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"udp", "tcp"} {
		check(a, network, "192.0.2.53:53", true)
		check(b, network, "192.0.2.53:53", true)
		// port 53 of a tunnel's own address leads nowhere
		check(a, network, "10.66.4.1:53", false)
		check(a, network, "10.66.8.1:53", false)
		check(a, network, "10.66.8.1:15353", false)
		check(a, network, "10.66.8.1:15354", false)
		// Tunnel A answers any source here, so only nft refuses B: an accept for every tunnel would pass the rest.
		check(b, network, "10.66.4.1:15353", false)
		check(b, network, "10.66.4.1:15354", false)
		check(a, network, "192.0.2.54:53", true)
		check(b, network, "192.0.2.54:53", true)
		listed(a, network, "192.0.2.54:53", "0.0.0.0")
		listed(b, network, "192.0.2.54:53", "0.0.0.0")
		listed(a, network, "192.0.2.53:53", "198.51.100.7")
	}
	if leaked() {
		t.Error("a query for a resolver address left through the uplink")
	}

	// Without the dnat (the DNS table refused, or the resolver off) nothing for the resolver's addresses is forwarded.
	sh("ip", "netns", "exec", n, "nft", "delete", "table", "inet", NftTunnelDNSTable)
	for _, table := range []string{rules, offRules} {
		load(n, table)
		for _, network := range []string{"udp", "tcp"} {
			check(a, network, "192.0.2.53:53", false)
			check(a, network, "192.0.2.54:53", false)
			check(b, network, "192.0.2.54:53", false)
		}
		if leaked() {
			t.Fatal("without the DNS table a query left through the uplink")
		}
	}
	// The counter sees what the tunnel table holds back: without the table the queries get there.
	sh("ip", "netns", "exec", n, "nft", "delete", "table", "inet", NftTunnelTable)
	for _, addr := range []string{"192.0.2.53:53", "192.0.2.54:53"} {
		load(i, counter)
		check(a, "udp", addr, false)
		if !leaked() {
			t.Fatalf("the lab is wrong: without rules a query to %s should reach the uplink", addr)
		}
	}
	load(n, rules)
	load(n, renderTunnelDNS(labDNSTunnels()))

	check(n, "udp", "10.66.4.1:15353", true)
	for _, network := range []string{"udp", "tcp"} {
		check(n, network, "10.66.8.1:15353 127.0.0.1", true) // how the node checks itself
	}
	sh("ip", "netns", "exec", n, "nft", "delete", "table", "inet", NftTunnelTable)
	// Without the table the uplink reaches the socket of A (the weak host model), but B does not answer strangers.
	for _, network := range []string{"udp", "tcp"} {
		check(i, network, "10.66.4.1:15353", true)
		check(i, network, "10.66.4.1:15354", true)
		check(i, network, "10.66.8.1:15353", false)
		check(i, network, "10.66.8.1:15354", false)
	}
	load(n, rules)
	for _, network := range []string{"udp", "tcp"} {
		check(i, network, "10.66.4.1:15353", false)
		check(i, network, "10.66.4.1:15354", false)
	}
	check(i, "udp", "10.66.4.1:53", false) // closed from the uplink
	sh("ip", "-n", n, "link", "del", labIfA)
	sh("ip", "-n", n, "link", "add", labIfA, "type", "veth", "peer", "name", "va", "netns", a)
	for _, x := range [][]string{{n, labIfA, "10.66.4.1/22"}, {a, "va", "10.66.4.5/22"}} {
		sh("ip", "-n", x[0], "addr", "add", x[2], "dev", x[1])
		sh("ip", "-n", x[0], "link", "set", x[1], "up")
	}
	sh("ip", "-n", a, "route", "add", "default", "via", "10.66.4.1")
	for _, network := range []string{"udp", "tcp"} {
		check(a, network, "192.0.2.53:53", true)
		check(a, network, "192.0.2.54:53", true)
	}
	sh("ip", "netns", "exec", a, "ping", "-c2", "-W1", "10.66.4.1")

	// ExecStopPost leaves neither table behind.
	tables := func() string {
		out, err := exec.Command("ip", "netns", "exec", n, "nft", "list", "tables").CombinedOutput()
		if err != nil {
			t.Fatalf("nft: %v %s", err, out)
		}
		return string(out)
	}
	if !strings.Contains(tables(), NftTunnelDNSTable) {
		t.Fatal("no DNS table to clean up: ", tables())
	}
	clean := exec.Command("ip", "netns", "exec", n, os.Args[0], "-test.run=^TestLabDNSCleanupHelper$")
	clean.Env = append(os.Environ(), "MG3_LAB_CLEAN=1")
	if out, err := clean.CombinedOutput(); err != nil {
		t.Fatalf("cleanup: %v %s", err, out)
	}
	if got := tables(); strings.Contains(got, NftTunnelTable) {
		t.Error("tables left: ", got)
	}
}
