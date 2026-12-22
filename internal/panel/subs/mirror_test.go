package subs_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/submirror"
)

type fakeMirror struct {
	mu   sync.Mutex
	off  bool
	kept []mirror.View
}

func (f *fakeMirror) Wanted() bool { return !f.off }

func (f *fakeMirror) Save(_ context.Context, v mirror.View) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept = append(f.kept, v)
	return nil
}

// The mirrors get what an app was answered, unpacked and without the listener's own headers; a page, a HEAD, a person without
// access and a panel without mirrors leave nothing.
func TestMirrorKeepsTheAnswersOfApps(t *testing.T) {
	r := newRig(t, "/k3xq8")
	m := &fakeMirror{}
	h, _ := r.handler(func(c *subs.Config) {
		c.Mirror, c.MinInterval, c.MaxPerHour = m, -1, -1
		c.AfterResponse = func(work func()) { work() }
	})
	uid, tok := r.user("alice", nil)
	last := func(want int) mirror.View {
		t.Helper()
		if len(m.kept) != want {
			t.Fatalf("%d answers kept, want %d", len(m.kept), want)
		}
		return m.kept[want-1]
	}

	list := fetch(h, "/"+tok, happUA, "X-HWID", strings.ToUpper(hwidA))
	v := last(1)
	if v.Token != tok || v.UserID != uid || v.HWID != strings.ReplaceAll(hwidA, "-", "") || v.Format != submirror.FormatList ||
		string(v.Answer.Body) != list.Body.String() || v.Answer.Header.Get("Subscription-Userinfo") == "" {
		t.Fatalf("the kept list is not the answer: %+v", v)
	}

	plain := fetch(h, "/"+tok, mihomoUA)
	if v = last(2); v.Format != submirror.FormatMihomo || v.HWID != "" || string(v.Answer.Body) != plain.Body.String() {
		t.Fatalf("the kept profile is not the answer: format %d", v.Format)
	}
	packed := fetch(h, "/"+tok, mihomoUA, "Accept-Encoding", "gzip")
	if packed.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("the profile was not packed")
	}
	v = last(3)
	if string(v.Answer.Body) != plain.Body.String() || v.Answer.Header.Get("Content-Encoding") != "" || v.Answer.Header.Get("Vary") != "" {
		t.Fatalf("a packed answer is kept unpacked, headers %v", v.Answer.Header)
	}

	fetch(h, "/"+tok, chrome)
	m.off = true
	fetch(h, "/"+tok, happUA)
	m.off = false
	if _, err := r.st.W.Exec(`UPDATE user SET disabled = 1, status = 'disabled' WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	fetch(h, "/"+tok, happUA)
	last(3)
}
