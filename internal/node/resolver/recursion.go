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
	now := time.Now()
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
		now := time.Now()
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
		out.Ns = append(out.Ns, m.Ns...)
		if m.Rcode != dns.RcodeSuccess {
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
			return negative(resp, zone), nil
		default:
			return nil, fmt.Errorf("upstream rcode %d", resp.Rcode)
		}
		if ans := chainAnswers(resp.Answer, name, zone, qtype); len(ans) > 0 {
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
		return negative(resp, zone), nil // NODATA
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
		if m.Rcode == dns.RcodeRefused || m.Rcode == dns.RcodeServerFailure || m.Rcode == dns.RcodeNotImplemented {
			last = fmt.Errorf("server %s rcode %d", s, m.Rcode)
			continue
		}
		if lame(m, zone, name) {
			last = fmt.Errorf("lame server %s", s)
			continue
		}
		if m.Rcode == dns.RcodeSuccess && len(m.Answer) > 0 && len(chainAnswers(m.Answer, name, zone, qtype)) == 0 {
			last = fmt.Errorf("bad bailiwick from %s", s)
			continue
		}
		return m, nil
	}
	if last == nil {
		last = errNoServers
	}
	return nil, last
}

// exchange sends one query to a server, handling EDNS failure, truncation and
// the suspicious-negative TCP re-ask.
func (w *walker) exchange(server netip.AddrPort, name string, qtype, qclass uint16) (*dns.Msg, error) {
	m, err := w.query(server, "udp", name, qtype, qclass, true)
	if errors.Is(err, errCase) {
		// The server rewrites the question case, so 0x20 cannot be checked
		// there: remember it for an hour and ask again over TCP once.
		w.rc.noCaseFor(server.Addr())
		m, err = w.query(server, "tcp", name, qtype, qclass, true)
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
				return nil, errCase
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
	glue := make(map[string][]netip.Addr)
	for _, rr := range resp.Extra {
		owner := strings.ToLower(rr.Header().Name)
		if !within(owner, zone) {
			continue
		}
		if !containsFold(names, owner) {
			continue
		}
		switch a := rr.(type) {
		case *dns.A:
			if ip, ok := netip.AddrFromSlice(a.A); ok {
				glue[owner] = append(glue[owner], ip.Unmap())
			}
		case *dns.AAAA:
			if w.r.opts.IPv6 {
				if ip, ok := netip.AddrFromSlice(a.AAAA); ok {
					glue[owner] = append(glue[owner], ip)
				}
			}
		}
	}
	var addrs []netip.Addr
	for _, n := range names {
		addrs = append(addrs, glue[strings.ToLower(n)]...)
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
						}
					case *dns.AAAA:
						if ip, ok := netip.AddrFromSlice(a.AAAA); ok {
							addrs = append(addrs, ip)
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
	if ttl < 30 {
		ttl = 30
	}
	w.rc.store(&delegation{zone: dns.Fqdn(child), ns: names, addrs: addrs, expires: time.Now().Add(time.Duration(ttl) * time.Second)})
	servers := make([]netip.AddrPort, 0, len(addrs))
	for _, a := range addrs {
		servers = append(servers, w.r.addrPort(a))
	}
	return servers, nil
}

func negative(resp *dns.Msg, zone string) *dns.Msg {
	return &dns.Msg{
		MsgHdr: dns.MsgHdr{Response: true, Rcode: resp.Rcode},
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

// chainAnswers returns the records of the CNAME chain starting at name that are
// at or below zone. Out-of-bailiwick records are dropped.
func chainAnswers(answer []dns.RR, name, zone string, qtype uint16) []dns.RR {
	byOwner := make(map[string][]dns.RR, len(answer))
	var dnames []*dns.DNAME
	for _, rr := range answer {
		if !within(rr.Header().Name, zone) {
			continue
		}
		key := strings.ToLower(rr.Header().Name)
		byOwner[key] = append(byOwner[key], rr)
		if d, ok := rr.(*dns.DNAME); ok {
			dnames = append(dnames, d)
		}
	}
	var out []dns.RR
	cur := strings.ToLower(dns.Fqdn(name))
	seen := make(map[string]bool)
	for len(out) < 64 {
		rrs := byOwner[cur]
		if len(rrs) == 0 {
			break
		}
		var cname *dns.CNAME
		for _, rr := range rrs {
			switch v := rr.(type) {
			case *dns.CNAME:
				if strings.EqualFold(v.Hdr.Name, cur) {
					cname = v
					out = append(out, v)
				}
			case *dns.DNAME:
			default:
				if rr.Header().Rrtype == qtype {
					out = append(out, rr)
				}
			}
		}
		if cname != nil {
			next := strings.ToLower(cname.Target)
			if seen[next] {
				break
			}
			seen[next] = true
			cur = next
			continue
		}
		if synth := synthDNAME(dnames, cur); synth != nil {
			out = append(out, synth)
			next := strings.ToLower(synth.Target)
			if seen[next] {
				break
			}
			seen[next] = true
			cur = next
			continue
		}
		break
	}
	return out
}

func synthDNAME(dnames []*dns.DNAME, name string) *dns.CNAME {
	labels := dns.SplitDomainName(name)
	for i := 1; i < len(labels); i++ {
		anc := dns.Fqdn(strings.Join(labels[i:], "."))
		for _, d := range dnames {
			if !strings.EqualFold(d.Hdr.Name, anc) {
				continue
			}
			prefix := strings.Join(labels[:i], ".")
			target := dns.Fqdn(prefix + "." + strings.TrimSuffix(d.Target, "."))
			return &dns.CNAME{
				Hdr:    dns.RR_Header{Name: dns.Fqdn(name), Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: d.Hdr.Ttl},
				Target: target,
			}
		}
	}
	return nil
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
