package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func exerciseNodeOrder(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	add := func(id, state string) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.10', ?, 1)`, id, id, state); err != nil {
			t.Fatal(err)
		}
	}
	set := func(previous, ordered []string, want error) {
		t.Helper()
		if err := s.SetNodeOrder(ctx, previous, ordered); !errors.Is(err, want) {
			t.Fatalf("SetNodeOrder(%v, %v) = %v, want %v", previous, ordered, err, want)
		}
	}
	check := func(want []string) {
		t.Helper()
		if got, err := s.NodeOrder(ctx); err != nil || !slices.Equal(got, want) {
			t.Fatalf("NodeOrder = %v, %v, want %v", got, err, want)
		}
	}
	add("nod_a", "active")
	add("nod_b", "pending")
	add("nod_retired", "retired")
	check(nil)
	set(nil, nil, nil)
	set(nil, []string{"nod_a", "nod_a"}, ErrInvalidNodeOrder)
	set(nil, []string{"nod_a", ""}, ErrInvalidNodeOrder)
	set(nil, []string{"nod_a", "nod_unknown"}, ErrConflict)
	set(nil, []string{"nod_a", "nod_retired"}, ErrConflict)
	set(nil, []string{"nod_a"}, ErrConflict)
	check(nil)

	first := []string{"nod_b", "nod_a"}
	set(nil, first, nil)
	check(first)
	set(first, first, nil)
	second := []string{"nod_a", "nod_b"}
	set(first, second, nil)
	set(first, first, ErrConflict)
	set(first, nil, ErrConflict)
	check(second)

	add("nod_c", "pending")
	set(second, first, ErrConflict)
	check(second)
	third := []string{"nod_c", "nod_a", "nod_b"}
	set(second, third, nil)
	if _, err := s.W.ExecContext(ctx, `UPDATE node SET state = 'retired' WHERE id = 'nod_b'`); err != nil {
		t.Fatal(err)
	}
	check(third) // The retired ID remains part of the exact CAS snapshot.
	set(third, third, ErrConflict)
	set(third, nil, nil)
	check(nil)
	if _, err := s.Setting(ctx, nodeOrderKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset left a setting: %v", err)
	}
}
