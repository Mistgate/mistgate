//go:build !js

package store

import (
	"context"
	"testing"
)

// 00182: every node, the existing ones and the new ones, has the node resolver off; the switch is a patch like the others.
func TestNodeResolverMigrationLeavesEveryNodeOff(t *testing.T) {
	ctx := context.Background()
	s, p := openProvider(t)
	if _, err := p.UpTo(ctx, 180); err != nil {
		t.Fatalf("up to 180: %v", err)
	}
	execT(t, s, `INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_de1', 'de1', 'de1.example.com', 'active', 1)`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up through the node resolver migration: %v", err)
	}
	n, err := s.Node(ctx, "nod_de1")
	if err != nil {
		t.Fatal(err)
	}
	if n.NodeResolver {
		t.Fatal("the migration switched the resolver on for an existing node")
	}
	if _, err := s.W.ExecContext(ctx, `UPDATE node SET node_resolver = 2 WHERE id = 'nod_de1'`); err == nil {
		t.Fatal("the column accepts a value other than 0 and 1")
	}
	if n, err = s.UpdateNode(ctx, "nod_de1", NodePatch{NodeResolver: ptrTo(true)}); err != nil || !n.NodeResolver {
		t.Fatalf("switch on: %v, %v", n.NodeResolver, err)
	}
	if n, err = s.UpdateNode(ctx, "nod_de1", NodePatch{Notes: ptrTo("x")}); err != nil || !n.NodeResolver {
		t.Fatalf("another patch changed the switch: %v, %v", n.NodeResolver, err)
	}
	if n, err = s.UpdateNode(ctx, "nod_de1", NodePatch{NodeResolver: ptrTo(false)}); err != nil || n.NodeResolver {
		t.Fatalf("switch off: %v, %v", n.NodeResolver, err)
	}
	if _, err := p.DownTo(ctx, 180); err != nil {
		t.Fatalf("down to 180: %v", err)
	}
	if _, err := s.W.ExecContext(ctx, `SELECT node_resolver FROM node`); err == nil {
		t.Fatal("the column is left after rolling back the migration")
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
