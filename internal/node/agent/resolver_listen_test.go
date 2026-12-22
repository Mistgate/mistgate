package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"runtime"
	"slices"
	"strings"
	"testing"

	core "github.com/mistgate/mistgate-dns/resolver"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/plugin"
)

func TestResolverListenErrorIsLoggedOnce(t *testing.T) {
	var logs strings.Builder
	a := &Agent{log: slog.New(slog.NewTextHandler(&logs, nil)), cfg: Config{ResolverListen: func([]netip.Prefix) ([]netip.Addr, error) { return nil, errors.New("bind failed") }}}
	for i := 0; i < 3; i++ {
		a.syncResolver(t.Context(), &model{}, []hostctl.Tunnel{{Addr4: netip.MustParseAddr("10.66.4.1"), Subnet4: netip.MustParsePrefix("10.66.4.0/22")}}, true)
	}
	if got := strings.Count(logs.String(), "resolver_listen_failed"); got != 1 {
		t.Fatalf("warnings = %d", got)
	}
}

// Announced switched off as well: it says the agent follows the switch.
func TestResolverCapability(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) { c.ResolverListen = func([]netip.Prefix) ([]netip.Addr, error) { return nil, nil } }})
	announced := func() (bool, bool) {
		caps := h.a.capabilities()
		return slices.Contains(caps, agentcap.NodeResolver), slices.Contains(caps, agentcap.ResolverBlock)
	}
	linux := runtime.GOOS == "linux"
	if resolver, block := announced(); resolver != linux || block {
		t.Fatalf("announced without a taker of the list: %v %v", resolver, block)
	}
	h.a.cfg.SetBlocklist = func(*core.Blocklist) {}
	if resolver, block := announced(); resolver != linux || block != linux {
		t.Fatalf("announced: %v %v", resolver, block)
	}
	h.a.cfg.ResolverListen = nil
	if resolver, block := announced(); resolver || block {
		t.Fatal("announced without a resolver")
	}
}

// dnsHost records the DNS table the agent asks for.
type dnsHost struct {
	hostctl.Host
	dns [][]hostctl.Tunnel
}

func (h *dnsHost) SetTunnelDNS(_ context.Context, ts []hostctl.Tunnel) error {
	h.dns = append(h.dns, ts)
	return nil
}

func TestTunnelDNSOnlyForOpenSocketsAndAFreePort(t *testing.T) {
	a4, b4 := netip.MustParseAddr("10.66.4.1"), netip.MustParseAddr("10.66.8.1")
	ts := []hostctl.Tunnel{
		{Iface: "mgawg1", Addr4: a4, Subnet4: netip.MustParsePrefix("10.66.4.0/22")},
		{Iface: "mgawg2", Addr4: b4, Subnet4: netip.MustParsePrefix("10.66.8.0/22")},
	}
	h := &dnsHost{}
	var asked []netip.Prefix
	a := &Agent{log: slog.New(slog.DiscardHandler), host: h, cfg: Config{ResolverListen: func(want []netip.Prefix) ([]netip.Addr, error) {
		if asked = want; len(want) == 0 {
			return nil, nil
		}
		return []netip.Addr{b4}, errors.New("10.66.4.1: address already in use")
	}}}
	a.syncResolver(t.Context(), &model{}, ts, true)
	if got := h.dns[0]; len(asked) != 2 || len(got) != 1 || got[0].Addr4 != b4 || !a.resolverUp || a.resolverErr == "" {
		t.Fatalf("asked %v, table for %v, up %v, err %q", asked, got, a.resolverUp, a.resolverErr)
	}
	in := func(s plugin.InboundSpec) *model { return &model{inbounds: map[string]*inbound{"x": {spec: s}}} }
	for _, port := range []uint16{15353, 15354} {
		for name, m := range map[string]*model{
			"tcp inbound": in(plugin.InboundSpec{Enabled: true, Listen: plugin.Listen{Network: "tcp", Port: port}}),
			"udp inbound": in(plugin.InboundSpec{Enabled: true, Listen: plugin.Listen{Network: "udp", Port: port}}),
			"hy2 site":    in(plugin.InboundSpec{Enabled: true, Protocol: "hysteria2", TLS: plugin.TLS{Mode: plugin.TLSSelfSigned}, Settings: fmt.Appendf(nil, `{"masquerade":{"tcp_port":%d}}`, port), Listen: plugin.Listen{Network: "udp", Port: 443}}),
			"relay":       {relays: []plugin.RelayForward{{ID: "r", Port: port}}},
			"bridge":      {bridgeServe: &plugin.BridgeServe{Port: port}},
		} {
			h.dns = nil
			a.syncResolver(t.Context(), m, ts, true)
			if len(asked) != 0 || len(h.dns) != 1 || len(h.dns[0]) != 0 || a.resolverUp || !strings.Contains(a.resolverErr, fmt.Sprintf("port %d is used by", port)) {
				t.Errorf("%s on %d: asked %v, table %v, up %v, err %q", name, port, asked, h.dns, a.resolverUp, a.resolverErr)
			}
		}
	}
	a.syncResolver(t.Context(), in(plugin.InboundSpec{Listen: plugin.Listen{Network: "tcp", Port: 15353}}), ts, true)
	if len(asked) != 2 {
		t.Error("a disabled inbound holds the port")
	}
}

type idleTunHost struct {
	*dnsHost
	hostctl.TunnelHost // never called without a tunnel
}

// The redirect of the last tunnel was refused: a later sweep, with no tunnel left, takes it down.
func TestResolverRedirectRemovalIsRetried(t *testing.T) {
	h := &dnsHost{}
	a := &Agent{log: slog.New(slog.DiscardHandler), host: idleTunHost{dnsHost: h}, resolverErr: "DNS table: nft failed", resolverUsed: true,
		cfg: Config{ResolverListen: func([]netip.Prefix) ([]netip.Addr, error) { return nil, nil }}}
	a.syncTunnels(t.Context(), &model{})
	a.syncTunnels(t.Context(), &model{})
	if len(h.dns) != 1 || len(h.dns[0]) != 0 || a.resolverErr != "" {
		t.Fatalf("table calls %v, err %q", h.dns, a.resolverErr)
	}
}
