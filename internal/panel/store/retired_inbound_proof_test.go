package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// retiredInboundProof runs the two rules the retire/deploy race and the bulk profile removal share, on either backend: a
// retired node takes no inbound, and an inbound left on a retired node never blocks or survives the deletion of its profile.
func retiredInboundProof(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := s.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	for _, q := range []string{
		`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_race', 'race', 'race.example.com', 'active', 1)`,
		`INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES ('prf_race', 'hysteria2', 'race', '{}', 1, 1)`,
	} {
		exec(q)
	}

	// Deploy, then retire: the inbound goes with the node.
	if err := s.Access().CreateInbound(ctx, AccessInbound{ID: "inb_race", ProfileID: "prf_race", NodeID: "nod_race", Enabled: true, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireNode(ctx, "nod_race", now); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM inbound WHERE id = 'inb_race'`); n != 0 {
		t.Fatalf("the retired node kept its inbound: %d", n)
	}
	// Retire, then deploy: the guard refuses the insert in the same transaction.
	if err := s.Access().CreateInbound(ctx, AccessInbound{ID: "inb_after", ProfileID: "prf_race", NodeID: "nod_race", Enabled: true, CreatedAt: now}); !errors.Is(err, ErrNodeRetired) {
		t.Fatalf("an inbound on a retired node = %v, want ErrNodeRetired", err)
	}
	if n := count(`SELECT count(*) FROM inbound WHERE id = 'inb_after'`); n != 0 {
		t.Fatalf("an inbound was written on a retired node: %d", n)
	}

	// A profile on two live nodes and one retired before the cleanup: deleting it from only one live node is refused, and
	// deleting it from both takes the stale retired row with it (with a tombstone, never counted as removed from a node).
	for _, q := range []string{
		`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_l1', 'l1', 'l1.example.com', 'active', 1)`,
		`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_l2', 'l2', 'l2.example.com', 'active', 1)`,
		`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_stale', 'stale', 'stale.example.com', 'active', 1)`,
		`INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES ('prf_bulk', 'hysteria2', 'bulk', '{}', 1, 1)`,
	} {
		exec(q)
	}
	for _, in := range []struct{ id, node string }{{"inb_l1", "nod_l1"}, {"inb_l2", "nod_l2"}, {"inb_stale", "nod_stale"}} {
		if err := s.Access().CreateInbound(ctx, AccessInbound{ID: in.id, ProfileID: "prf_bulk", NodeID: in.node, Enabled: true, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE node SET state = 'retired' WHERE id = 'nod_stale'`) // the row an older retirement left behind
	if _, err := s.Access().RemoveProfileInbounds(ctx, "prf_bulk", []string{"nod_l1"}, true, now, nil); !errors.Is(err, ErrAccessInUse) {
		t.Fatalf("deleting with a live node left out = %v, want ErrAccessInUse", err)
	}
	removed, err := s.Access().RemoveProfileInbounds(ctx, "prf_bulk", []string{"nod_l1", "nod_l2"}, true, now, nil)
	if err != nil || len(removed) != 2 {
		t.Fatalf("bulk delete = %d removed, %v; want 2, nil", len(removed), err)
	}
	if n := count(`SELECT count(*) FROM inbound WHERE profile_id = 'prf_bulk'`); n != 0 {
		t.Fatalf("inbounds left after the delete: %d", n)
	}
	if n := count(`SELECT count(*) FROM profile WHERE id = 'prf_bulk'`); n != 0 {
		t.Fatalf("profile left after the delete: %d", n)
	}
	if n := count(`SELECT count(*) FROM node_inbound_stats_tombstone WHERE inbound_id IN ('inb_l1', 'inb_l2', 'inb_stale')`); n != 3 {
		t.Fatalf("tombstones = %d, want 3", n)
	}
}
