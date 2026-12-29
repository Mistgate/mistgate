package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/cause"
)

// GetUserCause is package cause over what the caller may read: the person's own nodes only, the codes with their numbers, and a
// source that does not answer named, never taken for "fine".
func TestGetUserCause(t *testing.T) {
	f := newFixture(t)
	e := f.e
	e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	e.sql(`UPDATE node SET agent_caps = 'links/1 links/2'`)
	alice := e.user("alice", e.group("g", f.profile), func(r *adminv1.CreateUserRequest) { r.Nodes = &adminv1.NodeSelection{NodeIds: []string{"nod_de1"}} }).User
	now := e.clock.Unix()

	status := adminv1.NodeStatus_NODE_STATUS_DOWN
	var down error
	src := cause.Sources{
		Overview: func(context.Context, *connect.Request[adminv1.OverviewRequest]) (*connect.Response[adminv1.OverviewResponse], error) {
			return connect.NewResponse(&adminv1.OverviewResponse{Nodes: []*adminv1.NodeCard{{Id: "nod_de1", Name: "de1", Status: status}, {Id: "nod_nl1", Name: "nl1", Status: adminv1.NodeStatus_NODE_STATUS_DOWN}}}), down
		},
		Checks: func(context.Context, *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error) {
			return connect.NewResponse(&adminv1.GetChecksResponse{}), nil
		},
		Alerts: func(_ context.Context, r *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error) {
			if r.Msg.HistoryWindowS != 24*3600 {
				t.Errorf("alerts of %d seconds", r.Msg.HistoryWindowS)
			}
			return connect.NewResponse(&adminv1.ListAlertsResponse{Active: []*adminv1.Alert{{Id: "a", Kind: adminv1.AlertKind_ALERT_KIND_NODE_DOWN, NodeId: "nod_de1", OpenedUnix: now - 7200}}}), nil
		},
	}
	ask := func() *adminv1.GetUserCauseResponse {
		t.Helper()
		r, err := e.s.GetUserCause(e.ctx, req(&adminv1.GetUserCauseRequest{UserId: alice.Id}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}

	// nothing is plugged in yet: every outside source is named, no cause is made up
	if m := ask(); m.Cause != nil || m.NoCause != "incomplete" || len(m.NotChecked) < 3 {
		t.Errorf("without sources: %+v", m)
	}

	e.s.SetCauseSources(src)
	m := ask()
	if m.Cause.GetCode() != "node_down" || m.Certain || !slices.Equal(m.Because, []string{"counters_stale"}) || m.NoCause != "" || m.NowUnix != now {
		t.Fatalf("a silent node: %+v", m)
	}
	if n := m.Cause.Nodes; len(n) != 1 || n[0].NodeId != "nod_de1" || n[0].NodeName != "de1" || n[0].SinceUnix != now-7200 || n[0].Country != "" || m.Cause.NodesTotal != 1 {
		t.Errorf("the nodes of the cause: %+v (only de1 is alice's)", m.Cause)
	}
	for _, g := range m.NotChecked {
		if g.NodeId != "nod_de1" || g.NodeName != "de1" || g.Reason != "node_offline" {
			t.Errorf("not checked: %+v", g)
		}
	}

	// the access is off: certain, and what else is wrong beside it
	if _, err := e.s.SetUsersEnabled(e.ctx, req(&adminv1.SetUsersEnabledRequest{UserIds: []string{alice.Id}, Enabled: false})); err != nil {
		t.Fatal(err)
	}
	if m = ask(); m.Cause.GetCode() != "disabled" || !m.Certain || len(m.Also) != 1 || m.Also[0].Code != "node_down" {
		t.Errorf("disabled: %+v", m)
	}
	down = errors.New("no")
	if m = ask(); !slices.ContainsFunc(m.NotChecked, func(g *adminv1.CauseGap) bool {
		return g.What == "node_status" && g.NodeId == "" && g.Reason == "unavailable"
	}) {
		t.Errorf("a source that fails is not named: %+v", m.NotChecked)
	}

	if _, err := e.s.GetUserCause(e.ctx, req(&adminv1.GetUserCauseRequest{UserId: "usr_none"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("nobody: %v", err)
	}
}

// Every number and name of an item goes to the page, a country only with a finding about it.
func TestUserCauseItem(t *testing.T) {
	n := cause.Node{ID: "nod_de1", Name: "de1", SinceUnix: 7, Country: "RU"}
	m := causeItem(cause.Item{Code: "node_blocked_in_country", Nodes: []cause.Node{n}, NodesTotal: 3, Devices: []string{"dev_1"}, Count: 4, Value: 5})
	if m.Code != "node_blocked_in_country" || m.NodesTotal != 3 || m.Count != 4 || m.Value != 5 || !slices.Equal(m.DeviceIds, []string{"dev_1"}) ||
		m.Nodes[0].Country != "RU" || m.Nodes[0].SinceUnix != 0 {
		t.Errorf("item = %+v", m)
	}
	if m = causeItem(cause.Item{Code: "node_unreachable", Nodes: []cause.Node{n}}); m.Nodes[0].Country != "" || m.Nodes[0].SinceUnix != 0 {
		t.Errorf("a country or a time that the code does not speak of: %+v", m.Nodes[0])
	}
}
