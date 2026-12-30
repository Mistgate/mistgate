package subs_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/submirror"
)

// POST <base>/client/sealed: a sync that comes through a mirror node, which must not be able to read it.

const mirrorCaps = syncCaps + "; mirrors=2"

type sealedEnv struct {
	*syncEnv
	key          *submirror.ClientKey
	now          time.Time // the panel's clock stands
	names        []string
	nameErr      error
	onceErr      error
	base, public string
}

// failingOnce is a limiter whose memory of the sealed requests can fail.
type failingOnce struct {
	securitylimit.Limiter
	e *sealedEnv
}

func (l failingOnce) Record(ctx context.Context, w securitylimit.Window, key string) (securitylimit.Decision, error) {
	if w.Name == "subscription-client-sealed" && l.e.onceErr != nil {
		return securitylimit.Decision{}, l.e.onceErr
	}
	return l.Limiter.Record(ctx, w, key)
}

func newSealedEnv(t *testing.T) *sealedEnv {
	t.Helper()
	e := &sealedEnv{key: submirror.NewClientKey(bytes.Repeat([]byte{7}, 32)), now: time.Now(), names: []string{"m1.example.com", "m2.example.org"}}
	e.public = "https://sub.example.com/k3xq8/"
	e.syncEnv = newSyncEnv(t, func(c *subs.Config) {
		c.BaseURLFunc = func() string { return e.public }
		c.PreviousBaseURL = func() string { return "https://mirror.example.net/k3xq8" } // the Host of passOn: a sealed answer names the current address all the same
		c.Limiter = failingOnce{c.Limiter, e}
		c.Now = func() time.Time { return e.now }
		c.ClientMirrors = &subs.ClientMirrors{Key: e.key, Names: func(context.Context) ([]string, error) { return e.names, e.nameErr }}
	})
	return e
}

// sealed is a request as the client makes it, and the key of its answer.
func (e *sealedEnv) sealed(at time.Time, key string, headers map[string]string) (raw, answer []byte) {
	e.t.Helper()
	public := must(base64.RawURLEncoding.DecodeString(e.key.Public()))
	to := must(hpke.NewDHKEMPublicKey(must(ecdh.X25519().NewPublicKey(public))))
	enc, s, err := hpke.NewSender(to, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("mg-client-sealed/1"))
	if err != nil {
		e.t.Fatal(err)
	}
	plain := must(json.Marshal(map[string]any{"time": at.Unix(), "key": key, "headers": headers}))
	return append(enc, must(s.Seal(nil, plain))...), must(s.Export("mg-client-sealed/1 answer", 32))
}

// passOn sends a request the way the panel's listener hands on what a mirror node passed.
func (e *sealedEnv) passOn(method, path string, body []byte, hdr ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Host = "mirror.example.net"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	req = req.WithContext(auth.ContextWithMirrorClient(req.Context(), "nod_1", netip.MustParseAddr(enrolIP)))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

type sealedAnswer struct {
	Status  int
	Headers map[string]string
	body    string
}

func (a sealedAnswer) code(t *testing.T) string {
	t.Helper()
	var b struct{ Error string }
	if err := json.Unmarshal([]byte(a.body), &b); err != nil {
		t.Fatalf("%d %q: %v", a.Status, a.body, err)
	}
	return b.Error
}

func openSealed(t *testing.T, key []byte, rec *httptest.ResponseRecorder) (a sealedAnswer) {
	t.Helper()
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/octet-stream" || rec.Header().Get("Cache-Control") != "no-store, no-transform" {
		t.Fatalf("not a sealed answer: %d %v %.80q", rec.Code, rec.Header(), rec.Body.String())
	}
	for _, name := range []string{"Etag", "Retry-After", submirror.BaseHeader} {
		if v := rec.Header().Get(name); v != "" {
			t.Errorf("the node sees %s: %s", name, v)
		}
	}
	raw := rec.Body.Bytes()
	aead := must(cipher.NewGCM(must(aes.NewCipher(key))))
	inside := must(aead.Open(nil, raw[:12], raw[12:], nil))
	zr := must(gzip.NewReader(bytes.NewReader(inside[4 : 4+binary.BigEndian.Uint32(inside)])))
	plain := must(io.ReadAll(zr))
	n := binary.BigEndian.Uint32(plain)
	if err := json.Unmarshal(plain[4:4+n], &a); err != nil {
		t.Fatal(err)
	}
	a.body = string(plain[4+n:])
	return a
}

func (e *sealedEnv) ask(at time.Time, key string, headers map[string]string) sealedAnswer {
	e.t.Helper()
	raw, answer := e.sealed(at, key, headers)
	got := openSealed(e.t, answer, e.passOn("POST", "/client/sealed", raw))
	if got.Headers[submirror.BaseHeader] != e.base {
		e.t.Errorf("status %d: panel base %q, want %q", got.Status, got.Headers[submirror.BaseHeader], e.base)
	}
	return got
}

func TestSealedSyncIsTheSync(t *testing.T) {
	e := newSealedEnv(t)
	_, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	e.base = a.Base
	if e.base != "https://sub.example.com/k3xq8/client" { // the setting ends in a slash
		t.Fatalf("base %q", e.base)
	}
	direct := e.sync(a.Key, "X-Mistgate-Caps", mirrorCaps)
	if direct.Header().Get(submirror.BaseHeader) != "" {
		t.Fatal("direct sync exposed panel base")
	}
	headers := map[string]string{"X-Mistgate-Caps": mirrorCaps, "User-Agent": syncUA, "X-Ver-OS": "11"}
	got := e.ask(time.Now(), a.Key, headers)
	if direct.Code != 200 || got.Status != 200 || got.body != direct.Body.String() || got.Headers["Etag"] != direct.Header().Get("Etag") {
		t.Fatalf("sealed %d %v %q\ndirect %d %v %q", got.Status, got.Headers, got.body, direct.Code, direct.Header(), direct.Body.String())
	}
	var b struct {
		Mirrors *struct {
			Key   string
			Bases []string
		}
	}
	if err := json.Unmarshal([]byte(got.body), &b); err != nil || b.Mirrors == nil || b.Mirrors.Key != e.key.Public() ||
		!slices.Equal(b.Mirrors.Bases, []string{"https://m1.example.com/k3xq8/client", "https://m2.example.org/k3xq8/client"}) {
		t.Fatalf("mirrors = %+v, %v", b.Mirrors, err)
	}
	headers["If-None-Match"] = got.Headers["Etag"]
	if again := e.ask(time.Now(), a.Key, headers); again.Status != 304 || again.body != "" || again.Headers["Etag"] != headers["If-None-Match"] {
		t.Fatalf("not modified = %+v", again)
	}

	// The key of a removed device is told so, sealed; the node's own headers count for nothing.
	if _, err := e.st.Access().RevokeDevice(e.ctx, a.DeviceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := e.ask(time.Now(), a.Key, nil); got.Status != 401 || got.code(t) != "device_removed" {
		t.Fatalf("removed = %+v", got)
	}
	other := e.enrolDevice(tok, hwidB2)
	raw, answer := e.sealed(time.Now(), newKey(), nil)
	assertDecoy(t, "the node's own key", e.passOn("POST", "/client/sealed", raw, "Authorization", bearer(other.Key)))
	raw, answer = e.sealed(time.Now(), other.Key, nil)
	if got := openSealed(t, answer, e.passOn("POST", "/client/sealed", raw, "Origin", "https://evil.example", "X-Mistgate-Caps", mirrorCaps)); got.Status != 200 || strings.Contains(got.body, "mirrors") {
		t.Fatalf("with headers of the node = %+v", got)
	}
}

// What is not a device's sealed request is a stranger's, and the same bytes are taken once, without spending the budget.
func TestSealedSyncRefusals(t *testing.T) {
	e := newSealedEnv(t)
	_, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	e.base = a.Base
	good, answer := e.sealed(time.Now(), a.Key, nil)
	stranger, _ := e.sealed(time.Now(), newKey(), nil)
	mine := e.key
	e.key = submirror.NewClientKey(bytes.Repeat([]byte{8}, 32))
	elsewhere, _ := e.sealed(time.Now(), a.Key, nil)
	e.key = mine
	for _, c := range []struct {
		name, method string
		body         []byte
	}{
		{"empty", "POST", nil},
		{"garbage", "POST", bytes.Repeat([]byte("x"), 1000)},
		{"cut", "POST", good[:len(good)-1]},
		{"another enc", "POST", append(append([]byte{good[0] ^ 1}, good[1:32]...), good[32:]...)},
		{"another ciphertext", "POST", append(bytes.Clone(good[:len(good)-1]), good[len(good)-1]^1)},
		{"a point of a small order", "POST", append(make([]byte, 32), good[32:]...)},
		{"a short enc", "POST", good[:20]},
		{"for another panel", "POST", elsewhere},
		{"too large", "POST", bytes.Repeat([]byte("x"), 1<<20)},
		{"GET", "GET", good},
		{"nobody's key", "POST", stranger},
	} {
		misses := e.limiter.count("subscription-miss")
		assertDecoy(t, c.name, e.passOn(c.method, "/client/sealed", c.body))
		if n := e.limiter.count("subscription-miss") - misses; n != 1 {
			t.Errorf("%s: %d misses", c.name, n)
		}
	}
	misses, once := e.limiter.count("subscription-miss"), e.limiter.count("subscription-client-sealed")
	if once != 0 {
		t.Errorf("%d strangers were remembered", once)
	}
	if got := openSealed(t, answer, e.passOn("POST", "/client/sealed", good)); got.Status != 200 {
		t.Fatalf("the first time = %+v", got)
	}
	budget := e.limiter.count("subscription-client-sync")
	for range 3 {
		assertDecoy(t, "sent again", e.passOn("POST", "/client/sealed", good))
	}
	if n := e.limiter.count("subscription-client-sync"); n != budget || e.limiter.count("subscription-miss") != misses {
		t.Errorf("repeats: %d of the budget, %d misses", n-budget, e.limiter.count("subscription-miss")-misses)
	}

	// Two at once are one.
	twice, _ := e.sealed(e.now, a.Key, nil)
	var wg sync.WaitGroup
	var taken atomic.Int32
	for range 8 {
		wg.Go(func() {
			if e.passOn("POST", "/client/sealed", twice).Code == 200 {
				taken.Add(1)
			}
		})
	}
	wg.Wait()
	if n := taken.Load(); n != 1 {
		t.Errorf("the same bytes at once were taken %d times", n)
	}

	// The clock: exactly five minutes off is still good, a second more is told the panel's time and spends nothing.
	for off, want := range map[time.Duration]int{-300 * time.Second: 200, 300 * time.Second: 200, -301 * time.Second: 409, 301 * time.Second: 409, -1 << 62: 409} {
		budget := e.limiter.count("subscription-client-sync")
		got := e.ask(e.now.Add(off), a.Key, nil)
		if got.Status != want {
			t.Errorf("%v off = %+v", off, got)
		}
		if want != 409 {
			continue
		}
		var b struct{ Now int64 }
		if err := json.Unmarshal([]byte(got.body), &b); err != nil || got.code(t) != "clock" || b.Now != e.now.Unix() {
			t.Errorf("%v off: %q, %v", off, got.body, err)
		}
		if e.limiter.count("subscription-client-sync") != budget {
			t.Errorf("%v off spent the budget", off)
		}
	}

	e.onceErr = errors.New("limiter")
	if got := e.ask(time.Now(), a.Key, nil); got.Status != 503 || got.code(t) != "retry" || got.Headers["Retry-After"] == "" {
		t.Fatalf("a memory that fails = %+v", got)
	}
	e.onceErr = nil

	// An oversized sync still identifies the panel in its fallback.
	e.names = []string{strings.Repeat("x", 4<<20)}
	if got := e.ask(time.Now(), a.Key, map[string]string{"X-Mistgate-Caps": mirrorCaps}); got.Status != 500 || len(got.Headers) != 1 {
		t.Fatalf("oversized sync = %+v", got)
	}
	e.names = nil

	// The budget is the device's, whichever way it asks.
	var last sealedAnswer
	for range 31 {
		last = e.ask(time.Now(), a.Key, nil)
	}
	if last.Status != 429 || last.Headers["Retry-After"] == "" {
		t.Fatalf("over the budget = %+v", last)
	}
	if rec := e.sync(a.Key); rec.Code != 429 {
		t.Fatalf("directly = %d", rec.Code)
	}
	if logs := e.logs.String(); strings.Contains(logs, a.Key) || strings.Contains(logs, "m1.example.com") {
		t.Error("a key or an address of a mirror is in the log")
	}
}

func TestSealedSyncWithoutPublicAddress(t *testing.T) {
	e := newSealedEnv(t)
	_, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	e.public = ""
	if got := e.ask(time.Now(), a.Key, nil); got.Status != 200 {
		t.Fatalf("sync without public address = %+v", got)
	}
}

// Nothing that shows a device's key goes through a mirror, and nothing sealed comes past one.
func TestClientAPIBehindAMirror(t *testing.T) {
	e := newSealedEnv(t)
	_, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	for _, c := range [][2]string{{"GET", "/client/sync"}, {"POST", "/client/leave"}, {"POST", "/client/debug"}, {"POST", "/client/debug/decline"}} {
		assertDecoy(t, c[1], e.passOn(c[0], c[1], nil, "Authorization", bearer(a.Key), "X-Mistgate-Caps", syncCaps))
	}
	devices := e.count(`SELECT count(*) FROM device`)
	assertDecoy(t, "enrol", e.passOn("POST", "/"+tok+"/client/enrol", []byte(enrolBody(hwidB2)), "Content-Type", "application/json"))
	if n := e.count(`SELECT count(*) FROM device`); n != devices {
		t.Errorf("a device was enrolled through a mirror")
	}
	if rec := e.sync(a.Key); rec.Code != 200 {
		t.Fatalf("the device after it = %d", rec.Code)
	}
	raw, _ := e.sealed(time.Now(), a.Key, nil)
	req := httptest.NewRequest("POST", "/client/sealed", bytes.NewReader(raw))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	assertDecoy(t, "sealed without a mirror", rec)

	list := e.request("GET", "/"+tok, "")
	if list.Code != 200 || list.Header().Get("Mistgate-Client-Api") != "1" {
		t.Fatalf("the list = %d %v", list.Code, list.Header())
	}
	if rec := e.passOn("GET", "/"+tok, nil, "User-Agent", syncUA, "X-Mistgate-Caps", syncCaps); rec.Code != 200 || rec.Header().Get("Mistgate-Client-Api") != "" {
		t.Fatalf("the list through a mirror = %d %v", rec.Code, rec.Header())
	}
}

// Every answer names the mirrors to a client that knows them; others see no change.
func TestSyncNamesTheMirrors(t *testing.T) {
	e := newSealedEnv(t)
	uid, tok := e.person("alice", nil)
	a := e.enrolDevice(tok, hwidA)
	named := func(caps string) bool {
		t.Helper()
		rec := e.sync(a.Key, "X-Mistgate-Caps", caps)
		if rec.Code != 200 {
			t.Fatalf("sync = %d %s", rec.Code, rec.Body.String())
		}
		return strings.Contains(rec.Body.String(), `"mirrors":{"key":`)
	}
	for caps, want := range map[string]bool{syncCaps: false, "v=1; mirrors=1": false, "v=1; mirrors=20": false, "v=1; mirrors=2,3": true, "v=1; mirrors = 3, 2": true, "v=1; mirrors=2": true} {
		if named(caps) != want {
			t.Errorf("%s: want them: %v", caps, want)
		}
	}
	for _, set := range []string{"app_mistgate_off = 1", "disabled = 1"} {
		if _, err := e.st.W.Exec(`UPDATE user SET `+set+` WHERE id = ?`, uid); err != nil {
			t.Fatal(err)
		}
		if !named(mirrorCaps) {
			t.Errorf("%s: no mirrors", set)
		}
	}
	e.nameErr = errors.New("database")
	assertJSONError(t, "a list that cannot be read", e.sync(a.Key, "X-Mistgate-Caps", mirrorCaps), http.StatusServiceUnavailable, "retry")
	if named(syncCaps) {
		t.Error("an old client got the mirrors")
	}
	e.nameErr, e.names = nil, nil
	if named(mirrorCaps) {
		t.Error("no mirrors are named")
	}
}
