//go:build !js

package store

import (
	"context"
	"testing"
	"time"
)

// Retiring a node removes its inbounds: a retired node applies nothing, and a row left behind would keep the profile from ever
// being deleted. A tombstone keeps the stats identity a deleted inbound gets.
func TestRetireNodeDeletesItsInbounds(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	node, inboundID := fixtureInbound(t, s, "retire_inbounds")

	if err := s.RetireNode(ctx, node, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n := countT(t, s, `SELECT count(*) FROM inbound WHERE node_id = ?`, node); n != 0 {
		t.Fatalf("the retired node kept %d inbound(s)", n)
	}
	if n := countT(t, s, `SELECT count(*) FROM node_inbound_stats_tombstone WHERE node_id = ? AND inbound_id = ?`, node, inboundID); n != 1 {
		t.Fatalf("tombstones = %d, want 1", n)
	}
}

// A row an older panel left behind (the node retired, the inbound still there) does not block the profile: the deletion
// cleans it and its profile together.
func TestDeleteProfileCleansAnInboundLeftOnARetiredNode(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	node, inboundID := fixtureInbound(t, s, "stale_retired")
	execT(t, s, `UPDATE node SET state = 'retired' WHERE id = ?`, node)

	if err := s.Access().DeleteProfile(ctx, "prf_stale_retired", time.Now()); err != nil {
		t.Fatalf("a stale inbound on a retired node blocked the delete: %v", err)
	}
	if n := countT(t, s, `SELECT count(*) FROM inbound WHERE id = ?`, inboundID); n != 0 {
		t.Fatalf("inbound left: %d", n)
	}
	if n := countT(t, s, `SELECT count(*) FROM profile WHERE id = 'prf_stale_retired'`); n != 0 {
		t.Fatalf("profile left: %d", n)
	}
	if n := countT(t, s, `SELECT count(*) FROM node_inbound_stats_tombstone WHERE inbound_id = ?`, inboundID); n != 1 {
		t.Fatalf("tombstones = %d, want 1", n)
	}
}

func TestRetiredInboundProofSQLite(t *testing.T) {
	retiredInboundProof(t, openTemp(t))
}
