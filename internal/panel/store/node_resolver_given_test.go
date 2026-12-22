package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// exerciseGiveResolver: the mark "this node's resolver address was given out" is set once, on a switched-off node too,
// and no later call or edit moves it. It leaves nod_on and nod_off marked.
func exerciseGiveResolver(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, id := range []string{"nod_on", "nod_off", "nod_other", "nod_gone"} {
		exec(`INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'node.example.com', 'active', 1)`, id, id)
	}
	exec(`UPDATE node SET node_resolver = 1 WHERE id = 'nod_on'`)
	if err := s.RetireNode(ctx, "nod_gone", time.Now()); err != nil {
		t.Fatal(err)
	}
	given := func(id string) time.Time {
		t.Helper()
		n, err := s.Node(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return n.ResolverGivenAt
	}

	if !given("nod_off").IsZero() {
		t.Fatal("a new node has the mark")
	}
	before := time.Now().Add(-time.Minute)
	if marked, err := s.GiveResolver(ctx, []string{"nod_off"}); err != nil || !marked {
		t.Fatalf("first mark of a switched-off node: marked=%v %v", marked, err)
	}
	if at := given("nod_off"); at.Before(before) {
		t.Fatalf("the mark is %v, want now", at)
	}

	exec(`UPDATE node SET resolver_given_unix = 5 WHERE id = 'nod_off'`) // an old mark, to see that nothing moves it
	first := time.Unix(5, 0)
	if marked, err := s.GiveResolver(ctx, []string{"nod_off", "nod_off"}); err != nil || marked || !given("nod_off").Equal(first) {
		t.Fatalf("the same node again: marked=%v %v, mark %v", marked, err, given("nod_off"))
	}

	// One node of several does not exist, one is retired: an error, and the others are marked all the same.
	marked, err := s.GiveResolver(ctx, []string{"nod_off", "nod_on", "nod_none", "nod_gone"})
	if !marked || !errors.Is(err, ErrNotFound) {
		t.Fatalf("with unknown nodes: marked=%v err=%v", marked, err)
	}
	if given("nod_on").IsZero() || !given("nod_off").Equal(first) || !given("nod_gone").IsZero() {
		t.Fatalf("marks: on %v, off %v, retired %v", given("nod_on"), given("nod_off"), given("nod_gone"))
	}
	for _, id := range []string{"nod_none", "nod_gone"} {
		if marked, err := s.GiveResolver(ctx, []string{"nod_off", id}); marked || !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: marked=%v err=%v", id, marked, err)
		}
	}
	if marked, err := s.GiveResolver(ctx, nil); err != nil || marked {
		t.Fatalf("no nodes: marked=%v err=%v", marked, err)
	}

	on, off, notes := true, false, "x"
	for _, p := range []NodePatch{{NodeResolver: &on}, {NodeResolver: &off}, {Notes: &notes}} {
		if n, err := s.UpdateNode(ctx, "nod_off", p); err != nil || !n.ResolverGivenAt.Equal(first) {
			t.Fatalf("after %+v the mark is %v (%v)", p, n.ResolverGivenAt, err)
		}
	}
	if !given("nod_other").IsZero() {
		t.Fatal("a node nobody named is marked")
	}
}
