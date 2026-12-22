//go:build linux

package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/resolver"
)

// The DNS of a tunnel through a "flush ruleset", with the agent itself: its reconcile and its sweep, the real tunnel tables of
// hostctl and the real sockets of the resolver, in network namespaces of their own (mgad-*): the node, a tunnel client behind
// an interface named like the engine's (a veth stands for it) and a machine on the node's uplink that has no route to the
// client, so that what comes back to the client was masqueraded. The flush is run inside the node's namespace only.
//
// Opt-in: MG_ROOT_TESTS=1 as root with ip, nft, ss and ping. CI runs it (job node-rules).
//
//	MG_ROOT_TESTS=1 go test ./internal/node/agent -run TestLabAgentTunnelDNS -v

// labNFT is the fake host with the tunnel tables of the real one.
type labNFT interface {
	hostctl.TunnelHost
	hostctl.TunnelDNSHost
	hostctl.TableRestorer
}

type labNFTHost struct {
	*fakeHost
	real labNFT
}

func (h labNFTHost) SetTunnels(ctx context.Context, ts []hostctl.Tunnel, published []hostctl.PublishedPort) error {
	return h.real.SetTunnels(ctx, ts, published)
}
func (h labNFTHost) TunnelCounters(ctx context.Context) (map[uint16]uint64, error) {
	return h.real.TunnelCounters(ctx)
}
func (h labNFTHost) SetTunnelDNS(ctx context.Context, ts []hostctl.Tunnel) error {
	return h.real.SetTunnelDNS(ctx, ts)
}
func (h labNFTHost) RestoreTables(ctx context.Context) ([]string, error) {
	return h.real.RestoreTables(ctx)
}

// TestLabAgentDNSNode is the agent inside the node namespace; it runs until its stdin closes.
func TestLabAgentDNSNode(t *testing.T) {
	mode := os.Getenv("MG_LAB_AGENT_DNS")
	if mode == "" {
		t.Skip("runs inside the namespace of TestLabAgentTunnelDNS")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	upstream := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 1}, A: net.ParseIP("198.51.100.7")}}
		_ = w.WriteMsg(m)
	})}
	go upstream.ActivateAndServe()
	defer upstream.Shutdown()
	h := newHarness(t, harnessOpts{noStart: true,
		extra: map[string]engine.Factory{awg.Protocol: newFakeAwg(&order{}).factory()},
		wrapHost: func(f *fakeHost) hostctl.Host {
			return labNFTHost{fakeHost: f, real: hostctl.New(slog.New(slog.DiscardHandler)).(labNFT)}
		},
		cfg: func(c *Config) { c.UnitGen = 3 }})
	r := resolver.New(h.a.DNS, h.a.NodeResolverEnabled, h.a.NodeResolverStandby, slog.New(slog.DiscardHandler))
	h.a.cfg.ResolverListen = r.Listen
	h.start()
	h.waitConnected()
	ds := fullState(1, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	ds.Settings = &pb.NodeSettings{NodeResolverEnabled: mode == "on", DnsResolvers: []string{ln.Addr().String()}}
	mustApply(t, h.panel, ds)
	fmt.Println("READY")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// TestLabAgentDNSQuery asks "network address" for a name from the namespace it runs in.
func TestLabAgentDNSQuery(t *testing.T) {
	fields := strings.Fields(os.Getenv("MG_LAB_AGENT_Q"))
	if len(fields) != 2 {
		t.Skip("lab helper")
	}
	q := new(dns.Msg)
	q.SetQuestion("lab.example.", dns.TypeA)
	m, _, err := (&dns.Client{Net: fields[0], Timeout: time.Second}).Exchange(q, fields[1])
	if err != nil || len(m.Answer) != 1 || !strings.HasSuffix(m.Answer[0].String(), "198.51.100.7") {
		t.Fatalf("query failed: %v %v", err, m)
	}
}

func TestLabAgentTunnelDNS(t *testing.T) {
	if os.Getenv("MG_ROOT_TESTS") != "1" || os.Geteuid() != 0 {
		t.Skip("set MG_ROOT_TESTS=1 and run as root")
	}
	for _, tool := range []string{"ip", "nft", "ping", "ss"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	for _, mode := range []string{"on", "off"} {
		t.Run(mode, func(t *testing.T) { labAgentDNS(t, mode) })
	}
}

func labAgentDNS(t *testing.T, mode string) {
	id := fmt.Sprintf("mgad-%d-%s", os.Getpid(), mode)
	node, client, uplink := id+"-n", id+"-c", id+"-u"
	for _, ns := range []string{node, client, uplink} {
		sh(t, "ip", "netns", "add", ns)
		t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", ns).Run() })
		sh(t, "ip", "-n", ns, "link", "set", "lo", "up")
	}
	sh(t, "ip", "-n", node, "link", "add", "mgawg51842", "type", "veth", "peer", "name", "va", "netns", client)
	sh(t, "ip", "-n", node, "link", "add", "mgad-up", "type", "veth", "peer", "name", "mgad-dn", "netns", uplink)
	for _, c := range [][3]string{{node, "mgawg51842", "10.66.4.1/22"}, {client, "va", "10.66.4.5/22"}, {node, "mgad-up", "192.0.2.1/24"}, {uplink, "mgad-dn", "192.0.2.2/24"}} {
		sh(t, "ip", "-n", c[0], "addr", "add", c[2], "dev", c[1])
		sh(t, "ip", "-n", c[0], "link", "set", c[1], "up")
	}
	sh(t, "ip", "-n", client, "route", "add", "default", "via", "10.66.4.1")
	sh(t, "ip", "-n", uplink, "route", "add", "10.66.4.1/32", "via", "192.0.2.1") // the node's tunnel address, not the client's subnet

	cmd := exec.Command("ip", "netns", "exec", node, os.Args[0], "-test.run=^TestLabAgentDNSNode$", "-test.v", "-test.timeout=120s")
	cmd.Env = append(os.Environ(), "MG_LAB_AGENT_DNS="+mode)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	ready, done := make(chan bool, 1), make(chan struct{})
	go func() {
		defer close(done)
		s := bufio.NewScanner(stdout)
		for s.Scan() {
			said.WriteString(s.Text() + "\n")
			if s.Text() == "READY" {
				ready <- true
			}
		}
		close(ready)
	}()
	t.Cleanup(func() {
		stdin.Close()
		timer := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
		defer timer.Stop()
		<-done
		if err := cmd.Wait(); err != nil || t.Failed() {
			t.Logf("the node: %v\n%s", err, said.String())
		}
	})
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("the node did not come up")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the node did not come up in time")
	}

	on := mode == "on"
	ask := func(ns, network, addr string) bool {
		c := exec.Command("ip", "netns", "exec", ns, os.Args[0], "-test.run=^TestLabAgentDNSQuery$")
		c.Env = append(os.Environ(), "MG_LAB_AGENT_Q="+network+" "+addr)
		return c.Run() == nil
	}
	check := func(step string) {
		t.Helper()
		for _, network := range []string{"udp", "tcp"} {
			for _, addr := range []string{"192.0.2.53:53", "192.0.2.54:53"} {
				if got := ask(client, network, addr); got != on {
					t.Errorf("%s: %s %s from the tunnel: answered %v", step, network, addr, got)
				}
			}
			// From outside the client's subnet the socket refuses as well as the tables do: what the tables drop by
			// themselves is proved by hostctl's TestLabTunnelDNS.
			for _, addr := range []string{"10.66.4.1:15353", "10.66.4.1:15354"} {
				if ask(uplink, network, addr) {
					t.Errorf("%s: %s %s is open to the uplink", step, network, addr)
				}
			}
		}
		// A socket opened by mistake would answer nobody, so the node's list of listeners is asked, not the socket.
		listeners := sh(t, "ip", "netns", "exec", node, "ss", "-H", "-l", "-n", "-t", "-u")
		for i, pair := range dnsdefaults.NodeResolverPortPairs {
			for _, port := range pair {
				if got, want := strings.Contains(listeners, fmt.Sprintf(":%d ", port)), on && i == 0; got != want {
					t.Errorf("%s: a listener on %d: %v\n%s", step, port, got, listeners)
				}
			}
		}
		if out, ok := try("ip", "netns", "exec", client, "ping", "-c1", "-W2", "192.0.2.2"); !ok {
			t.Errorf("%s: no traffic from the tunnel through the masquerade: %s", step, out)
		}
	}
	// The tables without their counters, in an order of their own: what a restore has to bring back.
	tables := func() string {
		var all strings.Builder
		for _, name := range []string{hostctl.NftTunnelTable, hostctl.NftTunnelDNSTable} {
			if out, ok := try("ip", "netns", "exec", node, "nft", "-s", "list", "table", "inet", name); ok {
				all.WriteString(out)
			}
		}
		return all.String()
	}
	before := tables()
	if !strings.Contains(before, "table inet "+hostctl.NftTunnelTable) || strings.Contains(before, "table inet "+hostctl.NftTunnelDNSTable) != on {
		t.Fatalf("tables with the resolver %s:\n%s", mode, before)
	}
	check("installed")

	sh(t, "ip", "netns", "exec", node, "nft", "flush", "ruleset") // of the node's namespace alone
	// The agent's next sweep sees the tables gone and puts them back.
	for end := time.Now().Add(20 * time.Second); tables() != before; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not put back:\n%s\nwant:\n%s", tables(), before)
		}
	}
	check("put back")
}
