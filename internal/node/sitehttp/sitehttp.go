// Package sitehttp holds the HTTP/2 settings and the anonymous-connection limit shared by HTTPS listeners. The settings
// are part of what a scanner can measure, so all HTTP/2 sites must answer alike: change them here, never in one caller.
// The reusable limiter applies the same source grouping and eviction rule to TCP and QUIC connections.
package sitehttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"

	"golang.org/x/net/http2"
)

const (
	maxUploadBufferPerConn = 16 << 20
	// Anonymous visitors cannot displace an authenticated connection while it is protected.
	maxAnonymousConnections = 32
	// maxAnonymousPerSource keeps one address from holding the whole set; unix-socket sources (REALITY) all share "".
	maxAnonymousPerSource = 8
	// A listener that people's tunnels arrive on holds more. One address is often many people there, a relay of the node
	// or a carrier's NAT, and each of them is anonymous for the moment between connecting and naming itself: a stranger at
	// that address must not push them out with a few connections.
	MaxTunnelAnonymous          = 128
	MaxTunnelAnonymousPerSource = 64
	// Leave room for all bridge listener pools, including their draining connections and control links.
	maxAuthenticatedConnections = 1024
)

type connKey struct{}

// ConfigureSiteHTTP2 keeps the standard Go HTTP/2 settings and raises only connection receive credit. It also bounds the
// anonymous connections of the site: past the limit the oldest connection of the busiest source is closed to make room, so
// a new connection (a client's, for one) is always taken in and a flood only evicts itself first.
//
// It must run before the server serves. Handlers reach the connection of a request with Conn.
func ConfigureSiteHTTP2(server *http.Server) error {
	return configure(server, NewAnonymousLimiter())
}

// ConfigureTunnelHTTP2 is ConfigureSiteHTTP2 with the limits of NewTunnelLimiter.
func ConfigureTunnelHTTP2(server *http.Server) error {
	return configure(server, NewTunnelLimiter())
}

func configure(server *http.Server, limiter *AnonymousLimiter) error {
	if server == nil {
		return errors.New("sitehttp: nil HTTP server")
	}
	if err := http2.ConfigureServer(server, &http2.Server{MaxUploadBufferPerConnection: maxUploadBufferPerConn}); err != nil {
		return err
	}
	previous := server.ConnState
	previousContext := server.ConnContext
	server.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		if previousContext != nil {
			ctx = previousContext(ctx, conn)
		}
		return context.WithValue(ctx, connKey{}, connRef{limiter: limiter, conn: conn})
	}
	server.ConnState = func(conn net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			limiter.Add(conn, conn.RemoteAddr(), func() { _ = conn.Close() })
		case http.StateClosed, http.StateHijacked:
			limiter.Remove(conn)
		}
		if previous != nil {
			previous(conn, state)
		}
	}
	return nil
}

type connRef struct {
	limiter *AnonymousLimiter
	conn    net.Conn
}

// Conn returns the network connection that carries the request whose context is ctx; nil outside a configured server.
func Conn(ctx context.Context) net.Conn {
	ref, _ := ctx.Value(connKey{}).(connRef)
	return ref.conn
}

// MarkAuthenticated protects the connection for its lifetime if the authenticated budget has room.
// It returns the connection (nil outside a configured server).
func MarkAuthenticated(ctx context.Context) net.Conn {
	ref, ok := ctx.Value(connKey{}).(connRef)
	if !ok {
		return nil
	}
	ref.limiter.MarkAuthenticated(ref.conn)
	return ref.conn
}

// AcquireAuthenticated protects the request's connection until the matching ReleaseAuthenticated.
// It refuses connections already evicted or over the authenticated budget. Without a configured server it is a no-op.
func AcquireAuthenticated(ctx context.Context) bool {
	ref, ok := ctx.Value(connKey{}).(connRef)
	return !ok || ref.limiter.protect(ref.conn, false)
}

// ReleaseAuthenticated releases one successful AcquireAuthenticated. A connection with no protection returns to the
// anonymous budget.
func ReleaseAuthenticated(ctx context.Context) {
	if ref, ok := ctx.Value(connKey{}).(connRef); ok {
		ref.limiter.release(ref.conn)
	}
}

type siteConn struct {
	seq    uint64
	source string
	close  func()
}

type protectedConn struct {
	siteConn
	refs      int
	permanent bool
}

// AnonymousLimiter bounds both anonymous and protected connections. Keys must be comparable and stable for the life
// of a connection. Evicted connections are closed outside the limiter lock.
type AnonymousLimiter struct {
	max, perSource int // anonymous connections in all and of one address

	mu        sync.Mutex
	seq       uint64
	anonymous map[any]siteConn
	proven    map[any]protectedConn
}

// NewAnonymousLimiter creates an empty limiter with the site-wide limits and eviction order.
func NewAnonymousLimiter() *AnonymousLimiter {
	return &AnonymousLimiter{max: maxAnonymousConnections, perSource: maxAnonymousPerSource, anonymous: map[any]siteConn{}, proven: map[any]protectedConn{}}
}

// NewTunnelLimiter is NewAnonymousLimiter with the limits of a listener that people's tunnels arrive on.
func NewTunnelLimiter() *AnonymousLimiter {
	l := NewAnonymousLimiter()
	l.max, l.perSource = MaxTunnelAnonymous, MaxTunnelAnonymousPerSource
	return l
}

// Add records a new anonymous connection. It closes the oldest connection of the busiest source when the total limit is
// full, and closes a source's oldest connection when that source exceeds its own limit.
func (l *AnonymousLimiter) Add(key any, addr net.Addr, closeConn func()) {
	if key == nil {
		return
	}
	if closeConn == nil {
		closeConn = func() {}
	}
	c := siteConn{source: connSource(addr), close: closeConn}
	l.mu.Lock()
	if _, ok := l.proven[key]; ok {
		l.mu.Unlock()
		return
	}
	if _, ok := l.anonymous[key]; ok {
		l.mu.Unlock()
		return
	}
	closeVictim := l.addAnonymous(key, c)
	l.mu.Unlock()
	if closeVictim != nil {
		closeVictim()
	}
}

// addAnonymous runs under mu. Inserting one connection can displace at most one other connection.
func (l *AnonymousLimiter) addAnonymous(key any, c siteConn) func() {
	var closeVictim func()
	if c.source != "" && l.count(c.source) >= l.perSource {
		closeVictim = l.evictOldest(c.source)
	} else if len(l.anonymous) >= l.max {
		closeVictim = l.evictOldest(l.busiestSource())
	}
	l.seq++
	c.seq = l.seq
	l.anonymous[key] = c
	return closeVictim
}

// Crowded reports that the anonymous set is at least half full: the site is being scanned or flooded.
func (l *AnonymousLimiter) Crowded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.anonymous) >= l.max/2
}

// MarkAuthenticated protects key until Remove observes the connection closing, if the authenticated budget has room.
func (l *AnonymousLimiter) MarkAuthenticated(key any) {
	l.protect(key, true)
}

func (l *AnonymousLimiter) protect(key any, permanent bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	p, protected := l.proven[key]
	if !protected {
		c, tracked := l.anonymous[key]
		if !tracked || len(l.proven) >= maxAuthenticatedConnections {
			return false
		}
		delete(l.anonymous, key)
		p.siteConn = c
	}
	if permanent {
		p.permanent = true
	} else {
		p.refs++
	}
	l.proven[key] = p
	return true
}

func (l *AnonymousLimiter) release(key any) {
	l.mu.Lock()
	p, ok := l.proven[key]
	if !ok {
		l.mu.Unlock()
		return // the connection closed before its request ended
	}
	p.refs--
	if p.refs > 0 || p.permanent {
		l.proven[key] = p
		l.mu.Unlock()
		return
	}
	delete(l.proven, key)
	closeVictim := l.addAnonymous(key, p.siteConn)
	l.mu.Unlock()
	if closeVictim != nil {
		closeVictim()
	}
}

// Remove forgets a connection after it closes.
func (l *AnonymousLimiter) Remove(key any) {
	l.mu.Lock()
	delete(l.anonymous, key)
	delete(l.proven, key)
	l.mu.Unlock()
}

func (l *AnonymousLimiter) count(source string) int {
	n := 0
	for _, c := range l.anonymous {
		if c.source == source {
			n++
		}
	}
	return n
}

// busiestSource is the source with the most anonymous connections; the one with the oldest connection wins a tie.
func (l *AnonymousLimiter) busiestSource() string {
	counts := map[string]int{}
	oldest := map[string]uint64{}
	for _, c := range l.anonymous {
		counts[c.source]++
		if seq, ok := oldest[c.source]; !ok || c.seq < seq {
			oldest[c.source] = c.seq
		}
	}
	best, bestCount := "", -1
	for source, n := range counts {
		if n > bestCount || (n == bestCount && oldest[source] < oldest[best]) {
			best, bestCount = source, n
		}
	}
	return best
}

func (l *AnonymousLimiter) evictOldest(source string) func() {
	var victim any
	var oldest uint64
	for conn, c := range l.anonymous {
		if c.source == source && (victim == nil || c.seq < oldest) {
			victim, oldest = conn, c.seq
		}
	}
	if victim == nil {
		return nil
	}
	closeConn := l.anonymous[victim].close
	delete(l.anonymous, victim)
	return closeConn
}

// connSource names where a connection comes from: the address (an IPv6 one by its /64), "" for anything else.
func connSource(addr net.Addr) string {
	var ip net.IP
	switch addr := addr.(type) {
	case *net.TCPAddr:
		if addr != nil {
			ip = addr.IP
		}
	case *net.UDPAddr:
		if addr != nil {
			ip = addr.IP
		}
	}
	if ip == nil {
		return ""
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String()
}
