//go:build !js

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestSQLiteProfileOrder(t *testing.T) {
	exerciseProfileOrder(t, openTemp(t))
}

func TestSQLiteProfileOrderPersists(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "order.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	execT(t, s, `INSERT INTO profile (id, name, protocol, settings_json, created_at, updated_at) VALUES
		('prf_a', 'a', 'hysteria2', '{}', 1, 1), ('prf_b', 'b', 'hysteria2', '{}', 1, 1)`)
	want := []string{"prf_b", "prf_a"}
	if err := s.SetProfileOrder(ctx, nil, want); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.ProfileOrder(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("reopened order = %v, %v, want %v", got, err, want)
	}
}
