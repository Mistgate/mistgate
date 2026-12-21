package resolver

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// lab is a fake DNS hierarchy on distinct 127.0.0.x addresses. Every server
// listens on an ephemeral port; labPort maps the address to that port so the
// recursion code, which only sees A records, finds it.
type lab struct {
	t     *testing.T
	ports map[netip.Addr]uint16
	n     int
}

func newLab(t *testing.T) *lab {
	t.Helper()
	return &lab{t: t, ports: make(map[netip.Addr]uint16)}
}

func (l *lab) reserve() string {
	l.n++
	return fmt.Sprintf("127.0.0.%d", l.n+1)
}

func (l *lab) serve(handler dns.Handler) string {
	l.t.Helper()
	return l.serveAt(l.reserve(), handler)
}

func (l *lab) serveAt(ip string, handler dns.Handler) string {
	l.t.Helper()
	var lis net.Listener
	var pc net.PacketConn
	var err error
	for i := 0; i < 64; i++ {
		lis, err = net.Listen("tcp", net.JoinHostPort(ip, "0"))
		if err != nil {
			continue
		}
		pc, err = net.ListenPacket("udp", lis.Addr().String())
		if err == nil {
			break
		}
		lis.Close()
	}
	if err != nil {
		l.t.Fatal(err)
	}
	a := &dns.Server{Listener: lis, Handler: handler}
	b := &dns.Server{PacketConn: pc, Handler: handler}
	go a.ActivateAndServe()
	go b.ActivateAndServe()
	l.t.Cleanup(func() { a.Shutdown(); b.Shutdown() })
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		l.t.Fatal(err)
	}
	l.ports[addr] = uint16(lis.Addr().(*net.TCPAddr).Port)
	return lis.Addr().String()
}

// options builds resolver options that use roots as the root servers.
func (l *lab) options(roots ...string) Options {
	opts := Options{CacheBytes: 1 << 20}
	for _, r := range roots {
		opts.Roots = append(opts.Roots, netip.MustParseAddrPort(r))
	}
	opts.labPort = func(a netip.Addr) uint16 { return l.ports[a] }
	return opts
}

// blackhole accepts queries and never answers. It counts the UDP queries it saw.
func (l *lab) blackhole(ip string) (string, *atomic.Int32) {
	l.t.Helper()
	var n atomic.Int32
	// TCP first, then UDP on the same port, retrying: Windows reserves TCP port ranges.
	var pc net.PacketConn
	var lis net.Listener
	var err error
	for i := 0; i < 64; i++ {
		if lis, err = net.Listen("tcp", net.JoinHostPort(ip, "0")); err != nil {
			continue
		}
		if pc, err = net.ListenPacket("udp", lis.Addr().String()); err == nil {
			break
		}
		lis.Close()
	}
	if err != nil {
		l.t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				return
			}
			n.Add(1)
		}
	}()
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c); c.Close() }()
		}
	}()
	l.t.Cleanup(func() { pc.Close(); lis.Close() })
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		l.t.Fatal(err)
	}
	l.ports[addr] = uint16(lis.Addr().(*net.TCPAddr).Port)
	return lis.Addr().String(), &n
}

type nsGlue struct {
	name string
	ip   string
}

// fakeZone is a small authoritative server: exact records, delegations with
// glue, and optional injected (poison) records.
type fakeZone struct {
	origin   string
	records  map[string][]dns.RR
	children map[string][]dns.RR
	glue     map[string][]dns.RR
	inject   []dns.RR
	extra    []dns.RR
	noSOA    bool
}

func newZone(origin string) *fakeZone {
	return &fakeZone{
		origin:   dns.Fqdn(origin),
		records:  make(map[string][]dns.RR),
		children: make(map[string][]dns.RR),
		glue:     make(map[string][]dns.RR),
	}
}

func (z *fakeZone) add(rr dns.RR) *fakeZone {
	k := strings.ToLower(rr.Header().Name)
	z.records[k] = append(z.records[k], rr)
	return z
}

func (z *fakeZone) a(name, ip string, ttl uint32) *fakeZone {
	return z.add(&dns.A{
		Hdr: dns.RR_Header{Name: dns.Fqdn(name), Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl},
		A:   net.ParseIP(ip),
	})
}

func (z *fakeZone) cname(name, target string, ttl uint32) *fakeZone {
	return z.add(&dns.CNAME{
		Hdr:    dns.RR_Header{Name: dns.Fqdn(name), Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: ttl},
		Target: dns.Fqdn(target),
	})
}

func (z *fakeZone) delegate(child string, ttl uint32, refs ...nsGlue) *fakeZone {
	child = dns.Fqdn(child)
	for _, ref := range refs {
		z.children[child] = append(z.children[child], &dns.NS{
			Hdr: dns.RR_Header{Name: child, Rrtype: dns.TypeNS, Class: dns.ClassINET, Ttl: ttl},
			Ns:  dns.Fqdn(ref.name),
		})
		if ref.ip != "" {
			z.glue[child] = append(z.glue[child], &dns.A{
				Hdr: dns.RR_Header{Name: dns.Fqdn(ref.name), Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl},
				A:   net.ParseIP(ref.ip),
			})
		}
	}
	return z
}

func (z *fakeZone) soa(ttl uint32) dns.RR {
	ns := "ns." + z.origin
	if z.origin == "." {
		ns = "a.root-servers.net."
	}
	return &dns.SOA{
		Hdr:     dns.RR_Header{Name: z.origin, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: ttl},
		Ns:      dns.Fqdn(ns),
		Mbox:    dns.Fqdn("host." + z.origin),
		Serial:  1,
		Refresh: 3600,
		Retry:   600,
		Expire:  86400,
		Minttl:  ttl,
	}
}

func (z *fakeZone) match(name string) string {
	best := ""
	for c := range z.children {
		if dns.IsSubDomain(c, name) && len(c) > len(best) {
			best = c
		}
	}
	return best
}

func (z *fakeZone) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(q)
	m.Authoritative = true
	if len(q.Question) != 1 {
		w.WriteMsg(m)
		return
	}
	name := strings.ToLower(q.Question[0].Name)
	qtype := q.Question[0].Qtype
	if rrs := z.records[name]; len(rrs) > 0 {
		for _, rr := range rrs {
			if rr.Header().Rrtype == qtype || rr.Header().Rrtype == dns.TypeCNAME {
				m.Answer = append(m.Answer, dns.Copy(rr))
			}
		}
		if len(m.Answer) == 0 && !z.noSOA {
			m.Ns = append(m.Ns, z.soa(60))
		}
		for _, rr := range z.inject {
			m.Answer = append(m.Answer, dns.Copy(rr))
		}
		w.WriteMsg(m)
		return
	}
	if child := z.match(name); child != "" {
		m.Authoritative = false
		for _, rr := range z.children[child] {
			m.Ns = append(m.Ns, dns.Copy(rr))
		}
		for _, rr := range z.glue[child] {
			m.Extra = append(m.Extra, dns.Copy(rr))
		}
		for _, rr := range z.extra {
			m.Extra = append(m.Extra, dns.Copy(rr))
		}
		w.WriteMsg(m)
		return
	}
	if !z.noSOA {
		m.Ns = append(m.Ns, z.soa(60))
	}
	m.Rcode = dns.RcodeNameError
	w.WriteMsg(m)
}

// query builds a client query for name.
func query(name string, qtype uint16) []byte {
	q := new(dns.Msg)
	q.SetQuestion(dns.Fqdn(name), qtype)
	q.RecursionDesired = true
	q.SetEdns0(1232, false)
	b, _ := q.Pack()
	return b
}

func resolve(t *testing.T, r *Resolver, name string, qtype uint16) *dns.Msg {
	t.Helper()
	m := unpack(t, r.Exchange(context.Background(), query(name, qtype), "client"))
	return m
}

func hasA(m *dns.Msg, name, ip string) bool {
	for _, rr := range m.Answer {
		if a, ok := rr.(*dns.A); ok && strings.EqualFold(a.Hdr.Name, dns.Fqdn(name)) && a.A.Equal(net.ParseIP(ip)) {
			return true
		}
	}
	return false
}

func countType(m *dns.Msg, t uint16) int {
	n := 0
	for _, rr := range m.Answer {
		if rr.Header().Rrtype == t {
			n++
		}
	}
	return n
}

// setSRTT pins a server's smoothed RTT so a test does not depend on the random
// starting value of a server that has never answered.
func setSRTT(r *Resolver, ip string, d time.Duration) {
	a := netip.MustParseAddr(ip)
	key := netip.AddrPortFrom(a, r.opts.labPort(a)).String()
	r.rec.rtt.mu.Lock()
	r.rec.rtt.m[key] = &rttState{srtt: d, at: time.Now()}
	r.rec.rtt.mu.Unlock()
}

func setFastTimeouts(t *testing.T) {
	t.Helper()
	oldTimeout, oldSoft, oldDown := recursionTimeout, recursionSoftTimeout, serverDownFor
	recursionTimeout = 150 * time.Millisecond
	recursionSoftTimeout = 2 * time.Second
	serverDownFor = 30 * time.Second
	t.Cleanup(func() { recursionTimeout, recursionSoftTimeout, serverDownFor = oldTimeout, oldSoft, oldDown })
}

// Test 1: delegation with in-bailiwick glue, and a glueless NS name that must
// be resolved through recursion.
func TestRecursionDelegationAndGluelessNS(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP, exampleIP, gluelessIP := l.reserve(), l.reserve(), l.reserve(), l.reserve(), l.reserve()

	testZone := newZone("test.")
	testZone.delegate("example.test.", 300, nsGlue{"ns.example.test.", authIP})
	testZone.delegate("glueless.test.", 300, nsGlue{"ns.example.", ""})

	auth := newZone("example.test.")
	auth.a("www.example.test.", "192.0.2.1", 300)

	exampleZone := newZone("example.")
	exampleZone.a("ns.example.", gluelessIP, 300)

	glueless := newZone("glueless.test.")
	glueless.a("www.glueless.test.", "192.0.2.9", 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	root.delegate("example.", 300, nsGlue{"ns.example.", exampleIP})

	l.serveAt(gluelessIP, glueless)
	l.serveAt(exampleIP, exampleZone)
	l.serveAt(authIP, auth)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)

	r := New(l.options(rootAddr))
	if m := resolve(t, r, "www.example.test.", dns.TypeA); !hasA(m, "www.example.test.", "192.0.2.1") {
		t.Fatalf("glue delegation: %v", m)
	}
	if m := resolve(t, r, "www.glueless.test.", dns.TypeA); !hasA(m, "www.glueless.test.", "192.0.2.9") {
		t.Fatalf("glueless NS: %v", m)
	}
}

// Test 2: a CNAME across zones is followed; more than 8 CNAMEs is SERVFAIL.
func TestRecursionCNAME(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, exampleIP := l.reserve(), l.reserve(), l.reserve()

	testZone := newZone("test.")
	testZone.cname("alias.test.", "www.example.", 300)
	for i := 0; i < 9; i++ {
		testZone.cname(fmt.Sprintf("c%d.test.", i), fmt.Sprintf("c%d.test.", i+1), 300)
	}
	for i := 0; i < 8; i++ {
		testZone.cname(fmt.Sprintf("d%d.test.", i), fmt.Sprintf("d%d.test.", i+1), 300)
	}
	testZone.a("d8.test.", "192.0.2.8", 300)

	exampleZone := newZone("example.")
	exampleZone.a("www.example.", "192.0.2.2", 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	root.delegate("example.", 300, nsGlue{"ns.example.", exampleIP})

	l.serveAt(exampleIP, exampleZone)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "alias.test.", dns.TypeA)
	if !hasA(m, "www.example.", "192.0.2.2") || countType(m, dns.TypeCNAME) != 1 {
		t.Fatalf("cross-zone CNAME: %v", m)
	}
	if m := resolve(t, r, "d0.test.", dns.TypeA); !hasA(m, "d8.test.", "192.0.2.8") {
		t.Fatalf("8-hop CNAME: %v", m)
	}
	if m := resolve(t, r, "c0.test.", dns.TypeA); m.Rcode != dns.RcodeServerFailure {
		t.Fatalf("9-hop CNAME should fail: %v", m)
	}
}

// Test 3: a dead first NS is skipped, the second answers, and the dead server
// is not queried again.
func TestRecursionDeadServerSkipped(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, deadIP, liveIP := l.reserve(), l.reserve(), l.reserve(), l.reserve()
	_, deadCount := l.blackhole(deadIP)

	testZone := newZone("test.")
	testZone.delegate("dead.test.", 300,
		nsGlue{"ns1.dead.test.", deadIP},
		nsGlue{"ns2.dead.test.", liveIP})

	live := newZone("dead.test.")
	live.a("www.dead.test.", "192.0.2.3", 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(liveIP, live)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))
	setSRTT(r, deadIP, 0)
	setSRTT(r, liveIP, 10*time.Millisecond)
	old := exploreOne
	exploreOne = 0 // the order must be exactly by srtt here
	t.Cleanup(func() { exploreOne = old })

	if m := resolve(t, r, "www.dead.test.", dns.TypeA); !hasA(m, "www.dead.test.", "192.0.2.3") {
		t.Fatalf("dead NS: %v", m)
	}
	if got := deadCount.Load(); got != 1 {
		t.Fatalf("dead server queried %d times, want 1", got)
	}
	if m := resolve(t, r, "other.dead.test.", dns.TypeA); m.Rcode != dns.RcodeNameError {
		t.Fatalf("second query: %v", m)
	}
	if got := deadCount.Load(); got != 1 {
		t.Fatalf("dead server was queried again: %d", got)
	}
}

// Test 4: a REFUSED server and a server that refers back up are both skipped.
func TestRecursionLameServerSkipped(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP := l.reserve(), l.reserve()
	refusedIP, backIP := l.reserve(), l.reserve()
	live1IP, live2IP := l.reserve(), l.reserve()

	refused := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		w.WriteMsg(response(q, dns.RcodeRefused))
	})
	back := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Ns = []dns.RR{&dns.NS{
			Hdr: dns.RR_Header{Name: "back.test.", Rrtype: dns.TypeNS, Class: dns.ClassINET, Ttl: 300},
			Ns:  "ns.back.test.",
		}}
		w.WriteMsg(m)
	})

	testZone := newZone("test.")
	testZone.delegate("refused.test.", 300,
		nsGlue{"ns1.refused.test.", refusedIP},
		nsGlue{"ns2.refused.test.", live1IP})
	testZone.delegate("back.test.", 300,
		nsGlue{"ns1.back.test.", backIP},
		nsGlue{"ns2.back.test.", live2IP})

	live1 := newZone("refused.test.")
	live1.a("www.refused.test.", "192.0.2.4", 300)
	live2 := newZone("back.test.")
	live2.a("www.back.test.", "192.0.2.5", 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(refusedIP, refused)
	l.serveAt(backIP, back)
	l.serveAt(live1IP, live1)
	l.serveAt(live2IP, live2)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "www.refused.test.", dns.TypeA); !hasA(m, "www.refused.test.", "192.0.2.4") {
		t.Fatalf("REFUSED NS: %v", m)
	}
	if m := resolve(t, r, "www.back.test.", dns.TypeA); !hasA(m, "www.back.test.", "192.0.2.5") {
		t.Fatalf("referral back up: %v", m)
	}
}

// Test 7: records outside the zone being asked are neither returned nor cached.
func TestRecursionBailiwick(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP, exampleIP := l.reserve(), l.reserve(), l.reserve(), l.reserve()

	poison := &dns.A{
		Hdr: dns.RR_Header{Name: "victim.example.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300},
		A:   net.ParseIP("10.0.0.66"),
	}
	testZone := newZone("test.")
	testZone.a("www.example.test.", "192.0.2.1", 300)
	testZone.inject = []dns.RR{poison}
	testZone.delegate("example.test.", 300, nsGlue{"ns.example.test.", authIP})
	testZone.extra = []dns.RR{poison}

	auth := newZone("example.test.")
	// QNAME minimisation asks test. only for example.test., gets the referral
	// and asks auth for www.example.test., so auth holds that name as it would
	// in a real delegation.
	auth.a("www.example.test.", "192.0.2.1", 300)
	auth.a("foo.example.test.", "192.0.2.2", 300)
	// alias points out of zone and carries a forged in-packet A record for its
	// target; the forged record must be dropped and the target re-resolved.
	auth.cname("alias.example.test.", "victim.example.", 300)
	auth.inject = []dns.RR{poison}
	// out.test. is delegated to a name in example. with forged out-of-bailiwick
	// glue; the glue must be ignored and the NS address resolved through example.
	testZone.delegate("out.test.", 300, nsGlue{"ns.victim.example.", "10.0.0.66"})

	exampleZone := newZone("example.")
	exampleZone.a("victim.example.", "10.0.0.1", 300)
	exampleZone.a("ns.victim.example.", authIP, 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	root.delegate("example.", 300, nsGlue{"ns.example.", exampleIP})

	l.serveAt(exampleIP, exampleZone)
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if len(q.Question) == 1 && dns.IsSubDomain("out.test.", q.Question[0].Name) {
			m := new(dns.Msg)
			m.SetReply(q)
			m.Authoritative = true
			m.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.20"),
			}}
			w.WriteMsg(m)
			return
		}
		auth.ServeDNS(w, q)
	}))
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.example.test.", dns.TypeA)
	if !hasA(m, "www.example.test.", "192.0.2.1") || hasA(m, "victim.example.", "10.0.0.66") {
		t.Fatalf("answer poison was returned: %v", m)
	}
	if m := resolve(t, r, "foo.example.test.", dns.TypeA); !hasA(m, "foo.example.test.", "192.0.2.2") {
		t.Fatalf("referral: %v", m)
	}
	if m := resolve(t, r, "alias.example.test.", dns.TypeA); !hasA(m, "victim.example.", "10.0.0.1") || hasA(m, "victim.example.", "10.0.0.66") {
		t.Fatalf("out-of-zone CNAME poison: %v", m)
	}
	if m := resolve(t, r, "www.out.test.", dns.TypeA); !hasA(m, "www.out.test.", "192.0.2.20") {
		t.Fatalf("out-of-bailiwick glue was used: %v", m)
	}
	d := r.rec.closest("example.test.")
	if d == nil {
		t.Fatal("no delegation cached")
	}
	for _, a := range d.addrs {
		if a == netip.MustParseAddr("10.0.0.66") {
			t.Fatalf("poisoned glue cached: %v", d.addrs)
		}
	}
	if m := resolve(t, r, "victim.example.", dns.TypeA); !hasA(m, "victim.example.", "10.0.0.1") {
		t.Fatalf("victim answered from poison: %v", m)
	}
}

// Test 8: a delegation loop runs into the 32-query budget, and the fallback
// answers the client.
func TestRecursionBudgetAndFallback(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	loopIP, fallbackIP := l.reserve(), l.reserve()

	var n atomic.Int32
	loopAddr := l.serveAt(loopIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		k := int(n.Add(1)) - 1
		labels := dns.SplitDomainName(q.Question[0].Name)
		if k+1 >= len(labels) {
			w.WriteMsg(response(q, dns.RcodeNameError))
			return
		}
		zone := dns.Fqdn(strings.Join(labels[len(labels)-(k+1):], "."))
		m := new(dns.Msg)
		m.SetReply(q)
		m.Ns = []dns.RR{&dns.NS{
			Hdr: dns.RR_Header{Name: zone, Rrtype: dns.TypeNS, Class: dns.ClassINET, Ttl: 300},
			Ns:  dns.Fqdn("ns." + zone),
		}}
		m.Extra = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: dns.Fqdn("ns." + zone), Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300},
			A:   net.ParseIP(loopIP),
		}}
		w.WriteMsg(m)
	}))
	fallbackAddr := l.serveAt(fallbackIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.99"),
		}}
		w.WriteMsg(m)
	}))

	labels := make([]string, 50)
	for i := range labels {
		labels[i] = fmt.Sprintf("l%d", i)
	}
	name := strings.Join(labels, ".") + "."

	opts := l.options(loopAddr)
	opts.Fallback = []string{fallbackAddr}
	r := New(opts)

	m := resolve(t, r, name, dns.TypeA)
	if !hasA(m, name, "192.0.2.99") {
		t.Fatalf("fallback answer: %v", m)
	}
	if got := n.Load(); got < 20 || got > 32 {
		t.Fatalf("loop queries = %d, want <= 32", got)
	}
	if r.Stats().Fallbacks == 0 || r.Stats().Recursions == 0 {
		t.Fatalf("counters: %+v", r.Stats())
	}
}

// Test 9: a negative UDP answer without SOA is re-asked over TCP.
func TestRecursionNegativeWithoutSOA(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var tcp atomic.Int32
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			m.Rcode = dns.RcodeNameError
			w.WriteMsg(m)
			return
		}
		tcp.Add(1)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.7"),
		}}
		w.WriteMsg(m)
	}))

	testZone := newZone("test.")
	testZone.delegate("nosoa.test.", 300, nsGlue{"ns.nosoa.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.nosoa.test.", dns.TypeA)
	if !hasA(m, "www.nosoa.test.", "192.0.2.7") || tcp.Load() == 0 {
		t.Fatalf("no-SOA re-ask: %v tcp=%d", m, tcp.Load())
	}
}

// Test 10: a truncated UDP answer is retried over TCP.
func TestRecursionTruncatedUsesTCP(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var tcp atomic.Int32
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			m.Truncated = true
			m.Ns = []dns.RR{&dns.SOA{
				Hdr:     dns.RR_Header{Name: "big.test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60},
				Ns:      "ns.big.test.",
				Mbox:    "host.big.test.",
				Serial:  1,
				Refresh: 3600,
				Retry:   600,
				Expire:  86400,
				Minttl:  60,
			}}
			w.WriteMsg(m)
			return
		}
		tcp.Add(1)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.6"),
		}}
		w.WriteMsg(m)
	}))

	testZone := newZone("test.")
	testZone.delegate("big.test.", 300, nsGlue{"ns.big.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.big.test.", dns.TypeA)
	if !hasA(m, "www.big.test.", "192.0.2.6") || tcp.Load() == 0 {
		t.Fatalf("TC to TCP: %v tcp=%d", m, tcp.Load())
	}
}

// Test 12: a second name in a cached zone does not hit the root or the TLD.
func TestRecursionCachedDelegation(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var rootCount, testCount atomic.Int32
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	testZone := newZone("test.")
	testZone.delegate("example.test.", 300, nsGlue{"ns.example.test.", authIP})
	auth := newZone("example.test.")
	auth.a("a.example.test.", "192.0.2.11", 300)
	auth.a("b.example.test.", "192.0.2.12", 300)

	l.serveAt(authIP, auth)
	l.serveAt(testIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		testCount.Add(1)
		testZone.ServeDNS(w, q)
	}))
	rootAddr := l.serveAt(rootIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		rootCount.Add(1)
		root.ServeDNS(w, q)
	}))
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "a.example.test.", dns.TypeA); !hasA(m, "a.example.test.", "192.0.2.11") {
		t.Fatalf("first query: %v", m)
	}
	if m := resolve(t, r, "b.example.test.", dns.TypeA); !hasA(m, "b.example.test.", "192.0.2.12") {
		t.Fatalf("second query: %v", m)
	}
	if got := rootCount.Load(); got != 1 {
		t.Fatalf("root queried %d times, want 1", got)
	}
	if got := testCount.Load(); got != 1 {
		t.Fatalf("TLD queried %d times, want 1", got)
	}
}

// A server that rejects EDNS with FORMERR is asked again without EDNS.
func TestRecursionFORMERRWithoutEDNS(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var sawNoEDNS atomic.Int32
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if len(q.Extra) > 0 {
			w.WriteMsg(response(q, dns.RcodeFormatError))
			return
		}
		sawNoEDNS.Add(1)
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.44"),
		}}
		w.WriteMsg(m)
	}))

	testZone := newZone("test.")
	testZone.delegate("formerr.test.", 300, nsGlue{"ns.formerr.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.formerr.test.", dns.TypeA)
	if !hasA(m, "www.formerr.test.", "192.0.2.44") || sawNoEDNS.Load() == 0 {
		t.Fatalf("FORMERR retry: %v noEDNS=%d", m, sawNoEDNS.Load())
	}
}

// Every upstream query uses a fresh random ID and a fresh connected socket.
func TestRecursionFreshIDAndSocket(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var mu sync.Mutex
	ids := make(map[uint16]bool)
	ports := make(map[string]bool)
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		mu.Lock()
		ids[q.Id] = true
		ports[w.RemoteAddr().String()] = true
		mu.Unlock()
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.55"),
		}}
		w.WriteMsg(m)
	}))

	testZone := newZone("test.")
	testZone.delegate("fresh.test.", 300, nsGlue{"ns.fresh.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	const n = 4
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("h%d.fresh.test.", i)
		if m := resolve(t, r, name, dns.TypeA); !hasA(m, name, "192.0.2.55") {
			t.Fatalf("query %d: %v", i, m)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ports) != n {
		t.Fatalf("distinct client ports = %d, want %d", len(ports), n)
	}
	if len(ids) < 2 {
		t.Fatalf("upstream IDs reused: %v", ids)
	}
}

// QNAME minimisation: the TLD server is asked for one more label than its
// zone, not the full name; and an intermediate name that wrongly gets
// NXDOMAIN makes the resolver ask the full name instead.
func TestRecursionQNameMinimisation(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var mu sync.Mutex
	var seen []string
	testZone := newZone("test.")
	testZone.delegate("example.test.", 300, nsGlue{"ns.example.test.", authIP})
	auth := newZone("example.test.")
	auth.a("www.example.test.", "192.0.2.31", 300)
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(authIP, auth)
	l.serveAt(testIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		mu.Lock()
		seen = append(seen, q.Question[0].Name)
		mu.Unlock()
		testZone.ServeDNS(w, q)
	}))
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "www.example.test.", dns.TypeA); !hasA(m, "www.example.test.", "192.0.2.31") {
		t.Fatalf("minimised resolution: %v", m)
	}
	mu.Lock()
	got := append([]string(nil), seen...)
	mu.Unlock()
	if len(got) == 0 {
		t.Fatal("TLD was never asked")
	}
	for _, n := range got {
		if !strings.EqualFold(n, "example.test.") {
			t.Fatalf("TLD was asked for %q, want only example.test. (one label more than its zone)", n)
		}
	}

	// A broken auth server answers the intermediate name sub.example.test.
	// with NXDOMAIN: minimisation stops for that zone and the full name is
	// asked instead.
	l2 := newLab(t)
	root2IP, test2IP, auth2IP := l2.reserve(), l2.reserve(), l2.reserve()
	test2 := newZone("test.")
	test2.delegate("example.test.", 300, nsGlue{"ns.example.test.", auth2IP})
	auth2 := newZone("example.test.")
	auth2.a("www.sub.example.test.", "192.0.2.32", 300)
	root2 := newZone(".")
	root2.delegate("test.", 300, nsGlue{"ns.test.", test2IP})
	l2.serveAt(auth2IP, auth2)
	l2.serveAt(test2IP, test2)
	root2Addr := l2.serveAt(root2IP, root2)
	r2 := New(l2.options(root2Addr))

	if m := resolve(t, r2, "www.sub.example.test.", dns.TypeA); !hasA(m, "www.sub.example.test.", "192.0.2.32") {
		t.Fatalf("NXDOMAIN fallback to the full name: %v", m)
	}
}

// 0x20: a server that echoes the question lower-cased is retried over TCP once
// and the answer is cached.
func TestRecursion0x20CaseEcho(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var udp, tcp atomic.Int32
	l.serveAt(authIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		name := strings.ToLower(q.Question[0].Name)
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			udp.Add(1)
			m.Question[0].Name = name // does not echo the case it was asked with
		} else {
			tcp.Add(1)
		}
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.77"),
		}}
		w.WriteMsg(m)
	}))
	testZone := newZone("test.")
	testZone.delegate("case.test.", 300, nsGlue{"ns.case.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "www.case.test.", dns.TypeA); !hasA(m, "www.case.test.", "192.0.2.77") {
		t.Fatalf("0x20 answer: %v", m)
	}
	if udp.Load() != 1 || tcp.Load() != 1 {
		t.Fatalf("udp=%d tcp=%d, want one UDP query then one TCP retry", udp.Load(), tcp.Load())
	}
	if m := resolve(t, r, "www.case.test.", dns.TypeA); !hasA(m, "www.case.test.", "192.0.2.77") {
		t.Fatalf("second answer: %v", m)
	}
	if udp.Load() != 1 || tcp.Load() != 1 {
		t.Fatalf("answer not cached: udp=%d tcp=%d", udp.Load(), tcp.Load())
	}
}

// The circuit breaker: after 20 failed recursions a query goes straight to the
// Fallback, and after the hold recursion is tried again.
func TestRecursionBreaker(t *testing.T) {
	setFastTimeouts(t)
	recursionTimeout = 30 * time.Millisecond
	oldWindow, oldHold := breakerWindow, breakerHold
	breakerWindow, breakerHold = 30*time.Second, 300*time.Millisecond
	t.Cleanup(func() { breakerWindow, breakerHold = oldWindow, oldHold })

	l := newLab(t)
	rootIP, fbIP := l.reserve(), l.reserve()
	rootAddr, deadCount := l.blackhole(rootIP)
	fbAddr := l.serveAt(fbIP, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.99"),
		}}
		w.WriteMsg(m)
	}))
	opts := l.options(rootAddr)
	opts.Fallback = []string{fbAddr}
	r := New(opts)

	for i := 0; i < breakerMin; i++ {
		name := fmt.Sprintf("b%d.example.", i)
		if m := resolve(t, r, name, dns.TypeA); !hasA(m, name, "192.0.2.99") {
			t.Fatalf("query %d: %v", i, m)
		}
	}
	if trips := r.Stats().BreakerTrips; trips != 1 {
		t.Fatalf("BreakerTrips = %d after %d failed recursions, want 1", trips, breakerMin)
	}
	before := deadCount.Load()
	if m := resolve(t, r, "after.example.", dns.TypeA); !hasA(m, "after.example.", "192.0.2.99") {
		t.Fatalf("breaker fallback: %v", m)
	}
	if got := deadCount.Load(); got != before {
		t.Fatalf("breaker open, but recursion was tried: dead server queries %d -> %d", before, got)
	}
	time.Sleep(breakerHold + 100*time.Millisecond)
	if m := resolve(t, r, "later.example.", dns.TypeA); !hasA(m, "later.example.", "192.0.2.99") {
		t.Fatalf("after hold: %v", m)
	}
	if got := deadCount.Load(); got <= before {
		t.Fatalf("recursion not tried again after the hold: dead server queries %d", got)
	}
}

// Server selection by smoothed RTT: with a slow and a fast server in the same
// zone, after a few queries the fast one gets most queries.
func TestRecursionSRTTSelection(t *testing.T) {
	setFastTimeouts(t)
	recursionTimeout = 500 * time.Millisecond

	l := newLab(t)
	rootIP, testIP, fastIP, slowIP := l.reserve(), l.reserve(), l.reserve(), l.reserve()
	var fast, slow atomic.Int32
	answerFrom := func(c *atomic.Int32, delay time.Duration) dns.Handler {
		return dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
			c.Add(1)
			if delay > 0 {
				time.Sleep(delay)
			}
			m := new(dns.Msg)
			m.SetReply(q)
			m.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.5"),
			}}
			w.WriteMsg(m)
		})
	}
	l.serveAt(fastIP, answerFrom(&fast, 0))
	l.serveAt(slowIP, answerFrom(&slow, 200*time.Millisecond))
	testZone := newZone("test.")
	testZone.delegate("example.test.", 300,
		nsGlue{"ns1.example.test.", slowIP},
		nsGlue{"ns2.example.test.", fastIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	const warmup, window = 10, 60
	for i := 0; i < warmup+window; i++ {
		name := fmt.Sprintf("h%d.example.test.", i)
		if m := resolve(t, r, name, dns.TypeA); !hasA(m, name, "192.0.2.5") {
			t.Fatalf("query %d: %v", i, m)
		}
		if i+1 == warmup {
			fast.Store(0)
			slow.Store(0)
		}
	}
	if got := fast.Load(); got < window*4/5 {
		t.Fatalf("fast server got %d of %d queries (slow got %d), want most", got, window, slow.Load())
	}
}

// Fix 1: a server cannot give an address for a CNAME target that lives behind
// a delegation cut; the target is resolved again from its own delegation and
// the forged address is neither returned nor cached.
func TestRecursionNoPoisonAcrossDelegationCut(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, exampleIP, childIP := l.reserve(), l.reserve(), l.reserve()

	forged := &dns.A{
		Hdr: dns.RR_Header{Name: "www.child.example.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300},
		A:   net.ParseIP("10.66.0.1"),
	}
	exampleZone := newZone("example.")
	exampleZone.cname("a.example.", "www.child.example.", 300)
	exampleZone.inject = []dns.RR{forged}
	exampleZone.delegate("child.example.", 300, nsGlue{"ns.child.example.", childIP})

	childZone := newZone("child.example.")
	childZone.a("www.child.example.", "192.0.2.41", 300)

	root := newZone(".")
	root.delegate("example.", 300, nsGlue{"ns.example.", exampleIP})

	l.serveAt(childIP, childZone)
	l.serveAt(exampleIP, exampleZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "a.example.", dns.TypeA)
	if !hasA(m, "www.child.example.", "192.0.2.41") || hasA(m, "www.child.example.", "10.66.0.1") {
		t.Fatalf("poison across delegation cut: %v", m)
	}
	if m := resolve(t, r, "www.child.example.", dns.TypeA); !hasA(m, "www.child.example.", "192.0.2.41") || hasA(m, "www.child.example.", "10.66.0.1") {
		t.Fatalf("forged address was cached: %v", m)
	}
	if m := resolve(t, r, "a.example.", dns.TypeA); !hasA(m, "www.child.example.", "192.0.2.41") || hasA(m, "www.child.example.", "10.66.0.1") {
		t.Fatalf("poison in cached answer: %v", m)
	}
}

// Fix 2: a validated CNAME chain stays in the client's NXDOMAIN/NODATA answer,
// with the target zone's SOA and rcode.
func TestRecursionNegativeKeepsCNAME(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP := l.reserve(), l.reserve()

	testZone := newZone("test.")
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if len(q.Question) == 1 && strings.EqualFold(q.Question[0].Name, "alias.test.") && q.Question[0].Qtype == dns.TypeA {
			m := new(dns.Msg)
			m.SetReply(q)
			m.Authoritative = true
			m.Rcode = dns.RcodeNameError
			m.Answer = []dns.RR{&dns.CNAME{
				Hdr:    dns.RR_Header{Name: "alias.test.", Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 300},
				Target: "missing.test.",
			}}
			m.Ns = []dns.RR{testZone.soa(60)}
			w.WriteMsg(m)
			return
		}
		testZone.ServeDNS(w, q)
	})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, handler)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "alias.test.", dns.TypeA)
	if m.Rcode != dns.RcodeNameError {
		t.Fatalf("rcode = %d, want NXDOMAIN: %v", m.Rcode, m)
	}
	if target := findCNAME(m.Answer, "alias.test."); !strings.EqualFold(target, "missing.test.") {
		t.Fatalf("CNAME chain lost in negative answer: target %q, answer %v", target, m.Answer)
	}
	if !hasSOA(m) || len(m.Ns) == 0 || !strings.EqualFold(m.Ns[0].Header().Name, "test.") {
		t.Fatalf("target zone SOA missing: %v", m.Ns)
	}
}

// Fix 3: a DNAME at an ancestor of the asked name is applied for the
// descendant, keeping the DNAME and the synthesised CNAME in the answer.
func TestRecursionDNAMEForDescendant(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, oldIP, newIP := l.reserve(), l.reserve(), l.reserve(), l.reserve()

	old := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		m.Authoritative = true
		name := strings.ToLower(q.Question[0].Name)
		if name == "www.old.test." && q.Question[0].Qtype == dns.TypeA {
			m.Answer = []dns.RR{&dns.DNAME{
				Hdr:    dns.RR_Header{Name: "old.test.", Rrtype: dns.TypeDNAME, Class: dns.ClassINET, Ttl: 300},
				Target: "new.test.",
			}}
			w.WriteMsg(m)
			return
		}
		m.Ns = []dns.RR{&dns.SOA{
			Hdr:     dns.RR_Header{Name: "old.test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60},
			Ns:      "ns.old.test.",
			Mbox:    "host.old.test.",
			Serial:  1,
			Refresh: 3600,
			Retry:   600,
			Expire:  86400,
			Minttl:  60,
		}}
		w.WriteMsg(m)
	})
	target := newZone("new.test.")
	target.a("www.new.test.", "192.0.2.13", 300)
	testZone := newZone("test.")
	testZone.delegate("old.test.", 300, nsGlue{"ns.old.test.", oldIP})
	testZone.delegate("new.test.", 300, nsGlue{"ns.new.test.", newIP})

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(oldIP, old)
	l.serveAt(newIP, target)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.old.test.", dns.TypeA)
	if countType(m, dns.TypeDNAME) != 1 || countType(m, dns.TypeCNAME) != 1 {
		t.Fatalf("DNAME/CNAME missing from answer: %v", m)
	}
	if got := findCNAME(m.Answer, "www.old.test."); !strings.EqualFold(got, "www.new.test.") {
		t.Fatalf("synthesised CNAME target = %q, want www.new.test.: %v", got, m.Answer)
	}
	if !hasA(m, "www.new.test.", "192.0.2.13") {
		t.Fatalf("DNAME target not resolved: %v", m)
	}
}

// Fix 4: asking for type CNAME stops at the CNAME record and does not chase
// its target.
func TestRecursionCNAMEQueryStopsAtCNAME(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP := l.reserve(), l.reserve()

	testZone := newZone("test.")
	testZone.cname("alias.test.", "missing.test.", 300)
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "alias.test.", dns.TypeCNAME)
	if m.Rcode != dns.RcodeSuccess {
		t.Fatalf("CNAME query rcode = %d, want NOERROR: %v", m.Rcode, m)
	}
	if got := findCNAME(m.Answer, "alias.test."); !strings.EqualFold(got, "missing.test.") {
		t.Fatalf("CNAME answer = %q: %v", got, m.Answer)
	}
	if countType(m, dns.TypeCNAME) != 1 || len(m.Answer) != 1 {
		t.Fatalf("CNAME query chased its target: %v", m.Answer)
	}
}

// Fix 5: a server that SERVFAILs the minimised intermediate name but answers
// the full name makes minimisation fall back to the full name on the same zone.
func TestRecursionQNameMinimisationSERVFAILFallback(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	var minimised, full atomic.Int32
	auth := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		name := strings.ToLower(q.Question[0].Name)
		if name == "sub.example.test." && q.Question[0].Qtype == dns.TypeA {
			minimised.Add(1)
			w.WriteMsg(response(q, dns.RcodeServerFailure))
			return
		}
		if name == "www.sub.example.test." && q.Question[0].Qtype == dns.TypeA {
			full.Add(1)
			m := new(dns.Msg)
			m.SetReply(q)
			m.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.56"),
			}}
			w.WriteMsg(m)
			return
		}
		w.WriteMsg(response(q, dns.RcodeNameError))
	})
	testZone := newZone("test.")
	testZone.delegate("example.test.", 300, nsGlue{"ns.example.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(authIP, auth)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	m := resolve(t, r, "www.sub.example.test.", dns.TypeA)
	if !hasA(m, "www.sub.example.test.", "192.0.2.56") {
		t.Fatalf("SERVFAIL on minimised name did not fall back to full name: %v", m)
	}
	if minimised.Load() == 0 || full.Load() == 0 {
		t.Fatalf("queries: minimised=%d full=%d, want both", minimised.Load(), full.Load())
	}
}

// Fix 6: a delegation lives no longer than the glue it was reached by, so a
// glue TTL of 5 s expires the cached address before 6 s.
func TestRecursionDelegationExpiryBoundedByGlue(t *testing.T) {
	setFastTimeouts(t)
	oldNow := delegationNow
	base := time.Unix(1_700_000_000, 0)
	now := base
	delegationNow = func() time.Time { return now }
	t.Cleanup(func() { delegationNow = oldNow })

	l := newLab(t)
	rootIP, testIP, oldIP, newIP := l.reserve(), l.reserve(), l.reserve(), l.reserve()

	testZone := newZone("test.")
	testZone.children["child.test."] = []dns.RR{&dns.NS{
		Hdr: dns.RR_Header{Name: "child.test.", Rrtype: dns.TypeNS, Class: dns.ClassINET, Ttl: 300},
		Ns:  "ns.child.test.",
	}}
	testZone.glue["child.test."] = []dns.RR{&dns.A{
		Hdr: dns.RR_Header{Name: "ns.child.test.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 5},
		A:   net.ParseIP(oldIP),
	}}

	oldZone := newZone("child.test.")
	oldZone.a("a.child.test.", "192.0.2.10", 300)
	oldZone.a("b.child.test.", "192.0.2.10", 300)
	movedZone := newZone("child.test.")
	movedZone.a("a.child.test.", "192.0.2.20", 300)
	movedZone.a("b.child.test.", "192.0.2.20", 300)

	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(oldIP, oldZone)
	l.serveAt(newIP, movedZone)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "a.child.test.", dns.TypeA); !hasA(m, "a.child.test.", "192.0.2.10") {
		t.Fatalf("first query: %v", m)
	}
	testZone.glue["child.test."] = []dns.RR{&dns.A{
		Hdr: dns.RR_Header{Name: "ns.child.test.", Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 5},
		A:   net.ParseIP(newIP),
	}}
	now = base.Add(6 * time.Second)
	if m := resolve(t, r, "b.child.test.", dns.TypeA); !hasA(m, "b.child.test.", "192.0.2.20") || hasA(m, "b.child.test.", "192.0.2.10") {
		t.Fatalf("stale glue used after its TTL: %v", m)
	}
}

// Fix 7: a forged UDP reply with the wrong question case followed by a failed
// TCP retry does not put the server in the no-0x20 set.
func TestRecursion0x20RememberedOnlyAfterTCPConfirm(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, authIP := l.reserve(), l.reserve(), l.reserve()

	auth := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			m := new(dns.Msg)
			m.SetReply(q)
			name := q.Question[0].Name
			if lower := strings.ToLower(name); lower != name {
				m.Question[0].Name = lower
			} else {
				m.Question[0].Name = strings.ToUpper(name)
			}
			m.Answer = []dns.RR{&dns.A{
				Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A:   net.ParseIP("192.0.2.88"),
			}}
			w.WriteMsg(m)
			return
		}
		w.Close() // the TCP retry fails
	})
	testZone := newZone("test.")
	testZone.delegate("case.test.", 300, nsGlue{"ns.case.test.", authIP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})

	l.serveAt(authIP, auth)
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	_ = resolve(t, r, "www.case.test.", dns.TypeA)
	if !r.rec.caseOK(netip.MustParseAddr(authIP)) {
		t.Fatal("server was put in noCase after a failed TCP retry")
	}
}

// Every server of a zone timed out once; ask() probes them anyway when all are
// down, so the next query within 30 s succeeds once a server is back.
func TestRecursionAllDownProbe(t *testing.T) {
	setFastTimeouts(t)
	l := newLab(t)
	rootIP, testIP, ns1IP, ns2IP := l.reserve(), l.reserve(), l.reserve(), l.reserve()

	var alive atomic.Bool
	auth := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if !alive.Load() {
			return // drop: the server times out
		}
		m := new(dns.Msg)
		m.SetReply(q)
		m.Answer = []dns.RR{&dns.A{
			Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
			A:   net.ParseIP("192.0.2.61"),
		}}
		w.WriteMsg(m)
	})
	l.serveAt(ns1IP, auth)
	l.serveAt(ns2IP, auth)
	testZone := newZone("test.")
	testZone.delegate("down.test.", 300,
		nsGlue{"ns1.down.test.", ns1IP},
		nsGlue{"ns2.down.test.", ns2IP})
	root := newZone(".")
	root.delegate("test.", 300, nsGlue{"ns.test.", testIP})
	l.serveAt(testIP, testZone)
	rootAddr := l.serveAt(rootIP, root)
	r := New(l.options(rootAddr))

	if m := resolve(t, r, "www.down.test.", dns.TypeA); m.Rcode != dns.RcodeServerFailure {
		t.Fatalf("all servers dead: %v", m)
	}
	alive.Store(true)
	if m := resolve(t, r, "www.down.test.", dns.TypeA); !hasA(m, "www.down.test.", "192.0.2.61") {
		t.Fatalf("probe of an all-down zone: %v", m)
	}
}
