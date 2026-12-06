package store

import (
	"errors"
	"slices"
	"testing"
)

func exerciseProfileOrder(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	add := func(id string) {
		t.Helper()
		exec(`INSERT INTO profile (id, name, protocol, settings_json, created_at, updated_at) VALUES (?, ?, 'hysteria2', '{}', 1, 1)`, id, id)
	}
	set := func(previous, ordered []string, want error) {
		t.Helper()
		if err := s.SetProfileOrder(ctx, previous, ordered); !errors.Is(err, want) {
			t.Fatalf("SetProfileOrder(%v, %v) = %v, want %v", previous, ordered, err, want)
		}
	}
	check := func(want []string) {
		t.Helper()
		if got, err := s.ProfileOrder(ctx); err != nil || !slices.Equal(got, want) {
			t.Fatalf("ProfileOrder = %v, %v, want %v", got, err, want)
		}
	}
	add("prf_a")
	add("prf_b")
	a, b := []string{"prf_a", "prf_b"}, []string{"prf_b", "prf_a"}
	check(nil)
	set(nil, nil, nil)
	for _, invalidIDs := range [][]string{{"prf_a", "prf_a"}, {"prf_a", ""}} {
		set(invalidIDs, a, ErrInvalidProfileOrder)
		set(nil, invalidIDs, ErrInvalidProfileOrder)
	}
	set(nil, []string{"prf_a", "prf_unknown"}, ErrConflict)
	set(nil, a[:1], ErrConflict)
	check(nil)
	set(nil, a, nil)
	set(a, a, nil)
	exec(`UPDATE profile SET name = 'Renamed' WHERE id = 'prf_b'`)
	set(a, b, nil)
	set(a, a, ErrConflict)
	set(a, nil, ErrConflict)
	check(b)

	add("prf_c") // Membership changed since the editor opened.
	set(b, a, ErrConflict)
	check(b)
	c := []string{"prf_b", "prf_c", "prf_a"}
	set(b, c, nil)
	exec(`DELETE FROM profile WHERE id = 'prf_b'`)
	check(c) // The removed ID remains in the exact CAS snapshot.
	set(c, c, ErrConflict)
	set(c[1:], nil, ErrConflict)
	set(c, nil, nil)
	check(nil)
	if _, err := s.Setting(ctx, profileOrderKey); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset left a setting: %v", err)
	}
}
