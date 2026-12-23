package resolver

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/mistgate/mistgate-dns/resolver"
)

// The counters outlive the cores they were counted by, each query once; standby's forwarding is no fallback, and the self
// check counts no query.
func TestTakeKeepsCountsAcrossCores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte("nameserver 198.51.100.7\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := resolvConf
	resolvConf = path
	t.Cleanup(func() { resolvConf = old })
	servers := []string{"192.0.2.1"}
	var on atomic.Bool
	on.Store(true)
	n := newFakeNet()
	h := New(func() []string { return servers }, on.Load, func() bool { return true }, nil)
	h.dial = n.dial
	h.SetBlocklist(blocklist(t, "ads.example"))
	w := h.Wrap(new(fakeEgress))
	plain, blocking := flowUDP(t, w, magicAddr), flowUDP(t, w, blockAddr)
	plain(ask("a.example."))
	plain(ask("a.example.")) // from the cache
	blocking(ask("ads.example."))
	servers = []string{"192.0.2.2"} // another core
	plain(ask("b.example."))
	want := func(step string, q, hits, blocked, fallbacks uint64) {
		t.Helper()
		if got := h.Take(); got != (core.Counters{Queries: q, Hits: hits, Blocked: blocked, Fallbacks: fallbacks}) {
			t.Errorf("%s: %+v", step, got)
		}
	}
	want("on, two cores", 4, 1, 1, 0)
	want("taken already", 0, 0, 0, 0)

	plain(ask("c.example."))
	servers = nil
	on.Store(false)
	plain(ask("d.example.")) // standby asks the fallback servers: that is its way, not a fallback
	blocking(ask("d.example."))
	want("on, then standby", 3, 1, 0, 0)

	if c, err := h.Check(context.Background()); err != nil || c.Fallback {
		t.Errorf("check on standby: %+v %v", c, err)
	}
	want("the check", 0, 0, 0, 0)

	// Switched on with a recursion that fails, the fallback is one.
	n.mu.Lock()
	n.cut = func(a string) bool { return a != "198.51.100.7:53" }
	n.mu.Unlock()
	on.Store(true)
	plain(ask("e.example."))
	want("on without recursion", 1, 0, 0, 1)
}

// An answer out of date, served because nobody answers now, is one from the cache; a query with nothing to serve fails.
func TestTakeCountsStaleAnswersAndFailures(t *testing.T) {
	n := newFakeNet()
	n.ttl = 1
	h, _ := switched(n, "192.0.2.1")
	u := flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)
	if !answered(u(ask("a.example."))) {
		t.Fatal("no answer to keep")
	}
	n.mu.Lock()
	n.cut = func(string) bool { return true }
	n.mu.Unlock()
	time.Sleep(1100 * time.Millisecond) // the answer's time to live
	u(ask("a.example."))
	u(ask("b.example."))
	if got := h.Take(); got != (core.Counters{Queries: 3, Hits: 1, SERVFAIL: 1}) {
		t.Errorf("%+v", got)
	}
}
