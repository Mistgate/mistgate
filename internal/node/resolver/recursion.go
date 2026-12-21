package resolver

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
)

// Tunables. They are variables so tests can shorten them.
var (
	recursionTimeout     = 700 * time.Millisecond  // one upstream exchange
	recursionSoftTimeout = 1500 * time.Millisecond // recursion gives up and falls back
	recursionBudget      = 5 * time.Second
	serverDownFor        = 30 * time.Second
	// delegationFloor is the shortest life of a cached delegation. It exists
	// only so that a zero TTL does not mean "always expired".
	delegationFloor = 5 * time.Second
	// delegationNow is the clock used for delegation expiry; tests advance it
	// to check delegation lifetimes without sleeping.
	delegationNow = time.Now
)

const (
	maxUpstreamQueries = 32 // per client query
	maxCNAMEs          = 8
	maxNSDepth         = 3
	maxReferrals       = 40
	maxDelegations     = 2048
)

var (
	errBudget    = errors.New("recursion budget exhausted")
	errNoServers = errors.New("no authoritative servers")
	errCNAMEs    = errors.New("CNAME chain too long")
	errDepth     = errors.New("NS resolution too deep")
	errSteps     = errors.New("too many referrals")
	errInvalid   = errors.New("invalid response")
	// errCase is a response whose question does not echo the exact randomised
	// case (0x20): the server is re-asked over TCP without 0x20.
	errCase = errors.New("question case not echoed")
)

// rootHints are the 13 root server addresses, IPv4 then IPv6.
var rootHints = []string{
	"198.41.0.4", "170.247.170.2", "192.33.4.12", "199.7.91.13",
	"192.203.230.10", "192.5.5.241", "192.112.36.4", "198.97.190.53",
	"192.36.148.17", "192.58.128.30", "193.0.14.129", "199.7.83.42",
	"202.12.27.33",
	"2001:503:ba3e::2:30", "2801:1b8:10::b", "2001:500:2::c",
	"2001:500:2d::d", "2001:500:a8::e", "2001:500:2f::f",
	"2001:500:12::d0d", "2001:500:1::53", "2001:7fe::53",
	"2001:503:c27::2:30", "2001:7fd::1", "2001:500:9f::42",
	"2001:dc3::35",
}

// recursor holds the state shared by every recursive lookup: the root set, the
// delegation cache and the servers that timed out.
type recursor struct {
	opts        *Options
	roots       []netip.AddrPort
	mu          sync.Mutex
	delegations map[string]*delegation
	down        map[string]time.Time
	noCase      *expiryMap // servers that do not echo the 0x20 question case
	rtt         *rttTable  // smoothed RTT per server
	breaker     *breaker   // skips recursion while it keeps failing
}

type delegation struct {
	zone    string
	ns      []string
	addrs   []netip.Addr
	expires time.Time
}

func (d *delegation) clone() *delegation {
	return &delegation{
		zone:    d.zone,
		ns:      append([]string(nil), d.ns...),
		addrs:   append([]netip.Addr(nil), d.addrs...),
		expires: d.expires,
	}
}

func newRecursor(opts *Options) *recursor {
	rc := &recursor{
		opts:        opts,
		delegations: make(map[string]*delegation),
		down:        make(map[string]time.Time),
		noCase:      newExpiryMap(stateMax),
		rtt:         newRTTTable(stateMax),
		breaker:     new(breaker),
	}
	if len(opts.Roots) > 0 {
		rc.roots = append([]netip.AddrPort(nil), opts.Roots...)
		return rc
	}
	for _, s := range rootHints {
		a, err := netip.ParseAddr(s)
		if err != nil || (a.Is6() && !opts.IPv6) {
			continue
		}
		rc.roots = append(rc.roots, netip.AddrPortFrom(a, 53))
	}
	return rc
}

// addrPort turns a delegation address into a query target. Tests map loopback
// addresses to their listening ports; production always uses port 53.
func (r *Resolver) addrPort(a netip.Addr) netip.AddrPort {
	if r.opts.labPort != nil {
		if p := r.opts.labPort(a); p != 0 {
			return netip.AddrPortFrom(a, p)
		}
	}
	return netip.AddrPortFrom(a, 53)
}

func randomID() uint16 {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return uint16(time.Now().UnixNano())
	}
	return binary.BigEndian.Uint16(b[:])
}

// closest returns the cached delegation with the longest zone that encloses name.
func (rc *recursor) closest(name string) *delegation {
	labels := dns.SplitDomainName(dns.Fqdn(name))
	now := delegationNow()
	rc.mu.Lock()
	defer rc.mu.Unlock()
	for i := 0; i <= len(labels); i++ {
		zone := strings.ToLower(dns.Fqdn(strings.Join(labels[i:], ".")))
		if d := rc.delegations[zone]; d != nil && now.Before(d.expires) {
			return d.clone()
		}
	}
	return nil
}

func (rc *recursor) store(d *delegation) {
	if d == nil || d.zone == "." || len(d.addrs) == 0 {
		return
	}
	key := strings.ToLower(d.zone)
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.delegations) >= maxDelegations {
		now := delegationNow()
		for k, v := range rc.delegations {
			if now.After(v.expires) {
				delete(rc.delegations, k)
			}
		}
		if len(rc.delegations) >= maxDelegations {
			for k := range rc.delegations {
				delete(rc.delegations, k)
				break
			}
		}
	}
	rc.delegations[key] = d.clone()
}

func (rc *recursor) isDown(a netip.AddrPort) bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	t, ok := rc.down[a.String()]
	return ok && time.Now().Before(t)
}

func (rc *recursor) markDown(a netip.AddrPort) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.down) >= 4096 {
		rc.down = make(map[string]time.Time)
	}
	rc.down[a.String()] = time.Now().Add(serverDownFor)
}

// walker is the state of one client query: the budget and the context.
type walker struct {
	r    *Resolver
	rc   *recursor
	ctx  context.Context
	left int
	qmin int // minimised queries spent by this lookup
}

func (r *Resolver) recurse(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(ctx, recursionBudget)
	defer cancel()
	w := &walker{r: r, rc: r.rec, ctx: ctx, left: maxUpstreamQueries}
	d := q.Question[0]
	out, err := w.resolve(d.Name, d.Qtype, d.Qclass, 0)
	if err != nil {
		return nil, err
	}
	out.Question = []dns.Question{d}
	return out, nil
}

// resolve answers name by iterating from the closest known delegation and
// following CNAME chains across zones.
func (w *walker) resolve(name string, qtype, qclass uint16, depth int) (*dns.Msg, error) {
	out := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Rcode: dns.RcodeSuccess}}
	cur := dns.Fqdn(name)
	cnames := 0
	for hop := 0; hop <= maxCNAMEs+1; hop++ {
		m, err := w.iterate(cur, qtype, qclass, depth)
		if err != nil {
			return nil, err
		}
		out.Answer = append(out.Answer, m.Answer...)
		out.Ns = m.Ns
		if m.Rcode != dns.RcodeSuccess {
			// The validated CNAME chain stays in the answer: it explains why the
			// target is negative and the client must see it.
			out.Rcode = m.Rcode
			return out, nil
		}
		for _, rr := range m.Answer {
			if rr.Header().Rrtype == dns.TypeCNAME {
				cnames++
			}
		}
		if cnames > maxCNAMEs {
			return nil, errCNAMEs
		}
		next := cur
		seen := make(map[string]bool)
		for {
			target := findCNAME(m.Answer, next)
			if target == "" {
				break
			}
			if seen[strings.ToLower(next)] {
				return nil, errCNAMEs
			}
			seen[strings.ToLower(next)] = true
			next = target
		}
		// The CNAME RRset is what was asked for: the target is not chased.
		if qtype == dns.TypeCNAME && hasQType(m.Answer, cur, dns.TypeCNAME) {
			return out, nil
		}
		if hasQType(m.Answer, next, qtype) {
			return out, nil
		}
		if strings.EqualFold(next, cur) {
			return out, nil // NODATA
		}
		cur = next
	}
	return nil, errCNAMEs
}

// iterate walks referrals from the closest cached zone until an answer or a
// negative response appears.
func (w *walker) iterate(name string, qtype, qclass uint16, depth int) (*dns.Msg, error) {
	zone, servers := w.start(name)
	for step := 0; step < maxReferrals; step++ {
		resp, err := w.lookup(zone, servers, name, qtype, qclass)
		if err != nil {
			return nil, err
		}
		switch resp.Rcode {
		case dns.RcodeSuccess:
		case dns.RcodeNameError:
			return negative(resp, zone, name, qtype), nil
		default:
			return nil, fmt.Errorf("upstream rcode %d", resp.Rcode)
		}
		if ans := authoritative(resp.Answer, name, zone, qtype); len(ans) > 0 {
			return &dns.Msg{
				MsgHdr: dns.MsgHdr{Response: true, Rcode: dns.RcodeSuccess},
				Answer: ans,
				Ns:     soaRecords(resp.Ns, zone),
			}, nil
		}
		if ns, child := referral(resp, zone, name); len(ns) > 0 {
			next, err := w.delegate(zone, child, ns, resp, depth)
			if err != nil {
				return nil, err
			}
			zone, servers = child, next
			continue
		}
		// No answer and no referral: NODATA. Any CNAME chain for name in this
		// response is kept, and the SOA comes from the zone that gave it.
		return negative(resp, zone, name, qtype), nil
	}
	return nil, errSteps
}

func (w *walker) start(name string) (string, []netip.AddrPort) {
	if d := w.rc.closest(name); d != nil {
		return d.zone, w.servers(d)
	}
	return ".", append([]netip.AddrPort(nil), w.rc.roots...)
}

func (w *walker) servers(d *delegation) []netip.AddrPort {
	out := make([]netip.AddrPort, 0, len(d.addrs))
	for _, a := range d.addrs {
		out = append(out, w.r.addrPort(a))
	}
	return out
}

// ask tries the delegation's servers in order until one gives a usable answer.
func (w *walker) ask(zone string, servers []netip.AddrPort, name string, qtype, qclass uint16) (*dns.Msg, error) {
	var last error
	var lastRcode *serverRcode
	up := make([]netip.AddrPort, 0, len(servers))
	for _, s := range servers {
		if !w.rc.isDown(s) {
			up = append(up, s)
		}
	}
	if len(up) == 0 {
		up = servers // every server of the zone timed out recently: probe them anyway, or the zone stays dead
	}
	up = w.rc.order(up)
	for _, s := range up {
		if w.left <= 0 {
			return nil, errBudget
		}
		start := time.Now()
		m, err := w.exchange(s, name, qtype, qclass)
		if err != nil {
			if w.ctx.Err() != nil {
				return nil, w.ctx.Err()
			}
			if errors.Is(err, errBudget) {
				return nil, err
			}
			w.rc.markDown(s)
			w.rc.observe(s, 2*recursionTimeout) // a timeout costs twice the current timeout
			last = err
			continue
		}
		w.rc.observe(s, time.Since(start))
		if m.Rcode == dns.RcodeRefused || m.Rcode == dns.RcodeServerFailure || m.Rcode == dns.RcodeNotImplemented || m.Rcode == dns.RcodeFormatError {
			lastRcode = &serverRcode{rcode: m.Rcode}
			last = lastRcode
			continue
		}
		if lame(m, zone, name) {
			last = fmt.Errorf("lame server %s", s)
			continue
		}
		if m.Rcode == dns.RcodeSuccess && len(m.Answer) > 0 && len(authoritative(m.Answer, name, zone, qtype)) == 0 {
			last = fmt.Errorf("bad bailiwick from %s", s)
			continue
		}
		return m, nil
	}
	if lastRcode != nil {
		// A server did answer the question, just declined it; remember that
		// even if another server of the zone timed out.
		return nil, lastRcode
	}
	if last == nil {
		last = errNoServers
	}
	return nil, last
}

// serverRcode is a server's own answer about the name it was asked: it exists
// (or not) and the server declines to answer that question. It is not a
// timeout or a budget failure, so QNAME minimisation may re-ask the full name
// of the same zone instead of giving up.
type serverRcode struct{ rcode int }

func (e *serverRcode) Error() string { return fmt.Sprintf("upstream rcode %d", e.rcode) }

// asServerRcode reports whether err is a server's rcode answer rather than a
// transport failure.
func asServerRcode(err error) bool {
	var sr *serverRcode
	return errors.As(err, &sr)
}

// exchange sends one query to a server, handling EDNS failure, truncation and
// the suspicious-negative TCP re-ask.
func (w *walker) exchange(server netip.AddrPort, name string, qtype, qclass uint16) (*dns.Msg, error) {
	m, err := w.query(server, "udp", name, qtype, qclass, true)
	if errors.Is(err, errCase) {
		// A UDP datagram that echoes the ID and question but not its case may
		// be forged. Only a TCP retry that also fails the case check confirms
		// that the server rewrites the question case: then its TCP answer is
		// authentic and the server is remembered as not echoing the case.
		// A failed TCP retry proves nothing, and a TCP answer that echoes its
		// case shows the server is fine.
		t, terr := w.query(server, "tcp", name, qtype, qclass, true)
		switch {
		case errors.Is(terr, errCase):
			w.rc.noCaseFor(server.Addr())
			m, err = t, nil
		case terr == nil:
			m, err = t, nil
		default:
			return nil, terr
		}
	}
	if err != nil {
		return nil, err
	}
	if m.Rcode == dns.RcodeFormatError {
		m, err = w.query(server, "udp", name, qtype, qclass, false)
		if err != nil {
			return nil, err
		}
	}
	if m.Truncated {
		t, err := w.query(server, "tcp", name, qtype, qclass, true)
		if err != nil {
			return nil, err
		}
		if t.Rcode == dns.RcodeFormatError {
			t, err = w.query(server, "tcp", name, qtype, qclass, false)
			if err != nil {
				return nil, err
			}
		}
		m = t
	}
	if suspiciousNegative(m) {
		if t, err := w.query(server, "tcp", name, qtype, qclass, true); err == nil {
			m = t
		}
	}
	return m, nil
}

// query sends one DNS message over a fresh connected socket with a fresh ID.
func (w *walker) query(server netip.AddrPort, network, name string, qtype, qclass uint16, edns bool) (*dns.Msg, error) {
	if w.left <= 0 {
		return nil, errBudget
	}
	w.left--
	q := new(dns.Msg)
	qname := dns.Fqdn(name)
	randomised := w.rc.caseOK(server.Addr())
	if randomised {
		qname = randomCase(qname)
	}
	q.SetQuestion(qname, qtype)
	q.Question[0].Qclass = qclass
	q.RecursionDesired = false
	q.Id = randomID()
	if edns {
		q.SetEdns0(1232, false)
	}
	ctx, cancel := context.WithTimeout(w.ctx, recursionTimeout)
	defer cancel()
	c, err := w.r.opts.Dial(ctx, network, server.String())
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if deadline, ok := ctx.Deadline(); ok {
		c.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	dc := &dns.Conn{Conn: c, UDPSize: 1232}
	if err := dc.WriteMsg(q); err != nil {
		return nil, err
	}
	for {
		m, err := dc.ReadMsg()
		if err != nil {
			return nil, err
		}
		if valid(q, m) {
			if randomised && m.Question[0].Name != q.Question[0].Name {
				return m, errCase
			}
			return m, nil
		}
		if network != "udp" {
			return nil, errInvalid
		}
	}
}

// delegate records a referral and returns the servers to query next. Glue is used only when its owner is inside
// the zone of the server that sent it (its bailiwick, as Unbound scrubs it); otherwise the NS names are resolved
// through recursion.
func (w *walker) delegate(zone, child string, ns []dns.RR, resp *dns.Msg, depth int) ([]netip.AddrPort, error) {
	names := make([]string, 0, len(ns))
	ttl := uint32(3600)
	for _, rr := range ns {
		n, ok := rr.(*dns.NS)
		if !ok {
			continue
		}
		names = append(names, n.Ns)
		if n.Hdr.Ttl < ttl {
			ttl = n.Hdr.Ttl
		}
	}
	if len(names) == 0 {
		return nil, errNoServers
	}
	type addrSet struct {
		addrs []netip.Addr
		ttl   uint32
	}
	glue := make(map[string]*addrSet)
	for _, rr := range resp.Extra {
		owner := strings.ToLower(rr.Header().Name)
		if !within(owner, zone) {
			continue
		}
		if !containsFold(names, owner) {
			continue
		}
		g := glue[owner]
		if g == nil {
			g = &addrSet{ttl: rr.Header().Ttl}
			glue[owner] = g
		}
		if rr.Header().Ttl < g.ttl {
			g.ttl = rr.Header().Ttl
		}
		switch a := rr.(type) {
		case *dns.A:
			if ip, ok := netip.AddrFromSlice(a.A); ok {
				g.addrs = append(g.addrs, ip.Unmap())
			}
		case *dns.AAAA:
			if w.r.opts.IPv6 {
				if ip, ok := netip.AddrFromSlice(a.AAAA); ok {
					g.addrs = append(g.addrs, ip)
				}
			}
		}
	}
	var addrs []netip.Addr
	for _, n := range names {
		g := glue[strings.ToLower(n)]
		if g == nil || len(g.addrs) == 0 {
			continue
		}
		addrs = append(addrs, g.addrs...)
		// The delegation lives no longer than the glue its servers were
		// reached by: a moved server must be noticed when its glue expires.
		if g.ttl < ttl {
			ttl = g.ttl
		}
	}
	if len(addrs) == 0 {
		if depth+1 > maxNSDepth {
			return nil, errDepth
		}
		for _, n := range names {
			if len(addrs) >= 4 {
				break
			}
			for _, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
				if typ == dns.TypeAAAA && !w.r.opts.IPv6 {
					continue
				}
				m, err := w.resolve(n, typ, dns.ClassINET, depth+1)
				if err != nil {
					continue
				}
				for _, rr := range m.Answer {
					switch a := rr.(type) {
					case *dns.A:
						if ip, ok := netip.AddrFromSlice(a.A); ok {
							addrs = append(addrs, ip.Unmap())
							if rr.Header().Ttl < ttl {
								ttl = rr.Header().Ttl
							}
						}
					case *dns.AAAA:
						if ip, ok := netip.AddrFromSlice(a.AAAA); ok {
							addrs = append(addrs, ip)
							if rr.Header().Ttl < ttl {
								ttl = rr.Header().Ttl
							}
						}
					}
				}
			}
		}
	}
	if len(addrs) == 0 {
		return nil, errNoServers
	}
	if ttl > 3600 {
		ttl = 3600
	}
	life := time.Duration(ttl) * time.Second
	if life < delegationFloor {
		life = delegationFloor
	}
	w.rc.store(&delegation{zone: dns.Fqdn(child), ns: names, addrs: addrs, expires: delegationNow().Add(life)})
	servers := make([]netip.AddrPort, 0, len(addrs))
	for _, a := range addrs {
		servers = append(servers, w.r.addrPort(a))
	}
	return servers, nil
}

// negative builds the response for a negative answer: the CNAME chain that the
// zone validated for name (if its answer carried one), the SOA of the zone that
// gave the answer, and that zone's rcode.
func negative(resp *dns.Msg, zone, name string, qtype uint16) *dns.Msg {
	return &dns.Msg{
		MsgHdr: dns.MsgHdr{Response: true, Rcode: resp.Rcode},
		Answer: authoritative(resp.Answer, name, zone, qtype),
		Ns:     soaRecords(resp.Ns, zone),
	}
}

func soaRecords(rrs []dns.RR, zone string) []dns.RR {
	var out []dns.RR
	for _, rr := range rrs {
		if rr.Header().Rrtype == dns.TypeSOA && within(rr.Header().Name, zone) {
			out = append(out, rr)
		}
	}
	return out
}

// referral extracts a delegation below zone that covers qname. A referral to
// zone itself or above is not a referral.
func referral(resp *dns.Msg, zone, qname string) ([]dns.RR, string) {
	owner := ""
	for _, rr := range resp.Ns {
		n, ok := rr.(*dns.NS)
		if !ok {
			continue
		}
		name := n.Hdr.Name
		if !within(name, zone) || strings.EqualFold(name, zone) {
			continue
		}
		if !dns.IsSubDomain(name, qname) {
			continue
		}
		if len(name) > len(owner) {
			owner = name
		}
	}
	if owner == "" {
		return nil, ""
	}
	var out []dns.RR
	for _, rr := range resp.Ns {
		if n, ok := rr.(*dns.NS); ok && strings.EqualFold(n.Hdr.Name, owner) {
			out = append(out, n)
		}
	}
	return out, dns.Fqdn(owner)
}

// lame reports a NOERROR response that is neither an answer, a negative
// response with SOA, nor a usable referral.
func lame(m *dns.Msg, zone, qname string) bool {
	if m.Rcode != dns.RcodeSuccess {
		return false
	}
	if len(m.Answer) > 0 || hasSOA(m) {
		return false
	}
	if ns, _ := referral(m, zone, qname); len(ns) > 0 {
		return false
	}
	return true
}

// suspiciousNegative is a negative answer over UDP that carries no SOA; the
// caller re-asks the same server over TCP.
func suspiciousNegative(m *dns.Msg) bool {
	if m.Rcode == dns.RcodeNameError {
		return !hasSOA(m)
	}
	return m.Rcode == dns.RcodeSuccess && len(m.Answer) == 0 && !hasSOA(m) && !hasNS(m.Ns)
}

func hasNS(rrs []dns.RR) bool {
	for _, rr := range rrs {
		if rr.Header().Rrtype == dns.TypeNS {
			return true
		}
	}
	return false
}

// within reports whether name is at or below zone.
func within(name, zone string) bool {
	return dns.IsSubDomain(strings.ToLower(dns.Fqdn(zone)), strings.ToLower(dns.Fqdn(name)))
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// authoritative keeps only the records the answering server is authoritative
// for: the CNAME for name, the RRset of qtype for name, or a DNAME at an
// ancestor of name together with the CNAME synthesised for name. Records owned
// by a CNAME target are never taken from the same response, because that target
// may live behind another delegation: resolve always asks for it again from its
// own closest delegation.
func authoritative(answer []dns.RR, name, zone string, qtype uint16) []dns.RR {
	want := strings.ToLower(dns.Fqdn(name))
	var cname, rrset []dns.RR
	var dname *dns.DNAME
	dnameOwner := ""
	for _, rr := range answer {
		owner := strings.ToLower(rr.Header().Name)
		if !within(owner, zone) {
			continue
		}
		switch v := rr.(type) {
		case *dns.CNAME:
			if owner == want {
				cname = append(cname, v)
			}
		case *dns.DNAME:
			if owner == want {
				if qtype == dns.TypeDNAME {
					rrset = append(rrset, v)
				}
				continue
			}
			// A DNAME redirects names below its owner, never the owner itself.
			if dns.IsSubDomain(owner, want) && len(owner) > len(dnameOwner) {
				dname, dnameOwner = v, owner
			}
		default:
			if owner == want && rr.Header().Rrtype == qtype {
				rrset = append(rrset, rr)
			}
		}
	}
	if dname != nil {
		if synth := synthDNAME(dname, name); synth != nil {
			return []dns.RR{dname, synth}
		}
	}
	if len(cname) > 0 {
		return cname
	}
	if len(rrset) > 0 {
		return rrset
	}
	return nil
}

// synthDNAME builds the CNAME that a DNAME at an ancestor of name implies
// (RFC 6672 section 2.2).
func synthDNAME(d *dns.DNAME, name string) *dns.CNAME {
	labels := dns.SplitDomainName(dns.Fqdn(name))
	olabels := dns.SplitDomainName(dns.Fqdn(d.Hdr.Name))
	if len(labels) <= len(olabels) {
		return nil
	}
	off := len(labels) - len(olabels)
	for i := range olabels {
		if !strings.EqualFold(labels[off+i], olabels[i]) {
			return nil
		}
	}
	prefix := strings.Join(labels[:off], ".")
	return &dns.CNAME{
		Hdr:    dns.RR_Header{Name: dns.Fqdn(name), Rrtype: dns.TypeCNAME, Class: d.Hdr.Class, Ttl: d.Hdr.Ttl},
		Target: dns.Fqdn(prefix + "." + strings.TrimSuffix(d.Target, ".")),
	}
}

func findCNAME(answer []dns.RR, name string) string {
	for _, rr := range answer {
		if c, ok := rr.(*dns.CNAME); ok && strings.EqualFold(c.Hdr.Name, name) {
			return c.Target
		}
	}
	return ""
}

func hasQType(answer []dns.RR, name string, qtype uint16) bool {
	for _, rr := range answer {
		if strings.EqualFold(rr.Header().Name, name) && rr.Header().Rrtype == qtype {
			return true
		}
	}
	return false
}
