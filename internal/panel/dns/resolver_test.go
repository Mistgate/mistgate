package dns

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// One row per rule of NodeResolverState, in the contract's order; each row also satisfies later rules where it can.
func TestNodeResolverState(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	since, seen := now.Add(-time.Hour), now.Add(-time.Second)
	type health = agentv1.ResolverHealth
	const (
		self    = agentv1.ResolverMode_RESOLVER_MODE_SELF
		servers = agentv1.ResolverMode_RESOLVER_MODE_SERVERS
		standby = agentv1.ResolverMode_RESOLVER_MODE_STANDBY
		pending = agentv1.ResolverCheck_RESOLVER_CHECK_PENDING
		ok      = agentv1.ResolverCheck_RESOLVER_CHECK_OK
		fall    = agentv1.ResolverCheck_RESOLVER_CHECK_FALLBACK
		failed  = agentv1.ResolverCheck_RESOLVER_CHECK_FAILED
	)
	for name, tc := range map[string]struct {
		caps         []string
		on, marked   bool
		disconnected bool
		age          time.Duration
		report       *health
		state        adminv1.NodeResolverState
		since        time.Time
		ready        bool
	}{
		"old agent": {caps: []string{agentcap.NodeResolver}, on: true, marked: true, report: &health{Mode: self, Check: failed},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_AGENT_OLD},
		// switched off, and the report from before still says it resolves: not ready
		"off, not marked": {report: &health{Mode: self, Check: failed},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF},
		"a check the panel does not know": {on: true, report: &health{Mode: self, Check: failed + 1},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen, ready: true},
		"no check result at all": {on: true, report: &health{Mode: self},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen, ready: true},
		"not connected": {on: true, disconnected: true, report: &health{Mode: self, Check: failed},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen, ready: true},
		"no report": {on: true, state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen},
		"old report": {on: true, age: 5*time.Minute + time.Second, report: &health{Mode: self, Check: failed},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen, ready: true},
		"five minutes is not old": {on: true, age: 5 * time.Minute, report: &health{Mode: self, Check: ok},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_OK, since: since, ready: true},
		"on, still standby": {on: true, marked: true, report: &health{Mode: standby, Check: failed},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen},
		"down": {marked: true, report: &health{Mode: standby, Check: failed, ErrorCode: "listen_failed", AddressGiven: true},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_DOWN, since: since, ready: true},
		"degraded, listen": {marked: true, report: &health{Mode: standby, Check: fall, ErrorCode: "listen_failed", AddressGiven: true},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_DEGRADED, since: since, ready: true},
		"degraded, firewall": {on: true, report: &health{Mode: self, Check: fall, ErrorCode: "firewall_failed"},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_DEGRADED, since: since, ready: true},
		"standing by": {marked: true, report: &health{Mode: standby, Check: fall, AddressGiven: true},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF, since: since, ready: true},
		"fallback": {on: true, report: &health{Mode: self, Check: fall},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_FALLBACK, since: since, ready: true},
		"first check running": {on: true, report: &health{Mode: servers, Check: pending},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_OK, since: since, ready: true},
		// the database has the mark, the node has not said it holds it: it stands by, but is not ready yet
		"standby without the mark in the report": {marked: true, report: &health{Mode: standby, Check: ok},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_OFF, since: since},
		"a mode the panel does not know": {on: true, report: &health{Mode: standby + 1, Check: ok},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen},
		"no mode at all": {on: true, report: &health{Check: ok},
			state: adminv1.NodeResolverState_NODE_RESOLVER_STATE_UNKNOWN, since: seen},
	} {
		caps := tc.caps
		if caps == nil {
			caps = []string{agentcap.NodeResolver, agentcap.NodeResolverStandby}
		}
		in := ResolverNode{Caps: caps, On: tc.on, Marked: tc.marked, Connected: !tc.disconnected, LastSeen: seen}
		if tc.report != nil {
			b, err := protojson.Marshal(tc.report)
			if err != nil {
				t.Fatal(err)
			}
			in.Report = store.NodeResolverReport{JSON: string(b), ReportedAt: now.Add(-tc.age), StateSince: since}
		}
		got := NodeResolver(in, now)
		if _, ok := adminv1.NodeResolverMode_name[int32(got.Mode)]; !ok {
			t.Errorf("%s: mode %d is not in the contract", name, got.Mode)
		}
		var want int64
		if !tc.since.IsZero() {
			want = tc.since.Unix()
		}
		if got.State != tc.state || got.StateSinceUnix != want || got.Ready != tc.ready || got.AddressGiven != tc.marked {
			t.Errorf("%s: state %v since %d ready %v given %v, want %v %d %v %v", name, got.State, got.StateSinceUnix, got.Ready,
				got.AddressGiven, tc.state, want, tc.ready, tc.marked)
		}
	}
}

func TestListDnsPresetsSaysHowFarTheFleetIs(t *testing.T) {
	e := newEnv(t)
	node := func(id, state, caps string, on int, report string) {
		e.sql(`INSERT INTO node (id, name, address, state, created_at, agent_caps, node_resolver) VALUES (?, ?, 'node.example.com', ?, 1, ?, ?)`,
			id, id, state, caps, on)
		if report != "" {
			e.sql(`INSERT INTO node_resolver VALUES (?, ?, 1, 1)`, id, report)
		}
	}
	const both = "node-resolver/1 node-resolver/2"
	self := `{"mode":"RESOLVER_MODE_SELF","blockNames":5}`
	node("nod_blocks", "active", both+" resolver-block/1", 1, self)
	node("nod_plain", "active", both, 1, self)
	node("nod_empty", "active", both+" resolver-block/1", 0, `{"mode":"RESOLVER_MODE_STANDBY","addressGiven":true}`)
	node("nod_silent", "active", both, 1, "")
	node("nod_old", "active", "node-resolver/1", 1, self)
	node("nod_pending", "pending", both, 0, self)
	node("nod_retired", "retired", both, 1, self)

	r, err := e.s.ListDnsPresets(e.ctx, connect.NewRequest(&adminv1.ListDnsPresetsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	want := &adminv1.ResolverReadiness{NodesTotal: 5, NodesReady: 3, NodesBlockReady: 1, NodesOn: 4, Address: "192.0.2.53", BlockAddress: "192.0.2.54"}
	if !proto.Equal(r.Msg.ResolverReadiness, want) {
		t.Fatalf("readiness = %v, want %v", r.Msg.ResolverReadiness, want)
	}
}
