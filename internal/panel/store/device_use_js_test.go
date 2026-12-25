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

	// Bytes sent to a device are not its use, and an open session is written again only after the hour is over.
	in := f.statsIn(1, 0, FleetLive{})
	in.Seq, in.Now, in.UsedAt, in.HourStart = 4, later.Add(time.Minute), later.Add(time.Minute), later.Unix()/3600*3600
	in.Traffic[0].Up = 0
	if _, err := f.st.IngestStats(ctx, in); err != nil {
		t.Fatal(err)
	}
	check(later, later, time.Time{})
	hour := later.Add(time.Hour)
	send(5, hour)
	check(hour, later, time.Time{})
	send(6, hour.Add(time.Second))
	check(hour.Add(time.Second), hour.Add(time.Second), time.Time{})
}

// The parking rule and the trust in a node (device_park_test.go) as D1 runs them.
func TestD1LimitsParkIdleDevices(t *testing.T) {
	f := newShapeFixtureFor(t, "nod_shape", "vless")
	ctx := context.Background()
	f.seedUsers(t, 2)
	exec := func(q string) {
		t.Helper()
		if _, err := f.st.W.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	const one, two = "'dev_00000000000000000000000001'", "'dev_00000000000000000000000002'"
	exec(`INSERT INTO user_group_profile (group_id, profile_id) VALUES ('grp_shape', 'prf_shape')`)
	exec(`UPDATE user SET all_nodes = 0, device_limit = 1`)
	exec(`INSERT INTO user_node (user_id, node_id) VALUES ('usr_00000000000000000000000001', 'nod_shape')`)
	exec(`UPDATE device SET created_at = 1, user_id = 'usr_00000000000000000000000001'`) // both devices are the first person's
	exec(`UPDATE device_credential SET user_id = 'usr_00000000000000000000000001', profile_id = NULL`)
	exec(`INSERT INTO setting (k, v) VALUES ('link_device_limit', 'enforce') ON CONFLICT (k) DO UPDATE SET v = excluded.v`)
	exec(`UPDATE inbound SET enabled_at = 0`)
	if _, _, err := f.st.NodeHello(ctx, f.nodeID, 1, HelloInfo{AgentVersion: "test", Instance: "shape-instance"}, f.now); err != nil {
		t.Fatal(err)
	}
	report := func(seq uint64, now time.Time, returned bool) {
		t.Helper()
		in := f.statsIn(1, 1, FleetLive{})
		in.Seq, in.Now, in.UsedAt, in.HourStart = seq, now, now, now.Unix()/3600*3600
		if out, err := f.st.IngestStats(ctx, in); err != nil || out.Returned != returned {
			t.Fatalf("batch %d: %+v, %v", seq, out, err)
		}
	}
	park := func(now time.Time, changed, keys int) {
		t.Helper()
		n, err := f.st.Access().ParkIdleDevices(ctx, now)
		if err != nil || n != changed {
			t.Fatalf("changed %d devices, want %d (%v)", n, changed, err)
		}
		if creds, err := f.st.Access().DesiredCreds(ctx, f.nodeID); err != nil || len(creds) != keys {
			t.Fatalf("the node gets %d keys, want %d (%v)", len(creds), keys, err)
		}
	}
	report(1, f.now, true) // the first report ever: the first device returns, the node is not believed yet
	park(f.now, 0, 2)
	day := f.now.Add(24 * time.Hour)
	exec(`UPDATE node SET stats_at = stats_at + 86390 WHERE id = 'nod_shape'`) // heard all day
	report(2, day, false)
	park(day, 1, 1)
	park(day, 0, 1)
	exec(`UPDATE device SET revoked_at = 1 WHERE id = ` + one)
	exec(`UPDATE device_credential SET revoked_at = 1 WHERE device_id = ` + one)
	park(day, 1, 1)
	var parked int64
	if err := f.st.R.QueryRowContext(ctx, `SELECT parked_at FROM device WHERE id = `+two).Scan(&parked); err != nil || parked != 0 {
		t.Fatalf("the device with a free place is parked at %d (%v)", parked, err)
	}
}

// The time as a parameter (device_idle_edge_test.go) as D1 binds it.
func TestD1LimitsIdleEdge(t *testing.T) { checkIdleEdge(t, openD1Store(t), nil) }
