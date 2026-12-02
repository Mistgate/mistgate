package store

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// legFamilyWant is the family a relay's leg is on, written down once more for the tests: a pinned leg gives its own, "auto" the
// column.
func legFamilyWant(leg, column string) string {
	switch leg {
	case RelayLegIPv6:
		return RelayFamily6
	case RelayLegIPv4:
		return RelayFamily4
	}
	return column
}

// relayActiveLegProof runs on SQLite and on D1 (relay_active_leg_test.go and d1_store_test.go): the column active_leg follows the
// owner's leg, a move of the panel is one conditional statement, and the owner's option leg_return is stored and changes no forward.
func relayActiveLegProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	relayFixture(t, st)

	// a new relay: IPv6 only when the owner pinned it, the option off unless asked
	for i, tc := range []struct {
		leg, family, inbound, via string
		ret                       bool
	}{
		{"", RelayFamily4, "inb_de1_hy", "nod_fi1", false},
		{RelayLegAuto, RelayFamily4, "inb_de1_vl", "nod_fi1", false},
		{RelayLegIPv4, RelayFamily4, "inb_nl1_hy", "nod_fi1", false},
		{RelayLegIPv6, RelayFamily6, "inb_nl1_hy2", "nod_fi1", false},
		{RelayLegAuto, RelayFamily4, "inb_de1_hy", "nod_nl1", true},
	} {
		id := "rly_new" + string(rune('0'+i))
		if err := st.CreateRelay(ctx, Relay{ID: id, InboundID: tc.inbound, ViaNodeID: tc.via, Network: "udp", Port: uint16(8000 + i), Leg: tc.leg, LegReturn: tc.ret}, now); err != nil {
			t.Fatalf("create %q: %v", tc.leg, err)
		}
		l := mustRelay(t, st, id)
		if wantMoved := tc.family == RelayFamily6; l.ActiveLeg != tc.family || l.ActiveFamily() != tc.family || l.LegReturn != tc.ret || l.LegMovedAt.IsZero() == wantMoved || (wantMoved && !l.LegMovedAt.Equal(now)) {
			t.Fatalf("created with leg %q = active_leg %q, family %q, return %v, moved at %v; want %q, return %v, a move time only on IPv6 (now)", tc.leg, l.ActiveLeg, l.ActiveFamily(), l.LegReturn, l.LegMovedAt, tc.family, tc.ret)
		}
	}

	// A forward that stands (what the agent reported), and the raw columns of the case: the table below sets leg and active_leg
	// directly, also the pairs the code itself never writes (a pinned leg whose column says the other family).
	const id = "rly_new0"
	reset := func(leg, column string) {
		t.Helper()
		relayExec(t, st, `UPDATE relay SET enabled = 1, leg = ?, active_leg = ?, state = 'active', last_error = 'x', to_ip = '192.0.2.10', applied_at = 100, leg_moved_at = 0, updated_at = 1 WHERE id = ?`, leg, column, id)
	}
	legs := []string{RelayLegAuto, RelayLegIPv4, RelayLegIPv6}
	families := []string{RelayFamily4, RelayFamily6}

	// ActiveFamily() and the family the SQL of UpdateRelay reads are one rule: switching the owner to "auto" keeps the family the
	// SQL found, and that is what ActiveFamily() says before it
	for _, leg := range legs {
		for _, column := range families {
			reset(leg, column)
			l := mustRelay(t, st, id)
			want := legFamilyWant(leg, column)
			if l.ActiveFamily() != want {
				t.Fatalf("leg %q, active_leg %q: ActiveFamily() = %q; want %q", leg, column, l.ActiveFamily(), want)
			}
			auto := RelayLegAuto
			if err := st.UpdateRelay(ctx, id, RelayPatch{Leg: &auto}, now); err != nil {
				t.Fatal(err)
			}
			if got := mustRelay(t, st, id); got.ActiveLeg != want || got.State != "active" {
				t.Fatalf("leg %q, active_leg %q switched to auto: active_leg %q, state %q; the family of the SQL is not ActiveFamily() %q", leg, column, got.ActiveLeg, got.State, want)
			}
		}
	}

	// every change of the owner's word, from both families: the forward is new (pending) only when the family changes
	for _, from := range legs {
		for _, column := range families {
			for _, to := range legs {
				reset(from, column)
				old := legFamilyWant(from, column)
				want := legFamilyWant(to, old) // "auto" keeps the family
				if err := st.UpdateRelay(ctx, id, RelayPatch{Leg: &to}, now.Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				l := mustRelay(t, st, id)
				name := from + "/" + column + " -> " + to
				if l.Leg != to || l.ActiveLeg != want || l.ActiveFamily() != want {
					t.Fatalf("%s: leg %q, active_leg %q, family %q; want family %q", name, l.Leg, l.ActiveLeg, l.ActiveFamily(), want)
				}
				if old != want {
					if l.State != "pending" || l.LastError != "" || l.ToIP != "" || !l.AppliedAt.IsZero() || !l.Enabled || !l.LegMovedAt.Equal(now.Add(time.Minute)) {
						t.Fatalf("%s moves the family and must reset the forward and note when: state %q, error %q, to %q, applied %v, on %v, moved at %v", name, l.State, l.LastError, l.ToIP, l.AppliedAt, l.Enabled, l.LegMovedAt)
					}
				} else if l.State != "active" || l.LastError != "x" || l.ToIP != "192.0.2.10" || l.AppliedAt.IsZero() || !l.LegMovedAt.IsZero() {
					t.Fatalf("%s keeps the family and must keep the forward and its move time: state %q, error %q, to %q, applied %v, moved at %v", name, l.State, l.LastError, l.ToIP, l.AppliedAt, l.LegMovedAt)
				}
			}
		}
	}

	// the option is the owner's and changes no forward
	reset(RelayLegAuto, RelayFamily6)
	on, off := true, false
	if err := st.UpdateRelay(ctx, id, RelayPatch{LegReturn: &on}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, id); !l.LegReturn || l.State != "active" || l.ActiveLeg != RelayFamily6 || l.Leg != RelayLegAuto || !l.LegMovedAt.IsZero() {
		t.Fatalf("leg_return on: %+v", l.Relay)
	}
	if err := st.UpdateRelay(ctx, id, RelayPatch{LegReturn: &off}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, id); l.LegReturn || l.State != "active" {
		t.Fatalf("leg_return off: %+v", l.Relay)
	}

	// MoveRelayLeg: one statement, the first caller wins
	reset(RelayLegAuto, RelayFamily4)
	moves := func(from, to string) bool {
		t.Helper()
		moved, err := st.MoveRelayLeg(ctx, id, from, to, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return moved
	}
	if !moves(RelayFamily4, RelayFamily6) {
		t.Fatal("an enabled auto relay on IPv4 did not move to IPv6")
	}
	if moves(RelayFamily4, RelayFamily6) {
		t.Fatal("the same move twice")
	}
	l := mustRelay(t, st, id)
	if l.ActiveLeg != RelayFamily6 || l.ActiveFamily() != RelayFamily6 || l.Leg != RelayLegAuto || l.State != "pending" || l.LastError != "" ||
		l.ToIP != "" || !l.AppliedAt.IsZero() || !l.UpdatedAt.Equal(now.Add(time.Hour)) || !l.LegMovedAt.Equal(now.Add(time.Hour)) || !l.Enabled {
		t.Fatalf("a moved relay: %+v", l.Relay)
	}
	if moves(RelayFamily4, RelayFamily6) || moves(RelayFamily6, RelayFamily6) || moves(RelayFamily4, "5") || moves(RelayFamily6, "") {
		t.Fatal("a move that is not from the family it is on to the other one went through")
	}
	if !moves(RelayFamily6, RelayFamily4) || mustRelay(t, st, id).ActiveFamily() != RelayFamily4 {
		t.Fatal("a move back to IPv4")
	}

	// it loses against what the owner or the panel changed meanwhile, and leaves the row as it is
	lost := func(what string, setup func()) {
		t.Helper()
		reset(RelayLegAuto, RelayFamily4)
		setup()
		before := mustRelay(t, st, id).Relay
		if moves(RelayFamily4, RelayFamily6) {
			t.Fatalf("a move went through against %s", what)
		}
		if after := mustRelay(t, st, id).Relay; after != before {
			t.Fatalf("a move that lost changed the row against %s:\n%+v\n%+v", what, before, after)
		}
	}
	lost("a leg pinned to IPv4", func() { relayExec(t, st, `UPDATE relay SET leg = 'ipv4' WHERE id = ?`, id) })
	lost("a leg pinned to IPv6", func() { relayExec(t, st, `UPDATE relay SET leg = 'ipv6' WHERE id = ?`, id) })
	lost("a disabled relay", func() { relayExec(t, st, `UPDATE relay SET enabled = 0 WHERE id = ?`, id) })
	lost("a relay already on IPv6", func() { relayExec(t, st, `UPDATE relay SET active_leg = '6' WHERE id = ?`, id) })
	if moved, err := st.MoveRelayLeg(ctx, "rly_missing", RelayFamily4, RelayFamily6, now); err != nil || moved {
		t.Fatalf("a relay that is not there: %v %v", moved, err)
	}

	// and when several callers read the same relay, exactly one of them moves it
	reset(RelayLegAuto, RelayFamily4)
	var wg sync.WaitGroup
	var won atomic.Int32
	for range 8 {
		wg.Go(func() {
			if moved, err := st.MoveRelayLeg(ctx, id, RelayFamily4, RelayFamily6, now.Add(2*time.Hour)); err == nil && moved {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d callers moved the relay; want 1", won.Load())
	}
}
