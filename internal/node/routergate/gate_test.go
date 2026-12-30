package routergate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
)

const (
	gateName = "gate.example.test"
	r1       = "r1.example.test"
	r2       = "r2.example.test"
	secret   = "/secret-path"
	tok1     = "token-of-the-first-router"
	tok2     = "token-of-the-second-router"
)

func cert(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// rig is a node: a front with the node's site as the default route, the gate's site and the routers' names.
type rig struct {
	t    *testing.T
	g    *Gate
	addr string
	now  atomic.Int64 // added to the clock, ns
	f    *front.Front
	// what a router announces as its limit of browsers
	streams uint32
	// the browsers' address, nil = each has its own
	visitor atomic.Pointer[string]
	seen    atomic.Uint32
}

func (r *rig) source(net.Addr) string {
	if v := r.visitor.Load(); v != nil {
		return *v
	}
	return fmt.Sprint(r.seen.Add(1))
}

func site(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, name) })
}

func newRig(t *testing.T, tune func(*timing)) *rig {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, addr: ln.Addr().String(), streams: maxBrowsers}
	r.g = New(func() time.Time { return time.Now().Add(time.Duration(r.now.Load())) })
	if tune != nil {
		tune(&r.g.timing)
	}
	f := front.New(ln, nil)
	r.f = f
	f.SetRoutes([]front.Route{{ID: "site", Names: []string{"site.example.test"}}, {ID: "gate", Names: []string{gateName}}, {ID: "routers", Names: []string{r1, r2}}}, "site")
	serve := func(route, name string, h http.Handler) {
		s := &http.Server{Handler: h, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
		if err := sitehttp.ConfigureSiteHTTP2(s); err != nil {
			t.Fatal(err)
		}
		go s.Serve(tls.NewListener(f.Listener(route), &tls.Config{Certificates: []tls.Certificate{cert(t, name)}, NextProtos: []string{"h2", "http/1.1"}}))
		t.Cleanup(func() { s.Close() })
	}
	serve("site", "site.example.test", site("the site"))
	serve("gate", gateName, r.g.Handler(site("the site")))
	r.g.source = r.source
	go r.g.Serve(f.Listener("routers"), f.Divert)
	t.Cleanup(func() { r.g.Close(); f.Close() })
	r.open(time.Hour)
	return r
}

func hash(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func (r *rig) open(d time.Duration) {
	r.g.Set(secret, []Login{{r1, hash(tok1), r.g.now().Add(d)}, {r2, hash(tok2), r.g.now().Add(d)}})
}

type prefixed struct {
	net.Conn
	r io.Reader
}

func (c prefixed) Read(p []byte) (int, error) { return c.r.Read(p) }

// stream is the router's end of one browser connection.
type stream struct {
	net.Conn
	r *http.Request
	w http.ResponseWriter
}

func (c stream) Read(p []byte) (int, error) { return c.r.Body.Read(p) }
func (c stream) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.w.(http.Flusher).Flush()
	return n, err
}
func (stream) Close() error                     { return nil }
func (stream) SetReadDeadline(time.Time) error  { return nil }
func (stream) SetWriteDeadline(time.Time) error { return nil }

// knock dials the gate as a router does.
func (r *rig) knock(path, token, name string) (net.Conn, *bufio.Reader, *http.Response) {
	r.t.Helper()
	c, err := tls.Dial("tcp", r.addr, &tls.Config{InsecureSkipVerify: true, ServerName: gateName, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS13})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\nAuthorization: Bearer %s\r\n%s: %s\r\n\r\n", path, gateName, Protocol, token, RouterHeader, name)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	return c, br, resp
}

// router connects a router that answers each browser with h. The channel is closed when its connection ends.
func (r *rig) router(name, token string, h http.HandlerFunc) (net.Conn, <-chan struct{}) {
	r.t.Helper()
	c, br, resp := r.knock(secret, token, name)
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Upgrade") != Protocol {
		r.t.Fatalf("the router was answered %d", resp.StatusCode)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		s := &http2.Server{MaxConcurrentStreams: r.streams, MaxUploadBufferPerStream: streamWindow, MaxUploadBufferPerConnection: linkWindow}
		s.ServeConn(prefixed{c, br}, &http2.ServeConnOpts{BaseConfig: &http.Server{ErrorLog: log.New(io.Discard, "", 0)}, Handler: h})
	}()
	r.wait("the router is connected", func() bool {
		r.g.mu.Lock()
		defer r.g.mu.Unlock()
		l := r.g.logins[name]
		return l != nil && l.link != nil && l.link.r != nil && l.link.conn.RemoteAddr().String() == c.LocalAddr().String()
	})
	return c, ended
}

func (r *rig) link(name string) *link {
	r.g.mu.Lock()
	defer r.g.mu.Unlock()
	return r.g.logins[name].link
}

// page is a router that ends the browser's TLS itself and echoes.
func page(t *testing.T, name string) http.HandlerFunc {
	crt := cert(t, name)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" || r.Method != http.MethodConnect || r.Host != name+":443" {
			w.WriteHeader(http.StatusMisdirectedRequest)
			return
		}
		w.(http.Flusher).Flush()
		c := tls.Server(stream{r: r, w: w}, &tls.Config{Certificates: []tls.Certificate{crt}})
		_, _ = io.Copy(c, c)
		_ = c.CloseWrite()
	}
}

// raw answers a browser without TLS: f gets the stream.
func raw(f func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.(http.Flusher).Flush(); f(w, r) }
}

func (r *rig) wait(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("still not: %s", what)
		}
	}
}

func (r *rig) ended(what string, ch <-chan struct{}) {
	r.t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		r.t.Fatalf("%s: still connected", what)
	}
}

// browser opens name and says whose certificate it met.
func (r *rig) browser(name string) (*tls.Conn, string) {
	r.t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", r.addr, &tls.Config{InsecureSkipVerify: true, ServerName: name})
	if err != nil {
		r.t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	r.t.Cleanup(func() { c.Close() })
	return c, c.ConnectionState().PeerCertificates[0].DNSNames[0]
}

// hello opens name with a bare ClientHello, for a router that speaks no TLS, and returns its bytes.
func (r *rig) hello(name string) (*net.TCPConn, []byte) {
	r.t.Helper()
	a, b := net.Pipe()
	go tls.Client(a, &tls.Config{ServerName: name, InsecureSkipVerify: true}).Handshake()
	buf := make([]byte, 4096)
	n, _ := b.Read(buf)
	a.Close()
	c, err := net.Dial("tcp", r.addr)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if _, err := c.Write(buf[:n]); err != nil {
		r.t.Fatal(err)
	}
	return c.(*net.TCPConn), buf[:n]
}

func (r *rig) wantSite(name string) {
	r.t.Helper()
	if _, who := r.browser(name); who != "site.example.test" {
		r.t.Fatalf("%s answered by %s, want the node's site", name, who)
	}
}

func echo(t *testing.T, c net.Conn, size int) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	go c.Write(data)
	got := make([]byte, size)
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("the bytes came back changed: %v", err)
	}
}

func TestTwoRoutersTwoBrowsers(t *testing.T) {
	r := newRig(t, nil)
	r.router(r1, tok1, page(t, r1))
	r.router(r2, tok2, page(t, r2))
	var conns []net.Conn
	for _, name := range []string{r1, r2, r1, r2} {
		c, who := r.browser(name)
		if who != name {
			t.Fatalf("%s answered by %s", name, who)
		}
		conns = append(conns, c)
	}
	if s := r.g.Stats(); s.Routers != 2 || s.Browsers != 4 || s.Refused != 0 {
		t.Fatalf("stats %+v", s)
	}
	for _, c := range conns {
		echo(t, c, 1<<20)
	}
	for _, c := range conns {
		c.Close()
	}
	r.wait("no browsers", func() bool { return r.g.Stats().Browsers == 0 })
}

func TestStrangersGetTheSite(t *testing.T) {
	r := newRig(t, nil)
	refused := uint64(0)
	for what, k := range map[string][3]string{
		"a wrong token":              {secret, "x" + tok1, r1},
		"no token":                   {secret, "", r1},
		"a wrong path":               {"/other", tok1, r1},
		"a query":                    {secret + "?a=1", tok1, r1},
		"another router's name":      {secret, tok1, r2},
		"a name nobody has":          {secret, tok1, "r3.example.test"},
		"the token's hash as itself": {secret, fmt.Sprintf("%x", hash(tok1)), r1},
	} {
		_, br, resp := r.knock(k[0], k[1], k[2])
		body, _ := io.ReadAll(io.LimitReader(br, 8))
		if resp.StatusCode != 200 || string(body) != "the site" {
			t.Errorf("%s: %d %q, want the site", what, resp.StatusCode, body)
		}
		refused++
		_ = resp
	}
	if s := r.g.Stats(); s.Refused != refused || s.Routers != 0 {
		t.Errorf("stats %+v, want %d refused", s, refused)
	}
	r.wantSite(r1) // its router is not here
	r.router(r1, tok1, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMisdirectedRequest) })
	r.wantSite(r1) // its router does not take the name
	r.wantSite(r2)
}

// A burst to the name of a router that is not here is answered whole, as one to an unknown name is.
func TestBurstWithoutTheRouterGetsTheSite(t *testing.T) {
	r := newRig(t, nil)
	var lost atomic.Int32
	for range 100 {
		var wg sync.WaitGroup
		for range 7 { // the site has a limit of its own for one address
			wg.Go(func() {
				c, err := tls.Dial("tcp", r.addr, &tls.Config{InsecureSkipVerify: true, ServerName: r1})
				if err != nil {
					lost.Add(1)
					return
				}
				c.Close()
			})
		}
		wg.Wait()
	}
	if n := lost.Load(); n != 0 {
		t.Errorf("%d of 700 were closed without an answer", n)
	}
}

// The authority's check of the router's name (TLS-ALPN-01) reaches the router: the certificate is made there.
func TestCertificateCheckReachesTheRouter(t *testing.T) {
	r := newRig(t, nil)
	crt := cert(t, "the-challenge.example.test")
	r.router(r1, tok1, raw(func(w http.ResponseWriter, q *http.Request) {
		c := tls.Server(stream{r: q, w: w}, &tls.Config{Certificates: []tls.Certificate{crt}, NextProtos: []string{"acme-tls/1"}})
		_ = c.Handshake()
	}))
	c, err := tls.Dial("tcp", r.addr, &tls.Config{InsecureSkipVerify: true, ServerName: r1, NextProtos: []string{"acme-tls/1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if st := c.ConnectionState(); st.NegotiatedProtocol != "acme-tls/1" || st.PeerCertificates[0].DNSNames[0] != "the-challenge.example.test" {
		t.Errorf("%q from %v", st.NegotiatedProtocol, st.PeerCertificates[0].DNSNames)
	}
}

// The router ends its answer and leaves at once: a browser that is slow to read still gets all of it. A pipe has no buffer that
// would hide a loss.
func TestLastAnswerOutlivesTheRouter(t *testing.T) {
	r := newRig(t, nil)
	c, end := r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { w.Write(make([]byte, 30<<10)) }))
	k := r.link(r1)
	here, there := net.Pipe()
	go r.g.carry(there, r1)
	buf := make([]byte, 1)
	if _, err := io.ReadFull(here, buf); err != nil {
		t.Fatal(err)
	}
	r.wait("the stream ended", func() bool { return k.cc.State().StreamsActive == 0 })
	c.Close()
	r.ended("the router", end)
	<-k.ctx.Done()
	time.Sleep(100 * time.Millisecond)
	if n, err := io.Copy(io.Discard, here); err != nil || n != 30<<10-1 {
		t.Errorf("%d of %d bytes, %v", n+1, 30<<10, err)
	}
}

// The clock is put back after the end was set: the login still ends, later.
func TestLoginEndsAfterTheClockWentBack(t *testing.T) {
	r := newRig(t, nil)
	_, end := r.router(r1, tok1, page(t, r1))
	r.g.Set(secret, []Login{{r1, hash(tok1), r.g.now().Add(300 * time.Millisecond)}})
	r.now.Store(-int64(time.Second))
	r.ended("the router", end)
}

// A login that ends takes a browser that stopped reading with it at once, not when it has been idle for long enough.
func TestLoginEndTakesAnUnreadBrowser(t *testing.T) {
	r := newRig(t, nil)
	r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { w.Write(make([]byte, 32<<20)) }))
	r.hello(r1)
	r.wait("a browser", func() bool { return r.g.Stats().Browsers == 1 })
	time.Sleep(300 * time.Millisecond) // its socket fills
	r.g.Keep(nil)
	r.wait("no browsers", func() bool { return r.g.Stats().Browsers == 0 })
}

func TestLoginEnds(t *testing.T) {
	for what, end := range map[string]func(r *rig){
		"gone from the settings": func(r *rig) { r.g.Set(secret, []Login{{r2, hash(tok2), r.g.now().Add(time.Hour)}}) },
		"gone, before the rest":  func(r *rig) { r.g.Keep([]Login{{r2, hash(tok2), r.g.now().Add(time.Hour)}}) },
		"over, before the rest": func(r *rig) {
			r.g.Keep([]Login{{r1, hash(tok1), r.g.now().Add(-time.Second)}, {r2, hash(tok2), r.g.now().Add(time.Hour)}})
		},
		"over soon, before the rest": func(r *rig) {
			r.g.Keep([]Login{{r1, hash(tok1), r.g.now().Add(200 * time.Millisecond)}, {r2, hash(tok2), r.g.now().Add(time.Hour)}})
		},
		"another token": func(r *rig) {
			r.g.Set(secret, []Login{{r1, hash("new"), r.g.now().Add(time.Hour)}, {r2, hash(tok2), r.g.now().Add(time.Hour)}})
		},
		"its time": func(r *rig) {
			r.g.Set(secret, []Login{{r1, hash(tok1), r.g.now().Add(100 * time.Millisecond)}, {r2, hash(tok2), r.g.now().Add(time.Hour)}})
		},
	} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t, nil)
			_, end1 := r.router(r1, tok1, page(t, r1))
			r.router(r2, tok2, page(t, r2))
			c1, _ := r.browser(r1)
			c2, _ := r.browser(r2)
			go func() { // the cut comes in the middle of a transfer
				b := make([]byte, 32<<10)
				for {
					if _, err := c1.Write(b); err != nil {
						return
					}
				}
			}()
			end(r)
			r.ended("the router", end1)
			var late net.Error
			if _, err := io.Copy(io.Discard, c1); errors.As(err, &late) && late.Timeout() {
				t.Error("the browser is still connected")
			}
			echo(t, c2, 64<<10) // the neighbour does not notice
			if _, _, resp := r.knock(secret, tok1, r1); resp.StatusCode != 200 {
				t.Errorf("the router is let in again: %d", resp.StatusCode)
			}
			r.wantSite(r1)
		})
	}
}

// The clock of the panel decides, also when nothing calls the gate at that moment.
func TestExpiredLoginIsRefusedByTheClock(t *testing.T) {
	r := newRig(t, nil)
	r.now.Store(int64(2 * time.Hour))
	if _, _, resp := r.knock(secret, tok1, r1); resp.StatusCode != 200 {
		t.Fatalf("an expired login is let in: %d", resp.StatusCode)
	}
}

func TestKeepAddsNothing(t *testing.T) {
	r := newRig(t, nil)
	r.g.Set(secret, nil)
	r.g.Keep([]Login{{r1, hash(tok1), r.g.now().Add(time.Hour)}})
	if _, _, resp := r.knock(secret, tok1, r1); resp.StatusCode != 200 {
		t.Fatalf("let in: %d", resp.StatusCode)
	}
}

func TestSetKeepsWhatStays(t *testing.T) {
	r := newRig(t, nil)
	r.router(r1, tok1, page(t, r1))
	c, _ := r.browser(r1)
	r.open(2 * time.Hour)
	r.g.Set(secret, []Login{{r1, hash(tok1), r.g.now().Add(time.Hour)}})
	echo(t, c, 64<<10)
}

func TestSecondConnectionReplacesTheFirst(t *testing.T) {
	r := newRig(t, nil)
	_, first := r.router(r1, tok1, page(t, r1))
	r.router(r1, tok1, page(t, r1))
	r.ended("the first connection", first)
	c, who := r.browser(r1)
	if who != r1 {
		t.Fatalf("answered by %s", who)
	}
	echo(t, c, 1000)
	if n := r.g.Stats().Routers; n != 1 {
		t.Fatalf("%d routers", n)
	}
}

func TestRouterDrops(t *testing.T) {
	r := newRig(t, nil)
	link, _ := r.router(r1, tok1, page(t, r1))
	c, _ := r.browser(r1)
	link.Close()
	var late net.Error
	if _, err := io.ReadAll(c); errors.As(err, &late) && late.Timeout() {
		t.Error("the browser is still connected")
	}
	r.wait("no routers", func() bool { return r.g.Stats().Routers == 0 })
	r.wantSite(r1)
}

func TestEndsOfAStream(t *testing.T) {
	t.Run("the browser ends, the router still sends", func(t *testing.T) {
		r := newRig(t, nil)
		r.router(r1, tok1, raw(func(w http.ResponseWriter, q *http.Request) {
			b, err := io.ReadAll(q.Body)
			fmt.Fprintf(w, "%d bytes, %v", len(b), err)
		}))
		c, sent := r.hello(r1)
		c.CloseWrite()
		if b, err := io.ReadAll(c); err != nil || string(b) != fmt.Sprintf("%d bytes, <nil>", len(sent)) {
			t.Fatalf("%q %v", b, err)
		}
	})
	t.Run("the router ends, the browser still sends", func(t *testing.T) {
		r := newRig(t, nil)
		r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "bye") }))
		c, _ := r.hello(r1)
		go c.Write(make([]byte, 8<<20))
		time.Sleep(300 * time.Millisecond) // a reset would take the answer from the browser's socket
		if b, err := io.ReadAll(c); err != nil || string(b) != "bye" {
			t.Fatalf("%q %v", b, err)
		}
	})
	t.Run("the browser aborts", func(t *testing.T) {
		r := newRig(t, nil)
		seen := make(chan error, 1)
		r.router(r1, tok1, raw(func(_ http.ResponseWriter, q *http.Request) { _, err := io.ReadAll(q.Body); seen <- err }))
		c, _ := r.hello(r1)
		r.wait("a browser", func() bool { return r.g.Stats().Browsers == 1 })
		c.SetLinger(0)
		c.Close()
		select {
		case err := <-seen:
			var se http2.StreamError
			if !errors.As(err, &se) {
				t.Fatalf("the router sees %v, want a reset", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the router is not told")
		}
	})
	t.Run("the router aborts", func(t *testing.T) {
		r := newRig(t, nil)
		r.router(r1, tok1, raw(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
		c, _ := r.hello(r1)
		_, _ = io.ReadAll(c)
		r.wait("no browsers", func() bool { return r.g.Stats().Browsers == 0 })
	})
}

// Browsers that stopped reading must not hold up another one of the same router.
func TestUnreadBrowsersDoNotBlockAnother(t *testing.T) {
	r := newRig(t, nil)
	var big atomic.Bool
	big.Store(true)
	r.router(r1, tok1, raw(func(w http.ResponseWriter, q *http.Request) {
		if big.Load() {
			w.Write(make([]byte, 32<<20))
			return
		}
		fmt.Fprint(w, "through")
	}))
	for range maxBrowsers - 1 {
		r.hello(r1)
	}
	r.wait("all but one", func() bool { return r.g.Stats().Browsers == maxBrowsers-1 })
	time.Sleep(500 * time.Millisecond) // the windows and the sockets fill
	big.Store(false)
	c, _ := r.hello(r1)
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(c); err != nil || string(b) != "through" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestRouterLimitsItsBrowsers(t *testing.T) {
	r := newRig(t, nil)
	r.streams = 8
	r.router(r1, tok1, page(t, r1))
	for range r.streams {
		if _, who := r.browser(r1); who != r1 {
			t.Fatalf("answered by %s", who)
		}
	}
	r.wantSite(r1)
}

// silent is a router that was let in and says nothing.
func TestSilentRouterIsDropped(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.ping = 200 * time.Millisecond; tm.open = 300 * time.Millisecond })
	c, br, resp := r.knock(secret, tok1, r1)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatal(resp.StatusCode)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, br); errors.Is(err, context.DeadlineExceeded) || err != nil && strings.Contains(err.Error(), "timeout") {
		t.Fatal("still connected")
	}
	r.wait("no routers", func() bool { return r.g.Stats().Routers == 0 })
}

func TestRouterThatStoppedReadingIsDropped(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.write = 1500 * time.Millisecond })
	link, br, resp := r.knock(secret, tok1, r1)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatal(resp.StatusCode)
	}
	if _, err := io.ReadFull(br, make([]byte, len(http2.ClientPreface))); err != nil {
		t.Fatal(err)
	}
	fr := http2.NewFramer(link, br)
	_ = fr.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 1 << 30})
	_ = fr.WriteWindowUpdate(0, 1<<30)
	r.wait("the router is connected", func() bool { return r.g.Stats().Routers == 1 })
	c, _ := r.hello(r1)
	for {
		f, err := fr.ReadFrame()
		if err != nil {
			t.Fatal(err)
		}
		if h, ok := f.(*http2.HeadersFrame); ok { // answered with 200, and from here on nothing more is read
			_ = fr.WriteHeaders(http2.HeadersFrameParam{StreamID: h.StreamID, EndHeaders: true, BlockFragment: []byte{0x88}})
			break
		}
	}
	go c.Write(make([]byte, 64<<20))
	r.wait("a browser", func() bool { return r.g.Stats().Browsers == 1 })
	r.wait("no routers", func() bool { return r.g.Stats().Routers == 0 })
}

func TestIdleBrowserIsClosed(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.idle = 2 * time.Second })
	r.router(r1, tok1, page(t, r1))
	c, _ := r.browser(r1)
	for range 5 { // bytes keep it
		time.Sleep(500 * time.Millisecond)
		echo(t, c, 10)
	}
	start := time.Now()
	_, _ = io.ReadAll(c)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("closed after %v", d)
	}
}

// One browser connection that carries too much is closed alone: a stranger must not use up the owner's login.
func TestBrowserCarriesOnlySoMuch(t *testing.T) {
	r := newRig(t, nil)
	r.g.maxBytes = 1 << 20
	r.router(r1, tok1, page(t, r1))
	stranger, _ := r.browser(r1)
	owner, _ := r.browser(r1)
	go stranger.Write(make([]byte, 4<<20))
	var late net.Error
	if n, err := io.Copy(io.Discard, stranger); n >= 4<<20 || errors.As(err, &late) && late.Timeout() {
		t.Errorf("%d bytes came back, %v", n, err)
	}
	echo(t, owner, 1000)
	next, who := r.browser(r1)
	if who != r1 {
		t.Fatalf("answered by %s", who)
	}
	echo(t, next, 1000)
}

// The node's own limit holds, also when the router announces none.
func TestBrowsersOfOneRouterAreLimited(t *testing.T) {
	r := newRig(t, nil)
	hold := make(chan struct{})
	r.streams = 250
	var asked atomic.Int32
	r.router(r1, tok1, func(w http.ResponseWriter, q *http.Request) {
		asked.Add(1)
		select {
		case <-hold:
		case <-q.Context().Done():
			return
		}
		w.(http.Flusher).Flush()
		_, _ = io.ReadAll(q.Body)
	})
	var open []net.Conn
	for i := range 3 * maxBrowsers {
		c, _ := r.hello(r1)
		open = append(open, c)
		if i == maxBrowsers-1 { // these are the router's, so which ones are is known
			r.wait("the first are with the router", func() bool { return asked.Load() == maxBrowsers })
		}
	}
	r.wait("the site has the rest", func() bool { return r.f.Stats().Diverted == 2*maxBrowsers })
	close(hold)
	r.wait("the router has its share", func() bool { return r.g.Stats().Browsers == maxBrowsers })
	for range 3 { // one that ends makes room
		open[0].Close()
		open = open[1:]
		r.wait("one less", func() bool { return r.link(r1).open.Load() < maxBrowsers && r.g.Stats().Browsers < maxBrowsers })
		c, _ := r.hello(r1)
		open = append(open, c)
		r.wait("as many again", func() bool { return r.g.Stats().Browsers == maxBrowsers })
	}
}

func TestSource(t *testing.T) {
	for addr, want := range map[string]string{
		"203.0.113.5:80": "203.0.113.5", "[::ffff:203.0.113.5]:80": "203.0.113.5", "[2001:db8::1]:1": "2001:db8::/64", "[2001:db8::2]:9": "2001:db8::/64",
	} {
		a, err := net.ResolveTCPAddr("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		if got := source(a); got != want {
			t.Errorf("%s is %s, want %s", addr, got, want)
		}
	}
}

// One address gets its share of a router and no more; another one still gets in.
func TestOneAddressGetsItsShare(t *testing.T) {
	r := newRig(t, nil)
	r.router(r1, tok1, page(t, r1))
	r.router(r2, tok2, page(t, r2))
	as := func(v string) { r.visitor.Store(&v) }
	as("a visitor")
	var last *tls.Conn
	for range browsersEach {
		c, who := r.browser(r1)
		if who != r1 {
			t.Fatalf("answered by %s", who)
		}
		last = c
	}
	r.wantSite(r1)
	if _, who := r.browser(r2); who != r2 {
		t.Errorf("the other router: answered by %s", who)
	}
	as("another")
	if _, who := r.browser(r1); who != r1 {
		t.Errorf("another address: answered by %s", who)
	}
	as("a visitor")
	last.Close()
	r.wait("room again", func() bool {
		k := r.link(r1)
		k.mu.Lock()
		defer k.mu.Unlock()
		return k.from["a visitor"] < browsersEach
	})
	if _, who := r.browser(r1); who != r1 {
		t.Errorf("after one ended: answered by %s", who)
	}
}

// A browser the router is done with has a few seconds to take the last bytes. It holds no place meanwhile, neither its address's nor
// the router's: else a few strangers who never close would keep the owner out.
func TestAnAnsweredBrowserHoldsNoPlace(t *testing.T) {
	for what, c := range map[string]struct {
		visitor string // "" = each browser has its own address
		places  int
	}{"of one address": {"a visitor", browsersEach}, "of the router": {"", maxBrowsers}} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t, func(tm *timing) { tm.lastBytes = time.Minute })
			if c.visitor != "" {
				r.visitor.Store(&c.visitor)
			}
			r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "bye") }))
			for i := range c.places + 1 {
				c, _ := r.hello(r1) // stays open to the end of the test
				if b, err := io.ReadAll(c); err != nil || string(b) != "bye" {
					t.Fatalf("browser %d: %q %v", i+1, b, err)
				}
			}
			if n := r.link(r1).open.Load(); n != 0 {
				t.Errorf("%d places are taken", n)
			}
		})
	}
}

var floodPiece = make([]byte, 32<<10)

// flood is a router that sends more than any socket holds, until stop; asked counts its browsers, and sent the bytes that went out.
func flood(asked *atomic.Int32, sent *atomic.Int64, stop <-chan struct{}) http.HandlerFunc {
	return raw(func(w http.ResponseWriter, q *http.Request) {
		rc := http.NewResponseController(w)
		asked.Add(1)
		go func() {
			select {
			case <-stop:
				_ = rc.SetWriteDeadline(time.Now())
			case <-q.Context().Done():
			}
		}()
		for range 1024 {
			n, err := w.Write(floodPiece)
			if sent.Add(int64(n)); err != nil {
				break
			}
		}
		panic(http.ErrAbortHandler)
	})
}

// full waits until nothing more goes out: the windows and the sockets are full.
func (r *rig) full(sent *atomic.Int64) {
	r.t.Helper()
	last, since := int64(0), time.Now()
	r.wait("the windows and the sockets are full", func() bool {
		if n := sent.Load(); n != last {
			last, since = n, time.Now()
		}
		return last > 0 && time.Since(since) >= 500*time.Millisecond
	})
}

// Nor does one that never read its answer: the copy to its full socket does not come to the end of the router's stream.
func TestAnUnreadBrowserHoldsNoPlace(t *testing.T) {
	for what, half := range map[string]bool{"a browser": false, "one that sent its end": true} {
		t.Run(what, func(t *testing.T) {
			r := newRig(t, func(tm *timing) { tm.write = 3 * time.Second })
			var asked atomic.Int32
			var sent atomic.Int64
			stop := make(chan struct{})
			r.router(r1, tok1, flood(&asked, &sent, stop))
			for range maxBrowsers {
				c, _ := r.hello(r1) // stays open and reads nothing
				if half {
					_ = c.CloseWrite()
				}
			}
			r.wait("all are with the router", func() bool { return asked.Load() == maxBrowsers })
			r.full(&sent)
			k := r.link(r1)
			if n := k.open.Load(); n != maxBrowsers {
				t.Fatalf("%d places are taken before the end", n)
			}
			close(stop)
			r.wait("the places are free", func() bool { return k.open.Load() == 0 && k.ending.Load() == maxBrowsers })
			r.wait("they are closed", func() bool { return k.ending.Load() == 0 && r.g.Stats().Browsers == 0 })
		})
	}
}

// What waits for browsers that stopped reading does not stay on the router's connection once their streams are over: there may be
// more of them than places, and the others need the connection's window, a page that is open already as well as the next one.
func TestUnreadLastBytesDoNotBlockTheOthers(t *testing.T) {
	// none of the browsers that stopped reading is closed meanwhile
	r := newRig(t, func(tm *timing) { tm.write = time.Minute })
	const size = 256 << 10 // several windows of a stream
	page := bytes.Repeat([]byte("p"), size)
	var asked atomic.Int32
	var sent atomic.Int64
	var mode atomic.Pointer[http.HandlerFunc]
	set := func(h http.HandlerFunc) { mode.Store(&h) }
	r.router(r1, tok1, func(w http.ResponseWriter, q *http.Request) { (*mode.Load())(w, q) })
	k := r.link(r1)

	more := make(chan struct{})
	set(raw(func(w http.ResponseWriter, q *http.Request) {
		fmt.Fprint(w, "open")
		w.(http.Flusher).Flush()
		select {
		case <-more:
			_, _ = w.Write(page)
		case <-q.Context().Done():
		}
	}))
	open, _ := r.hello(r1)
	_ = open.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b := make([]byte, 4); !readsFull(open, b) || string(b) != "open" {
		t.Fatalf("the open page: %q", b)
	}

	const others = maxBrowsers - 1
	for round := range 3 {
		end := make(chan struct{})
		set(flood(&asked, &sent, end))
		for range others {
			r.hello(r1) // stays open and reads nothing
		}
		r.wait("all are with the router", func() bool { return asked.Load() == int32(others*(round+1)) })
		r.full(&sent)
		close(end)
		// each still has bytes it did not read: with one that got all of them the reads below would prove nothing
		r.wait("their places are free and they wait", func() bool { return k.open.Load() == 1 && k.ending.Load() == int32(others*(round+1)) })
	}

	set(raw(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(page) }))
	next, _ := r.hello(r1)
	_ = next.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(next); err != nil || !bytes.Equal(b, page) {
		t.Errorf("the next browser: %d bytes of %d, %v", len(b), size, err)
	}
	close(more)
	_ = open.SetReadDeadline(time.Now().Add(5 * time.Second))
	if b, err := io.ReadAll(open); err != nil || !bytes.Equal(b, page) {
		t.Errorf("the page that was open: %d bytes of %d, %v", len(b), size, err)
	}
}

func readsFull(r io.Reader, b []byte) bool { _, err := io.ReadFull(r, b); return err == nil }

// With a crowd of such browsers the next one gets less time.
func TestAnUnreadBrowserOfACrowdIsClosedSoon(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.lastBytes = 500 * time.Millisecond })
	var asked atomic.Int32
	var sent atomic.Int64
	stop := make(chan struct{})
	r.router(r1, tok1, flood(&asked, &sent, stop))
	r.link(r1).ending.Store(maxEnding)
	r.hello(r1)
	r.wait("it is with the router", func() bool { return asked.Load() == 1 && r.g.Stats().Browsers == 1 })
	r.full(&sent)
	close(stop)
	r.wait("it is closed", func() bool { return r.g.Stats().Browsers == 0 })
}

// One that sent its end and reads keeps its place for as long as the router sends, and gets each piece when it is sent.
func TestABrowserThatEndedStillReads(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.lastBytes, tm.write = 500*time.Millisecond, 500*time.Millisecond })
	got := make(chan struct{}, 8) // a stream that is cut short must not hold the test
	r.router(r1, tok1, raw(func(w http.ResponseWriter, q *http.Request) {
		_, _ = io.Copy(io.Discard, q.Body)
		for range 8 {
			fmt.Fprint(w, "word ")
			w.(http.Flusher).Flush()
			select {
			case <-got:
			case <-q.Context().Done():
				return
			}
		}
	}))
	c, _ := r.hello(r1)
	_ = c.CloseWrite()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	word := make([]byte, 5)
	for i := range 8 {
		if _, err := io.ReadFull(c, word); err != nil {
			t.Fatalf("word %d: %v", i+1, err)
		}
		if k := r.link(r1); k.open.Load() != 1 || k.ending.Load() != 0 {
			t.Errorf("%d places, %d ending", k.open.Load(), k.ending.Load())
		}
		time.Sleep(200 * time.Millisecond)
		got <- struct{}{}
	}
	if b, err := io.ReadAll(c); err != nil || len(b) != 0 {
		t.Errorf("after the end: %q %v", b, err)
	}
}

// Browsers that never close after their answer do not pile up either: past maxEnding of them one is closed at once.
func TestAnsweredBrowsersDoNotPileUp(t *testing.T) {
	r := newRig(t, func(tm *timing) { tm.lastBytes = time.Minute })
	r.router(r1, tok1, raw(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "bye") }))
	for i := range maxEnding + 3 {
		c, _ := r.hello(r1) // stays open to the end of the test
		if b, err := io.ReadAll(c); i < maxEnding && (err != nil || string(b) != "bye") {
			t.Fatalf("browser %d: %q %v", i+1, b, err)
		}
	}
	r.wait("the ones past the limit are closed", func() bool { return r.g.Stats().Browsers == maxEnding && r.link(r1).ending.Load() == maxEnding })
}

// One address that opens and closes without end is stopped too.
func TestOneAddressOpensOnlySoOften(t *testing.T) {
	r := newRig(t, nil)
	r.g.rate.Now = func() time.Time { return time.Unix(1, 0) }
	r.router(r1, tok1, page(t, r1))
	v := "a visitor"
	r.visitor.Store(&v)
	for i := range browserBurst {
		c, who := r.browser(r1)
		if who != r1 {
			t.Fatalf("connection %d answered by %s", i, who)
		}
		c.Close()
		r.wait("it ended", func() bool { return r.g.Stats().Browsers == 0 })
	}
	r.wantSite(r1)
	r.g.rate.Now = func() time.Time { return time.Unix(3, 0) }
	if _, who := r.browser(r1); who != r1 {
		t.Errorf("later: answered by %s", who)
	}
}
