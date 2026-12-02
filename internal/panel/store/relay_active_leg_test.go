//go:build !js

package store

import (
	"context"
	"io/fs"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

func TestRelayActiveLegSQLite(t *testing.T) { relayActiveLegProof(t, openTemp(t)) }

// Migration 00164 up and down: a relay pinned to IPv6 is on '6' and every other relay on '4' (nothing moves by itself), the option
// is off and no relay has a move time; going back, a relay the panel moved to IPv6 stays on IPv6 by being pinned.
func TestRelayActiveLegMigration(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	relayFixture(t, st)
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, st.W, sub)
	if err != nil {
		t.Fatal(err)
	}
	// a: auto on IPv4, b: auto that the panel moved to IPv6 (with the option), c: pinned IPv6, d: pinned IPv4
	for i, r := range []Relay{{ID: "rly_a", InboundID: "inb_de1_hy"}, {ID: "rly_b", InboundID: "inb_de1_vl"}, {ID: "rly_c", InboundID: "inb_nl1_hy", Leg: RelayLegIPv6},
		{ID: "rly_d", InboundID: "inb_nl1_hy2", Leg: RelayLegIPv4}} {
		r.ViaNodeID, r.Network, r.Port = "nod_fi1", "udp", uint16(8000+i)
		if err := st.CreateRelay(ctx, r, now); err != nil {
			t.Fatal(err)
		}
	}
	relayExec(t, st, `UPDATE relay SET enabled = 1, active_leg = '6', leg_return = 1 WHERE id = 'rly_b'`)

	if _, err := provider.DownTo(ctx, 163); err != nil {
		t.Fatalf("down to the schema before the column: %v", err)
	}
	for _, c := range []string{"active_leg", "leg_return", "leg_moved_at"} {
		var n int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM pragma_table_info('relay') WHERE name = ?`, c).Scan(&n); err != nil || n != 0 {
			t.Fatalf("column %s after the down migration: %d %v", c, n, err)
		}
	}
	legOf := func(id string) (leg string) {
		t.Helper()
		if err := st.R.QueryRowContext(ctx, `SELECT leg FROM relay WHERE id = ?`, id).Scan(&leg); err != nil {
			t.Fatal(err)
		}
		return leg
	}
	for id, want := range map[string]string{"rly_a": RelayLegAuto, "rly_b": RelayLegIPv6, "rly_c": RelayLegIPv6, "rly_d": RelayLegIPv4} {
		if got := legOf(id); got != want {
			t.Errorf("after down: %s leg = %q; want %q", id, got, want)
		}
	}

	// up again over relays an older panel wrote
	relayExec(t, st, `INSERT INTO relay (id, inbound_id, via_node_id, network, port, leg, created_at, updated_at) VALUES ('rly_e', 'inb_nl1_hy', 'nod_nl1', 'udp', 9000, 'auto', 1, 1)`)
	if _, err := provider.UpTo(ctx, 164); err != nil {
		t.Fatalf("up: %v", err)
	}
	want := map[string]struct {
		leg, family string
		ret         bool
	}{
		"rly_a": {RelayLegAuto, RelayFamily4, false}, "rly_b": {RelayLegIPv6, RelayFamily6, false}, "rly_c": {RelayLegIPv6, RelayFamily6, false},
		"rly_d": {RelayLegIPv4, RelayFamily4, false}, "rly_e": {RelayLegAuto, RelayFamily4, false},
	}
	for id, w := range want {
		l := mustRelay(t, st, id)
		if l.Leg != w.leg || l.ActiveLeg != w.family || l.ActiveFamily() != w.family || l.LegReturn != w.ret || !l.LegMovedAt.IsZero() {
			t.Errorf("after up: %s = leg %q, active_leg %q, return %v, moved at %v; want %+v and no move time", id, l.Leg, l.ActiveLeg, l.LegReturn, l.LegMovedAt, w)
		}
	}
}
