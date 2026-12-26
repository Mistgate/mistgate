package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// checkIdleEdge is the second in which a device becomes idle, seen by every statement that reads or enforces it. The time is
// one of the parameters there, among ids, limits and counts, and a wrong one gives another answer a second before or after.
// It runs on SQLite and, as a D1Limits test, on D1, which has no TrustTunnel keys (addTrustTunnel is nil there).
func checkIdleEdge(t *testing.T, s *Store, addTrustTunnel func(tag string, now time.Time) error) {
	t.Helper()
	ctx, a := context.Background(), s.Access()
	used := time.Unix(1_700_000_000, 0)
	edge := used.Add(7 * 24 * time.Hour)
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_, err := s.CreateEnrollment(ctx, &NodeRow{ID: "nod_edge", Name: "edge", Address: "edge.example.com"}, "", []byte("edge-token"), "adm_test", used, used.Add(time.Hour))
	ok(err)
	exec(`UPDATE node SET state = 'active' WHERE id = 'nod_edge'`)
	ok(a.CreateProfile(ctx, AccessProfile{ID: "prf_edge", Protocol: "vless", Name: "edge", SettingsJSON: "{}", CreatedAt: used}))
	ok(a.CreateProfile(ctx, AccessProfile{ID: "prf_edge_awg", Protocol: "awg", Name: "edge awg", SettingsJSON: "{}", CreatedAt: used}))
	ok(a.CreateInbound(ctx, AccessInbound{ID: "inb_edge", ProfileID: "prf_edge", NodeID: "nod_edge", Enabled: true, CreatedAt: used}))
	ok(a.CreateGroup(ctx, AccessGroup{ID: "grp_edge", Name: "edge", CreatedAt: used}))
	exec(`INSERT INTO user_group_profile (group_id, profile_id) VALUES ('grp_edge', 'prf_edge')`)
	for i, id := range []string{"usr_bob", "usr_alice"} { // alice, who has no device, comes first by name
		exec(`INSERT INTO user (id, name, group_id, device_limit, all_nodes, status, sub_token_hash, sub_token_enc, created_at, period_start)
			VALUES (?1, substr(?1, 5), 'grp_edge', 1, 1, 'active', ?2, x'01', 1, 1)`, id, []byte{byte(i)})
	}
	hash := HWIDHash("usr_bob", "hwid-value-of-the-old-phone")
	exec(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES ('dev_old', 'usr_bob', ?, 0, 0, ?)`, hash, unix(used))
	exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at) VALUES ('crd_old', 'dev_old', 'usr_bob', 'vless', x'01', '{}', 1)`)
	ok(s.SetSettings(ctx, map[string]string{SettingDeviceIdleAfterDays: "7", SettingLinkDeviceLimit: LinkModeEnforce}))
	_, _, err = s.NodeHello(ctx, "nod_edge", 1, HelloInfo{AgentVersion: "test", Instance: "edge"}, used)
	ok(err)

	for seq, c := range []struct {
		now  time.Time
		idle bool
	}{{edge.Add(-time.Second), false}, {edge, true}} {
		device := func(name string, d AccessDevice, err error) {
			t.Helper()
			want := time.Time{}
			if c.idle {
				want = edge
			}
			if err != nil || d.ID != "dev_old" || d.Idle != c.idle || !d.IdleSinceAt.Equal(want) {
				t.Errorf("%s: %q, idle %v since %v, want %v since %v (%v)", name, d.ID, d.Idle, d.IdleSinceAt, c.idle, want, err)
			}
		}
		one := func(name string, list []AccessDevice, err error) {
			t.Helper()
			if len(list) != 1 {
				t.Errorf("%s: %d devices, want 1 (%v)", name, len(list), err)
				return
			}
			device(name, list[0], err)
		}
		n := map[bool]int{false: 1, true: 0}[c.idle] // the places the device fills

		d, err := a.Device(ctx, "dev_old", c.now)
		device("Device", d, err)
		list, err := a.Devices(ctx, "usr_bob", c.now)
		one("Devices", list, err)
		data, err := a.SubscriptionData(ctx, "usr_bob", used, true, c.now, hash)
		one("SubscriptionData.Devices", data.Devices, err)
		device("SubscriptionData.Device", data.Device, err)
		counts, err := a.DeviceCounts(ctx, []string{"usr_bob", "usr_alice"}, c.now)
		if want := (AccessDeviceCounts{Used: n, Idle: 1 - n}); err != nil || counts["usr_bob"] != want {
			t.Errorf("DeviceCounts: %+v, want %+v (%v)", counts["usr_bob"], want, err)
		}
		people, _, badges, err := a.ListUsers(ctx, AccessUserQuery{GroupID: "grp_edge", Query: "edge", Sort: AccessUserSortDevices, Descending: true,
			Limit: 5, Now: c.now, DeviceOnlineAfter: used, OnlineDeviceIDs: []string{"dev_old"}})
		if err != nil || badges.All != 2 || badges.DevicesUsed != n || badges.DevicesOnline != n {
			t.Errorf("ListUsers: %+v, want 2 people and %d device in use and online (%v)", badges, n, err)
		}
		if first := map[bool]string{false: "usr_bob", true: "usr_alice"}[c.idle]; len(people) != 2 || people[0].ID != first {
			t.Errorf("ListUsers by devices: %+v, want %s first of 2", people, first)
		}
		// Bytes sent to a device are not its use, so the report leaves it as it is.
		report, err := s.IngestStats(ctx, FleetStatsIn{NodeID: "nod_edge", Instance: "edge", Session: 1, Seq: uint64(seq + 1), Now: c.now,
			HourStart: c.now.Unix() / 3600 * 3600, Traffic: []FleetTraffic{{CredID: "crd_old", InboundID: "inb_edge", Down: 1}}})
		if ref := report.Refs["crd_old"]; err != nil || ref.DeviceID != "dev_old" || ref.Idle != c.idle || !ref.OnNode {
			t.Errorf("IngestStats: %+v, want idle %v on the node (%v)", ref, c.idle, err)
		}

		// The one place of the person: taken until the edge, free from it. The count is made twice, before the write and in it.
		id := func(kind string) string { return fmt.Sprintf("%s_%d", kind, seq) }
		for _, add := range []struct {
			name string
			do   func() error
		}{
			{"AddAWGDevice", func() error {
				_, err := a.AddAWGDevice(ctx, AWGDeviceAdd{Device: AccessDevice{ID: id("dev_awg"), UserID: "usr_bob", Platform: "linux"}, ProfileID: "prf_edge_awg", MaxIdx: 8, Limit: 1},
					c.now, func(int) (AccessCred, string, error) {
						return AccessCred{ID: id("crd_awg"), Protocol: "awg", SecretEnc: []byte{1}, DataJSON: `{}`}, id("pub"), nil
					})
				return err
			}},
			{"AddTrustTunnelKey", func() error { return addTrustTunnel(id("tt"), c.now) }},
			{"EnsureLinkDevice", func() error {
				got, err := a.EnsureLinkDevice(ctx, AccessDevice{ID: id("dev_link"), UserID: "usr_bob", HWIDHash: HWIDHash("usr_bob", id("hwid-value-of-a-new-phone"))}, 1, c.now,
					func(string, map[string]bool) ([]AccessCred, error) {
						return []AccessCred{{ID: id("crd_link"), Protocol: "vless", SecretEnc: []byte{1}, DataJSON: `{}`}}, nil
					})
				if err == nil && (got.Device.ID != id("dev_link") || got.Device.Idle || len(got.Creds) != 1) {
					return fmt.Errorf("read back %+v", got)
				}
				return err
			}},
		} {
			if add.name == "AddTrustTunnelKey" && addTrustTunnel == nil {
				continue
			}
			err := add.do()
			var limit *AccessLimitError
			if c.idle && err != nil || !c.idle && (!errors.As(err, &limit) || limit.Used != 1) {
				t.Errorf("%s with the old device idle %v: %v", add.name, c.idle, err)
			}
			exec(`UPDATE device_credential SET revoked_at = 1 WHERE device_id <> 'dev_old'`)
			exec(`UPDATE device SET revoked_at = 1 WHERE id <> 'dev_old'`)
		}
	}
}
