package dns

import (
	"context"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The node resolver as the panel sees it (admin.v1.NodeResolver): decided here, for the node cards, the fleet and the
// DNS presets alike. The rules are written in node.proto.

// ResolverStale: a report older than this says nothing current about the node.
const ResolverStale = 5 * time.Minute

// ResolverNode is what the panel holds about the resolver of one node.
type ResolverNode struct {
	ID        string   // only Preset.ForNodes needs it: the nodes to mark
	Tunnel    bool     // only Preset.ForNodes: the answer is an AmneziaWG config, so the address is reached inside the tunnel
	Caps      []string // the connected or last-seen agent's
	On        bool     // the switch (Node.node_resolver_enabled)
	Marked    bool     // GiveResolver marked the node
	Connected bool
	LastSeen  time.Time
	Report    store.NodeResolverReport
}

// NodeResolver is the message of one node, without day.
func NodeResolver(n ResolverNode, now time.Time) *adminv1.NodeResolver {
	out := &adminv1.NodeResolver{AddressGiven: n.Marked, BlockSupported: store.CapabilityPresent(n.Caps, agentcap.ResolverBlock)}
	if !store.CapabilityPresent(n.Caps, agentcap.NodeResolverStandby) {
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_AGENT_OLD
		return out
	}
	var report *agentv1.ResolverHealth
	if n.Report.JSON != "" {
		h := &agentv1.ResolverHealth{}
		if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(n.Report.JSON), h) == nil {
			report = h
		}
	}
	h := report
	if h == nil {
		h = &agentv1.ResolverHealth{}
	}
	// a mode outside the contract says nothing, and its number does not reach the screens
	knownMode := h.Mode >= agentv1.ResolverMode_RESOLVER_MODE_SELF && h.Mode <= agentv1.ResolverMode_RESOLVER_MODE_STANDBY
	if knownMode {
		out.Mode = adminv1.NodeResolverMode(h.Mode) // the two enums have the same numbers
	}
	out.LatencyMs, out.ErrorCode, out.CheckedUnix = h.LatencyMs, h.ErrorCode, h.CheckedUnix
	out.BlockNames, out.BlockUpdatedUnix = h.BlockNames, h.BlockUpdatedUnix
	// The result of the self check does not change ready. Without a report both conditions are false. The switch counts
	// beside the report's mode: a node switched off without the mark may lose the link before it says so.
	out.Ready = h.AddressGiven ||
		n.On && (h.Mode == agentv1.ResolverMode_RESOLVER_MODE_SELF || h.Mode == agentv1.ResolverMode_RESOLVER_MODE_SERVERS)
	// so does a result of the check that this panel does not know: not OK
	known := knownMode && h.Check >= agentv1.ResolverCheck_RESOLVER_CHECK_PENDING && h.Check <= agentv1.ResolverCheck_RESOLVER_CHECK_FAILED

	// The order is the contract's: the first that applies is the state.
	switch {
	case !n.On && !n.Marked:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF
		return out
	case !n.Connected || report == nil || !known || now.Sub(n.Report.ReportedAt) > ResolverStale ||
		n.On && h.Mode == agentv1.ResolverMode_RESOLVER_MODE_STANDBY:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN
		if !n.LastSeen.IsZero() {
			out.StateSinceUnix = n.LastSeen.Unix()
		}
		return out
	case h.Check == agentv1.ResolverCheck_RESOLVER_CHECK_FAILED:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_DOWN
	case h.ErrorCode == "listen_failed" || h.ErrorCode == "firewall_failed":
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_DEGRADED
	case !n.On:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF
	case h.Check == agentv1.ResolverCheck_RESOLVER_CHECK_FALLBACK:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_FALLBACK
	default:
		out.State = adminv1.NodeResolverState_NODE_RESOLVER_STATE_OK
	}
	out.StateSinceUnix = n.Report.StateSince.Unix()
	return out
}

// CountReadiness adds one active node to the readiness of the fleet; on is its switch.
func CountReadiness(r *adminv1.ResolverReadiness, on bool, n *adminv1.NodeResolver) {
	r.NodesTotal++
	if on {
		r.NodesOn++
	}
	if n.Ready {
		r.NodesReady++
		if n.BlockSupported && n.BlockNames > 0 {
			r.NodesBlockReady++
		}
	}
}

// resolverReadiness counts the active nodes, in two reads whatever their number.
func (s *Service) resolverReadiness(ctx context.Context) (*adminv1.ResolverReadiness, error) {
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		return nil, err
	}
	reports, err := s.st.NodeResolverReports(ctx)
	if err != nil {
		return nil, err
	}
	out := &adminv1.ResolverReadiness{Address: dnsdefaults.NodeResolver, BlockAddress: dnsdefaults.NodeResolverBlock}
	for _, n := range nodes {
		if n.State != "active" {
			continue
		}
		// ready does not depend on the link, so no live row is read here
		msg := NodeResolver(ResolverNode{Caps: n.AgentCaps, On: n.NodeResolver, Marked: !n.ResolverGivenAt.IsZero(),
			Report: store.NodeResolverReport{JSON: reports[n.ID]}}, s.now())
		CountReadiness(out, n.NodeResolver, msg)
	}
	return out, nil
}
