//go:build !js

package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	decoypkg "github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A library site is served sandboxed to the browser of a signed-in admin, every page of it: it can share an address with the
// admin. What a sandboxed page then asks for (no cookie, the origin "null") gets CORS. A visitor or a scan sees no trace of
// that, whatever cookie or origin it makes up: no header an ordinary site would not send. The owner's directory is served
// as it is.
func TestPanelLibrarySiteIsSandboxed(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, dir, "index.html", "directory home")
	e := newTestEnv(t, func(c *Config) { c.DecoyDir = dir })
	st := e.st
	e.srv.decoy.lib.(*libraryDecoy).ttl = 0
	session := roleSession(t, st, "owner")
	const admin, stranger = "198.51.100.7:1000", "203.0.113.9:1000"
	handler := e.srv.Public()
	serve := func(path, from, cookie, origin string) http.Header {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = from
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Header()
	}
	plain := func(what string, h http.Header) {
		t.Helper()
		if h.Get("Content-Security-Policy") != "" || h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: %v", what, h)
		}
	}
	sandboxed := func(what string, h http.Header) {
		t.Helper()
		csp := h.Get("Content-Security-Policy")
		if !strings.HasPrefix(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") || h.Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s: %v", what, h)
		}
	}
	plain("the owner's directory", serve("/", admin, session, ""))
	site, err := st.CreateDecoySite(ctx, time.Now(), store.NewDecoySite{Name: "bakery", State: store.DecoyStateReady,
		Bundle: libraryBundle(t, "bakery", decoypkg.File{Path: "404.html", Content: []byte("gone")})})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetPanelDecoySource(ctx, "site:"+site.ID); err != nil {
		t.Fatal(err)
	}
	plain("a made-up origin before any admin came", serve("/", admin, "", "null"))
	for _, path := range []string{"/", "/404.html", "/nowhere"} {
		sandboxed(path+" for the admin", serve(path, admin, session, ""))
		sandboxed(path+" asked by the admin's sandboxed page", serve(path, admin, "", "null"))
		plain(path+" for a visitor", serve(path, stranger, "", ""))
		plain(path+" for a visitor's page", serve(path, stranger, "lang=en", "https://localhost"))
		plain(path+" with a made-up cookie", serve(path, stranger, auth.CookieName+"=x; "+auth.PlainHTTPCookieName+"=x", ""))
		plain(path+" with a made-up origin", serve(path, stranger, "", "null"))
		plain(path+" for a visitor behind the admin's address", serve(path, admin, "", ""))
	}
	// a secret mount answers a stranger with the site's 404 without going through the site
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Cookie", session)
	w := httptest.NewRecorder()
	d := newDecoy(dir, nil, st)
	d.lib.(*libraryDecoy).ttl = 0
	d.notFound(w, e.srv.withPublicContext(r))
	sandboxed("a mount's 404", w.Header())
	if w.Body.String() != "gone" {
		t.Errorf("a mount's 404: %q", w.Body.String())
	}
}
