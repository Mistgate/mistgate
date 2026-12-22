package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/mistgate/mistgate-dns/resolver"
	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/netstest"
)

const blocklistHead = "# mistgate blocklist 1\n"

func gzipped(t *testing.T, text []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := w.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testBlocklist(t *testing.T, name string) []byte {
	return gzipped(t, []byte(blocklistHead+name+"\n"))
}

// blocklistSink stands for the node resolver: it keeps what SetBlocklist was given.
type blocklistSink struct {
	mu   sync.Mutex
	list *core.Blocklist
	sets int
}

func (s *blocklistSink) set(l *core.Blocklist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list, s.sets = l, s.sets+1
}

func (s *blocklistSink) state() (*core.Blocklist, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list, s.sets
}

// holds says the resolver was given the list of this file.
func (s *blocklistSink) holds(t *testing.T, raw []byte) bool {
	t.Helper()
	want, _, err := parseBlocklist(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.state()
	return reflect.DeepEqual(got, want)
}

// blocklistHarness is a harness that is not started, with the sink as its resolver. No sweep runs in a test that counts.
func blocklistHarness(t *testing.T, sink *blocklistSink) *harness {
	t.Helper()
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) { c.SetBlocklist = sink.set }})
	h.a.sweepEvery = time.Hour
	return h
}

func blocklistSettings(on bool, raw []byte) *pb.NodeSettings {
	st := &pb.NodeSettings{NodeResolverEnabled: on}
	if raw != nil {
		st.ResolverBlocklistSha256 = fileSHA(raw)
	}
	return st
}

func serveBlocklist(p *fakePanel, raw []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bundle == nil {
		p.bundle = make(map[string][]byte)
	}
	p.bundle[blocklistBundleName] = raw
}

func pushSettings(t *testing.T, h *harness, revision uint64, st *pb.NodeSettings) {
	t.Helper()
	h.panel.settings.Store(st)
	h.panel.push(&pb.DesiredState{Revision: revision, Settings: st})
	if res := h.panel.nextApply(); res.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
		t.Fatalf("apply settings: %+v", res)
	}
}

// blocklistIdle returns once the loop has finished a turn that began after this call. The channel holds one wake: the second
// send gets in when the loop takes the first, the third when it takes the second, so the turn for the first is over.
func blocklistIdle(t *testing.T, a *Agent) {
	t.Helper()
	for range 3 {
		select {
		case a.blocklistWake <- struct{}{}:
		case <-time.After(8 * time.Second):
			t.Fatal("block list loop does not take a wake")
		}
	}
}

func storedBlocklist(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, blocklistFileName))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// startWithBlocklist is a running node whose resolver is on and holds the list of the panel.
func startWithBlocklist(t *testing.T, sink *blocklistSink, raw []byte) *harness {
	t.Helper()
	h := blocklistHarness(t, sink)
	serveBlocklist(h.panel, raw)
	h.panel.settings.Store(blocklistSettings(true, raw))
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list fetch")
	return h
}

func restart(t *testing.T, h *harness) {
	t.Helper()
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	h.a = h.newAgent()
	h.a.sweepEvery = time.Hour
}

func TestBlocklistFetchedOnceAndLoadedWithoutPanel(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h := startWithBlocklist(t, sink, raw)
	if !bytes.Equal(storedBlocklist(t, h.dir), raw) {
		t.Fatal("the stored file is not the served one")
	}
	pushSettings(t, h, 1, blocklistSettings(true, raw))
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 {
		t.Fatalf("the same digest was fetched again: requests=%d", n)
	}

	restart(t, h)
	sink.set(nil)
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list from disk")
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 {
		t.Fatalf("a restart fetched the stored list: requests=%d", n)
	}

	restart(t, h)
	sink.set(nil)
	h.panel.srv.Close()
	h.start()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list from disk without the panel")
}

// The newer digest comes only in a HelloAck, so the saved state still names the older one.
func TestBlocklistFromHelloAckSurvivesRestartWithoutPanel(t *testing.T) {
	sink := &blocklistSink{}
	first, second := testBlocklist(t, "ads.example.com"), testBlocklist(t, "track.example.com")
	h := startWithBlocklist(t, sink, first)
	pushSettings(t, h, 1, blocklistSettings(true, first))
	serveBlocklist(h.panel, second)
	h.panel.settings.Store(blocklistSettings(true, second))
	h.panel.dropConn()
	eventually(t, func() bool { return sink.holds(t, second) }, "block list named by the HelloAck")

	restart(t, h)
	sink.set(nil)
	h.panel.srv.Close()
	h.start()
	eventually(t, func() bool { return sink.holds(t, second) }, "newer block list from disk without the panel")
}

func TestBlocklistEmptyDigestKeepsTheList(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h := startWithBlocklist(t, sink, raw)
	pushSettings(t, h, 1, blocklistSettings(true, nil))
	blocklistIdle(t, h.a)
	if _, sets := sink.state(); !sink.holds(t, raw) || sets != 1 || !bytes.Equal(storedBlocklist(t, h.dir), raw) {
		t.Fatalf("an empty digest touched the list: sets=%d", sets)
	}
	if n := networkFetchCount(h.panel); n != 1 {
		t.Fatalf("an empty digest was fetched: requests=%d", n)
	}
}

func TestBlocklistResolverOffAndOn(t *testing.T) {
	sink := &blocklistSink{}
	first, second := testBlocklist(t, "ads.example.com"), testBlocklist(t, "track.example.com")
	h := startWithBlocklist(t, sink, first)
	pushSettings(t, h, 1, blocklistSettings(false, first))
	blocklistIdle(t, h.a)
	if l, _ := sink.state(); l != nil {
		t.Fatal("a switched off resolver still holds the list")
	}
	if !bytes.Equal(storedBlocklist(t, h.dir), first) {
		t.Fatal("switching off removed the file")
	}
	serveBlocklist(h.panel, second)
	pushSettings(t, h, 2, blocklistSettings(false, second))
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 {
		t.Fatalf("a switched off resolver fetched: requests=%d", n)
	}
	pushSettings(t, h, 3, blocklistSettings(true, nil))
	blocklistIdle(t, h.a)
	if !sink.holds(t, first) {
		t.Fatal("switching on did not load the stored list")
	}
	pushSettings(t, h, 4, blocklistSettings(true, second))
	eventually(t, func() bool { return sink.holds(t, second) }, "new block list once on")
}

// loggedHarness is a blocklistHarness whose log the test reads.
func loggedHarness(t *testing.T, sink *blocklistSink) (*harness, *netstest.LogBuffer) {
	t.Helper()
	logs := &netstest.LogBuffer{}
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) {
		c.SetBlocklist, c.Log = sink.set, slog.New(slog.NewTextHandler(logs, nil))
	}})
	h.a.sweepEvery = time.Hour
	return h, logs
}

// manualPauses makes the test fire every pause of the loop and see how long it asked to be. Call it before start.
func manualPauses(a *Agent) (pauses chan time.Duration, fire chan time.Time) {
	pauses, fire = make(chan time.Duration, 32), make(chan time.Time)
	a.backoffMin = time.Second
	a.blocklistAfter = func(d time.Duration) <-chan time.Time {
		pauses <- d
		return fire
	}
	return pauses, fire
}

// wantPause takes the next pause, which is want give or take the jitter of a fifth.
func wantPause(t *testing.T, pauses chan time.Duration, want time.Duration) {
	t.Helper()
	select {
	case got := <-pauses:
		if got < want*8/10 || got > want*12/10 {
			t.Fatalf("pause of %v, want about %v", got, want)
		}
	case <-time.After(8 * time.Second):
		t.Fatalf("no pause of about %v", want)
	}
}

func firePause(t *testing.T, fire chan time.Time) {
	t.Helper()
	select {
	case fire <- time.Time{}:
	case <-time.After(8 * time.Second):
		t.Fatal("the loop does not wait out a pause")
	}
}

// The pause doubles up to the cap, neither a wake nor a new session cuts it short, and a new digest starts it over.
func TestBlocklistPause(t *testing.T) {
	sink := &blocklistSink{}
	first, second := testBlocklist(t, "ads.example.com"), testBlocklist(t, "track.example.com")
	h := blocklistHarness(t, sink)
	pauses, fire := manualPauses(h.a)
	if err := os.WriteFile(filepath.Join(h.dir, blocklistFileName), first, 0o600); err != nil {
		t.Fatal(err)
	}
	serveBlocklist(h.panel, testBlocklist(t, "other.example.com")) // not the file the settings name
	h.panel.settings.Store(blocklistSettings(true, second))
	h.start()
	h.waitConnected()
	wantPause(t, pauses, time.Second)

	old := h.a.cur.Load()
	h.panel.dropConn()
	h.waitConnected()
	eventually(t, func() bool { s := h.a.cur.Load(); return s != nil && s != old }, "a new session")
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 {
		t.Fatalf("a wake or a new session cut the pause short: requests=%d", n)
	}
	if !sink.holds(t, first) || !bytes.Equal(storedBlocklist(t, h.dir), first) {
		t.Fatal("a file with another digest replaced the list")
	}

	for _, seconds := range []time.Duration{2, 4, 8, 16, 32, 64, 128, 256, 512, 600, 600} {
		firePause(t, fire)
		wantPause(t, pauses, seconds*time.Second)
	}

	third := testBlocklist(t, "pixel.example.com")
	pushSettings(t, h, 1, blocklistSettings(true, third))
	wantPause(t, pauses, time.Second)
	serveBlocklist(h.panel, third)
	firePause(t, fire)
	eventually(t, func() bool { return sink.holds(t, third) }, "block list after the pause")
}

// Restored settings name another list, and the panel serves it, but no session is up: the fake panel would answer a request.
func TestBlocklistNotAskedWithoutPanelSession(t *testing.T) {
	sink := &blocklistSink{}
	first, second := testBlocklist(t, "ads.example.com"), testBlocklist(t, "track.example.com")
	h := blocklistHarness(t, sink)
	if err := os.WriteFile(filepath.Join(h.dir, blocklistFileName), first, 0o600); err != nil {
		t.Fatal(err)
	}
	serveBlocklist(h.panel, second)
	h.panel.blackhole.Store(true)
	h.panel.settings.Store(blocklistSettings(true, second))
	if res := h.a.applyDesired(context.Background(), &pb.DesiredState{Revision: 1, Settings: blocklistSettings(true, second)}); res.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
		t.Fatalf("persist the settings: %+v", res)
	}
	h.a.helloTimeout = time.Second
	h.start()
	eventually(t, func() bool { return sink.holds(t, first) }, "block list from disk")
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 0 {
		t.Fatalf("asked without a session: requests=%d", n)
	}
	h.panel.blackhole.Store(false)
	eventually(t, func() bool { return sink.holds(t, second) }, "block list once the panel answers")
}

func TestBlocklistDamagedCacheIsFetchedAgain(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h, logs := loggedHarness(t, sink)
	if err := os.WriteFile(filepath.Join(h.dir, blocklistFileName), raw[:len(raw)-4], 0o600); err != nil {
		t.Fatal(err)
	}
	serveBlocklist(h.panel, raw)
	h.panel.settings.Store(blocklistSettings(true, raw))
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list instead of the damaged one")
	if !strings.Contains(logs.String(), "blocklist_cache_unavailable") || !bytes.Equal(storedBlocklist(t, h.dir), raw) {
		t.Fatalf("no warning, or the file was not replaced: %s", logs.String())
	}
}

func TestBlocklistBusyRetryIsQuiet(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h, logs := loggedHarness(t, sink)
	serveBlocklist(h.panel, raw)
	h.panel.mu.Lock()
	h.panel.fetchBusy = 1
	h.panel.mu.Unlock()
	h.panel.settings.Store(blocklistSettings(true, raw))
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list after a busy answer")
	if n := networkFetchCount(h.panel); n != 2 {
		t.Fatalf("requests=%d, want two", n)
	}
	if strings.Contains(logs.String(), "blocklist_unavailable") {
		t.Fatalf("a busy panel was warned about: %s", logs.String())
	}
}

// The file has the digest the settings name, so another try would bring the same one.
func TestBlocklistUnreadableFileIsNotAskedAgain(t *testing.T) {
	sink := &blocklistSink{}
	newer := gzipped(t, []byte("# mistgate blocklist 2\ntrack.example.com\n"))
	h, logs := loggedHarness(t, sink)
	pauses, _ := manualPauses(h.a)
	serveBlocklist(h.panel, newer)
	h.panel.settings.Store(blocklistSettings(true, newer))
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return strings.Contains(logs.String(), "blocklist_unavailable") }, "warning about the file")
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 || len(pauses) != 0 {
		t.Fatalf("an unreadable file is asked for again: requests=%d pauses=%d", n, len(pauses))
	}
	raw := testBlocklist(t, "ads.example.com")
	serveBlocklist(h.panel, raw)
	pushSettings(t, h, 1, blocklistSettings(true, raw))
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list of the new digest")
}

// A directory where the file belongs: nothing can be stored there.
func TestBlocklistUsedWhenItCannotBeStored(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h, logs := loggedHarness(t, sink)
	pauses, _ := manualPauses(h.a)
	if err := os.Mkdir(filepath.Join(h.dir, blocklistFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	serveBlocklist(h.panel, raw)
	h.panel.settings.Store(blocklistSettings(true, raw))
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list that cannot be stored")
	blocklistIdle(t, h.a)
	if n := networkFetchCount(h.panel); n != 1 || len(pauses) != 0 {
		t.Fatalf("a list in use is asked for again: requests=%d pauses=%d", n, len(pauses))
	}
	if !strings.Contains(logs.String(), "blocklist_store_failed") {
		t.Fatalf("no warning: %s", logs.String())
	}
}

func TestBlocklistFailureIsRetried(t *testing.T) {
	sink := &blocklistSink{}
	raw := testBlocklist(t, "ads.example.com")
	h := blocklistHarness(t, sink)
	h.panel.settings.Store(blocklistSettings(true, raw)) // no file yet: the panel answers "not found"
	h.start()
	h.waitConnected()
	eventually(t, func() bool { return networkFetchCount(h.panel) >= 2 }, "retry after a failed fetch")
	serveBlocklist(h.panel, raw)
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list after the retries")
}

// paddedGzip adds empty gzip members, which unpack to nothing, until the file has exactly size bytes.
func paddedGzip(t *testing.T, raw []byte, size int) []byte {
	t.Helper()
	w := gzip.NewWriter(io.Discard)
	member := func(extra int) []byte {
		var b bytes.Buffer
		w.Reset(&b)
		w.Extra = make([]byte, extra)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	overhead := len(member(1)) - 1
	out := bytes.Clone(raw)
	for len(out) < size {
		n := size - len(out) - overhead
		if n > 60000 {
			n = 30000 // leaves room for one more member
		}
		out = append(out, member(n)...)
	}
	if len(out) != size {
		t.Fatalf("padded file is %d bytes, want %d", len(out), size)
	}
	return out
}

// textOfSize is a list of exactly size bytes whose last name stays a good name with its last letter cut off.
func textOfSize(size int) []byte {
	const tail = "a.example.com\nb.example.com"
	b := bytes.NewBufferString(blocklistHead)
	for n := size - len(blocklistHead) - len(tail); n > 0; {
		line := min(n, 1024)
		if n-line == 1 {
			line--
		}
		b.WriteString("#" + strings.Repeat("x", line-2) + "\n")
		n -= line
	}
	b.WriteString(tail)
	return b.Bytes()
}

func TestBlocklistSizeLimitsAreInclusive(t *testing.T) {
	want, err := core.ReadBlocklist(strings.NewReader(blocklistHead + "a.example.com\nb.example.com\n"))
	if err != nil {
		t.Fatal(err)
	}
	small := gzipped(t, textOfSize(1000))
	for name, c := range map[string]struct {
		raw []byte
		ok  bool
	}{
		"file at the limit":   {paddedGzip(t, small, maxBlocklistFile), true},
		"file over the limit": {paddedGzip(t, small, maxBlocklistFile+1), false},
		"text at the limit":   {gzipped(t, textOfSize(maxBlocklistText)), true},
		"text over the limit": {gzipped(t, textOfSize(maxBlocklistText+1)), false},
	} {
		list, _, err := parseBlocklist(c.raw)
		if c.ok && (err != nil || !reflect.DeepEqual(list, want)) {
			t.Errorf("%s: refused: %v", name, err)
		}
		if !c.ok && (err == nil || list != nil) {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Each file has the digest the settings name, and is still refused.
func TestBlocklistBadFileKeepsTheList(t *testing.T) {
	old := testBlocklist(t, "ads.example.com")
	good := testBlocklist(t, "track.example.com")
	for name, raw := range map[string][]byte{
		"not gzip":        []byte("ads.example.com\n"),
		"cut off":         good[:len(good)-4],
		"another version": gzipped(t, []byte("# mistgate blocklist 2\ntrack.example.com\n")),
		"too large":       paddedGzip(t, good, maxBlocklistFile+1),
	} {
		t.Run(name, func(t *testing.T) {
			sink := &blocklistSink{}
			h := blocklistHarness(t, sink)
			if err := os.WriteFile(filepath.Join(h.dir, blocklistFileName), old, 0o600); err != nil {
				t.Fatal(err)
			}
			serveBlocklist(h.panel, raw)
			if err := h.a.fetchBlocklist(context.Background(), fileSHA(raw)); err == nil {
				t.Fatal("accepted")
			}
			if _, sets := sink.state(); sets != 0 || !bytes.Equal(storedBlocklist(t, h.dir), old) {
				t.Fatalf("a bad file replaced the list: sets=%d", sets)
			}
		})
	}
}

// io.Copy, which the link download uses, must not get around the limit of a download.
func TestLimitedBufferHoldsUnderCopy(t *testing.T) {
	over := limitedBuffer{max: 4}
	if _, err := io.Copy(&over, struct{ io.Reader }{strings.NewReader("12345")}); err == nil {
		t.Fatalf("kept %d bytes over a limit of 4", over.buf.Len())
	}
	exact := limitedBuffer{max: 4}
	if _, err := io.Copy(&exact, struct{ io.Reader }{strings.NewReader("1234")}); err != nil || exact.buf.String() != "1234" {
		t.Fatalf("at the limit: %q, %v", exact.buf.String(), err)
	}
}

// A link-only node takes the list from the /fetch/ route with its session's token.
func TestBlocklistOverTheLink(t *testing.T) {
	const token = "session-fetch-token"
	raw := testBlocklist(t, "ads.example.com")
	a, _, _ := newLinkUpdateAgent(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+strings.Repeat("p", 24)+"/fetch/nod_alice/"+blocklistBundleName || r.Header.Get("Authorization") != "Bearer "+token {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(raw)
	}))
	sink := &blocklistSink{}
	a.cfg.SetBlocklist = sink.set
	a.log, a.backoffMin, a.blocklistWake = slog.New(slog.DiscardHandler), time.Hour, make(chan struct{}, 1)
	a.blocklistAfter = time.After
	a.cur.Store(&session{}) // the loop asks only while a session is up; the link download does not use it
	secret := token
	a.fetchToken.Store(&secret)
	a.settings.Store(blocklistSettings(true, raw))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.blocklistLoop(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(t, func() bool { return sink.holds(t, raw) }, "block list over the link")
}
