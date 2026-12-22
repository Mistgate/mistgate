package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// exerciseGiveResolver: the mark "this node has to answer at its resolver's addresses always" is set once, only while one
// of the listed nodes is switched on, and no later call or edit moves it. It leaves nod_on and nod_off marked.
func exerciseGiveResolver(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, id := range []string{"nod_on", "nod_off", "nod_late", "nod_other", "nod_gone"} {
		exec(`INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'node.example.com', 'active', 1)`, id, id)
	}
	exec(`UPDATE node SET node_resolver = 1 WHERE id IN ('nod_on', 'nod_gone')`)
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
	give := func(ids ...string) (bool, error) { return s.GiveResolver(ctx, ids) }

	if !given("nod_off").IsZero() {
		t.Fatal("a new node has the mark")
	}
	if marked, err := give("nod_off"); marked || !errors.Is(err, ErrResolverOff) || errors.Is(err, ErrNotFound) || !given("nod_off").IsZero() {
		t.Fatalf("a switched-off node alone: marked=%v err=%v mark %v", marked, err, given("nod_off"))
	}
	// A retired node does not count as switched on.
	if marked, err := give("nod_off", "nod_gone"); marked || !errors.Is(err, ErrNotFound) || !given("nod_off").IsZero() {
		t.Fatalf("beside a retired node: marked=%v err=%v mark %v", marked, err, given("nod_off"))
	}
	before := time.Now().Add(-time.Minute)
	if marked, err := give("nod_off", "nod_on"); err != nil || !marked {
		t.Fatalf("beside a switched-on node: marked=%v %v", marked, err)
	}
	for _, id := range []string{"nod_off", "nod_on"} {
		if at := given(id); at.Before(before) {
			t.Fatalf("%s: the mark is %v, want now", id, at)
		}
	}

	exec(`UPDATE node SET resolver_given_unix = 5 WHERE id = 'nod_off'`) // an old mark, to see that nothing moves it
	first := time.Unix(5, 0)
	if marked, err := give("nod_off", "nod_off"); err != nil || marked || !given("nod_off").Equal(first) {
		t.Fatalf("a marked node again, none on: marked=%v %v, mark %v", marked, err, given("nod_off"))
	}

	// One node of several does not exist, one is retired: an error, and the others are marked all the same, because a
	// listed node is on (one that has its mark already).
	marked, err := give("nod_off", "nod_on", "nod_late", "nod_none", "nod_gone")
	if !marked || !errors.Is(err, ErrNotFound) {
		t.Fatalf("with unknown nodes: marked=%v err=%v", marked, err)
	}
	if given("nod_late").IsZero() || !given("nod_off").Equal(first) || !given("nod_gone").IsZero() {
		t.Fatalf("marks: late %v, off %v, retired %v", given("nod_late"), given("nod_off"), given("nod_gone"))
	}
	for _, id := range []string{"nod_none", "nod_gone"} {
		if marked, err := give("nod_off", id); marked || !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: marked=%v err=%v", id, marked, err)
		}
	}
	if marked, err := give(); err != nil || marked {
		t.Fatalf("no nodes: marked=%v err=%v", marked, err)
	}
	// A node that was marked and then retired is no success either.
	if err := s.RetireNode(ctx, "nod_late", time.Now()); err != nil {
		t.Fatal(err)
	}
	if marked, err := give("nod_late"); marked || !errors.Is(err, ErrNotFound) {
		t.Fatalf("marked, then retired: marked=%v err=%v", marked, err)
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

	// The agent's report gives the mark back to a switched-off node, once, and never to a retired one.
	if marked, err := s.RestoreResolverGiven(ctx, "nod_other"); err != nil || !marked || given("nod_other").IsZero() {
		t.Fatalf("restore: marked=%v err=%v", marked, err)
	}
	for _, id := range []string{"nod_other", "nod_gone", "nod_none"} {
		if marked, err := s.RestoreResolverGiven(ctx, id); err != nil || marked {
			t.Fatalf("restore %s: marked=%v err=%v", id, marked, err)
		}
	}
	if !given("nod_gone").IsZero() {
		t.Fatal("a retired node is marked")
	}
}
