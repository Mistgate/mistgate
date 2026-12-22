//go:build !js

package adblock

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"
)

// web stands for the publishers: one test server that answers for every address of the sources, compressed as they do.
type web struct {
	srv *httptest.Server

	mu       sync.Mutex
	bodies   map[string]string // address -> list; an absent address answers 503
	requests []string
	headers  []http.Header
	queries  []string
}

func newWeb(t *testing.T) *web {
	w := &web{bodies: map[string]string{}}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		url := "https://" + strings.TrimPrefix(r.URL.Path, "/")
		w.mu.Lock()
		w.requests = append(w.requests, url)
		w.headers = append(w.headers, r.Header.Clone())
		w.queries = append(w.queries, r.URL.RawQuery)
		body, ok := w.bodies[url]
		w.mu.Unlock()
		if !ok {
			rw.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		rw.Header().Set("Content-Encoding", "gzip")
		z, _ := gzip.NewWriterLevel(rw, gzip.BestSpeed)
		_, _ = io.WriteString(z, body)
		_ = z.Close()
	}))
	t.Cleanup(w.srv.Close)
	return w
}

// RoundTrip sends a request for a public address to the test server: no test reaches the network.
func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	local := r.Clone(r.Context())
	local.URL.Scheme, local.URL.Host, local.URL.Path = "http", strings.TrimPrefix(w.srv.URL, "http://"), "/"+r.URL.Host+r.URL.Path
	local.Host = ""
	return w.srv.Client().Transport.RoundTrip(local)
}

// set gives both addresses of source i the same list; "" takes them down.
func (w *web) set(i int, body string) {
	w.setAt(sources[i].url, body)
	w.setAt(sources[i].fallback, body)
}

func (w *web) setAt(url, body string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if body == "" {
		delete(w.bodies, url)
		return
	}
	w.bodies[url] = body
}

// blockList is a source that blocks n names "<prefix>0.example"…, and extra rules.
func blockList(prefix string, n int, extra string) string {
	return strings.ReplaceAll(filler(n), "||n", "||"+prefix) + extra
}

type fixture struct {
	t         *testing.T
	web       *web
	dir       string
	now       time.Time
	needed    bool
	own       []string
	ownErr    error
	logs      bytes.Buffer
	published [][]byte
	shas      []string
	svc       *Service
}

// newFixture has both sources up, "a…" at the first and "b…" at the second, and a panel that was just started.
func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, web: newWeb(t), dir: t.TempDir() + "/adblock", now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), needed: true}
	f.web.set(0, blockList("a", minBlocking, ""))
	f.web.set(1, blockList("b", minBlocking, ""))
	f.restart()
	return f
}

func (f *fixture) restart() {
	f.svc = New(Config{
		Dir:      f.dir,
		Needed:   func(context.Context) (bool, error) { return f.needed, nil },
		OwnNames: func(context.Context) ([]string, error) { return slices.Clone(f.own), f.ownErr },
		Publish: func(list []byte, sha string) {
			f.published, f.shas = append(f.published, list), append(f.shas, sha)
		},
		HTTPClient: &http.Client{Transport: f.web},
		Now:        func() time.Time { return f.now },
		Log:        slog.New(slog.NewTextHandler(&f.logs, nil)),
	})
}

// check runs one pass and returns the addresses it asked.
func (f *fixture) check() []string {
	f.web.mu.Lock()
	f.web.requests = nil
	f.web.mu.Unlock()
	f.svc.check(context.Background())
	f.web.mu.Lock()
	defer f.web.mu.Unlock()
	return slices.Clone(f.web.requests)
}

func (f *fixture) later(d time.Duration) []string {
	f.now = f.now.Add(d)
	return f.check()
}

func (f *fixture) asked(got []string, want ...string) {
	f.t.Helper()
	if !slices.Equal(got, want) {
		f.t.Fatalf("asked %q, want %q", got, want)
	}
}

// has says whether the published list of the moment has this line.
func (f *fixture) has(line string) bool {
	f.t.Helper()
	if len(f.published) == 0 {
		f.t.Fatal("nothing is published")
	}
	return strings.Contains(unpack(f.t, f.published[len(f.published)-1]), "\n"+line+"\n")
}

func (f *fixture) copyOf(i int) string {
	f.t.Helper()
	b, err := os.ReadFile(f.svc.path(i))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) warnings(code, subject string) int {
	n := 0
	for line := range strings.SplitSeq(f.logs.String(), "\n") {
		if strings.Contains(line, "code="+code+" subject="+subject+" ") {
			n++
		}
	}
	return n
}

var (
	urlA, altA = sources[0].url, sources[0].fallback
	urlB, altB = sources[1].url, sources[1].fallback
)

// While no node has the resolver on, the panel asks nobody and writes nothing.
func TestServiceStaysOffTheNetworkWithoutResolver(t *testing.T) {
	f := newFixture(t)
	f.needed = false
	f.asked(f.check())
	f.asked(f.later(48 * time.Hour))
	if _, err := os.Stat(f.dir); !errors.Is(err, fs.ErrNotExist) || len(f.published) != 0 {
		t.Fatalf("dir %v, published %d", err, len(f.published))
	}
	f.needed = true
	f.asked(f.check(), urlA, urlB)
}

func TestServiceRefreshesOnceADayAndSurvivesARestart(t *testing.T) {
	f := newFixture(t)
	f.asked(f.check(), urlA, urlB)
	if len(f.published) != 1 || !f.has("a0.example") || !f.has("b0.example") || f.copyOf(0) != blockList("a", minBlocking, "") {
		t.Fatalf("first run published %d lists", len(f.published))
	}
	// Nothing of this panel is in a request.
	for i, h := range f.web.headers {
		if !strings.HasPrefix(h.Get("User-Agent"), "Go-http-client/") || h.Get("Cookie")+h.Get("Authorization")+h.Get("Referer")+f.web.queries[i] != "" {
			t.Fatalf("request headers %v, query %q", h, f.web.queries[i])
		}
	}
	f.asked(f.later(10 * time.Minute))

	f.restart()
	f.asked(f.check())
	if len(f.published) != 2 || f.shas[1] != f.shas[0] || !bytes.Equal(f.published[1], f.published[0]) {
		t.Fatalf("after a restart: %q", f.shas)
	}
	f.asked(f.later(23 * time.Hour))
	f.asked(f.later(2*time.Hour), urlA, urlB)
	if len(f.published) != 2 {
		t.Fatal("the same rules were published as another list")
	}
}

func TestServiceRebuildsForANewOwnNameWithoutDownloading(t *testing.T) {
	f := newFixture(t)
	f.check()
	f.own = []string{"a1.example"}
	f.asked(f.check())
	if len(f.published) != 2 || f.has("a1.example") || !f.has("a2.example") || f.shas[0] == f.shas[1] {
		t.Fatalf("published %d lists", len(f.published))
	}
	// Names that cannot be read: nothing is downloaded and nothing built that could block them.
	f.ownErr = errors.New("database is closed")
	f.asked(f.later(48 * time.Hour))
	if len(f.published) != 2 || f.warnings("adblock_own_names_failed", "names") != 1 {
		t.Fatalf("published %d lists, log %s", len(f.published), f.logs.String())
	}
}

func TestServiceFallbackAddressAndOldCopy(t *testing.T) {
	f := newFixture(t)
	f.check()

	// The first address of a source fails: the second one serves it.
	f.web.setAt(urlA, "")
	f.web.setAt(altA, blockList("a", minBlocking, "||new.example^\n"))
	f.asked(f.later(25*time.Hour), urlA, altA, urlB)
	if !f.has("new.example") || f.warnings("adblock_list_update_failed", sources[0].file) != 0 {
		t.Fatalf("the fallback was not used: %s", f.logs.String())
	}

	// Both fail: the stored copy of that source, the fresh one of the other.
	f.web.set(0, "")
	f.web.set(1, blockList("b", minBlocking, "||newb.example^\n"))
	f.asked(f.later(25*time.Hour), urlA, altA, urlB)
	if !f.has("new.example") || !f.has("newb.example") {
		t.Fatal("the list lost a source")
	}
	f.asked(f.later(59 * time.Minute))
	f.asked(f.later(2*time.Minute), urlA, altA)
	if n := f.warnings("adblock_list_update_failed", sources[0].file); n != 1 {
		t.Fatalf("%d warnings within a day, want 1", n)
	}

	// Nothing answers: the published list and the copies stay.
	published, a, b := len(f.published), f.copyOf(0), f.copyOf(1)
	f.web.set(1, "")
	f.asked(f.later(25*time.Hour), urlA, altA, urlB, altB)
	if len(f.published) != published || f.copyOf(0) != a || f.copyOf(1) != b {
		t.Fatal("a failed download changed what was there")
	}
	if n, m := f.warnings("adblock_list_update_failed", sources[0].file), f.warnings("adblock_list_update_failed", sources[1].file); n != 2 || m != 1 {
		t.Fatalf("warnings: %d and %d, want 2 and 1", n, m)
	}
}

func TestServiceFirstRunWithOneSourceDown(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, "")
	f.asked(f.check(), urlA, altA, urlB)
	if !f.has("b0.example") || f.has("a0.example") {
		t.Fatal("want the list of the source that is up")
	}
	f.asked(f.later(10 * time.Minute))
	f.web.set(0, blockList("a", minBlocking, ""))
	f.asked(f.later(time.Hour), urlA)
	if !f.has("a0.example") || !f.has("b0.example") {
		t.Fatal("the source that came back is not in the list")
	}
}

// A broken or hostile copy does not replace a good one, neither at once nor after a restart.
func TestServiceKeepsTheGoodCopy(t *testing.T) {
	good := blockList("a", minBlocking, "")
	for name, bad := range map[string]string{
		"a page":    "<!DOCTYPE html>\n<p>Sign in to continue</p>\n",
		"a canary":  good + "||google.com^\n",
		"too large": good + "!" + strings.Repeat("x", maxSource), // small as it travels
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.check()
			f.web.set(0, bad)
			f.asked(f.later(25*time.Hour), urlA, altA, urlB)
			if len(f.published) != 1 || f.copyOf(0) != good {
				t.Fatalf("the bad copy got through: %d lists", len(f.published))
			}
			if f.warnings("adblock_list_update_failed", sources[0].file) != 1 || strings.Contains(f.logs.String(), "google.com") {
				t.Fatalf("log: %s", f.logs.String())
			}
			f.restart()
			f.asked(f.check(), urlA, altA) // the copy is a day old, the other source is fresh
			if len(f.published) != 2 || f.shas[1] != f.shas[0] {
				t.Fatalf("after a restart: %q", f.shas)
			}
		})
	}
}

func TestServiceShrunkSourceWaitsAWeek(t *testing.T) {
	f := newFixture(t)
	big := blockList("a", 3*minBlocking, "")
	f.web.set(0, big)
	f.check()
	f.web.set(0, blockList("a", minBlocking, "||shrunk.example^\n"))
	f.asked(f.later(25*time.Hour), urlA, altA, urlB)
	if len(f.published) != 1 || f.copyOf(0) != big {
		t.Fatal("a copy that lost two thirds replaced the stored one")
	}
	f.later(7 * 24 * time.Hour)
	if !f.has("shrunk.example") || f.copyOf(0) == big {
		t.Fatal("the smaller copy is not taken after 7 days")
	}
}

// The node reads the list with the resolver core: punycode names and exceptions mean there what they mean here.
func TestServiceListIsReadByTheNode(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, blockList("a", minBlocking, "||реклама.example^\n@@||ok.a1.example^\n"))
	f.check()
	z, err := gzip.NewReader(bytes.NewReader(f.published[0]))
	if err != nil {
		t.Fatal(err)
	}
	list, err := core.ReadBlocklist(z)
	if err != nil {
		t.Fatal(err)
	}
	r := core.New(core.Options{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("no network in tests") }})
	blocked := func(name string) bool {
		t.Helper()
		wire, err := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
		if err != nil {
			t.Fatal(err)
		}
		var answer dns.Msg
		if err := answer.Unpack(r.ExchangeBlocking(context.Background(), wire, "", false, list)); err != nil {
			t.Fatal(err)
		}
		if len(answer.Answer) != 1 {
			return false
		}
		a, ok := answer.Answer[0].(*dns.A)
		return ok && a.A.IsUnspecified()
	}
	for name, want := range map[string]bool{
		"a1.example.": true, "sub.b2.example.": true, "ok.a1.example.": false, "deep.ok.a1.example.": false, "free.example.": false,
	} {
		if got := blocked(name); got != want {
			t.Errorf("%s: blocked %v, want %v", name, got, want)
		}
	}
	puny, ok := normalize("реклама.example")
	if !ok || !strings.HasPrefix(puny, "xn--") || !blocked(puny+".") {
		t.Errorf("the punycode name %q is not blocked", puny)
	}
}
