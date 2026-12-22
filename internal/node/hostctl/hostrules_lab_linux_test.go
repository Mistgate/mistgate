//go:build linux

package hostctl

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The rules around the tunnels against a real kernel and real packets, in network namespaces of their own (mghr-*): the
// node, a tunnel client behind an interface named like the engine's, and a machine on the node's uplink segment that is both
// "the internet" for the client and a neighbour that routes the client subnet through the node. The node's rules are
// installed inside the node namespace by this very test binary, then taken away with "nft flush ruleset" and put back, so
// every packet check below runs against restored rules. Nothing touches the host.
//
// Opt-in: MG_ROOT_TESTS=1 as root with ip, nft and python3. CI runs it (job node-rules).
//
//	MG_ROOT_TESTS=1 go test ./internal/node/hostctl -run TestLabHostRules -v

const labHostIf = "mgawg51820"

// TestLabHostRulesHelper is the process the lab runs inside the node namespace. MG_LAB_HOSTRULES is the directory for the
// files the host owner would write under /etc. Skipped in a normal run.
func TestLabHostRulesHelper(t *testing.T) {
	dir := os.Getenv("MG_LAB_HOSTRULES")
	if dir == "" {
		t.Skip("lab helper")
	}
	ctx := context.Background()
	h := New(slog.New(slog.DiscardHandler)).(*linuxHost)
	h.sysctlFile, h.journaldFile = filepath.Join(dir, "sysctl.conf"), filepath.Join(dir, "journald.conf")
	h.sshPorts = []uint16{22}
	tun := Tunnel{Iface: labHostIf, Subnet4: netip.MustParsePrefix("10.66.4.0/22"), Addr4: netip.MustParseAddr("10.66.4.1"),
		Subnet6: netip.MustParsePrefix("fd00:66:4::/64"), Addr6: netip.MustParseAddr("fd00:66:4::1"), UDPPort: 51820, DNSPorts: [2]uint16{15353, 15354}}
	relay := []Forward{{ID: "rly_a", Network: "udp", Port: 9443, ToIP: netip.MustParseAddr("192.0.2.2"), ToPort: 50020}}
	pass := func() {
		t.Helper()
		if err := h.SetPortHops(ctx, []Hop{{InboundID: "inb_a", Network: "udp", From: 50000, To: 60000, Port: 443}}); err != nil {
			t.Fatal(err)
		}
		if err := h.SetTunnels(ctx, []Tunnel{tun}, []PublishedPort{{Network: "udp", Port: 443}}); err != nil {
			t.Fatal(err)
		}
		if err := h.SetTunnelDNS(ctx, []Tunnel{tun}); err != nil {
			t.Fatal(err)
		}
		if err := h.SetRelays(ctx, relay); err != nil {
			t.Fatal(err)
		}
	}
	all := []string{NftTunnelTable, NftTunnelDNSTable, NftTable, NftRelayTable}
	slices.Sort(all)
	present := func() []string {
		t.Helper()
		out, err := exec.Command("nft", "list", "tables").CombinedOutput()
		if err != nil {
			t.Fatalf("nft list tables: %v: %s", err, out)
		}
		var got []string
		for _, n := range all {
			if strings.Contains(string(out), "table inet "+n+"\n") {
				got = append(got, n)
			}
		}
		return got
	}
	pass()
	if got := present(); !slices.Equal(got, all) {
		t.Fatalf("installed: %v", got)
	}
	if gone, err := h.RestoreTables(ctx); err != nil || len(gone) != 0 {
		t.Fatalf("nothing is missing yet: %v %v", gone, err)
	}
	if out, err := exec.Command("nft", "flush", "ruleset").CombinedOutput(); err != nil {
		t.Fatalf("flush: %v: %s", err, out)
	}
	gone, err := h.RestoreTables(ctx)
	slices.Sort(gone)
	if err != nil || !slices.Equal(gone, all) {
		t.Fatalf("after the flush: gone %v (%v), want %v", gone, err, all)
	}
	pass()
	if got := present(); !slices.Equal(got, all) {
		t.Fatalf("restored: %v", got)
	}
}

func TestLabHostRules(t *testing.T) {
	if os.Getenv("MG_ROOT_TESTS") != "1" || os.Geteuid() != 0 {
		t.Skip("set MG_ROOT_TESTS=1 and run as root")
	}
	for _, tool := range []string{"ip", "nft", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	id := fmt.Sprintf("mghr-%d", os.Getpid())
	nsN, nsC, nsX := id+"-n", id+"-c", id+"-x" // node, tunnel client, uplink neighbour
	sh := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	for _, ns := range []string{nsN, nsC, nsX} {
		sh("ip", "netns", "add", ns)
		defer exec.Command("ip", "netns", "del", ns).Run()
		sh("ip", "-n", ns, "link", "set", "lo", "up")
		// no duplicate address detection: an address still being checked answers no neighbour solicitation yet
		sh("ip", "netns", "exec", ns, "sysctl", "-qw", "net.ipv6.conf.all.accept_dad=0", "net.ipv6.conf.default.accept_dad=0")
	}
	sh("ip", "-n", nsN, "link", "add", labHostIf, "type", "veth", "peer", "name", "mghr-cn", "netns", nsC)
	sh("ip", "-n", nsN, "link", "add", "mghr-nx", "type", "veth", "peer", "name", "mghr-xn", "netns", nsX)
	for _, c := range [][3]string{
		{nsN, labHostIf, "10.66.4.1/22"}, {nsN, labHostIf, "fd00:66:4::1/64"},
		{nsC, "mghr-cn", "10.66.4.2/22"}, {nsC, "mghr-cn", "fd00:66:4::2/64"},
		{nsN, "mghr-nx", "192.0.2.1/24"}, {nsN, "mghr-nx", "192.0.2.5/24"},
		{nsN, "mghr-nx", "2001:db8:1::1/64"}, {nsN, "mghr-nx", "2001:db8:1::5/64"},
		{nsX, "mghr-xn", "192.0.2.2/24"}, {nsX, "mghr-xn", "2001:db8:1::2/64"},
	} {
		args := []string{"ip", "-n", c[0], "addr", "add", c[2], "dev", c[1]}
		if strings.Contains(c[2], ":") {
			args = append(args, "nodad")
		}
		sh(args...)
		sh("ip", "-n", c[0], "link", "set", c[1], "up")
	}
	sh("ip", "-n", nsC, "route", "add", "default", "via", "10.66.4.1")
	sh("ip", "-n", nsC, "-6", "route", "add", "default", "via", "fd00:66:4::1")
	// an address of the node that sits on no uplink interface (a routed address of the hoster)
	sh("ip", "-n", nsN, "route", "add", "local", "198.51.100.7/32", "dev", "lo")
	sh("ip", "-n", nsX, "route", "add", "198.51.100.7/32", "via", "192.0.2.1")
	// the neighbour routes the client subnets through the node
	sh("ip", "-n", nsX, "route", "add", "10.66.4.0/22", "via", "192.0.2.1")
	sh("ip", "-n", nsX, "-6", "route", "add", "fd00:66:4::/64", "via", "2001:db8:1::1")
	sh("ip", "netns", "exec", nsN, "sysctl", "-qw", "net.ipv4.ip_forward=1", "net.ipv6.conf.all.forwarding=1")

	// Every server answers TCP and UDP with its name, from the address it was asked at (one socket per address).
	server := `import socket, sys, threading
name = sys.argv[1]
def udp(s):
    while True:
        _, a = s.recvfrom(64); s.sendto(name.encode(), a)
def tcp(s):
    while True:
        c, _ = s.accept(); c.send(name.encode()); c.close()
for spec in sys.argv[2:]:
    proto, addr, port = spec.split(",")
    s = socket.socket(socket.AF_INET6 if ":" in addr else socket.AF_INET, socket.SOCK_DGRAM if proto == "udp" else socket.SOCK_STREAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind((addr, int(port)))
    if proto == "tcp":
        s.listen(8)
    threading.Thread(target=udp if proto == "udp" else tcp, args=(s,), daemon=True).start()
threading.Event().wait()`
	for _, p := range [][]string{
		{nsN, "node", "udp,192.0.2.1,443", "udp,192.0.2.5,443", "udp,2001:db8:1::1,443", "udp,2001:db8:1::5,443"},
		{nsX, "internet", "udp,192.0.2.2,50020", "udp,2001:db8:1::2,50020", "tcp,192.0.2.2,80"},
		{nsC, "client", "tcp,10.66.4.2,8000", "tcp,fd00:66:4::2,8000", "udp,10.66.4.2,8000"},
	} {
		cmd := exec.Command("ip", append([]string{"netns", "exec", p[0], "python3", "-c", server}, p[1:]...)...)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	}
	time.Sleep(500 * time.Millisecond)

	ask := func(ns, proto, addr string, port int) string {
		t.Helper()
		return strings.TrimSpace(sh("ip", "netns", "exec", ns, "python3", "-c", `import socket, sys
proto, addr, port = sys.argv[1], sys.argv[2], int(sys.argv[3])
s = socket.socket(socket.AF_INET6 if ":" in addr else socket.AF_INET, socket.SOCK_DGRAM if proto == "udp" else socket.SOCK_STREAM)
s.settimeout(1.5)
try:
    s.connect((addr, port))
    if proto == "udp":
        s.send(b"hi")
    print(s.recv(64).decode())
except OSError:
    print("none")`, proto, addr, fmt.Sprint(port)))
	}
	check := func(what, ns, proto, addr string, port int, want string) {
		t.Helper()
		if got := ask(ns, proto, addr, port); got != want {
			t.Errorf("%s: %s %s port %d answered %q, want %q", what, proto, addr, port, got, want)
		}
	}
	// without the rules the neighbour does reach the client: what is checked below is the rules, not the lab
	check("lab", nsX, "tcp", "10.66.4.2", 8000, "client")
	check("lab", nsX, "tcp", "fd00:66:4::2", 8000, "client")

	cmd := exec.Command("ip", "netns", "exec", nsN, os.Args[0], "-test.run=^TestLabHostRulesHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "MG_LAB_HOSTRULES="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestLabHostRulesHelper") {
		t.Fatalf("installing the rules in the node: %v\n%s", err, out)
	}

	// port hopping: every address of the node, and nothing that only passes through it
	for _, a := range []string{"192.0.2.1", "192.0.2.5", "198.51.100.7", "2001:db8:1::1", "2001:db8:1::5"} {
		check("hop to the node", nsX, "udp", a, 50020, "node")
	}
	check("a client's UDP to another server on a hop port", nsC, "udp", "192.0.2.2", 50020, "internet")
	check("the same over IPv6", nsC, "udp", "2001:db8:1::2", 50020, "internet")
	// towards a client: answers only, nothing new from the uplink
	check("a neighbour to a client", nsX, "tcp", "10.66.4.2", 8000, "none")
	check("a neighbour to a client over IPv6", nsX, "tcp", "fd00:66:4::2", 8000, "none")
	check("a neighbour to a client over UDP", nsX, "udp", "10.66.4.2", 8000, "none")
	check("a client to the internet, answered", nsC, "tcp", "192.0.2.2", 80, "internet")
}
