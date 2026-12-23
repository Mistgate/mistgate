package main

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/mistgate/mistgate/internal/node/agent"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/dnstunnel"
	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hysteria2"
	"github.com/mistgate/mistgate/internal/node/mist"
	"github.com/mistgate/mistgate/internal/node/mtproto"
	"github.com/mistgate/mistgate/internal/node/resolver"
	ttengine "github.com/mistgate/mistgate/internal/node/trusttunnel"
	"github.com/mistgate/mistgate/internal/node/vless"
	"github.com/mistgate/mistgate/internal/node/warp"
)

// agentHooks are the things the engines and the WARP manager ask of the agent, which does not exist yet when they are
// built (agent.New builds the engines). newAgent fills them in right after New; until then they answer "nothing".
type agentHooks struct {
	dns      func() []string
	awgMode  func() string
	awgPeers func() int // the AmneziaWG devices of the node (the userspace fallback's memory ceiling)
	warpEmit func(warp.Event)
	// noClientV6 says "IPv6 for clients" is off (NodeSettings.client_ipv6_disabled): the direct egress dials IPv4 only.
	noClientV6 func() bool
	// resolverOn says the owner switched the node resolver on (NodeSettings.node_resolver_enabled).
	resolverOn func() bool
	// resolverStandby says a subscription may carry the resolver's address: switched off, it still forwards.
	resolverStandby func() bool
}

// fill points the hooks at the agent.
func (h *agentHooks) fill(a *agent.Agent) {
	h.dns, h.awgMode, h.awgPeers, h.warpEmit = a.DNS, a.AwgBackend, a.AwgPeers, a.WarpEvent
	h.noClientV6, h.resolverOn, h.resolverStandby = a.ClientIPv6Disabled, a.NodeResolverEnabled, a.NodeResolverStandby
}

// wire is the one place that knows which engines and host-side services this build contains. The agent core
// (internal/node/agent) imports none of them. dns is the agent's NodeSettings resolver list.
func wire(stateDir string, log *slog.Logger, hooks *agentHooks) (agent.Config, map[string]engine.Factory, error) {
	dns := func() []string {
		if hooks.dns == nil {
			return nil
		}
		return hooks.dns()
	}
	resolverOn := func() bool { return hooks.resolverOn != nil && hooks.resolverOn() } // the hooks are filled after wire
	res := resolver.New(dns, resolverOn,
		func() bool { return hooks.resolverStandby != nil && hooks.resolverStandby() }, log.With("source", "resolver"))
	// One count of each person's UDP sessions for both exits and all engines.
	udp := egress.NewUDPLimit(egress.UDPPerPerson)
	// Only the direct egress follows the switch of IPv6 for clients: WARP's exit is Cloudflare's, not this node's uplink.
	// Names are looked up over the node's own uplink for WARP too, as the DNS servers always were.
	direct := udp.Wrap(res.Wrap(egress.New(dns, egress.Names(res.Names), egress.IPv4OnlyWhen(func() bool { return hooks.noClientV6 != nil && hooks.noClientV6() }))))
	cs := certs.New(filepath.Join(stateDir, "certs"))
	cs.Log = log.With("source", "certs")

	// The WARP manager owns the mgwarp device, its routing table and rules; the agent feeds it the WarpSpec of the
	// desired state and hands its egress to the engines (egress "warp"). Without a WarpSpec it does nothing to the host.
	wm, err := warp.New(warp.Options{
		Log: log.With("source", "warp"), DNS: dns, Names: res.Names,
		Emit: func(ev warp.Event) {
			if hooks.warpEmit != nil {
				hooks.warpEmit(ev)
			}
		},
	})
	if err != nil {
		return agent.Config{}, nil, fmt.Errorf("warp: %w", err)
	}
	warpEgress := udp.Wrap(res.Wrap(wm.Egress()))
	cfg := agent.Config{
		ResolverVersion: resolver.Version(),
		ResolverListen:  res.Listen,
		ResolverCheck:   res.Check,
		ResolverTake:    res.Take,
		ResolverRestart: res.Restart,
		SetBlocklist:    res.SetBlocklist,
		StateDir:        stateDir,
		Certs:           cs,
		Warp:            wm,
		Egress: func(name string) (engine.Egress, error) {
			switch name {
			case "", "direct":
				return direct, nil
			case "warp":
				// The agent does not start an inbound with egress warp on a node without WARP; this is the second
				// line: an engine that asks anyway gets an error, never the direct egress.
				if !wm.Configured() {
					return nil, errors.New("egress warp: not configured on this node")
				}
				return warpEgress, nil
			}
			return nil, fmt.Errorf("egress %q is not available on this node", name)
		},
	}
	factories := map[string]engine.Factory{
		"hysteria2":       hysteria2.Factory,
		"vless":           vless.Factory,
		ttengine.Protocol: ttengine.Factory,
		mtproto.Protocol:  mtproto.Factory,
		// Experimental. Listens on nothing until the panel sends an enabled dnstunnel inbound; its static key is made then.
		dnstunnel.Protocol: func(env engine.Env) (engine.Engine, error) {
			env.NodeResolver = resolverOn
			return dnstunnel.FactoryAt(filepath.Join(stateDir, "dnstunnel", "server.key"))(env)
		},
		awg.Protocol: func(env engine.Env) (engine.Engine, error) {
			mode := func() string {
				if hooks.awgMode == nil {
					return ""
				}
				return hooks.awgMode()
			}
			w := newAwgEngine(env, mode)
			w.peers = func() int {
				if hooks.awgPeers == nil {
					return 0
				}
				return hooks.awgPeers()
			}
			return w, nil
		},
	}
	if mist.Factory != nil {
		factories[mist.Protocol] = mist.Factory
	}
	return cfg, factories, nil
}
