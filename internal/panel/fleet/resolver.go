package fleet

import (
	"context"
	"errors"
	"math"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/enginever"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The node resolver on the panel's side (agents with "node-resolver/2"): the intake of StatsBatch.resolver and
// resolver_counters, and what the screens are told. The counters are written by the batch that commits the stats; what
// they and the report mean is decided in dns.NodeResolver.

// resolverRateFresh: the agent sends its counters once a minute; an older rate is not the rate "now".
const resolverRateFresh = 2 * time.Minute

// resolverStats keeps the node's latest report, written like the other health reports (l3HealthMemo.due). A batch
// without one says the node serves the resolver's addresses no longer, and the report is dropped. In the memo an empty
// hash with a time means "dropped in this session", so that such a node costs one write a session, not one a batch.
// A change of mode or of address_given is written at once, like the first report: ready follows them. A batch the agent queued longer ago than a report stays
// current is not looked at: it must not pass as the node's state now. A failed write is logged and tried again with the
// next batch: the report is a snapshot.
func (c *SessionCore) resolverStats(ctx context.Context, state *SessionState, st *agentv1.StatsBatch, now time.Time) {
	if !store.CapabilityPresent(state.AgentCaps, agentcap.NodeResolverStandby) ||
		now.Sub(time.Unix(st.IntervalEndUnix, 0)) > dns.ResolverStale {
		return
	}
	nodeID, memo := state.NodeID, state.L3.Resolver
	warn := func(err error) {
		c.f.log.Warn("store resolver state", "code", "store_failed", "node", nodeID, "err", err)
	}
	if st.Resolver == nil {
		if memo.Hash == "" && !memo.At.IsZero() {
			return
		}
		if err := c.f.st.DeleteNodeResolver(ctx, nodeID); err != nil {
			warn(err)
			return
		}
		state.L3.Resolver = l3HealthMemo{At: now}
		return
	}
	h := proto.Clone(st.Resolver).(*agentv1.ResolverHealth)
	cleanResolverHealth(h, now)
	// The first report after a drop is written at once too: ready follows it.
	if !memo.due(l3ReportHash(h), now, memo.Hash == "" || h.Mode != state.L3.ResolverMode || h.AddressGiven != state.L3.ResolverGiven) {
		return
	}
	b, err := protojson.Marshal(h)
	if err != nil {
		return
	}
	unmarked, err := c.f.st.SetNodeResolver(ctx, nodeID, string(b), now)
	if err != nil {
		warn(err)
		return
	}
	state.L3.Resolver, state.L3.ResolverMode, state.L3.ResolverGiven = memo, h.Mode, h.AddressGiven
	if !unmarked || !h.AddressGiven {
		return
	}
	// The node holds a mark the database does not have (an older backup was restored): the node is the witness.
	marked, err := c.f.st.RestoreResolverGiven(ctx, nodeID)
	if err != nil {
		state.L3.Resolver = l3HealthMemo{}
		warn(err)
		return
	}
	if marked {
		c.f.StateChanged()
	}
}

// cleanResolverHealth keeps of a node's report what a node may say: the error codes of the contract and times between
// 1970 and now.
func cleanResolverHealth(h *agentv1.ResolverHealth, now time.Time) {
	switch h.ErrorCode {
	case "listen_failed", "firewall_failed", "probe_timeout", "probe_failed":
	default:
		h.ErrorCode = ""
	}
	h.CheckedUnix = min(max(h.CheckedUnix, 0), now.Unix())
	h.BlockUpdatedUnix = min(max(h.BlockUpdatedUnix, 0), now.Unix())
}

// resolverCounts is what a batch adds to the counters. The increments are sent once a minute; a batch the agent coalesced
// spans more, and the rate is taken over its span.
func resolverCounts(st *agentv1.StatsBatch) *store.ResolverCounts {
	c := st.ResolverCounters
	minutes := uint64(max((st.IntervalEndUnix-st.IntervalStartUnix+30)/60, 1))
	// cache hits and blocked are parts of the queries
	return &store.ResolverCounts{Queries: c.Queries, CacheHits: min(c.CacheHits, c.Queries), Blocked: min(c.Blocked, c.Queries),
		Fallbacks: c.Fallbacks, Servfail: c.Servfail, PerMin: c.Queries / minutes}
}

func resolverMsg(n store.NodeRow, live store.NodeLiveRow, now time.Time) *adminv1.NodeResolver {
	return dns.NodeResolver(dns.ResolverNode{Caps: live.AgentCaps, On: n.NodeResolver, Marked: !n.ResolverGivenAt.IsZero(),
		Connected: live.Connected, LastSeen: live.LastSeenAt, Report: live.Resolver}, now)
}

func resolverDayMsg(d store.ResolverDay, now time.Time) *adminv1.NodeResolverCounters {
	out := &adminv1.NodeResolverCounters{Queries: d.Queries, CacheHits: d.CacheHits, Blocked: d.Blocked, Fallbacks: d.Fallbacks,
		Servfail: d.Servfail}
	if now.Sub(d.CountedAt) < resolverRateFresh {
		out.QueriesPerMin = uint32(min(d.PerMin, math.MaxUint32))
	}
	return out
}

// GetResolverFleet is Node.resolver of every active node, with day, and the sum. Four reads whatever their number.
func (s nodeService) GetResolverFleet(ctx context.Context, _ *connect.Request[adminv1.GetResolverFleetRequest]) (*connect.Response[adminv1.GetResolverFleetResponse], error) {
	f := s.f
	now := f.now().UTC()
	nodes, errNodes := f.st.Nodes(ctx, false)
	rows, errLive := f.liveView(ctx)
	days, errDays := f.st.NodeResolverDays(ctx, "", now)
	engines, errEngines := f.st.NodeEngines(ctx)
	if err := errors.Join(errNodes, errLive, errDays, errEngines); err != nil {
		return nil, internalErr(f.log.Error, "resolver fleet", err)
	}
	live := liveRowsByID(rows)
	total := &adminv1.NodeResolverCounters{}
	count := &adminv1.ResolverReadiness{}
	out := &adminv1.GetResolverFleetResponse{Total: total}
	for _, n := range nodes {
		if n.State != "active" {
			continue
		}
		msg := resolverMsg(n, live[n.ID], now)
		msg.Day = resolverDayMsg(days[n.ID], now)
		total.Queries += msg.Day.Queries
		total.CacheHits += msg.Day.CacheHits
		total.Blocked += msg.Day.Blocked
		total.Fallbacks += msg.Day.Fallbacks
		total.Servfail += msg.Day.Servfail
		// a node's rate is what it says: the sum stops at the top of the field instead of wrapping
		total.QueriesPerMin = uint32(min(uint64(total.QueriesPerMin)+uint64(msg.Day.QueriesPerMin), math.MaxUint32))
		dns.CountReadiness(count, n.NodeResolver, msg)
		var version string
		for _, e := range engines[n.ID] {
			if e.Protocol == "resolver" {
				version = enginever.Parse(e.Protocol, e.Version).Version
			}
		}
		out.Nodes = append(out.Nodes, &adminv1.ResolverFleetNode{NodeId: n.ID, Name: n.Name, CountryCode: n.CountryCode,
			Version: n.AgentVersion, Resolver: msg, Enabled: n.NodeResolver, ResolverVersion: version})
	}
	out.NodesTotal, out.NodesReady, out.NodesBlockReady, out.NodesOn = count.NodesTotal, count.NodesReady, count.NodesBlockReady, count.NodesOn
	return connect.NewResponse(out), nil
}
