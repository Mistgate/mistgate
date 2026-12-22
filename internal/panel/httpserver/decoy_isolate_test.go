//go:build !js

package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	decoypkg "github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A library site is served sandboxed to a browser with an admin's session, every page of it: it can share an address with
// the admin. A visitor or a scan gets it without a trace of that: no header an ordinary site would not send. The owner's
// directory is served as it is.
func TestPanelLibrarySiteIsSandboxed(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dir := t.TempDir()
	writeFile(t, dir, "index.html", "directory home")
	d := newDecoy(dir, nil, st)
	d.lib.(*libraryDecoy).ttl = 0
	serve := func(path, cookie string) http.Header {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: cookie, Value: "x"})
		}
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w.Header()
	}
	if w := serveDecoy(d, "/"); w.Header().Get("Content-Security-Policy") != "" {
		t.Errorf("the owner's directory: %v", w.Header())
	}
	site, err := st.CreateDecoySite(ctx, time.Now(), store.NewDecoySite{Name: "bakery", State: store.DecoyStateReady,
		Bundle: libraryBundle(t, "bakery", decoypkg.File{Path: "404.html", Content: []byte("gone")})})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPanelDecoySource(ctx, "site:"+site.ID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/404.html", "/nowhere"} {
		for _, cookie := range []string{auth.CookieName, auth.PlainHTTPCookieName} {
			h := serve(path, cookie)
			csp := h.Get("Content-Security-Policy")
			if !strings.HasPrefix(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") || h.Get("Access-Control-Allow-Origin") != "*" {
				t.Errorf("%s with %s: %v", path, cookie, h)
			}
		}
		for _, cookie := range []string{"", "lang"} {
			if h := serve(path, cookie); h.Get("Content-Security-Policy") != "" || h.Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("%s for a visitor (%q): %v", path, cookie, h)
			}
		}
	}
	// a secret mount answers a stranger with the site's 404 without going through the site
	w, r := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil)
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "x"})
	d.notFound(w, r)
	if !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "sandbox") || w.Body.String() != "gone" {
		t.Errorf("a mount's 404: %v %q", w.Header(), w.Body.String())
	}
}
