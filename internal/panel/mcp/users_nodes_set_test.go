//go:build !js

package mcp

import (
	"slices"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// usersNodesWorld: the group "family" (grp_1) gives de1 and holds back nl1 (its disabled list); alice uses all nodes, n0 listed only nl1,
// n1 only de1 and n2 both.
func usersNodesWorld(e *testEnv) {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	e.w.groups["grp_1"].DisabledNodeIds = []string{nodeB}
	for id, nodes := range map[string][]string{"usr_alice": nil, "usr_n0": {nodeB}, "usr_n1": {nodeA}, "usr_n2": {nodeA, nodeB}} {
		u := e.w.users[id].User
		u.GroupId = "grp_1"
		u.Nodes = &adminv1.NodeSelection{All: nodes == nil, NodeIds: nodes}
	}
}

func factValues(facts []Fact, key string) []string {
	var out []string
	for _, f := range facts {
		if f.Key == key {
			out = append(out, f.Value)
		}
	}
	return out
}

func TestUsersNodesSetAddShowsRealGainsAndSkips(t *testing.T) {
	e := newTestEnv(t)
	tokenID, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)

	// de1 by its exact name, for everybody of the group
	p := planOf(t, s, "users_nodes_set", map[string]any{"group_id": "grp_1", "add_node_ids": []string{"de1"}, "reason": "new node"})
	if p.NeedsApproval {
		t.Fatalf("one changed person needs the owner: %v", p.Danger)
	}
	users := factValues(p.Facts, "users")
	if len(users) != 1 || users[0] != "n0: gets de1" {
		t.Fatalf("changed people: %q", users)
	}
	skipped := factValues(p.Facts, "users_skipped")
	slices.Sort(skipped)
	if want := []string{"alice: all_nodes", "n1: unchanged", "n2: unchanged"}; !slices.Equal(skipped, want) {
		t.Fatalf("skipped: %q, want %q", skipped, want)
	}
	if got := factValues(p.Facts, "nodes_gained"); len(got) != 1 || got[0] != "de1: 1 person" {
		t.Fatalf("nodes_gained: %q", got)
	}
	if len(factValues(p.Facts, "nodes_lost")) != 0 || len(factValues(p.Facts, "nodes_not_given")) != 0 {
		t.Fatalf("losses or not-given nodes in an add that only gains: %+v", p.Facts)
	}
	if len(e.w.usersNodesReq) != 0 {
		t.Fatal("planning wrote")
	}
	applyOf(t, s, "users_nodes_set", p.ConfirmToken)
	req := e.w.usersNodesReq[0]
	if !slices.Equal(req.AddNodeIds, []string{nodeA}) || len(req.RemoveNodeIds) != 0 || req.All || len(req.UserIds) != 4 {
		t.Fatalf("request: %+v", req)
	}
	if got := e.w.users["usr_n0"].User.Nodes.NodeIds; !slices.Equal(got, []string{nodeB, nodeA}) {
		t.Fatalf("n0 list: %v", got)
	}
	if used := e.userChanges[tokenID]; used != 1 {
		t.Fatalf("counted %d changes, want 1 (only the person who changed)", used)
	}
}

// A node the person's groups do not give is shown as such, never as a gain; and the same for taking it out of the list.
func TestUsersNodesSetNodeTheGroupsDoNotGiveIsNotAGain(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)

	p := planOf(t, s, "users_nodes_set", map[string]any{"user_ids": []string{"usr_n1", "usr_alice"}, "add_node_ids": []string{nodeB}})
	users := factValues(p.Facts, "users")
	if len(users) != 1 || users[0] != "n1: not given by their groups nl1" {
		t.Fatalf("changed people: %q", users)
	}
	if len(factValues(p.Facts, "nodes_gained")) != 0 {
		t.Fatalf("a node the groups do not give is a gain: %+v", p.Facts)
	}
	if got := factValues(p.Facts, "nodes_not_given"); len(got) != 1 || got[0] != "nl1: 1 person" {
		t.Fatalf("nodes_not_given: %q", got)
	}

	// taking de1 out: n2 loses it, n0 does not have it, n1 would be left with no node at all
	r := planOf(t, s, "users_nodes_set", map[string]any{"user_ids": []string{"usr_n0", "usr_n1", "usr_n2"}, "remove_node_ids": []string{nodeA}})
	if users = factValues(r.Facts, "users"); len(users) != 1 || users[0] != "n2: loses de1" {
		t.Fatalf("removal: %q", users)
	}
	skipped := factValues(r.Facts, "users_skipped")
	slices.Sort(skipped)
	if want := []string{"n0: unchanged", "n1: last_node"}; !slices.Equal(skipped, want) {
		t.Fatalf("removal skipped: %q, want %q", skipped, want)
	}
	if got := factValues(r.Facts, "nodes_lost"); len(got) != 1 || got[0] != "de1: 1 person" {
		t.Fatalf("nodes_lost: %q", got)
	}
	// nl1 comes out of n2's list: the groups did not give it, so nothing is lost
	r = planOf(t, s, "users_nodes_set", map[string]any{"user_ids": []string{"usr_n2"}, "remove_node_ids": []string{nodeB}})
	if users = factValues(r.Facts, "users"); len(users) != 1 || users[0] != "n2: not given by their groups nl1" || len(factValues(r.Facts, "nodes_lost")) != 0 {
		t.Fatalf("removal of a node the groups do not give: %q %+v", users, r.Facts)
	}
}

// all keeps the list: the plan counts as a gain what the groups give and the person's list lacks, and skips people who use all nodes.
func TestUsersNodesSetAllGainsWhatTheGroupsGive(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)

	p := planOf(t, s, "users_nodes_set", map[string]any{"group_id": "grp_1", "all": true})
	users := factValues(p.Facts, "users")
	slices.Sort(users)
	// n1 and n2 already have what their group gives (de1): the switch changes the row, nothing they receive now
	if want := []string{"n0: gets de1", "n1: gets nothing new now (the list is kept for later)", "n2: gets nothing new now (the list is kept for later)"}; !slices.Equal(users, want) {
		t.Fatalf("all: %q, want %q", users, want)
	}
	if got := factValues(p.Facts, "users_skipped"); len(got) != 1 || got[0] != "alice: unchanged" {
		t.Fatalf("skipped: %q", got)
	}
	applyOf(t, s, "users_nodes_set", p.ConfirmToken)
	if got := e.w.users["usr_n0"].User.Nodes; !got.All || !slices.Equal(got.NodeIds, []string{nodeB}) {
		t.Fatalf("n0 after all: %+v", got)
	}
}

func TestUsersNodesSetBeyondTheTokenBudgetWaitsForTheOwner(t *testing.T) {
	e := newTestEnv(t)
	id, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)
	e.userChanges[id] = 9

	p := planOf(t, s, "users_nodes_set", map[string]any{"group_id": "grp_1", "all": true}) // three people change: 9 + 3 > 10
	if !p.NeedsApproval || len(p.Danger) != 1 || p.Danger[0] != dangerUserChangeLimit || !hasBudgetFact(p.Facts, 9) {
		t.Fatalf("plan: %+v", p)
	}
	if got := applyError(t, s, "users_nodes_set", p.ConfirmToken); !strings.Contains(got, "waiting for the owner") {
		t.Fatalf("unapproved apply: %q", got)
	}
	approvePlan(t, e, p)
	applyOf(t, s, "users_nodes_set", p.ConfirmToken)
	if used := e.userChanges[id]; used != 9 {
		t.Fatalf("the approved plan spent the unattended budget: %d", used)
	}
}

func TestUsersNodesSetRefusesWhatItCannotMean(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)
	for name, args := range map[string]map[string]any{
		"no people":            {"all": true},
		"two kinds of people":  {"all": true, "group_id": "grp_1", "user_ids": []string{"usr_n0"}},
		"no change":            {"group_id": "grp_1"},
		"two changes":          {"group_id": "grp_1", "all": true, "add_node_ids": []string{nodeA}},
		"unknown node":         {"group_id": "grp_1", "add_node_ids": []string{"nod_gone"}},
		"unknown group":        {"group_id": "grp_gone", "all": true},
		"unknown person":       {"user_ids": []string{"usr_gone"}, "all": true},
		"nothing would change": {"user_ids": []string{"usr_alice"}, "all": true},
	} {
		if out := mustFail(t, s, "users_nodes_set_plan", args); out == "" {
			t.Errorf("%s: no refusal", name)
		}
	}
	if len(e.w.usersNodesReq) != 0 {
		t.Fatal("the panel was asked")
	}
}

// node_sharing_set says how many people really get the node and how many a receiving group does not reach because of their list.
func TestNodeSharingSetPlanCountsPeopleHeldByTheirList(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileOperator)
	s := e.session(secret)
	usersNodesWorld(e)
	e.w.mu.Lock()
	e.w.groups["grp_1"].DisabledNodeIds = nil
	e.w.mu.Unlock()

	// nl1 goes to grp_1: alice (all) and n0, n2 (listed nl1) get it, n1 (only de1) is held back by the list
	p := planOf(t, s, "node_sharing_set", map[string]any{"node": nodeB, "mode": "listed", "group_ids": []string{"grp_1"}})
	if got := factValues(p.Facts, "people_receiving"); len(got) != 1 || !strings.HasPrefix(got[0], "3 people") {
		t.Fatalf("people_receiving: %q", got)
	}
	if got := factValues(p.Facts, "people_held_by_list"); len(got) != 1 || !strings.HasPrefix(got[0], "1 people") || !strings.Contains(got[0], "users_nodes_set_plan") {
		t.Fatalf("people_held_by_list: %q", got)
	}
}
