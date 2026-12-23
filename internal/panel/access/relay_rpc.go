package access

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/awg/mimicry"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// RelayService (relay.proto): the owner's CRUD of the relays, the ports an entry node forwards to servers on other nodes. The
// forward itself is the agent's (agent.proto "RELAY FORWARDS"); the fleet module puts it into the entry's desired state
// (fleet/desired.go). Here live the data, the port rules and the rule that makes a relay usable.

// relayProtocol stands in the port checks for a neighbour that is a relay, not a profile.
const relayProtocol = "relay"

// relayLabel names a relay where a refusal names the profile that holds a port.
func relayLabel(r store.RelayLink) string { return "relay to " + r.ExitNodeName }

// SetRelayGateForTest replaces the gate that lets a relay be switched on (nil restores the real one, relay_check.go). Call it
// before the service takes requests.
func (s *Service) SetRelayGateForTest(gate func(context.Context, store.RelayLink) error) {
	if gate == nil {
		gate = s.relayCheckGate
	}
	s.relayGate = gate
}

// RelayHandler returns the Connect path and handler of RelayService.
func (s *Service) RelayHandler() (string, http.Handler) {
	return adminv1connect.NewRelayServiceHandler(s, handlerOpts...)
}

// relayUsable is the rule for a person's entry of a server: the relay is switched on and its stages passed or were marked
// unverifiable, the entry's agent holds the forward, and the person can receive the exit's server through that entry. The twin
// servers of the subscription follow it (subRelays); candidate audiences reuse the recipient part before a relay exists.
func (s *Service) relayUsable(l store.RelayLink, exit store.AccessInboundFull, gs store.AccessGroups, u store.AccessUser) bool {
	return s.relayUsableFor(l, exit, gs, u, plugin.FormatURIList)
}

// relayUsableFor is relayUsable for a subscription of the given format (see usableForFormat).
func (s *Service) relayUsableFor(l store.RelayLink, exit store.AccessInboundFull, gs store.AccessGroups, u store.AccessUser, format plugin.ClientFormat) bool {
	if !l.Enabled || l.State != "active" || !s.relayRecipientUsableFor(l, exit, gs, u, format) {
		return false
	}
	settings, err := s.mergedSettings(exit.Profile)
	if err != nil {
		return false
	}
	spec, err := s.buildSpec(exit, settings)
	if err != nil {
		return false
	}
	v, ok := relayView(l, exit, spec.Listen.Port)
	return ok && relayPathUsable(v)
}

// relayRecipientUsable is the subscriber part shared by an existing relay and a candidate with no relay state yet.
func (s *Service) relayRecipientUsable(l store.RelayLink, exit store.AccessInboundFull, gs store.AccessGroups, u store.AccessUser) bool {
	return s.relayRecipientUsableFor(l, exit, gs, u, plugin.FormatURIList)
}

func (s *Service) relayRecipientUsableFor(l store.RelayLink, exit store.AccessInboundFull, gs store.AccessGroups, u store.AccessUser, format plugin.ClientFormat) bool {
	return s.usableForFormat(exit, gs, u, format) && gs.Gives(exit.Profile.ID, exit.Node.ID, l.ViaNodeID) &&
		(u.AllNodes || slices.Contains(u.NodeIDs, l.ViaNodeID))
}

func relayPathUsable(l store.RelayLink) bool {
	return l.Enabled && l.State == "active" && l.Usable() && l.Live() && l.ViaNodeState == "active"
}

// relayAgentOK: the entry's agent can take a forward. A node that has not connected yet has no capabilities on record and
// is not refused: its first Hello decides.
func relayAgentOK(n store.AccessNode) bool {
	return n.State != "active" || slices.Contains(n.AgentCaps, agentcap.RelayForward)
}

func (s *Service) relayMsg(ctx context.Context, l store.RelayLink) *adminv1.Relay {
	return s.relayMsgOf(l, func() (store.AccessInboundFull, json.RawMessage, error) { return s.loadFull(ctx, l.InboundID) }, s.senderNames(ctx))
}

// relayMsgOf is relayMsg with the exit's server given by load and the names of probe senders by nameOf, so that a list of relays
// reads each once (ListRelays) instead of once per relay.
func (s *Service) relayMsgOf(l store.RelayLink, load func() (store.AccessInboundFull, json.RawMessage, error), nameOf func(string) string) *adminv1.Relay {
	var port uint16
	var other store.RelayOtherLeg
	var hasOther, targeted bool
	var version string
	if f, merged, err := load(); err == nil {
		version = protocols.AWGVersion(f.Profile.Protocol, merged)
		if spec, err := s.buildSpec(f, merged); err == nil {
			port = f.RelayInbound().RelayExit(f.Node.Address, spec.Listen.Port).Port
			other, hasOther = l.OtherLegFor(f.RelayInbound(), f.Node.Addrs(), spec.Listen.Port)
			l, targeted = relayView(l, f, spec.Listen.Port)
		}
	}
	if !targeted {
		l = l.ForTarget("", "")
	}
	out := &adminv1.Relay{
		Id: l.ID, InboundId: l.InboundID, ExitNodeId: l.ExitNodeID, ExitNodeName: l.ExitNodeName,
		ProfileId: l.ProfileID, ProfileName: l.ProfileName, Protocol: l.Protocol, AwgVersion: version,
		ViaNodeId: l.ViaNodeID, ViaNodeName: l.ViaNodeName, Network: l.Network, Port: uint32(l.Port),
		Enabled: l.Enabled, State: inboundStates[l.State], LastError: l.LastError, ToIp: l.ToIP, ExitLive: l.Live(),
		AgentSupported: slices.Contains(l.ViaNodeCaps, agentcap.RelayForward), CreatedUnix: l.CreatedAt.Unix(),
		Check: s.relayCheckOf(l, nameOf), Leg: l.Leg, ActiveLeg: l.ActiveFamily(), LegReturn: l.LegReturn,
		Ipv6LegSupported: slices.Contains(l.ViaNodeCaps, agentcap.RelayForwardV6),
	}
	if !l.AppliedAt.IsZero() {
		out.AppliedUnix = l.AppliedAt.Unix()
	}
	if check, ok := l.Check(); ok {
		if monitor := check.Monitor; monitor != nil {
			out.Monitor = &adminv1.RelayMonitor{AtUnix: monitor.AtUnix, Ok: monitor.OK, Stage: monitor.Stage, Code: monitor.Code,
				ResponseMs: monitor.ResponseMS, FailStreak: monitor.FailStreak}
		}
		if counters := check.Counters; counters != nil {
			out.Bytes, out.Packets, out.CountedUnix = counters.Bytes, counters.Packets, counters.CountedUnix
			if l.Enabled { // a switched-off forward carries nothing, whatever its last reading said
				out.Bps = counters.BPS(s.now())
			}
		}
	}
	if hasOther { // the probe of the other family, only while it is the answer for the target of now; never its address
		out.OtherLeg = relayStageMsg(other.Leg, nameOf)
		out.OtherLeg.Family = other.Family
		if other.ReverseReach != (store.RelayStage{}) {
			out.OtherReverseReach = relayStageMsg(other.ReverseReach, nameOf)
			out.OtherReverseReach.Family = other.Family
		}
	}
	out.ExitPort = uint32(port)
	fillRelayMode(out, l)
	return out
}

func (s *Service) ListRelays(ctx context.Context, req *connect.Request[adminv1.ListRelaysRequest]) (*connect.Response[adminv1.ListRelaysResponse], error) {
	links, err := s.st.RelayLinks(ctx, store.RelayFilter{NodeID: req.Msg.NodeId})
	if err != nil {
		return nil, s.internal("list relays", err)
	}
	// The exits' servers (with profile and node) are read once for all the relays, and the sender names are shared.
	ids := make([]string, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.InboundID)
	}
	fulls, err := s.st.Access().InboundsFullByIDs(ctx, ids)
	if err != nil {
		return nil, s.internal("list relays", err)
	}
	nameOf := s.senderNames(ctx)
	out := &adminv1.ListRelaysResponse{Relays: make([]*adminv1.Relay, 0, len(links))}
	for _, l := range links {
		load := func() (store.AccessInboundFull, json.RawMessage, error) {
			f, ok := fulls[l.InboundID]
			if !ok {
				return f, nil, store.ErrNotFound
			}
			merged, err := s.mergedSettings(f.Profile)
			return f, merged, err
		}
		out.Relays = append(out.Relays, s.relayMsgOf(l, load, nameOf))
	}
	return connect.NewResponse(out), nil
}

func (s *Service) CreateRelay(ctx context.Context, req *connect.Request[adminv1.CreateRelayRequest]) (*connect.Response[adminv1.CreateRelayResponse], error) {
	m := req.Msg
	mode := m.Mode
	if mode == "" {
		mode = store.RelayModeAuto
	}
	if !store.ValidRelayMode(mode) {
		return nil, invalid("mode must be auto, dnat or reverse")
	}
	leg := m.Leg
	if leg == "" {
		leg = store.RelayLegAuto
	}
	if !store.ValidRelayLeg(leg) {
		return nil, invalid("leg must be auto, ipv4 or ipv6")
	}
	if m.InboundId == "" || m.ViaNodeId == "" {
		return nil, invalid("inbound_id and via_node_id are required")
	}
	if m.Port != 0 && !store.RelayPortOK(m.Port) {
		return nil, invalid("port must be 443 or 1024-65535")
	}
	a := s.st.Access()
	f, merged, err := s.loadFull(ctx, m.InboundId)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("inbound")
	case err != nil:
		return nil, s.internal("load inbound", err)
	}
	entry, err := a.Node(ctx, m.ViaNodeId)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("node")
	case err != nil:
		return nil, s.internal("get node", err)
	}
	if entry.ID == f.Node.ID {
		return nil, coded(connect.CodeInvalidArgument, "same_node", "node", entry.Name)
	}
	if entry.State == "retired" || f.Node.State == "retired" {
		return nil, coded(connect.CodeFailedPrecondition, "node_retired")
	}
	if !relayAgentOK(entry) {
		return nil, coded(connect.CodeFailedPrecondition, "agent_old", "node", entry.Name)
	}
	spec, err := s.buildSpec(f, merged)
	if err != nil {
		return nil, buildRefusal(err, f.Node.Name)
	}
	if why := protocols.IPv6Unsupported(spec); why != "" {
		return nil, coded(connect.CodeFailedPrecondition, "relay_unsupported", "reason", why)
	}
	if existing, err := s.st.RelayLinks(ctx, store.RelayFilter{InboundID: f.Inbound.ID, ViaNodeID: entry.ID}); err != nil {
		return nil, s.internal("list relays", err)
	} else if len(existing) > 0 {
		return nil, coded(connect.CodeAlreadyExists, "relay_exists", "node", entry.Name, "exit", f.Node.Name)
	}

	s.relayMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.relayMu.Unlock()
		}
	}()
	// An agent takes at most plugin.MaxRelayForwards forwards (hostctl.MaxForwards) and fails the rest. Every relay row of the entry can
	// be switched on and then carries one forward (bridges take none: the bridge is a listener, not a forward), so the table is
	// bounded here, under the relay lock, and the 65th relay is refused at creation instead of sitting in failed.
	if onEntry, err := s.st.RelayLinks(ctx, store.RelayFilter{ViaNodeID: entry.ID}); err != nil {
		return nil, s.internal("list relays", err)
	} else if len(onEntry) >= plugin.MaxRelayForwards {
		return nil, coded(connect.CodeFailedPrecondition, "relay_forwards_full", "node", entry.Name, "max", strconv.Itoa(plugin.MaxRelayForwards))
	}
	others, _, err := s.nodeInbounds(ctx, entry.ID, "")
	if err != nil {
		return nil, err
	}
	network := spec.Listen.Network
	exitPort := f.RelayInbound().RelayExit(f.Node.Address, spec.Listen.Port).Port
	legged := store.RelayLink{Relay: store.Relay{ViaNodeID: entry.ID, Network: network, Mode: mode, Leg: leg}, ExitNodeID: f.Node.ID,
		ExitNodeName: f.Node.Name, ViaNodeName: entry.Name, ViaNodeCaps: entry.AgentCaps}
	if err := s.relayLegRefusal(ctx, legged); err != nil {
		return nil, err
	}
	port := uint16(m.Port)
	reserved443, err := s.reservedRelayPort(ctx, entry.ID, network, plugin.SubHostPort)
	if err != nil {
		return nil, err
	}
	if reserved443 != "" && port == plugin.SubHostPort {
		return nil, coded(connect.CodeFailedPrecondition, reserved443, "node", entry.Name)
	}
	if port == 0 {
		others = reservePublicPorts(others)
	}
	portFree := func(p uint16) bool {
		return store.RelayPortOK(uint32(p)) && (reserved443 == "" || p != plugin.SubHostPort) &&
			clashOf(plugin.Listen{Network: network, Port: p}, others) == nil
	}
	var naturalPort uint16
	if f.Profile.Protocol == "awg" {
		var settings struct {
			Obfuscation struct {
				Preset string `json:"preset"`
			} `json:"obfuscation"`
		}
		if json.Unmarshal(merged, &settings) == nil {
			for _, candidate := range mimicry.NaturalPorts(settings.Obfuscation.Preset) {
				p := uint16(candidate)
				if portFree(p) {
					naturalPort = p
					break
				}
			}
		}
	}
	switch {
	case port != 0:
		if err := portRefusal(plugin.InboundSpec{Protocol: f.Profile.Protocol, Listen: plugin.Listen{Network: network, Port: port}}, entry.Name, others, nil, s.now(), portSubject{}); err != nil {
			return nil, err
		}
	case naturalPort != 0:
		port = naturalPort
	case portFree(exitPort):
		port = exitPort // the same port as on the exit, when it is free here
	default:
		free := freePorts(f.Profile.Protocol, 1, portFree)
		if len(free) == 0 {
			return nil, coded(connect.CodeFailedPrecondition, "no_clean_port")
		}
		port = free[0]
	}
	r := store.Relay{ID: store.NewID("rly_"), InboundID: f.Inbound.ID, ViaNodeID: entry.ID, Network: network, Port: port, Leg: leg, LegReturn: m.LegReturn}
	r.Mode = mode
	if mode == store.RelayModeReverse {
		candidate := store.RelayLink{Relay: r, ViaNodeCaps: entry.AgentCaps, ExitNodeCaps: f.Node.AgentCaps}
		if reason := reverseBlocked(candidate); reason != "" {
			return nil, coded(connect.CodeFailedPrecondition, "reverse_unavailable", "reason", reason)
		}
	}
	// A pair whose agents cannot run the bridge gets none of it: no endpoint is chosen (it would hold a port of the entry for
	// nothing) and the relay is the DNAT forward it has always been, until both agents list the capability.
	if network == "tcp" && mode != store.RelayModeDNAT && reverseBlockedOf(network, entry.AgentCaps, f.Node.AgentCaps) == "" {
		if _, err := s.ensureBridgeEndpoint(ctx, entry.ID, &plugin.Listen{Network: network, Port: port}); err != nil {
			return nil, err
		}
	}
	if err := s.st.CreateRelay(ctx, r, s.now()); err != nil {
		return nil, s.relayStoreError(err, entry.Name, f.Node.Name, port, "create relay")
	}
	s.relayMu.Unlock()
	locked = false
	if mode == store.RelayModeReverse {
		link, err := s.st.RelayLink(ctx, r.ID)
		if err != nil {
			_ = s.st.DeleteRelay(context.WithoutCancel(ctx), r.ID)
			return nil, s.internal("read relay for reverse gate", err)
		}
		if err := s.reverseRelayGate(ctx, link, store.RelayModeReverse); err != nil {
			if deleteErr := s.st.DeleteRelay(context.WithoutCancel(ctx), r.ID); deleteErr != nil && !errors.Is(deleteErr, store.ErrNotFound) {
				s.log.Warn("remove relay refused by reverse gate", "code", "relay_reverse_rollback_failed", "relay", r.ID, "err", deleteErr)
			}
			return nil, err
		}
	}
	s.audit(ctx, actor(ctx), "relay.create", map[string]any{"relay": r.ID, "via": entry.Name, "exit": f.Node.Name,
		"inbound": f.Inbound.ID, "network": network, "port": port, "leg": leg, "leg_return": m.LegReturn})
	link, err := s.st.RelayLink(ctx, r.ID)
	if err != nil {
		return nil, s.internal("read relay", err)
	}
	return connect.NewResponse(&adminv1.CreateRelayResponse{Relay: s.relayMsg(ctx, link)}), nil
}

// relayLegRefusal is why a relay with this mode and leg cannot be: the entry's agent cannot carry the leg (agent_old), or another
// relay of the pair that may use the bridge has the other family (leg_conflict): the bridge is one transport per pair of nodes.
func (s *Service) relayLegRefusal(ctx context.Context, l store.RelayLink) error {
	if l.LegAgentOld() {
		return coded(connect.CodeFailedPrecondition, "agent_old", "node", l.ViaNodeName)
	}
	if !l.BridgeServed() {
		return nil
	}
	links, err := s.st.RelayLinks(ctx, store.RelayFilter{ViaNodeID: l.ViaNodeID})
	if err != nil {
		return s.internal("list relays", err)
	}
	for _, o := range links {
		if o.ID != l.ID && o.ExitNodeID == l.ExitNodeID && o.BridgeServed() && o.ActiveFamily() != l.ActiveFamily() {
			return coded(connect.CodeFailedPrecondition, "leg_conflict", "exit", l.ExitNodeName)
		}
	}
	return nil
}

// relayStoreError turns a refusal of the relay table into the coded error the caller sees.
func (s *Service) relayStoreError(err error, entry, exit string, port uint16, op string) error {
	switch {
	case errors.Is(err, store.ErrRelayExists):
		return coded(connect.CodeAlreadyExists, "relay_exists", "node", entry, "exit", exit)
	case errors.Is(err, store.ErrRelayPortTaken):
		return coded(connect.CodeAlreadyExists, "port_taken", "port", strconv.Itoa(int(port)), "node", entry, "profile", "relay")
	case errors.Is(err, store.ErrRelayNodes):
		return coded(connect.CodeFailedPrecondition, "node_retired")
	case errors.Is(err, store.ErrNotFound):
		return notFound("relay")
	}
	return s.internal(op, err)
}

func (s *Service) UpdateRelay(ctx context.Context, req *connect.Request[adminv1.UpdateRelayRequest]) (*connect.Response[adminv1.UpdateRelayResponse], error) {
	m := req.Msg
	if m.Port != nil && !store.RelayPortOK(*m.Port) {
		return nil, invalid("port must be 443 or 1024-65535")
	}
	link, err := s.st.RelayLink(ctx, m.Id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("relay")
	case err != nil:
		return nil, s.internal("get relay", err)
	}
	var patch store.RelayPatch
	params := map[string]any{"relay": link.ID, "via": link.ViaNodeName, "exit": link.ExitNodeName}
	modeChanged := false
	if m.Mode != nil {
		if !store.ValidRelayMode(*m.Mode) {
			return nil, invalid("mode must be auto, dnat or reverse")
		}
		if *m.Mode != link.Mode {
			patch.Mode = m.Mode
			params["mode"] = *m.Mode
			modeChanged = true
		}
	}
	if m.Leg != nil {
		if !store.ValidRelayLeg(*m.Leg) {
			return nil, invalid("leg must be auto, ipv4 or ipv6")
		}
		if *m.Leg != link.Leg {
			patch.Leg = m.Leg
			params["leg"] = *m.Leg
		}
	}
	if m.LegReturn != nil && *m.LegReturn != link.LegReturn {
		patch.LegReturn = m.LegReturn
		params["leg_return"] = *m.LegReturn
	}
	port := link.Port
	if m.Port != nil && uint16(*m.Port) != port {
		port = uint16(*m.Port)
		patch.Port = &port
		params["port"] = port
	}
	enabled := link.Enabled
	if m.Enabled != nil {
		enabled = *m.Enabled
	}
	claimsPort := patch.Port != nil || enabled && (!link.Enabled || patch.Mode != nil || patch.Leg != nil)
	if claimsPort {
		if err := s.relayPortRefusal(ctx, link, port); err != nil {
			return nil, err
		}
	}
	legMoved := false
	if patch.Mode != nil || patch.Leg != nil {
		legged := link
		if patch.Mode != nil {
			legged.Mode = *patch.Mode
		}
		if patch.Leg != nil {
			legged.Leg = *patch.Leg
		}
		if err := s.relayLegRefusal(ctx, legged); err != nil {
			return nil, err
		}
		legMoved = legged.ActiveFamily() != link.ActiveFamily()
	}
	if m.Enabled != nil && *m.Enabled != link.Enabled {
		on := *m.Enabled
		if on {
			entry, err := s.st.Access().Node(ctx, link.ViaNodeID)
			if err != nil {
				return nil, s.internal("get node", err)
			}
			if !relayAgentOK(entry) {
				return nil, coded(connect.CodeFailedPrecondition, "agent_old", "node", entry.Name)
			}
			gated := link
			if patch.Port != nil {
				gated.Port = *patch.Port
			}
			mode := link.Mode
			if patch.Mode != nil {
				mode = *patch.Mode
				gated.Mode = mode
			}
			if err := s.relayModeGate(ctx, gated, mode); err != nil {
				return nil, err
			}
		}
		patch.Enabled = &on
		params["enabled"] = on
	}
	if modeChanged && link.Enabled && patch.Enabled == nil && *patch.Mode == store.RelayModeReverse {
		if err := s.relayModeGate(ctx, link, *patch.Mode); err != nil {
			return nil, err
		}
	}
	if patch.Enabled == nil && patch.Port == nil && patch.Mode == nil && patch.Leg == nil && patch.LegReturn == nil {
		return connect.NewResponse(&adminv1.UpdateRelayResponse{Relay: s.relayMsg(ctx, link)}), nil
	}

	if err := func() error {
		s.relayMu.Lock() // not held while the entry is waited for (relaySettle)
		defer s.relayMu.Unlock()
		if patch.Port != nil {
			others, _, err := s.nodeInbounds(ctx, link.ViaNodeID, link.ID)
			if err != nil {
				return err
			}
			if err := portRefusal(plugin.InboundSpec{Protocol: link.Protocol, Listen: plugin.Listen{Network: link.Network, Port: *patch.Port}}, link.ViaNodeName, others, nil, s.now(), portSubject{}); err != nil {
				return err
			}
		}
		// The node may have become a subscription host or a mirror while the relay's proof was running.
		if claimsPort {
			if err := s.relayPortRefusal(ctx, link, port); err != nil {
				return err
			}
		}
		next := link
		if patch.Mode != nil {
			next.Mode = *patch.Mode
		}
		// A DNAT-only relay can leave a dormant bridge on the subscription port. Recheck the
		// endpoint before publishing a mode that serves it, even when the forward is disabled.
		if next.BridgeServed() && (!link.BridgeServed() || patch.Enabled != nil && *patch.Enabled) && reverseBlocked(next) == "" {
			var extra *plugin.Listen
			if patch.Port != nil {
				extra = &plugin.Listen{Network: link.Network, Port: port}
			}
			if _, err := s.ensureBridgeEndpoint(ctx, link.ViaNodeID, extra); err != nil {
				return err
			}
		}
		s.clearRelayPath(ctx, link.ID) // a new forward is unproven until its path check passes
		if err := s.st.UpdateRelay(ctx, link.ID, patch, s.now()); err != nil {
			port := link.Port
			if patch.Port != nil {
				port = *patch.Port
			}
			return s.relayStoreError(err, link.ViaNodeName, link.ExitNodeName, port, "update relay")
		}
		s.audit(ctx, actor(ctx), "relay.update", params)
		if patch.Enabled != nil && !*patch.Enabled {
			s.relayHome(ctx, link.ID)
		}
		s.notify.StateChanged() // the entry's desired state carries the forward only while it is switched on
		return nil
	}(); err != nil {
		return nil, err
	}
	if patch.Enabled == nil || *patch.Enabled {
		s.controlRelay(ctx, link.ID, false, false) // not under the relay lock: it may run a proof that takes a minute
	}
	next, err := s.st.RelayLink(ctx, link.ID)
	if err != nil {
		return nil, s.internal("read relay", err)
	}
	// A relay that is on after this change (switched on now, moved to another port or to the other family) has a new forward nobody has reached
	// from outside: wait for the entry to install it and check the path, or switch the relay off again.
	if next.Enabled && (patch.Enabled != nil || patch.Port != nil || legMoved || patch.Mode != nil && *patch.Mode == store.RelayModeReverse) {
		if err := s.relaySettleFn(ctx, next); err != nil {
			return nil, err
		}
		if next, err = s.st.RelayLink(ctx, link.ID); err != nil {
			return nil, s.internal("read relay", err)
		}
	}
	return connect.NewResponse(&adminv1.UpdateRelayResponse{Relay: s.relayMsg(ctx, next)}), nil
}

func (s *Service) DeleteRelay(ctx context.Context, req *connect.Request[adminv1.DeleteRelayRequest]) (*connect.Response[adminv1.DeleteRelayResponse], error) {
	link, err := s.st.RelayLink(ctx, req.Msg.Id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("relay")
	case err != nil:
		return nil, s.internal("get relay", err)
	}
	switch err := s.st.DeleteRelay(ctx, link.ID); {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("relay")
	case err != nil:
		return nil, s.internal("delete relay", err)
	}
	s.audit(ctx, actor(ctx), "relay.delete", map[string]any{"relay": link.ID, "via": link.ViaNodeName, "exit": link.ExitNodeName, "reason": "admin"})
	s.notify.StateChanged()
	return connect.NewResponse(&adminv1.DeleteRelayResponse{}), nil
}

// auditRelaysGone writes the audit rows of relays that went with their server (DeleteInbound).
func (s *Service) auditRelaysGone(ctx context.Context, gone []store.RelayLink, reason string) {
	for _, l := range gone {
		s.audit(ctx, actor(ctx), "relay.delete", map[string]any{"relay": l.ID, "via": l.ViaNodeName, "exit": l.ExitNodeName, "reason": reason})
	}
}
