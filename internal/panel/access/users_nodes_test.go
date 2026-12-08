package access

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// SetUsersNodes: the node choice of many people at once. All keeps the own list, add and remove change the lists of people who
// do not use all nodes and report the others as skipped, and only the people really changed are counted, notified and audited.

type nodesWorld struct {
	*fixture
	ann, bob, cat, dan string // ann: de1; bob: all nodes; cat: nl1; dan: de1 and nl1
}

func newNodesWorld(t *testing.T) *nodesWorld {
	f := newFixture(t)
	e := f.e
	e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	e.node("nod_old", "old", "old.example.com", "retired")
	pick := func(nodes ...string) func(*adminv1.CreateUserRequest) {
		return func(m *adminv1.CreateUserRequest) { m.Nodes = &adminv1.NodeSelection{NodeIds: nodes} }
	}
	w := &nodesWorld{fixture: f}
	w.ann = e.user("ann", f.group, pick("nod_de1")).User.Id
	w.bob = e.user("bob", f.group, nil).User.Id
	w.cat = e.user("cat", f.group, pick("nod_nl1")).User.Id
	w.dan = e.user("dan", f.group, pick("nod_de1", "nod_nl1")).User.Id
	return w
}

func (w *nodesWorld) everyone() []string { return []string{w.ann, w.bob, w.cat, w.dan} }

func (w *nodesWorld) set(m *adminv1.SetUsersNodesRequest) (*adminv1.SetUsersNodesResponse, error) {
	r, err := w.e.s.SetUsersNodes(w.e.ctx, req(m))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

// nodes is a person's selection as the panel stores it: whether all nodes is on, and the own list.
func (w *nodesWorld) nodes(id string) (bool, []string) {
	w.e.t.Helper()
	u := must(w.e.st.Access().User(w.e.ctx, id))
	return u.AllNodes, u.NodeIDs
}

func skippedOf(r *adminv1.SetUsersNodesResponse) map[string]string {
	out := map[string]string{}
	for _, s := range r.Skipped {
		out[s.UserId] = s.Reason
	}
	return out
}

func TestSetUsersNodesAddRemoveAndAll(t *testing.T) {
	w := newNodesWorld(t)
	e := w.e
	e.resetNotify()

	// add nl1: ann gets it; bob uses all nodes, cat and dan have it
	r := must(w.set(&adminv1.SetUsersNodesRequest{UserIds: w.everyone(), AddNodeIds: []string{"nod_nl1"}}))
	if want := map[string]string{w.bob: "all_nodes", w.cat: "unchanged", w.dan: "unchanged"}; !mapsEqual(skippedOf(r), want) || len(r.Users) != 4 {
		t.Fatalf("add: skipped %v, %d users", skippedOf(r), len(r.Users))
	}
	if all, list := w.nodes(w.ann); all || !slices.Equal(list, []string{"nod_de1", "nod_nl1"}) {
		t.Fatalf("ann after add: %v %v", all, list)
	}
	if all, list := w.nodes(w.bob); !all || len(list) != 0 {
		t.Fatalf("bob (all nodes) after add: %v %v", all, list)
	}
	if e.notify.n.Load() == 0 {
		t.Fatal("the nodes were not told about the new desired state")
	}

	// the same call again changes nobody and tells nobody
	e.resetNotify()
	r = must(w.set(&adminv1.SetUsersNodesRequest{UserIds: w.everyone(), AddNodeIds: []string{"nod_nl1"}}))
	if len(r.Skipped) != 4 || e.notify.n.Load() != 0 {
		t.Fatalf("repeat: skipped %v, notified %d", skippedOf(r), e.notify.n.Load())
	}

	// remove de1: ann and dan lose it; cat never had it; bob is on all nodes
	r = must(w.set(&adminv1.SetUsersNodesRequest{UserIds: w.everyone(), RemoveNodeIds: []string{"nod_de1"}}))
	if want := map[string]string{w.bob: "all_nodes", w.cat: "unchanged"}; !mapsEqual(skippedOf(r), want) {
		t.Fatalf("remove: skipped %v", skippedOf(r))
	}
	for _, id := range []string{w.ann, w.cat, w.dan} {
		if all, list := w.nodes(id); all || !slices.Equal(list, []string{"nod_nl1"}) {
			t.Fatalf("%s after remove: %v %v", id, all, list)
		}
	}

	// the last node of a list is not taken out: a person with no node gets nothing
	r = must(w.set(&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, RemoveNodeIds: []string{"nod_nl1"}}))
	if want := map[string]string{w.ann: "last_node"}; !mapsEqual(skippedOf(r), want) {
		t.Fatalf("last node: skipped %v", skippedOf(r))
	}
	if _, list := w.nodes(w.ann); !slices.Equal(list, []string{"nod_nl1"}) {
		t.Fatalf("ann lost her last node: %v", list)
	}

	// all keeps the own list; switching it off again gives the list back
	r = must(w.set(&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann, w.bob}, All: true}))
	if want := map[string]string{w.bob: "unchanged"}; !mapsEqual(skippedOf(r), want) {
		t.Fatalf("all: skipped %v", skippedOf(r))
	}
	if all, list := w.nodes(w.ann); !all || !slices.Equal(list, []string{"nod_nl1"}) {
		t.Fatalf("ann after all: %v %v", all, list)
	}
	if got := must(e.s.UpdateUser(e.ctx, req(&adminv1.UpdateUserRequest{UserId: w.ann, Nodes: &adminv1.NodeSelection{NodeIds: []string{"nod_nl1"}}}))).Msg.User; got.Nodes.All || !slices.Equal(got.Nodes.NodeIds, []string{"nod_nl1"}) {
		t.Fatalf("ann with all switched off: %v", got.Nodes)
	}

	// every call that was let through is audited, with the mode and the nodes
	var rows int
	for _, a := range must(e.st.ListAudit(e.ctx, "", 0, 100)) {
		if a.Action == "users_nodes_set" {
			rows++
			if !strings.Contains(a.Params, `"mode"`) || strings.Contains(a.Params, "token") {
				t.Errorf("audit params: %s", a.Params)
			}
		}
	}
	if rows != 5 {
		t.Fatalf("%d audit rows, want 5 (one per call)", rows)
	}
}

func TestSetUsersNodesRefusals(t *testing.T) {
	w := newNodesWorld(t)
	e := w.e
	tooMany := make([]string, maxUsersNodes+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("usr_%d", i)
	}
	for name, c := range map[string]struct {
		m    *adminv1.SetUsersNodesRequest
		code connect.Code
	}{
		"no people":           {&adminv1.SetUsersNodesRequest{All: true}, connect.CodeInvalidArgument},
		"too many people":     {&adminv1.SetUsersNodesRequest{UserIds: tooMany, All: true}, connect.CodeInvalidArgument},
		"nothing asked":       {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}}, connect.CodeInvalidArgument},
		"two things asked":    {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, All: true, AddNodeIds: []string{"nod_nl1"}}, connect.CodeInvalidArgument},
		"add and remove":      {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, AddNodeIds: []string{"nod_nl1"}, RemoveNodeIds: []string{"nod_de1"}}, connect.CodeInvalidArgument},
		"unknown person":      {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann, "usr_gone"}, All: true}, connect.CodeNotFound},
		"unknown node (add)":  {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, AddNodeIds: []string{"nod_gone"}}, connect.CodeNotFound},
		"unknown node (take)": {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, RemoveNodeIds: []string{"nod_gone"}}, connect.CodeNotFound},
		"retired node (add)":  {&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, AddNodeIds: []string{"nod_old"}}, connect.CodeFailedPrecondition},
	} {
		e.resetNotify()
		if _, err := w.set(c.m); err == nil || connect.CodeOf(err) != c.code {
			t.Errorf("%s: %v, want %v", name, err, c.code)
		}
	}
	if e.notify.n.Load() != 0 {
		t.Fatal("a refused call told the nodes")
	}
	for id, want := range map[string][]string{w.ann: {"nod_de1"}, w.cat: {"nod_nl1"}} {
		if _, list := w.nodes(id); !slices.Equal(list, want) {
			t.Fatalf("%s: a refused call wrote: %v", id, list)
		}
	}

	// a retired node can still be taken out of a list
	e.sql(`INSERT INTO user_node (user_id, node_id) VALUES (?, 'nod_old')`, w.ann)
	must(w.set(&adminv1.SetUsersNodesRequest{UserIds: []string{w.ann}, RemoveNodeIds: []string{"nod_old"}}))
	if _, list := w.nodes(w.ann); !slices.Equal(list, []string{"nod_de1"}) {
		t.Fatalf("ann after taking the retired node out: %v", list)
	}
}

// Only the people the call really changes count against a token's hourly limit; a call over it is refused whole.
func TestSetUsersNodesCountsOnlyChangedPeopleForATokenLimit(t *testing.T) {
	c := newCapEnv(t)
	c.e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	ids := c.users(12)
	for _, id := range ids { // everybody has their own list: de1
		c.e.sql(`UPDATE user SET all_nodes = 0 WHERE id = ?`, id)
		c.e.sql(`INSERT INTO user_node (user_id, node_id) VALUES (?, 'nod_de1')`, id)
	}
	id, api := c.token("ci", false)
	add := func(ids []string) error {
		_, err := api.SetUsersNodes(c.e.ctx, connect.NewRequest(&adminv1.SetUsersNodesRequest{UserIds: ids, AddNodeIds: []string{"nod_nl1"}}))
		return err
	}
	if err := add(ids); connect.CodeOf(err) != connect.CodeResourceExhausted || !strings.Contains(err.Error(), "token_user_change_limit") {
		t.Fatalf("12 people over a limit of 10: %v", err)
	}
	if c.remaining(id) != TokenUserChangeLimit {
		t.Fatalf("a refused call spent the budget: %d left", c.remaining(id))
	}
	if err := add(ids[:8]); err != nil {
		t.Fatal(err)
	}
	if c.remaining(id) != 2 {
		t.Fatalf("8 people changed, %d units left, want 2", c.remaining(id))
	}
	if err := add(ids[:8]); err != nil { // nothing to change: free
		t.Fatal(err)
	}
	if c.remaining(id) != 2 {
		t.Fatalf("a repeat spent the budget: %d left", c.remaining(id))
	}
	if err := add(ids); connect.CodeOf(err) != connect.CodeResourceExhausted { // four more would change
		t.Fatalf("4 more people over the 2 left: %v", err)
	}
	if err := add(ids[8:10]); err != nil {
		t.Fatal(err)
	}
	if rows := c.audits("users_nodes_set"); len(rows) != 3 {
		t.Fatalf("%d audit rows for the 3 calls that were let through", len(rows))
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
