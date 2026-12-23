package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// wireGuardTrafficProof runs on SQLite and on D1. Plain WireGuard is the "awg" plugin with the settings version "wg": its people
// and bytes are counted as "wg", while everything that compares a key with a server goes by the plugin. alice has both kinds of
// key on one node, bob only the WireGuard one.
func wireGuardTrafficProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	hour := now.Unix() / 3600 * 3600
	a := st.Access()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := st.W.ExecContext(ctx, q, args...)
		check(err)
	}
	node, err := st.CreateEnrollment(ctx, &NodeRow{ID: "nod_wt", Name: "wt", Address: "example.com"}, "", []byte("wt-token"), "adm_test", now, now.Add(time.Hour))
	check(err)
	for kind, settings := range map[string]string{"awg": `{"version":"3.1"}`, "wg": `{"version":"wg"}`} {
		check(a.CreateProfile(ctx, AccessProfile{ID: "prf_wt_" + kind, Protocol: "awg", Name: "wt-" + kind, SettingsJSON: settings, CreatedAt: now}))
		check(a.CreateInbound(ctx, AccessInbound{ID: "inb_wt_" + kind, ProfileID: "prf_wt_" + kind, NodeID: node.ID, Enabled: true, CreatedAt: now}))
	}
	_, _, err = st.NodeHello(ctx, node.ID, 1, HelloInfo{AgentVersion: "test", Instance: "wt-instance"}, now)
	check(err)
	check(a.CreateGroup(ctx, AccessGroup{ID: "grp_wt", Name: "wt", ProfileIDs: []string{"prf_wt_awg", "prf_wt_wg"}, CreatedAt: now}))
	for _, name := range []string{"alice", "bob"} {
		exec(`INSERT INTO user (id, name, group_id, all_nodes, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_wt', 1, ?, ?, ?, ?)`,
			"usr_wt_"+name, "wt-"+name, now.Unix(), []byte("wt-sub-"+name), []byte{1}, now.Unix())
	}
	for _, c := range []struct{ id, user, kind string }{{"alice_awg", "alice", "awg"}, {"alice_wg", "alice", "wg"}, {"bob_wg", "bob", "wg"}} {
		exec(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES (?, ?, ?, 0, 0, ?)`,
			"dev_wt_"+c.id, "usr_wt_"+c.user, []byte("wt-hwid-"+c.id), now.Unix())
		exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at, profile_id, config_epoch)
			VALUES (?, ?, ?, 'awg', ?, '{}', ?, ?, 0)`, "crd_wt_"+c.id, "dev_wt_"+c.id, "usr_wt_"+c.user, []byte{1}, now.Unix(), "prf_wt_"+c.kind)
	}
	session := func(cred, kind string) FleetSessionRef {
		return FleetSessionRef{CredID: "crd_wt_" + cred, InboundID: "inb_wt_" + kind, ConnectedAt: now.Add(-time.Minute)}
	}
	traffic := func(cred, kind string, up, down uint64) FleetTraffic {
		return FleetTraffic{CredID: "crd_wt_" + cred, InboundID: "inb_wt_" + kind, Up: up, Down: down}
	}
	ingest := func(when string, seq uint64, in FleetStatsIn) FleetStatsOut {
		t.Helper()
		in.NodeID, in.Instance, in.Session, in.Seq, in.Now, in.HourStart = node.ID, "wt-instance", 1, seq, now, hour
		out, err := st.IngestStats(ctx, in)
		if err != nil || out.Skipped != 0 || out.OffNode != 0 || out.Duplicate {
			t.Fatalf("%s: IngestStats() = %+v, %v; want every row booked", when, out, err)
		}
		return out
	}
	rows := func(q string, args ...any) map[string]int64 {
		t.Helper()
		r, err := st.R.QueryContext(ctx, q, args...)
		check(err)
		defer r.Close()
		got := map[string]int64{}
		for r.Next() {
			var k string
			var v int64
			check(r.Scan(&k, &v))
			got[k] = v
		}
		check(r.Err())
		return got
	}
	equal := func(what string, got, want map[string]int64) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}

	out := ingest("both kinds", 1, FleetStatsIn{
		Traffic:  []FleetTraffic{traffic("alice_awg", "awg", 10, 20), traffic("alice_wg", "wg", 100, 200), traffic("bob_wg", "wg", 1000, 2000)},
		Sessions: []FleetSessionRef{session("alice_awg", "awg"), session("alice_wg", "wg"), session("bob_wg", "wg")},
		Links:    []FleetLink{{CredID: "crd_wt_bob_wg", InboundID: "inb_wt_wg", Connects: 1}},

		PersonNetworks: []FleetPersonNetwork{{CredID: "crd_wt_bob_wg", InboundID: "inb_wt_wg", ASN: 64500, Connects: 1}},
	})
	for cred, shown := range map[string]string{"crd_wt_alice_awg": "awg", "crd_wt_alice_wg": "wg", "crd_wt_bob_wg": "wg"} {
		if ref := out.Refs[cred]; ref.Protocol != "awg" || ref.Shown != shown {
			t.Errorf("%s: protocol %q shown as %q, want the plugin awg shown as %s", cred, ref.Protocol, ref.Shown, shown)
		}
	}
	const buckets = `SELECT user_id || ' ' || protocol, bytes_up + bytes_down FROM traffic_bucket WHERE node_id = 'nod_wt'`
	equal("traffic of people", rows(buckets), map[string]int64{"usr_wt_alice awg": 30, "usr_wt_alice wg": 300, "usr_wt_bob wg": 3000})
	equal("traffic of the node", rows(`SELECT protocol, bytes_up + bytes_down FROM node_traffic_hour WHERE node_id = 'nod_wt'`), map[string]int64{"awg": 30, "wg": 3300})
	equal("peak people", rows(`SELECT protocol, peak_users FROM node_traffic_hour WHERE node_id = 'nod_wt'`), map[string]int64{"awg": 1, "wg": 2})
	equal("peak devices", rows(`SELECT protocol, peak_devices FROM node_traffic_hour WHERE node_id = 'nod_wt'`), map[string]int64{"awg": 1, "wg": 2})
	equal("use of people", rows(`SELECT id, used_bytes FROM user WHERE id LIKE 'usr_wt_%'`), map[string]int64{"usr_wt_alice": 330, "usr_wt_bob": 3000})
	equal("connections", rows(`SELECT user_id, sum(connects) FROM link_hour WHERE user_id != '' AND inbound_id = 'inb_wt_wg' GROUP BY user_id`), map[string]int64{"usr_wt_bob": 1})
	seen := now.Add(-time.Minute).Unix()
	equal("last seen", rows(`SELECT id, last_seen_at FROM device WHERE id LIKE 'dev_wt_%'`),
		map[string]int64{"dev_wt_alice_awg": seen, "dev_wt_alice_wg": seen, "dev_wt_bob_wg": seen})
	if got, err := st.FleetNodeProtocols(ctx); err != nil || !reflect.DeepEqual(got[node.ID], []string{"awg", "wg"}) {
		t.Errorf("FleetNodeProtocols = %v, %v, want awg and wg", got[node.ID], err)
	}
	// the caller looks these up among the plugins
	if got, err := a.UsersProtocolsSince(ctx, []string{"usr_wt_alice", "usr_wt_bob"}, now.Add(-time.Hour)); err != nil ||
		!reflect.DeepEqual(got, map[string][]string{"usr_wt_alice": {"awg"}, "usr_wt_bob": {"awg"}}) {
		t.Errorf("UsersProtocolsSince = %v, %v, want the plugin once for each", got, err)
	}

	// The server and the profile are taken away: what the node still reports is bob's, and only his "wg" traffic here says so.
	check(a.DeleteInbound(ctx, "inb_wt_wg", now, nil))
	exec(`DELETE FROM user_group_profile WHERE group_id = 'grp_wt'`)
	late := ingest("a server taken away", 2, FleetStatsIn{Traffic: []FleetTraffic{traffic("bob_wg", "wg", 1, 2)}})
	if ref := late.Refs["crd_wt_bob_wg"]; !ref.OnNode || ref.MayUse {
		t.Errorf("a server taken away: %+v, want it known by its traffic alone", ref)
	}
	equal("late traffic", rows(buckets+` AND user_id = 'usr_wt_bob'`), map[string]int64{"usr_wt_bob wg": 3003})
}

func TestWireGuardTrafficSQLite(t *testing.T) { wireGuardTrafficProof(t, openTemp(t)) }
