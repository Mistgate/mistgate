package fleet

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// "Mistgate resolver on this node": off by default, owner only, switching it on needs "node-resolver/2" and, on a node in
// Russia, a confirmation; a refused call writes nothing, an agent without the capability is never sent the field, and a
// change reaches a new agent as a settings-only delta.
func TestNodeResolverSwitchRules(t *testing.T) {
	x, a := newL3Env(t)
	service := nodeService{x.f}
	as := func(role string, req *adminv1.UpdateNodeRequest) error {
		req.NodeId = a.nodeID
		_, err := service.UpdateNode(auth.WithAdmin(x.ctx, store.Admin{ID: "adm_1", Role: role}), connect.NewRequest(req))
		return err
	}
	set := func(on bool) error {
		return as(store.RoleOwner, &adminv1.UpdateNodeRequest{NodeResolverEnabled: &on})
	}
	node := func() store.NodeRow {
		t.Helper()
		n, err := x.st.Node(x.ctx, a.nodeID)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	card := func() *adminv1.Node {
		t.Helper()
		resp, err := service.GetNode(x.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: a.nodeID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.Node
	}

	if got := card(); got.NodeResolverEnabled || got.NodeResolverSupported || node().NodeResolver {
		t.Fatalf("a new node: enabled=%v supported=%v", got.NodeResolverEnabled, got.NodeResolverSupported)
	}
	for _, role := range []string{store.RoleHelper, store.RoleReadonly, ""} {
		for _, on := range []bool{true, false} {
			if err := as(role, &adminv1.UpdateNodeRequest{NodeResolverEnabled: &on}); code(err) != connect.CodePermissionDenied {
				t.Fatalf("role %q switched the resolver (%v): %v", role, on, err)
			}
		}
	}
	// A refused call writes nothing, the other fields of the request included.
	if err := as(store.RoleOwner, &adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), Notes: ptr("changed")}); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: agent too old" {
		t.Fatalf("on without node-resolver/2: %v", err)
	}
	if n := node(); n.NodeResolver || n.Notes != "" {
		t.Fatalf("a refused call wrote: resolver=%v notes=%q", n.NodeResolver, n.Notes)
	}
	// Off is always allowed, also for an agent without the capability, and needs no confirmation in Russia.
	if _, err := x.st.UpdateNode(x.ctx, a.nodeID, store.NodePatch{NodeResolver: ptr(true), CountryCode: ptr("RU")}); err != nil {
		t.Fatal(err)
	}
	if err := set(false); err != nil || node().NodeResolver {
		t.Fatalf("off on a Russian node with an old agent: %v", err)
	}

	// An agent without the capability is never sent the field, and off never moves a signature.
	on := node()
	on.NodeResolver = true
	off := node()
	caps := []string{agentcap.NodeResolver}
	if nodeSettings(on, nil).NodeResolverEnabled || !nodeSettings(on, caps).NodeResolverEnabled || nodeSettings(off, caps).NodeResolverEnabled {
		t.Fatal("the field follows the capability and the switch")
	}
	// The text of a signature without the switch is pinned: anything added for every node would send the whole fleet its
	// settings again.
	if got := settingsSig(&agentv1.NodeSettings{StatsIntervalS: 1, KeepaliveIntervalS: 2, KeepaliveTimeoutS: 3, DialTimeoutS: 4, CountryCode: "DE"}); got != "1 2 3 4 []DE" {
		t.Fatalf("settings signature = %q", got)
	}
	plain := settingsSig(nodeSettings(off, nil))
	if settingsSig(nodeSettings(on, nil)) != plain || settingsSig(nodeSettings(off, caps)) != plain {
		t.Fatal("the signature of a node with the resolver off (or an old agent) changed")
	}
	if settingsSig(nodeSettings(on, caps)) == plain {
		t.Fatal("switching the resolver on did not change the settings signature")
	}

	// A connected agent: a settings-only delta each way. The node is in Russia: on needs the confirmation.
	c, _, initial := connectCaps(a, "resolver", agentcap.NodeResolver, agentcap.NodeResolverStandby, agentcap.NodeResolverOpinion)
	if initial.Settings == nil || initial.Settings.NodeResolverEnabled {
		t.Fatalf("initial settings = %v", initial.Settings)
	}
	if got := card(); !got.NodeResolverSupported || got.NodeResolverEnabled {
		t.Fatalf("node: supported=%v enabled=%v", got.NodeResolverSupported, got.NodeResolverEnabled)
	}
	if err := set(true); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: node_resolver_country_unconfirmed" || node().NodeResolver {
		t.Fatalf("on in Russia without a confirmation: %v (stored %v)", err, node().NodeResolver)
	}
	if err := as(store.RoleOwner, &adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), NodeResolverCountryConfirmed: true}); err != nil {
		t.Fatal(err)
	}
	if delta := c.desired(); delta.Settings == nil || !delta.Settings.NodeResolverEnabled || len(delta.Inbounds) != 0 {
		t.Fatalf("settings delta = %v", delta)
	}
	if got := card(); !got.NodeResolverEnabled {
		t.Fatal("the card does not say it is on")
	}
	if err := set(false); err != nil {
		t.Fatal(err)
	}
	if delta := c.desired(); delta.Settings == nil || delta.Settings.NodeResolverEnabled || len(delta.Inbounds) != 0 {
		t.Fatalf("second settings delta = %v", delta)
	}

	// The country the same request sets counts, both ways.
	if err := as(store.RoleOwner, &adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), CountryCode: ptr("de")}); err != nil {
		t.Fatalf("the request moves the node out of Russia: %v", err)
	}
	if err := set(false); err != nil {
		t.Fatal(err)
	}
	if err := as(store.RoleOwner, &adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), CountryCode: ptr("ru")}); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("the request moves the node into Russia: %v", err)
	}
	if n := node(); n.NodeResolver || n.CountryCode != "DE" {
		t.Fatalf("a refused call wrote: resolver=%v country=%q", n.NodeResolver, n.CountryCode)
	}

	// The audit keeps the old and the new value.
	if err := set(true); err != nil {
		t.Fatal(err)
	}
	defer func() { // moving a node that has the resolver on into Russia needs the owner's confirmation too
		for _, role := range []string{store.RoleOwner, store.RoleHelper} {
			if err := as(role, &adminv1.UpdateNodeRequest{CountryCode: ptr("ru"), NodeResolverCountryConfirmed: role != store.RoleOwner}); code(err) != connect.CodeFailedPrecondition || node().CountryCode != "DE" {
				t.Errorf("%s moved the node into Russia: %v (stored %q)", role, err, node().CountryCode)
			}
		}
		if err := as(store.RoleOwner, &adminv1.UpdateNodeRequest{CountryCode: ptr("ru"), NodeResolverCountryConfirmed: true}); err != nil || node().CountryCode != "RU" {
			t.Errorf("with the confirmation: %v", err)
		}
		if err := as(store.RoleHelper, &adminv1.UpdateNodeRequest{CountryCode: ptr("ru"), Notes: ptr("same country")}); err != nil {
			t.Errorf("a form that sends the country it already has: %v", err)
		}
	}()
	rows, err := x.st.ListAuditQuery(x.ctx, store.AuditQuery{Actions: []string{"node.update"}, Limit: 1})
	if err != nil || len(rows) != 1 {
		t.Fatalf("audit rows = %v, %v", rows, err)
	}
	var params map[string]string
	if err := json.Unmarshal([]byte(rows[0].Params), &params); err != nil {
		t.Fatal(err)
	}
	if params["node_resolver"] != "on" || params["node_resolver_was"] != "off" || params["fields"] != "node_resolver" {
		t.Fatalf("audit = %v", params)
	}
}

func TestNodeResolverInRussiaNeedsTheSecondOpinion(t *testing.T) {
	x, a := newL3Env(t)
	service := nodeService{x.f}
	owner := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_1", Role: store.RoleOwner})
	connectCaps(a, "old", agentcap.NodeResolver, agentcap.NodeResolverStandby)
	update := func(req *adminv1.UpdateNodeRequest) error {
		req.NodeId = a.nodeID
		_, err := service.UpdateNode(owner, connect.NewRequest(req))
		return err
	}
	node := func() store.NodeRow {
		t.Helper()
		n, err := x.st.Node(x.ctx, a.nodeID)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := x.st.UpdateNode(x.ctx, a.nodeID, store.NodePatch{CountryCode: ptr("RU")}); err != nil {
		t.Fatal(err)
	}
	for _, confirmed := range []bool{true, false} {
		err := update(&adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), NodeResolverCountryConfirmed: confirmed})
		if code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: agent too old" || node().NodeResolver || node().CountryCode != "RU" {
			t.Fatalf("on in Russia (confirmed=%v): %v, node=%+v", confirmed, err, node())
		}
	}
	if err := update(&adminv1.UpdateNodeRequest{CountryCode: ptr("de"), NodeResolverEnabled: ptr(true)}); err != nil || !node().NodeResolver {
		t.Fatalf("out of Russia and on: %v", err)
	}
	if err := update(&adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	err := update(&adminv1.UpdateNodeRequest{CountryCode: ptr("ru"), NodeResolverEnabled: ptr(true), NodeResolverCountryConfirmed: true})
	if code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: agent too old" || node().NodeResolver || node().CountryCode != "DE" {
		t.Fatalf("move to Russia and on: %v, node=%+v", err, node())
	}
	if err := update(&adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(true), NodeResolverCountryConfirmed: true}); err != nil || !node().NodeResolver {
		t.Fatalf("on in Germany: %v", err)
	}
	if err := update(&adminv1.UpdateNodeRequest{CountryCode: ptr("ru"), NodeResolverCountryConfirmed: true}); err != nil || node().CountryCode != "RU" || !node().NodeResolver {
		t.Fatalf("move to Russia while on: %v", err)
	}
	if err := update(&adminv1.UpdateNodeRequest{NodeResolverEnabled: ptr(false)}); err != nil || node().NodeResolver {
		t.Fatalf("off in Russia: %v", err)
	}
}

// An agent with only "node-resolver/1" cannot be switched on any more; one that is on still gets the field and can be
// switched off.
func TestNodeResolverOldAgentKeepsItsSwitch(t *testing.T) {
	x, a := newL3Env(t)
	service := nodeService{x.f}
	owner := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_1", Role: store.RoleOwner})
	set := func(on bool) error {
		_, err := service.UpdateNode(owner, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: a.nodeID, NodeResolverEnabled: &on}))
		return err
	}
	c, _, _ := connectCaps(a, "old", agentcap.NodeResolver)
	if err := set(true); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: agent too old" {
		t.Fatalf("on with node-resolver/1 alone: %v", err)
	}
	// switched on before the panel was updated
	if _, err := x.st.UpdateNode(x.ctx, a.nodeID, store.NodePatch{NodeResolver: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	x.f.StateChanged()
	if delta := c.desired(); delta.Settings == nil || !delta.Settings.NodeResolverEnabled {
		t.Fatalf("an old agent that is on: %v", delta)
	}
	if err := set(false); err != nil {
		t.Fatal(err)
	}
	if delta := c.desired(); delta.Settings == nil || delta.Settings.NodeResolverEnabled {
		t.Fatalf("switched off: %v", delta)
	}
}

// Once a node is marked (GiveResolver), an agent with "node-resolver/2" is told node_resolver_standby, switched on or
// off; no other agent or node is told anything, and no other signature moves. A connected node is told at once.
func TestNodeResolverStandbyFollowsTheMark(t *testing.T) {
	x, a := newL3Env(t)
	off, err := x.st.Node(x.ctx, a.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	on := off
	on.NodeResolver = true
	old := []string{agentcap.NodeResolver}
	caps := []string{agentcap.NodeResolver, agentcap.NodeResolverStandby}
	for _, n := range []store.NodeRow{off, on} {
		given := n
		given.ResolverGivenAt = time.Unix(1, 0)
		if nodeSettings(given, nil).NodeResolverStandby || nodeSettings(given, old).NodeResolverStandby || nodeSettings(n, caps).NodeResolverStandby {
			t.Fatalf("switch %v: standby without the capability or without the mark", n.NodeResolver)
		}
		if !nodeSettings(given, caps).NodeResolverStandby {
			t.Fatalf("switch %v: a marked node is not told", n.NodeResolver)
		}
		if settingsSig(nodeSettings(given, old)) != settingsSig(nodeSettings(n, old)) || settingsSig(nodeSettings(n, caps)) != settingsSig(nodeSettings(n, old)) {
			t.Fatalf("switch %v: a signature moved without standby", n.NodeResolver)
		}
		if settingsSig(nodeSettings(given, caps)) == settingsSig(nodeSettings(n, caps)) {
			t.Fatalf("switch %v: standby did not change the settings signature", n.NodeResolver)
		}
	}

	c, _, initial := connectCaps(a, "standby", caps...)
	if initial.Settings == nil || initial.Settings.NodeResolverStandby {
		t.Fatalf("initial settings = %v", initial.Settings)
	}
	// The connected node is off; another one of the subscription is on. An unknown node beside them fails the call, and
	// the node that did get the mark is told all the same.
	if _, err := x.st.W.ExecContext(x.ctx, `INSERT INTO node (id, name, address, state, created_at, node_resolver)
		VALUES ('nod_on', 'on1', 'on1.example.com', 'active', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := x.f.GiveResolver(x.ctx, []string{a.nodeID, "nod_on", "nod_none"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("with an unknown node: %v", err)
	}
	if delta := c.desired(); delta.Settings == nil || !delta.Settings.NodeResolverStandby || delta.Settings.NodeResolverEnabled || len(delta.Inbounds) != 0 {
		t.Fatalf("settings delta = %v", delta)
	}
	c.quiet(300 * time.Millisecond)

	// A repeat asks for no recompute. A fleet whose loop does not run keeps the request where it can be seen.
	idle := &Fleet{st: x.st, kick: make(chan struct{}, 1)}
	if err := idle.GiveResolver(x.ctx, []string{a.nodeID, "nod_on"}); err != nil || len(idle.kick) != 0 {
		t.Fatalf("a repeat: err=%v, %d recomputes asked for", err, len(idle.kick))
	}
}
