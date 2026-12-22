package httpserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/subclient"
)

// fakeMirrors trusts one header, the pass of nod_a, and counts how often it is asked.
type fakeMirrors struct{ asked atomic.Int32 }

func (m *fakeMirrors) Node(_ context.Context, header string) (string, bool) {
	m.asked.Add(1)
	if header != "nod_a good" {
		return "", false
	}
	return "nod_a", true
}

// mirrorEnv has two mounts that answer with what a handler sees: the subscriptions, which are mirrored, and the probe.
func mirrorEnv(t *testing.T, l Limits) (*testEnv, *fakeMirrors) {
	t.Helper()
	m := &fakeMirrors{}
	seen := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gone":
			http.NotFound(w, r)
		case "/post-only":
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			io.WriteString(w, auth.ClientIPFrom(r.Context()).String()+" "+
				r.Header.Get(subclient.MirrorHeader)+r.Header.Get(subclient.MirrorClientHeader))
		}
	})
	e := limited(t, l, func(c *Config) {
		c.PublicMounts = map[string]http.Handler{subPrefix: seen, "/probe-mount/": seen}
		c.Mirrors, c.MirrorPrefix = m, subPrefix
	})
	return e, m
}

func passed(secret, client string) map[string]string {
	h := map[string]string{subclient.MirrorHeader: "nod_a " + secret}
	if client != "" {
		h[subclient.MirrorClientHeader] = client
	}
	return h
}

func TestMirrorPass(t *testing.T) {
	off := Rate{PerSecond: -1}
	e, m := mirrorEnv(t, Limits{Public: off, Admin: off, Agent: off, Mirror: off})
	get := func(path string, hdr map[string]string, mark, body string) {
		t.Helper()
		r := do(t, http.MethodGet, e.public.URL, path, hdr)
		if got := r.header.Get(subclient.MirrorHeader); got != mark || (body != "" && r.body != body) {
			t.Errorf("%s %v: mark %q, body %q; want %q, %q", path, hdr, got, r.body, mark, body)
		}
	}
	get(subPrefix+"tok", passed("good", "203.0.113.5"), "pass", "203.0.113.5 ")
	get(subPrefix+"tok", passed("good", "::ffff:203.0.113.5"), "pass", "203.0.113.5 ")
	// Untrusted: the address it names is ignored, and neither header reaches the handler.
	get(subPrefix+"tok", passed("bad", "203.0.113.5"), "", "127.0.0.1 ")
	get(subPrefix+"tok", passed("good", ""), "", "127.0.0.1 ")
	get(subPrefix+"tok", passed("good", "203.0.113.5:80"), "", "127.0.0.1 ")
	get(subPrefix+"tok", map[string]string{subclient.MirrorClientHeader: "203.0.113.5"}, "", "127.0.0.1 ")
	// The pass is worth nothing outside the subscriptions: it is not even looked at.
	before := m.asked.Load()
	get("/probe-mount/tok", passed("good", "203.0.113.5"), "", "127.0.0.1 ")
	get(testPrefix, passed("good", "203.0.113.5"), "", "")
	get(testPrefix+"api/x", passed("good", "203.0.113.5"), "", "")
	get("/", passed("good", "203.0.113.5"), "", "")
	get(subPrefix+"/tok", passed("good", "203.0.113.5"), "", "") // not canonical
	if m.asked.Load() != before {
		t.Error("a pass was checked outside the subscriptions")
	}
	// Where the panel would show its decoy the node is told to show its own.
	for _, path := range []string{"gone", "post-only"} {
		r := do(t, http.MethodGet, e.public.URL, subPrefix+path, passed("good", "203.0.113.5"))
		if r.status != 404 || r.body != "" || r.header.Get(subclient.MirrorHeader) != "decoy" || r.header.Get("Content-Type") != "" {
			t.Errorf("%s: %d %q %v", path, r.status, r.body, r.header)
		}
		sameResponse(t, path+" of a stranger", do(t, http.MethodGet, e.public.URL, "/no/such/page", nil),
			do(t, http.MethodGet, e.public.URL, subPrefix+path, passed("bad", "203.0.113.5")))
	}
	// Behind a subscription host the same holds. The recorder, unlike a server, would show a body after the empty 404.
	for path, want := range map[string][2]string{"tok": {"pass", "203.0.113.5 "}, "gone": {"decoy", ""}} {
		req := httptest.NewRequest(http.MethodGet, subPrefix+path, nil)
		req = req.WithContext(context.WithValue(req.Context(), tunnelConnKey{}, tunnelConn{}))
		for k, v := range passed("good", "203.0.113.5") {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		e.srv.Public().ServeHTTP(rec, req)
		if rec.Header().Get(subclient.MirrorHeader) != want[0] || rec.Body.String() != want[1] {
			t.Errorf("tunneled %s: %v %q", path, rec.Header(), rec.Body.String())
		}
	}
}

func TestMirrorPassLimits(t *testing.T) {
	off, slow := Rate{PerSecond: -1}, Rate{PerSecond: 0.001, Burst: 2}
	// Each person behind a mirror has a bucket of their own, apart from the one of the same address coming directly.
	e, _ := mirrorEnv(t, Limits{Public: slow, Admin: off, Agent: off, Mirror: off})
	status := func(hdr map[string]string) int {
		t.Helper()
		r := do(t, http.MethodGet, e.public.URL, subPrefix+"tok", hdr)
		if _, mirrored := hdr[subclient.MirrorHeader]; mirrored && r.header.Get(subclient.MirrorHeader) != "pass" {
			t.Errorf("%v: %d without the mark", hdr, r.status)
		}
		return r.status
	}
	for _, hdr := range []map[string]string{passed("good", "203.0.113.5"), passed("good", "203.0.113.6"), xff("203.0.113.5")} {
		if a, b, c := status(hdr), status(hdr), status(hdr); a != 200 || b != 200 || c != 429 {
			t.Errorf("%v: %d %d %d", hdr, a, b, c)
		}
	}
	// The node has a bucket for all it passes on, whatever clients it names.
	e, _ = mirrorEnv(t, Limits{Public: off, Admin: off, Agent: off, Mirror: slow})
	if a, b, c := status(passed("good", "203.0.113.1")), status(passed("good", "203.0.113.2")), status(passed("good", "203.0.113.3")); a != 200 || b != 200 || c != 429 {
		t.Errorf("node bucket: %d %d %d", a, b, c)
	}
	if got := status(xff("203.0.113.3")); got != 200 {
		t.Errorf("a direct client behind a full node bucket: %d", got)
	}
}

func TestMirrorPrefixMustBeAMount(t *testing.T) {
	if err := tryConfig(t, func(c *Config) { c.Mirrors = &fakeMirrors{} }); err == nil {
		t.Error("mirrors without their mount are accepted")
	}
}
