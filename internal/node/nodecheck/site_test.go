package nodecheck

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// siteWorld is the web the site check runs in: one TLS server that stands for every site (the Host header says which), a resolver
// seam that gives each name an address of its own, and a dial seam that does what the test says for that address. Every request
// of the run goes through the seams, so a test sees what was asked of the resolver and how many connections were made.
type siteWorld struct {
	t    *testing.T
	srv  *httptest.Server
	pool *x509.CertPool

	mu       sync.Mutex
	pages    map[string]http.HandlerFunc // host -> page
	ip       map[string]netip.Addr       // host -> its address
	dnsErr   map[string]bool
	behave   map[netip.Addr]string // address -> refuse | timeout | close
	resolved []string              // the hosts the resolver was asked for, in order
	networks []string              // the network of every dial
	dials    map[netip.Addr]int
	hits     map[string]int // host -> requests the server saw
	inflight int
	peak     int
}

func newSiteWorld(t *testing.T) *siteWorld {
	t.Helper()
	cert, pool := siteCert(t, "*.example.com", "example.com")
	w := &siteWorld{t: t, pool: pool, pages: map[string]http.HandlerFunc{}, ip: map[string]netip.Addr{}, dnsErr: map[string]bool{},
		behave: map[netip.Addr]string{}, dials: map[netip.Addr]int{}, hits: map[string]int{}}
	w.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.hits[r.Host]++
		w.inflight++
		w.peak = max(w.peak, w.inflight)
		page := w.pages[r.Host]
		w.mu.Unlock()
		defer func() {
			w.mu.Lock()
			w.inflight--
			w.mu.Unlock()
		}()
		if page == nil {
			http.NotFound(rw, r)
			return
		}
		page(rw, r)
	}))
	w.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	w.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	w.srv.StartTLS()
	t.Cleanup(w.srv.Close)
	return w
}

// siteCert is a certificate of its own for the names, and the pool that trusts it.
func siteCert(t *testing.T, names ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// addr gives a host an address of its own on the loopback.
func (w *siteWorld) addr(host string) netip.Addr {
	w.mu.Lock()
	defer w.mu.Unlock()
	a, ok := w.ip[host]
	if !ok {
		a = netip.AddrFrom4([4]byte{127, 0, 9, byte(len(w.ip) + 1)})
		w.ip[host] = a
	}
	return a
}

func (w *siteWorld) page(host string, h http.HandlerFunc) {
	w.mu.Lock()
	w.pages[host] = h
	w.mu.Unlock()
}

func (w *siteWorld) text(host string, status int, body string) {
	w.page(host, func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(status)
		io.WriteString(rw, body)
	})
}

// stored replays a stored answer (the pages of internal/node/blockpage/testdata) for a host.
func (w *siteWorld) stored(host, name string) {
	raw, err := os.ReadFile(filepath.Join("..", "blockpage", "testdata", name))
	if err != nil {
		w.t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		w.t.Fatalf("%s: %v", name, err)
	}
	body, _ := io.ReadAll(resp.Body)
	w.page(host, func(rw http.ResponseWriter, _ *http.Request) {
		for k, v := range resp.Header {
			switch http.CanonicalHeaderKey(k) {
			case "Content-Length", "Transfer-Encoding", "Content-Encoding", "Connection":
				continue
			}
			rw.Header()[k] = v
		}
		rw.WriteHeader(resp.StatusCode)
		rw.Write(body)
	})
}

func (w *siteWorld) setBehave(host, how string) {
	a := w.addr(host)
	w.mu.Lock()
	w.behave[a] = how
	w.mu.Unlock()
}
func (w *siteWorld) failDNS(host string) { w.mu.Lock(); w.dnsErr[host] = true; w.mu.Unlock() }

func (w *siteWorld) options(family int, sites ...Site) SiteOptions {
	return SiteOptions{Family: family, Sites: sites, allowLocal: true, rootCAs: w.pool, Request: 3 * time.Second, Overall: 20 * time.Second, dialLimit: 100 * time.Millisecond,
		resolve: func(_ context.Context, network, host string) ([]netip.Addr, error) {
			w.mu.Lock()
			w.resolved = append(w.resolved, network+" "+host)
			bad := w.dnsErr[host]
			w.mu.Unlock()
			if bad {
				return nil, errors.New("no such host")
			}
			return []netip.Addr{w.addr(host)}, nil
		},
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, _ := net.SplitHostPort(addr)
			a := netip.MustParseAddr(host)
			w.mu.Lock()
			w.networks = append(w.networks, network)
			w.dials[a]++
			how := w.behave[a]
			w.mu.Unlock()
			switch how {
			case "refuse":
				return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("connection refused")}
			case "timeout":
				<-ctx.Done()
				return nil, ctx.Err()
			case "close":
				c1, c2 := net.Pipe()
				c2.Close()
				return c1, nil
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", w.srv.Listener.Addr().String()) // the one server, whatever the address
		}}
}

func (w *siteWorld) dialsOf(host string) int {
	a := w.addr(host)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dials[a]
}

func (w *siteWorld) hitsOf(host string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits[host]
}

var ctl = Site{ID: "ctl", Host: "ctl.example.com", Path: "/", Control: true}

func site(id string, markers ...string) Site {
	return Site{ID: id, Host: id + ".example.com", Path: "/", Markers: markers}
}

func (w *siteWorld) openControl() { w.text(ctl.Host, 200, "ok") }

func siteOf(res SiteResult, id string) SiteEntry {
	for _, e := range res.Sites {
		if e.ID == id {
			return e
		}
	}
	return SiteEntry{}
}

// Every layer of the ladder is told apart, and every site of the run fails alone: one run holds all of them at once.
func TestRunSitesEachLayerAndEachSiteFailsAlone(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.text("ok.example.com", 200, "hello")
	w.failDNS("dns.example.com")
	w.setBehave("refused.example.com", "refuse")
	w.setBehave("silent.example.com", "timeout")
	w.setBehave("reset.example.com", "close")
	w.text("status.example.com", 404, "no such page")
	w.text("geo.example.com", 200, "<h1>Sorry. This service isn't available in your region.</h1>")
	w.page("redir.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://landing.example.com/unavailable?cc=ru", http.StatusFound)
	})
	w.text("landing.example.com", 200, "a page")
	w.stored("legal.example.com", "legal_451.http")
	w.stored("cf1009.example.com", "cloudflare_1009_region.http")
	w.stored("akamai.example.com", "akamai_access_denied.http")
	w.stored("challenge.example.com", "cloudflare_challenge.http")
	w.stored("plain403.example.com", "plain_403_nginx.http")
	w.stored("busy503.example.com", "server_503.http")
	w.stored("limited.example.com", "cloudflare_1015_rate_limited.http")

	o := w.options(4, ctl, site("ok"), site("dns"), site("refused"), site("silent"), site("reset"), site("status"), site("geo", "not a phrase", "isn't available in your region"),
		site("redir", "/unavailable"), site("legal"), site("cf1009"), site("akamai"), site("challenge"), site("plain403"), site("busy503"), site("limited"))
	o.Request = 10 * time.Second
	res, err := RunSites(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]SiteEntry{
		"ctl":       {Layer: LayerOK, HTTP: 200, Marker: -1},
		"ok":        {Layer: LayerOK, HTTP: 200, Marker: -1},
		"dns":       {Layer: LayerDNSFail, Marker: -1},
		"refused":   {Layer: LayerTCPRefused, Marker: -1},
		"silent":    {Layer: LayerTCPTimeout, Marker: -1},
		"reset":     {Layer: LayerTLSReset, Marker: -1},
		"status":    {Layer: LayerHTTPStatus, HTTP: 404, Marker: -1},
		"geo":       {Layer: LayerBodyMarker, HTTP: 200, Marker: 1},
		"redir":     {Layer: LayerRedirectRegion, HTTP: 200, Marker: 0},
		"legal":     {Layer: LayerHTTPStatus, HTTP: 451, Marker: -1},
		"cf1009":    {Layer: LayerHTTPStatus, HTTP: 403, Marker: -1, Rule: "cloudflare_error"},
		"akamai":    {Layer: LayerHTTPStatus, HTTP: 403, Marker: -1, Rule: "akamai"},
		"challenge": {Layer: LayerHTTPStatus, HTTP: 403, Marker: -1, Challenge: true},
		"plain403":  {Layer: LayerHTTPStatus, HTTP: 403, Marker: -1},
		"busy503":   {Layer: LayerHTTPStatus, HTTP: 503, Marker: -1},
		"limited":   {Layer: LayerHTTPStatus, HTTP: 429, Marker: -1},
	}
	if len(res.Sites) != len(want) {
		t.Fatalf("%d sites in the answer, want %d: %+v", len(res.Sites), len(want), res.Sites)
	}
	for id, exp := range want {
		got := siteOf(res, id)
		got.MS = 0
		exp.ID = id
		if got != exp {
			t.Errorf("%s: %+v, want %+v", id, got, exp)
		}
	}
	if n := w.dialsOf("silent.example.com"); n != 2 {
		t.Errorf("a connection nobody answered was tried %d times, want 2 (one retry)", n)
	}
	if n := w.dialsOf("refused.example.com"); n != 1 {
		t.Errorf("a refused connection was tried %d times, want 1", n)
	}
	if n := w.hitsOf("ok.example.com"); n != 1 {
		t.Errorf("a site was asked %d times, want 1", n)
	}
}

// The handshake is made and no answer comes: no status, and not a block (the judge reads it as unknown).
func TestRunSitesAnAnswerThatNeverComesHasNoStatus(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.page("hang.example.com", func(rw http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	o := w.options(4, ctl, site("hang"))
	o.Request = 1500 * time.Millisecond
	res, err := RunSites(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if e := siteOf(res, "hang"); e.Layer != LayerHTTPStatus || e.HTTP != 0 || e.Marker != -1 || e.Rule != "" {
		t.Errorf("hang = %+v", e)
	}
}

// A certificate that is not for the name (or not trusted) is tls_cert, told from a handshake that did not finish.
func TestRunSitesBadCertificate(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.text("ok.example.com", 200, "hello")
	o := w.options(4, ctl, site("ok"), Site{ID: "name", Host: "name.example.org", Path: "/"})
	res, err := RunSites(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if e := siteOf(res, "name"); e.Layer != LayerTLSCert || e.HTTP != 0 {
		t.Errorf("a name the certificate is not for: %+v", e)
	}
	// a certificate nobody trusts: the control cannot open either, which is the answer of a node with no network
	o = w.options(4, ctl, site("ok"))
	o.rootCAs = x509.NewCertPool()
	if _, err := RunSites(context.Background(), o); !errors.Is(err, ErrControlFailed) {
		t.Errorf("no trusted certificate: %v", err)
	}
}

// A page that is not a block is not one whatever it says: a challenge, a redirect with no marker, a bare 403.
func TestRunSitesDoesNotCallAnAnswerABlock(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.stored("cf.example.com", "cloudflare_challenge.http")
	w.stored("plain.example.com", "plain_403_nginx.http")
	w.page("redir.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://login.example.com/start", http.StatusFound)
	})
	w.text("login.example.com", 200, "sign in")
	// two redirects: the second is not followed
	w.page("hop1.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://hop2.example.com/", http.StatusMovedPermanently)
	})
	w.page("hop2.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://login.example.com/unavailable", http.StatusMovedPermanently)
	})
	// a redirect to plain http is not followed either
	w.page("down.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "http://login.example.com/", http.StatusFound)
	})

	res, err := RunSites(context.Background(), w.options(4, ctl, site("cf", "not-in-the-page"), site("plain", "forbidden"), site("redir", "region"), site("hop1", "no-match"), site("down")))
	if err != nil {
		t.Fatal(err)
	}
	if e := siteOf(res, "cf"); !e.Challenge || e.Rule != "" || e.Marker != -1 || e.HTTP != 403 {
		t.Errorf("a challenge: %+v", e)
	}
	if e := siteOf(res, "plain"); e.Rule != "" || e.Marker != 0 { // the word is in the page; the judge decides (here a marker was given)
		t.Errorf("a bare 403: %+v", e)
	}
	if e := siteOf(res, "redir"); e.Layer != LayerOK || e.HTTP != 200 || e.Marker != -1 {
		t.Errorf("a redirect with no marker: %+v", e)
	}
	if e := siteOf(res, "hop1"); e.Layer != LayerOK || e.HTTP != 301 || e.Marker != -1 {
		t.Errorf("the second redirect: %+v", e)
	}
	if n := w.hitsOf("login.example.com"); n != 1 { // redir's; the second hop (and the plain http one) did not go on
		t.Errorf("login was asked %d times, want 1", n)
	}
	if e := siteOf(res, "down"); e.Layer != LayerOK || e.HTTP != 302 {
		t.Errorf("a redirect to http: %+v", e)
	}
}

// A marker that sits in the address the second redirect leads to is found there too (the Location of the answer that was not followed).
func TestRunSitesMarkerInTheLocationOfTheLastRedirect(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.page("hop1.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://hop2.example.com/", http.StatusMovedPermanently)
	})
	w.page("hop2.example.com", func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, "https://login.example.com/Not-Available", http.StatusMovedPermanently)
	})
	res, err := RunSites(context.Background(), w.options(4, ctl, site("hop1", "not-available")))
	if err != nil {
		t.Fatal(err)
	}
	if e := siteOf(res, "hop1"); e.Layer != LayerRedirectRegion || e.Marker != 0 || e.HTTP != 301 {
		t.Errorf("hop1 = %+v", e)
	}
}

// A name that leads to a private address is a stub of a resolver, and is never dialled.
func TestRunSitesStubAddressIsNotDialled(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.text("stub.example.com", 200, "hello")
	o := w.options(4, ctl, site("stub"))
	o.allowLocal = false
	o.resolve = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == ctl.Host {
			return []netip.Addr{netip.MustParseAddr("203.0.113.5")}, nil // public (a documentation address): dialled through the seam
		}
		return []netip.Addr{netip.MustParseAddr("192.168.1.1")}, nil
	}
	res, err := RunSites(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if e := siteOf(res, "stub"); e.Layer != LayerDNSStub {
		t.Errorf("stub = %+v", e)
	}
	if n := w.hitsOf("stub.example.com"); n != 0 {
		t.Errorf("the stub was asked %d times", n)
	}
	for _, a := range []string{"10.0.0.1", "100.64.0.1", "169.254.1.1", "127.0.0.1", "::1", "fe80::1", "fc00::1", "0.0.0.0"} {
		if publicAddr(netip.MustParseAddr(a)) {
			t.Errorf("%s is public", a)
		}
	}
}

// The controls go first. When none opens the answer is control_failed (no_ipv6 on a v6 run) and no other site is touched.
func TestRunSitesControlFailedLeavesTheRestAlone(t *testing.T) {
	for _, family := range []int{4, 6} {
		w := newSiteWorld(t)
		w.text("a.example.com", 200, "hello")
		w.text("b.example.com", 200, "hello")
		w.setBehave(ctl.Host, "refuse")
		c2 := Site{ID: "ctl2", Host: "ctl2.example.com", Path: "/", Control: true}
		w.failDNS(c2.Host)
		res, err := RunSites(context.Background(), w.options(family, ctl, c2, site("a"), site("b")))
		want := ErrControlFailed
		if family == 6 {
			want = ErrNoIPv6
		}
		if !errors.Is(err, want) || len(res.Sites) != 0 {
			t.Errorf("family %d: %v, %+v, want %v and nothing", family, err, res, want)
		}
		for _, h := range []string{"a.example.com", "b.example.com"} {
			if n := w.dialsOf(h); n != 0 {
				t.Errorf("family %d: %s was dialled %d times after the controls failed", family, h, n)
			}
			for _, r := range w.resolved {
				if strings.HasSuffix(r, " "+h) {
					t.Errorf("family %d: %s was resolved after the controls failed", family, h)
				}
			}
		}
	}
	// one control that opens is enough: the other may be shut
	w := newSiteWorld(t)
	w.openControl()
	w.text("a.example.com", 200, "hello")
	c2 := Site{ID: "ctl2", Host: "ctl2.example.com", Path: "/", Control: true}
	w.failDNS(c2.Host)
	res, err := RunSites(context.Background(), w.options(4, ctl, c2, site("a")))
	if err != nil || siteOf(res, "a").Layer != LayerOK || siteOf(res, "ctl2").Layer != LayerDNSFail {
		t.Errorf("one control open: %v, %+v", err, res)
	}
}

// A v6 run asks the resolver for IPv6 and dials tcp6 only; a v4 run the opposite. Nothing of the other family is asked.
func TestRunSitesFamilyIsOnlyTheRunsOwn(t *testing.T) {
	for family, want := range map[int][2]string{4: {"ip4", "tcp4"}, 6: {"ip6", "tcp6"}} {
		w := newSiteWorld(t)
		w.openControl()
		w.text("a.example.com", 200, "hello")
		if _, err := RunSites(context.Background(), w.options(family, ctl, site("a"))); err != nil {
			t.Fatal(err)
		}
		if len(w.resolved) != 2 || len(w.networks) != 2 {
			t.Fatalf("family %d: %d resolves, %d dials", family, len(w.resolved), len(w.networks))
		}
		for _, r := range w.resolved {
			if !strings.HasPrefix(r, want[0]+" ") {
				t.Errorf("family %d resolved %q", family, r)
			}
		}
		for _, n := range w.networks {
			if n != want[1] {
				t.Errorf("family %d dialled %q", family, n)
			}
		}
	}
}

// Four sites at a time, at most.
func TestRunSitesParallelism(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	var sites []Site
	sites = append(sites, ctl)
	for i := range 12 {
		id := fmt.Sprintf("s%d", i)
		sites = append(sites, site(id))
		w.page(id+".example.com", func(rw http.ResponseWriter, r *http.Request) {
			time.Sleep(40 * time.Millisecond)
			io.WriteString(rw, "ok")
		})
	}
	res, err := RunSites(context.Background(), w.options(4, sites...))
	if err != nil || len(res.Sites) != 13 {
		t.Fatalf("%v, %d sites", err, len(res.Sites))
	}
	if w.peak < 2 || w.peak > siteParallel {
		t.Errorf("%d requests at a time, want 2 to %d", w.peak, siteParallel)
	}
}

// The session ends in the middle of the run: no answer at all, not a half one.
func TestRunSitesCancelledRunHasNoResult(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	started := make(chan struct{})
	var once sync.Once
	w.page("slow.example.com", func(rw http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	})
	w.text("a.example.com", 200, "hello")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var res SiteResult
	var err error
	go func() {
		defer close(done)
		res, err = RunSites(ctx, w.options(4, ctl, site("a"), site("slow")))
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow site was never asked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not end with its session")
	}
	if !errors.Is(err, context.Canceled) || len(res.Sites) != 0 {
		t.Errorf("%v, %+v", err, res)
	}
	// a session that is over before the start asks nothing
	before := len(w.resolved)
	if _, err := RunSites(ctx, w.options(4, ctl, site("a"))); !errors.Is(err, context.Canceled) || len(w.resolved) != before {
		t.Errorf("a cancelled session: %v, %d new resolves", err, len(w.resolved)-before)
	}
}

// The run's own time is over: the sites that were done are the result, the others are not in it.
func TestRunSitesOverallTimeKeepsTheFinishedSites(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.text("fast.example.com", 200, "hello")
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		w.page(id+".example.com", func(rw http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	}
	o := w.options(4, ctl, site("fast"), site("h1"), site("h2"), site("h3"), site("h4"), site("h5"))
	o.Overall = 2 * time.Second
	o.Request = 30 * time.Second
	start := time.Now()
	res, err := RunSites(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 8*time.Second {
		t.Errorf("the run took %v for a limit of 2s", time.Since(start))
	}
	if siteOf(res, "fast").Layer != LayerOK || siteOf(res, "ctl").Layer != LayerOK {
		t.Errorf("the finished sites are missing: %+v", res.Sites)
	}
	for _, id := range []string{"h1", "h2", "h3", "h4", "h5"} {
		if siteOf(res, id).ID != "" {
			t.Errorf("%s was not finished and is in the answer: %+v", id, siteOf(res, id))
		}
	}
}

// A command the agent does not run is bad_params, and nothing is asked.
func TestRunSitesBadParams(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	good := site("a")
	many := []Site{ctl}
	for i := range maxSiteCount {
		many = append(many, Site{ID: fmt.Sprintf("s%d", i), Host: fmt.Sprintf("s%d.example.com", i), Path: "/"})
	}
	nine := good
	nine.Markers = make([]string, maxMarkers+1)
	for i := range nine.Markers {
		nine.Markers[i] = "x"
	}
	for name, tc := range map[string]struct {
		family int
		sites  []Site
	}{
		"family 0":          {0, []Site{ctl, good}},
		"family 5":          {5, []Site{ctl, good}},
		"no sites":          {4, nil},
		"no control":        {4, []Site{good}},
		"too many":          {4, many},
		"an ip literal":     {4, []Site{ctl, {ID: "ip", Host: "203.0.113.5", Path: "/"}}},
		"a v6 literal":      {4, []Site{ctl, {ID: "ip", Host: "2001:db8::1", Path: "/"}}},
		"a bracketed v6":    {4, []Site{ctl, {ID: "ip", Host: "[2001:db8::1]", Path: "/"}}},
		"a port":            {4, []Site{ctl, {ID: "p", Host: "a.example.com:8443", Path: "/"}}},
		"a one label name":  {4, []Site{ctl, {ID: "p", Host: "localhost", Path: "/"}}},
		"upper case":        {4, []Site{ctl, {ID: "p", Host: "A.example.com", Path: "/"}}},
		"a user in the url": {4, []Site{ctl, {ID: "p", Host: "u@a.example.com", Path: "/"}}},
		"a path with no /":  {4, []Site{ctl, {ID: "p", Host: "a.example.com", Path: "x"}}},
		"an empty path":     {4, []Site{ctl, {ID: "p", Host: "a.example.com"}}},
		"a path with space": {4, []Site{ctl, {ID: "p", Host: "a.example.com", Path: "/a b"}}},
		"a long path":       {4, []Site{ctl, {ID: "p", Host: "a.example.com", Path: "/" + strings.Repeat("a", maxPathBytes)}}},
		"a bad id":          {4, []Site{ctl, {ID: "Up", Host: "a.example.com", Path: "/"}}},
		"an empty id":       {4, []Site{ctl, {Host: "a.example.com", Path: "/"}}},
		"a long id":         {4, []Site{ctl, {ID: strings.Repeat("a", 33), Host: "a.example.com", Path: "/"}}},
		"the same id":       {4, []Site{ctl, good, good}},
		"nine markers":      {4, []Site{ctl, nine}},
		"a long marker":     {4, []Site{ctl, {ID: "m", Host: "a.example.com", Path: "/", Markers: []string{strings.Repeat("a", maxMarkerBytes+1)}}}},
		"an empty marker":   {4, []Site{ctl, {ID: "m", Host: "a.example.com", Path: "/", Markers: []string{""}}}},
	} {
		if _, err := RunSites(context.Background(), w.options(tc.family, tc.sites...)); !errors.Is(err, ErrBadParams) {
			t.Errorf("%s: %v, want bad_params", name, err)
		}
	}
	if len(w.resolved) != 0 {
		t.Errorf("a refused command asked the resolver %d times", len(w.resolved))
	}
	// the limits themselves are fine
	limit := good
	limit.Markers = make([]string, maxMarkers)
	for i := range limit.Markers {
		limit.Markers[i] = strings.Repeat("m", maxMarkerBytes)
	}
	w.text("a.example.com", 200, "hello")
	if _, err := RunSites(context.Background(), w.options(4, ctl, limit)); err != nil {
		t.Errorf("a command at the limits: %v", err)
	}
	if _, err := RunSites(context.Background(), w.options(4, many[:maxSiteCount]...)); err != nil {
		t.Errorf("40 sites: %v", err)
	}
}

// The answer is the ids of the command and words: no address of the node, of the resolver or of a site.
func TestRunSitesAnswerHasNoAddress(t *testing.T) {
	w := newSiteWorld(t)
	w.openControl()
	w.text("a.example.com", 200, "your address is 203.0.113.77")
	w.failDNS("b.example.com")
	res, err := RunSites(context.Background(), w.options(4, ctl, site("a", "203.0.113.77"), site("b")))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	for _, bad := range []string{"203.0.113", "127.0.", "::1", "example.com"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the answer holds %q: %s", bad, b)
		}
	}
	if e := siteOf(res, "a"); e.Marker != 0 || e.Layer != LayerBodyMarker {
		t.Errorf("a = %+v", e)
	}
}
