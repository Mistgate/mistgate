package agent

import (
	"errors"
	"log/slog"
	"net/netip"
	"reflect"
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
	deaf  netip.Addr  // a tunnel address that never opens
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
		if p.Addr() == f.deaf {
			err = errors.New("cannot assign requested address")
			continue
		}
		served = append(served, p.Addr())
	}
	return served, err
}

// restart stands in for the resolver's own (Config.ResolverRestart).
func (f *fakeSockets) restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ord.add("restart")
}

// record puts the calls into the sequence of the other fakes.
func (f *fakeSockets) record(ord *order) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ord = ord
}

// hold makes these the ports other programs hold; none = all are free.
func (f *fakeSockets) hold(ports ...uint16) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taken = map[uint16]bool{}
	for _, p := range ports {
		f.taken[p] = true
	}
}

// tried are the pairs asked for, in order.
func (f *fakeSockets) tried() [][2]uint16 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.pairs)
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
			f.hold()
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
	b.Spec.Tunnel.AddrV6 = "fd66:66:0:2::1/64" // tunnels may not overlap
	var seen int
	steps := func() (got []string) {
		all := x.ord.all()
		for _, s := range all[seen:] {
			if strings.HasPrefix(s, "sockets:") || strings.HasPrefix(s, "redirect:") || s == "tunnels" {
				got = append(got, s)
			}
		}
		seen = len(all)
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

// What another program took at the start and gave back later changes nothing: the pair, both tables and UFW stay as they
// are. The pair held is tried first, and the others in their order when another program has it at the next switch-on.
func TestResolverPairIsKept(t *testing.T) {
	first, second, third := [2]uint16{15353, 15354}, [2]uint16{16353, 16354}, [2]uint16{17353, 17354}
	f := &fakeSockets{taken: map[uint16]bool{15353: true}}
	x, apply := resolverNode(t, f, nil)
	a := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	apply(1, true, a)
	state := func() []any {
		udp, tcp := x.host.udpPorts(), x.host.tcpPorts()
		sets := x.tun.redirects()
		return []any{f.last(), x.tun.lastRules(), sets[len(sets)-1], udp[len(udp)-1], tcp[len(tcp)-1]}
	}
	before := state()
	if f.last() != second {
		t.Fatalf("sockets on %v", f.last())
	}
	f.hold()
	apply(2, true, a)
	if after := state(); !reflect.DeepEqual(after, before) {
		t.Errorf("the first pair came free:\n%v\nwas:\n%v", after, before)
	}
	apply(3, false, a)
	f.hold(second[0], first[0])
	asked := len(f.tried())
	apply(4, true, a)
	if got, want := f.tried()[asked:], [][2]uint16{second, first, third}; !slices.Equal(got, want) {
		t.Errorf("tried %v, want %v", got, want)
	}
	if sets := x.tun.redirects(); len(sets[len(sets)-1]) != 1 || sets[len(sets)-1][0].DNSPorts != third {
		t.Errorf("redirect %+v", sets[len(sets)-1])
	}
}

// Every pair was taken and one comes free: the next sweep takes it, with nothing new from the panel and no restart.
func TestResolverTakesAFreedPairAtTheNextSweep(t *testing.T) {
	f := &fakeSockets{taken: map[uint16]bool{15353: true, 16353: true, 17353: true, 18353: true}}
	x, apply := resolverNode(t, f, func(a *Agent) { a.sweepEvery = 20 * time.Millisecond })
	apply(1, true, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	if udp, tcp := openPorts(x); len(udp)+len(tcp) != 0 {
		t.Fatalf("UFW lets in %v %v", udp, tcp)
	}
	f.hold(15353, 16353, 18353)
	third := []uint16{17353, 17354}
	eventually(t, func() bool {
		sets := x.tun.redirects()
		s := sets[len(sets)-1]
		udp, tcp := openPorts(x)
		return len(s) == 1 && s[0].DNSPorts == [2]uint16{17353, 17354} && strings.Contains(x.tun.lastRules(), "{ 17353, 17354 }") &&
			slices.Equal(udp, third) && slices.Equal(tcp, third)
	}, "the freed pair")
}

// The tunnel table was refused from the start, so the sockets opened for it have no tunnel that was ever set up: when the
// tunnel goes and the resolver is switched off, they close and their ports leave UFW all the same.
func TestResolverSocketsOfARefusedTableClose(t *testing.T) {
	f := &fakeSockets{}
	x, apply := resolverNode(t, f, nil)
	x.tun.setErr(errors.New("nft: refused"))
	apply(1, true, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	if udp, tcp := openPorts(x); len(udp) != 2 || len(tcp) != 2 {
		t.Fatalf("with the sockets open UFW lets in %v %v", udp, tcp)
	}
	seen := len(x.ord.all())
	apply(2, false)
	if !slices.Contains(x.ord.all()[seen:], "sockets:0") {
		t.Errorf("the sockets stay open: %v", x.ord.all()[seen:])
	}
	if udp, tcp := openPorts(x); len(udp)+len(tcp) != 0 {
		t.Errorf("UFW still lets in %v %v", udp, tcp)
	}
}

// The tunnel table of the test's tunnel on a node that never had the resolver on, as main renders it (the shape of
// hostctl's golden in TestRenderTunnelsGolden).
const tunnelTableWithoutResolver = `add table inet mistgate_awg
delete table inet mistgate_awg
table inet mistgate_awg {
	counter udp_51842 {
	}
	chain input {
		type filter hook input priority filter; policy accept;
		udp dport 51842 counter name udp_51842
		iifname "mgawg51842" ip daddr 10.66.4.1 icmp type echo-request accept
		iifname "mgawg51842" ip6 daddr fd66:66:0:1::1 icmpv6 type echo-request accept
		iifname "mgawg*" ip daddr { 10.66.4.1 } drop
		iifname "mgawg*" ip6 daddr { fd66:66:0:1::1 } drop
		iifname "mgawg*" tcp dport 443 accept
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

// Switched off and never marked, the node does nothing of the resolver's: no socket is asked for, no redirect, the tunnel
// table and UFW are those of main, through applies, a new session, a sweep and a restart from the saved state.
func TestResolverNeverOnIsNotTouched(t *testing.T) {
	f := &fakeSockets{}
	x := newL3Tuned(t, 3, false, func(a *Agent) {
		a.sweepEvery = time.Hour // every SetTunnels is one of the steps below
		a.cfg.ResolverListen = f.listen
	})
	f.record(x.ord)
	x.waitConnected()
	a := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	mustApply(t, x.panel, fullState(1, a)) // a panel that says nothing about the resolver
	off := fullState(2, a)
	off.Settings = &pb.NodeSettings{}
	mustApply(t, x.panel, off)
	check := func(step string, calls int) {
		t.Helper()
		x.tun.tmu.Lock()
		rules := slices.Clone(x.tun.rules)
		x.tun.tmu.Unlock()
		if len(rules) != calls {
			t.Errorf("%s: %d calls of SetTunnels, want %d", step, len(rules), calls)
		}
		for i, got := range rules {
			if got != tunnelTableWithoutResolver {
				t.Errorf("%s: tunnel table %d:\n%s", step, i, got)
			}
		}
		udp, tcp := x.host.udpPorts(), x.host.tcpPorts()
		if u, c := udp[len(udp)-1], tcp[len(tcp)-1]; !slices.Equal(u, []hostctl.UDPInboundPort{{Port: 51842}}) || len(c) != 0 {
			t.Errorf("%s: UFW lets in UDP %v, TCP %v", step, u, c)
		}
	}
	check("applied", 2)
	x.panel.settings.Store(&pb.NodeSettings{})
	x.panel.dropConn()
	x.waitConnected()
	x.a.jobs <- job{sweep: true}
	eventually(t, func() bool { return x.tun.setCount() == 3 }, "the sweep")
	check("a new session and a sweep", 3)

	if err := x.stop(); err != nil {
		t.Fatal(err)
	}
	x.a = x.newAgent() // a new tunnel host: its calls count from the restart
	x.a.sweepEvery = time.Hour
	x.a.cfg.ResolverListen = f.listen
	x.start()
	x.waitConnected() // the restore ran before the session
	check("restarted", 1)

	mustApply(t, x.panel, fullState(3)) // the last tunnel goes
	for _, s := range x.ord.all() {
		if strings.HasPrefix(s, "sockets:") || strings.HasPrefix(s, "redirect:") {
			t.Errorf("the resolver was touched: %s", s)
		}
	}
}
