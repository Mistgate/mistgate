// Package egress is the node's direct outbound for Hysteria2 (engine.Egress).
//
// Two jobs the hysteria defaults do not do:
//
//   - Domains are resolved with the node's own resolver list (a RU node must ask Yandex DNS or
//     gosuslugi breaks). Together with the sniffing RequestHook this means the client's
//     own DNS answer is not trusted: a sniffed domain replaces the IP the client sent and the node
//     resolves it. The default outbound would use the system resolver, and its UDP path would call the
//     system resolver once per datagram.
//   - Destinations that are not public unicast (loopback, RFC 1918, CGNAT, link-local, cloud metadata,
//     multicast) and every address of this host's own interfaces (v4 and v6, its public IP included:
//     Linux would route that through lo, straight to sshd and the exporters) are refused, so an
//     authenticated VPN user cannot reach the node's own services or its private network.
//     AllowPrivate lifts this for tests and dev.
//
// WARP is this same egress bound to a device: New(dns, WithDevice("mgwarp")), see device.go. Nothing here is
// WARP-specific.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apernet/hysteria/core/v2/server"
	"github.com/apernet/hysteria/extras/v2/outbounds"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/mistgate/mistgate/internal/node/destblock"
	"github.com/mistgate/mistgate/internal/node/engine"
)

const (
	perServerTimeout = 3 * time.Second // the whole budget for one resolver
	attemptTimeout   = time.Second     // one try: a lost UDP datagram costs this, not the whole budget
	cacheTTL         = 30 * time.Second
	cacheMax         = 4096
	selfTTL          = 15 * time.Second
)

// ErrBlocked is returned for destinations that are not public unicast addresses.
var ErrBlocked = errors.New("egress: destination address not allowed")

// errNameBlocked is ErrBlocked for a destination whose name the BlockNames list holds; the identity tells callers to count it.
var errNameBlocked = fmt.Errorf("%w", ErrBlocked)

// ErrNoIPv4 is returned for a destination that has no IPv4 address while the egress is IPv4-only (IPv4OnlyWhen).
var ErrNoIPv4 = errors.New("egress: no IPv4 address (IPv6 for clients is off on this node)")

// BindIP4 is the local IPv4 address of the outgoing UDP sockets; nil, the production value, lets the system choose
// (all interfaces). Tests set it to loopback in TestMain: a test binary with a wildcard UDP socket makes Windows ask for a
// firewall rule on each run.
var BindIP4 net.IP

func directOutbound(mode outbounds.DirectOutboundMode) outbounds.PluggableOutbound {
	if BindIP4 != nil {
		if o, err := outbounds.NewDirectOutboundBindToIPs(mode, BindIP4, nil); err == nil {
			return o
		}
	}
	return outbounds.NewDirectOutboundSimple(mode)
}

// Direct dials the internet from this host. Safe for concurrent use.
type Direct struct {
	ad   *outbounds.PluggableOutboundAdapter
	info *server.RequestInfo
}

var _ engine.Egress = (*Direct)(nil)

// Option tunes New.
type Option func(*stage)

// NameLookup finds the addresses of a name for a person ("" = unknown). on false: it is switched off. known false: it has no
// answer. known without addresses: there is no such name.
type NameLookup func(host, user string) (ips []netip.Addr, known, on bool)

// Names is asked first for a destination given as a name; while it is off or has no answer, the servers are asked. nil asks
// only the servers.
func Names(lookup NameLookup) Option {
	return func(s *stage) { s.res.names = lookup }
}

// AllowPrivate permits loopback, private and link-local destinations and the node's own addresses (tests, dev).
func AllowPrivate() Option { return func(s *stage) { s.allowPrivate = true } }

// BlockNames refuses destinations by name. list is asked on every dial and datagram, so a new list needs no new egress
// (nil or empty: nothing is blocked, the egress behaves as without this option). A destination given as a domain that
// the list holds is refused with ErrBlocked before it is resolved. A destination given as an IP address is let through, but
// the client's first bytes are read for the name: TLS SNI on a TCP connection (the connection is closed, no byte reaches
// the server) and the QUIC Initial of UDP (its datagrams are dropped). onBlock, if not nil, runs once per connection or UDP
// session that was blocked, never per packet.
func BlockNames(list func() *destblock.List, onBlock func()) Option {
	return func(s *stage) { s.names, s.onBlock = list, onBlock }
}

// New builds the direct egress. resolvers is called per lookup (engine.Env.DNS), so a node settings
// change needs no restart; "host" or "host:port" entries, tried in order; nil or empty = system resolver.
func New(resolvers func() []string, opts ...Option) *Direct {
	s := &stage{
		// IPv4 first, IPv6 only for a name without an A record. "auto" races both, so the exit flips between the two per
		// connection, and a hoster's IPv6 range often geolocates to another country (live: an EE node exiting as FI).
		next: directOutbound(outbounds.DirectOutboundMode46),
		res:  &resolver{servers: resolvers, cache: map[string]cacheEntry{}},
		self: &selfAddrs{list: interfaceAddrs, now: time.Now},
	}
	for _, o := range opts {
		o(s)
	}
	if s.device != "" || s.ipv4Only {
		mode := outbounds.DirectOutboundModeAuto
		if s.ipv4Only {
			mode = outbounds.DirectOutboundMode4
		}
		if s.device != "" {
			s.next = &deviceOutbound{name: s.device, mode: mode}
		} else {
			s.next = directOutbound(mode)
		}
	}
	return &Direct{ad: &outbounds.PluggableOutboundAdapter{PluggableOutbound: s}, info: noInfo}
}

// noInfo is used when the person is unknown.
var noInfo = &server.RequestInfo{}

// ForUser shares the adapter and its caches for all people.
func (d *Direct) ForUser(id string) engine.Egress {
	return &Direct{ad: d.ad, info: &server.RequestInfo{AuthID: id}}
}

func (d *Direct) TCP(addr string) (net.Conn, error) { return d.ad.TCP(d.info, addr) }

func (d *Direct) CheckUDP(addr string) error { return d.ad.CheckUDP(d.info, addr) }

func (d *Direct) UDP(addr string) (engine.EgressUDP, error) {
	c, err := d.ad.UDP(d.info, addr)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// stage resolves and vets the destination, then hands it to the real dialer with ResolveInfo filled in
// (so the dialer never falls back to the system resolver).
type stage struct {
	next         outbounds.PluggableOutbound
	res          *resolver
	self         *selfAddrs
	allowPrivate bool
	device       string                 // WithDevice
	ipv4Only     bool                   // IPv4Only
	v4When       func() bool            // IPv4OnlyWhen
	names        func() *destblock.List // BlockNames
	onBlock      func()                 // BlockNames
}

// admit is prepare for the start of a connection or UDP session: a name the list holds is counted.
func (s *stage) admit(a *outbounds.AddrEx) error {
	err := s.prepare(a)
	if err == errNameBlocked && s.onBlock != nil {
		s.onBlock()
	}
	return err
}

func (s *stage) TCP(a *outbounds.AddrEx) (net.Conn, error) {
	if err := s.admit(a); err != nil {
		return nil, err
	}
	c, err := s.next.TCP(a)
	if err != nil {
		return nil, err
	}
	// A name the list holds is refused in prepare; one that arrives as an IP address is read from the client's first bytes.
	if s.names != nil && isIP(a.Host) {
		if l := s.names(); !l.Empty() {
			c = destblock.WrapTCP(c, l, s.onBlock)
		}
	}
	return c, nil
}

func (s *stage) CheckUDP(a *outbounds.AddrEx) error {
	if err := s.admit(a); err != nil {
		return err
	}
	return s.next.CheckUDP(a)
}

func (s *stage) UDP(a *outbounds.AddrEx) (outbounds.UDPConn, error) {
	if err := s.admit(a); err != nil {
		return nil, err
	}
	c, err := s.next.UDP(a)
	if err != nil {
		return nil, err
	}
	return &udpConn{UDPConn: c, s: s, info: a.Info}, nil
}

func isIP(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

// udpConn re-checks every outgoing datagram: one UDP session may be told a new destination, and the
// dialer resolves domains itself when ResolveInfo is empty.
type udpConn struct {
	outbounds.UDPConn
	s          *stage
	info       *server.RequestInfo
	quic       destblock.QUICGuard
	reported   atomic.Bool // onBlock ran for this session
	dnsMu      sync.Mutex
	dnsQueries map[uint16]dnsQuery
}

func (c *udpConn) WriteTo(b []byte, a *outbounds.AddrEx) (int, error) {
	if a.Info == nil {
		a.Info = c.info
	}
	if err := c.s.prepare(a); err != nil {
		if err == errNameBlocked {
			c.report()
		}
		return 0, err
	}
	// A datagram to an IP address carries its name only in a QUIC Initial: the datagrams of a flow that names the list are dropped.
	if c.s.names != nil && isIP(a.Host) {
		if l := c.s.names(); !l.Empty() && c.quic.Drop(l, a.Host, a.Port, b) {
			c.report()
			return len(b), nil
		}
	}
	// A longer datagram is no DNS query a resolver would take; it goes out unchecked rather than staying in the table.
	if a.Port == dnsPort && len(b) <= maxDNSQueryBytes {
		var msg dnsmessage.Message
		if msg.Unpack(b) == nil && !msg.Response && len(msg.Questions) == 1 {
			ip := a.ResolveInfo.IPv4
			if ip == nil {
				ip = a.ResolveInfo.IPv6
			}
			if ip != nil {
				// Pin the selected address so the recorded destination is the one actually used.
				if ip.To4() != nil {
					a.ResolveInfo = &outbounds.ResolveInfo{IPv4: ip}
				} else {
					a.ResolveInfo = &outbounds.ResolveInfo{IPv6: ip}
				}
				now := time.Now()
				c.dnsMu.Lock()
				if c.dnsQueries == nil {
					c.dnsQueries = make(map[uint16]dnsQuery)
				}
				if len(c.dnsQueries) >= maxDNSQueries { // unanswered queries age out; only a flood empties the table
					for id, q := range c.dnsQueries {
						if now.Sub(q.at) > dnsQueryTTL {
							delete(c.dnsQueries, id)
						}
					}
					if len(c.dnsQueries) >= maxDNSQueries {
						clear(c.dnsQueries)
					}
				}
				c.dnsQueries[msg.ID] = dnsQuery{wire: append([]byte(nil), b...), server: net.JoinHostPort(ip.String(), strconv.Itoa(int(dnsPort))), question: msg.Questions[0], at: now}
				c.dnsMu.Unlock()
			}
		}
	}
	return c.UDPConn.WriteTo(b, a)
}

func (c *udpConn) report() {
	if c.s.onBlock != nil && c.reported.CompareAndSwap(false, true) {
		c.s.onBlock()
	}
}

func (s *stage) prepare(a *outbounds.AddrEx) error {
	if s.names != nil && s.names().Match(a.Host) { // before the resolver: a blocked name costs no lookup and no dial
		return errNameBlocked
	}
	var v4, v6 net.IP
	if a.ResolveInfo != nil {
		v4, v6 = a.ResolveInfo.IPv4, a.ResolveInfo.IPv6
	} else if ip, err := netip.ParseAddr(a.Host); err == nil {
		ip = ip.Unmap()
		if ip.Is4() {
			v4 = net.IP(ip.AsSlice())
		} else {
			v6 = net.IP(ip.AsSlice())
		}
	} else {
		var err error
		user := ""
		if a.Info != nil {
			user = a.Info.AuthID
		}
		if v4, v6, err = s.res.lookup(a.Host, user); err != nil {
			return fmt.Errorf("resolve %s: %w", a.Host, err)
		}
	}
	if s.v4When != nil && s.v4When() { // checked per dial and per datagram, so a running UDP session obeys it too
		if v4 == nil {
			return ErrNoIPv4
		}
		v6 = nil
	}
	if !s.allowPrivate {
		v4, v6 = s.self.vet(v4), s.self.vet(v6)
		if v4 == nil && v6 == nil {
			return ErrBlocked
		}
	}
	a.ResolveInfo = &outbounds.ResolveInfo{IPv4: v4, IPv6: v6}
	return nil
}

var (
	cgnat = netip.MustParsePrefix("100.64.0.0/10")
	// Refused although Go calls them public: "this network", the carrier's own network, reserved class E, the address Azure
	// answers its own machines on, Teredo, and local-use NAT64, where the place of the IPv4 address is the operator's choice
	// (RFC 6052), so that nothing tells where such an address leads.
	refused = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/8"), cgnat, netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("64:ff9b:1::/48")}
	// IPv6 that leads to the IPv4 address it carries: the well-known NAT64 prefix and 6to4.
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// embedded4 is the IPv4 address inside a NAT64 or 6to4 address.
func embedded4(a netip.Addr) (netip.Addr, bool) {
	b := a.As16()
	switch {
	case nat64.Contains(a):
		return netip.AddrFrom4([4]byte(b[12:])), true
	case sixToFour.Contains(a):
		return netip.AddrFrom4([4]byte(b[2:6])), true
	}
	return netip.Addr{}, false
}

func public(a netip.Addr) bool {
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range refused {
		if p.Contains(a) {
			return false
		}
	}
	// NAT64 is how a node without IPv4 reaches IPv4 at all, so the address inside is judged, not the prefix.
	v4, ok := embedded4(a)
	return !ok || public(v4)
}

// vet returns ip when it is public unicast, else nil.
// Documentation/benchmark ranges (192.0.2.0/24, 198.18.0.0/15) are not filtered.
func vet(ip net.IP) net.IP {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return nil
	}
	if !public(a.Unmap()) {
		return nil
	}
	return ip
}

// selfAddrs is the set of addresses assigned to this host's interfaces, re-read when it is older than
// selfTTL (a network change, a floating IP, a DHCP renewal show up within seconds). Safe for concurrent use.
// Lazy refresh on use instead of a netlink subscription; the ceiling is selfTTL of staleness.
type selfAddrs struct {
	list func() ([]netip.Addr, error)
	now  func() time.Time

	mu   sync.Mutex
	set  map[netip.Addr]struct{}
	read time.Time
}

func interfaceAddrs() ([]netip.Addr, error) {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(as))
	for _, a := range as {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ia, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, ia.Unmap().WithZone(""))
		}
	}
	return out, nil
}

// has reports whether ip is one of the host's own addresses. If the interface list cannot be read and
// there is no earlier copy, it answers true: failing closed is safer than letting the node reach itself.
func (s *selfAddrs) has(ip netip.Addr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now := s.now(); s.set == nil || now.Sub(s.read) > selfTTL {
		if l, err := s.list(); err == nil {
			s.set = make(map[netip.Addr]struct{}, len(l))
			for _, a := range l {
				s.set[a] = struct{}{}
			}
			s.read = now
		} else if s.set == nil {
			return true
		} else {
			s.read = now.Add(-selfTTL + time.Second) // keep the old copy, retry in a second
		}
	}
	_, own := s.set[ip.Unmap().WithZone("")]
	return own
}

// vet is the package-level vet plus the own-address check.
func (s *selfAddrs) vet(ip net.IP) net.IP {
	ip = vet(ip)
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return nil
	}
	if v4, inside := embedded4(a.Unmap()); s.has(a) || inside && s.has(v4) {
		return nil
	}
	return ip
}

// resolver asks the configured servers one after another. Go's own resolver does the DNS work (CNAME
// chains, retries, A+AAAA in parallel); only its transport is pointed at our server.
type resolver struct {
	servers func() []string
	names   NameLookup // Names

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	v4, v6 net.IP
	exp    time.Time
}

func (r *resolver) lookup(host, user string) (v4, v6 net.IP, err error) {
	key := strings.ToLower(strings.TrimSuffix(host, "."))
	if key == "" {
		return nil, nil, errors.New("empty host")
	}
	r.mu.Lock()
	e, ok := r.cache[key]
	r.mu.Unlock()
	if ok && time.Now().Before(e.exp) {
		return e.v4, e.v6, nil
	}

	cacheKey := key
	var ips []net.IPAddr
	if r.names != nil {
		// What the servers say in its place is kept for this person only: one who is over the limits must not put the answer of
		// the host's DNS, which may forge, into everybody's cache.
		cacheKey = user + "\x00" + key
		r.mu.Lock()
		e, ok = r.cache[cacheKey]
		r.mu.Unlock()
		if ok && time.Now().Before(e.exp) {
			return e.v4, e.v6, nil
		}
		addrs, known, on := r.names(key, user)
		if known || !on {
			cacheKey = key
		}
		if known {
			if len(addrs) == 0 {
				return nil, nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			for _, addr := range addrs {
				ips = append(ips, net.IPAddr{IP: net.IP(addr.AsSlice())})
			}
		}
	}
	if ips == nil {
		var servers []string
		if r.servers != nil {
			servers = r.servers()
		}
		if len(servers) == 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 2*perServerTimeout)
			defer cancel()
			ips, err = net.DefaultResolver.LookupIPAddr(ctx, key)
			if isNotFound(err) {
				if confirmed, confirmErr := lookupTCP(key, hostDNS); confirmErr == nil && len(confirmed) > 0 {
					ips, err = confirmed, nil
				} else if confirmed := lookupPublic(key); len(confirmed) > 0 {
					ips, err = confirmed, nil
				}
			}
		} else {
			ips, err = lookupVia(servers, key)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	for _, ia := range ips {
		a, ok := netip.AddrFromSlice(ia.IP)
		if !ok {
			continue
		}
		a = a.Unmap()
		if a.Is4() && v4 == nil {
			v4 = net.IP(a.AsSlice())
		} else if a.Is6() && v6 == nil {
			v6 = net.IP(a.AsSlice())
		}
	}
	if v4 == nil && v6 == nil {
		return nil, nil, errors.New("no address")
	}

	r.mu.Lock()
	// Fixed 30 s TTL ignoring the DNS TTL, wholesale reset when full; it only has to absorb the
	// burst of connections a browser opens to one name.
	if len(r.cache) >= cacheMax {
		r.cache = map[string]cacheEntry{}
	}
	r.cache[cacheKey] = cacheEntry{v4, v6, time.Now().Add(cacheTTL)}
	r.mu.Unlock()
	return v4, v6, nil
}

// lookupVia tries the servers in order. A definitive "no such host" stops the search; timeouts and
// server failures move on to the next server.
func lookupVia(servers []string, host string) ([]net.IPAddr, error) {
	var lastErr error = errors.New("no usable resolver")
	var notFound error
	for _, s := range servers {
		hp := s
		if _, _, err := net.SplitHostPort(s); err != nil {
			hp = net.JoinHostPort(s, "53")
		}
		h, _, err := net.SplitHostPort(hp)
		if err != nil {
			continue
		}
		if _, err := netip.ParseAddr(h); err != nil {
			continue // resolvers must be IP literals
		}
		res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, hp)
		}}
		// Go's resolver does not resend inside a short context, so one lost datagram would burn the whole
		// budget: try again every attemptTimeout until perServerTimeout is used up. Only a timeout is
		// retried; an answer (even a failure) or a refusal is final for this server.
		var ips []net.IPAddr
		for i := 0; i < int(perServerTimeout/attemptTimeout); i++ {
			ctx, cancel := context.WithTimeout(context.Background(), attemptTimeout)
			ips, err = res.LookupIPAddr(ctx, host+".")
			cancel()
			if de := new(net.DNSError); err == nil || !errors.As(err, &de) || !de.IsTimeout {
				break
			}
		}
		if err == nil && len(ips) > 0 {
			return ips, nil
		}
		if err == nil {
			err = errors.New("no address")
		}
		lastErr = err
		if isNotFound(err) {
			// Some networks redirect UDP/53; TCP avoids that redirection.
			notFound = err
			confirmed, confirmErr := lookupTCP(host, hp)
			if confirmErr == nil && len(confirmed) > 0 {
				return confirmed, nil
			}
			if isNotFound(confirmErr) {
				return nil, err
			}
		}
	}
	if notFound != nil {
		return nil, notFound
	}
	return nil, lastErr
}

func isNotFound(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de) && de.IsNotFound
}

func lookupTCP(host, server string) ([]net.IPAddr, error) {
	res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, address string) (net.Conn, error) {
		if server != "" {
			address = server
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", address)
	}}
	ctx, cancel := context.WithTimeout(context.Background(), perServerTimeout)
	defer cancel()
	if server != "" {
		host = strings.TrimSuffix(host, ".") + "."
	}
	return res.LookupIPAddr(ctx, host)
}

// hostDNS is the server a "no such name" of the host's DNS is asked again: "" is the same one. Tests replace it.
var hostDNS string

// The public servers asked about a name the host's DNS says is not there: Quad9, then Cloudflare,
// each by its IPv4 and its IPv6 address.
var publicDNS = [][2]string{{"9.9.9.9:53", "[2620:fe::fe]:53"}, {"1.1.1.1:53", "[2606:4700:4700::1111]:53"}}

// routed says whether the server has a route to addr. It sends nothing: a UDP socket only picks its route. Tests replace it.
var routed = func(addr string) bool {
	c, err := net.Dial("udp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// lookupPublic asks the public servers over TCP, over IPv6 where there is no route over IPv4. One address of each and not
// both: where TCP to port 53 is dropped, each costs perServerTimeout.
func lookupPublic(host string) []net.IPAddr {
	for _, s := range publicDNS {
		server := s[0]
		if !routed(server) {
			server = s[1]
		}
		if ips, err := lookupTCP(host, server); err == nil && len(ips) > 0 {
			return ips
		}
	}
	return nil
}

// LookupIPv4 resolves the A record of host with the given resolvers, the way the engines resolve (servers in order, the system
// resolver when there are none). An IPv4 literal is returned as it is. For callers outside the engines that must not follow AAAA.
func LookupIPv4(servers []string, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		if a = a.Unmap(); a.Is4() {
			return a, nil
		}
		return netip.Addr{}, fmt.Errorf("%s is not an IPv4 address", host)
	}
	v4, _, err := (&resolver{servers: func() []string { return servers }, cache: map[string]cacheEntry{}}).lookup(host, "")
	if err != nil {
		return netip.Addr{}, err
	}
	a, ok := netip.AddrFromSlice(v4)
	if !ok {
		return netip.Addr{}, fmt.Errorf("%s has no A record", host)
	}
	return a.Unmap(), nil
}

// dnsPort is the DNS port the NXDOMAIN check watches; a variable only so tests can use an unprivileged port.
var dnsPort uint16 = 53

// A session keeps at most maxDNSQueries queries of at most maxDNSQueryBytes waiting for an answer, some 50 KiB; one
// unanswered for dnsQueryTTL is dropped first. A stub resolver has a handful on one socket at a time.
const (
	maxDNSQueries    = 32
	maxDNSQueryBytes = 1232 // the EDNS size resolvers agree on; a real query is far below it
	dnsQueryTTL      = 10 * time.Second
)

type dnsQuery struct {
	at       time.Time
	wire     []byte
	server   string
	question dnsmessage.Question
}

func sameDNSQuestion(a, b dnsmessage.Question) bool {
	return strings.EqualFold(a.Name.String(), b.Name.String()) && a.Type == b.Type && a.Class == b.Class
}

type tcpDNSKey struct {
	stage  *stage
	server string
}

var tcpDNSDown = struct {
	sync.Mutex
	entries map[tcpDNSKey]time.Time
	probing map[tcpDNSKey]bool
}{entries: make(map[tcpDNSKey]time.Time), probing: make(map[tcpDNSKey]bool)}

const tcpDNSDownFor = 5 * time.Minute

func tcpDNSIsDown(key tcpDNSKey) bool {
	tcpDNSDown.Lock()
	defer tcpDNSDown.Unlock()
	return time.Now().Before(tcpDNSDown.entries[key])
}

func markTCPDNSDown(key tcpDNSKey) {
	tcpDNSDown.Lock()
	defer tcpDNSDown.Unlock()
	now := time.Now()
	if len(tcpDNSDown.entries) >= 1024 {
		for k, until := range tcpDNSDown.entries {
			if !now.Before(until) {
				delete(tcpDNSDown.entries, k)
			}
		}
		if len(tcpDNSDown.entries) >= 1024 {
			clear(tcpDNSDown.entries)
		}
	}
	tcpDNSDown.entries[key] = now.Add(tcpDNSDownFor)
}

// rootNS asks for the name servers of the root, which any resolver answers at once.
var rootNS = []byte{0x6d, 0x67, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 1}

// probeTCP marks a server down when it does not answer the node's own question over TCP. A check that failed for a
// client's name proves nothing about the server: the owner of that name decides how long its answer takes, and the mark
// holds for everyone who asks this server.
func (s *stage) probeTCP(key tcpDNSKey, server outbounds.AddrEx) {
	tcpDNSDown.Lock()
	busy := tcpDNSDown.probing[key]
	tcpDNSDown.probing[key] = true
	tcpDNSDown.Unlock()
	if busy {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := ExchangeTCP(ctx, s.tcpTo(server), key.server, rootNS); err != nil {
			markTCPDNSDown(key)
		}
		tcpDNSDown.Lock()
		delete(tcpDNSDown.probing, key)
		tcpDNSDown.Unlock()
	}()
}

// tcpTo dials server through this egress whatever address it is asked for.
func (s *stage) tcpTo(server outbounds.AddrEx) tcpDialFunc {
	return func(string) (net.Conn, error) {
		return s.TCP(&outbounds.AddrEx{Host: server.Host, Port: server.Port})
	}
}

type tcpDialFunc func(string) (net.Conn, error)

func (f tcpDialFunc) TCP(address string) (net.Conn, error) { return f(address) }

func (c *udpConn) ReadFrom(b []byte) (int, *outbounds.AddrEx, error) {
	n, from, err := c.UDPConn.ReadFrom(b)
	if err != nil || from == nil || from.Port != dnsPort {
		return n, from, err
	}
	var original dnsmessage.Message
	if original.Unpack(b[:n]) != nil || !original.Response || len(original.Questions) != 1 {
		return n, from, err
	}
	// Any answer to a recorded query settles it, so the table holds only queries still waiting.
	c.dnsMu.Lock()
	query, ok := c.dnsQueries[original.ID]
	if ok && query.server == from.String() && sameDNSQuestion(query.question, original.Questions[0]) {
		delete(c.dnsQueries, original.ID)
	} else {
		ok = false
	}
	c.dnsMu.Unlock()
	if !ok || original.RCode != dnsmessage.RCodeNameError {
		return n, from, err
	}
	key := tcpDNSKey{c.s, from.String()}
	if tcpDNSIsDown(key) {
		return n, from, err
	}
	// ponytail: the check is synchronous. A resolver that fails over TCP costs stalls of at most 1 s until the probe has
	// marked it, then none for 5 minutes; one that answers costs a TCP round trip per NXDOMAIN. Make delivery async if
	// that is ever measured.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	answer, e := ExchangeTCP(ctx, c.s.tcpTo(*from), key.server, query.wire)
	if e != nil {
		c.s.probeTCP(key, *from)
		return n, from, err
	}
	var msg, request dnsmessage.Message
	if msg.Unpack(answer) != nil || !msg.Response || msg.ID != original.ID || msg.RCode != dnsmessage.RCodeSuccess || len(msg.Questions) != 1 || !sameDNSQuestion(query.question, msg.Questions[0]) {
		return n, from, err
	}
	_ = request.Unpack(query.wire)
	limit := 512
	var opt []dnsmessage.Resource
	for _, r := range request.Additionals {
		if r.Header.Type == dnsmessage.TypeOPT {
			limit = max(512, int(r.Header.Class))
			opt = []dnsmessage.Resource{r}
			break
		}
	}
	limit = min(limit, len(b))
	if len(answer) > limit {
		msg.Answers, msg.Authorities, msg.Additionals = nil, nil, opt
		msg.Truncated = true
		answer, e = msg.Pack()
		if e != nil || len(answer) > limit {
			return n, from, err
		}
	}
	return copy(b, answer), from, nil
}
