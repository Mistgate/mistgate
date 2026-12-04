package store

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"
)

// userOwnerProof runs on SQLite and on D1: the owner's actions each write their one notice row in their own batch, for a person with
// a chat only, and the AmneziaWG producer finds a stale key.
func userOwnerProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	n := now.Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_uo', 'uo', 1)`)
	for i, u := range []string{"usr_chat", "usr_bare"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_uo', ?, ?, x'02', 1)`,
			u, "name-"+u, n-20*86400, []byte{byte(i + 1), 9, 9, 9, 9, 9, 9, 9})
	}
	exec(`INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at) VALUES ('utc_1', 'usr_chat', ?, x'01', 'en', ?)`, []byte("mac-1"), n-10*86400)
	exec(`INSERT INTO profile (id, protocol, name, settings_json, version, created_at, updated_at, critical_epoch) VALUES ('prf_uo', 'awg', 'uo', '{}', 1, 1, ?, 1)`, n-60)
	for i, u := range []string{"usr_chat", "usr_bare"} {
		d, c := "dev_"+u, "crd_"+u
		exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES (?, ?, ?, 'key', 'android', 'k', 1, ?, 1)`, d, u, []byte("hwid-"+d), n-86400)
		exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, config_epoch, created_at) VALUES (?, ?, ?, 'awg', 'prf_uo', '', x'01', '{}', 0, 1)`, c, d, u)
		exec(`INSERT INTO awg_peer (credential_id, profile_id, idx, public_key, created_at) VALUES (?, 'prf_uo', ?, ?, 1)`, c, i+2, "pub_"+c)
	}
	exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES ('dev_link', 'usr_chat', ?, 'link', 'ios', 'Phone', 1, ?, 1)`, []byte("hwid-link"), n-86400)
	exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES ('dev_own', 'usr_chat', ?, 'link', 'windows', 'PC', 1, ?, 1)`, []byte("hwid-own"), n-86400)
	exec(`INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, created_at) VALUES ('dev_bare', 'usr_bare', ?, 'link', 'ios', 'Phone', 1, ?, 1)`, []byte("hwid-bare"), n-86400)

	a := st.Access()
	for _, u := range []string{"usr_chat", "usr_bare"} {
		if err := a.SetSubToken(ctx, u, []byte("new-hash-"+u), []byte{1}, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"dev_link", "dev_bare"} {
		if _, err := a.RevokeDeviceByOwner(ctx, d, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.RevokeDevice(ctx, "dev_own", now); err != nil { // the person's own removal of a device: no row
		t.Fatal(err)
	}
	plan := map[string]UserNoticeKindSettings{}
	plan["awg_reconfig"], _ = ResolveUserNoticeKind("awg_reconfig", nil, nil)
	if got, err := st.ProduceUserStatusNotices(ctx, now, 100, plan); err != nil || got["awg_reconfig"] != 1 {
		t.Fatalf("awg_reconfig: %v %v", got, err)
	}
	rows, err := st.R.QueryContext(ctx, `SELECT dedupe FROM user_notice ORDER BY dedupe`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		got = append(got, d)
	}
	want := []string{"awg_reconfig:usr_chat:prf_uo:1", "device_removed:dev_link", "link_rotated:usr_chat:6e65772d68617368"}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
}
