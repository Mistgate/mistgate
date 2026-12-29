package resolver

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/mistgate/mistgate/internal/node/engine"
)

// fakeNet is the network of a core. It refuses DoH and answers every query over anything else with one A record.
type fakeNet struct {
	mu            sync.Mutex
	dialled       []string
	panics        atomic.Int32      // dials that panic
	cut           func(string) bool // addresses that refuse, besides DoH
	ttl           uint32            // of the answers, 0 = 60
	slow, release chan struct{}     // the answer about slow.example. waits for release, and says on slow that it does
}

func newFakeNet() *fakeNet {
	return &fakeNet{slow: make(chan struct{}, 8), release: make(chan struct{})}
}

func (n *fakeNet) addrs() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.dialled)
}

func (n *fakeNet) dial(_ context.Context, _, addr string) (net.Conn, error) {
	n.mu.Lock()
	n.dialled = append(n.dialled, addr)
	cut, ttl := n.cut, n.ttl
	if ttl == 0 {
		ttl = 60
	}
	n.mu.Unlock()
	if n.panics.Add(-1) >= 0 {
		panic("dial")
	}
	if strings.HasSuffix(addr, ":443") || cut != nil && cut(addr) {
		return nil, errBoom
	}
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		var hdr [2]byte
		if _, err := io.ReadFull(b, hdr[:]); err != nil {
			return
		}
		q := make([]byte, binary.BigEndian.Uint16(hdr[:]))
		if _, err := io.ReadFull(b, q); err != nil {
			return
		}
		var m, reply dns.Msg
		if m.Unpack(q) != nil || len(m.Question) != 1 {
			return
		}
		if m.Question[0].Name == "slow.example." {
			n.slow <- struct{}{}
			<-n.release
		}
		reply.SetReply(&m)
		reply.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: m.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl}, A: net.IPv4(203, 0, 113, 7)}}
		out, _ := reply.Pack()
		b.Write(frame(out))
	}()
	return a, nil
}

func ask(name string) []byte {
	m := new(dns.Msg)
	m.SetQuestion(name, dns.TypeA)
	b, _ := m.Pack()
	return b
}

// answered says whether b is the answer of fakeNet, which came through the whole way.
func answered(b []byte) bool {
	var m dns.Msg
	return m.Unpack(b) == nil && m.Rcode == dns.RcodeSuccess && len(m.Answer) == 1 && strings.HasSuffix(m.Answer[0].String(), "\t203.0.113.7")
}

// switched is the resolver of a marked node, on a fake network, with its owner's switch in the test's hands.
func switched(n *fakeNet, servers ...string) (*Resolver, *atomic.Bool) {
	on := new(atomic.Bool)
	on.Store(true)
	h := New(func() []string { return servers }, on.Load, func() bool { return true }, nil)
	h.dial = n.dial
	return h, on
}

// One UDP and one TCP session go from on to standby and back: they are answered all the time, nothing reaches the egress
// they wrap, and a query that runs at the switch is finished by the core it began with.
func TestSessionsOutliveStandby(t *testing.T) {
	n := newFakeNet()
	h, on := switched(n, "192.0.2.1")
	e := &fakeEgress{checkErr: errBoom}
	w := h.Wrap(e)
	udp, err := w.UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	tcp := flowTCP(t, w, magicAddr)
	slow, err := w.UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	askUDP := func(u engine.EgressUDP, name string) []byte {
		if _, err := u.WriteTo(ask(name), magicAddr); err != nil {
			t.Fatal(err)
		}
		a, err := readOne(t, u)
		if err != nil {
			t.Fatal(err)
		}
		return a.b
	}
	check := func(step string, u engine.EgressUDP, over func([]byte) []byte) {
		if err := w.CheckUDP(magicAddr); err != nil {
			t.Errorf("%s: CheckUDP: %v", step, err)
		}
		if !answered(askUDP(u, step+".udp.example.")) {
			t.Errorf("%s: no answer over UDP", step)
		}
		if !answered(over(ask(step + ".tcp.example."))) {
			t.Errorf("%s: no answer over TCP", step)
		}
	}
	check("on", udp, tcp)
	before := h.r

	if _, err := slow.WriteTo(ask("slow.example."), magicAddr); err != nil {
		t.Fatal(err)
	}
	<-n.slow
	on.Store(false)
	check("standby", udp, tcp)
	if h.r == before {
		t.Error("standby kept the core of the switched on resolver")
	}
	close(n.release)
	if a, err := readOne(t, slow); err != nil || !answered(a.b) {
		t.Errorf("the query that ran at the switch: %v", err)
	}

	// Sessions that begin on standby are the resolver's too.
	later := engine.ForUser(w, "anna")
	u, err := later.UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	check("later", u, flowTCP(t, later, magicAddr))

	before = h.r
	on.Store(true)
	check("again", udp, tcp)
	if h.r == before {
		t.Error("switched on again with the standby core")
	}
	if n, _, _ := e.count(); n != 0 || e.tcp != 0 || e.checks != 0 {
		t.Errorf("the egress saw %d UDP, %d TCP, %d checks", n, e.tcp, e.checks)
	}
}

func TestStandbyBlocksNothing(t *testing.T) {
	h, on := switched(newFakeNet(), "192.0.2.1")
	h.SetBlocklist(blocklist(t, "example.com"))
	u := flowUDP(t, h.Wrap(new(fakeEgress)), blockAddr)
	for _, step := range []bool{true, false, true} {
		on.Store(step)
		if got := isBlocked(t, u(query(7))); got != step {
			t.Errorf("on %v: blocked %v", step, got)
		}
	}
}

// On standby the node asks the servers of its settings or the fallback ones, in their order, and never does the work of
// recursion itself.
func TestStandbyAsksForwardersOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte("nameserver 198.51.100.7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := resolvConf
	resolvConf = path
	t.Cleanup(func() { resolvConf = old })
	for name, tc := range map[string]struct {
		servers, order []string
		cut            func(string) bool
	}{
		"its servers": {servers: []string{"192.0.2.1"}, order: []string{"192.0.2.1:53"}},
		"DoH silent":  {order: []string{"9.9.9.9:443", "1.1.1.1:443", "9.9.9.9:53"}},
		"only the host's answers": {order: []string{"9.9.9.9:443", "1.1.1.1:443", "9.9.9.9:53", "1.1.1.1:53", "198.51.100.7:53"},
			cut: func(a string) bool { return a == "9.9.9.9:53" || a == "1.1.1.1:53" }},
	} {
		n := newFakeNet()
		n.cut = tc.cut
		h, on := switched(n, tc.servers...)
		on.Store(false)
		if !answered(flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)(query(7))) {
			t.Errorf("%s: no answer", name)
		}
		// In the order of the first dial of each: the core checks a forwarder that failed again, in the background.
		var asked []string
		for _, a := range n.addrs() {
			if !slices.Contains(asked, a) {
				asked = append(asked, a)
			}
		}
		if !slices.Equal(asked, tc.order) {
			t.Errorf("%s: asked %v, want %v", name, asked, tc.order)
		}
	}
}

// Switched on, where recursion fails, the node asks the same servers in the same order: the host's, which may forge, last.
func TestSwitchedOnAsksTheHostLast(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte("nameserver 198.51.100.7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := resolvConf
	resolvConf = path
	t.Cleanup(func() { resolvConf = old })
	want := []string{"9.9.9.9:443", "1.1.1.1:443", "9.9.9.9:53", "1.1.1.1:53", "198.51.100.7:53"}
	n := newFakeNet()
	n.cut = func(a string) bool { return a != "198.51.100.7:53" } // recursion fails too
	h, _ := switched(n)
	if !answered(flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)(ask("example.com."))) {
		t.Error("no answer")
	}
	var asked []string
	for _, a := range n.addrs() {
		if slices.Contains(want, a) && !slices.Contains(asked, a) {
			asked = append(asked, a)
		}
	}
	if !slices.Equal(asked, want) {
		t.Errorf("asked %v, want %v", asked, want)
	}
}

// The tests do not depend on the routes of the machine.
func init() { routed = func(addr string) bool { return addr == "9.9.9.9" } }

// Without a route over IPv4 the node asks the same two servers over IPv6, until IPv4 comes up. A route that goes away
// changes nothing: a changed list drops the cache.
func TestFallbackFollowsTheRoute(t *testing.T) {
	oldConf, oldRouted := resolvConf, routed
	resolvConf = filepath.Join(t.TempDir(), "none")
	t.Cleanup(func() { resolvConf, routed = oldConf, oldRouted })
	have := map[string]bool{}
	routed = func(addr string) bool { return have[addr] }
	v4 := []string{"9.9.9.9:443", "1.1.1.1:443", "9.9.9.9:53"}
	v6 := []string{"[2620:fe::fe]:443", "[2606:4700:4700::1111]:443", "[2620:fe::fe]:53"}
	const quad9, quad96 = "9.9.9.9", "2620:fe::fe"
	for name, tc := range map[string]struct {
		first, later []string // the servers with a route when the node starts, and after its first query
		want, then   []string // what the first core asks, and the one after it; nil = the first stays
	}{
		"IPv4 only":             {[]string{quad9}, []string{quad9}, v4, nil},
		"both":                  {[]string{quad9, quad96}, []string{quad9, quad96}, v4, nil},
		"IPv6 only":             {[]string{quad96}, []string{quad96}, v6, nil},
		"IPv6 comes up later":   {nil, []string{quad96}, v4, v6},
		"IPv4 comes up later":   {nil, []string{quad9}, v4, nil},
		"IPv4 comes after IPv6": {[]string{quad96}, []string{quad9, quad96}, v6, v4},
		"IPv4 goes away":        {[]string{quad9}, []string{quad96}, v4, nil},
		"IPv6 goes away":        {[]string{quad96}, nil, v6, nil},
	} {
		h, on := switched(newFakeNet())
		on.Store(false)
		u := flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)
		for i, step := range []struct{ have, want []string }{{tc.first, tc.want}, {tc.later, tc.then}} {
			clear(have)
			for _, a := range step.have {
				have[a] = true
			}
			n := newFakeNet()
			h.dial = n.dial // a core keeps the network it was built with
			if !answered(u(ask([]string{"one.example.", "two.example."}[i]))) {
				t.Fatalf("%s: no answer", name)
			}
			var asked []string
			for _, a := range n.addrs() {
				if !slices.Contains(asked, a) {
					asked = append(asked, a)
				}
			}
			if !slices.Equal(asked, step.want) {
				t.Errorf("%s: step %d asked %v, want %v", name, i, asked, step.want)
			}
		}
	}
}

// The owner's list may be one of the public servers: that is another core, without recursion.
func TestOwnersPublicServerIsAnotherCore(t *testing.T) {
	var servers []string
	h := New(func() []string { return servers }, func() bool { return true }, nil, slog.New(slog.DiscardHandler))
	r := h.current()
	servers = public4[:1]
	if h.current() == r {
		t.Error("the core of recursion stayed")
	}
}

// A query that was let in before a switch-off asks for the core after it: on a node that is not marked that is the same
// core, not one for standby.
func TestNoStandbyCoreWithoutTheMark(t *testing.T) {
	var logs bytes.Buffer
	var on atomic.Bool
	on.Store(true)
	h := New(func() []string { return []string{"192.0.2.1"} }, on.Load, func() bool { return false }, slog.New(slog.NewTextHandler(&logs, nil)))
	r := h.current()
	logs.Reset()
	on.Store(false)
	if h.current() != r || logs.Len() != 0 {
		t.Errorf("another core: %s", logs.String())
	}
}

// Sessions of one person share the resolver's limits on standby too.
func TestStandbyKeepsOnePersonsLimit(t *testing.T) {
	h, on := switched(newFakeNet(), "192.0.2.1")
	on.Store(false)
	w := h.Wrap(new(fakeEgress))
	flows := []func([]byte) []byte{flowUDP(t, engine.ForUser(w, "anna"), magicAddr), flowUDP(t, engine.ForUser(w, "anna"), magicAddr)}
	answered := 0
	for i := range 600 { // under 200 a session and a second of refill: only a shared bucket runs dry
		if rcodeOf(t, flows[i%2]) == dns.RcodeSuccess {
			answered++
		}
	}
	if answered >= 400 {
		t.Fatalf("one person got %d answers", answered)
	}
}

func TestStandbyOutlivesAPanic(t *testing.T) {
	n := newFakeNet()
	h, on := switched(n, "192.0.2.1")
	on.Store(false)
	n.panics.Store(1)
	u := flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)
	if code := rcodeOf(t, func([]byte) []byte { return u(ask("one.example.")) }); code != dns.RcodeServerFailure {
		t.Fatalf("rcode %d after a panic", code)
	}
	if !answered(u(ask("two.example."))) {
		t.Fatal("no answer after a panic")
	}
}

// The sockets of the tunnels answer on standby as when the resolver is on.
func TestListenerAnswersOnStandby(t *testing.T) {
	listenTestPort(t)
	h, on := switched(newFakeNet(), "192.0.2.1")
	if err := listen(h, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer h.Listen(nil, testPorts())
	on.Store(false)
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), listenPort).String()
	for _, network := range []string{"udp", "tcp"} {
		m, _, err := (&dns.Client{Net: network, Timeout: 5 * time.Second}).Exchange(q, addr)
		if err != nil || len(m.Answer) != 1 {
			t.Errorf("%s: %v %v", network, m, err)
		}
	}
}
