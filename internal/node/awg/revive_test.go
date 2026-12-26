package awg

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/node/awg/awgcfg"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The agent brings an inbound that failed after its start back with the same Apply: that one is rebuilt, the other is not.
func TestSameApplyRebuildsAFailedInboundAndLeavesTheNeighbour(t *testing.T) {
	for _, tt := range []struct {
		detail string
		lose   func(e *Engine, fb *fakeBackend)
	}{
		{"iface_down", func(_ *Engine, fb *fakeBackend) {
			fb.mu.Lock()
			defer fb.mu.Unlock()
			delete(fb.devs, p1)
		}},
		{"port_not_listening", func(e *Engine, _ *fakeBackend) {
			e.portListening = func(port uint16) bool { return port != 51842 }
		}},
	} {
		t.Run(tt.detail, func(t *testing.T) {
			e, fb, _ := newTestEngine(t)
			first := spec(t, "inb1", 51842, nil)
			second := spec(t, "inb2", 51843, func(s *awgcfg.Settings) { s.PrivateKey = b64(2); s.Obfuscation.S1 = 31 })
			second.Tunnel.AddrV4 = netip.MustParsePrefix("10.66.8.1/22")
			second.Tunnel.AddrV6 = netip.Prefix{}
			a := cred("a", 0x0a, 5)
			b := credData(cred("b", 0x0b, 5), func(j *credJSON) { j.AllowedIPs = []string{"10.66.8.5/32"} })
			mustApply(t, e, first, a)
			mustApply(t, e, second, b)

			tt.lose(e, fb)
			if h := e.Health(); h[0].State != plugin.RunFailed || h[0].Detail != tt.detail || h[1].State != plugin.RunRunning {
				t.Fatalf("health %+v", h)
			}
			e.portListening = func(uint16) bool { return true }
			fb.take()
			if _, err := e.Apply(context.Background(), first, []plugin.UserCred{a}); err != nil {
				t.Fatal(err)
			}
			calls := fb.take()
			if !slices.Contains(calls, "create:"+p1) || slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "mgawg51843") }) {
				t.Fatalf("calls: %v", calls)
			}
			if h := e.Health(); h[0].State != plugin.RunRunning || h[1].State != plugin.RunRunning || !fb.hasPeer(p1, 0x0a) {
				t.Fatalf("health after Apply %+v", h)
			}
		})
	}
}
