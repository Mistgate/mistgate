package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"log"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	mirrorPrefix  = "/k3xq8"
	mirrorHWID    = "0F8FAD5B-D9CB-469F-A165-70867728950E"
	mirrorHappUA  = "Happ/3.2.1 (iPhone; iOS 18.0)"
	mirrorClashUA = "mihomo/1.18.9"
	mirrorChrome  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	mirrorTokA = strings.Repeat("A", 43)
	mirrorTokB = strings.Repeat("B", 43)
)

// defaultMirrorRules are the panel's default rules, as a node will hold them.
func defaultMirrorRules() []mirrorRule {
	var rules []mirrorRule
	for _, r := range subsettings.Defaults().GetRules() {
		rules = append(rules, mirrorRule{r.UaContains, subclient.Kind(r.Format)})
	}
	return rules
}

type mirrorSite struct {
	*mirrorRig
	h *subMirrorHandler
}

func newMirrorSite(t *testing.T, rules ...mirrorRule) *mirrorSite {
	t.Helper()
	r := newMirrorRig(t)
	if rules == nil {
		rules = defaultMirrorRules()
	}
	return &mirrorSite{r, newSubMirrorHandler(r.m, mirrorPrefix, rules, decoy.Handler(), func() time.Time { return r.now })}
}

// record is a snapshot of an app that sends hwid, as the panel would sign it.
func (r *mirrorRig) record(token, hwid string, format submirror.Format, seq uint64, a submirror.Answer) []byte {
	r.t.Helper()
	raw, err := submirror.NewSnapshot(r.priv, token, subclient.CanonHWID(hwid), format, seq, mirrorNow.Add(-time.Hour), mirrorNow.Add(time.Hour), a)
	if err != nil {
		r.t.Fatal(err)
	}
	return raw
}

// put leaves raw on disk as the snapshot of a device and format of token, whatever it holds.
func (r *mirrorRig) put(token, hwid string, format submirror.Format, raw []byte) {
	r.t.Helper()
	dir := r.m.recordDir(submirror.IDOf(token))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	name := recordName(submirror.DeviceOf(token, subclient.CanonHWID(hwid)), format)
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func mirrorRequest(method, path string, header ...string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return req
}

func (s *mirrorSite) do(method, path string, header ...string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, mirrorRequest(method, path, header...))
	return rec
}

// app asks for the link as an app with this User-Agent and X-HWID.
func (s *mirrorSite) app(token, ua, hwid string, header ...string) *httptest.ResponseRecorder {
	return s.do("GET", mirrorPrefix+"/"+token, append([]string{"User-Agent", ua, "X-HWID", hwid}, header...)...)
}

// wantAnswer checks the kind of an answer: "200 <body>", "decoy", "retry <seconds>", "page" or "json".
func wantAnswer(t *testing.T, what string, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	got := "?"
	h := rec.Header()
	switch {
	case rec.Code == 200:
		got = "200 " + rec.Body.String()
	case rec.Code == 404 && rec.Body.String() == decoy.NotFoundHTML():
		got = "decoy"
	case rec.Code == 503 && h.Get("Content-Security-Policy") != "":
		got = "page"
	case rec.Code == 503 && rec.Body.String() == `{"error":"panel_unavailable"}` && h.Get("Retry-After") == "60" &&
		h.Get("Content-Type") == "application/json; charset=utf-8":
		got = "json"
	case rec.Code == 503 && rec.Body.Len() == 0 && h.Get("Content-Length") == "0":
		got = "retry " + h.Get("Retry-After")
	}
	if rec.Code != 404 && (h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff") {
		got += " (cacheable)"
	}
	if got != want {
		t.Errorf("%s: %s (status %d), want %s", what, got, rec.Code, want)
	}
}

func TestSubMirrorAnswers(t *testing.T) {
	s := newMirrorSite(t, append(defaultMirrorRules(), mirrorRule{"blocked-app", subclient.Decoy})...)
	s.apply(2,
		s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 1, submirror.Answer{Body: []byte("list")}),
		s.record(mirrorTokA, "", submirror.FormatMihomo, 2, submirror.Answer{Body: []byte("yaml")}))
	link := mirrorPrefix + "/" + mirrorTokA

	wantAnswer(t, "the device and format", s.app(mirrorTokA, mirrorHappUA, strings.ToLower(mirrorHWID)), "200 list")
	wantAnswer(t, "an app without a HWID", s.app(mirrorTokA, mirrorClashUA, ""), "200 yaml")
	wantAnswer(t, "a new device", s.app(mirrorTokA, mirrorHappUA, "0000000000000000"), "retry 3600")
	wantAnswer(t, "a new format", s.app(mirrorTokA, mirrorClashUA, mirrorHWID), "retry 3600")
	wantAnswer(t, "?format=", s.do("GET", link+"?format=sing-box", "User-Agent", mirrorHappUA, "X-HWID", mirrorHWID), "retry 3600")
	wantAnswer(t, "HEAD of a new device", s.do("HEAD", link, "User-Agent", mirrorHappUA), "retry 3600")

	for lang, title := range map[string]string{
		"": "This page is temporarily unavailable", "de, en;q=0.8, ru;q=0.5": "This page is temporarily unavailable",
		"ru-RU,ru;q=0.9,en;q=0.8": "Страница временно недоступна",
	} {
		rec := s.do("GET", link, "User-Agent", mirrorChrome, "Accept-Language", lang)
		wantAnswer(t, "a browser "+lang, rec, "page")
		h := rec.Header()
		if !strings.Contains(rec.Body.String(), "<h1>"+title+"</h1>") || strings.Contains(rec.Body.String(), mirrorTokA) ||
			!strings.HasPrefix(h.Get("Content-Security-Policy"), "default-src 'none'; style-src 'sha256-") ||
			h.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(h.Get("X-Robots-Tag"), "noindex") {
			t.Errorf("page %q: %v %s", lang, h, rec.Body)
		}
	}

	for _, sub := range []string{"unlock", "dns", "probe", "telegram", "telegram/link", "devices", "devices/1/rotate", "client/enrol"} {
		req := mirrorRequest("POST", link+"/"+sub)
		body := strings.NewReader("secret")
		req.Body = io.NopCloser(body)
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, req)
		wantAnswer(t, sub, rec, "json")
		if body.Len() != len("secret") {
			t.Errorf("%s: the body was read", sub)
		}
		wantAnswer(t, sub+" of a stranger", s.do("POST", mirrorPrefix+"/"+mirrorTokB+"/"+sub), "decoy")
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"a stranger's app":         s.app(mirrorTokB, mirrorHappUA, mirrorHWID),
		"a stranger's browser":     s.do("GET", mirrorPrefix+"/"+mirrorTokB, "User-Agent", mirrorChrome),
		"a preview bot":            s.app(mirrorTokA, "TelegramBot (like TwitterBot)", ""),
		"a decoy rule":             s.app(mirrorTokA, "blocked-app/1.0", mirrorHWID),
		"a decoy rule with format": s.do("GET", link+"?format=xray-json", "User-Agent", "blocked-app/1.0"),
		"no prefix":                s.do("GET", "/"+mirrorTokA, "User-Agent", mirrorHappUA, "X-HWID", mirrorHWID),
		"another prefix":           s.do("GET", "/other/"+mirrorTokA, "User-Agent", mirrorHappUA),
		"a POST of the link":       s.do("POST", link),
		"an unknown call":          s.do("POST", link+"/nothing"),
		"the client API":           s.do("GET", mirrorPrefix+"/client/sync"),
	} {
		wantAnswer(t, name, rec, "decoy")
	}
}

// Only a record the panel signed for this token, that has not expired and sits under its own name, is served or makes the
// token known.
func TestSubMirrorBadRecords(t *testing.T) {
	s := newMirrorSite(t)
	answer := submirror.Answer{Body: []byte("list")}
	good := s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 1, answer)

	tampered := bytes.Clone(good)
	tampered[len(tampered)-ed25519.SignatureSize-1] ^= 1
	_, other, _ := ed25519.GenerateKey(nil)
	foreign, err := submirror.NewSnapshot(other, mirrorTokA, subclient.CanonHWID(mirrorHWID), submirror.FormatList, 1, mirrorNow.Add(-time.Hour), mirrorNow.Add(time.Hour), answer)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := submirror.NewSnapshot(s.priv, mirrorTokA, subclient.CanonHWID(mirrorHWID), submirror.FormatList, 1, mirrorNow.Add(-2*time.Hour), mirrorNow, answer)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"corrupt": []byte("junk"), "truncated": good[:len(good)-1], "tampered": tampered, "another key": foreign, "expired": expired,
		"another token's": s.record(mirrorTokB, mirrorHWID, submirror.FormatList, 1, answer),
		"a tombstone":     s.tombstone(mirrorTokA, submirror.Device{}, 1),
	} {
		if err := os.RemoveAll(s.m.recordDir(submirror.IDOf(mirrorTokA))); err != nil {
			t.Fatal(err)
		}
		s.put(mirrorTokA, mirrorHWID, submirror.FormatList, raw)
		wantAnswer(t, name+", alone", s.app(mirrorTokA, mirrorHappUA, mirrorHWID), "decoy")
		s.put(mirrorTokA, "", submirror.FormatMihomo, s.record(mirrorTokA, "", submirror.FormatMihomo, 2, answer))
		wantAnswer(t, name+", a known token", s.app(mirrorTokA, mirrorHappUA, mirrorHWID), "retry 3600")
	}

	// A genuine record under the name of another device or format does not serve.
	if err := os.RemoveAll(s.m.recordDir(submirror.IDOf(mirrorTokA))); err != nil {
		t.Fatal(err)
	}
	s.put(mirrorTokA, "0000000000000000", submirror.FormatList, good)
	s.put(mirrorTokA, mirrorHWID, submirror.FormatMihomo, good)
	wantAnswer(t, "under another device", s.app(mirrorTokA, mirrorHappUA, "0000000000000000"), "retry 3600")
	wantAnswer(t, "under another format", s.app(mirrorTokA, mirrorClashUA, mirrorHWID), "retry 3600")
}

func TestSubMirrorServesWhatIsLeft(t *testing.T) {
	s := newMirrorSite(t)
	s.apply(2,
		s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 1, submirror.Answer{Body: []byte("one")}),
		s.record(mirrorTokA, "", submirror.FormatList, 2, submirror.Answer{Body: []byte("two")}))
	wantAnswer(t, "before", s.app(mirrorTokA, mirrorHappUA, mirrorHWID), "200 one")
	s.apply(3, s.tombstone(mirrorTokA, submirror.DeviceOf(mirrorTokA, subclient.CanonHWID(mirrorHWID)), 3))
	wantAnswer(t, "a revoked device", s.app(mirrorTokA, mirrorHappUA, mirrorHWID), "retry 3600")
	wantAnswer(t, "the other one", s.app(mirrorTokA, mirrorHappUA, ""), "200 two")
	s.apply(4, s.tombstone(mirrorTokA, submirror.Device{}, 4))
	wantAnswer(t, "a revoked person", s.app(mirrorTokA, mirrorHappUA, ""), "decoy")

	s.apply(5, s.record(mirrorTokA, "", submirror.FormatList, 5, submirror.Answer{Body: []byte("three")}))
	wantAnswer(t, "again", s.app(mirrorTokA, mirrorHappUA, ""), "200 three")
	s.now = mirrorNow.Add(2 * time.Hour)
	wantAnswer(t, "expired since", s.app(mirrorTokA, mirrorHappUA, ""), "decoy")
	s.now = mirrorNow

	s.open() // a restart without the panel
	s.h.m = s.m
	wantAnswer(t, "after a restart", s.app(mirrorTokA, mirrorHappUA, ""), "200 three")

	// While apply writes, under its lock, the snapshots are still served.
	s.m.mu.Lock()
	served := make(chan *httptest.ResponseRecorder)
	go func() { served <- s.app(mirrorTokA, mirrorHappUA, "") }()
	select {
	case rec := <-served:
		wantAnswer(t, "while apply holds the lock", rec, "200 three")
	case <-time.After(5 * time.Second):
		t.Fatal("serving waits for apply")
	}
	s.m.mu.Unlock()

	s.m.close()
	wantAnswer(t, "a retired node", s.app(mirrorTokA, mirrorHappUA, ""), "decoy")
	s.open()
	s.h.m = s.m
	s.m.set(nil, nil)
	wantAnswer(t, "no mirror any more", s.app(mirrorTokA, mirrorHappUA, ""), "decoy")
}

func TestSubMirrorAnswerHeaders(t *testing.T) {
	s := newMirrorSite(t)
	body := strings.Repeat("vless://a-line\n", 100)
	s.apply(1, s.record(mirrorTokA, "", submirror.FormatList, 1, submirror.Answer{Body: []byte(body), Header: http.Header{
		"Content-Type": {"text/plain; charset=utf-8"}, "Profile-Title": {"base64:eA=="}, "Cache-Control": {"max-age=999"},
		"X-Content-Type-Options": {"sniff"}, "Vary": {"Cookie"}, "Connection": {"close"}, "Transfer-Encoding": {"chunked"},
		"content-length": {"3"}, "Content-Encoding": {"br"}, "Set-Cookie": {"a=b"}, "Server": {"panel"}, "Date": {"yesterday"},
	}}))
	plain := s.app(mirrorTokA, mirrorHappUA, "")
	packed := s.app(mirrorTokA, mirrorHappUA, "", "Accept-Encoding", "gzip")
	head := s.do("HEAD", mirrorPrefix+"/"+mirrorTokA, "User-Agent", mirrorHappUA, "Accept-Encoding", "gzip")

	want := http.Header{
		"Content-Type": {"text/plain; charset=utf-8"}, "Profile-Title": {"base64:eA=="}, "Cache-Control": {"no-store"},
		"X-Content-Type-Options": {"nosniff"}, "Vary": {"Accept-Encoding"}, "Content-Length": {"1500"},
	}
	wantAnswer(t, "plain", plain, "200 "+body)
	if !maps.EqualFunc(plain.Header(), want, slices.Equal) {
		t.Errorf("headers %v, want %v", plain.Header(), want)
	}
	want.Set("Content-Encoding", "gzip")
	want.Set("Content-Length", strconv.Itoa(packed.Body.Len()))
	if !maps.EqualFunc(packed.Header(), want, slices.Equal) || !maps.EqualFunc(head.Header(), want, slices.Equal) || head.Body.Len() != 0 {
		t.Errorf("gzip %v, HEAD %v with %d bytes, want %v", packed.Header(), head.Header(), head.Body.Len(), want)
	}
	zr, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(zr); string(got) != body {
		t.Errorf("unpacked %d bytes, want %d", len(got), len(body))
	}
}

// A stranger cannot tell a mirror from any other site, and neither the server's log nor the agent's learns a link.
func TestSubMirrorLooksLikeTheDecoyAndLogsNothing(t *testing.T) {
	var logs bytes.Buffer
	s := newMirrorSite(t)
	s.m.log = slog.New(slog.NewTextHandler(&logs, nil))
	s.apply(1, s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 1, submirror.Answer{Body: []byte("list")}))
	s.put(mirrorTokA, "", submirror.FormatList, []byte("junk"))
	srv := httptest.NewUnstartedServer(s.h)
	srv.Config.ErrorLog = log.New(&logs, "", 0)
	srv.Start()
	defer srv.Close()

	ask := func(method, path, ua string) (int, http.Header, string) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("X-HWID", mirrorHWID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		resp.Header.Del("Date")
		return resp.StatusCode, resp.Header, string(body)
	}
	for _, c := range []struct{ method, path, ua string }{
		{"GET", mirrorPrefix + "/" + mirrorTokB, mirrorHappUA},
		{"HEAD", mirrorPrefix + "/" + mirrorTokB, mirrorHappUA},
		{"GET", mirrorPrefix + "/" + mirrorTokB, mirrorChrome},
		{"POST", mirrorPrefix + "/" + mirrorTokB + "/devices", mirrorChrome},
		{"GET", mirrorPrefix + "/" + mirrorTokA, "WhatsApp/2.24.6.77 A"},
	} {
		status, header, body := ask(c.method, c.path, c.ua)
		wantStatus, wantHeader, wantBody := ask(c.method, "/nothing/here", c.ua)
		if status != wantStatus || !maps.EqualFunc(header, wantHeader, slices.Equal) || body != wantBody {
			t.Errorf("%s %s: %d %v, another path %d %v", c.method, c.ua, status, header, wantStatus, wantHeader)
		}
	}
	for _, ua := range []string{mirrorHappUA, mirrorClashUA, mirrorChrome} {
		ask("GET", mirrorPrefix+"/"+mirrorTokA, ua)
	}
	ask("POST", mirrorPrefix+"/"+mirrorTokA+"/unlock", mirrorChrome)
	id := submirror.IDOf(mirrorTokA)
	for _, secret := range []string{mirrorTokA, hex.EncodeToString(id[:]), subclient.CanonHWID(mirrorHWID), mirrorHWID, mirrorHappUA} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("logged: %s", logs.String())
		}
	}
}

// heldWriter keeps its request inside Write, with the snapshot in memory, until release is closed.
type heldWriter struct {
	*httptest.ResponseRecorder
	in, release chan struct{}
}

func (w heldWriter) Write(p []byte) (int, error) {
	w.in <- struct{}{}
	<-w.release
	return w.ResponseRecorder.Write(p)
}

// Four snapshots are open at once and two of one source, so a source whose requests do not read leaves places to the others.
// These are too large to wait for their clients elsewhere (TestSubMirrorSlowReadersWaitApart).
func TestSubMirrorOpensFourAtOnce(t *testing.T) {
	large := strings.Repeat("x", mirrorSendBody+1)
	s := newMirrorSite(t)
	s.apply(1, s.record(mirrorTokA, "", submirror.FormatList, 1, submirror.Answer{Body: []byte(large)}))
	link := mirrorPrefix + "/" + mirrorTokA
	in, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	from := func(source string) *http.Request {
		r := mirrorRequest("GET", link, "User-Agent", mirrorHappUA)
		r.RemoteAddr = source + ":1"
		return r
	}
	s.h.wait = 10 * time.Millisecond
	// One network of a rented server, whatever address of it asks.
	for i, source := range []string{"[2001:db8:1:1::1]", "[2001:db8:1:2::1]", "203.0.113.1", "203.0.113.1"} {
		go func() {
			s.h.ServeHTTP(heldWriter{httptest.NewRecorder(), in, release}, from(source))
			done <- struct{}{}
		}()
		<-in
		if i == 1 {
			rec := httptest.NewRecorder()
			s.h.ServeHTTP(rec, from("[2001:db8:1:3::1]"))
			wantAnswer(t, "a third of one source", rec, "retry 60")
			rec = httptest.NewRecorder()
			s.h.ServeHTTP(rec, from("203.0.113.9"))
			wantAnswer(t, "another source", rec, "200 "+large)
		}
	}
	s.h.wait = mirrorWait

	// A stranger does not wait: there is nothing to open for them.
	wantAnswer(t, "a stranger", s.app(mirrorTokB, mirrorHappUA, ""), "decoy")

	ctx, cancel := context.WithCancel(context.Background())
	fifth := make(chan *httptest.ResponseRecorder)
	go func() {
		rec := httptest.NewRecorder()
		s.h.ServeHTTP(rec, mirrorRequest("GET", link, "User-Agent", mirrorHappUA).WithContext(ctx))
		fifth <- rec
	}()
	select {
	case <-fifth:
		t.Fatal("a fifth snapshot was opened")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	wantAnswer(t, "a request that ended while waiting", <-fifth, "retry 60")
	s.h.wait = 10 * time.Millisecond
	wantAnswer(t, "no place in time", s.app(mirrorTokA, mirrorHappUA, ""), "retry 60")
	s.h.wait = mirrorWait

	// Who waits gets the next place that is given back.
	go func() { fifth <- s.app(mirrorTokA, mirrorHappUA, "") }()
	time.Sleep(20 * time.Millisecond)
	close(release)
	for range mirrorOpenAtOnce {
		<-done
	}
	wantAnswer(t, "a request that waited", <-fifth, "200 "+large)
	if n := s.h.open.inUse(); n != 0 || len(s.h.open.held) != 0 {
		t.Fatalf("%d places not given back", n)
	}
	wantAnswer(t, "after", s.app(mirrorTokA, mirrorHappUA, ""), "200 "+large)
}

// An answer that is ready waits for its client apart from the places the others need: slow readers keep neither a snapshot
// nor the panel from anyone. They have places of their own, so many of one source; one more of that source is told to come
// later. A small answer holds nothing.
func TestSubMirrorSlowReadersWaitApart(t *testing.T) {
	big := strings.Repeat("x", mirrorSendSmall+1)
	p := newPassPanel(t)
	p.set(panelSays(200, big))
	s := passTo(t, p)
	s.apply(2, s.record(mirrorTokA, mirrorHWID, submirror.FormatList, 2, submirror.Answer{Body: []byte(big), Header: http.Header{"Profile-Title": {"t"}}}))
	from := func(source string) *http.Request {
		r := mirrorRequest("GET", mirrorPrefix+"/"+mirrorTokA, "User-Agent", mirrorHappUA, "X-HWID", mirrorHWID)
		r.RemoteAddr = source + ":1"
		return r
	}
	in, release := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	hold := func(source string) {
		wg.Go(func() { s.h.ServeHTTP(heldWriter{httptest.NewRecorder(), in, release}, from(source)) })
		<-in
	}
	refused := func(source string) {
		t.Helper()
		rec := s.send(from(source))
		wantAnswer(t, "one more than the share of "+source, rec, "retry 60")
		if rec.Header().Get("Profile-Title") != "" {
			t.Errorf("a refusal with the headers of an answer: %v", rec.Header())
		}
	}
	check := func(what string, places *mirrorPlaces, waiting int) {
		t.Helper()
		if n, used := s.h.sending.inUse(), places.inUse(); n != waiting || used != 0 {
			t.Fatalf("%s: %d answers wait, want %d; %d places are held", what, n, waiting, used)
		}
	}
	for range mirrorSendEach {
		hold("203.0.113.1")
		hold("203.0.113.2")
	}
	refused("203.0.113.1")
	refused("203.0.113.2")
	check("passes", s.h.pass.places, 2*mirrorSendEach)
	live(t, "someone else", s.list(), 200, big)

	pass := s.h.pass
	s.h.pass = nil
	for range mirrorSendEach {
		hold("203.0.113.3")
		hold("203.0.113.4")
	}
	refused("203.0.113.3")
	refused("203.0.113.4")
	check("snapshots", s.h.open, 4*mirrorSendEach)
	wantAnswer(t, "someone else's snapshot", s.list(), "200 "+big)

	s.h.pass = pass
	p.set(panelSays(200, "small"))
	hold("203.0.113.1")
	check("a small answer", pass.places, 4*mirrorSendEach)

	close(release)
	wg.Wait()
	for name, places := range map[string]*mirrorPlaces{"sending": s.h.sending, "open": s.h.open, "pass": pass.places} {
		if n := places.inUse(); n != 0 || len(places.held) != 0 {
			t.Errorf("%s: %d places not given back", name, n)
		}
	}
}

// A node chooses the format as the panel does, so that it looks for the snapshot the panel made.
func TestSubMirrorChoosesAsThePanel(t *testing.T) {
	uas := []string{
		mirrorHappUA, "INCY/1.2.3/ios", "v2rayNG/1.10.20", mirrorClashUA, "clash-verge/v2.3.2", "mihomo/1.19.33 klick/0.5.1",
		"SFA (sing-box 1.14.3; language en_US)", "HiddifyNext/2.5.7 (android) like ClashMeta v2ray sing-box", mirrorChrome,
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
		"curl/8.9.1", "",
	}
	def := subsettings.Defaults()
	withDecoy := subsettings.Defaults()
	withDecoy.Rules = append([]*adminv1.ServeRule{{UaContains: "CURL", Format: adminv1.SubFormat_SUB_FORMAT_DECOY},
		{UaContains: "chrome", Format: adminv1.SubFormat_SUB_FORMAT_XRAY_JSON}}, withDecoy.Rules...)
	for _, set := range []*adminv1.SubscriptionSettings{def, withDecoy, {}} {
		h := &subMirrorHandler{}
		for _, r := range set.Rules {
			h.rules = append(h.rules, mirrorRule{r.UaContains, subclient.Kind(r.Format)})
		}
		for _, ua := range uas {
			for _, query := range []string{"", "?format=xray-json", "?format=sing-box", "?format=nope"} {
				r := mirrorRequest("GET", "/"+mirrorTokA+query, "User-Agent", ua)
				_, format, _ := subs.Choose(set, ua)
				if panel, node := subclient.Param(r, subclient.Kind(format)), h.kind(r); panel != node {
					t.Errorf("%q %s: the node chooses %d, the panel %d", ua, query, node, panel)
				}
			}
		}
	}
}
