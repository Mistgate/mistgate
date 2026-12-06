//go:build !js

package store

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestSQLiteNodeOrder(t *testing.T) {
	exerciseNodeOrder(t, openTemp(t))
}

func TestSQLiteNodeOrderPersists(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "order.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	execT(t, s, `INSERT INTO node (id, name, address, created_at) VALUES
		('nod_a', 'a', '203.0.113.10', 1), ('nod_b', 'b', '203.0.113.11', 1)`)
	want := []string{"nod_b", "nod_a"}
	if err := s.SetNodeOrder(ctx, nil, want); err != nil {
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
	if got, err := reopened.NodeOrder(ctx); err != nil || !slices.Equal(got, want) {
		t.Fatalf("reopened order = %v, %v, want %v", got, err, want)
	}
}
