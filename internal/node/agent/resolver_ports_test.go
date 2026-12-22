package agent

import (
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/hostctl"
)

// fakeSockets stands for the resolver's Listen: a port in taken is held by another program.
type fakeSockets struct {
	ord   *order
	mu    sync.Mutex
	taken map[uint16]bool
	pairs [][2]uint16 // of the calls that asked for an address
}

func (f *fakeSockets) listen(want []netip.Prefix, pair [2]uint16) (served []netip.Addr, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ord != nil {
		f.ord.add("sockets:" + strconv.Itoa(len(want)))
	}
	if len(want) == 0 {
		return nil, nil
	}
	f.pairs = append(f.pairs, pair)
	if f.taken[pair[0]] || f.taken[pair[1]] {
		return nil, errors.New("address already in use")
	}
	for _, p := range want {
		served = append(served, p.Addr())
	}
	return served, nil
}

// record puts the calls into the sequence of the other fakes.
func (f *fakeSockets) record(ord *order) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ord = ord
}

func (f *fakeSockets) free() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taken = nil
}

func (f *fakeSockets) last() [2]uint16 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pairs) == 0 {
		return [2]uint16{}
	}
	return f.pairs[len(f.pairs)-1]
}

func resolverNode(t *testing.T, f *fakeSockets, more func(*Agent)) (*l3, func(rev uint64, on bool, inbounds ...*pb.InboundState) *pb.ApplyResult) {
	t.Helper()
	x := newL3Tuned(t, 3, false, func(a *Agent) {
		a.sweepEvery = time.Hour
		a.cfg.ResolverListen = f.listen
		if more != nil {
			more(a)
		}
	})
	f.record(x.ord)
	x.waitConnected()
	return x, func(rev uint64, on bool, inbounds ...*pb.InboundState) *pb.ApplyResult {
		ds := fullState(rev, inbounds...)
		ds.Settings = &pb.NodeSettings{NodeResolverEnabled: on}
		return mustApply(t, x.panel, ds)
	}
}

// openPorts says which of the resolver's ports the last UFW sync let in, UDP and TCP.
func openPorts(x *l3) (udp, tcp []uint16) {
	u, c := x.host.udpPorts(), x.host.tcpPorts()
	for _, pair := range dnsdefaults.NodeResolverPortPairs {
		for _, p := range pair {
			if slices.Contains(u[len(u)-1], hostctl.UDPInboundPort{Port: p}) {
				udp = append(udp, p)
			}
			if slices.Contains(c[len(c)-1], p) {
				tcp = append(tcp, p)
			}
		}
	}
	return udp, tcp
}

// The next pair is taken where the first one is not free, and the sockets, both tables and UFW all name it. It is held when
// the first pair comes free again.
func TestResolverTakesTheNextFreePair(t *testing.T) {
	second := [2]uint16{16353, 16354}
	for name, tc := range map[string]struct {
		taken map[uint16]bool
		port  uint32 // of the node's own inbound
	}{
		"another program": {taken: map[uint16]bool{15353: true}, port: 51842},
		"an inbound":      {port: 15354},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSockets{taken: tc.taken}
			x, apply := resolverNode(t, f, nil)
			r := apply(1, true, awgInb("inb_a", tc.port, "10.66.4", "direct", awgCred("c1")))
			if r.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
				t.Fatalf("apply: %v", r)
			}
			check := func(step string) {
				t.Helper()
				if got := f.last(); got != second {
					t.Errorf("%s: sockets on %v", step, got)
				}
				if rules := x.tun.lastRules(); !strings.Contains(rules, "{ 16353, 16354 }") || strings.Contains(rules, "{ 15353, 15354 }") {
					t.Errorf("%s: tunnel table:\n%s", step, rules)
				}
				sets := x.tun.redirects()
				if s := sets[len(sets)-1]; len(s) != 1 || s[0].DNSPorts != second {
					t.Errorf("%s: redirect %+v", step, s)
				}
				udp, tcp := openPorts(x)
				for _, got := range [][]uint16{udp, tcp} {
					// 15354 stays when the inbound that holds it is UDP: it is the inbound's port then
					got = slices.DeleteFunc(got, func(p uint16) bool { return p == uint16(tc.port) })
					if !slices.Equal(got, second[:]) {
						t.Errorf("%s: UFW lets in %v", step, got)
					}
				}
			}
			check("first")
			f.free()
			apply(2, true, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
			tc.port = 51842
			check("the first pair is free")
		})
	}
}

// Every pair taken: the VPN runs, the tunnel table stands without a resolver rule, and the reason is logged.
func TestResolverWithoutAFreePairKeepsTheTunnel(t *testing.T) {
	f := &fakeSockets{taken: map[uint16]bool{15353: true, 16353: true, 17353: true, 18353: true}}
	logs := &syncBuffer{}
	x, apply := resolverNode(t, f, func(a *Agent) { a.log = slog.New(slog.NewTextHandler(logs, nil)) })
	r := apply(1, true, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	if r.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED || r.Inbounds[0].State != pb.InboundRunState_INBOUND_RUN_STATE_RUNNING {
		t.Fatalf("apply: %v", r)
	}
	if rules := x.tun.lastRules(); rules == "" || strings.Contains(rules, "353, ") || !strings.Contains(rules, "masquerade") {
		t.Errorf("tunnel table:\n%s", rules)
	}
	for _, s := range x.tun.redirects() {
		if len(s) != 0 {
			t.Errorf("redirect to no socket: %+v", s)
		}
	}
	if udp, tcp := openPorts(x); len(udp)+len(tcp) != 0 {
		t.Errorf("UFW lets in %v %v", udp, tcp)
	}
	if !strings.Contains(logs.String(), "code=resolver_listen_failed") {
		t.Errorf("not said:\n%s", logs.String())
	}
}

// The sockets come before the tables, which name the ports that opened; a switch-off changes the table first.
func TestResolverSocketsComeBeforeTheTables(t *testing.T) {
	x, apply := resolverNode(t, &fakeSockets{}, nil)
	a := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	b := awgInb("inb_b", 40001, "10.66.8", "direct", awgCred("c2"))
	var seen int
	steps := func() (got []string) {
		for _, s := range x.ord.all()[seen:] {
			if strings.HasPrefix(s, "sockets:") || strings.HasPrefix(s, "redirect:") || s == "tunnels" {
				got = append(got, s)
			}
		}
		seen = len(x.ord.all())
		return got
	}
	for i, step := range []struct {
		name     string
		on       bool
		inbounds []*pb.InboundState
		want     []string
	}{
		{"switched on", true, []*pb.InboundState{a}, []string{"sockets:1", "tunnels", "redirect:1"}},
		{"another tunnel", true, []*pb.InboundState{a, b}, []string{"sockets:2", "tunnels", "redirect:2"}},
		{"a tunnel gone", true, []*pb.InboundState{b}, []string{"sockets:1", "tunnels", "redirect:1"}},
		{"switched off", false, []*pb.InboundState{b}, []string{"tunnels", "sockets:0", "redirect:0"}},
		{"stays off", false, []*pb.InboundState{b}, []string{"tunnels"}},
	} {
		apply(uint64(i+1), step.on, step.inbounds...)
		if got := steps(); !slices.Equal(got, step.want) {
			t.Errorf("%s: %v, want %v", step.name, got, step.want)
		}
	}
}

// Switched off and never marked, the node does nothing of the resolver's: no socket is asked for, no redirect, and no table
// or open port names one of its ports, through applies, sweeps and a new session.
func TestResolverNeverOnIsNotTouched(t *testing.T) {
	f := &fakeSockets{}
	x := newL3Tuned(t, 3, false, func(a *Agent) { a.cfg.ResolverListen = f.listen }) // with the harness's short sweeps
	f.record(x.ord)
	x.waitConnected()
	a := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	ds := fullState(1, a)
	mustApply(t, x.panel, ds) // a panel that says nothing about the resolver
	off := fullState(2, a)
	off.Settings = &pb.NodeSettings{}
	mustApply(t, x.panel, off)
	x.panel.settings.Store(&pb.NodeSettings{})
	x.panel.dropConn()
	x.waitConnected()
	sweeps := len(x.host.udpPorts())
	eventually(t, func() bool { return len(x.host.udpPorts()) > sweeps+3 }, "a few sweeps")
	mustApply(t, x.panel, fullState(3)) // the last tunnel goes

	for _, s := range x.ord.all() {
		if strings.HasPrefix(s, "sockets:") || strings.HasPrefix(s, "redirect:") {
			t.Errorf("the resolver was touched: %s", s)
		}
	}
	x.tun.tmu.Lock()
	sets, rules, published := slices.Clone(x.tun.sets), slices.Clone(x.tun.rules), slices.Clone(x.tun.ports)
	x.tun.tmu.Unlock()
	for i, ts := range sets {
		want, err := hostctl.RenderTunnels(ts, published[i])
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(ts, func(t hostctl.Tunnel) bool { return t.DNSPorts != [2]uint16{} }) || rules[i] != want || strings.Contains(rules[i], "353, ") {
			t.Errorf("tunnel table %d:\n%s", i, rules[i])
		}
	}
	if udp, tcp := openPorts(x); len(udp)+len(tcp) != 0 {
		t.Errorf("UFW lets in %v %v", udp, tcp)
	}
}
