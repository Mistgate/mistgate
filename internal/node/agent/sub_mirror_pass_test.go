package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/reqlimit"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	passNode   = "nod_mirror"
	passSecret = "7.pass-secret-of-the-node"
	mirrorKey  = "Bearer AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // the shape of a device's key: 32 bytes

	// The machine may be busy (-race beside other packages): what must arrive has passLong, and a time that must run out only
	// after something arrived is passShort.
	passLong  = 30 * time.Second
	passShort = 2 * time.Second
)

// passPanel is a panel behind TLS on loopback that keeps what it was asked.
type passPanel struct {
	*httptest.Server
	mu     sync.Mutex
	answer http.HandlerFunc
	got    []*http.Request
	bodies []string
}

func newPassPanel(t *testing.T) *passPanel {
	p := &passPanel{answer: panelSays(200, "live")}
	p.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.got, p.bodies = append(p.got, r.Clone(context.Background())), append(p.bodies, string(body))
		answer := p.answer
		p.mu.Unlock()
		answer(w, r)
	}))
	p.Config.ErrorLog = log.New(io.Discard, "", 0)
	p.StartTLS()
	t.Cleanup(p.Close)
	return p
}

func (p *passPanel) set(answer http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = answer
}

func (p *passPanel) asked() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.got)
}

func (p *passPanel) last() (*http.Request, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.got[len(p.got)-1], p.bodies[len(p.bodies)-1]
}

func (p *passPanel) roots() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(p.Certificate())
	return pool
}

// panelSays is an answer the panel gave a pass it trusts.
func panelSays(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type passSite struct {
	*mirrorSite
	logs *lockedBuffer
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// newPassSite is a mirror that passes to base and keeps one snapshot: of the list, for mirrorHWID of mirrorTokA.
func newPassSite(t *testing.T, base string, roots *x509.CertPool) *passSite {
	t.Helper()
	s := &passSite{newMirrorSite(t), &lockedBuffer{}}
	s.m.log = slog.New(slog.NewTextHandler(s.logs, nil))
	s.apply(1, s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 1, submirror.Answer{Body: []byte("list")}))
	s.h.name, s.h.limit = mirrorName, reqlimit.New(0, 0, 1)
	s.h.pass = newMirrorPass(passNode, &mirrorRole{Name: mirrorName, BaseURL: base + mirrorPrefix, PassSecret: passSecret}, time.Now)
	s.h.pass.roots = roots
	s.h.pass.patient()
	return s
}

func passTo(t *testing.T, p *passPanel) *passSite { return newPassSite(t, p.URL, p.roots()) }

// patient gives the panel all the time a busy machine may need, and no failure is a wait in vain.
func (p *mirrorPass) patient() {
	p.dialWait, p.snapshotWait, p.panelWait, p.sealedWait, p.vain = passLong, passLong, passLong, passLong, passLong
}

func (s *passSite) closedBreaker() { s.h.pass.until = time.Time{} }

func (s *passSite) send(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func passRequest(method, path, body string, header ...string) *http.Request {
	req := mirrorRequest(method, path, header...)
	if body != "" {
		req.Body, req.ContentLength = io.NopCloser(strings.NewReader(body)), int64(len(body))
	}
	return req
}

// list is the fetch the snapshot answers.
func (s *passSite) list() *httptest.ResponseRecorder {
	return s.app(mirrorTokA, mirrorHappUA, mirrorHWID)
}

func live(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if rec.Code != status || rec.Body.String() != body {
		t.Errorf("%s: %d %.80q, want %d %.80q", what, rec.Code, rec.Body.String(), status, body)
	}
}

func TestSubMirrorPassFresh(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	link := mirrorPrefix + "/" + mirrorTokA
	for _, c := range []struct {
		method, path, body string
		header             []string
	}{
		{"GET", link + "?format=sing-box&x=1", "", []string{"User-Agent", mirrorHappUA, "X-HWID", mirrorHWID, "If-None-Match", `"e1"`}},
		{"HEAD", link, "", []string{"User-Agent", mirrorHappUA}},
		{"GET", link, "", []string{"User-Agent", mirrorChrome, "Cookie", "mg_page=abc"}},
		{"POST", link + "/unlock", `{"password":"p"}`, []string{"Content-Type", "application/json"}},
		{"POST", link + "/client/enrol", `{"hwid":"h"}`, []string{"Content-Type", "application/json"}},
		{"GET", mirrorPrefix + "/client/sync", "", []string{"Authorization", mirrorKey, "Mistgate-Nonce", "bm9uY2U", "X-Mistgate-Caps", "mirrors=1"}},
		{"POST", mirrorPrefix + "/client/leave", "", []string{"Authorization", mirrorKey}},
		{"POST", mirrorPrefix + "/client/sealed", "\x00\xff sealed \r\n", []string{"Content-Type", "application/octet-stream"}},
	} {
		p.set(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Mistgate-Signature", "c2ln")
			panelSays(200, "live")(w, r)
		})
		rec := s.send(passRequest(c.method, c.path, c.body, c.header...))
		want := "live"
		if c.method == "HEAD" {
			want = ""
		}
		got, body := p.last()
		if rec.Code != 200 || (c.method != "HEAD" && rec.Body.String() != want) || rec.Header().Get("Mistgate-Signature") != "c2ln" {
			t.Errorf("%s %s: %d %q %v", c.method, c.path, rec.Code, rec.Body.String(), rec.Header())
		}
		if got.Method != c.method || got.URL.RequestURI() != c.path || body != c.body || got.Host != s.h.pass.base.Host {
			t.Errorf("%s %s reached the panel as %s %s %q for %s", c.method, c.path, got.Method, got.URL.RequestURI(), body, got.Host)
		}
		for i := 0; i < len(c.header); i += 2 {
			if got.Header.Get(c.header[i]) != c.header[i+1] {
				t.Errorf("%s: %s became %q", c.path, c.header[i], got.Header.Get(c.header[i]))
			}
		}
		if got.Header.Get(subclient.MirrorHeader) != passNode+" "+passSecret || got.Header.Get(subclient.MirrorClientHeader) != "192.0.2.1" {
			t.Errorf("%s: the pass is %q for %q", c.path, got.Header.Get(subclient.MirrorHeader), got.Header.Get(subclient.MirrorClientHeader))
		}
	}
	if last, failed, served := s.m.lastPass.Load(), s.m.passFailed.Load(), s.m.snapshotsServed.Load(); last != mirrorNow.Unix() || failed != 0 || served != 0 {
		t.Errorf("last pass %d, failed %d, served %d", last, failed, served)
	}
	// An answer larger than what is read first arrives whole.
	big := strings.Repeat("x", mirrorPassBuffer*2+17)
	p.set(panelSays(200, big))
	if rec := s.list(); rec.Body.String() != big {
		t.Errorf("a large answer: %d bytes of %d", rec.Body.Len(), len(big))
	}
}

// What goes on to the panel and what comes back.
func TestSubMirrorPassHeaders(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	base := "https://" + s.h.pass.base.Host
	req := passRequest("POST", mirrorPrefix+"/"+mirrorTokA+"/dns", "{}",
		"Origin", "https://"+mirrorName, "Accept-Encoding", "br, gzip", subclient.MirrorClientHeader, "8.8.8.8",
		"Forwarded", "for=8.8.8.8", "X-Forwarded-For", "8.8.8.8", "X-Forwarded-Proto", "http", "X-Real-IP", "8.8.8.8",
		"CF-Connecting-IP", "8.8.8.8", "Referer", "https://"+mirrorName+mirrorPrefix+"/"+mirrorTokA,
		"Connection", "X-Hop", "X-Hop", "1", "Keep-Alive", "1", "Proxy-Authorization", "1", "Te", "gzip", "Upgrade", "websocket")
	req.RemoteAddr = "[::ffff:203.0.113.9]:5000"
	s.send(req)
	got, _ := p.last()
	for name, want := range map[string]string{
		"Origin": base, "Accept-Encoding": "br, gzip", subclient.MirrorClientHeader: "203.0.113.9", "User-Agent": "",
		"Forwarded": "", "X-Forwarded-For": "", "X-Forwarded-Proto": "", "X-Real-Ip": "", "Cf-Connecting-Ip": "", "Referer": "",
		"X-Hop": "", "Keep-Alive": "", "Proxy-Authorization": "", "Te": "", "Upgrade": "",
	} {
		if got.Header.Get(name) != want {
			t.Errorf("to the panel, %s: %q, want %q", name, got.Header.Get(name), want)
		}
	}
	for _, origin := range []string{"https://evil.example", "http://" + mirrorName, "null"} {
		s.send(passRequest("POST", mirrorPrefix+"/"+mirrorTokA+"/dns", "{}", "Origin", origin))
		if got, _ := p.last(); got.Header.Get("Origin") != origin {
			t.Errorf("origin %q became %q", origin, got.Header.Get("Origin"))
		}
	}

	p.set(func(w http.ResponseWriter, r *http.Request) {
		for name, value := range map[string]string{
			"Server": "nginx", "Via": "1.1 x", "Alt-Svc": "h3", "NEL": "{}", "Report-To": "{}", "Strict-Transport-Security": "max-age=1",
			"CF-RAY": "1", "CF-Cache-Status": "HIT", "Keep-Alive": "timeout=5",
			"ETag": `"e2"`, "Content-Encoding": "gzip", "Retry-After": "9", "Profile-Title": "t",
		} {
			w.Header().Set(name, value)
		}
		w.Header().Add("Set-Cookie", "a=1; Path=/k3xq8/x")
		w.Header().Add("Set-Cookie", "b=2")
		panelSays(200, "not really gzip")(w, r)
	})
	rec := s.send(passRequest("GET", mirrorPrefix+"/"+mirrorTokA, "", "User-Agent", mirrorHappUA, "Accept-Encoding", "gzip"))
	live(t, "the bytes as they are", rec, 200, "not really gzip")
	h := rec.Header()
	for _, name := range []string{subclient.MirrorHeader, "Server", "Via", "Alt-Svc", "Nel", "Report-To", "Strict-Transport-Security",
		"Cf-Ray", "Cf-Cache-Status", "Date", "Keep-Alive", "Connection"} {
		if h.Get(name) != "" {
			t.Errorf("to the client, %s: %q", name, h.Get(name))
		}
	}
	if h.Get("Etag") != `"e2"` || h.Get("Content-Encoding") != "gzip" || h.Get("Retry-After") != "9" || h.Get("Profile-Title") != "t" ||
		len(h.Values("Set-Cookie")) != 2 || h.Get("Content-Length") != "15" {
		t.Errorf("to the client: %v", h)
	}
}

// A request a mirror has passed on already is not passed again, nor one for a path the panel would not route.
func TestSubMirrorPassOnlyWhatIsItsOwn(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	link := mirrorPrefix + "/" + mirrorTokA
	for what, req := range map[string]*http.Request{
		"a loop":          passRequest("GET", link, "", subclient.MirrorHeader, "nod_other 1.s"),
		"an empty mark":   passRequest("GET", link, "", subclient.MirrorHeader, ""),
		"outside":         passRequest("GET", "/other/"+mirrorTokA, ""),
		"the prefix only": passRequest("GET", mirrorPrefix, ""),
		"a double slash":  passRequest("GET", link+"//devices", ""),
		"dot segments":    passRequest("GET", mirrorPrefix+"/x/../"+mirrorTokA, ""),
		"a preview bot":   passRequest("GET", link, "", "User-Agent", "TelegramBot (like TwitterBot)"),
	} {
		wantAnswer(t, what, s.send(req), "decoy")
	}
	if p.asked() != 0 {
		t.Errorf("the panel was asked %d times", p.asked())
	}
	s.h.limit = reqlimit.New(mirrorRate, mirrorBurst, mirrorSources)
	s.h.limit.Now = func() time.Time { return mirrorNow } // stands still: a slow run gets no more requests
	for range mirrorBurst + 3 {
		s.list()
	}
	if p.asked() != mirrorBurst {
		t.Errorf("the panel was asked %d times, want %d", p.asked(), mirrorBurst)
	}
}

func TestSubMirrorPassPanelAway(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0") // takes connections and never speaks
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer closed.Close()
	stop := make(chan struct{})
	defer close(stop)

	unmarked := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "a foreign page")
		}
	}
	for what, c := range map[string]struct {
		answer http.HandlerFunc
		base   string
		roots  *x509.CertPool
	}{
		"refused": {base: "https://" + closed.Addr().String()},
		"silent":  {base: "https://" + silent.Addr().String()},
		"slow headers": {answer: func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-stop:
			}
		}},
		"cut after 16 KB": {answer: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
			w.Header().Set("Content-Length", "100000")
			_, _ = w.Write(bytes.Repeat([]byte{'x'}, 16<<10))
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}},
		"unmarked 200":      {answer: unmarked(200)},
		"unmarked 403":      {answer: unmarked(403)},
		"unmarked 502":      {answer: unmarked(502)},
		"wrong certificate": {roots: x509.NewCertPool()},
	} {
		t.Run(what, func(t *testing.T) {
			p := newPassPanel(t)
			if c.answer != nil {
				p.set(c.answer)
			}
			base, roots := p.URL, p.roots()
			if c.base != "" {
				base = c.base
			}
			if c.roots != nil {
				roots = c.roots
			}
			s := newPassSite(t, base, roots)
			switch what {
			case "refused": // only now: a server started after it could get the same port
				_ = closed.Close()
			// these two end only by the clock
			case "silent":
				s.h.pass.dialWait = 100 * time.Millisecond
			case "slow headers":
				s.h.pass.snapshotWait, s.h.pass.panelWait = 100*time.Millisecond, 100*time.Millisecond
			}
			began := time.Now()
			wantAnswer(t, "with a snapshot", s.list(), "200 list")
			if d := time.Since(began); d >= passLong {
				t.Errorf("waited %v", d)
			}
			s.closedBreaker()
			wantAnswer(t, "a new device", s.app(mirrorTokA, mirrorHappUA, ""), "retry 3600")
			s.closedBreaker()
			wantAnswer(t, "a new device posts", s.send(passRequest("POST", mirrorPrefix+"/"+mirrorTokA+"/unlock", "{}")), "json")
			s.closedBreaker()
			wantAnswer(t, "a stranger", s.app(mirrorTokB, mirrorHappUA, mirrorHWID), "decoy")
			s.closedBreaker()
			wantAnswer(t, "sync", s.send(passRequest("GET", mirrorPrefix+"/client/sync", "", "Authorization", mirrorKey)), "json")
			if last, failed := s.m.lastPass.Load(), s.m.passFailed.Load(); failed != 5 || last != 0 {
				t.Errorf("last pass %d, failed %d", last, failed)
			}
			logs := s.logs.String()
			if !strings.Contains(logs, "sub_mirror_panel_away") {
				t.Errorf("nothing was said: %s", logs)
			}
			u, _ := url.Parse(base)
			for _, secret := range []string{mirrorTokA, mirrorTokB, mirrorPrefix, passSecret, passNode, subclient.CanonHWID(mirrorHWID),
				mirrorHWID, u.Host, mirrorKey[7:], "err="} {
				if strings.Contains(logs, secret) {
					t.Errorf("logged %q: %s", secret, logs)
				}
			}
		})
	}
}

// What the panel says with its mark is its word, whatever it is.
func TestSubMirrorPassWordOfThePanel(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	p.set(panelSays(500, "boom"))
	wantAnswer(t, "500 with a snapshot", s.list(), "200 list")
	live(t, "500 for a new device", s.app(mirrorTokA, mirrorHappUA, ""), 500, "boom")
	live(t, "500 of the page", s.app(mirrorTokA, mirrorChrome, mirrorHWID), 500, "boom")
	live(t, "500 of a post", s.send(passRequest("POST", mirrorPrefix+"/"+mirrorTokA+"/unlock", "{}")), 500, "boom")
	p.set(panelSays(429, "slow down"))
	wantAnswer(t, "429 with a snapshot", s.list(), "200 list")
	live(t, "429 for a new device", s.app(mirrorTokA, mirrorHappUA, ""), 429, "slow down")
	p.set(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(subclient.MirrorHeader, subclient.MirrorDecoy)
		w.WriteHeader(404)
	})
	wantAnswer(t, "the panel's decoy", s.list(), "decoy")
	if failed := s.m.passFailed.Load(); p.asked() != 7 || failed != 0 || s.logs.String() != "" {
		t.Errorf("asked %d, failed %d, logs %s", p.asked(), failed, s.logs)
	}
}

// heldAnswer is an answer that waits: arrived gets every request, release lets them go.
func heldAnswer() (answer http.HandlerFunc, arrived chan struct{}, release chan struct{}) {
	arrived, release = make(chan struct{}, 64), make(chan struct{})
	return func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-release:
			panelSays(200, "live")(w, r)
		case <-r.Context().Done():
		}
	}, arrived, release
}

func TestSubMirrorPassBreaker(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	p.set(func(http.ResponseWriter, *http.Request) {
		time.Sleep(200 * time.Millisecond) // more than vain
		panic(http.ErrAbortHandler)
	})
	clock := mirrorNow
	s.h.pass.now = func() time.Time { return clock }
	s.h.pass.vain = 100 * time.Millisecond
	wantAnswer(t, "waiting in vain", s.list(), "200 list")
	wantAnswer(t, "right after", s.list(), "200 list")
	if p.asked() != 1 {
		t.Fatalf("the panel was asked %d times while away", p.asked())
	}
	clock = clock.Add(mirrorAway)

	// One request looks; the others do not wait for it.
	answer, arrived, release := heldAnswer()
	p.set(answer)
	probe := make(chan *httptest.ResponseRecorder)
	go func() { probe <- s.list() }()
	<-arrived
	wantAnswer(t, "beside the probe", s.list(), "200 list")
	if p.asked() != 2 {
		t.Fatalf("two tries at once: %d", p.asked())
	}
	close(release)
	live(t, "the probe", <-probe, 200, "live")
	if !s.h.pass.until.IsZero() {
		t.Error("the panel is back and the requests still go one by one")
	}
	live(t, "back", s.list(), 200, "live")

	// What fails at once, or began well and was cut, stops nobody else, not even as the probe: anyone with a link can bring
	// it about. The log tells of a change once a minute at most.
	failing := map[string]http.HandlerFunc{
		"a foreign answer": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(431) },
		"a hang-up":        func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"a cut answer": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
			_, _ = io.WriteString(w, "the beginning")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond) // long enough to be in vain, had it not begun
			panic(http.ErrAbortHandler)
		},
	}
	for what, answer := range failing {
		s.h.pass.vain = passLong
		if what == "a cut answer" {
			s.h.pass.vain = 50 * time.Millisecond
		}
		for _, probing := range []bool{false, true} {
			s.closedBreaker()
			if probing {
				s.h.pass.until = clock
			}
			before := p.asked()
			p.set(answer)
			wantAnswer(t, what, s.list(), "200 list")
			p.set(panelSays(200, "live"))
			live(t, "the next request after "+what, s.list(), 200, "live")
			if p.asked() != before+2 {
				t.Fatalf("%s: the panel was asked %d times", what, p.asked()-before)
			}
		}
	}
	// A connection that took long before a refusal that came at once is no wait for the panel.
	p.set(failing["a foreign answer"])
	s.h.pass.vain = passShort
	s.h.pass.dialAt = func(addr string) string { time.Sleep(passShort + 100*time.Millisecond); return addr }
	wantAnswer(t, "a slow connection", s.list(), "200 list")
	if s.h.pass.dialAt = nil; !s.h.pass.until.IsZero() {
		t.Error("a slow connection stopped the others")
	}
	// An answer that began shows the panel is there, also to a probe: the others need not go one by one any more.
	p.set(failing["a cut answer"])
	s.h.pass.until = clock
	wantAnswer(t, "a cut probe", s.list(), "200 list")
	if !s.h.pass.until.IsZero() {
		t.Error("the panel began an answer and the requests still go one by one")
	}
	// One slow request says nothing while others are answered.
	arrived, release = make(chan struct{}, 1), make(chan struct{})
	p.set(func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-release
		time.Sleep(100 * time.Millisecond) // more than vain
		panic(http.ErrAbortHandler)
	})
	s.h.pass.vain = 50 * time.Millisecond
	slow := make(chan *httptest.ResponseRecorder)
	go func() { slow <- s.list() }()
	<-arrived
	p.set(panelSays(200, "live"))
	live(t, "beside a slow request", s.list(), 200, "live")
	close(release)
	wantAnswer(t, "the slow request", <-slow, "200 list")
	if !s.h.pass.until.IsZero() {
		t.Fatal("one slow request stopped the others") // the next steps would wait for it
	}

	if got := s.logs.String(); strings.Count(got, "sub_mirror_panel_away") != 1 || strings.Contains(got, "sub_mirror_panel_back") {
		t.Errorf("within a minute the log said %s", got)
	}
	s.h.pass.said = time.Time{}
	live(t, "a minute later", s.list(), 200, "live")
	if got := s.logs.String(); strings.Count(got, "sub_mirror_panel_back") != 1 {
		t.Errorf("the log said %s", got)
	}

	// A client that goes away says nothing about the panel, and gives the probe back.
	leave := func(what string) {
		t.Helper()
		answer, arrived, _ := heldAnswer()
		p.set(answer)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.send(passRequest("GET", mirrorPrefix+"/"+mirrorTokA, "", "User-Agent", mirrorHappUA).WithContext(ctx))
		}()
		<-arrived
		cancel()
		<-done
		p.set(panelSays(200, "live"))
		live(t, what, s.list(), 200, "live")
	}
	leave("after a client left")
	s.h.pass.until = clock // away, and time to look
	leave("after the probing client left")
	if failed := s.m.passFailed.Load(); failed != 10 {
		t.Errorf("failed %d", failed)
	}
}

// So many pass at once and so many of one source: the rest get their snapshots, and one source leaves room for the others.
func TestSubMirrorPassAtOnce(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	answer, arrived, release := heldAnswer()
	p.set(answer)
	from := func(source int) *httptest.ResponseRecorder {
		r := passRequest("GET", mirrorPrefix+"/"+mirrorTokA, "", "User-Agent", mirrorHappUA, "X-HWID", mirrorHWID)
		r.RemoteAddr = "203.0.113." + strconv.Itoa(source) + ":1"
		return s.send(r)
	}
	var wg sync.WaitGroup
	for i := range mirrorPassAtOnce {
		if i == mirrorPassEach {
			wantAnswer(t, "one more of that source", from(0), "200 list")
		}
		wg.Go(func() { live(t, "one of them", from(i/mirrorPassEach), 200, "live") })
		<-arrived
	}
	wantAnswer(t, "one more", from(100), "200 list")
	if p.asked() != mirrorPassAtOnce {
		t.Errorf("asked %d", p.asked())
	}
	close(release)
	wg.Wait()
	p.set(panelSays(200, "live"))
	live(t, "after them", from(0), 200, "live")
	if failed, used := s.m.passFailed.Load(), s.h.pass.places.inUse(); failed != 0 || used != 0 {
		t.Errorf("failed %d, places %d", failed, used)
	}
}

// Bodies in memory are counted: a source that sends them slowly takes its share and no more, and a GET needs no place.
func TestSubMirrorPassBodiesAtOnce(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	post := func(source string, body io.Reader) *httptest.ResponseRecorder {
		r := mirrorRequest("POST", mirrorPrefix+"/"+mirrorTokA+"/unlock")
		r.Body, r.ContentLength, r.RemoteAddr = io.NopCloser(body), -1, source+":1"
		return s.send(r)
	}
	slow, feed := io.Pipe()
	var wg sync.WaitGroup
	for range mirrorBodyEach {
		wg.Go(func() { post("203.0.113.1", slow) })
	}
	eventually(t, func() bool { return s.h.bodies.inUse() == mirrorBodyEach }, "the slow bodies")
	wantAnswer(t, "one more of that source", post("203.0.113.1", strings.NewReader("{}")), "retry 60")
	live(t, "another source", post("203.0.113.2", strings.NewReader("{}")), 200, "live")
	live(t, "a GET", s.app(mirrorTokA, mirrorHappUA, mirrorHWID), 200, "live")
	_ = feed.Close()
	wg.Wait()

	// A body holds its place until it is sent, not until the answer is whole.
	arrived, held := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	defer release() // the panel does not close before its answers end
	p.set(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
		w.(http.Flusher).Flush()
		arrived <- struct{}{}
		<-held
	})
	wg.Go(func() { post("203.0.113.1", strings.NewReader("{}")) })
	<-arrived
	eventually(t, func() bool { return s.h.bodies.inUse() == 0 }, "the place of a body that was sent")
	release()
	wg.Wait()
	if n := s.h.bodies.inUse(); n != 0 {
		t.Errorf("%d places not given back", n)
	}
}

// A body has to arrive soon, and once it has, the panel may take its time.
func TestSubMirrorPassBodyTime(t *testing.T) {
	p := newPassPanel(t)
	p.set(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(700 * time.Millisecond) // more than bodyWait
		panelSays(200, "live")(w, r)
	})
	s := passTo(t, p)
	s.h.bodyWait = 500 * time.Millisecond
	srv := httptest.NewServer(s.h)
	defer srv.Close()
	post := func(body string) string {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(passLong))
		_, _ = io.WriteString(conn, "POST "+mirrorPrefix+"/"+mirrorTokA+"/unlock HTTP/1.1\r\nHost: x\r\nContent-Length: 4\r\n\r\n"+body)
		status, _ := bufio.NewReader(conn).ReadString('\n')
		return strings.TrimSpace(status)
	}
	if got := post("{"); got != "HTTP/1.1 400 Bad Request" || p.asked() != 0 {
		t.Errorf("a body that does not arrive: %q, the panel was asked %d times", got, p.asked())
	}
	if got := post("{  }"); got != "HTTP/1.1 200 OK" {
		t.Errorf("a panel that takes its time: %q", got)
	}
}

// Over HTTP/2 any text arrives as a method. Only those the panel knows here go on.
func TestSubMirrorPassMethods(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	for _, method := range []string{"A B", "CONNECT", "TRACE", "PUT", "OPTIONS"} {
		r := mirrorRequest("GET", mirrorPrefix+"/"+mirrorTokA, "User-Agent", mirrorHappUA)
		r.Method = method
		wantAnswer(t, method, s.send(r), "decoy")
	}
	if p.asked() != 0 || s.m.passFailed.Load() != 0 {
		t.Errorf("asked %d, failed %d", p.asked(), s.m.passFailed.Load())
	}
}

// A body is bounded, read before the pass and never sent twice.
func TestSubMirrorPassBody(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	probe := mirrorPrefix + "/" + mirrorTokA + "/probe"
	if rec := s.send(passRequest("POST", probe, strings.Repeat("x", mirrorPassBody+1))); rec.Code != 413 || p.asked() != 0 {
		t.Fatalf("too large: %d, asked %d", rec.Code, p.asked())
	}
	if rec := s.send(passRequest("POST", probe, strings.Repeat("x", mirrorPassBody))); rec.Code != 200 {
		t.Fatalf("the largest: %d", rec.Code)
	}
	if _, body := p.last(); len(body) != mirrorPassBody {
		t.Fatalf("arrived %d bytes", len(body))
	}
	// The connection of that one is kept; the panel now reads the next request and hangs up.
	p.set(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	wantAnswer(t, "hung up", s.send(passRequest("POST", probe, "report", "Idempotency-Key", "k")), "json")
	if p.asked() != 2 {
		t.Errorf("the request was sent %d times", p.asked()-1)
	}
}

// client/debug never goes through, and without a way to the panel the client API says "later" to a key.
func TestSubMirrorPassClientAPI(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	debug := mirrorPrefix + "/client/debug"
	wantAnswer(t, "debug with a key", s.send(passRequest("POST", debug, strings.Repeat("x", mirrorPassBody+1), "Authorization", mirrorKey)), "json")
	wantAnswer(t, "debug without", s.send(passRequest("POST", debug, "x")), "decoy")
	if p.asked() != 0 {
		t.Fatalf("client/debug reached the panel")
	}
	s.h.pass = nil
	wantAnswer(t, "sealed", s.send(passRequest("POST", mirrorPrefix+"/client/sealed", "sealed")), "decoy")
	for _, path := range []string{"/client/sync", "/client/leave", "/client/debug/decline"} {
		wantAnswer(t, path, s.send(passRequest("GET", mirrorPrefix+path, "", "Authorization", mirrorKey)), "json")
		for _, key := range []string{"", "Bearer short", "Basic " + mirrorKey[7:]} {
			wantAnswer(t, path+" "+key, s.send(passRequest("GET", mirrorPrefix+path, "", "Authorization", key)), "decoy")
		}
	}
}

// The node that is the subscription host of the panel's name dials itself, and still asks for that name.
func TestSubMirrorPassThroughItsOwnHost(t *testing.T) {
	p := newPassPanel(t)
	s := newPassSite(t, "https://sub.example.com", p.roots())
	u, _ := url.Parse(p.URL)
	port, _ := net.LookupPort("tcp", u.Port())
	withSubHostPort(t, uint16(port))
	a := &Agent{}
	a.meta.SubHost = &SubHostMeta{Names: []string{"sub.example.com"}, Path: "/bridge"}
	if got := a.ownHostAddr("other.example.com:443"); got != "other.example.com:443" {
		t.Errorf("another name is dialled at %s", got)
	}
	s.h.pass.dialAt = a.ownHostAddr
	var sni string
	p.TLS.VerifyConnection = func(cs tls.ConnectionState) error { sni = cs.ServerName; return nil }
	live(t, "through itself", s.list(), 200, "live")
	if got, _ := p.last(); sni != "sub.example.com" || got.Host != "sub.example.com" {
		t.Errorf("SNI %q, Host %q", sni, got.Host)
	}
}

// A request waits for a silent panel only as long as it has to: less when a snapshot can stand in.
func TestSubMirrorPassWaits(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	answer, _, release := heldAnswer()
	defer close(release)
	p.set(answer)
	s.h.pass.snapshotWait = 20 * time.Millisecond
	took := func(ask func() *httptest.ResponseRecorder) time.Duration {
		s.closedBreaker()
		began := time.Now()
		ask()
		return time.Since(began)
	}
	if d := took(s.list); d >= passLong {
		t.Errorf("with a snapshot: %v", d)
	}
	s.h.pass.sealedWait = 20 * time.Millisecond
	if d := took(func() *httptest.ResponseRecorder {
		return s.send(passRequest("POST", mirrorPrefix+"/client/sealed", "sealed"))
	}); d >= passLong {
		t.Errorf("a sealed request: %v", d)
	}
	s.h.pass.panelWait = 400 * time.Millisecond
	if d := took(func() *httptest.ResponseRecorder { return s.app(mirrorTokA, mirrorHappUA, "") }); d < 400*time.Millisecond {
		t.Errorf("a new device: %v", d)
	}
}

// slowWriter is a client that takes this long over every write.
type slowWriter struct {
	*httptest.ResponseRecorder
	takes time.Duration
}

func (w slowWriter) Write(p []byte) (int, error) {
	time.Sleep(w.takes)
	return w.ResponseRecorder.Write(p)
}

// A large answer is sent while it arrives. It may take longer than the wait for its beginning, and when it is cut the client
// is cut too instead of taking a part for the whole.
func TestSubMirrorPassLargeAnswer(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	first, rest := strings.Repeat("x", mirrorPassBuffer), "the end"
	answer := func(pause time.Duration, cut bool) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
			_, _ = io.WriteString(w, first)
			w.(http.Flusher).Flush()
			time.Sleep(pause)
			if cut {
				panic(http.ErrAbortHandler)
			}
			_, _ = io.WriteString(w, rest)
		}
	}
	s.h.pass.snapshotWait = passShort // for the beginning, a megabyte
	longer := s.h.pass.snapshotWait + 200*time.Millisecond
	p.set(answer(longer, false))
	if rec := s.list(); rec.Body.String() != first+rest {
		t.Errorf("%d bytes of %d", rec.Body.Len(), len(first)+len(rest))
	}
	// A client that takes its time over the beginning still gets the rest.
	slow := slowWriter{httptest.NewRecorder(), longer}
	s.h.ServeHTTP(slow, passRequest("GET", mirrorPrefix+"/"+mirrorTokA, "", "User-Agent", mirrorHappUA, "X-HWID", mirrorHWID))
	if n := slow.Body.Len(); n != len(first)+len(rest) {
		t.Errorf("a slow client got %d bytes of %d", n, len(first)+len(rest))
	}
	s.h.pass.snapshotWait = passLong
	p.set(answer(100*time.Millisecond, true))
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Error("a part of the answer was sent as the whole")
		}
	}()
	s.list()
}

// Every request has a connection of its own. A HEAD and a 304 say no length that is not theirs.
func TestSubMirrorPassConnectionsAndLengths(t *testing.T) {
	p := newPassPanel(t)
	s := passTo(t, p)
	s.list()
	one, _ := p.last()
	s.list()
	if two, _ := p.last(); one.RemoteAddr == two.RemoteAddr {
		t.Error("two requests shared a connection")
	}
	p.set(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(subclient.MirrorHeader, subclient.MirrorPassed)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "77")
			return
		}
		w.WriteHeader(http.StatusNotModified)
	})
	link := mirrorPrefix + "/" + mirrorTokA
	if got := s.do("HEAD", link, "User-Agent", mirrorHappUA).Header().Get("Content-Length"); got != "77" {
		t.Errorf("HEAD says %q", got)
	}
	if rec := s.list(); rec.Code != 304 || rec.Header().Get("Content-Length") != "" {
		t.Errorf("304 with the length %q", rec.Header().Get("Content-Length"))
	}
}
