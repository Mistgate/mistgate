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

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// web stands for the publishers: one test server that answers for every address of the sources, compressed as they do.
type web struct {
	srv *httptest.Server

	mu       sync.Mutex
	bodies   map[string]string // address -> list, or "redirect:<url>"; an absent address answers 503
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
		if to, redirect := strings.CutPrefix(body, "redirect:"); redirect {
			http.Redirect(rw, r, to, http.StatusFound)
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
	rules     Rules
	rulesErr  error
	logs      bytes.Buffer
	published [][]byte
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
		Dir:        f.dir,
		Needed:     func(context.Context) (bool, error) { return f.needed, nil },
		OwnNames:   func(context.Context) ([]string, error) { return slices.Clone(f.own), f.ownErr },
		Rules:      func(context.Context) (Rules, error) { return f.rules, f.rulesErr },
		Publish:    func(list []byte) { f.published = append(f.published, list) },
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
	if len(f.published) != 2 || !bytes.Equal(f.published[1], f.published[0]) {
		t.Fatalf("after a restart: %d lists, the same bytes are wanted", len(f.published))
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
	if len(f.published) != 2 || f.has("a1.example") || !f.has("a2.example") {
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
	f.asked(f.later(61*time.Minute), urlA, altA) // a network failure is tried again every hour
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
			if len(f.published) != 2 || !bytes.Equal(f.published[1], f.published[0]) {
				t.Fatalf("after a restart: %d lists, the same bytes are wanted", len(f.published))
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
	f.failed(0, "shrunk", 3*minBlocking, time.Hour)
	// After a restart what the stored copy blocks is read from it.
	f.restart()
	f.asked(f.check(), urlA, altA)
	if f.copyOf(0) != big {
		t.Fatal("after a restart the smaller copy replaced the stored one")
	}
	f.later(7 * 24 * time.Hour)
	if !f.has("shrunk.example") || f.copyOf(0) == big {
		t.Fatal("the smaller copy is not taken after 7 days")
	}
}

func TestServiceGrownSourceWaitsAWeek(t *testing.T) {
	f := newFixture(t)
	small := blockList("a", minBlocking, "")
	f.web.set(0, small)
	f.check()
	f.web.set(0, blockList("a", 3*minBlocking, "||grown.example^\n"))
	f.asked(f.later(25*time.Hour), urlA, altA, urlB)
	if len(f.published) != 1 || f.copyOf(0) != small {
		t.Fatal("a copy three times as large replaced the stored one")
	}
	f.failed(0, "too_large", minBlocking, time.Hour)
	f.later(7 * 24 * time.Hour)
	if !f.has("grown.example") || f.copyOf(0) == small {
		t.Fatal("the larger copy is not taken after 7 days")
	}
}

// spoil puts a page where the copy of source i was, with the time of now: it looks new and cannot be read.
func (f *fixture) spoil(i int) {
	f.t.Helper()
	if err := os.WriteFile(f.svc.path(i), []byte("<!DOCTYPE html>"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(f.svc.path(i), f.now, f.now); err != nil {
		f.t.Fatal(err)
	}
}

func TestServiceReadsNoCopyWhileNothingIsNew(t *testing.T) {
	f := newFixture(t)
	f.check()
	f.spoil(0) // a read of one would be logged
	f.spoil(1)
	f.web.set(0, "")
	f.web.set(1, "")
	f.asked(f.later(25*time.Hour), urlA, altA, urlB, altB)
	if f.warnings("adblock_copy_unreadable", sources[0].file)+f.warnings("adblock_copy_unreadable", sources[1].file) != 0 {
		t.Fatalf("a copy was parsed for nothing: %s", f.logs.String())
	}
}

func TestServiceDownloadsTheSourcesTogether(t *testing.T) {
	f := newFixture(t)
	f.web.set(1, "")
	f.asked(f.check(), urlA, urlB, altB)
	f.web.set(1, blockList("b", minBlocking, ""))
	f.asked(f.later(time.Hour), urlB)                      // the first is one hour old: it stays
	f.asked(f.later(23*time.Hour+time.Minute), urlA, urlB) // the second is 23 hours old: it goes with the first
	f.asked(f.later(23 * time.Hour))
	f.asked(f.later(time.Hour+time.Minute), urlA, urlB)

	// While one is down, its hourly tries do not take the other along.
	down := newFixture(t)
	down.web.set(0, "")
	down.asked(down.check(), urlA, altA, urlB)
	down.asked(down.later(13*time.Hour), urlA, altA)
	down.asked(down.later(11*time.Hour+time.Minute), urlA, altA, urlB)

	young := newFixture(t)
	young.check()
	later := young.now.Add(14 * time.Hour) // as if the second copy had come 14 hours after the first
	if err := os.Chtimes(young.svc.path(1), later, later); err != nil {
		t.Fatal(err)
	}
	young.asked(young.later(24*time.Hour+time.Minute), urlA) // the second is 10 hours old: it waits for its own day
}

func TestServiceUnreadableCopyIsDownloadedAgain(t *testing.T) {
	f := newFixture(t)
	f.check()
	f.spoil(0)
	f.web.set(0, "")
	f.restart()
	f.asked(f.check(), urlA, altA)
	if f.has("a0.example") || f.warnings("adblock_copy_unreadable", sources[0].file) != 1 {
		t.Fatalf("log: %s", f.logs.String())
	}
	f.asked(f.later(59 * time.Minute))
	f.web.set(0, blockList("a", minBlocking, ""))
	f.asked(f.later(2*time.Minute), urlA) // the copy on disk looks an hour old, and is still owed
	if !f.has("a0.example") || f.copyOf(0) != blockList("a", minBlocking, "") {
		t.Fatal("the copy was not replaced")
	}
	f.asked(f.later(2 * time.Hour))
}

func TestServiceRefusedCopyWaitsLongerEachTime(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, "<!DOCTYPE html>")
	f.asked(f.check(), urlA, altA, urlB)
	for _, hours := range []time.Duration{1, 2, 4, 8, 16, 24, 24} {
		if got := f.later(hours*time.Hour - time.Minute); slices.Contains(got, urlA) {
			t.Fatalf("asked before %d hours: %q", hours, got)
		}
		if got := f.later(time.Minute); !slices.Contains(got, urlA) {
			t.Fatalf("not asked after %d hours: %q", hours, got)
		}
	}
}

// Each source passes on its own and the two cannot be built into a list: neither copy is stored.
func TestServiceStoresNoCopyWithoutAList(t *testing.T) {
	f := newFixture(t)
	f.check()
	a, b := f.copyOf(0), f.copyOf(1)
	f.web.set(0, blockList("a", minBlocking, "||google.com^\n@@||google.com^\n"))
	f.web.set(1, blockList("b", minBlocking, "@@||google.com^$badfilter\n"))
	f.asked(f.later(25*time.Hour), urlA, urlB)
	if len(f.published) != 1 || f.copyOf(0) != a || f.copyOf(1) != b {
		t.Fatalf("published %d lists", len(f.published))
	}
	if f.warnings("adblock_list_build_failed", "build") != 1 || strings.Contains(f.logs.String(), "google.com") {
		t.Fatalf("log: %s", f.logs.String())
	}
	f.failed(0, "build_failed", minBlocking, time.Hour)
	f.failed(1, "build_failed", minBlocking, time.Hour)

	// The owner's new rule is built with the old copies: the downloads are owed all the same.
	f.rules.Block = []string{"mine.example"}
	f.asked(f.later(time.Minute))
	if len(f.published) != 2 || !f.has("mine.example") {
		t.Fatalf("published %d lists", len(f.published))
	}
	f.failed(0, "build_failed", minBlocking, time.Hour-time.Minute)
	f.failed(1, "build_failed", minBlocking, time.Hour-time.Minute)
	f.asked(f.later(time.Hour), urlA, urlB)
	f.asked(f.later(time.Hour))
	f.asked(f.later(time.Hour), urlA, urlB)
}

func TestServiceCopyThatCannotBeStored(t *testing.T) {
	f := newFixture(t)
	tmp := f.svc.path(0) + ".tmp" // a directory where the copy is written first
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	f.asked(f.check(), urlA, urlB)
	if _, err := os.Stat(f.svc.path(0)); !errors.Is(err, fs.ErrNotExist) || !f.has("a0.example") || f.warnings("adblock_list_store_failed", sources[0].file) != 1 {
		t.Fatalf("copy %v, log: %s", err, f.logs.String())
	}
	f.failed(0, "store_failed", 0, time.Hour)
	f.asked(f.later(10 * time.Minute))
	if err := os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	f.asked(f.later(50*time.Minute), urlA)
	if f.copyOf(0) != blockList("a", minBlocking, "") {
		t.Fatal("the copy was not stored")
	}
	f.ready(0, minBlocking)
	f.asked(f.later(time.Hour))
}

func TestServiceRefusesARedirectToHTTP(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, "redirect:http://lists.example/a")
	f.web.setAt("https://lists.example/a", blockList("a", minBlocking, "")) // the test server records every address as https
	f.asked(f.check(), urlA, altA, urlB)
	if f.has("a0.example") {
		t.Fatal("the redirect was followed")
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

// list is what Lists says of source i.
func (f *fixture) list(i int) *adminv1.AdblockList {
	f.t.Helper()
	r := f.svc.Lists()
	if len(r.Lists) != 2 || r.Lists[0].Id != "hagezi_normal" || r.Lists[1].Id != "adguard_dns" || r.Lists[i].Url != sources[i].url {
		f.t.Fatalf("lists %v", r.Lists)
	}
	return r.Lists[i]
}

func (f *fixture) state(i int, want adminv1.AdblockListState, code string, names int) {
	f.t.Helper()
	if l := f.list(i); l.State != want || l.ErrorCode != code || l.Names != uint32(names) {
		f.t.Errorf("list %d: %v, want %v %q with %d names", i, l, want, code, names)
	}
}

func (f *fixture) ready(i, names int) {
	f.t.Helper()
	f.state(i, adminv1.AdblockListState_ADBLOCK_LIST_STATE_READY, "", names)
}

// failed says that source i failed at this pass and is tried again after wait.
func (f *fixture) failed(i int, code string, names int, wait time.Duration) {
	f.t.Helper()
	f.state(i, adminv1.AdblockListState_ADBLOCK_LIST_STATE_FAILED, code, names)
	if got := f.list(i).NextTryUnix; got != f.now.Add(wait).Unix() {
		f.t.Errorf("list %d: next try %d, want %d", i, got, f.now.Add(wait).Unix())
	}
}

func TestServiceLists(t *testing.T) {
	f := newFixture(t)
	const downloading = adminv1.AdblockListState_ADBLOCK_LIST_STATE_DOWNLOADING
	const notNeeded = adminv1.AdblockListState_ADBLOCK_LIST_STATE_NOT_NEEDED
	f.state(0, downloading, "", 0)
	f.state(1, downloading, "", 0)

	f.check()
	downloaded := f.now.Unix()
	f.ready(0, minBlocking)
	f.ready(1, minBlocking)
	if r := f.svc.Lists(); r.BuiltNames != 2*minBlocking || r.BuiltUnix != downloaded || r.Lists[0].UpdatedUnix != downloaded || r.Lists[0].NextTryUnix != 0 {
		t.Errorf("after the first run: %v", r)
	}

	f.web.set(0, "")
	f.later(25 * time.Hour)
	f.failed(0, "http_status", minBlocking, time.Hour) // the old copy stays in use
	f.ready(1, minBlocking)
	if got := f.list(0).UpdatedUnix; got != downloaded {
		t.Errorf("updated %d, want the old copy's %d", got, downloaded)
	}

	// A panel that needs no list still says what it has, after a restart too.
	f.needed = false
	f.check()
	f.state(0, notNeeded, "", minBlocking)
	f.restart()
	f.asked(f.check())
	f.state(0, notNeeded, "", minBlocking)
	f.state(1, notNeeded, "", minBlocking)
	if r := f.svc.Lists(); r.BuiltNames != 0 || r.Lists[0].UpdatedUnix != downloaded {
		t.Errorf("after a restart: %v", r)
	}

	f.spoil(0)
	f.restart()
	f.check()
	f.state(0, notNeeded, "", 0)
	f.needed = true
	f.web.set(1, "")
	f.restart()
	f.check()
	f.failed(0, "http_status", 0, time.Hour)
}

// While a list is on its way, Lists says so, and answers at once.
func TestServiceListsDuringADownload(t *testing.T) {
	f := newFixture(t)
	var seen []adminv1.AdblockListState
	f.svc.cfg.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		for _, l := range f.svc.Lists().Lists {
			seen = append(seen, l.State)
		}
		return f.web.RoundTrip(r)
	})}
	f.check()
	f.later(25 * time.Hour) // with a copy of each stored
	const downloading = adminv1.AdblockListState_ADBLOCK_LIST_STATE_DOWNLOADING
	if want := slices.Repeat([]adminv1.AdblockListState{downloading}, 8); !slices.Equal(seen, want) {
		t.Errorf("during the downloads: %v", seen)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServiceListErrorCodes(t *testing.T) {
	good := blockList("a", minBlocking, "")
	for code, body := range map[string]string{
		"http_status":   "",
		"too_few_names": "<!DOCTYPE html>\n<p>Sign in to continue</p>\n",
		"canary":        good + "||google.com^\n",
		"too_large":     good + "!" + strings.Repeat("x", maxSource),
		"unreadable":    good + strings.ReplaceAll(filler(maxAllowed+1), "||n", "@@||ok"),
	} {
		t.Run(code, func(t *testing.T) {
			f := newFixture(t)
			f.web.set(0, body)
			f.check()
			f.failed(0, code, 0, time.Hour)
			f.ready(1, minBlocking)
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		f := newFixture(t)
		f.svc.cfg.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			if u := r.URL.String(); u == urlA || u == altA {
				return nil, errors.New("no route to host")
			}
			return f.web.RoundTrip(r)
		})}
		f.check()
		f.failed(0, "unreachable", 0, time.Hour)
		f.ready(1, minBlocking)
	})
	t.Run("a redirect to http", func(t *testing.T) {
		f := newFixture(t)
		f.svc.cfg.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Scheme != "https" {
				t.Errorf("followed to %s", r.URL)
			}
			if u := r.URL.String(); u == urlA || u == altA {
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"http://lists.example/a"}}, Body: http.NoBody, Request: r}, nil
			}
			return f.web.RoundTrip(r)
		})
		f.check()
		f.failed(0, "http_status", 0, time.Hour)
		f.ready(1, minBlocking)
	})
}

// Retry drops the pause after a failed download, wakes a running service and is taken once a minute.
func TestServiceRetryWhileRunning(t *testing.T) {
	f := newFixture(t)
	f.web.set(0, "<!DOCTYPE html>")
	published := make(chan []byte, 4)
	f.svc.cfg.Publish = func(list []byte) { published <- list }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.svc.Run(ctx) }()
	stop := func() { cancel(); <-done }
	defer stop()
	hang := time.After(time.Minute) // only against a hang: the next turn of Run is ten minutes away
	next := func() string {
		t.Helper()
		select {
		case list := <-published:
			return unpack(t, list)
		case <-hang:
			t.Fatal("nothing was built")
			return ""
		}
	}
	next() // at the start, without the first source

	f.web.set(0, blockList("a", minBlocking, ""))
	if !f.svc.Retry() || f.svc.Retry() {
		t.Fatal("want the first taken and the second refused")
	}
	if list := next(); !strings.Contains(list, "\na1.example\n") {
		t.Error("the source was not downloaded again")
	}
	stop()
	f.ready(0, minBlocking)

	f.now = f.now.Add(retryEvery - time.Second)
	if f.svc.Retry() {
		t.Error("taken again within a minute")
	}
	f.now = f.now.Add(time.Second)
	if !f.svc.Retry() {
		t.Error("not taken after a minute")
	}
	f.now = f.now.Add(-time.Hour)
	if !f.svc.Retry() {
		t.Error("not taken after the clock was put back")
	}
}
