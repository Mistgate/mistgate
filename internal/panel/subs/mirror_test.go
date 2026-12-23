package subs_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/submirror"
)

type fakeMirror struct {
	mu   sync.Mutex
	kept []mirror.View
}

func (f *fakeMirror) Save(_ context.Context, v mirror.View) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept = append(f.kept, v)
	return nil
}

// mirrored makes a node a mirror, or none.
func mirrored(t *testing.T, st *store.Store, on bool) {
	t.Helper()
	query := `DELETE FROM sub_mirror`
	if on {
		query = `INSERT INTO sub_mirror (node_id, created_at) SELECT min(id), 1 FROM node`
	}
	if _, err := st.W.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// The mirrors get what an app was answered, unpacked and without the listener's own headers; a page, a HEAD, a person without
// access and a panel without mirrors leave nothing.
func TestMirrorKeepsTheAnswersOfApps(t *testing.T) {
	r := newRig(t, "/k3xq8")
	mirrored(t, r.st, true)
	m := &fakeMirror{}
	inner, _ := r.handler(func(c *subs.Config) {
		c.Mirror, c.MinInterval, c.MaxPerHour = m, -1, -1
		c.AfterResponse = func(work func()) { work() }
	})
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Listener", "1")
		inner.ServeHTTP(w, req)
	})
	uid, tok := r.user("alice", nil)
	last := func(want int) mirror.View {
		t.Helper()
		if len(m.kept) != want {
			t.Fatalf("%d answers kept, want %d", len(m.kept), want)
		}
		return m.kept[want-1]
	}

	before := time.Now()
	list := fetch(h, "/"+tok, happUA, "X-HWID", strings.ToUpper(hwidA), "Accept-Encoding", "gzip")
	if list.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("the list was not packed")
	}
	v := last(1)
	if v.Token != tok || v.UserID != uid || v.HWID != strings.ReplaceAll(hwidA, "-", "") || v.Shared || v.Format != submirror.FormatList ||
		string(v.Answer.Body) != string(gunzip(t, list.Body.Bytes())) || v.Answer.Header.Get("Subscription-Userinfo") == "" {
		t.Fatalf("the kept list is not the answer: %+v", v)
	}
	if v.At.Before(before) || v.At.After(time.Now()) {
		t.Fatalf("made at %v, the fetch was at %v", v.At, before)
	}
	for _, name := range []string{"Content-Encoding", "Vary", "X-Listener"} {
		if v.Answer.Header.Get(name) != "" {
			t.Errorf("%s is kept", name)
		}
	}
	if fetch(h, "/"+tok, happUA, "X-HWID", "not a device id!").Header().Get("X-Hwid-Not-Supported") == "" {
		t.Fatal("the app was not told that its device ID is of no use")
	}
	if v = last(2); v.HWID != "" || v.Answer.Header.Get("X-Hwid-Not-Supported") != "" {
		t.Fatalf("the snapshot of every app without a device ID says what one app sent: %v", v.Answer.Header)
	}
	m.kept = nil

	for i, c := range []struct {
		path, ua string
		format   submirror.Format
	}{
		{"/" + tok, mihomoUA, submirror.FormatMihomo},
		{"/" + tok + "?format=xray-json", happUA, submirror.FormatXrayJSON},
		{"/" + tok, sfaUA, submirror.FormatSingBox},
	} {
		plain := fetch(h, c.path, c.ua)
		if v = last(i + 1); v.Format != c.format || v.HWID != "" || string(v.Answer.Body) != plain.Body.String() {
			t.Fatalf("the kept profile is not the answer: format %d, want %d", v.Format, c.format)
		}
	}

	if rec := httptest.NewRecorder(); true {
		req := httptest.NewRequest(http.MethodHead, "/"+tok, nil)
		req.Header.Set("User-Agent", happUA)
		h.ServeHTTP(rec, req)
	}
	fetch(h, "/"+tok, chrome)
	mirrored(t, r.st, false)
	fetch(h, "/"+tok, happUA)
	mirrored(t, r.st, true)
	if _, err := r.st.W.Exec(`UPDATE user SET disabled = 1, status = 'disabled' WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	fetch(h, "/"+tok, happUA)
	last(3)
}

// A refused device leaves nothing; past the ceiling of TRACK the app has the shared device, and the snapshot says so.
func TestMirrorAndTheDeviceLimit(t *testing.T) {
	r := newRig(t, "/k3xq8")
	mirrored(t, r.st, true)
	m := &fakeMirror{}
	h, _ := r.handler(func(c *subs.Config) {
		c.Mirror, c.MinInterval, c.MaxPerHour = m, -1, -1
		c.AfterResponse = func(work func()) { work() }
	})
	_, tok := r.user("alice", func(c *adminv1.CreateUserRequest) { c.DeviceLimit = 1 })
	ids := []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"}
	r.setLinkMode(store.LinkModeTrack)
	for i, id := range ids {
		fetch(h, "/"+tok, happUA, "X-HWID", id)
		if len(m.kept) != i+1 || m.kept[i].HWID == "" || m.kept[i].Shared != (i == 2) {
			t.Fatalf("device %d: %d kept, the last %+v", i, len(m.kept), m.kept[len(m.kept)-1])
		}
	}
	r.setLinkMode(store.LinkModeEnforce)
	fetch(h, "/"+tok, happUA, "X-HWID", hwidA)
	if len(m.kept) != len(ids) {
		t.Fatal("the answer to a refused device was kept")
	}
}

// A snapshot is served only while the panel cannot be asked, so it offers the app no calls to the panel.
func TestMirrorDropsTheOffersOfCalls(t *testing.T) {
	r := newRig(t, "/k3xq8")
	mirrored(t, r.st, true)
	if err := r.st.SetSettings(r.ctx, map[string]string{store.SettingClientProbe: "1", store.SettingClientAPI: "1"}); err != nil {
		t.Fatal(err)
	}
	m := &fakeMirror{}
	h, _ := r.handler(func(c *subs.Config) {
		c.Mirror, c.ProbeReports = m, r.st
		c.AfterResponse = func(work func()) { work() }
	})
	_, tok := r.user("alice", nil)
	live := fetch(h, "/"+tok, happUA, "X-Mistgate-Caps", "v=1")
	if len(m.kept) != 1 || m.kept[0].Answer.Header.Get("Subscription-Userinfo") == "" {
		t.Fatalf("%d answers kept", len(m.kept))
	}
	for _, name := range []string{"Probe-Report", "Mistgate-Client-Api"} {
		if live.Header().Get(name) == "" {
			t.Errorf("the live answer has no %s: the test proves nothing", name)
		}
		if m.kept[0].Answer.Header.Get(name) != "" {
			t.Errorf("%s is kept", name)
		}
	}
}
