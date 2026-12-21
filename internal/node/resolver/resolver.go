package resolver

import (
	"bytes"
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
)

type Options struct {
	Upstreams  []string
	Fallback   []string
	Roots      []netip.AddrPort
	IPv6       bool
	CacheBytes int
	Dial       func(context.Context, string, string) (net.Conn, error)
	RootCAs    *x509.CertPool

	labPort func(netip.Addr) uint16 // test-only: port for a loopback lab address
}

type Counters struct {
	Queries, Hits, StaleServed, NXDOMAIN, SERVFAIL, Refused, UpstreamErrors, Panics, Recursions, Fallbacks, BreakerTrips uint64
}
type counters struct {
	queries, hits, stale, nxdomain, servfail, refused, upstreamErrors, panics, recursions, fallbacks atomic.Uint64
}
type entry struct {
	key             [32]byte
	wire            []byte
	stored, expires time.Time
	ttl             time.Duration
	prefetching     bool
}
type shard struct {
	sync.Mutex
	items       map[[32]byte]*list.Element
	lru         list.List
	size, limit int
}
type bucket struct {
	tokens float64
	at     time.Time
}
type flight struct {
	done chan struct{}
	wire []byte
	err  error
}
type Resolver struct {
	opts      Options
	shards    [16]shard
	buckets   map[[32]byte]bucket
	bucketMu  sync.Mutex
	lastSweep time.Time
	flights   map[[32]byte]*flight
	flightMu  sync.Mutex
	slots     chan struct{}
	dohs      map[string]*http.Client // one per DoH upstream, so HTTP/2 connections are reused
	stats     counters
	rec       *recursor
}

func New(opts Options) *Resolver {
	opts.Upstreams = append([]string(nil), opts.Upstreams...)
	opts.Fallback = append([]string(nil), opts.Fallback...)
	opts.Roots = append([]netip.AddrPort(nil), opts.Roots...)
	if opts.Dial == nil {
		opts.Dial = (&net.Dialer{}).DialContext
	}
	r := &Resolver{opts: opts, buckets: make(map[[32]byte]bucket), flights: make(map[[32]byte]*flight), slots: make(chan struct{}, 512)}
	r.rec = newRecursor(&r.opts)
	if opts.CacheBytes < 0 {
		opts.CacheBytes = 0
	}
	r.dohs = make(map[string]*http.Client)
	for _, up := range opts.Upstreams {
		if u, err := url.Parse(up); err == nil && u.Scheme == "https" {
			r.dohs[up] = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{Proxy: nil, DialContext: opts.Dial, ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 4,
				TLSClientConfig: &tls.Config{ServerName: u.Hostname(), RootCAs: opts.RootCAs, MinVersion: tls.VersionTLS12}}}
		}
	}
	for i := range r.shards {
		r.shards[i].items = make(map[[32]byte]*list.Element)
		r.shards[i].limit = opts.CacheBytes / len(r.shards)
		if i < opts.CacheBytes%len(r.shards) {
			r.shards[i].limit++
		}
	}
	return r
}
func (r *Resolver) Stats() Counters {
	s := &r.stats
	return Counters{s.queries.Load(), s.hits.Load(), s.stale.Load(), s.nxdomain.Load(), s.servfail.Load(), s.refused.Load(), s.upstreamErrors.Load(), s.panics.Load(), s.recursions.Load(), s.fallbacks.Load(), r.rec.breaker.count()}
}

// allow applies the per-client token bucket. The agent's own lookups (client "") are not limited.
func (r *Resolver) allow(client string) bool {
	if client == "" {
		return true
	}
	key := sha256.Sum256([]byte(client))
	now := time.Now()
	r.bucketMu.Lock()
	defer r.bucketMu.Unlock()
	b, ok := r.buckets[key]
	if !ok {
		if len(r.buckets) >= maxBuckets {
			if now.Sub(r.lastSweep) >= time.Second {
				r.lastSweep = now
				for k, v := range r.buckets {
					if now.Sub(v.at) > 4*time.Second {
						delete(r.buckets, k)
					}
				}
			}
			if len(r.buckets) >= maxBuckets {
				return true // fail open: tunnel clients are authenticated; refusing every new one is worse
			}
		}
		b = bucket{200, now}
	}
	b.tokens += now.Sub(b.at).Seconds() * 50
	if b.tokens > 200 {
		b.tokens = 200
	}
	b.at = now
	allowed := b.tokens >= 1
	if allowed {
		b.tokens--
	}
	r.buckets[key] = b
	return allowed
}

const maxBuckets = 16384

// staleAfter is how long a client waits for a fresh answer before a stale one is served (RFC 8767 suggests 1.8 s).
var staleAfter = 1800 * time.Millisecond

func response(q *dns.Msg, code int) *dns.Msg {
	m := new(dns.Msg)
	if q != nil {
		m.SetRcode(q, code)
	} else {
		m.Response = true
		m.Rcode = code
	}
	m.RecursionAvailable = true
	return m
}
func pack(m *dns.Msg) []byte {
	b, err := m.Pack()
	if err != nil {
		b, _ = response(nil, dns.RcodeServerFailure).Pack()
	}
	return b
}
func (r *Resolver) Exchange(ctx context.Context, query []byte, client string) []byte {
	return r.exchange(ctx, query, client, false)
}
func (r *Resolver) ExchangeTCP(ctx context.Context, query []byte, client string) []byte {
	return r.exchange(ctx, query, client, true)
}
func (r *Resolver) exchange(ctx context.Context, wire []byte, client string, tcp bool) (out []byte) {
	r.stats.queries.Add(1)
	var q dns.Msg
	edns, do := false, false
	defer func() {
		if recover() != nil {
			r.stats.panics.Add(1)
			r.stats.servfail.Add(1)
			m := response(&q, dns.RcodeServerFailure)
			if edns {
				m.SetEdns0(1232, do)
			}
			out = pack(m)
		}
	}()
	allowed := r.allow(client)
	if err := q.Unpack(wire); err != nil || q.Response || len(q.Question) != 1 {
		return pack(response(&q, dns.RcodeFormatError))
	}
	size := 512
	if o := q.IsEdns0(); o != nil {
		edns, do = true, o.Do()
		size = int(o.UDPSize())
		if size < 512 {
			size = 512
		}
		if size > 1232 {
			size = 1232
		}
		opts := o.Option[:0]
		for _, v := range o.Option {
			if v.Option() != dns.EDNS0SUBNET {
				opts = append(opts, v)
			}
		}
		o.Option = opts
	}
	var ans *dns.Msg
	if !allowed {
		r.stats.refused.Add(1)
		ans = response(&q, dns.RcodeRefused)
	} else if q.Opcode != dns.OpcodeQuery {
		ans = response(&q, dns.RcodeNotImplemented)
	} else if q.Question[0].Qtype == dns.TypeANY {
		ans = response(&q, dns.RcodeSuccess)
		ans.Answer = []dns.RR{&dns.HINFO{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeHINFO, Class: q.Question[0].Qclass, Ttl: 0}, Cpu: "RFC8482"}}
	} else {
		key := cacheKey(&q)
		cached, state := r.get(key)
		if state == 1 {
			r.stats.hits.Add(1)
			ans = cached
			if r.prefetchDue(key) {
				go r.prefetch(key, q.Copy())
			}
		} else {
			b, err := r.resolveWait(ctx, key, q.Copy(), state == 2)
			if err != nil {
				if state == 2 {
					ans = cached
					setTTL(ans, 30)
					r.stats.stale.Add(1)
				} else {
					ans = response(&q, dns.RcodeServerFailure)
				}
			} else {
				ans = new(dns.Msg)
				if ans.Unpack(b) != nil {
					ans = response(&q, dns.RcodeServerFailure)
				}
			}
		}
	}
	ans.Id = q.Id
	ans.Question = append([]dns.Question(nil), q.Question...)
	ans.Authoritative = false
	ans.RecursionAvailable = true
	ans.AuthenticatedData = ans.AuthenticatedData && (do || q.AuthenticatedData)
	ans.RecursionDesired = q.RecursionDesired
	ans.CheckingDisabled = q.CheckingDisabled
	// The client gets our own OPT, never the upstream's (its size, cookies, NSID).
	extra := ans.Extra[:0]
	for _, rr := range ans.Extra {
		if rr.Header().Rrtype != dns.TypeOPT {
			extra = append(extra, rr)
		}
	}
	ans.Extra = extra
	if edns {
		ans.SetEdns0(1232, do)
	}
	if ans.Rcode == dns.RcodeNameError {
		r.stats.nxdomain.Add(1)
	}
	if ans.Rcode == dns.RcodeServerFailure {
		r.stats.servfail.Add(1)
	}
	if !tcp {
		ans.Truncate(size)
	}
	return pack(ans)
}
func cacheKey(q *dns.Msg) [32]byte {
	d := q.Question[0]
	do := false
	if o := q.IsEdns0(); o != nil {
		do = o.Do()
	}
	return sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%t|%t", strings.ToLower(d.Name), d.Qtype, d.Qclass, do, q.CheckingDisabled)))
}
func (r *Resolver) get(k [32]byte) (*dns.Msg, int) {
	s := &r.shards[int(k[0])%len(r.shards)]
	s.Lock()
	defer s.Unlock()
	e := s.items[k]
	if e == nil {
		return nil, 0
	}
	v := e.Value.(*entry)
	now := time.Now()
	if now.After(v.expires.Add(24 * time.Hour)) {
		s.lru.Remove(e)
		delete(s.items, k)
		s.size -= len(v.wire)
		return nil, 0
	}
	m := new(dns.Msg)
	if m.Unpack(v.wire) != nil {
		return nil, 0
	}
	s.lru.MoveToFront(e)
	if !now.Before(v.expires) {
		return m, 2
	}
	age := uint32(now.Sub(v.stored) / time.Second)
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			if rr.Header().Rrtype != dns.TypeOPT {
				if rr.Header().Ttl > age {
					rr.Header().Ttl -= age
				} else {
					rr.Header().Ttl = 0
				}
			}
		}
	}
	return m, 1
}
func (r *Resolver) prefetchDue(k [32]byte) bool {
	s := &r.shards[int(k[0])%len(r.shards)]
	s.Lock()
	defer s.Unlock()
	e := s.items[k]
	if e == nil {
		return false
	}
	v := e.Value.(*entry)
	window := max(v.ttl/10, time.Second)
	if v.prefetching || time.Until(v.expires) > window {
		return false
	}
	v.prefetching = true
	return true
}
func (r *Resolver) prefetch(k [32]byte, q *dns.Msg) {
	defer func() {
		if recover() != nil {
			r.stats.panics.Add(1)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.resolve(ctx, k, q, true)
}
func setTTL(m *dns.Msg, ttl uint32) {
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			if rr.Header().Rrtype != dns.TypeOPT {
				rr.Header().Ttl = ttl
			}
		}
	}
}
func (r *Resolver) put(k [32]byte, m *dns.Msg) {
	if m.Truncated || (m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError) {
		return
	}
	ttl := uint32(86400)
	found := false
	for _, rr := range m.Answer {
		if rr.Header().Ttl < ttl {
			ttl = rr.Header().Ttl
		}
		found = true
	}
	{
		for _, rr := range m.Ns {
			if soa, ok := rr.(*dns.SOA); ok {
				t := soa.Minttl
				if soa.Hdr.Ttl < t {
					t = soa.Hdr.Ttl
				}
				if t < ttl {
					ttl = t
				}
				found = true
			}
		}
	}
	hasAnswer := false
	if len(m.Question) == 1 {
		for _, rr := range m.Answer {
			if rr.Header().Rrtype == m.Question[0].Qtype {
				hasAnswer = true
				break
			}
		}
	}
	if (m.Rcode == dns.RcodeNameError || !hasAnswer) && !hasSOA(m) {
		return
	}
	if !found || ttl == 0 {
		return
	}
	m = m.Copy()
	m.Extra = nil
	for _, section := range [][]dns.RR{m.Answer, m.Ns} {
		for _, rr := range section {
			if rr.Header().Ttl > ttl {
				rr.Header().Ttl = ttl
			}
		}
	}
	b, err := m.Pack()
	if err != nil {
		return
	}
	s := &r.shards[int(k[0])%len(r.shards)]
	s.Lock()
	defer s.Unlock()
	if len(b) > s.limit {
		return
	}
	if e := s.items[k]; e != nil {
		s.size -= len(e.Value.(*entry).wire)
		s.lru.Remove(e)
		delete(s.items, k)
	}
	now := time.Now()
	v := &entry{key: k, wire: b, stored: now, expires: now.Add(time.Duration(ttl) * time.Second), ttl: time.Duration(ttl) * time.Second}
	s.items[k] = s.lru.PushFront(v)
	s.size += len(b)
	for s.size > s.limit {
		e := s.lru.Back()
		v := e.Value.(*entry)
		delete(s.items, v.key)
		s.size -= len(v.wire)
		s.lru.Remove(e)
	}
}

// resolveWait waits for resolve; with a stale answer at hand it gives up after staleAfter and lets resolve finish
// in the background, so the next client gets the fresh answer.
func (r *Resolver) resolveWait(ctx context.Context, k [32]byte, q *dns.Msg, haveStale bool) ([]byte, error) {
	if !haveStale {
		return r.resolve(ctx, k, q, false)
	}
	type result struct {
		b   []byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		b, err := r.resolve(context.WithoutCancel(ctx), k, q, false)
		ch <- result{b, err}
	}()
	t := time.NewTimer(staleAfter)
	defer t.Stop()
	select {
	case res := <-ch:
		return res.b, res.err
	case <-t.C:
		return nil, errors.New("upstream slow")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *Resolver) resolve(ctx context.Context, k [32]byte, q *dns.Msg, prefetch bool) (out []byte, resultErr error) {
	r.flightMu.Lock()
	if f := r.flights[k]; f != nil {
		r.flightMu.Unlock()
		select {
		case <-f.done:
			return f.wire, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	r.flights[k] = f
	r.flightMu.Unlock()
	defer func() {
		if p := recover(); p != nil {
			f.err = errors.New("resolver panic")
			resultErr = f.err
			r.stats.panics.Add(1)
		}
		r.flightMu.Lock()
		delete(r.flights, k)
		close(f.done)
		r.flightMu.Unlock()
	}()
	if !prefetch {
		if cached, state := r.get(k); state == 1 {
			f.wire = pack(cached)
			return f.wire, nil
		}
	}
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	default:
		f.err = errors.New("resolver busy")
		return nil, f.err
	}
	// The leader works for every waiter, so one client going away must not cancel it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var m *dns.Msg
	if len(r.opts.Upstreams) > 0 {
		m, f.err = r.forwardAll(ctx, q)
	} else {
		m, f.err = r.recursive(ctx, q)
	}
	if f.err != nil {
		return nil, f.err
	}
	r.put(k, m)
	f.wire = pack(m)
	return f.wire, nil
}

// forwardAll sends the query to the configured upstreams in order.
func (r *Resolver) forwardAll(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	for _, up := range r.opts.Upstreams {
		m, err := r.forward(ctx, up, q)
		if err == nil && m.Rcode != dns.RcodeServerFailure && m.Rcode != dns.RcodeRefused {
			return m, nil
		}
		r.stats.upstreamErrors.Add(1)
	}
	return nil, errors.New("upstreams unavailable")
}

// recursive answers from the root, and on failure hands the same query to the
// fallback forwarders. While the circuit breaker is open it skips recursion
// entirely and goes straight to the fallback.
func (r *Resolver) recursive(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	if len(r.opts.Fallback) > 0 && !r.rec.breaker.open(time.Now()) {
		return r.fallback(ctx, q)
	}
	r.stats.recursions.Add(1)
	m, err := r.recurseSoft(ctx, q)
	ok := err == nil && m != nil && m.Rcode != dns.RcodeServerFailure && m.Rcode != dns.RcodeRefused
	r.rec.breaker.record(time.Now(), !ok)
	if ok {
		return m, nil
	}
	if len(r.opts.Fallback) == 0 {
		if err == nil {
			err = errors.New("recursion failed")
		}
		return nil, err
	}
	return r.fallback(ctx, q)
}

// fallback sends the query to the configured forwarders in order.
func (r *Resolver) fallback(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	r.stats.fallbacks.Add(1)
	for _, up := range r.opts.Fallback {
		f, ferr := r.forward(ctx, up, q)
		if ferr == nil && f.Rcode != dns.RcodeServerFailure && f.Rcode != dns.RcodeRefused {
			return f, nil
		}
	}
	return nil, errors.New("fallback unavailable")
}

// recurseSoft gives recursion a short window when a fallback exists, so a slow
// recursion does not hold the client.
func (r *Resolver) recurseSoft(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	if len(r.opts.Fallback) == 0 {
		return r.recurse(ctx, q)
	}
	type result struct {
		m   *dns.Msg
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				r.stats.panics.Add(1)
				ch <- result{err: errors.New("resolver panic")}
			}
		}()
		// Not cancelled when the client moves on to the fallback: finishing warms the delegation cache.
		m, err := r.recurse(context.WithoutCancel(ctx), q.Copy())
		ch <- result{m, err}
	}()
	t := time.NewTimer(recursionSoftTimeout)
	defer t.Stop()
	select {
	case res := <-ch:
		return res.m, res.err
	case <-t.C:
		return nil, errors.New("recursion slow")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (r *Resolver) forward(ctx context.Context, up string, q *dns.Msg) (*dns.Msg, error) {
	if strings.HasPrefix(up, "https://") {
		u, err := url.Parse(up)
		if err != nil || net.ParseIP(u.Hostname()) == nil {
			return nil, errors.New("invalid upstream")
		}
		attempt, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		return r.doh(attempt, u, q)
	}
	host, port, err := net.SplitHostPort(up)
	if err != nil {
		host = up
		port = "53"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, errors.New("invalid upstream")
	}
	addr := net.JoinHostPort(host, port)
	if port == "853" {
		return r.attempt(ctx, "tcp-tls", addr, host, q, 2500*time.Millisecond)
	}
	m, err := r.attempt(ctx, "tcp", addr, host, q, 1500*time.Millisecond)
	if err == nil {
		return m, nil
	}
	m, err = r.attempt(ctx, "udp", addr, host, q, 1500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if m.Truncated || ((m.Rcode == dns.RcodeNameError || (m.Rcode == dns.RcodeSuccess && len(m.Answer) == 0)) && !hasSOA(m)) {
		return r.attempt(ctx, "tcp", addr, host, q, 1500*time.Millisecond)
	}
	return m, nil
}
func (r *Resolver) attempt(ctx context.Context, network, addr, host string, q *dns.Msg, timeout time.Duration) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return r.dnsExchange(ctx, network, addr, host, q)
}
func hasSOA(m *dns.Msg) bool {
	for _, rr := range m.Ns {
		if rr.Header().Rrtype == dns.TypeSOA {
			return true
		}
	}
	return false
}
func fresh(q *dns.Msg) (*dns.Msg, error) {
	q = q.Copy()
	q.RecursionDesired = true
	if o := q.IsEdns0(); o != nil {
		o.SetUDPSize(1232)
		o.Option = nil // the client's cookies, padding and the like are not the upstream's business
	} else {
		q.SetEdns0(1232, false)
	}
	var b [2]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		id := binary.BigEndian.Uint16(b[:])
		if id != q.Id {
			q.Id = id
			return q, nil
		}
	}
}
func valid(q, m *dns.Msg) bool {
	return m != nil && m.Response && m.Id == q.Id && m.Opcode == q.Opcode && len(m.Question) == 1 && strings.EqualFold(m.Question[0].Name, q.Question[0].Name) && m.Question[0].Qtype == q.Question[0].Qtype && m.Question[0].Qclass == q.Question[0].Qclass
}
func (r *Resolver) dnsExchange(ctx context.Context, network, addr, host string, q *dns.Msg) (*dns.Msg, error) {
	q, err := fresh(q)
	if err != nil {
		return nil, err
	}
	transport := network
	if network == "tcp-tls" {
		transport = "tcp"
	}
	c, err := r.opts.Dial(ctx, transport, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if deadline, ok := ctx.Deadline(); ok {
		c.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if network == "tcp-tls" {
		t := tls.Client(c, &tls.Config{ServerName: host, RootCAs: r.opts.RootCAs, MinVersion: tls.VersionTLS12})
		if err = t.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		c = t
	}
	dc := &dns.Conn{Conn: c, UDPSize: 1232}
	if err = dc.WriteMsg(q); err != nil {
		return nil, err
	}
	for {
		m, err := dc.ReadMsg()
		if err != nil {
			return nil, err
		}
		if valid(q, m) {
			return m, nil
		}
		if network != "udp" { // over UDP a stray or forged datagram is skipped; the deadline bounds the wait
			return nil, errors.New("invalid response")
		}
	}
}
func (r *Resolver) doh(ctx context.Context, u *url.URL, q *dns.Msg) (*dns.Msg, error) {
	q, err := fresh(q)
	if err != nil {
		return nil, err
	}
	b, err := q.Pack()
	if err != nil {
		return nil, err
	}
	client := r.dohs[u.String()]
	if client == nil {
		return nil, errors.New("unknown DoH upstream")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("invalid HTTP status")
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, 65536))
	if err != nil || len(b) > 65535 {
		return nil, errors.New("invalid HTTP response")
	}
	m := new(dns.Msg)
	if m.Unpack(b) != nil || !valid(q, m) {
		return nil, errors.New("invalid DNS response")
	}
	return m, nil
}
func (r *Resolver) LookupIP(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, nil
	}
	var ips []netip.Addr
	for _, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(host), typ)
		b, err := q.Pack()
		if err != nil {
			return nil, err
		}
		var m dns.Msg
		if m.Unpack(r.ExchangeTCP(ctx, b, "")) != nil || m.Rcode != dns.RcodeSuccess {
			continue
		}
		for _, rr := range m.Answer {
			switch a := rr.(type) {
			case *dns.A:
				if ip, ok := netip.AddrFromSlice(a.A); ok {
					ips = append(ips, ip.Unmap())
				}
			case *dns.AAAA:
				if ip, ok := netip.AddrFromSlice(a.AAAA); ok {
					ips = append(ips, ip)
				}
			}
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("DNS lookup failed")
	}
	return ips, nil
}
