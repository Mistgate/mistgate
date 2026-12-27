package access

import (
	"context"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The subscription host's 443 (design/adr/0018-panel-behind-nat.md): while a node is a host, a change of its inbounds that
// would make the role unfit there (plugin.SubHostRoutes: a REALITY server showing someone else's site, a Hysteria2 site holding
// TCP 443, a service that cannot share the port, one that asks for the subscription name) is refused, as the agent would refuse
// to run the role. A subscription mirror keeps its 443 the same way, and so does the routers' gate.

// subHostRoles is the role of a node, set by the subscription host (SetSubHostRoles).
type subHostRoles = func(nodeID string) (plugin.SubHostRole, bool)

// SetSubHostRoles tells access which nodes are subscription hosts, and with what role.
func (s *Service) SetSubHostRoles(roles func(nodeID string) (plugin.SubHostRole, bool)) {
	s.hostRoles.Store(&roles)
}

func (s *Service) hostRole(nodeID string) (plugin.SubHostRole, bool) {
	if p := s.hostRoles.Load(); p != nil && *p != nil {
		return (*p)(nodeID)
	}
	return plugin.SubHostRole{}, false
}

// reservedRelayPort is the refusal code when the port belongs to the node's own role, a subscription host, a mirror or the routers'
// gate, and "" when it does not. It applies to a relay's entry listener, including a standalone reverse bridge site.
func (s *Service) reservedRelayPort(ctx context.Context, nodeID, network string, port uint16) (string, error) {
	if network != "tcp" || port != plugin.SubHostPort {
		return "", nil
	}
	n, err := s.st.Node(ctx, nodeID)
	if err != nil {
		return "", s.internal("get node", err)
	}
	return s.roleOn443(n), nil
}

// roleOn443 is reservedRelayPort for TCP 443 of a node that is read already.
func (s *Service) roleOn443(n store.NodeRow) string {
	if _, ok := s.hostRole(n.ID); ok {
		return "sub_host_relay_conflict"
	}
	if n.SubMirrorName != "" {
		return "sub_mirror_relay_conflict"
	}
	if n.RouterGateDomain != "" {
		return "router_gate_relay_conflict"
	}
	return ""
}

// nodeRoutes are the routes a subscription host or a mirror adds on TCP 443 beside the given inbounds, as the agent plans them: none
// when the inbounds leave no place for the role.
func (s *Service) nodeRoutes(n store.NodeRow) func([]plugin.InboundSpec) []plugin.TCPExtraRoute {
	return func(specs []plugin.InboundSpec) []plugin.TCPExtraRoute {
		var routes []plugin.TCPExtraRoute
		if role, ok := s.hostRole(n.ID); ok {
			routes, _ = plugin.SubHostRoutes(role, specs)
		}
		if n.SubMirrorName != "" {
			mirror, _ := plugin.SubMirrorRoutesOn(plugin.SubHostPort, n.SubMirrorName, specs, routes)
			routes = append(routes, mirror...)
		}
		return routes
	}
}

// relayPortRefusal refuses the entry port of l that belongs to the node's own role.
func (s *Service) relayPortRefusal(ctx context.Context, l store.RelayLink, port uint16) error {
	code, err := s.reservedRelayPort(ctx, l.ViaNodeID, l.Network, port)
	if err != nil || code == "" {
		return err
	}
	return coded(connect.CodeFailedPrecondition, code, "node", l.ViaNodeName)
}

// enabledSpecs are the specs of the enabled inbounds among listens.
func enabledSpecs(listens []nodeListen, skip string) []plugin.InboundSpec {
	var out []plugin.InboundSpec
	for _, l := range listens {
		if l.enabled && l.spec.ID != "" && l.spec.ID != skip {
			out = append(out, l.spec)
		}
	}
	return out
}

// hostRefusal refuses a change that leaves the inbounds of n after (the enabled ones) unfit for its role on TCP 443: a subscription
// host when the inbounds before it were not unfit for that same reason, a mirror or the routers' gate when it could be served before.
func (s *Service) hostRefusal(n store.NodeRow, before, after []plugin.InboundSpec) error {
	if role, ok := s.hostRole(n.ID); ok {
		_, was := plugin.SubHostRoutes(role, before)
		if _, now := plugin.SubHostRoutes(role, after); now != "" && now != was {
			return coded(connect.CodeFailedPrecondition, "sub_host_inbound_unfit", "node", n.Name, "reason", now)
		}
	}
	if err := mirrorRefusal(n, before, after); err != nil {
		return err
	}
	return s.gateRefusal(n, before, after)
}

func (s *Service) gateRefusal(n store.NodeRow, before, after []plugin.InboundSpec) error {
	if s.gateUnfit(n, before) == "" {
		if now := s.gateUnfit(n, after); now != "" {
			return coded(connect.CodeFailedPrecondition, "router_gate_inbound_unfit", "node", n.Name, "reason", now)
		}
	}
	return nil
}

// gateUnfit says why n cannot be the routers' gate beside the given inbounds, as the agent decides it; "" when it can or is no
// gate.
func (s *Service) gateUnfit(n store.NodeRow, specs []plugin.InboundSpec) string {
	if n.RouterGateDomain == "" {
		return ""
	}
	_, _, why := plugin.RouterGateRoutesOn(plugin.SubHostPort, routergate.GateName(n.RouterGateDomain), nil, specs, s.nodeRoutes(n)(specs))
	return why
}

func mirrorRefusal(n store.NodeRow, before, after []plugin.InboundSpec) error {
	if mirrorUnfit(n, before) == "" {
		if now := mirrorUnfit(n, after); now != "" {
			return coded(connect.CodeFailedPrecondition, "sub_mirror_inbound_unfit", "node", n.Name, "reason", now)
		}
	}
	return nil
}

// mirrorUnfit says why n cannot serve its mirror beside the given inbounds, as the agent decides it; "" when it can or is no mirror.
func mirrorUnfit(n store.NodeRow, specs []plugin.InboundSpec) string {
	if n.SubMirrorName == "" {
		return ""
	}
	// Without the routes of the node's host role: no inbound changes the names it answers to.
	_, why := plugin.SubMirrorRoutesOn(plugin.SubHostPort, n.SubMirrorName, specs, nil)
	return why
}

// MirrorAddressRefusal refuses address as the new address of n when it would stop the node's mirror or the routers' gate
// (fleet.Config.AddressRefusal): a server with no name of its own answers to the node's address, and has none under an IP address.
func (s *Service) MirrorAddressRefusal(ctx context.Context, n store.NodeRow, address string) error {
	if n.SubMirrorName == "" && n.RouterGateDomain == "" {
		return nil
	}
	all, err := s.st.Access().InboundsFull(ctx, n.ID)
	if err != nil {
		return s.internal("inbounds", err)
	}
	var before, after []plugin.InboundSpec
	for _, f := range all {
		if !f.Inbound.Enabled {
			continue
		}
		merged, err := s.mergedSettings(f.Profile)
		if err != nil {
			return s.internal("open profile secrets", err)
		}
		// one that does not build is not run
		if spec, err := s.buildSpec(f, merged); err == nil {
			before = append(before, spec)
		}
		f.Node.Address = address
		if spec, err := s.buildSpec(f, merged); err == nil {
			after = append(after, spec)
		}
	}
	if err := mirrorRefusal(n, before, after); err != nil {
		return err
	}
	return s.gateRefusal(n, before, after)
}

// roleNode is the node when it has a role on TCP 443: a subscription host, a mirror or the routers' gate.
func (s *Service) roleNode(ctx context.Context, nodeID string) (store.NodeRow, bool, error) {
	n, err := s.st.Node(ctx, nodeID)
	if err != nil {
		return n, false, s.internal("get node", err)
	}
	return n, s.roleOn443(n) != "", nil
}

// hostRefusalOf is hostRefusal for spec (new, changed, switched on or off) among the node's inbounds as they are stored.
func (s *Service) hostRefusalOf(ctx context.Context, nodeID string, spec plugin.InboundSpec, enabled bool) error {
	n, ok, err := s.roleNode(ctx, nodeID)
	if err != nil || !ok {
		return err
	}
	all, _, err := s.nodeInbounds(ctx, nodeID, "")
	if err != nil {
		return err
	}
	after := enabledSpecs(all, spec.ID)
	if enabled {
		after = append(after, spec)
	}
	return s.hostRefusal(n, enabledSpecs(all, ""), after)
}

// hostRefusalOfDelete is hostRefusal for the removal of inbound id.
func (s *Service) hostRefusalOfDelete(ctx context.Context, nodeID, id string) error {
	n, ok, err := s.roleNode(ctx, nodeID)
	if err != nil || !ok {
		return err
	}
	all, _, err := s.nodeInbounds(ctx, nodeID, "")
	if err != nil {
		return err
	}
	return s.hostRefusal(n, enabledSpecs(all, ""), enabledSpecs(all, id))
}
