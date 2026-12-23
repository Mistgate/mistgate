//go:build !js

package store

import (
	"context"
	"testing"
	"time"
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

func TestGiveResolver(t *testing.T) {
	s := openTemp(t)
	exerciseGiveResolver(t, s)

	// With every node marked nothing is written: the one writer connection is taken, and the call still answers.
	tx, err := s.W.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if marked, err := s.GiveResolver(ctx, []string{"nod_on", "nod_off"}); err != nil || marked {
		t.Fatalf("all marked, the writer busy: marked=%v err=%v", marked, err)
	}
}

func TestNodeResolverState(t *testing.T) {
	exerciseNodeResolverState(t, openTemp(t))
}

// 00183: a database from before it (an old backup too) comes up with no node marked.
func TestNodeResolverGivenMigrationLeavesEveryNodeUnmarked(t *testing.T) {
	ctx := context.Background()
	s, p := openProvider(t)
	if _, err := p.UpTo(ctx, 182); err != nil {
		t.Fatalf("up to 182: %v", err)
	}
	execT(t, s, `INSERT INTO node (id, name, address, state, created_at, node_resolver) VALUES ('nod_de1', 'de1', 'de1.example.com', 'active', 1, 1)`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up through the migration: %v", err)
	}
	if n, err := s.Node(ctx, "nod_de1"); err != nil || !n.ResolverGivenAt.IsZero() || !n.NodeResolver {
		t.Fatalf("after the migration: mark %v, switch %v (%v)", n.ResolverGivenAt, n.NodeResolver, err)
	}
	if _, err := p.DownTo(ctx, 182); err != nil {
		t.Fatalf("down to 182: %v", err)
	}
	if _, err := s.W.ExecContext(ctx, `SELECT resolver_given_unix FROM node`); err == nil {
		t.Fatal("the column is left after rolling back the migration")
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}
