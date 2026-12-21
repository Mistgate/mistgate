package agent

import (
	"errors"
	"log/slog"
	"net/netip"
	"runtime"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/hostctl"
)

func TestResolverListenErrorIsLoggedOnce(t *testing.T) {
	var logs strings.Builder
	a := &Agent{log: slog.New(slog.NewTextHandler(&logs, nil)), cfg: Config{ResolverListen: func([]netip.Addr) error { return errors.New("bind failed") }}}
	for i := 0; i < 3; i++ {
		a.syncResolver(t.Context(), []hostctl.Tunnel{{Addr4: netip.MustParseAddr("10.66.4.1")}})
	}
	if got := strings.Count(logs.String(), "resolver_listen_failed"); got != 1 {
		t.Fatalf("warnings = %d", got)
	}
}
func TestResolverCapability(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) { c.ResolverListen = func([]netip.Addr) error { return nil } }})
	has := func() bool {
		for _, c := range h.a.capabilities() {
			if c == agentcap.NodeResolver {
				return true
			}
		}
		return false
	}
	if got := has(); got != (runtime.GOOS == "linux") {
		t.Fatalf("capability = %v", got)
	}
	h.a.cfg.ResolverListen = nil
	if has() {
		t.Fatal("capability without listener")
	}
}
