package fleet

import (
	"context"
	"math"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// resolverRig drives one node's session step by step on a clock of its own: nothing waits.
type resolverRig struct {
	t      *testing.T
	e      *env
	core   *SessionCore
	ctx    context.Context
	state  SessionState
	nodeID string
	at     time.Time
	seq    uint64
	age    time.Duration // how long before it is sent the next batch's interval ended
}

func newResolverRig(t *testing.T) *resolverRig {
	t.Helper()
	e, core, ctx, state, now := coreFixture(t, "core-resolver")
	r := &resolverRig{t: t, e: e, core: core, ctx: ctx, state: state, nodeID: state.NodeID, at: now}
	e.f.now = func() time.Time { return r.at }
	return r
}

// connect starts a new stream of the node's agent with these capabilities.
func (r *resolverRig) connect(caps ...string) {
	r.t.Helper()
	h := hello("instance-resolver", 0, "").GetHello()
	h.Capabilities = caps
	state := SessionState{Version: sessionStateVersion, NodeID: r.nodeID, OwnerGeneration: 1, HelloDeadline: r.at.Add(helloTimeout)}
	r.state = stepHello(r.t, r.core, r.ctx, state, r.at, h).State
}

func (r *resolverRig) step(ev SessionEvent) {
	r.t.Helper()
	r.state.NextCertCheck = time.Time{} // the fixture has no client certificate to check again
	tr, err := coreStep(r.ctx, r.core, r.state, ev)
	if err != nil || tr.Close != nil {
		r.t.Fatalf("step: %v, closed %+v", err, tr.Close)
	}
	r.state = tr.State
}

// batch moves the clock and sends the next stats batch, which spans span.
func (r *resolverRig) batch(after, span time.Duration, b *agentv1.StatsBatch) *agentv1.ConnectRequest {
	r.t.Helper()
	r.at = r.at.Add(after)
	r.seq++
	end := r.at.Add(-r.age)
	b.IntervalStartUnix, b.IntervalEndUnix = end.Add(-span).Unix(), end.Unix()
	frame := &agentv1.ConnectRequest{Seq: r.seq, Message: &agentv1.ConnectRequest_Stats{Stats: b}}
	r.step(SessionEvent{Kind: EventAgentFrame, At: r.at, Frame: frame})
	return frame
}

func (r *resolverRig) report(after time.Duration, h *agentv1.ResolverHealth) {
	r.t.Helper()
	r.batch(after, 10*time.Second, &agentv1.StatsBatch{Resolver: h})
}

func (r *resolverRig) card() *adminv1.Node {
	r.t.Helper()
	resp, err := nodeService{r.e.f}.GetNode(r.e.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: r.nodeID}))
	if err != nil {
		r.t.Fatal(err)
	}
	list, err := nodeService{r.e.f}.ListNodes(r.e.ctx, connect.NewRequest(&adminv1.ListNodesRequest{}))
	if err != nil || len(list.Msg.Nodes) == 0 {
		r.t.Fatalf("list: %v", err)
	}
	// The list says the same as the page, without day.
	for _, n := range list.Msg.Nodes {
		if n.Id != r.nodeID {
			continue
		}
		page := proto.Clone(resp.Msg.Node.Resolver).(*adminv1.NodeResolver)
		page.Day = nil
		if !proto.Equal(n.Resolver, page) {
			r.t.Fatalf("list = %v, page = %v", n.Resolver, page)
		}
	}
	return resp.Msg.Node
}

func (r *resolverRig) stored() string {
	r.t.Helper()
	reports, err := r.e.st.NodeResolverReports(r.e.ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	return reports[r.nodeID]
}

var (
	resolverCaps = []string{agentcap.NodeResolver, agentcap.NodeResolverStandby}
	resolverOK   = &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_SELF, Check: agentv1.ResolverCheck_RESOLVER_CHECK_OK, LatencyMs: 7}
)

// The report is kept through a lost link, a lost capability hides it, and a batch without it drops it.
func TestNodeResolverReportAndReady(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	r.e.exec(`UPDATE node SET node_resolver = 1 WHERE id = ?`, r.nodeID)
	if got := r.card(); !got.NodeResolverSupported || got.Resolver.Ready || got.Resolver.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN {
		t.Fatalf("before a report: supported=%v %v", got.NodeResolverSupported, got.Resolver)
	}

	r.report(10*time.Second, resolverOK)
	first := r.at.Unix()
	if got := r.card().Resolver; got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_OK || !got.Ready || got.LatencyMs != 7 || got.StateSinceUnix != first {
		t.Fatalf("first report: %v", got)
	}
	// A failed check does not take readiness away, and state_since moves with it.
	failed := &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_SELF, Check: agentv1.ResolverCheck_RESOLVER_CHECK_FAILED, ErrorCode: "probe_timeout"}
	r.report(time.Minute, failed)
	if got := r.card().Resolver; got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_DOWN || !got.Ready || got.StateSinceUnix != r.at.Unix() {
		t.Fatalf("failed check: %v", got)
	}

	r.step(SessionEvent{Kind: EventDisconnected, At: r.at})
	if got := r.card().Resolver; got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN || !got.Ready || got.Mode != adminv1.NodeResolverMode_NODE_RESOLVER_MODE_SELF {
		t.Fatalf("link lost: %v", got)
	}

	r.connect(agentcap.NodeResolver)
	if got := r.card(); got.NodeResolverSupported || got.Resolver.Ready || got.Resolver.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_AGENT_OLD {
		t.Fatalf("agent without node-resolver/2: supported=%v %v", got.NodeResolverSupported, got.Resolver)
	}
	r.batch(time.Minute, 10*time.Second, &agentv1.StatsBatch{})
	if r.stored() == "" {
		t.Fatal("a batch of an agent without node-resolver/2 dropped the report")
	}

	r.connect(resolverCaps...)
	if got := r.card().Resolver; !got.Ready {
		t.Fatalf("the report is gone after a reconnect: %v", got)
	}
	r.batch(time.Second, 10*time.Second, &agentv1.StatsBatch{})
	if got := r.card().Resolver; got.Ready || r.stored() != "" || got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN {
		t.Fatalf("a batch without resolver: %v, stored %q", got, r.stored())
	}
	// The next report is written at once, however soon.
	r.report(time.Second, resolverOK)
	if got := r.card().Resolver; !got.Ready {
		t.Fatalf("after the drop: %v", got)
	}
}

// Counts are added once a batch, a repeat adds nothing, and an agent without node-resolver/2 writes nothing.
func TestNodeResolverCounters(t *testing.T) {
	r := newResolverRig(t)
	r.connect(agentcap.NodeResolver)
	counts := &agentv1.ResolverCounters{Queries: 600, CacheHits: 200, Blocked: 30, Fallbacks: 2, Servfail: 1}
	r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{Resolver: resolverOK, ResolverCounters: counts})
	if days, err := r.e.st.NodeResolverDays(r.e.ctx, "", r.at); err != nil || len(days) != 0 || r.stored() != "" {
		t.Fatalf("an agent without node-resolver/2 wrote: %v, %q (%v)", days, r.stored(), err)
	}

	r.connect(resolverCaps...)
	r.e.exec(`UPDATE node SET node_resolver = 1 WHERE id = ?`, r.nodeID)
	frame := r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{Resolver: resolverOK, ResolverCounters: counts})
	want := &adminv1.NodeResolverCounters{Queries: 600, CacheHits: 200, Blocked: 30, Fallbacks: 2, Servfail: 1, QueriesPerMin: 600}
	if got := r.card().Resolver.Day; !proto.Equal(got, want) {
		t.Fatalf("day = %v", got)
	}
	r.step(SessionEvent{Kind: EventAgentFrame, At: r.at, Frame: frame})
	if got := r.card().Resolver.Day; !proto.Equal(got, want) {
		t.Fatalf("a repeated batch was counted: %v", got)
	}
	// A coalesced batch of ten minutes: the rate is taken over its span.
	r.batch(time.Minute, 10*time.Minute, &agentv1.StatsBatch{Resolver: resolverOK, ResolverCounters: counts})
	if got := r.card().Resolver.Day; got.Queries != 1200 || got.QueriesPerMin != 60 {
		t.Fatalf("coalesced batch: %v", got)
	}
	r.batch(3*time.Minute, 10*time.Second, &agentv1.StatsBatch{Resolver: resolverOK})
	if got := r.card().Resolver.Day; got.Queries != 1200 || got.QueriesPerMin != 0 {
		t.Fatalf("an old rate is shown as the rate now: %v", got)
	}
}

// What does not have to be written is not: a repeat of a report, and a second batch without one. A new mode and a new
// address_given do not wait.
func TestNodeResolverReportWrites(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	row := func() store.NodeResolverReport {
		t.Helper()
		rows, err := r.e.st.NodeLive(r.e.ctx, r.at, r.nodeID, true)
		if err != nil || len(rows) != 1 {
			t.Fatalf("live rows: %v, %v", rows, err)
		}
		return rows[0].Resolver
	}
	r.report(10*time.Second, resolverOK)
	first := r.at
	// past the pause between two writes, so it is the comparison of the reports that keeps the repeat out
	r.report(healthMinGap+10*time.Second, resolverOK)
	if got := row().ReportedAt; !got.Equal(first) {
		t.Fatalf("a repeat was written: %v, the first at %v", got, first)
	}
	slower := proto.Clone(resolverOK).(*agentv1.ResolverHealth)
	slower.LatencyMs = 9
	r.report(10*time.Second, slower)
	if got := row().ReportedAt; !got.Equal(r.at) {
		t.Fatalf("a changed report was not written: %v, sent %v", got, r.at)
	}
	holds := proto.Clone(slower).(*agentv1.ResolverHealth)
	holds.AddressGiven = true
	r.report(10*time.Second, holds) // inside the pause
	if got := row().ReportedAt; !got.Equal(r.at) {
		t.Fatalf("the mark the node holds waited: written %v, sent %v", got, r.at)
	}
	r.report(10*time.Second, &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_STANDBY, Check: agentv1.ResolverCheck_RESOLVER_CHECK_OK})
	if got := row().ReportedAt; !got.Equal(r.at) {
		t.Fatalf("a new mode waited: written %v, sent %v", got, r.at)
	}

	r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{})
	if r.stored() != "" {
		t.Fatal("not dropped")
	}
	r.e.exec(`INSERT INTO node_resolver VALUES (?, '{}', 1, 1)`, r.nodeID)
	r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{})
	if r.stored() == "" {
		t.Fatal("a second batch without a report deleted again")
	}
}

// A batch that waited in the agent's queue says nothing about now: its report is neither stored nor missed.
func TestNodeResolverOldBatch(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	r.report(10*time.Second, resolverOK)
	stored := r.stored()
	r.age = dns.ResolverStale + time.Second
	r.batch(time.Minute, 10*time.Second, &agentv1.StatsBatch{})
	r.report(time.Minute, &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_STANDBY, Check: agentv1.ResolverCheck_RESOLVER_CHECK_FAILED})
	if got := r.stored(); got != stored {
		t.Fatalf("an old batch changed the report: %q", got)
	}
	r.age = dns.ResolverStale
	r.batch(time.Minute, 10*time.Second, &agentv1.StatsBatch{})
	if r.stored() != "" {
		t.Fatal("a batch at the limit was not looked at")
	}
}

// The node is not trusted with what it says.
func TestNodeResolverReportFromABrokenAgent(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	r.e.exec(`UPDATE node SET node_resolver = 1 WHERE id = ?`, r.nodeID)
	r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{
		Resolver: &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_SELF, Check: 99, ErrorCode: "<b>call this number</b>",
			CheckedUnix: r.at.Add(time.Hour).Unix(), BlockUpdatedUnix: -5},
		ResolverCounters: &agentv1.ResolverCounters{Queries: 10, CacheHits: 11, Blocked: 1000},
	})
	got := r.card().Resolver
	if got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN || got.ErrorCode != "" || got.CheckedUnix != r.at.Unix() || got.BlockUpdatedUnix != 0 {
		t.Fatalf("report: %v", got)
	}
	if day := got.Day; day.Queries != 10 || day.CacheHits != 10 || day.Blocked != 10 {
		t.Fatalf("counters: %v", day)
	}
}

// The agent holds the mark and the database does not (an older backup): the report puts it back and the nodes are told.
func TestNodeResolverReportRestoresTheMark(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	r.report(10*time.Second, resolverOK)
	if got := r.card().Resolver; got.AddressGiven || got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF {
		t.Fatalf("a report without the mark: %v", got)
	}
	for len(r.e.f.kick) > 0 {
		<-r.e.f.kick
	}
	r.report(time.Minute, &agentv1.ResolverHealth{Mode: agentv1.ResolverMode_RESOLVER_MODE_STANDBY,
		Check: agentv1.ResolverCheck_RESOLVER_CHECK_OK, AddressGiven: true})
	got := r.card().Resolver
	if !got.AddressGiven || !got.Ready || got.State != adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF ||
		got.Mode != adminv1.NodeResolverMode_NODE_RESOLVER_MODE_STANDBY {
		t.Fatalf("after the node's witness: %v", got)
	}
	if len(r.e.f.kick) != 1 {
		t.Fatal("the nodes are not told about the restored mark")
	}
}

// The fleet is the active nodes only, and its totals are their sums.
func TestGetResolverFleet(t *testing.T) {
	r := newResolverRig(t)
	r.connect(resolverCaps...)
	r.e.exec(`UPDATE node SET node_resolver = 1, country_code = 'DE' WHERE id = ?`, r.nodeID)
	r.e.exec(`UPDATE node_facts SET engines_json = '[{"protocol":"resolver","version":"mistgate-dns v0.1.8"}]' WHERE node_id = ?`, r.nodeID)
	r.batch(10*time.Second, 10*time.Second, &agentv1.StatsBatch{Resolver: resolverOK, ResolverCounters: &agentv1.ResolverCounters{Queries: 10}})
	hour := r.at.Truncate(time.Hour).Unix()
	for _, n := range []struct{ id, state, caps string }{
		{"nod_blocks", "active", "node-resolver/1 node-resolver/2 resolver-block/1"},
		{"nod_old", "active", "node-resolver/1"},
		{"nod_pending", "pending", ""},
		{"nod_retired", "retired", "node-resolver/2"},
	} {
		r.e.exec(`INSERT INTO node (id, name, address, state, created_at, agent_caps) VALUES (?, ?, 'node.example.com', ?, 1, ?)`, n.id, n.id, n.state, n.caps)
		r.e.exec(`INSERT INTO node_resolver_hour VALUES (?, ?, 5, 1, 1, 1, 1, 5, ?)`, n.id, hour, r.at.Unix())
	}
	r.e.exec(`INSERT INTO node_resolver VALUES ('nod_blocks', '{"mode":"RESOLVER_MODE_SELF","blockNames":10}', ?, ?)`, r.at.Unix(), r.at.Unix())
	r.e.exec(`UPDATE node SET node_resolver = 1 WHERE id = 'nod_blocks'`)

	resp, err := nodeService{r.e.f}.GetResolverFleet(r.e.ctx, connect.NewRequest(&adminv1.GetResolverFleetRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.Msg
	if len(got.Nodes) != 3 || got.NodesTotal != 3 || got.NodesOn != 2 || got.NodesReady != 2 || got.NodesBlockReady != 1 {
		t.Fatalf("fleet: %d nodes, total %d on %d ready %d block %d", len(got.Nodes), got.NodesTotal, got.NodesOn, got.NodesReady, got.NodesBlockReady)
	}
	want := &adminv1.NodeResolverCounters{Queries: 20, CacheHits: 2, Blocked: 2, Fallbacks: 2, Servfail: 2, QueriesPerMin: 20}
	if !proto.Equal(got.Total, want) {
		t.Fatalf("total = %v", got.Total)
	}
	for _, n := range got.Nodes {
		if n.NodeId == r.nodeID && (!n.Enabled || n.ResolverVersion != "0.1.8" || n.CountryCode != "DE" || n.Version != "0.0.1" || n.Resolver.Day.Queries != 10) {
			t.Fatalf("node row: %v", n)
		}
	}

	// two nodes saying absurd rates do not wrap the fleet's
	r.e.exec(`UPDATE node_resolver_hour SET queries_per_min = ? WHERE node_id IN ('nod_blocks', 'nod_old')`, int64(math.MaxUint32))
	resp, err = nodeService{r.e.f}.GetResolverFleet(r.e.ctx, connect.NewRequest(&adminv1.GetResolverFleetRequest{}))
	if err != nil || resp.Msg.Total.QueriesPerMin != math.MaxUint32 {
		t.Fatalf("total rate: %v, %v", resp.Msg.GetTotal(), err)
	}
}
