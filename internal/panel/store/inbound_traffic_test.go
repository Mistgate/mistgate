package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// inboundTrafficProof runs on SQLite and on D1: the per-server running total grows with each report, a replayed report adds
// nothing, a delta for an unknown or deleted server is dropped without a row, and deleting a server takes its total along.
func inboundTrafficProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: "prf_it", Protocol: "awg", Name: "it-profile", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	nodes := map[string]string{} // node name -> id
	for _, name := range []string{"it-a", "it-b"} {
		node, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_" + name, Name: name, Address: "example.com"}, "", []byte(name+"-token"), "adm_test", now, now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		nodes[name] = node.ID
		if err := st.Access().CreateInbound(ctx, AccessInbound{ID: "inb_" + name, ProfileID: "prf_it", NodeID: node.ID, Enabled: true, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.NodeHello(ctx, node.ID, 1, HelloInfo{AgentVersion: "test", Instance: "it-instance"}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_it", Name: "it-group", ProfileIDs: []string{"prf_it"}, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO user (id, name, group_id, all_nodes, period_start, sub_token_hash, sub_token_enc, created_at)
			VALUES ('usr_it', 'it-user', 'grp_it', 1, ?, ?, ?, ?)`, []any{now.Unix(), []byte("it-sub"), []byte{1}, now.Unix()}},
		{`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES ('dev_it', 'usr_it', ?, 0, 0, ?)`,
			[]any{[]byte("it-hwid"), now.Unix()}},
		{`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at, profile_id, config_epoch)
			VALUES ('crd_it', 'dev_it', 'usr_it', 'awg', ?, '{}', ?, 'prf_it', 0)`, []any{[]byte{1}, now.Unix()}},
	} {
		if _, err := st.W.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	report := func(node string, seq uint64, up, down uint64, inbound string) FleetStatsOut {
		t.Helper()
		out, err := st.IngestStats(ctx, FleetStatsIn{NodeID: nodes[node], Instance: "it-instance", Seq: seq, Now: now, HourStart: now.Unix() / 3600 * 3600,
			Traffic: []FleetTraffic{{CredID: "crd_it", InboundID: inbound, Up: up, Down: down}}})
		if err != nil {
			t.Fatalf("IngestStats(%s, seq %d) = %v", node, seq, err)
		}
		return out
	}
	totals := func() []InboundTraffic {
		t.Helper()
		got, err := st.InboundTrafficTotals(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	rows := func() int {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM inbound_traffic`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := totals(); len(got) != 0 {
		t.Fatalf("totals before any report = %+v", got)
	}

	report("it-a", 1, 40, 60, "inb_it-a")
	report("it-a", 2, 1, 2, "inb_it-a")
	report("it-a", 3, 5, 5, "inb_unknown") // a server this node does not have: dropped, no orphan row
	report("it-b", 1, 7, 8, "inb_it-b")
	want := []InboundTraffic{
		{Node: "it-a", Profile: "it-profile", Protocol: "awg", BytesUp: 41, BytesDown: 62},
		{Node: "it-b", Profile: "it-profile", Protocol: "awg", BytesUp: 7, BytesDown: 8},
	}
	if got := totals(); !reflect.DeepEqual(got, want) || rows() != 2 {
		t.Fatalf("totals after reports = %+v (%d rows), want %+v", got, rows(), want)
	}

	// The same report again (a node replays its outbox after a lost acknowledgement): the sequence guard keeps the total.
	if out := report("it-a", 2, 1, 2, "inb_it-a"); !out.Duplicate {
		t.Fatalf("a replayed report was applied: %+v", out)
	}
	if got := totals(); !reflect.DeepEqual(got, want) {
		t.Fatalf("totals after a replay = %+v, want %+v", got, want)
	}

	// Deleting a server removes its total; a late delta from the node for it is still booked for the person, not for the server.
	if err := st.Access().DeleteInbound(ctx, "inb_it-a", now, nil); err != nil {
		t.Fatal(err)
	}
	if got := totals(); !reflect.DeepEqual(got, want[1:]) || rows() != 1 {
		t.Fatalf("totals after deleting a server = %+v (%d rows), want %+v", got, rows(), want[1:])
	}
	report("it-a", 4, 9, 9, "inb_it-a")
	if got := totals(); !reflect.DeepEqual(got, want[1:]) || rows() != 1 {
		t.Fatalf("totals after a late delta for the deleted server = %+v (%d rows), want %+v", got, rows(), want[1:])
	}
}
