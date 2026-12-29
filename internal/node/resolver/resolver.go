package resolver

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/sysstat"
)

const (
	sessionQueries = 32
	sessionAnswers = 16
	pipeQueries    = 16
	pipeIdle       = 30 * time.Second
	pipeQueryBytes = 4096 // the core answers nothing longer; a client that sends such a frame is cut off
)

var resolvConf = "/etc/resolv.conf"

// The public servers asked where recursion fails: Quad9, then Cloudflare. DoH first. Where it is cut, the same two in the
// clear, over TCP first.
var (
	public4 = []string{"https://9.9.9.9/dns-query", "https://1.1.1.1/dns-query", "9.9.9.9", "1.1.1.1"}
	public6 = []string{"https://[2620:fe::fe]/dns-query", "https://[2606:4700:4700::1111]/dns-query", "2620:fe::fe", "2606:4700:4700::1111"}
)

// routed says whether the server has a route to addr. It sends nothing: a UDP socket only picks its route. Tests replace it.
var routed = func(addr string) bool {
	c, err := net.Dial("udp", net.JoinHostPort(addr, "53"))
	if err != nil {
		return false
	}
	c.Close()
	return true
}

var magic, magicBlock = netip.MustParseAddr(dnsdefaults.NodeResolver), netip.MustParseAddr(dnsdefaults.NodeResolverBlock)

type Resolver struct {
	lmu        sync.Mutex
	ls         map[netip.Prefix]*listener
	servers    func() []string
	on         func() bool                                             // the owner's switch; asked for every session and query, nil = off
	standby    func() bool                                             // the node is marked, a subscription may carry the resolver's address: switched off, it still forwards; nil = no
	dial       func(context.Context, string, string) (net.Conn, error) // the network of the core; nil = the real one, tests replace it
	cacheBytes int
	idle       time.Duration // pipeIdle; tests shorten it
	log        *slog.Logger
	seq        atomic.Uint64
	mu         sync.Mutex
	key        string
	v4, v6     bool // the server had a route to the public servers over it
	r          *core.Resolver
	counted    time.Time // when the counters of r were last logged
	// What Take returns next, how much of r's own counters is in it, and whether r is a standby core (health.go).
	pending, folded core.Counters
	standbyCore     bool
	block           atomic.Pointer[core.Blocklist]
}

// New makes the resolver of a node. While on and standby both say false, Wrap hands everything to the egress it wraps and
// the sockets of Listen answer nothing. On standby alone it only forwards: to servers, or to the fallback ones without
// recursion, and it blocks nothing.
func New(servers func() []string, on, standby func() bool, log *slog.Logger) *Resolver {
	if servers == nil {
		servers = func() []string { return nil }
	}
	if log == nil {
		log = slog.Default()
	}
	b, _ := os.ReadFile("/proc/meminfo")
	return &Resolver{servers: servers, on: on, standby: standby, log: log, idle: pipeIdle, cacheBytes: cacheSize(sysstat.ParseMeminfo(string(b)).Total)}
}
func cacheSize(n uint64) int {
	n /= 32
	if n < 8<<20 {
		n = 8 << 20
	}
	if n > 64<<20 {
		n = 64 << 20
	}
	return int(n)
}

// HostResolvers are the addresses of the server's own resolver, from resolv.conf; nil when it names none.
func HostResolvers() []string {
	c, err := dns.ClientConfigFromFile(resolvConf)
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range c.Servers {
		a, err := netip.ParseAddr(s)
		if err == nil && a.Zone() == "" {
			out = append(out, s)
		}
	}
	return out
}

// fallback is the public servers this node can reach. One list and not both: the servers share the time of a query, so four
// that cannot answer would halve the time of the others. IPv4 is kept once it was there. Until then every query looks again:
// a node may start before its network, and IPv6 may come up first.
func (h *Resolver) fallback() []string {
	if !h.v4 {
		h.v4 = routed("9.9.9.9")
		h.v6 = h.v6 || !h.v4 && routed("2620:fe::fe")
	}
	if h.v6 && !h.v4 {
		return public6
	}
	return public4
}

func options(servers, public, host []string, size int) core.Options {
	o := core.Options{CacheBytes: size}
	if len(servers) > 0 {
		o.Upstreams = append([]string(nil), servers...)
	} else {
		// The DNS of the host is the last: its provider may forge answers about blocked sites.
		o.Fallback = slices.Concat(public, host)
	}
	return o
}
func (h *Resolver) current() *core.Resolver { return h.coreFor(h.enabled()) }

// coreFor is the core for the switch as the caller has read it, so that one read decides both the core and what a query
// may block.
func (h *Resolver) coreFor(on bool) *core.Resolver {
	h.mu.Lock()
	defer h.mu.Unlock()
	servers := h.servers()
	// Not just "off": a query that passed serves() before a switch-off must not build a standby core on an unmarked node.
	standby := !on && h.standby != nil && h.standby()
	key := strings.Join(servers, " ")
	var public []string
	if len(servers) == 0 {
		public = h.fallback()
		key = "recursion " + public[0] // the owner's list may be that one server
	}
	if standby {
		key = "standby " + key
	}
	// A query that already runs keeps the core it began with.
	if h.r == nil || h.key != key {
		mode := "forward"
		var host []string
		if len(servers) == 0 {
			mode = "recursion" // ponytail: host resolv.conf changes take effect at the next rebuild.
			host = HostResolvers()
		}
		if standby {
			mode = "standby"
		}
		o := options(servers, public, host, h.cacheBytes)
		o.NoRecursion, o.Dial = standby, h.dial
		h.fold() // what the core before this one did
		h.folded, h.standbyCore = core.Counters{}, standby
		h.r = core.New(o)
		h.key = key
		h.counted = time.Now()
		h.log.Info("resolver", "mode", mode, "servers", len(servers))
	}
	// Queries drive it, so an idle or switched off resolver logs nothing. Counts only: no name and no client.
	if time.Since(h.counted) >= time.Hour && h.r.Stats().Queries > 0 { // the self check alone counts no query
		h.counted = time.Now()
		c := h.r.Stats()
		h.log.Info("resolver counters since it was built", "queries", c.Queries, "hits", c.Hits, "stale", c.StaleServed,
			"nxdomain", c.NXDOMAIN, "servfail", c.SERVFAIL, "refused", c.Refused, "blocked", c.Blocked, "busy", c.Busy, "recursions", c.Recursions, "fallbacks", c.Fallbacks, "forged", c.Forged,
			"upstream_errors", c.UpstreamErrors, "breaker_trips", c.BreakerTrips, "panics", c.Panics)
	}
	return h.r
}
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range info.Deps {
		if d.Path == "github.com/mistgate/mistgate-dns" {
			if d.Replace != nil && d.Replace.Version != "" {
				return d.Replace.Version
			}
			return d.Version
		}
	}
	return ""
}
func (h *Resolver) client() string { return strconv.FormatUint(h.seq.Add(1), 36) }
func (h *Resolver) enabled() bool  { return h.on != nil && h.on() }

// serves says whether the resolver's addresses are answered here: it is switched on, or on standby.
func (h *Resolver) serves() bool { return h.enabled() || h.standby != nil && h.standby() }

// SetBlocklist replaces the list of the names that are blocked for those who ask at the blocking address. nil blocks nothing.
func (h *Resolver) SetBlocklist(l *core.Blocklist) { h.block.Store(l) }

// ask answers one query. Until there is a list, the blocking address answers like the other one: ads are better than no
// internet. On standby it answers like the other one as well.
func (h *Resolver) ask(ctx context.Context, q []byte, client string, tcp, block bool) []byte {
	on := h.enabled()
	var l *core.Blocklist
	if block && on {
		l = h.block.Load()
	}
	return h.coreFor(on).ExchangeBlocking(ctx, q, client, tcp, l)
}

// Names looks host up for a connection whose app sent the name and not an address (egress.NameLookup). It counts in the same
// limits as the person's own DNS queries, and blocks nothing. A standby resolver is not asked.
func (h *Resolver) Names(host, user string) (ips []netip.Addr, known, on bool) {
	if !h.enabled() {
		return nil, false, false
	}
	client := "u:" + user // as in ForUser
	if user == "" {
		client = h.client()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second) // the core's turn of 1 s and answer of 5 s
	defer cancel()
	var answers [2]dns.Msg
	var wg sync.WaitGroup
	for i, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
		answers[i].Rcode = dns.RcodeServerFailure
		wg.Go(func() {
			q := new(dns.Msg)
			q.SetQuestion(dns.Fqdn(host), typ)
			wire, err := q.Pack()
			if err != nil {
				return
			}
			var m dns.Msg
			if m.Unpack(h.ask(ctx, wire, client, true, false)) == nil {
				answers[i] = m
			}
		})
	}
	wg.Wait()
	for _, m := range answers {
		for _, rr := range m.Answer {
			var ip net.IP
			switch a := rr.(type) {
			case *dns.A:
				ip = a.A
			case *dns.AAAA:
				ip = a.AAAA
			}
			if a, ok := netip.AddrFromSlice(ip); ok {
				ips = append(ips, a.Unmap())
			}
		}
	}
	a, b := answers[0].Rcode, answers[1].Rcode
	// IPv6 addresses alone are not enough when the question about IPv4 failed: the exit may have no IPv6.
	known = a == dns.RcodeNameError || b == dns.RcodeNameError || a == dns.RcodeSuccess && (b == dns.RcodeSuccess || len(ips) > 0)
	return ips, known, true
}

// isMagic reports whether addr is one of the resolver's own, and whether it is the blocking one.
func isMagic(addr string) (ours, block bool) {
	if !strings.HasSuffix(addr, ":53") {
		return false, false
	}
	a, err := netip.ParseAddrPort(addr)
	if err != nil {
		return false, false
	}
	block = a.Addr().Unmap() == magicBlock
	return block || a.Addr().Unmap() == magic, block
}

type egressWrap struct {
	e    engine.Egress
	h    *Resolver
	user string // "" = unknown: each session counts on its own
}

func (h *Resolver) Wrap(e engine.Egress) engine.Egress { return &egressWrap{e: e, h: h} }

// ForUser makes all sessions of one person share the resolver's limits (see engine.ForUser).
func (w *egressWrap) ForUser(id string) engine.Egress {
	if !w.h.serves() {
		return engine.ForUser(w.e, id) // nothing of ours, but it may be switched on during the session, and names count per person
	}
	return &egressWrap{engine.ForUser(w.e, id), w.h, "u:" + id}
}

// client is the name a new session has in the resolver's limits.
func (w *egressWrap) client() string {
	if w.user != "" {
		return w.user
	}
	return w.h.client()
}
func (w *egressWrap) CheckUDP(addr string) error {
	if ours, _ := isMagic(addr); ours && w.h.serves() {
		return nil
	}
	return w.e.CheckUDP(addr)
}
func (w *egressWrap) TCP(addr string) (net.Conn, error) {
	ours, block := isMagic(addr)
	if !ours || !w.h.serves() {
		return w.e.TCP(addr)
	}
	a, b := net.Pipe()
	go w.h.servePipe(b, w.client(), block)
	return a, nil
}
func (w *egressWrap) UDP(addr string) (engine.EgressUDP, error) {
	if !w.h.serves() {
		return w.e.UDP(addr)
	}
	ctx, cancel := context.WithCancel(context.Background())
	u := &udpConn{h: w.h, eg: w.e, client: w.client(), ctx: ctx, cancel: cancel, answers: make(chan answer, sessionAnswers), slots: make(chan struct{}, sessionQueries), pkts: make(chan packet)}
	if ours, _ := isMagic(addr); ours {
		u.magic = true
	} else {
		c, err := w.e.UDP(addr)
		if err != nil {
			cancel()
			return nil, err
		}
		u.inner.Store(&innerConn{c})
	}
	return u, nil
}
func (h *Resolver) servePipe(c net.Conn, client string, block bool) {
	ctx, cancel := context.WithCancel(context.Background())
	slots := make(chan struct{}, pipeQueries)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for {
		c.SetReadDeadline(time.Now().Add(h.idle))
		var hdr [2]byte
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			break
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n > pipeQueryBytes {
			break
		}
		q := make([]byte, n)
		if _, err := io.ReadFull(c, q); err != nil {
			break
		}
		if !h.serves() {
			break // switched off meanwhile
		}
		slots <- struct{}{} // a slot frees within the core's 6 s (a turn and the answer), so this wait is bounded
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			ans := h.ask(ctx, q, client, true, block)
			if len(ans) == 0 || len(ans) > 65535 {
				return
			}
			frame := make([]byte, 2+len(ans))
			binary.BigEndian.PutUint16(frame, uint16(len(ans)))
			copy(frame[2:], ans)
			mu.Lock()
			defer mu.Unlock()
			_ = c.SetWriteDeadline(time.Now().Add(h.idle))
			if _, err := c.Write(frame); err != nil {
				c.Close() // a frame cut short leaves the stream unreadable, and the other answers would each wait as long
			}
		}()
	}
	cancel()
	c.Close()
	wg.Wait()
}

type answer struct {
	b    []byte
	from string
}
type packet struct {
	b    []byte
	from string
	err  error
}
type innerConn struct{ engine.EgressUDP }
type udpConn struct {
	h             *Resolver
	eg            engine.Egress
	client        string
	ctx           context.Context
	cancel        context.CancelFunc
	answers       chan answer
	slots         chan struct{}
	pkts          chan packet
	inner         atomic.Pointer[innerConn]
	pumping       atomic.Bool
	mu            sync.Mutex
	closed, magic bool
}

func (u *udpConn) pumpLocked(c engine.EgressUDP) {
	if !u.pumping.Swap(true) {
		go u.pump(c)
	}
}
func (u *udpConn) pump(c engine.EgressUDP) {
	buf := make([]byte, 65536)
	for {
		n, from, err := c.ReadFrom(buf)
		p := packet{append([]byte(nil), buf[:n]...), from, err}
		select {
		case u.pkts <- p:
		case <-u.ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}
func (u *udpConn) open(addr string) (engine.EgressUDP, error) {
	if c := u.inner.Load(); c != nil {
		return c.EgressUDP, nil
	}
	c, err := u.eg.UDP(addr)
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		c.Close()
		return nil, net.ErrClosed
	}
	if old := u.inner.Load(); old != nil {
		c.Close()
		return old.EgressUDP, nil
	}
	if u.magic {
		u.pumpLocked(c)
	}
	u.inner.Store(&innerConn{c})
	return c, nil
}
func (u *udpConn) WriteTo(b []byte, addr string) (int, error) {
	if u.ctx.Err() != nil {
		return 0, net.ErrClosed
	}
	ours, block := isMagic(addr) // for each query: one session may ask at both addresses
	if !ours || !u.h.serves() {
		c, err := u.open(addr)
		if err != nil {
			return 0, err
		}
		return c.WriteTo(b, addr)
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return 0, net.ErrClosed
	}
	// A session that began with a real address keeps reading its socket directly: a pump started now would race that
	// reader for the same socket and could strand a packet. Its resolver answers wait for the next read instead.
	u.magic = true
	select {
	case u.slots <- struct{}{}:
	default:
		// Drop it as a full network queue would: an error here could make the engine close the whole session.
		u.mu.Unlock()
		return len(b), nil
	}
	u.mu.Unlock()
	q := append([]byte(nil), b...)
	go func() {
		defer func() { <-u.slots }()
		a := u.h.ask(u.ctx, q, u.client, false, block)
		if len(a) > 0 {
			select {
			case u.answers <- answer{a, addr}:
			default:
			}
		}
	}()
	return len(b), nil
}
func (u *udpConn) ReadFrom(b []byte) (int, string, error) {
	if u.ctx.Err() != nil {
		return 0, "", net.ErrClosed
	}
	if c := u.inner.Load(); c != nil && !u.pumping.Load() {
		select {
		case a := <-u.answers:
			return copy(b, a.b), a.from, nil
		default:
		}
		// ponytail: a read already blocked here holds a resolver answer until a socket packet arrives; mixing DNS on
		// the resolver's addresses into a session that began elsewhere is rare. A per-session pump would fix it at 64 KiB a session.
		return c.ReadFrom(b)
	}
	select {
	case a := <-u.answers:
		return copy(b, a.b), a.from, nil
	case p := <-u.pkts:
		return copy(b, p.b), p.from, p.err
	case <-u.ctx.Done():
		return 0, "", net.ErrClosed
	}
}
func (u *udpConn) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	u.closed = true
	u.cancel()
	if c := u.inner.Load(); c != nil {
		return c.Close()
	}
	return nil
}
