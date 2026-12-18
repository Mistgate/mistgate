package nodecheck

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWorld is a TLS server standing in for the sources and a dial seam that records the network of every dial.
type fakeWorld struct {
	srv      *httptest.Server
	mux      *http.ServeMux
	pool     *x509.CertPool
	mu       sync.Mutex
	networks []string
	hits     map[string]int
}

func newWorld(t *testing.T) *fakeWorld {
	t.Helper()
	w := &fakeWorld{mux: http.NewServeMux(), hits: map[string]int{}}
	w.srv = httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.hits[r.URL.Path]++
		w.mu.Unlock()
		w.mux.ServeHTTP(rw, r)
	}))
	t.Cleanup(w.srv.Close)
	w.pool = x509.NewCertPool()
	w.pool.AddCert(w.srv.Certificate())
	return w
}

func (w *fakeWorld) options(family int, tbl []Source) Options {
	return Options{Family: family, table: tbl, allowLocal: true, rootCAs: w.pool, Request: 2 * time.Second, Overall: 10 * time.Second,
		dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			w.mu.Lock()
			w.networks = append(w.networks, network)
			w.mu.Unlock()
			return (&net.Dialer{}).DialContext(ctx, "tcp4", addr) // the fake world is on 127.0.0.1 whatever the family asked
		}}
}

func (w *fakeWorld) hit(path string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits[path]
}

func (w *fakeWorld) fixture(t *testing.T, path, name string) {
	t.Helper()
	f := loadFixture(t, name)
	w.mux.HandleFunc(path, func(rw http.ResponseWriter, r *http.Request) {
		for k, v := range f.Header {
			rw.Header()[k] = v
		}
		rw.WriteHeader(f.Status)
		rw.Write(f.Body)
	})
}

// src is a table entry with the real parser of a source and the URL of the fake world.
func (w *fakeWorld) src(t *testing.T, id, path string) Source {
	s := sourceByID(t, id)
	s.URL = w.srv.URL + path
	return s
}

func entry(res Result, id string) Entry {
	for _, e := range res.Sources {
		if e.ID == id {
			return e
		}
	}
	return Entry{}
}

// A run in which every kind of failure happens at once still answers: each source fails alone and says why.
func TestRunPartialResultsEachSourceFailsAlone(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.fixture(t, "/ipinfo", "ipinfo")
	w.mux.HandleFunc("/limited", func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(429) })
	w.mux.HandleFunc("/html", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("<html>Just a moment</html>")) })
	w.mux.HandleFunc("/down", func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(503) })
	w.mux.HandleFunc("/hang", func(rw http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	tbl := []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "ipinfo", "/ipinfo"), w.src(t, "geojs", "/limited"), w.src(t, "country_is", "/html"),
		w.src(t, "ipwho_is", "/down"), w.src(t, "ipapi_co", "/hang")}
	o := w.options(4, tbl)
	o.Request = 300 * time.Millisecond
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"cloudflare": ReasonOK, "ipinfo": ReasonOK, "geojs": ReasonLimited, "country_is": ReasonParser, "ipwho_is": ReasonNoAnswer, "ipapi_co": ReasonNoAnswer}
	for id, reason := range want {
		if got := entry(res, id); got.Reason != reason {
			t.Errorf("%s: reason %q, want %q", id, got.Reason, reason)
		}
	}
	if entry(res, "ipinfo").Country != "TR" || entry(res, "cloudflare").Country != "TR" {
		t.Errorf("the sources that answered lost their country: %+v", res.Sources)
	}
	if res.Egress != "203.0.113.77" {
		t.Errorf("egress %q", res.Egress)
	}
	if len(res.Sources) != len(tbl) {
		t.Errorf("%d entries", len(res.Sources))
	}
}

// The canary decides: silent on v4 is no network, silent on v6 is no IPv6, and nothing else is asked first.
func TestRunCanary(t *testing.T) {
	w := newWorld(t)
	w.mux.HandleFunc("/cf", func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(502) })
	w.fixture(t, "/ipinfo", "ipinfo")
	tbl := []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "geojs", "/ipinfo")}
	for family, want := range map[int]error{4: ErrNoNetwork, 6: ErrNoIPv6} {
		if _, err := Run(context.Background(), w.options(family, tbl)); !errors.Is(err, want) {
			t.Errorf("family %d: %v, want %v", family, err, want)
		}
	}
	if n := w.hit("/ipinfo"); n != 0 {
		t.Errorf("a source was asked after the canary failed: %d", n)
	}
	// a canary that answers with a page it does not understand is not a missing network: the others still run, with no egress
	w2 := newWorld(t)
	w2.mux.HandleFunc("/cf", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("<html></html>")) })
	w2.fixture(t, "/ipinfo", "ipinfo")
	res, err := Run(context.Background(), w2.options(4, []Source{w2.src(t, "cloudflare", "/cf"), w2.src(t, "ipinfo", "/ipinfo")}))
	if err != nil || entry(res, "cloudflare").Reason != ReasonParser || entry(res, "ipinfo").Reason != ReasonOK || res.Egress != "" {
		t.Fatalf("%+v, %v", res, err)
	}
}

// A run of family 6 dials tcp6 and never tcp4, and the other way round; a source without IPv6 is not asked on v6.
func TestRunDialsOnlyTheFamilyOfTheRun(t *testing.T) {
	for family, want := range map[int]string{4: "tcp4", 6: "tcp6"} {
		w := newWorld(t)
		w.fixture(t, "/cf", "cloudflare")
		w.fixture(t, "/ipinfo", "ipinfo")
		w.fixture(t, "/geojs", "geojs")
		noV6 := w.src(t, "ipinfo", "/ipinfo") // ipinfo has no IPv6
		res, err := Run(context.Background(), w.options(family, []Source{w.src(t, "cloudflare", "/cf"), noV6, w.src(t, "geojs", "/geojs")}))
		if err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		for _, n := range w.networks {
			if n != want {
				t.Errorf("family %d dialled %s", family, n)
			}
		}
		if len(w.networks) == 0 {
			t.Errorf("family %d dialled nothing", family)
		}
		w.mu.Unlock()
		if got := entry(res, "ipinfo").Reason; (family == 6) != (got == ReasonNoFamily) {
			t.Errorf("family %d: ipinfo reason %q", family, got)
		}
		if family == 6 && w.hit("/ipinfo") != 0 {
			t.Error("a source without IPv6 was asked on a v6 run")
		}
	}
}

// A request that is not for this agent: a bad family, too many ids, an id it does not know, one asked twice.
func TestRunRefusesAndNamesWhatItDoesNotKnow(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	tbl := []Source{w.src(t, "cloudflare", "/cf")}
	if _, err := Run(context.Background(), w.options(5, tbl)); !errors.Is(err, ErrBadParams) {
		t.Errorf("family 5: %v", err)
	}
	o := w.options(4, tbl)
	o.Sources = make([]string, maxSources+1)
	if _, err := Run(context.Background(), o); !errors.Is(err, ErrBadParams) {
		t.Errorf("41 ids: %v", err)
	}
	o.Sources = []string{"cloudflare", "from_the_future", "cloudflare"}
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Sources[0].Reason != ReasonOK || res.Sources[1].Reason != ReasonUnsupported || res.Sources[2].Reason != ReasonUnsupported {
		t.Errorf("%+v", res.Sources)
	}
}

// The canary is asked even when the panel left it out (it is paused), and then it is not in the answer.
func TestRunCanaryNotRequestedIsNotReported(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.fixture(t, "/geojs", "geojs")
	o := w.options(4, []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "geojs", "/geojs")})
	o.Sources = []string{"geojs"}
	res, err := Run(context.Background(), o)
	if err != nil || len(res.Sources) != 1 || res.Sources[0].ID != "geojs" || res.Egress != "203.0.113.77" || w.hit("/cf") != 1 {
		t.Fatalf("%+v, %v, canary hits %d", res, err, w.hit("/cf"))
	}
}

// An empty list is "every source that is not opt-in": an old panel that sends no list must not make the node call a service the owner
// has not agreed to. Named by the panel, the same source is asked.
func TestRunEmptyListSkipsOptIn(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.fixture(t, "/geojs", "geojs")
	w.fixture(t, "/ipinfo", "ipinfo")
	optIn := w.src(t, "ipinfo", "/ipinfo")
	optIn.OptIn = true
	tbl := []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "geojs", "/geojs"), optIn}

	res, err := Run(context.Background(), w.options(4, tbl)) // no ids
	if err != nil {
		t.Fatal(err)
	}
	if n := w.hit("/ipinfo"); n != 0 {
		t.Errorf("the opt-in source was asked by an empty list: %d requests", n)
	}
	if entry(res, "ipinfo").Reason != "" || entry(res, "geojs").Reason != ReasonOK || len(res.Sources) != 2 {
		t.Errorf("an empty list must answer for the sources that are not opt-in only: %+v", res.Sources)
	}

	o := w.options(4, tbl)
	o.Sources = []string{"ipinfo"}
	res, err = Run(context.Background(), o)
	if err != nil || entry(res, "ipinfo").Reason != ReasonOK || w.hit("/ipinfo") != 1 {
		t.Errorf("a named opt-in source must be asked: %+v, %v, %d requests", res.Sources, err, w.hit("/ipinfo"))
	}
}

// The panel shows the owner whom a switch lets the node call: every source has a host, never an address.
func TestEverySourceHasAHost(t *testing.T) {
	hosts := map[string]string{}
	for _, in := range Sources() {
		if in.Host == "" || net.ParseIP(in.Host) != nil || strings.ContainsAny(in.Host, "/:@ ") {
			t.Errorf("%s: host %q is not a DNS name", in.ID, in.Host)
		}
		hosts[in.ID] = in.Host
	}
	if hosts["netflix"] != "www.netflix.com" || hosts["ip_api"] != "ip-api.com" {
		t.Errorf("hosts of the special sources: %q, %q", hosts["netflix"], hosts["ip_api"])
	}
	for _, in := range Sources() {
		if wantPlain := in.ID == "ip_api"; in.Plain != wantPlain {
			t.Errorf("%s: plain = %v, want %v", in.ID, in.Plain, wantPlain)
		}
	}
}

// A redirect to http is not followed (the plain server is never touched); more than three redirects end the request.
func TestRunRedirects(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { plainHits.Add(1) }))
	defer plain.Close()
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.mux.HandleFunc("/to-http", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, plain.URL+"/x", http.StatusFound) })
	w.mux.HandleFunc("/hop", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/hop2", http.StatusFound) })
	w.mux.HandleFunc("/hop2", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/hop3", http.StatusFound) })
	w.mux.HandleFunc("/hop3", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/hop4", http.StatusFound) })
	w.mux.HandleFunc("/hop4", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/geojs", http.StatusFound) })
	w.fixture(t, "/geojs", "geojs")
	w.mux.HandleFunc("/two", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/geojs", http.StatusFound) })
	tbl := []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "ipinfo", "/to-http"), w.src(t, "country_is", "/hop"), w.src(t, "geojs", "/two")}
	res, err := Run(context.Background(), w.options(4, tbl))
	if err != nil {
		t.Fatal(err)
	}
	if plainHits.Load() != 0 {
		t.Error("a redirect to http was followed")
	}
	if entry(res, "ipinfo").Reason != ReasonNoAnswer {
		t.Errorf("redirect to http: %+v", entry(res, "ipinfo"))
	}
	if entry(res, "country_is").Reason != ReasonNoAnswer {
		t.Errorf("four redirects: %+v", entry(res, "country_is"))
	}
	if got := entry(res, "geojs"); got.Reason != ReasonOK || got.Country != "TR" {
		t.Errorf("one redirect is fine: %+v", got)
	}
}

// The source that has no https is fetched over http and not redirected: the redirect itself is what comes back (and is no answer).
func TestRunPlainSourceIsNotRedirected(t *testing.T) {
	var target atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(rw http.ResponseWriter, r *http.Request) { http.Redirect(rw, r, "/elsewhere", http.StatusFound) })
	mux.HandleFunc("/elsewhere", func(rw http.ResponseWriter, r *http.Request) { target.Add(1) })
	plain := httptest.NewServer(mux)
	defer plain.Close()
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	s := sourceByID(t, "ip_api")
	s.URL = plain.URL + "/json/"
	res, err := Run(context.Background(), w.options(4, []Source{w.src(t, "cloudflare", "/cf"), s}))
	if err != nil || target.Load() != 0 || entry(res, "ip_api").Reason != ReasonParser {
		t.Fatalf("%+v, %v, followed %d", res, err, target.Load())
	}
}

// A body is read up to 256 KiB: a marker past that is not seen, so a page that grew is a parser that broke, not a reading.
func TestRunBodyIsCapped(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.mux.HandleFunc("/near", func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(strings.Repeat("a", maxBody-100) + `"GL":"NL"`))
	})
	w.mux.HandleFunc("/far", func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(strings.Repeat("a", maxBody+10) + `"GL":"NL"`))
	})
	far := w.src(t, "youtube", "/far")
	far.ID = "far"
	res, err := Run(context.Background(), w.options(4, []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "youtube", "/near"), far}))
	if err != nil {
		t.Fatal(err)
	}
	if got := entry(res, "youtube"); got.Reason != ReasonOK || got.Country != "NL" {
		t.Errorf("near: %+v", got)
	}
	if got := entry(res, "far"); got.Reason != ReasonParser {
		t.Errorf("far: %+v", got)
	}
}

// The run's total time is bounded: servers that hang are no_answer once it ends, and the others keep their answers.
func TestRunOverallTimeoutWithAHangingServer(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.fixture(t, "/geojs", "geojs")
	w.mux.HandleFunc("/hang", func(rw http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	o := w.options(4, []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "geojs", "/geojs"), w.src(t, "ipinfo", "/hang"), w.src(t, "country_is", "/hang")})
	o.Overall, o.Request = 400*time.Millisecond, 5*time.Second
	start := time.Now()
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the run took %v with a 400ms budget", took)
	}
	if entry(res, "geojs").Reason != ReasonOK || entry(res, "ipinfo").Reason != ReasonNoAnswer || entry(res, "country_is").Reason != ReasonNoAnswer {
		t.Errorf("%+v", res.Sources)
	}
}

// The session's context ends the run: no result, and no goroutine of the run is left behind.
func TestRunCancelEndsWithoutAResult(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	started := make(chan struct{}, 8)
	w.mux.HandleFunc("/hang", func(rw http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() })
	o := w.options(4, []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "ipinfo", "/hang"), w.src(t, "geojs", "/hang")})
	o.Request, o.Overall = 30*time.Second, 60*time.Second
	ctx, cancel := context.WithCancel(context.Background())
	type out struct {
		res Result
		err error
	}
	done := make(chan out, 1)
	go func() { r, err := Run(ctx, o); done <- out{r, err} }()
	<-started
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || len(got.res.Sources) != 0 || got.res.Egress != "" {
			t.Fatalf("%+v, %v", got.res, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not end after its context was cancelled")
	}
	// a context already over: nothing is asked
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	w2 := newWorld(t)
	w2.fixture(t, "/cf", "cloudflare")
	if _, err := Run(ctx2, w2.options(4, []Source{w2.src(t, "cloudflare", "/cf")})); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before the start: %v", err)
	}
}

// The dialer's guard refuses every address that is not public, and a name that leads there is never connected to.
func TestGuardRefusesNonPublicAddresses(t *testing.T) {
	for _, addr := range []string{"10.0.0.1:443", "192.168.1.1:443", "172.16.0.9:443", "127.0.0.1:443", "169.254.169.254:80", "100.64.0.1:443", "0.0.0.0:443",
		"[::1]:443", "[fe80::1]:443", "[fd00::1]:443", "[::]:443", "224.0.0.1:443", "not-an-address"} {
		if err := rejectNonPublic("tcp", addr, nil); err == nil {
			t.Errorf("%s was allowed", addr)
		}
	}
	for _, addr := range []string{"203.0.113.9:443", "1.1.1.1:443", "[2001:db8::1]:443", "[2606:4700:4700::1111]:443"} {
		if err := rejectNonPublic("tcp", addr, nil); err != nil {
			t.Errorf("%s was refused: %v", addr, err)
		}
	}

	// and in a real run: the server is on 127.0.0.1, the guard is on, nothing reaches it
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	o := w.options(4, []Source{w.src(t, "cloudflare", "/cf")})
	o.allowLocal, o.dial = false, nil
	if _, err := Run(context.Background(), o); !errors.Is(err, ErrNoNetwork) {
		t.Errorf("a canary on a loopback address: %v", err)
	}
	if w.hit("/cf") != 0 {
		t.Error("the guard let the connection through")
	}
}

// What the agent says about a failure carries no text of the failure: the URL of a source and a body never reach the answer.
func TestEntriesCarryNoErrorText(t *testing.T) {
	w := newWorld(t)
	w.fixture(t, "/cf", "cloudflare")
	w.mux.HandleFunc("/secret-body", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("SECRET-BODY-TEXT 203.0.113.99")) })
	res, err := Run(context.Background(), w.options(4, []Source{w.src(t, "cloudflare", "/cf"), w.src(t, "geojs", "/secret-body"), w.src(t, "ipinfo", "/gone-away")}))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Sources {
		for _, s := range []string{e.Country, e.Value, e.Reason, e.Anon, e.Type} {
			if strings.Contains(s, "SECRET") || strings.Contains(s, "203.0.113.99") || strings.Contains(s, "127.0.0.1") {
				t.Errorf("entry %+v carries text of an answer or an address", e)
			}
		}
	}
}
