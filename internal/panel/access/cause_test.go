package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/cause"
	"github.com/mistgate/mistgate/internal/panel/store"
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

// GetUser names the profiles the person gets on each node, not only their protocols, and says where a relay leads: a person whose
// groups do not give them that relay is not told of it, and neither is a caller who
// could not learn it elsewhere.
func TestNodeAccessProfilesAndRelay(t *testing.T) {
	f := newTwinFix(t)
	famP, homeP := f.profile("fam", `{"port":8443}`), f.profile("home", `{"port":9443}`)
	f.inbound(famP.Id, "nod_de1")
	f.inbound(famP.Id, "nod_nl1")
	homeIn := f.inbound(homeP.Id, "nod_de1")
	f.inbound(homeP.Id, "nod_nl1")
	family, home := f.group("family", famP.Id), f.group("alice-home", homeP.Id)
	must(f.s.UpdateGroup(f.ctx, req(&adminv1.UpdateGroupRequest{GroupId: home, DisabledNodeIds: &adminv1.NodeIds{Values: []string{"nod_nl1"}}})))
	alice := f.user("alice", family, nil).User
	f.extraGroups(alice.Id, []string{home})
	bob := f.user("bob", family, nil).User
	carol := f.user("carol", home, func(r *adminv1.CreateUserRequest) { r.Nodes = &adminv1.NodeSelection{NodeIds: []string{"nod_de1"}} }).User
	f.ctx = auth.WithAdmin(f.ctx, store.Admin{ID: "adm_helper", Role: store.RoleHelper})
	access := func(id, node string) *adminv1.NodeAccess {
		t.Helper()
		as := must(f.s.GetUser(f.ctx, req(&adminv1.GetUserRequest{UserId: id}))).Msg.NodeAccess
		return as[slices.IndexFunc(as, func(a *adminv1.NodeAccess) bool { return a.NodeId == node })]
	}
	want := func(id, node string, relayed bool, profiles ...string) {
		t.Helper()
		a := access(id, node)
		got := slices.Clone(a.ProfileIds)
		slices.Sort(got)
		slices.Sort(profiles)
		if !slices.Equal(got, profiles) || a.Relayed == nil || *a.Relayed != relayed {
			t.Errorf("%s on %s: profiles %v, relayed %v, want %v, %v", id, node, got, a.GetRelayed(), profiles, relayed)
		}
	}

	relay := must(f.create(homeIn.Id, "nod_fi1", 7443))
	want(alice.Id, "nod_de1", false, famP.Id, homeP.Id) // the relay is off
	want(alice.Id, "nod_nl1", false, famP.Id)           // the same protocol, but home is held back there
	want(alice.Id, "nod_fi1", false)

	f.switchOn(relay.Id)
	want(alice.Id, "nod_de1", true, famP.Id, homeP.Id)
	want(alice.Id, "nod_nl1", false, famP.Id)
	f.sql(`UPDATE relay SET state = 'failed' WHERE id = ?`, relay.Id)
	want(alice.Id, "nod_de1", false, famP.Id, homeP.Id) // her subscription does not hold it now
	f.sql(`UPDATE relay SET state = 'active' WHERE id = ?`, relay.Id)
	helper := f.ctx
	f.ctx = auth.WithAdmin(helper, store.Admin{ID: "adm_readonly", Role: store.RoleReadonly})
	if a := access(alice.Id, "nod_de1"); a.Relayed != nil || len(a.ProfileIds) != 2 {
		t.Errorf("a readonly admin is told of the relay: %+v", a)
	}
	f.ctx = helper
	want(bob.Id, "nod_de1", false, famP.Id)    // the relay is of a profile bob does not get
	want(carol.Id, "nod_de1", false, homeP.Id) // the entry node is not carol's
	must(f.s.UpdateGroup(f.ctx, req(&adminv1.UpdateGroupRequest{GroupId: home, DisabledNodeIds: &adminv1.NodeIds{Values: []string{"nod_nl1", "nod_fi1"}}})))
	want(alice.Id, "nod_de1", false, famP.Id, homeP.Id) // the group no longer gives the entry
}

// The panel's checks of the person's only node fail and nobody saw the person: certain for the owner while no relay leads there.
// A readonly admin gets one and the same answer with a relay and without it.
func TestGetUserCauseWithARelay(t *testing.T) {
	f := newTwinFix(t)
	f.sql(`UPDATE node SET agent_caps = 'relay-forward/1 links/1 links/2'`)
	alice := f.user("alice", f.group("g", f.base.Id), nil).User
	now := f.clock.Unix()
	f.s.SetCauseSources(cause.Sources{
		Overview: func(context.Context, *connect.Request[adminv1.OverviewRequest]) (*connect.Response[adminv1.OverviewResponse], error) {
			return connect.NewResponse(&adminv1.OverviewResponse{Nodes: []*adminv1.NodeCard{{Id: "nod_de1", Name: "de1", Status: adminv1.NodeStatus_NODE_STATUS_ONLINE}}}), nil
		},
		Checks: func(context.Context, *connect.Request[adminv1.GetChecksRequest]) (*connect.Response[adminv1.GetChecksResponse], error) {
			return connect.NewResponse(&adminv1.GetChecksResponse{Columns: []*adminv1.CheckColumn{{ProfileId: f.base.Id, Protocol: "hysteria2"}}, Rows: []*adminv1.CheckRow{{NodeId: "nod_de1",
				Cells: []*adminv1.CheckCell{{Deployed: true, FailStreak: 2, Last: &adminv1.CheckResult{Status: adminv1.CheckStatus_CHECK_STATUS_FAILED, AtUnix: now - 60}}}}}}), nil
		},
		Alerts: func(context.Context, *connect.Request[adminv1.ListAlertsRequest]) (*connect.Response[adminv1.ListAlertsResponse], error) {
			return connect.NewResponse(&adminv1.ListAlertsResponse{}), nil
		},
	})
	ask := func(role string) *adminv1.GetUserCauseResponse {
		t.Helper()
		m := must(f.s.GetUserCause(auth.WithAdmin(f.ctx, store.Admin{ID: "adm_" + role, Role: role}), req(&adminv1.GetUserCauseRequest{UserId: alice.Id}))).Msg
		if m.Cause.GetCode() != "node_unreachable" {
			t.Fatalf("%s: %+v", role, m)
		}
		return m
	}
	relay := must(f.create(f.server.Id, "nod_fi1", 7443))
	before := ask(store.RoleReadonly)
	if !ask(store.RoleOwner).Certain || !ask(store.RoleHelper).Certain || before.Certain {
		t.Errorf("without a relay: the owner and a helper know, a readonly admin does not")
	}
	f.switchOn(relay.Id)
	if ask(store.RoleOwner).Certain || ask(store.RoleHelper).Certain {
		t.Error("certain although a relay leads around")
	}
	if after := ask(store.RoleReadonly); !proto.Equal(before, after) {
		t.Errorf("a readonly admin can tell that a relay appeared:\n%v\n%v", before, after)
	}
	f.sql(`DELETE FROM relay`)
	if !ask(store.RoleOwner).Certain {
		t.Error("the relay is gone")
	}
	f.sql(`ALTER TABLE relay RENAME TO relay_away`) // the relays cannot be read: the page of the person still opens
	if ask(store.RoleOwner).Certain {
		t.Error("certain although nobody knows about relays")
	}
}
