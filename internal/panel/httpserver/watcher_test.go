//go:build !js

package httpserver

import (
	"bytes"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
)

// The header of the external watcher is counted on the public listener, and only there: the admin listener, a request without
// the header and a header with another value do not count. The hook gets no argument (no client address), and nothing about
// the header reaches the log.
func TestWatcherHeaderCountsOnlyOnThePublicListener(t *testing.T) {
	var seen atomic.Int32
	var logs bytes.Buffer
	e := newTestEnv(t, func(c *Config) {
		c.OnWatcher = func() { seen.Add(1) }
		c.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	watcher := map[string]string{WatcherHeader: "1"}

	for _, path := range []string{"/", "/robots.txt", "/no/such/page"} { // the decoy answers all of them
		before := seen.Load()
		do(t, "GET", e.public.URL, path, watcher)
		if seen.Load() != before+1 {
			t.Errorf("GET %s on the public listener with the header: counted %d times", path, seen.Load()-before)
		}
	}
	got := seen.Load()
	do(t, "GET", e.public.URL, "/", nil)
	do(t, "GET", e.public.URL, "/", map[string]string{WatcherHeader: "0"})
	do(t, "GET", e.public.URL, "/", map[string]string{WatcherHeader: "yes"})
	do(t, "GET", e.public.URL, "/", map[string]string{"X-Watcher": "1"})
	do(t, "GET", e.admin.URL, "/", watcher)
	do(t, "GET", e.admin.URL, testPrefix, watcher)
	if seen.Load() != got {
		t.Errorf("counted %d requests that are not the watcher's", seen.Load()-got)
	}
	if strings.Contains(strings.ToLower(logs.String()), "watcher") {
		t.Errorf("the watcher's header reached the log: %s", logs.String())
	}
}

// A server with no hook (a panel without the status of the integrations, the other Workers) takes the header like any other.
func TestWatcherHeaderWithoutAHookIsIgnored(t *testing.T) {
	e := newTestEnv(t)
	if r := do(t, "GET", e.public.URL, "/", map[string]string{WatcherHeader: "1"}); r.status != 200 && r.status != 404 {
		t.Errorf("status %d", r.status)
	}
}
