//go:build !js

package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestUserIncidentScopeProofOnSQLite(t *testing.T) { userIncidentScopeProof(t, openTemp(t)) }

func TestUserIncidentScopeFleetOnSQLite(t *testing.T) { userIncidentScopeFleetProof(t, openTemp(t)) }

func TestUserIncidentScopePageOnSQLite(t *testing.T) { userIncidentScopePageProof(t, openTemp(t)) }

func TestUserIncidentProofOnSQLite(t *testing.T) { userIncidentProof(t, openTemp(t)) }

// The tick must not scan the audience or the alerts: the plans of its statements search by index, whatever the number of people
// (the open incidents and the fleet are small and may be scanned).
func TestUserIncidentPlans(t *testing.T) {
	st := openTemp(t)
	userIncidentProof(t, st)
	args := []any{1800000000, "incident_all_down", 1, "", 100, 1799999400, 1799999700, 1799996400, 1, 1799996400, 1799996400, 1, 1, 1}
	for _, scope := range []int{1, 2} {
		args[11] = scope
		for i, q := range userIncidentSQL {
			rows, err := st.R.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q, args[:userIncidentArgs[i]]...)
			if err != nil {
				t.Fatal(i, err)
			}
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				// SCAN c is intended in statements 7 and 8: the small CTE of the people of the hot groups, and the chats of scope all (O(chats) while an incident is open).
				// a search by the status of the person or by the protocol of the key walks the whole audience as well
				for _, bad := range []string{"SCAN a", "SCAN b", "SCAN u", "SCAN c", "SCAN d", "SCAN nd", "SCAN x", "SCAN health_alert", "SCAN user ", "SCAN device_credential", "INDEX user_status", "INDEX device_credential_protocol"} {
					if (i == 7 || i == 8) && bad == "SCAN c" {
						continue
					}
					if detail == bad || strings.HasPrefix(detail, bad+" ") || strings.Contains(detail, bad) && strings.HasPrefix(bad, "INDEX") {
						t.Errorf("statement %d scans: %s", i, detail)
					}
				}
			}
			rows.Close()
		}
	}
}

// A plain WireGuard key is not a server of the person: one that works does not hide that their phone is cut off, and one that
// falls does not tell them their servers are down.
func TestUserIncidentLeavesOutWireGuard(t *testing.T) {
	for _, tc := range []struct {
		name, version, down string
		want                int
	}{
		{"a router key works, the phone is cut off", "wg", "nod_fg", 1},
		{"an AmneziaWG key works", "3.1", "nod_fg", 0},
		{"only the router key is cut off", "wg", "nod_fg4", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScopeFleet(t, openTemp(t))
			f.exec(`UPDATE profile SET settings_json = json_object('version', ?) WHERE id = 'prf_fg4'`, tc.version)
			f.exec(`INSERT INTO user_extra_group (user_id, group_id) VALUES ('usr_fa', 'grp_fg4')`)
			f.alert("alert_wg", tc.down)
			f.run(0)
			if n := f.count(`SELECT count(*) FROM user_incident WHERE user_id = 'usr_fa' AND soft = 0`); n != tc.want {
				t.Errorf("incidents = %d, want %d", n, tc.want)
			}
		})
	}
	// With nothing but the router key the person has no server at all.
	f := newScopeFleet(t, openTemp(t))
	f.exec(`UPDATE profile SET settings_json = '{"version":"wg"}' WHERE id = 'prf_fg'`)
	f.alert("alert_wg", "nod_fg")
	f.run(0)
	if n := f.count(`SELECT count(*) FROM user_incident WHERE user_id = 'usr_fa'`); n != 0 {
		t.Errorf("a person with a router key alone: %d incidents", n)
	}
}

func TestUserIncidentAppChannels(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channels int
		chat     bool
		notify   string
		revoked  bool
		notifyAt int64
		want     int
	}{
		{"app only", UserNoticeApp, false, "on", false, 1, 2},
		{"app channel off", UserNoticeTelegram, false, "on", false, 1, 0},
		{"notify off", UserNoticeApp, false, "off", false, 1, 0},
		{"revoked", UserNoticeApp, false, "on", true, 1, 0},
		{"both", UserNoticeTelegram | UserNoticeApp, true, "on", false, 1, 3},
		{"chat with telegram off", UserNoticeApp, true, "off", false, 1, 0},
		{"switched on after outage", UserNoticeApp, false, "on", false, 1799999500, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openTemp(t)
			f := newScopeFleet(t, st)
			f.exec(`DELETE FROM user_telegram_chat WHERE user_id <> 'usr_fa'`)
			if !tc.chat {
				f.exec(`DELETE FROM user_telegram_chat WHERE user_id = 'usr_fa'`)
			}
			var revoked any
			if tc.revoked {
				revoked = int64(1)
			}
			f.exec(`UPDATE device SET key_hash = ?, app_notify = ?, revoked_at = ?, app_notify_at = ? WHERE id = 'dev_usr_fa'`, []byte(strings.Repeat("a", 32)), tc.notify, revoked, tc.notifyAt)
			f.alert("alert_app", "nod_fg")
			if tc.notify == "on" && !tc.revoked {
				work, err := st.UserIncidentWork(context.Background(), f.now)
				if err != nil || !work {
					t.Fatal("app work", work, err)
				}
			}
			kind := UserNoticeKindSettings{Mode: "auto", Channels: tc.channels}
			if _, _, _, err := st.ProduceUserIncidents(context.Background(), f.now, 100, kind, f.set); err != nil {
				t.Fatal(err)
			}
			var channels int
			err := st.R.QueryRow(`SELECT coalesce((SELECT n.channels FROM user_incident i JOIN user_notice n ON n.id=i.notice_id WHERE i.user_id='usr_fa'), 0)`).Scan(&channels)
			if err != nil || channels != tc.want {
				t.Fatalf("channels = %d, want %d: %v", channels, tc.want, err)
			}
		})
	}
}

func TestUserIncidentAppSoftScopes(t *testing.T) {
	for _, scope := range []string{"group", "all"} {
		t.Run(scope, func(t *testing.T) {
			st := openTemp(t)
			f := newScopeFleet(t, st)
			f.exec(`DELETE FROM user_telegram_chat WHERE user_id = 'usr_fb'`)
			f.exec(`UPDATE device SET key_hash = ?, app_notify = 'on' WHERE id = 'dev_usr_fb'`, []byte(strings.Repeat("b", 32)))
			f.alert("alert_soft_app", "nod_fg")
			f.exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('ui_app_hard','usr_fa',?,'["nod_fg"]')`, f.now.Unix())
			f.set.Scope = scope
			kind := UserNoticeKindSettings{Mode: "auto", Channels: UserNoticeApp}
			if _, _, _, err := st.ProduceUserIncidents(context.Background(), f.now, 100, kind, f.set); err != nil {
				t.Fatal(err)
			}
			if n := f.count(`SELECT count(*) FROM user_incident i JOIN user_notice n ON n.id=i.notice_id WHERE i.user_id='usr_fb' AND i.soft=1 AND n.channels=2`); n != 1 {
				t.Fatal("soft app notice", n)
			}
		})
	}
}

// A device that was made before the outage but switched the app on after it does not get that outage's incident: the time that counts
// is the one of the switch (SetDeviceAppNotify), not the one the device was made.
func TestUserIncidentAppSwitchTime(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int64 // seconds from now; the outage began 1200 s ago
		want int
	}{{"before the outage", -3000, 2}, {"after the outage", -100, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			st := openTemp(t)
			f := newScopeFleet(t, st)
			f.exec(`DELETE FROM user_telegram_chat WHERE user_id = 'usr_fa'`)
			f.exec(`UPDATE device SET key_hash = ?, created_at = 1 WHERE id = 'dev_usr_fa'`, []byte(strings.Repeat("a", 32)))
			if err := st.SetDeviceAppNotify(context.Background(), "usr_fa", "dev_usr_fa", "on", f.now.Add(time.Duration(tc.at)*time.Second)); err != nil {
				t.Fatal(err)
			}
			f.alert("alert_switch", "nod_fg")
			kind := UserNoticeKindSettings{Mode: "auto", Channels: UserNoticeApp}
			if _, _, _, err := st.ProduceUserIncidents(context.Background(), f.now, 100, kind, f.set); err != nil {
				t.Fatal(err)
			}
			var channels int
			err := st.R.QueryRow(`SELECT coalesce((SELECT n.channels FROM user_incident i JOIN user_notice n ON n.id=i.notice_id WHERE i.user_id='usr_fa'), 0)`).Scan(&channels)
			if err != nil || channels != tc.want {
				t.Fatalf("channels = %d, want %d: %v", channels, tc.want, err)
			}
		})
	}
}
