package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// The node choice of many people (Access.SetUsersNodes) and the counts of who really gets a node (NodeShares, NodeAudience,
// NodeHeldAudience), on a store opened by open: SQLite (users_nodes_test.go) and D1 (d1_store_test.go).

func usersNodesStoreProof(t *testing.T, open func(*testing.T) *Store) {
	st := open(t)
	w := newEGWorld(t, st) // nodes de1, nl1, own1; groups family (own1 held back), friends, home
	ctx := context.Background()
	a := w.a

	// own sets the person's choice the way UpdateUser does: all_nodes off and the list given
	own := func(u AccessUser, nodes ...string) AccessUser {
		t.Helper()
		was := u
		u.AllNodes, u.NodeIDs = false, nodes
		if err := a.UpdateUser(ctx, u, was, true, AccessGroupChange{}); err != nil {
			t.Fatal(err)
		}
		return u
	}
	ann := own(w.user("ann", "family"), "nod_de1")
	bob := w.user("bob", "family") // all nodes
	cat := own(w.user("cat", "friends"), "nod_nl1", "nod_own1")
	dan := own(w.user("dan", "friends"), "nod_de1", "nod_nl1")
	w.addExtra(cat.ID, "family") // cat is in family too, which holds own1 back; friends still gives it
	state := func(id string) (bool, []string) {
		t.Helper()
		u, err := a.User(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(u.NodeIDs)
		return u.AllNodes, u.NodeIDs
	}
	ids := []string{ann.ID, bob.ID, cat.ID, dan.ID}

	// who really gets a node: a group of theirs receives it and (all nodes or it is in their list)
	people := func(node string) (int, int) {
		t.Helper()
		shares, err := st.NodeShares(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return shares[node].People, shares[node].Held
	}
	for node, want := range map[string][2]int{
		"nod_de1":  {3, 1}, // ann, bob, dan get it; cat's list lacks it
		"nod_nl1":  {3, 1}, // bob, cat, dan; ann's list lacks it
		"nod_own1": {1, 1}, // only through friends: cat has it; dan lacks it; family holds it back for ann and bob
	} {
		if got, held := people(node); got != want[0] || held != want[1] {
			t.Errorf("%s: %d get it and %d are held back, want %d and %d", node, got, held, want[0], want[1])
		}
	}
	held, err := a.NodeHeldAudience(ctx, "nod_nl1")
	if err != nil || len(held) != 1 || !slices.Equal(held[ann.ID], []string{"grp_family"}) {
		t.Errorf("held audience of nl1: %v, %v", held, err)
	}
	audience, err := a.NodeAudience(ctx, "nod_nl1")
	if err != nil || len(audience) != 3 || audience[ann.ID] != nil {
		t.Errorf("audience of nl1: %v, %v", audience, err)
	}

	// add: only people who do not use all nodes
	if err := a.SetUsersNodes(ctx, ids, false, []string{"nod_nl1"}, nil); err != nil {
		t.Fatal(err)
	}
	if all, list := state(ann.ID); all || !slices.Equal(list, []string{"nod_de1", "nod_nl1"}) {
		t.Errorf("ann after add: %v %v", all, list)
	}
	if all, list := state(bob.ID); !all || len(list) != 0 {
		t.Errorf("bob after add: %v %v", all, list)
	}
	if err := a.SetUsersNodes(ctx, ids, false, []string{"nod_nl1"}, nil); err != nil { // adding twice is the same
		t.Fatal(err)
	}
	if _, list := state(ann.ID); !slices.Equal(list, []string{"nod_de1", "nod_nl1"}) {
		t.Errorf("ann after a second add: %v", list)
	}
	if got, held := people("nod_nl1"); got != 4 || held != 0 {
		t.Errorf("nl1 after the add: %d, %d", got, held)
	}

	// an unknown or retired node writes nothing
	for _, node := range []string{"nod_gone"} {
		if err := a.SetUsersNodes(ctx, ids, false, []string{"nod_de1", node}, nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("add %s: %v", node, err)
		}
	}
	relayExec(t, st, `UPDATE node SET state = 'retired' WHERE id = 'nod_own1'`)
	if err := a.SetUsersNodes(ctx, ids, false, []string{"nod_own1"}, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("add a retired node: %v", err)
	}
	if _, list := state(dan.ID); !slices.Equal(list, []string{"nod_de1", "nod_nl1"}) {
		t.Errorf("dan after refused adds: %v", list)
	}

	// remove: only from lists; a retired node can come out
	if err := a.SetUsersNodes(ctx, ids, false, nil, []string{"nod_de1", "nod_own1"}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]string{ann.ID: {"nod_nl1"}, cat.ID: {"nod_nl1"}, dan.ID: {"nod_nl1"}} {
		if all, list := state(id); all || !slices.Equal(list, want) {
			t.Errorf("%s after remove: %v %v", id, all, list)
		}
	}
	if all, _ := state(bob.ID); !all {
		t.Error("bob lost all nodes by a remove")
	}
	// a retired node is nobody's, whoever still has it in a list
	if got, held := people("nod_own1"); got != 0 || held != 0 {
		t.Errorf("retired own1: %d get it and %d are held back, want 0 and 0", got, held)
	}
	// a removal that would empty a list leaves it, checked in the write itself: the handler's earlier read may be stale when two
	// removals (de1 and nl1 from [de1, nl1]) run at once
	if err := a.SetUsersNodes(ctx, ids, false, nil, []string{"nod_nl1"}); err != nil {
		t.Fatal(err)
	}
	if _, list := state(ann.ID); !slices.Equal(list, []string{"nod_nl1"}) {
		t.Errorf("ann's last node was removed: %v", list)
	}

	// all: switched on, the list stays; a second time changes nothing
	for range 2 {
		if err := a.SetUsersNodes(ctx, ids, true, nil, nil); err != nil {
			t.Fatal(err)
		}
		if all, list := state(ann.ID); !all || !slices.Equal(list, []string{"nod_nl1"}) {
			t.Errorf("ann after all: %v %v", all, list)
		}
	}
	// and an update that switches it off again gets the list back
	was, err := a.User(ctx, ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := was
	next.AllNodes = false
	if err := a.UpdateUser(ctx, next, was, false, AccessGroupChange{}); err != nil {
		t.Fatal(err)
	}
	if all, list := state(ann.ID); all || !slices.Equal(list, []string{"nod_nl1"}) {
		t.Errorf("ann with all switched off: %v %v", all, list)
	}
	// nothing asked is nothing done
	if err := a.SetUsersNodes(ctx, ids, false, nil, nil); err != nil {
		t.Fatal(err)
	}
}
