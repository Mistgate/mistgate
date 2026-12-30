package fleet

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/agentlink"
	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/enginever"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/nodeshare"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

type nodeService struct{ f *Fleet }

var (
	nodeNameRe = regexp.MustCompile(`^[a-z0-9-]{2,24}$`)
	hostRe     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
)

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }

// Refusals the admin UI words itself ("err.<code>", web/src/lib/errors.ts).
var (
	errNodeOffline = connect.NewError(connect.CodeFailedPrecondition, errors.New("node_offline"))
	errNodeRetired = connect.NewError(connect.CodeFailedPrecondition, errors.New("node_retired"))
	errNameTaken   = connect.NewError(connect.CodeAlreadyExists, errors.New("name_taken"))
)

func internalErr(log func(msg string, args ...any), what string, err error) error {
	log(what, "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func validAddress(a string) bool {
	return len(a) <= 253 && (net.ParseIP(a) != nil || hostRe.MatchString(a))
}

func validResolver(r string) bool {
	if net.ParseIP(r) != nil {
		return true
	}
	host, port, err := net.SplitHostPort(r)
	return err == nil && net.ParseIP(host) != nil && port != ""
}

// The limits of a node's free text, in characters; the admin's node settings and install forms allow the same.
const (
	maxNodeText  = 100 // location, provider
	maxNodeNotes = 500
	maxNodeLabel = 40 // the public label
)

// validPublicLabel: the owner's text for people (the Mistgate app shows it). At most maxNodeLabel characters, valid UTF-8, and no
// control character of any kind (the line and paragraph separators included) and no direction or invisible-space character
// (store.UnsafeDisplayRune), so that it is one plain line wherever it is shown. The joiner and non-joiner stay.
func validPublicLabel(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxNodeLabel && !strings.ContainsFunc(s, store.UnsafeDisplayRune)
}

// validText: at most max characters (runes, like the admin's form fields count them), valid UTF-8, no control characters.
func validText(s string, max int) bool {
	return validTextWith(s, max, "")
}

// validNotes is validText for the node's notes, which may also hold line breaks and tabs. Those count toward the limit
// like any other character: what is checked is what is stored.
func validNotes(s string) bool {
	return validTextWith(s, maxNodeNotes, "\n\r\t")
}

func validTextWith(s string, max int, allowed string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if (r < 0x20 || r == 0x7f) && !strings.ContainsRune(allowed, r) {
			return false
		}
	}
	return true
}

func todayStart(now time.Time) int64 {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()
}

// audit records an admin action; a failure to write it is logged, not fatal.
func (f *Fleet) audit(ctx context.Context, action string, params map[string]string) {
	b, _ := json.Marshal(params)
	err := f.st.Audit(ctx, f.now(), store.AuditEntry{Actor: f.cfg.Actor(ctx), Action: action, Params: string(b), Result: "ok"})
	if err != nil {
		f.log.Warn("audit", "action", action, "err", err)
	}
}

// --- status ---

type nodeStatus struct {
	status adminv1.NodeStatus
	reason *adminv1.StatusReason
}

func reason(code string, kv ...string) *adminv1.StatusReason {
	r := &adminv1.StatusReason{Code: code, Params: map[string]string{}}
	for i := 0; i+1 < len(kv); i += 2 {
		r.Params[kv[i]] = kv[i+1]
	}
	return r
}

// problem is what counts towards the problems of the fleet, the same rule as the SPA's isProblem (lib/node-status.ts): a
// node that is down or lets no client through, or an online one with any reason but a slightly drifting clock. A host
// blip, a pending node and an update are not problems.
func (st nodeStatus) problem() bool {
	switch st.status {
	case adminv1.NodeStatus_NODE_STATUS_DOWN, adminv1.NodeStatus_NODE_STATUS_NO_TRAFFIC:
		return true
	case adminv1.NodeStatus_NODE_STATUS_ONLINE:
		return st.reason != nil && st.reason.Code != "clock_skew"
	}
	return false
}

// liveRelayEntries is the entry nodes of the enabled relays that lead to a usable server: one that failed itself, or whose exit is
// off, failed or gone, brings nobody to its entry. A pending relay counts: it is being switched on. Only a node without a profile needs the answer (enabled is store.FleetEnabledInbounds), so a fleet
// where every node has one costs no read: the Overview is polled every 10 seconds.
func (f *Fleet) liveRelayEntries(ctx context.Context, nodes []store.NodeRow, enabled map[string]map[string]store.EnabledInbound) (map[string]bool, error) {
	if !slices.ContainsFunc(nodes, func(n store.NodeRow) bool { return len(enabled[n.ID]) == 0 }) {
		return nil, nil
	}
	relays, err := f.st.RelayLinks(ctx, store.RelayFilter{EnabledOnly: true})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, l := range relays {
		if l.State != "failed" && l.Live() {
			out[l.ViaNodeID] = true
		}
	}
	return out, nil
}

// inboundsOf is the node's part of store.FleetEnabledInbounds. A node without enabled inbounds gets an empty map (known:
// none), never nil (nil tells statusOf that the caller did not look).
func inboundsOf(all map[string]map[string]store.EnabledInbound, nodeID string) map[string]store.EnabledInbound {
	if m := all[nodeID]; m != nil {
		return m
	}
	return map[string]store.EnabledInbound{}
}

// statusOf derives the status shown in the UI from the stored state, its live projection and time. enabled is the node's
// enabled inbounds (inbound id -> its profile and stored failure); nil when the caller needs the status alone, and then the reasons that
// count profiles (no_profiles, the profile and the counts of inbound_failed) are left out.
// health is the node's entry of Health.NodeHealthSummaries, which the caller reads once per request.
func (f *Fleet) statusOfLive(ctx context.Context, n store.NodeRow, live store.NodeLiveRow, enabled map[string]store.EnabledInbound, hasRelayEntry bool, now time.Time, health store.NodeHealthSummary) nodeStatus {
	switch n.State {
	case "retired":
		return nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_RETIRED}
	case "pending":
		st := nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_PENDING}
		exp, err := f.st.PendingEnrollmentExpiry(ctx, n.ID, now)
		switch {
		case err != nil:
		case exp.IsZero(): // no usable token: the command expired (or was used and the agent never came)
			st.reason = reason("enrollment_expired")
		default:
			st.reason = reason("enrollment_pending", "expires_in_minutes", fmt.Sprint(int(exp.Sub(now).Minutes())), "expires_unix", fmt.Sprint(exp.Unix()))
		}
		return st
	}
	if f.updating(n.ID) { // a rollout step is in flight: the agent re-executes and its stream drops for seconds
		return nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_UPDATING}
	}
	if live.Connected {
		view := decodeLiveView(live)
		st := nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_ONLINE}
		drift := live.Drift
		var failed []liveJSONHealth
		told := map[string]bool{}
		for _, h := range view.Health {
			_, known := enabled[h.InboundID]
			if h.RunState == "failed" && (enabled == nil || known) {
				failed = append(failed, h)
			}
			told[h.InboundID] = h.RunState == "failed" || h.RunState == "active"
		}
		// A server the agent keeps stopped is not in the statistics. One that refused a change and runs as before is, and works:
		// before the first batch of a session, or in a list cut at its limit, the two look the same and nothing is said.
		if view.IntervalEndUnix > 0 && len(view.Health) < maxLiveHealth {
			for _, id := range slices.Sorted(maps.Keys(enabled)) {
				if in := enabled[id]; in.Failed && !told[id] {
					failed = append(failed, liveJSONHealth{InboundID: id, Detail: in.Error})
				}
			}
		}
		switch {
		case len(failed) > 0:
			// failed of total: one profile of three down is "works partly", all of them is "broken"
			first := failed[0]
			st.reason = reason("inbound_failed", "inbound", first.InboundID, "error", first.Detail)
			if enabled != nil {
				st.reason.Params["profile"] = enabled[first.InboundID].Profile
				st.reason.Params["failed"] = fmt.Sprint(len(failed))
				st.reason.Params["total"] = fmt.Sprint(max(len(enabled), len(failed)))
			}
		case drift:
			st.reason = reason("state_drift")
		}
		switch {
		case health.NoTraffic: // the agent talks but every synthetic check fails
			st.status = adminv1.NodeStatus_NODE_STATUS_NO_TRAFFIC
			st.reason = reason("no_traffic", "failed", fmt.Sprint(health.Failed), "total", fmt.Sprint(health.Total))
		case st.reason == nil && health.DoctorFail != "":
			st.reason = reason("doctor_fail", "check", health.DoctorFail)
		}
		if st.reason == nil && enabled != nil && len(enabled) == 0 && !hasRelayEntry { // the agent is fine, but nobody gets this node
			st.reason = reason("no_profiles")
		}
		return st
	}
	gap := now.Sub(latest(n.LastSeenAt, n.LastDisconnectedAt, n.LastConnectedAt))
	minutes := fmt.Sprint(int(gap.Minutes()))
	if gap < blipWindow {
		return nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_BLIP, reason: reason("host_blip", "minutes", minutes)}
	}
	return nodeStatus{status: adminv1.NodeStatus_NODE_STATUS_DOWN, reason: reason("agent_silent", "minutes", minutes)}
}

func onlineByProtocolView(view liveJSONView) map[string]uint32 {
	seen := map[string]map[string]bool{}
	for _, o := range view.Online {
		if seen[o.Protocol] == nil {
			seen[o.Protocol] = map[string]bool{}
		}
		seen[o.Protocol][o.UserID] = true
	}
	out := map[string]uint32{}
	for p, u := range seen {
		out[p] = uint32(len(u))
	}
	return out
}

func protocolCounts(m map[string]uint32) []*adminv1.ProtocolCount {
	out := make([]*adminv1.ProtocolCount, 0, len(m))
	for p, n := range m {
		out = append(out, &adminv1.ProtocolCount{Protocol: p, Users: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Protocol < out[j].Protocol })
	return out
}

func pct(used, total uint64) float32 {
	if total == 0 {
		return 0
	}
	return float32(float64(used) * 100 / float64(total))
}

// nodeMessages is the one way to build the cards of existing nodes: the lookups every card needs are read once for the
// whole list. A failed read fails the list.
func (f *Fleet) nodeMessages(ctx context.Context, nodes []store.NodeRow) ([]*adminv1.Node, error) {
	now := f.now().UTC()
	protos, err := f.st.FleetNodeProtocols(ctx)
	if err != nil {
		return nil, fmt.Errorf("node protocols: %w", err)
	}
	today, err := f.todayBytesByNode(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("traffic today: %w", err)
	}
	relayToday, err := f.st.RelayTodayBytesByNode(ctx, todayStart(now))
	if err != nil {
		return nil, fmt.Errorf("relay traffic today: %w", err)
	}
	enabled, err := f.st.FleetEnabledInbounds(ctx)
	if err != nil {
		return nil, fmt.Errorf("node inbounds: %w", err)
	}
	relayEntries, err := f.liveRelayEntries(ctx, nodes, enabled)
	if err != nil {
		return nil, fmt.Errorf("node relay entries: %w", err)
	}
	liveRows, err := f.liveView(ctx)
	if err != nil {
		return nil, fmt.Errorf("node live: %w", err)
	}
	live := liveRowsByID(liveRows)
	panelBundle, _ := f.panelDecoyBundle() // no bundle is a normal state: the card then says the panel has no site
	healthSummaries := f.healthSummaries(ctx)
	d6 := f.ipv6Doctors(ctx)
	shares, err := f.st.NodeShares(ctx)
	if err != nil {
		return nil, fmt.Errorf("node shares: %w", err)
	}
	out := make([]*adminv1.Node, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, f.nodeMsg(ctx, node, protos[node.ID], today[node.ID], relayToday[node.ID], inboundsOf(enabled, node.ID), relayEntries[node.ID], now, live[node.ID], panelBundle, healthSummaries[node.ID], d6[node.ID], shares[node.ID]))
	}
	return out, nil
}

func (f *Fleet) nodeMessage(ctx context.Context, node store.NodeRow) (*adminv1.Node, error) {
	rows, err := f.nodeMessages(ctx, []store.NodeRow{node})
	if err != nil {
		return nil, err
	}
	return rows[0], nil
}

// nodeCardAfterWrite is the card an RPC answers with once its write is done. The write stands, so a failed read of the
// card is logged and the card comes without its counters instead of the RPC failing.
func (f *Fleet) nodeCardAfterWrite(ctx context.Context, n store.NodeRow) *adminv1.Node {
	card, err := f.nodeMessage(ctx, n)
	if err == nil {
		return card
	}
	f.log.Warn("read the node card after a write", "code", "node_card_failed", "node", n.ID, "err", err)
	live, err := f.liveRowsForNode(ctx, n.ID, true)
	if err != nil {
		f.log.Warn("read the node live projection after a write", "code", "node_card_failed", "node", n.ID, "err", err)
	}
	return f.nodeMsg(ctx, n, nil, 0, 0, nil, false, f.now().UTC(), live, nil, store.NodeHealthSummary{}, f.ipv6Doctor(ctx, n.ID), f.shareOf(ctx, n.ID))
}

// nodeMsg builds the Node message. protos, todayBytes, enabled and live are looked up by the caller once per
// request.
func (f *Fleet) nodeMsg(ctx context.Context, n store.NodeRow, protos []string, todayBytes, relayTodayBytes uint64, enabled map[string]store.EnabledInbound, hasRelayEntry bool, now time.Time, live store.NodeLiveRow, panelBundle *decoy.Bundle, health store.NodeHealthSummary, d6 store.IPv6Doctor, share store.NodeShare) *adminv1.Node {
	view := decodeLiveView(live)
	st := f.statusOfLive(ctx, n, live, enabled, hasRelayEntry, now, health)
	out := &adminv1.Node{
		Id: n.ID, Name: n.Name, CountryCode: n.CountryCode, Location: n.Location, Provider: n.Provider, Address: n.Address, Notes: n.Notes, PublicLabel: n.PublicLabel, LinkSealed: n.LinkSealed,
		Status: st.status, Reason: st.reason, Protocols: protos, TrafficTodayBytes: todayBytes, RelayTodayBytes: relayTodayBytes, AgentVersion: n.AgentVersion,
		LastSeenUnix: fleetUnix(live.LastSeenAt), AwgBackend: n.AwgBackend, TorrentBlockerEnabled: n.TorrentBlockerEnabled,
		BandwidthMbps: uint32(n.BandwidthMbps), ClientIpv6: n.ClientIPv6, NodeResolverEnabled: n.NodeResolver, Sharing: shareMsg(n, enabled, share, now),
	}
	caps := live.AgentCaps
	out.TorrentBlockerSupported = store.CapabilityPresent(caps, agentcap.TorrentGuard)
	out.ClientIpv6Supported = store.CapabilityPresent(caps, agentcap.ClientIPv6)
	out.NodeResolverSupported = store.CapabilityPresent(caps, agentcap.NodeResolverStandby)
	out.Resolver = resolverMsg(n, live, now)
	out.UserRateLimitSupported = store.CapabilityPresent(caps, agentcap.UserRateLimit)
	out.BridgePort = uint32(n.BridgePort)
	out.BridgePortReason, out.BridgePortProfileId = f.bridgePortReason(ctx, n)
	out.AwgPrepare = awgPrepareMsg(n, caps, now)
	out.Ipv6 = ipv6Msg(n, d6)
	if live.Connected {
		out.LinkViaNodeId = view.LinkViaNodeID
		out.Online = protocolCounts(onlineByProtocolView(view))
		if m := view.Metrics; m != nil {
			out.HasMetrics, out.CpuPct, out.RamPct, out.UptimeS = true, float32(m.CPUPct), pct(m.RAMUsedBytes, m.RAMTotalBytes), m.UptimeS
		}
	}
	out.Warp = f.warpSummary(ctx, n.ID, live.Connected, now)
	decoySupported := store.CapabilityPresent(caps, agentcap.Decoy)
	agentMode := n.DecoyAgentMode
	if agentMode == "" && !decoySupported {
		agentMode = decoy.ModeBuiltin
	}
	reasonCode := ""
	switch n.DecoyMode {
	case decoy.ModeBuiltin:
		// An old agent serves the built-in page anyway; a newer one may still be showing the site it had before.
		switch {
		case !decoySupported || agentMode == decoy.ModeBuiltin:
		case !live.Connected:
			reasonCode = "node_offline"
		default:
			reasonCode = "pending"
		}
	case decoy.ModePanel:
		switch {
		case panelBundle == nil:
			_, perr := f.panelDecoyBundle()
			reasonCode = panelReason(perr)
		case !decoySupported:
			reasonCode = "agent_too_old"
		case !live.Connected:
			reasonCode = "node_offline"
		case agentMode != decoy.ModePanel || n.DecoyAgentHash != panelBundle.Hash():
			reasonCode = "pending"
		}
	case decoy.ModeOwn:
		switch {
		case f.cfg.Remote != nil:
			reasonCode = "unavailable_in_edition"
		case n.DecoyBundleHash == "":
			reasonCode = "own_bundle_missing"
		case !decoySupported:
			reasonCode = "agent_too_old"
		case !live.Connected:
			reasonCode = "node_offline"
		case agentMode != decoy.ModeOwn || n.DecoyAgentHash != n.DecoyBundleHash:
			reasonCode = "pending"
		}
	}
	if reasonCode == "pending" && f.decoySyncFailed(n.ID) {
		reasonCode = "apply_failed"
	}
	out.DecoyMode = n.DecoyMode
	out.DecoySupported = decoySupported
	out.DecoyReasonCode = reasonCode
	out.DecoyBundleSha256 = n.DecoyBundleHash
	out.DecoyPanelAvailable = panelBundle != nil
	out.DecoyOwnAvailable = f.cfg.Remote == nil
	out.DecoyAgentMode = agentMode
	out.DecoyAgentSha256 = n.DecoyAgentHash
	out.DecoySiteId = n.DecoySiteID
	if auth.HidesNodeAddresses(ctx) {
		auth.HideNode(ctx, out)
	}
	return out
}

func (f *Fleet) bridgePortReason(ctx context.Context, n store.NodeRow) (string, string) {
	if n.BridgePort == 0 || n.BridgePort == 443 {
		return "", ""
	}
	inbounds, err := f.st.FleetInbounds(ctx, n.ID, false)
	if err != nil {
		return "port_443_taken", ""
	}
	type inboundSpec struct {
		row  store.FleetInboundRow
		spec plugin.InboundSpec
	}
	var specs []inboundSpec
	vless443 := false
	var forwarded443 uint16
	for _, row := range inbounds {
		if !row.Enabled {
			continue
		}
		spec, err := f.buildSpec(n, row)
		if err != nil {
			continue
		}
		if spec.Protocol == "vless" && spec.Listen.Network == "tcp" && cmp.Or(row.PublicPort, spec.Listen.Port) == 443 {
			vless443 = true
			if spec.Listen.Port != 443 {
				if forwarded443 != 0 && forwarded443 != spec.Listen.Port {
					return "port_443_taken", row.ProfileID
				}
				forwarded443 = spec.Listen.Port
			}
			if v, _ := plugin.VLESSOf(spec); v.Security == "reality" && !v.TargetSelf() {
				return "reality_external_target", row.ProfileID
			}
		}
		specs = append(specs, inboundSpec{row: row, spec: spec})
	}
	for _, inbound := range specs {
		spec := inbound.spec
		if forwarded443 != 0 && (plugin.Hy2SitePort(spec) == 443 || spec.Listen.Network == "tcp" && spec.Listen.Port == 443) {
			return "port_443_taken", inbound.row.ProfileID
		}
		if spec.Protocol == "hysteria2" && plugin.Hy2SitePort(spec) == 443 {
			if !vless443 {
				return "", ""
			}
			continue
		}
		if spec.Protocol == "vless" && spec.Listen.Port == 443 && bridgeVLESSOwnSite([]tcpSpec{{Profile: inbound.row.ProfileName, Spec: spec, PublicPort: inbound.row.PublicPort}}, inbound.row.ProfileName) {
			continue
		}
		holds := spec.Listen.Network == "tcp" && (spec.Listen.Port == 443 || spec.Listen.HopFrom != 0 && spec.Listen.HopFrom <= 443 && spec.Listen.HopTo >= 443)
		if holds {
			return "port_443_taken", inbound.row.ProfileID
		}
	}
	relays, err := f.st.RelayLinks(ctx, store.RelayFilter{ViaNodeID: n.ID})
	if err != nil {
		return "port_443_taken", ""
	}
	for _, relay := range relays {
		if relay.Network == "tcp" && relay.Port == 443 {
			return "port_443_taken", ""
		}
	}
	return "", ""
}

func fleetUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// todayBytesByNode sums up+down per node since 00:00 UTC.
func (f *Fleet) todayBytesByNode(ctx context.Context, now time.Time) (map[string]uint64, error) {
	rows, err := f.st.FleetHours(ctx, todayStart(now))
	if err != nil {
		return nil, err
	}
	out := map[string]uint64{}
	for _, r := range rows {
		out[r.NodeID] += r.Up + r.Down
	}
	return out, nil
}

// --- RPCs ---

func (s nodeService) ListNodes(ctx context.Context, req *connect.Request[adminv1.ListNodesRequest]) (*connect.Response[adminv1.ListNodesResponse], error) {
	f := s.f
	nodes, err := f.st.Nodes(ctx, req.Msg.IncludeRetired)
	if err != nil {
		return nil, internalErr(f.log.Error, "list nodes", err)
	}
	cards, err := f.nodeMessages(ctx, nodes)
	if err != nil {
		return nil, internalErr(f.log.Error, "list node cards", err)
	}
	order, err := f.st.NodeOrder(ctx)
	if err != nil {
		return nil, internalErr(f.log.Error, "read node order", err)
	}
	return connect.NewResponse(&adminv1.ListNodesResponse{Nodes: cards, ExpectedAgentVersion: f.cfg.ExpectedAgentVersion, SavedNodeOrder: order}), nil
}

func (s nodeService) SetNodeOrder(ctx context.Context, req *connect.Request[adminv1.SetNodeOrderRequest]) (*connect.Response[adminv1.SetNodeOrderResponse], error) {
	f := s.f
	previous, ordered := req.Msg.PreviousNodeIds, req.Msg.NodeIds
	switch err := f.st.SetNodeOrder(ctx, previous, ordered); {
	case errors.Is(err, store.ErrInvalidNodeOrder):
		return nil, invalid("node order must contain distinct, nonempty IDs")
	case errors.Is(err, store.ErrConflict):
		return nil, connect.NewError(connect.CodeAborted, errors.New("node order or fleet membership changed"))
	case err != nil:
		return nil, internalErr(f.log.Error, "set node order", err)
	}
	if !slices.Equal(previous, ordered) {
		f.audit(ctx, "node.order", map[string]string{"node_count": strconv.Itoa(len(ordered))})
	}
	return connect.NewResponse(&adminv1.SetNodeOrderResponse{}), nil
}

func (s nodeService) GetNode(ctx context.Context, req *connect.Request[adminv1.GetNodeRequest]) (*connect.Response[adminv1.GetNodeResponse], error) {
	f := s.f
	now := f.now().UTC()
	n, err := f.st.Node(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "get node", err)
	}
	inbounds, err := f.st.FleetInbounds(ctx, n.ID, false)
	if err != nil {
		return nil, internalErr(f.log.Error, "node inbounds", err)
	}
	var protos []string
	seen := map[string]bool{}
	enabled := map[string]store.EnabledInbound{}
	for _, in := range inbounds {
		if in.Enabled {
			enabled[in.ID] = store.EnabledInbound{Profile: in.ProfileName, Failed: in.State == "failed", Error: in.LastError}
		}
		if shown := protocols.ShownAs(in.Protocol, []byte(in.Settings)); in.Enabled && !seen[shown] {
			seen[shown] = true
			protos = append(protos, shown)
		}
	}
	sort.Strings(protos)
	today, err := f.todayBytesByNode(ctx, now)
	if err != nil {
		return nil, internalErr(f.log.Error, "traffic today", err)
	}
	relayToday, err := f.st.RelayTodayBytesByNode(ctx, todayStart(now))
	if err != nil {
		return nil, internalErr(f.log.Error, "relay traffic today", err)
	}
	facts, err := f.st.NodeFacts(ctx, n.ID)
	if err != nil {
		return nil, internalErr(f.log.Error, "node facts", err)
	}
	resp := &adminv1.GetNodeResponse{
		Notes: n.Notes, DnsResolvers: n.DNSResolvers,
		Timeouts:    &adminv1.NodeTimeouts{LivenessTimeoutS: uint32(n.LivenessTimeoutS), ApplyTimeoutS: uint32(n.ApplyTimeoutS), DialTimeoutS: uint32(n.DialTimeoutS)},
		CreatedUnix: n.CreatedAt.Unix(),
	}
	portChecks, err := f.st.PortChecks(ctx, n.ID)
	if err != nil {
		return nil, internalErr(f.log.Error, "node UDP port checks", err)
	}
	protocolOKAt, err := f.portProtocolOKAt(ctx, n, inbounds)
	if err != nil {
		return nil, internalErr(f.log.Error, "node protocol probe results", err)
	}
	for i := range portChecks {
		portChecks[i].ProtocolOKAt = protocolOKAt[portChecks[i].Port]
	}
	udpFilteredAt, err := f.st.UDPFilteredAt(ctx, n.ID)
	if err != nil {
		return nil, internalErr(f.log.Error, "node UDP source-filter state", err)
	}
	if !udpFilteredAt.IsZero() {
		resp.UdpFilteredUnix = udpFilteredAt.Unix()
	}
	tcpChecks, err := f.st.TCPChecks(ctx, n.ID)
	if err != nil {
		return nil, internalErr(f.log.Error, "node TCP port checks", err)
	}
	var names map[string]string // the senders' names, read once for both kinds of rows
	if len(portChecks)+len(tcpChecks) > 0 {
		if names, err = f.nodeNames(ctx); err != nil {
			return nil, internalErr(f.log.Error, "node port check senders", err)
		}
	}
	resp.PortChecks, _ = portCheckMessages(names, portChecks, "", "")
	resp.TcpChecks = tcpCheckMessages(names, tcpChecks)
	if resp.SilentPorts, err = f.silentPortMessages(ctx, n.ID); err != nil {
		return nil, internalErr(f.log.Error, "node silent ports", err)
	}
	if resp.SharedPorts, resp.SharedPortsUnix, err = f.storedSharedPorts(ctx, n.ID); err != nil {
		return nil, internalErr(f.log.Error, "node shared ports", err)
	}
	live, err := f.liveRowsForNode(ctx, n.ID, true)
	if err != nil {
		return nil, internalErr(f.log.Error, "node live", err)
	}
	view := decodeLiveView(live)
	panelBundle, _ := f.panelDecoyBundle()
	relayEntries, err := f.liveRelayEntries(ctx, []store.NodeRow{n}, map[string]map[string]store.EnabledInbound{n.ID: enabled})
	if err != nil {
		return nil, internalErr(f.log.Error, "node relay entries", err)
	}
	resp.Node = f.nodeMsg(ctx, n, protos, today[n.ID], relayToday[n.ID], enabled, relayEntries[n.ID], now, live, panelBundle, f.healthSummaries(ctx)[n.ID], f.ipv6Doctor(ctx, n.ID), f.shareOf(ctx, n.ID))
	days, err := f.st.NodeResolverDays(ctx, n.ID, now)
	if err != nil {
		return nil, internalErr(f.log.Error, "node resolver counters", err)
	}
	resp.Node.Resolver.Day = resolverDayMsg(days[n.ID], now)
	if n.State == "pending" {
		if exp, err := f.st.PendingEnrollmentExpiry(ctx, n.ID, now); err == nil {
			resp.EnrollmentExpiresUnix = fleetUnix(exp)
		}
	}
	if facts.Hostname != "" || facts.OS != "" || len(facts.Engines) > 0 {
		nf := &adminv1.NodeFacts{Hostname: facts.Hostname, Os: facts.OS, Kernel: facts.Kernel, Arch: facts.Arch, CpuCount: facts.CPUCount,
			RamTotalBytes: facts.RAMTotal, DiskTotalBytes: facts.DiskTotal, Virt: facts.Virt, HasIpv6: facts.HasIPv6, BootUnix: fleetUnix(n.BootAt)}
		awgNow := reportedAwgBackend(inbounds)
		for _, e := range facts.Engines {
			v := e.Version
			if e.Protocol == protocolAWG && awgNow != "" {
				v = awgNow
			}
			nf.Engines = append(nf.Engines, e.Protocol+": "+v)
			read := enginever.Parse(e.Protocol, v)
			nf.EngineVersions = append(nf.EngineVersions, &adminv1.EngineVersion{Protocol: e.Protocol, Version: read.Version, Build: read.Build, Kernel: read.Kernel})
		}
		if auth.HidesNodeAddresses(ctx) {
			nf.Hostname = "" // the server's own name usually resolves to its address
		}
		resp.Facts = nf
	}
	// What the statistics say and the stored state (the last apply's) cannot: an inbound that stopped while it ran, and why
	// HTTP/3 alone is down. An inbound is stopped by statistics newer than its last edit or apply only, as on the profile's page
	// (access.showStopped): until then they tell of the server as it was.
	stopped, h3Down := map[string]string{}, map[string]string{}
	if live.Connected {
		for _, x := range view.Failing {
			if x.Down(now) {
				stopped[x.ID] = x.Detail
			}
		}
		for _, h := range view.Health {
			if why, ok := strings.CutPrefix(h.Detail, "http/3: "); ok && h.RunState == "active" {
				h3Down[h.InboundID] = why
			}
		}
	}
	for _, row := range inbounds {
		if why, ok := stopped[row.ID]; ok && row.Enabled && row.State == "active" && live.SampleAt > row.UpdatedAt.Unix() {
			row.State, row.LastError = "failed", why // as the health alert says (health.derive)
		}
		resp.Inbounds = append(resp.Inbounds, f.inboundMsg(ctx, n, row, h3Down[row.ID]))
	}
	if live.Connected {
		if m := view.Metrics; m != nil {
			resp.Metrics = &adminv1.NodeMetrics{CpuPct: float32(m.CPUPct), SoftirqPct: float32(m.SoftirqPct), Load1: float32(m.Load1), RamUsedBytes: m.RAMUsedBytes,
				RamTotalBytes: m.RAMTotalBytes, DiskUsedBytes: m.DiskUsedBytes, DiskTotalBytes: m.DiskTotalBytes,
				NetRxBps: m.RxBPS, NetTxBps: m.TxBPS, AtUnix: view.MetricsAtUnix}
			if r := m.Res; r != nil {
				pm := resp.Metrics
				pm.StealPct, pm.IowaitPct, pm.SwapUsedBytes, pm.SwapTotalBytes = float32(r.StealPct), float32(r.IOWaitPct), r.SwapUsed, r.SwapTotal
				pm.ConntrackCount, pm.ConntrackMax, pm.TcpSockets, pm.UdpSockets, pm.NicSpeedMbps = r.ConntrackCount, r.ConntrackMax, r.TCPSockets, r.UDPSockets, r.NICSpeedMbps
				pm.Agent = &adminv1.ProcessUsage{CpuPct: float32(r.AgentCPUPct), RssBytes: r.AgentRSS, GoTotalBytes: r.AgentGoTotal, GoHeapBytes: r.AgentGoHeap,
					Goroutines: r.Goroutines, Threads: r.Threads, OpenFds: r.FDs, FdLimit: r.FDLimit}
			}
		}
		resp.OnlineUsers, err = f.onlineUsers(ctx, view)
		if err != nil {
			return nil, internalErr(f.log.Error, "online users", err)
		}
	}
	top, err := f.st.FleetTopUsers(ctx, n.ID, todayStart(now), 10)
	if err != nil {
		return nil, internalErr(f.log.Error, "top users", err)
	}
	for _, t := range top {
		resp.TopToday = append(resp.TopToday, &adminv1.TopUser{UserId: t.UserID, UserName: t.UserName, Bytes: t.Bytes})
	}
	auth.CutMessage(ctx, resp) // the checks' texts, the bind error of a shared port
	return connect.NewResponse(resp), nil
}

func (s nodeService) CheckPorts(ctx context.Context, req *connect.Request[adminv1.CheckPortsRequest]) (*connect.Response[adminv1.CheckPortsResponse], error) {
	f := s.f
	n, err := f.st.Node(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "check node UDP ports", err)
	}
	requested := make([]uint16, 0, len(req.Msg.Ports))
	for _, port := range req.Msg.Ports {
		if port == 0 || port > 65535 {
			out := portCheckOutcome{errorCode: "failed"}
			f.auditPortCheck(ctx, n, nil, out, "")
			return connect.NewResponse(&adminv1.CheckPortsResponse{ErrorCode: out.errorCode}), nil
		}
		requested = append(requested, uint16(port))
	}
	out := f.checkPorts(ctx, n.ID, requested, "", true)
	protocolOKAt, err := f.portProtocolOKAt(ctx, n, nil)
	if err != nil {
		return nil, internalErr(f.log.Error, "node protocol probe results", err)
	}
	for i := range out.checks {
		out.checks[i].ProtocolOKAt = protocolOKAt[out.checks[i].Port]
	}
	udpFilteredAt, err := f.st.UDPFilteredAt(ctx, n.ID)
	if err != nil {
		return nil, internalErr(f.log.Error, "node UDP source-filter state", err)
	}
	filteredUnix := int64(0)
	if !udpFilteredAt.IsZero() {
		filteredUnix = udpFilteredAt.Unix()
	}
	var names map[string]string
	if len(out.checks)+len(out.tcp) > 0 || out.sender != "" {
		var err error
		if names, err = f.nodeNames(ctx); err != nil {
			return nil, internalErr(f.log.Error, "check node port senders", err)
		}
	}
	rows, senderName := portCheckMessages(names, out.checks, out.sender, out.errorCode)
	return connect.NewResponse(&adminv1.CheckPortsResponse{Ports: rows, Sender: senderName, ErrorCode: out.errorCode,
		Tcp: tcpCheckMessages(names, out.tcp), UdpFilteredUnix: filteredUnix}), nil
}

func (f *Fleet) onlineUsers(ctx context.Context, view liveJSONView) ([]*adminv1.OnlineUser, error) {
	online := append([]liveJSONOnline(nil), view.Online...)
	down := view.UserDownBPS
	var uids, dids []string
	for _, o := range online {
		uids, dids = append(uids, o.UserID), append(dids, o.DeviceID)
	}
	names, err := f.st.FleetUserNames(ctx, uids)
	if err != nil {
		return nil, err
	}
	models, err := f.st.FleetDeviceModels(ctx, dids)
	if err != nil {
		return nil, err
	}
	sort.Slice(online, func(i, j int) bool { return online[i].SinceUnix < online[j].SinceUnix })
	out := make([]*adminv1.OnlineUser, 0, len(online))
	for _, o := range online {
		out = append(out, &adminv1.OnlineUser{UserId: o.UserID, UserName: names[o.UserID], Protocol: o.Protocol,
			DeviceModel: models[o.DeviceID], ConnectedAtUnix: o.SinceUnix, DownBps: down[o.UserID]})
	}
	return out, nil
}

func inboundStateMsg(s string) adminv1.InboundState {
	switch s {
	case "active":
		return adminv1.InboundState_INBOUND_STATE_ACTIVE
	case "failed":
		return adminv1.InboundState_INBOUND_STATE_FAILED
	case "disabled":
		return adminv1.InboundState_INBOUND_STATE_DISABLED
	}
	return adminv1.InboundState_INBOUND_STATE_PENDING
}

// inboundMsg builds the admin Inbound; port and TLS name come from the plugin's own spec when it builds.
func (f *Fleet) inboundMsg(ctx context.Context, n store.NodeRow, row store.FleetInboundRow, http3Error string) *adminv1.Inbound {
	out := &adminv1.Inbound{
		Id: row.ID, ProfileId: row.ProfileID, ProfileName: row.ProfileName, Protocol: row.Protocol, NodeId: n.ID, NodeName: n.Name,
		Port: uint32(row.PortOverride), PortOverride: uint32(row.PortOverride), TlsServerName: row.TLSNameOverride, State: inboundStateMsg(row.State), LastError: row.LastError,
		CertPinSha256: row.CertPin, CertNotAfterUnix: fleetUnix(row.CertNotAfter), Awg: awgStatusMsg(row),
		DirectInSubscriptions: row.DirectInSubscriptions, Enabled: row.Enabled, RealityTargetOverride: row.RealityTargetOverride,
		AwgVersion: protocols.AWGVersion(row.Protocol, []byte(row.Settings)), Http3Error: store.CleanClip(http3Error, 256),
	}
	if !row.Enabled {
		out.State = adminv1.InboundState_INBOUND_STATE_DISABLED
	}
	out.PublicPort = uint32(row.PublicPort)
	if spec, err := f.buildSpec(n, row); err == nil {
		out.Port, out.TlsServerName, out.Egress = uint32(spec.Listen.Port), spec.TLS.ServerName, spec.Egress
		out.Cdn = plugin.ServerCDN(spec)

		out.RealityTarget = plugin.RealityTargetShown(spec)
	}
	if auth.HidesInboundAddresses(ctx) {
		auth.HideInbound(ctx, out, n.Address)
	}
	return out
}

// randomToken is a new enrollment token; its prefix tells a new agent to prove it instead of sending it.
func randomToken() string {
	var b [32]byte
	rand.Read(b[:]) // never fails on supported platforms
	return agentlink.EnrollTokenPrefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

// SetReturnEnrollment marks the transition back from a subscription host. A node with no explicit direct
// endpoint can enrol on the new HTTPS link without assuming it routes the panel's mTLS SNI.
func (f *Fleet) SetReturnEnrollment(on bool) { f.returnEnrollment.Store(on) }

var (
	errNoEnrollmentLink = errors.New("link address is not configured")
	errNoEnrollmentAddr = errors.New("panel address is not configured")
)

// EnrollmentEndpoint selects the same endpoint for manual and SSH installs. Exactly one address is returned
// on success: direct mTLS (using the configured agent SNI) or the signed agent link.
func (f *Fleet) EnrollmentEndpoint() (panelAddr, linkURL string, err error) {
	if f.cfg.Remote != nil || f.LinkEnrollment() {
		if link := f.linkURL(); link != "" {
			return "", link, nil
		}
		return "", "", errNoEnrollmentLink
	}
	if f.cfg.PanelAddr != "" {
		return f.cfg.PanelAddr, "", nil
	}
	u, err := url.Parse(f.publicURL())
	if err != nil || u.Hostname() == "" {
		return "", "", errNoEnrollmentAddr
	}
	if f.returnEnrollment.Load() && u.Scheme == "https" {
		if link := f.linkURL(); link != "" {
			return "", link, nil
		}
	}
	port := u.Port()
	if port == "" {
		port = "443" // the agent endpoint is TLS
	}
	return net.JoinHostPort(u.Hostname(), port), "", nil
}

func (s nodeService) CreateEnrollment(ctx context.Context, req *connect.Request[adminv1.CreateEnrollmentRequest]) (*connect.Response[adminv1.CreateEnrollmentResponse], error) {
	f := s.f
	m := req.Msg
	panelAddr, linkURL, err := f.EnrollmentEndpoint()
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	ttl := time.Duration(m.TtlSeconds) * time.Second
	switch {
	case m.TtlSeconds == 0:
		ttl = time.Hour
	case m.TtlSeconds > 86400:
		return nil, invalid("ttl_seconds must be at most 86400")
	}
	now := f.now().UTC()
	panelBundle, _ := f.panelDecoyBundle()
	var newNode *store.NodeRow
	share, err := nodeshare.Choice(m.Sharing)
	switch {
	case err != nil:
		return nil, err
	case m.NodeId != "" && share.Mode != "":
		return nil, invalid("sharing is for a new node; set it on an existing one with SetNodeSharing")
	}
	if err := f.checkShareGroups(ctx, share); err != nil {
		return nil, err
	}
	if m.NodeId == "" {
		name := strings.ToLower(m.Name)
		cc := strings.ToUpper(m.CountryCode)
		switch {
		case !nodeNameRe.MatchString(name):
			return nil, invalid("name must match [a-z0-9-]{2,24}")
		case !validAddress(m.Address):
			return nil, invalid("address must be a host name or an IP")
		case cc != "" && (len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z'):
			return nil, invalid("country_code must be two letters")
		case !validText(m.Location, maxNodeText) || !validText(m.Provider, maxNodeText):
			return nil, invalid("location and provider must be plain text up to 100 characters")
		}
		if err := f.gateDomainRefusal(ctx, m.Address); err != nil {
			return nil, err
		}
		newNode = &store.NodeRow{ID: store.NewID("nod_"), Name: name, Address: m.Address, CountryCode: cc, Location: m.Location, Provider: m.Provider, Share: share}
		if panelBundle != nil {
			newNode.DecoyMode = decoy.ModePanel
		}
	}
	token := randomToken()
	n, err := f.st.CreateEnrollment(ctx, newNode, m.NodeId, hashToken(token), f.cfg.Actor(ctx), now, now.Add(ttl))
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, errNameTaken
	case errors.Is(err, store.ErrNotFound):
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	case errors.Is(err, store.ErrNodeRetired):
		return nil, errNodeRetired
	case err != nil:
		return nil, internalErr(f.log.Error, "create enrollment", err)
	}
	audit := map[string]string{"node_id": n.ID, "name": n.Name} // never the token
	if newNode != nil {
		f.auditShare(ctx, audit, n.ID, share)
	}
	f.audit(ctx, "node.create_enrollment", audit)
	var install string
	if linkURL != "" {
		install = linkInstallCommand(linkURL, f.ca.fingerprint, token)
	} else {
		install = installCommand(panelAddr, f.cfg.AgentSNI, f.ca.fingerprint, token)
	}
	return connect.NewResponse(&adminv1.CreateEnrollmentResponse{
		Node:           f.nodeMsg(ctx, n, nil, 0, 0, nil, false, now, store.NodeLiveRow{NodeID: n.ID}, panelBundle, store.NodeHealthSummary{}, store.IPv6Doctor{}, f.shareOf(ctx, n.ID)), // pending: no checks yet
		InstallCommand: install,
		CaFingerprint:  "sha256:" + f.ca.fingerprint,
		ExpiresUnix:    now.Add(ttl).Unix(),
		CopyCommand:    f.copyCommand(n.Address),
	}), nil
}

func nodeDecoyError(f *Fleet, action string, err error) error {
	if coded := decoyLibraryError(err); coded != nil {
		return coded
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	case errors.Is(err, store.ErrNodeRetired):
		return errNodeRetired
	case errors.Is(err, store.ErrNodeDecoyBundleMissing):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("own decoy bundle is not uploaded"))
	case errors.Is(err, store.ErrConflict):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("node changed; retry the request"))
	default:
		return internalErr(f.log.Error, action, err)
	}
}

func (s nodeService) SetNodeDecoyMode(ctx context.Context, req *connect.Request[adminv1.SetNodeDecoyModeRequest]) (*connect.Response[adminv1.SetNodeDecoyModeResponse], error) {
	f, m := s.f, req.Msg
	if m.Mode != decoy.ModeBuiltin && m.Mode != decoy.ModePanel && m.Mode != decoy.ModeOwn {
		return nil, invalid("mode must be builtin, panel or own")
	}
	if m.Mode == decoy.ModePanel {
		if _, err := f.panelDecoyBundle(); err != nil {
			return nil, panelUnavailable(err)
		}
	}
	old, err := f.st.Node(ctx, m.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "read node decoy mode", err)
	}
	n, err := f.applyDecoyMode(ctx, m.NodeId, m.Mode, m.BundleArchive)
	if err != nil {
		return nil, nodeDecoyError(f, "set node decoy mode", err)
	}
	if n.DecoyMode != old.DecoyMode || n.DecoyBundleHash != old.DecoyBundleHash {
		action := "node.decoy_mode"
		params := map[string]string{"node_id": n.ID, "mode": n.DecoyMode}
		if len(m.BundleArchive) > 0 {
			action = "node.decoy_upload"
			params["bundle_sha256"] = n.DecoyBundleHash
		}
		f.audit(ctx, action, params)
		f.scheduleDecoySync(n.ID)
	}
	out, err := f.nodeMessage(ctx, n)
	if err != nil {
		return nil, internalErr(f.log.Error, "read node decoy state", err)
	}
	return connect.NewResponse(&adminv1.SetNodeDecoyModeResponse{Node: out}), nil
}

func (s nodeService) UploadNodeDecoy(ctx context.Context, req *connect.Request[adminv1.UploadNodeDecoyRequest]) (*connect.Response[adminv1.UploadNodeDecoyResponse], error) {
	f, m := s.f, req.Msg
	if err := edition.Check(f.cfg.Remote != nil, edition.DecoyOwn); err != nil {
		return nil, err
	}
	bundle, err := decoy.ParseArchive(m.BundleArchive)
	if err != nil {
		return nil, invalid(decoy.ClientMessage(err))
	}
	old, err := f.st.Node(ctx, m.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "read node decoy bundle", err)
	}
	n, err := f.ownSiteFromUpload(ctx, m.NodeId, bundle)
	if err != nil {
		return nil, nodeDecoyError(f, "upload node decoy bundle", err)
	}
	if n.DecoyMode != old.DecoyMode || n.DecoyBundleHash != old.DecoyBundleHash {
		f.audit(ctx, "node.decoy_upload", map[string]string{"node_id": n.ID, "mode": n.DecoyMode, "bundle_sha256": n.DecoyBundleHash})
		f.scheduleDecoySync(n.ID)
	}
	out, err := f.nodeMessage(ctx, n)
	if err != nil {
		return nil, internalErr(f.log.Error, "read node decoy state", err)
	}
	return connect.NewResponse(&adminv1.UploadNodeDecoyResponse{Node: out}), nil
}

func (s nodeService) SetNodesDecoyMode(ctx context.Context, req *connect.Request[adminv1.SetNodesDecoyModeRequest]) (*connect.Response[adminv1.SetNodesDecoyModeResponse], error) {
	f, m := s.f, req.Msg
	if m.Mode != decoy.ModeBuiltin && m.Mode != decoy.ModePanel && m.Mode != decoy.ModeOwn {
		return nil, invalid("mode must be builtin, panel or own")
	}
	if m.Mode == decoy.ModePanel {
		if _, err := f.panelDecoyBundle(); err != nil {
			return nil, panelUnavailable(err)
		}
	}
	if m.Mode == decoy.ModeOwn {
		if err := edition.Check(f.cfg.Remote != nil, edition.DecoyOwn); err != nil {
			return nil, err
		}
	}
	old := make(map[string]store.NodeRow, len(m.NodeIds))
	for _, id := range m.NodeIds {
		n, err := f.st.Node(ctx, id)
		if err != nil {
			return nil, nodeDecoyError(f, "read node decoy mode", err)
		}
		old[id] = n
	}
	nodes, err := f.st.SetNodesDecoyMode(ctx, m.NodeIds, m.Mode)
	if err != nil {
		return nil, nodeDecoyError(f, "set nodes decoy mode", err)
	}
	for _, n := range nodes {
		if n.DecoyMode != old[n.ID].DecoyMode {
			f.audit(ctx, "node.decoy_mode", map[string]string{"node_id": n.ID, "mode": n.DecoyMode})
			f.scheduleDecoySync(n.ID)
		}
	}
	out, err := f.nodeMessages(ctx, nodes)
	if err != nil {
		return nil, internalErr(f.log.Error, "read nodes decoy state", err)
	}
	return connect.NewResponse(&adminv1.SetNodesDecoyModeResponse{Nodes: out}), nil
}

// nodeBinaryPath is where the admin puts the agent binary on the server: the install command runs it from there, and
// `install` copies it to /usr/local/bin itself, so nothing depends on PATH or on the file being executable after scp.
const nodeBinaryPath = "/root/mistgate-node"

// installCommand is the one line to paste on the server as root.
func installCommand(panelAddr, sni, caFingerprint, token string) string {
	return fmt.Sprintf("chmod +x %[1]s && %[1]s enroll --panel %[2]s --sni %[3]s --ca-sha256 %[4]s --token %[5]s && %[1]s install",
		nodeBinaryPath, panelAddr, sni, caFingerprint, token)
}

// linkInstallCommand is installCommand for a link-only agent: it enrols over the panel's public address.
func linkInstallCommand(linkURL, caFingerprint, token string) string {
	return fmt.Sprintf("chmod +x %[1]s && %[1]s enroll --link-url %[2]s --ca-sha256 %[3]s --token %[4]s && %[1]s install",
		nodeBinaryPath, linkURL, caFingerprint, token)
}

// copyCommand puts the linux/amd64 agent of the trusted update bundle on the server, run on the panel's own server;
// "" when the panel has no trusted bundle (the admin brings the binary of the panel's release himself).
func (f *Fleet) copyCommand(address string) string {
	u := f.updates()
	if u == nil {
		return ""
	}
	bin := u.NodeBinary("linux", "amd64")
	if bin == "" {
		return ""
	}
	host := address
	if strings.Contains(host, ":") { // an IPv6 address: scp wants it in brackets
		host = "[" + host + "]"
	}
	return fmt.Sprintf("scp %s root@%s:%s", bin, host, nodeBinaryPath)
}

func (s nodeService) UpdateNode(ctx context.Context, req *connect.Request[adminv1.UpdateNodeRequest]) (*connect.Response[adminv1.UpdateNodeResponse], error) {
	f := s.f
	m := req.Msg
	p := store.NodePatch{Address: m.Address, CountryCode: m.CountryCode, Location: m.Location, Provider: m.Provider, Notes: m.Notes}
	if m.Name != nil {
		name := strings.ToLower(*m.Name)
		if !nodeNameRe.MatchString(name) {
			return nil, invalid("name must match [a-z0-9-]{2,24}")
		}
		p.Name = &name
	}
	if m.Address != nil && !validAddress(*m.Address) {
		return nil, invalid("address must be a host name or an IP")
	}
	if m.CountryCode != nil {
		cc := strings.ToUpper(*m.CountryCode)
		if cc != "" && (len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z') {
			return nil, invalid("country_code must be two letters")
		}
		p.CountryCode = &cc
	}
	for _, v := range []*string{m.Location, m.Provider} {
		if v != nil && !validText(*v, maxNodeText) {
			return nil, invalid("location and provider must be plain text up to 100 characters")
		}
	}
	if m.Notes != nil && !validNotes(*m.Notes) {
		return nil, invalid("notes must be plain text up to 500 characters")
	}
	if m.PublicLabel != nil {
		label := strings.TrimSpace(*m.PublicLabel)
		if !validPublicLabel(label) {
			return nil, invalid("public label must be plain text up to 40 characters")
		}
		p.PublicLabel = &label
	}
	if m.DnsResolvers != nil {
		vals := m.DnsResolvers.Values
		if len(vals) > 8 {
			return nil, invalid("at most 8 resolvers")
		}
		for _, r := range vals {
			if !validResolver(r) {
				return nil, invalid("a resolver must be an IP or ip:port")
			}
		}
		if vals == nil {
			vals = []string{}
		}
		p.DNSResolvers = &vals
	}
	if t := m.Timeouts; t != nil {
		or := func(v uint32, def int) int {
			if v == 0 {
				return def
			}
			return int(v)
		}
		l, a, d := or(t.LivenessTimeoutS, 90), or(t.ApplyTimeoutS, 120), or(t.DialTimeoutS, 15)
		if l < 15 || l > 3600 || a < 10 || a > 3600 || d < 5 || d > 120 {
			return nil, invalid("timeouts out of range (liveness 15-3600, apply 10-3600, dial 5-120 s)")
		}
		p.LivenessTimeoutS, p.ApplyTimeoutS, p.DialTimeoutS = &l, &a, &d
	}
	if m.AwgBackend != nil { // a node with awg inbounds needs an agent that follows the setting
		cur, err := f.st.Node(ctx, m.NodeId)
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
		}
		if err != nil {
			return nil, internalErr(f.log.Error, "update node", err)
		}
		if err := f.checkAwgBackend(ctx, cur, *m.AwgBackend); err != nil {
			return nil, err
		}
		p.AwgBackend = m.AwgBackend
	}
	if m.TorrentBlockerEnabled != nil {
		if *m.TorrentBlockerEnabled {
			cur, err := f.st.Node(ctx, m.NodeId)
			if errors.Is(err, store.ErrNotFound) {
				return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
			}
			if err != nil {
				return nil, internalErr(f.log.Error, "update node", err)
			}
			if !store.CapabilityPresent(cur.AgentCaps, agentcap.TorrentGuard) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
			}
		}
		p.TorrentBlockerEnabled = m.TorrentBlockerEnabled
	}
	if m.ClientIpv6 != nil {
		// Where people appear to come from is the owner's call (UpdateNode itself is open to helpers).
		if a, ok := auth.AdminFrom(ctx); !ok || a.Role != store.RoleOwner {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the owner can change IPv6 for clients"))
		}
		if !*m.ClientIpv6 { // an agent that does not know the setting would keep letting IPv6 out; turning it back on is always fine
			cur, err := f.st.Node(ctx, m.NodeId)
			if errors.Is(err, store.ErrNotFound) {
				return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
			}
			if err != nil {
				return nil, internalErr(f.log.Error, "update node", err)
			}
			if !store.CapabilityPresent(cur.AgentCaps, agentcap.ClientIPv6) {
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
			}
		}
		p.ClientIPv6 = m.ClientIpv6
	}
	resolverWas := false
	// The resolver decides where the node's DNS questions go: the owner's call. Moving a node that has it on into Russia
	// needs the same confirmation as switching it on there.
	if toRussia := p.CountryCode != nil && *p.CountryCode == "RU"; m.NodeResolverEnabled != nil || toRussia {
		a, ok := auth.AdminFrom(ctx)
		owner := ok && a.Role == store.RoleOwner
		if m.NodeResolverEnabled != nil && !owner {
			return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the owner can switch the node resolver"))
		}
		cur, err := f.st.Node(ctx, m.NodeId)
		if errors.Is(err, store.ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
		}
		if err != nil {
			return nil, internalErr(f.log.Error, "update node", err)
		}
		resolverWas = cur.NodeResolver
		on, news := cur.NodeResolver, toRussia && cur.CountryCode != "RU"
		if m.NodeResolverEnabled != nil {
			on, news = *m.NodeResolverEnabled, true
			if on && !store.CapabilityPresent(cur.AgentCaps, agentcap.NodeResolverStandby) { // switching it off is always fine
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
			}
		}
		country := cur.CountryCode
		if p.CountryCode != nil { // the country this same request sets
			country = *p.CountryCode
		}
		// Providers there forge "no such name": an agent before node-resolver/3 takes that for the answer.
		if m.NodeResolverEnabled != nil && on && country == "RU" && !store.CapabilityPresent(cur.AgentCaps, agentcap.NodeResolverOpinion) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
		}
		if on && news && country == "RU" && !(owner && m.NodeResolverCountryConfirmed) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("node_resolver_country_unconfirmed"))
		}
		p.NodeResolver = m.NodeResolverEnabled
	}
	if m.BandwidthMbps != nil {
		if *m.BandwidthMbps > 1_000_000 {
			return nil, invalid("bandwidth_mbps must be between 0 and 1000000")
		}
		bandwidth := int(*m.BandwidthMbps)
		p.BandwidthMbps = &bandwidth
	}
	oldAddress := ""
	if m.Address != nil {
		cur, err := f.st.Node(ctx, m.NodeId)
		switch {
		case errors.Is(err, store.ErrNotFound): // answered by the update
		case err != nil:
			return nil, internalErr(f.log.Error, "update node", err)
		default:
			oldAddress = cur.Address
			// The address is where every subscription sends people and what the health checks of the panel dial: moving
			// it is the owner's call. Sending the same address back (a form that saves all its fields) stays open.
			if *m.Address != cur.Address {
				if a, ok := auth.AdminFrom(ctx); !ok || a.Role != store.RoleOwner {
					return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the owner can change the address of a node"))
				}
				// The node's servers answer to its address on TCP 443: under the mirror's name they would stop the mirror.
				if strings.EqualFold(strings.TrimSuffix(*m.Address, "."), cur.SubMirrorName) {
					return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("sub_mirror_name_taken"))
				}
				if err := f.gateDomainRefusal(ctx, *m.Address); err != nil {
					return nil, err
				}
				if f.cfg.AddressRefusal != nil {
					if err := f.cfg.AddressRefusal(ctx, cur, *m.Address); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	if p.DNSResolvers != nil {
		// The resolvers name the servers the agent's engines ask for every destination of its users: the owner's call,
		// like the address. Sending the same list back (a form that saves all its fields) stays open.
		cur, err := f.st.Node(ctx, m.NodeId)
		switch {
		case errors.Is(err, store.ErrNotFound): // answered by the update
		case err != nil:
			return nil, internalErr(f.log.Error, "update node", err)
		case !slices.Equal(*p.DNSResolvers, cur.DNSResolvers):
			if a, ok := auth.AdminFrom(ctx); !ok || a.Role != store.RoleOwner {
				return nil, connect.NewError(connect.CodePermissionDenied, errors.New("only the owner can change the DNS resolvers of a node"))
			}
		}
	}
	n, err := f.st.UpdateNode(ctx, m.NodeId, p)
	switch {
	case errors.Is(err, store.ErrConflict):
		return nil, errNameTaken
	case errors.Is(err, store.ErrNotFound):
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	case err != nil:
		return nil, internalErr(f.log.Error, "update node", err)
	}
	if m.Address != nil && n.Address != oldAddress {
		if err := f.staleKeysOn(ctx, n.ID); err != nil {
			return nil, internalErr(f.log.Error, "mark devices stale", err)
		}
	}
	f.audit(ctx, "node.update", nodeUpdateAudit(n, m, resolverWas))
	f.StateChanged() // address, DNS, timeouts and node settings feed the desired state
	return connect.NewResponse(&adminv1.UpdateNodeResponse{Node: f.nodeCardAfterWrite(ctx, n)}), nil
}

// nodeUpdateAudit is the audit record of an UpdateNode: the names of the fields the request carried and, for the
// short non-secret settings, their new values (addresses, resolvers and free text stay out). The node resolver switch
// also records what it was.
func nodeUpdateAudit(n store.NodeRow, m *adminv1.UpdateNodeRequest, resolverWas bool) map[string]string {
	onOff := func(v bool) string { return map[bool]string{true: "on", false: "off"}[v] }
	var fields []string
	add := func(present bool, name string) bool {
		if present {
			fields = append(fields, name)
		}
		return present
	}
	audit := map[string]string{"node_id": n.ID}
	add(m.Name != nil, "name")
	add(m.Address != nil, "address")
	add(m.CountryCode != nil, "country_code")
	add(m.Location != nil, "location")
	add(m.Provider != nil, "provider")
	add(m.Notes != nil, "notes")
	add(m.PublicLabel != nil, "public_label")
	add(m.DnsResolvers != nil, "dns_resolvers")
	if add(m.Timeouts != nil, "timeouts") {
		audit["timeouts_s"] = fmt.Sprintf("%d/%d/%d", n.LivenessTimeoutS, n.ApplyTimeoutS, n.DialTimeoutS)
	}
	if add(m.AwgBackend != nil, "awg_backend") {
		audit["awg_backend"] = n.AwgBackend
	}
	if add(m.TorrentBlockerEnabled != nil, "torrent_blocker_enabled") {
		audit["torrent_blocker"] = onOff(n.TorrentBlockerEnabled)
	}
	if add(m.BandwidthMbps != nil, "bandwidth_mbps") {
		audit["bandwidth_mbps"] = strconv.Itoa(n.BandwidthMbps)
	}
	if add(m.ClientIpv6 != nil, "client_ipv6") {
		audit["client_ipv6"] = onOff(n.ClientIPv6)
	}
	if add(m.NodeResolverEnabled != nil, "node_resolver") {
		audit["node_resolver"], audit["node_resolver_was"] = onOff(n.NodeResolver), onOff(resolverWas)
	}
	audit["fields"] = strings.Join(fields, ",")
	return audit
}

// staleKeysOn marks the issued configs of every per-device (AmneziaWG) profile on the node stale: each one holds the
// node's address as its endpoint. A port change of an inbound does the same (access.Service.UpdateInbound).
func (f *Fleet) staleKeysOn(ctx context.Context, nodeID string) error {
	ins, err := f.st.FleetInbounds(ctx, nodeID, false)
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, in := range ins {
		if p, ok := f.reg.Get(in.Protocol); ok && protocols.IsPerDevice(p) && !done[in.ProfileID] {
			done[in.ProfileID] = true
			if err := f.st.Access().BumpProfileEpoch(ctx, in.ProfileID, f.now()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s nodeService) RestartInbounds(ctx context.Context, req *connect.Request[adminv1.RestartInboundsRequest]) (*connect.Response[adminv1.RestartInboundsResponse], error) {
	f := s.f
	n, err := f.st.Node(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "restart inbounds", err)
	}
	if id := req.Msg.InboundId; id != "" {
		rows, err := f.st.FleetInbounds(ctx, n.ID, false)
		if err != nil {
			return nil, internalErr(f.log.Error, "restart inbounds", err)
		}
		found := false
		for _, r := range rows {
			found = found || r.ID == id
		}
		if !found {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("inbound not found on this node"))
		}
	}
	res, err := f.command(ctx, n.ID, time.Duration(n.ApplyTimeoutS)*f.unit, func(reqID string) *agentv1.ConnectResponse {
		return &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_RestartInbound{
			RestartInbound: &agentv1.RestartInbound{RequestId: reqID, InboundId: req.Msg.InboundId}}}
	})
	if err != nil {
		return nil, err
	}
	if !res.Ok {
		f.log.Warn("agent failed to restart inbounds", "node", n.ID, "error", res.Error)
		return nil, connect.NewError(connect.CodeInternal, errors.New("the agent could not restart: "+clip(res.Error, 200)))
	}
	f.audit(ctx, "node.restart_inbounds", map[string]string{"node_id": n.ID, "inbound_id": req.Msg.InboundId})
	// the node's own engine_restarted rows say that it happened; this one says who asked
	row := store.EventRow{Time: f.now(), Severity: 1, Code: "profiles_restarted", Source: "admin", NodeID: n.ID, InboundID: req.Msg.InboundId,
		Params: map[string]string{"actor": auth.ActorLabel(ctx), "count": fmt.Sprint(res.Affected)}}
	if err := f.st.InsertEvent(ctx, row); err != nil {
		f.log.Warn("restart event", "node", n.ID, "err", err)
	}
	return connect.NewResponse(&adminv1.RestartInboundsResponse{Restarted: res.Affected}), nil
}

func (s nodeService) RetireNode(ctx context.Context, req *connect.Request[adminv1.RetireNodeRequest]) (*connect.Response[adminv1.RetireNodeResponse], error) {
	f := s.f
	n, err := f.st.Node(ctx, req.Msg.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return nil, internalErr(f.log.Error, "retire node", err)
	}
	if req.Msg.ConfirmName != n.Name {
		return nil, invalid("confirm_name does not match the node name")
	}
	live, err := f.liveRowsForNode(ctx, n.ID, false)
	if err != nil {
		return nil, internalErr(f.log.Error, "read node live projection", err)
	}
	relays, err := f.st.RelayLinks(ctx, store.RelayFilter{NodeID: n.ID}) // RetireNode deletes them, as the entry and as the exit
	if err != nil {
		return nil, internalErr(f.log.Error, "list relays of node", err)
	}
	switch err := f.st.RetireNode(ctx, n.ID, f.now().UTC()); {
	case errors.Is(err, store.ErrSubHostInUse):
		return nil, errSubHostInUse
	case errors.Is(err, store.ErrNodeRetired):
		return nil, errNodeRetired
	case err != nil:
		return nil, internalErr(f.log.Error, "retire node", err)
	}
	notified := f.notifyRetire(ctx, n.ID, live)
	f.forgetStatsBudget(n.ID)
	f.event(ctx, 1, "node_retired", n.ID, map[string]string{"actor": f.cfg.Actor(ctx)})
	f.audit(ctx, "node.retire", map[string]string{"node_id": n.ID, "name": n.Name})
	for _, l := range relays {
		f.audit(ctx, "relay.delete", map[string]string{"relay": l.ID, "via": l.ViaNodeName, "exit": l.ExitNodeName, "reason": "node_retired"})
	}
	if len(relays) > 0 {
		f.StateChanged() // the other end of each loses the forward or the target
	}
	return connect.NewResponse(&adminv1.RetireNodeResponse{AgentNotified: notified}), nil
}

// notifyRetire sends Retire; the core closes the session five seconds later. On the edge the core answers nil both when
// it queued the frame and when it refused it, so AgentNotified there means "the link took the request".
func (f *Fleet) notifyRetire(ctx context.Context, nodeID string, live store.NodeLiveRow) bool {
	requestAt := f.now()
	requestID := store.NewID("req_")
	frame := &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_Retire{
		Retire: &agentv1.Retire{RequestId: requestID}}}
	if f.cfg.Remote != nil {
		if !live.Connected {
			return false
		}
		_, err := f.cfg.Remote.Ask(ctx, nodeID, requestID, frame, requestAt.Add(5*time.Second))
		return err == nil
	}
	sess := f.session(nodeID) // a live stream is told even when the projection already says offline
	if sess == nil {
		return false
	}
	tr, err := sess.stepCore(ctx, SessionEvent{Kind: EventAdminCommand, At: requestAt, Request: &AdminRequest{
		RequestID: requestID, Deadline: requestAt.Add(5 * time.Second), Frame: frame,
	}})
	if err == nil && tr.Close == nil && slices.ContainsFunc(tr.Frames, func(m *agentv1.ConnectResponse) bool { return m.GetRetire() != nil }) {
		return true
	}
	sess.cancel(connect.NewError(connect.CodeCanceled, errors.New("node retired"))) // not told: the stream still goes
	return false
}

func (s nodeService) StreamLogs(ctx context.Context, req *connect.Request[adminv1.StreamLogsRequest], stream *connect.ServerStream[adminv1.StreamLogsResponse]) error {
	f := s.f
	if f.cfg.Remote != nil {
		return edition.Refuse(edition.AgentLogs)
	}
	m := req.Msg
	n, err := f.st.Node(ctx, m.NodeId)
	if errors.Is(err, store.ErrNotFound) {
		return connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return internalErr(f.log.Error, "stream logs", err)
	}
	sess := f.session(n.ID)
	if sess == nil {
		return errNodeOffline
	}
	tail := m.TailLines
	if tail == 0 {
		tail = 200
	}
	tail = min(tail, 1000)
	const followMax = 600
	wait := time.Duration(n.ApplyTimeoutS) * f.unit
	if m.Follow {
		wait = (followMax + 15) * time.Second
	}

	reqID := store.NewID("req_")
	sub := &logSub{ch: make(chan *agentv1.LogChunk, 64)}
	sess.waitMu.Lock()
	sess.logs[reqID] = sub
	sess.waitMu.Unlock()
	defer func() {
		sess.waitMu.Lock()
		delete(sess.logs, reqID)
		sess.waitMu.Unlock()
	}()
	requestAt := f.now()
	tr, err := sess.stepCore(ctx, SessionEvent{Kind: EventLogStart, At: requestAt, Request: &AdminRequest{
		RequestID: reqID, Deadline: requestAt.Add(wait),
		Frame: &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_LogRequest{LogRequest: &agentv1.LogRequest{
			RequestId: reqID, Sources: m.Sources, TailLines: tail, Follow: m.Follow, FollowMaxSeconds: followMax,
			MinLevel: agentv1.Severity(m.MinLevel)}}},
	}})
	if err != nil {
		return errLinkLost
	}
	if tr.Close != nil {
		return sessionCloseError(tr.Close)
	}
	cancelReq := func() {
		select {
		case <-sess.done:
		default:
			_, _ = sess.stepCore(ctx, SessionEvent{Kind: EventLogCancel, At: f.now(), Request: &AdminRequest{RequestID: reqID}})
		}
	}
	end := func(msg string) error {
		return stream.Send(&adminv1.StreamLogsResponse{Eof: true, Dropped: sub.dropped.Swap(0), Error: msg})
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case c := <-sub.ch:
			resp := &adminv1.StreamLogsResponse{Eof: c.Eof, Dropped: c.Dropped + sub.dropped.Swap(0), Error: c.Error}
			for _, l := range c.Lines {
				resp.Lines = append(resp.Lines, &adminv1.LogLine{TimeUnixMs: l.TimeUnixMs, Level: adminv1.LogLevel(l.Level), Source: l.Source, Message: l.Message})
			}
			if err := stream.Send(resp); err != nil {
				cancelReq()
				return err
			}
			if c.Eof {
				return nil
			}
		case <-sess.done:
			return end("the node link dropped")
		case <-ctx.Done():
			cancelReq()
			return nil
		case <-t.C:
			cancelReq()
			return end("the node did not answer in time")
		}
	}
}
