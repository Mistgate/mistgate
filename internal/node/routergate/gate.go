// Package routergate is the node's part as the gate of the owner's routers (agent.proto "ROUTER GATE"). A router at home has
// no public address: it dials the gate's site with the token of a login the owner opened and stays connected. A browser that
// opens the router's name reaches the same node, and its TLS goes to the router untouched, as one HTTP/2 CONNECT stream on
// the router's connection. The certificate is the router's: the gate never decrypts.
package routergate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http2"

	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/reqlimit"
)

// What the router sends to be let in.
const (
	Protocol     = "mistgate-router-gate/1"
	RouterHeader = "X-Mistgate-Router"
)

const (
	maxBrowsers = 16              // of one router at once; the router announces a limit of its own, which may be lower
	maxEnding   = 4 * maxBrowsers // that one router is done with and that still read its last bytes
	// Every browser connection but one may stop reading: what waits for them must leave room for the last on the router's connection.
	streamWindow = 32 << 10
	linkWindow   = maxBrowsers * streamWindow

	// Of one address (an IPv6 one by its /64), so that one stranger does not take all the streams of a router: at once with
	// one router, and new ones a second with the burst. A browser that speaks HTTP/2 needs one or two, and an owner has two devices.
	browsersEach              = 4
	browserRate, browserBurst = 0.5, 12
	browserSources            = 4096
	// Both ways, for one browser connection: a page needs a few MB, and the gate is no tunnel. Not for a login: anybody can
	// open a router's name, and would use up what its owner needs.
	maxBytes = 128 << 20
)

// timing is shortened by tests.
type timing struct {
	ping      time.Duration // silence before a ping, and the wait for its answer
	write     time.Duration // the router takes no bytes at all
	open      time.Duration // the router's answer to a CONNECT
	idle      time.Duration // a browser connection with no bytes either way
	lastBytes time.Duration // the browser's rest after the router ended
}

var defaultTiming = timing{ping: 15 * time.Second, write: 30 * time.Second, open: 10 * time.Second, idle: 2 * time.Minute, lastBytes: 5 * time.Second}

// Login lets one router in.
type Login struct {
	Name    string // the router's name, as the front matches it
	Token   [sha256.Size]byte
	Expires time.Time
}

// Stats are the gate's counters.
type Stats struct {
	Routers, Browsers uint32 // now; a browser counts until its connection is closed
	Refused           uint64 // upgrade requests turned away
}

// Gate is safe for concurrent use. The zero value is not usable: New.
type Gate struct {
	now    func() time.Time
	timing timing
	// maxBytes, for tests to lower.
	maxBytes int64
	rate     *reqlimit.Limiter     // of new browser connections
	source   func(net.Addr) string // source, for tests to replace: a machine has one loopback address everywhere

	mu     sync.Mutex
	path   string
	logins map[string]*login
	closed bool

	browsers atomic.Int32
	refused  atomic.Uint64
}

// login is an open login and the router's connection, if it has one.
type login struct {
	Login
	expiry *time.Timer
	link   *link
}

// New makes a gate that lets nobody in until Set.
func New(now func() time.Time) *Gate {
	return &Gate{now: now, timing: defaultTiming, maxBytes: maxBytes, rate: reqlimit.New(browserRate, browserBurst, browserSources), source: source, logins: map[string]*login{}}
}

// Set replaces the path and the open logins. A login that stays keeps its connection; one that is gone, expired or has
// another token is cut.
func (g *Gate) Set(path string, logins []Login) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.path = path
	g.apply(logins, true)
}

// Keep cuts every login that is not among logins or has ended by them, moves the ends of the rest, and adds none.
func (g *Gate) Keep(logins []Login) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.apply(logins, false)
}

// apply makes logins the open ones, those that are new only with add. g.mu is held.
func (g *Gate) apply(logins []Login, add bool) {
	next := map[string]Login{}
	for _, l := range logins {
		if g.now().Before(l.Expires) {
			next[l.Name] = l
		}
	}
	g.cut(func(l *login) bool { n, ok := next[l.Name]; return ok && n.Token == l.Token })
	for name, n := range next {
		l := g.logins[name]
		switch {
		case l != nil:
			l.expiry.Stop()
		case add:
			l = &login{}
			g.logins[name] = l
		default:
			continue
		}
		l.Login = n
		l.expiry = time.AfterFunc(n.Expires.Sub(g.now()), func() { g.expire(l) })
	}
}

// Close cuts everything; the gate lets nobody in any more.
func (g *Gate) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	g.cut(func(*login) bool { return false })
}

// cut drops the logins keep refuses, with their connections. g.mu is held.
func (g *Gate) cut(keep func(*login) bool) {
	for name, l := range g.logins {
		if keep(l) {
			continue
		}
		l.expiry.Stop()
		delete(g.logins, name)
		if l.link != nil {
			l.link.close()
		}
	}
}

func (g *Gate) expire(l *login) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.logins[l.Name] != l {
		return
	}
	// Set may have moved the end while this waited for the lock, and the clock may have been put back.
	if left := l.Expires.Sub(g.now()); left > 0 {
		l.expiry.Reset(left)
		return
	}
	g.cut(func(o *login) bool { return o != l })
}

// Stats returns the counters.
func (g *Gate) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := Stats{Browsers: uint32(g.browsers.Load()), Refused: g.refused.Load()}
	for _, l := range g.logins {
		if l.link != nil {
			s.Routers++
		}
	}
	return s
}

// Handler lets routers in and gives every other request, unanswered, to site: a wrong token looks like a wrong path.
func (g *Gate) Handler(site http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != Protocol {
			site.ServeHTTP(w, r)
			return
		}
		l := g.admit(r)
		if l == nil {
			g.refused.Add(1)
			site.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", Protocol)
		w.WriteHeader(http.StatusSwitchingProtocols)
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		_ = conn.SetDeadline(time.Time{}) // the site's
		g.connect(l, conn, rw)
	})
}

// admit returns the login r opens, nil when it opens none.
func (g *Gate) admit(r *http.Request) *login {
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.ProtoMajor != 1 || r.Method != http.MethodGet || r.URL.RawQuery != "" || !bearer {
		return nil
	}
	got, path := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(r.URL.Path))
	g.mu.Lock()
	defer g.mu.Unlock()
	want := sha256.Sum256([]byte(g.path))
	l := g.logins[r.Header.Get(RouterHeader)]
	if l == nil || g.path == "" || subtle.ConstantTimeCompare(path[:], want[:]) != 1 ||
		subtle.ConstantTimeCompare(got[:], l.Token[:]) != 1 || !g.now().Before(l.Expires) {
		return nil
	}
	return l
}

// connect makes conn the router's connection of l, in place of an earlier one.
func (g *Gate) connect(l *login, conn net.Conn, buffered io.Reader) {
	k := &link{conn: conn, r: buffered, from: map[string]int{}}
	k.ctx, k.cancel = context.WithCancel(context.Background())
	k.gone = func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if l.link == k {
			l.link = nil
		}
	}
	tr, err := http2.ConfigureTransports(&http.Transport{DisableCompression: true, HTTP2: &http.HTTP2Config{
		MaxReceiveBufferPerStream: streamWindow, MaxReceiveBufferPerConnection: linkWindow,
		SendPingTimeout: g.timing.ping, PingTimeout: g.timing.ping, WriteByteTimeout: g.timing.write,
	}})
	if err != nil {
		k.close()
		return
	}
	if k.cc, err = tr.NewClientConn(k); err != nil {
		k.close()
		return
	}
	g.mu.Lock()
	old := l.link
	live := g.logins[l.Name] == l // cut while the router was being answered
	if live {
		l.link = k
	}
	g.mu.Unlock()
	if !live {
		k.close()
		return
	}
	if old != nil {
		old.close()
	}
	if k.closed.Load() { // it ended before it was l's: gone found nothing to clear
		k.gone()
	}
}

// link is the router's connection. The HTTP/2 client closes it when it ends, for whatever reason.
type link struct {
	conn   net.Conn
	r      io.Reader // conn behind what the HTTP server had read already
	cc     *http2.ClientConn
	open   atomic.Int32    // browser connections, also those the router has not answered yet
	ending atomic.Int32    // browser connections the router is done with
	ctx    context.Context // done when the connection is closed
	cancel context.CancelFunc
	mu     sync.Mutex
	from   map[string]int // open by the browser's address
	closed atomic.Bool
	gone   func() // takes the link off its login; never called with Gate.mu held
}

func (k *link) Read(p []byte) (int, error)         { return k.r.Read(p) }
func (k *link) Write(p []byte) (int, error)        { return k.conn.Write(p) }
func (k *link) LocalAddr() net.Addr                { return k.conn.LocalAddr() }
func (k *link) RemoteAddr() net.Addr               { return k.conn.RemoteAddr() }
func (k *link) SetDeadline(t time.Time) error      { return k.conn.SetDeadline(t) }
func (k *link) SetReadDeadline(t time.Time) error  { return k.conn.SetReadDeadline(t) }
func (k *link) SetWriteDeadline(t time.Time) error { return k.conn.SetWriteDeadline(t) }

func (k *link) Close() error {
	k.close()
	return nil
}

// close ends the connection and every stream on it. It does not wait: a TLS close may block on a router that stopped
// reading, and Gate.mu may be held.
func (k *link) close() {
	if k.closed.Swap(true) {
		return
	}
	k.cancel()
	go func() {
		k.gone()
		if c, ok := k.conn.(interface{ NetConn() net.Conn }); ok {
			_ = c.NetConn().Close()
		}
		_ = k.conn.Close()
	}()
}

// enter counts a browser connection from an address, unless it has its share already.
func (k *link) enter(from string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.from[from] >= browsersEach {
		return false
	}
	k.from[from]++
	return true
}

func (k *link) leave(from string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.from[from]--; k.from[from] == 0 {
		delete(k.from, from)
	}
}

// source is what a browser is told from another by: its address, an IPv6 one by its /64.
func source(addr net.Addr) string {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return addr.String()
	}
	a := ap.Addr().Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

// Serve hands the browsers' connections of ln, a route of a front, to the routers they name, until ln is closed. One whose
// router is not here, or does not take it, goes to divert (the node's site), and is closed when that does not take it either.
func (g *Gate) Serve(ln net.Listener, divert func(net.Conn) bool) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return // a route's Accept fails only when it is closed
		}
		go func() {
			if !g.carry(conn, front.ServerName(conn)) && !divert(conn) {
				_ = conn.Close()
			}
		}()
	}
}

// carry runs one browser connection; false says nothing of it was read and it is still the caller's.
func (g *Gate) carry(conn net.Conn, name string) bool {
	g.mu.Lock()
	l := g.logins[name]
	var k *link
	if l != nil {
		k = l.link
	}
	g.mu.Unlock()
	if k == nil {
		return false
	}
	ctx, cancel := context.WithCancel(k.ctx)
	defer cancel()
	pr, body := io.Pipe()
	up := &upload{PipeReader: pr, over: make(chan struct{})}
	req, err := http.NewRequestWithContext(ctx, http.MethodConnect, "https://"+name+":443", up)
	from := g.source(conn.RemoteAddr())
	if err != nil || !k.enter(from) {
		return false
	}
	leave := sync.OnceFunc(func() { k.leave(from) })
	defer leave()
	if ok, _ := g.rate.Allow(from); !ok {
		return false
	}
	free := sync.OnceFunc(func() { k.open.Add(-1) })
	defer free()
	if k.open.Add(1) > maxBrowsers || !k.cc.ReserveNewRequest() {
		return false
	}
	late := time.AfterFunc(g.timing.open, func() { cancel(); _ = body.CloseWithError(context.DeadlineExceeded) })
	resp, err := k.cc.RoundTrip(req)
	if err != nil {
		late.Stop()
		return false
	}
	if !late.Stop() || resp.StatusCode != http.StatusOK {
		_ = body.CloseWithError(errRefused)
		_ = resp.Body.Close()
		return false
	}
	g.browsers.Add(1)
	defer g.browsers.Add(-1)

	// Cancelling the context alone does not reach a stream whose body is still being sent: the body has to fail.
	abort := func(err error) {
		_ = body.CloseWithError(err)
		_ = resp.Body.Close()
		_ = conn.Close()
	}
	idle := time.AfterFunc(g.timing.idle, func() { abort(errIdle) })
	defer idle.Stop()
	// The transport ends the streams of a router that is gone, but a browser that does not read holds the copy to it. One
	// that reads still gets the end of an answer the router had finished.
	defer context.AfterFunc(k.ctx, func() { _ = conn.SetWriteDeadline(time.Now().Add(g.timing.lastBytes)) })()

	// The router is done with this browser: its place is free, whether the browser reads its last bytes or not.
	finished := false
	finish := sync.OnceValue(func() bool {
		finished = true
		leave()
		free()
		return k.ending.Add(1) <= maxEnding
	})
	down := &download{body: resp.Body}
	// The copy to a browser that does not read never comes to the end of the router's stream, so the end is watched for too.
	returned, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-up.over:
			down.drain() // before another browser has the place: what waits for this one takes of the window they share
			rest := g.timing.write
			if !finish() {
				rest = g.timing.lastBytes
			}
			if k.ctx.Err() == nil { // a router that is gone has set less
				_ = conn.SetWriteDeadline(time.Now().Add(rest))
			}
		case <-returned:
		}
	}()
	defer func() {
		close(returned)
		<-watched
		if finished {
			k.ending.Add(-1)
		}
	}()

	var total atomic.Int64
	count := func(n int) error {
		idle.Reset(g.timing.idle)
		if total.Add(int64(n)) > g.maxBytes {
			return errTooMuch
		}
		return nil
	}
	sent := make(chan struct{})
	go func() { // browser to router
		defer close(sent)
		if err := pipe(body, conn, count); err != nil {
			_ = body.CloseWithError(err)
			return
		}
		_ = body.Close() // the router may still send
	}()
	if err := pipe(conn, down, count); err != nil {
		abort(err)
		<-sent
		return true
	}
	// The router ended the stream, which ends both ways. Closing with the browser's bytes unread would reset the connection
	// and could take the router's last bytes with it.
	_ = resp.Body.Close()
	if !finish() { // a crowd that does not close gets no such time
		_ = body.CloseWithError(errRefused)
		_ = conn.Close()
		<-sent
		return true
	}
	if c, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(g.timing.lastBytes))
	_ = body.CloseWithError(errRefused)
	<-sent
	_, _ = io.Copy(io.Discard, conn)
	_ = conn.Close()
	return true
}

var (
	errRefused = errors.New("routergate: the router took no more")
	errIdle    = errors.New("routergate: idle")
	errTooMuch = errors.New("routergate: the connection carried too much")
)

// upload is what the browser sends, as the body of the stream's request. The transport closes it when the stream is over both ways, or
// the router gave it up.
type upload struct {
	*io.PipeReader
	once sync.Once
	over chan struct{}
}

func (u *upload) Close() error {
	u.once.Do(func() { close(u.over) })
	return u.PipeReader.Close()
}

// download is what the router sends to a browser.
type download struct {
	mu   sync.Mutex
	body io.Reader
}

func (d *download) Read(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.body.Read(p)
}

// drain takes the rest of a stream that is over, at most a streamWindow, off the router's connection.
func (d *download) drain() {
	d.mu.Lock()
	defer d.mu.Unlock()
	rest, err := io.ReadAll(d.body)
	if err == nil {
		err = io.EOF
	}
	d.body = io.MultiReader(bytes.NewReader(rest), failed{err})
}

// failed is a reader at its end, with the reason.
type failed struct{ error }

func (f failed) Read([]byte) (int, error) { return 0, f.error }

// pipe copies until src ends; count sees every chunk and can stop it.
func pipe(dst io.Writer, src io.Reader, count func(int) error) error {
	buf := make([]byte, 16<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if err := count(n); err != nil {
				return err
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
