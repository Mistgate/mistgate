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
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A library site is served sandboxed, every page of it: it can share an address with the admin. The owner's directory and
// the built-in page are served as they are.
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
		h := serveDecoy(d, path).Header()
		csp := h.Get("Content-Security-Policy")
		if !strings.HasPrefix(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") || h.Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s: %v", path, h)
		}
	}
	// a secret mount answers a stranger with the site's 404 without going through the site
	w := httptest.NewRecorder()
	d.notFound(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "sandbox") || w.Body.String() != "gone" {
		t.Errorf("a mount's 404: %v %q", w.Header(), w.Body.String())
	}
}
