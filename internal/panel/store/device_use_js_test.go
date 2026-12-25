//go:build js && wasm

package store

import (
	"context"
	"testing"
	"time"
)

// The use of a device (device_use_test.go) through the statements as D1 runs them; the name puts it in the run over a local
// workerd too.
func TestD1LimitsDeviceUse(t *testing.T) {
	f := newShapeFixtureFor(t, "nod_shape", "vless")
	ctx := context.Background()
	f.seedUsers(t, 3)
	for _, q := range []string{
		`INSERT INTO user_group_profile (group_id, profile_id) VALUES ('grp_shape', 'prf_shape')`,
		`UPDATE user SET all_nodes = 1`,
	} {
		if _, err := f.st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := f.st.NodeHello(ctx, f.nodeID, 1, HelloInfo{AgentVersion: "test", Instance: "shape-instance"}, f.now); err != nil {
		t.Fatal(err)
	}
	// The first person has traffic and a session, the second a session only, the third nothing.
	send := func(seq uint64, now time.Time) {
		t.Helper()
		in := f.statsIn(1, 2, FleetLive{})
		in.Seq, in.Now, in.UsedAt, in.HourStart = seq, now, now, now.Unix()/3600*3600
		if out, err := f.st.IngestStats(ctx, in); err != nil || out.Duplicate || out.Skipped+out.OffNode != 0 {
			t.Fatalf("batch %d: %+v, %v", seq, out, err)
		}
	}
	check := func(want ...time.Time) {
		t.Helper()
		for i, w := range want {
			var got int64
			if err := f.st.R.QueryRowContext(ctx, `SELECT last_connected_at FROM device WHERE id = 'dev_' || printf('%026d', ?)`, i+1).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != unixOrZero(w) {
				t.Errorf("device %d: last_connected_at = %d, want %d", i+1, got, unixOrZero(w))
			}
		}
	}
	minute, later := f.now.Add(time.Minute), f.now.AddDate(0, 0, 40)
	send(1, f.now)
	check(f.now, f.now, time.Time{})
	send(2, minute)
	check(minute, f.now, time.Time{})
	send(3, later)
	check(later, later, time.Time{})
}
