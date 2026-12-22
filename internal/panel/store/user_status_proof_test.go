package store

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"
)

// userStatusProof runs on SQLite and on D1: the one batch of INSERT ... SELECT statements of ProduceUserStatusNotices makes each
// event once, for the people with a chat, and nothing for the past, for the kinds that are off, or for a person who switched a kind off.
func userStatusProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC() // on an hour
	n := now.Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_us', 'us', 1)`)
	exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_us', 'us1', 'us1.example.com', 'active', 1)`)
	user := func(id, set string, args ...any) {
		t.Helper()
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_us', ?, ?, x'02', 1)`,
			id, "name-"+id, n-20*86400, []byte(id))
		if set != "" {
			exec(`UPDATE user SET `+set+` WHERE id = ?`, append(args, id)...)
		}
		if id != "usr_nochat" {
			exec(`INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at) VALUES (?, ?, ?, x'01', 'en', ?)`,
				"utc_"+id, id, []byte("mac-"+id), n-10*86400)
		}
	}
	soon := n + 3*86400 - 60
	user("usr_soon", `expires_at = ?`, soon)
	user("usr_expired", `expires_at = ?, status = 'expired'`, n-60)
	user("usr_nochat", `expires_at = ?, status = 'expired'`, n-60)
	user("usr_off", `expires_at = ?, status = 'expired'`, n-60)
	user("usr_warn", `quota_bytes = 1000, used_bytes = 850`)
	user("usr_over", `quota_bytes = 1000, used_bytes = 1000, status = 'limited'`)
	user("usr_back", `status = 'active'`)
	exec(`INSERT INTO user_notify_override (user_id, key, value_json) VALUES ('usr_off', 'notice_off', '["expired"]')`)
	for _, b := range []struct {
		user  string
		bytes int64
	}{{"usr_warn", 200}, {"usr_over", 300}} {
		exec(`INSERT INTO traffic_bucket (user_id, node_id, protocol, hour_start, bytes_up, bytes_down) VALUES (?, 'nod_us', 'hysteria2', ?, ?, 0)`, b.user, n-3600, b.bytes)
	}
	exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result)
		VALUES ('n_back', 'usr_back', 'expired', 'd-back', '{}', 1, 1, ?, ?, ?, 'sent')`, n-86400, n-86400, n-86000)
	// A stale key of each kind: the AmneziaWG one is told, the plain WireGuard one is not, the person's page does not have it.
	for i, k := range []struct{ id, settings string }{{"a31", `{"version":"3.1"}`}, {"wg", `{"version":"wg"}`}} {
		u, prf, dev, crd := "usr_"+k.id, "prf_"+k.id, "dev_"+k.id, "crd_"+k.id
		user(u, "")
		exec(`INSERT INTO profile (id, protocol, name, settings_json, critical_epoch, created_at, updated_at) VALUES (?, 'awg', ?, ?, 1, 1, ?)`, prf, k.id, k.settings, n-60)
		exec(`INSERT INTO device (id, user_id, hwid_hash, kind, first_seen_at, last_seen_at, created_at) VALUES (?, ?, ?, 'key', 0, 0, 1)`, dev, u, []byte(dev))
		exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, config_epoch, created_at) VALUES (?, ?, ?, 'awg', ?, '', x'01', '{}', 0, 1)`, crd, dev, u, prf)
		exec(`INSERT INTO awg_peer (credential_id, profile_id, idx, public_key, created_at) VALUES (?, ?, ?, ?, 1)`, crd, prf, i+2, "pub_"+k.id)
	}

	plan := map[string]UserNoticeKindSettings{}
	for _, kind := range UserStatusKinds {
		plan[kind], _ = ResolveUserNoticeKind(kind, nil, nil)
	}
	got, err := st.ProduceUserStatusNotices(ctx, now, 100, plan)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{"expiry_soon": 1, "expired": 1, "quota_warn": 1, "quota_over": 1, "restored": 1, "awg_reconfig": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("made %v, want %v", got, want)
	}
	period := n - 20*86400
	want := []string{
		fmt.Sprintf("expired:usr_expired:%d", n-60),
		fmt.Sprintf("expiry_soon:usr_soon:%d:3", soon),
		fmt.Sprintf("quota_over:usr_over:%d", period),
		fmt.Sprintf("quota_warn:usr_warn:%d:80", period),
		"restored:n_back",
		"awg_reconfig:usr_a31:prf_a31:1",
	}
	list := func() []string {
		rows, err := st.R.QueryContext(ctx, `SELECT dedupe FROM user_notice WHERE dedupe NOT LIKE 'd-%' ORDER BY dedupe`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
		return out
	}
	sort.Strings(want)
	if gotKeys := list(); !reflect.DeepEqual(gotKeys, want) {
		t.Fatalf("notices = %q, want %q", gotKeys, want)
	}
	// every row is for Telegram, due now, with params that say what happened
	var loud, channels, due int64
	var params string
	if err := st.R.QueryRowContext(ctx, `SELECT loud, channels, due_at, params_json FROM user_notice WHERE kind = 'quota_over'`).Scan(&loud, &channels, &due, &params); err != nil ||
		loud != 1 || channels != UserNoticeTelegram || due != n || params != fmt.Sprintf(`{"used":1000,"quota":1000,"period":%d,"reset":"month"}`, period) {
		t.Errorf("quota_over row: %d %d %d %s %v", loud, channels, due, params, err)
	}
	// again: nothing; the changed settings: off and ask
	if again, err := st.ProduceUserStatusNotices(ctx, now.Add(time.Minute), 100, plan); err != nil || again["expired"]+again["expiry_soon"]+again["quota_warn"]+again["quota_over"]+again["restored"] != 0 {
		t.Errorf("repeat: %v %v", again, err)
	}
	exec(`UPDATE user SET expires_at = ?, status = 'expired' WHERE id = 'usr_nochat'`, n-30)
	exec(`UPDATE user SET expires_at = ? WHERE id = 'usr_soon'`, n-30)
	ask := plan["expired"]
	ask.Mode = "ask"
	plan["expired"] = ask
	if got, err := st.ProduceUserStatusNotices(ctx, now.Add(time.Minute), 100, plan); err != nil || got["expired"] != 1 { // usr_soon: the term it was renewed to ended; usr_nochat has no chat
		t.Fatalf("ask: %v %v", got, err)
	}
	var approval string
	if err := st.R.QueryRowContext(ctx, `SELECT approval FROM user_notice WHERE dedupe = ?`, fmt.Sprintf("expired:usr_soon:%d", n-30)).Scan(&approval); err != nil || approval != UserNoticeApprovalPending {
		t.Errorf("draft: %q %v", approval, err)
	}
	plan["expired"] = UserNoticeKindSettings{Mode: "off", Channels: 3}
	if got, err := st.ProduceUserStatusNotices(ctx, now.Add(time.Minute), 100, plan); err != nil || len(got) != 5 {
		t.Errorf("off: %v %v", got, err)
	}
}
