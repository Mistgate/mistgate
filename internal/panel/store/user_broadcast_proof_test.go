package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// userBroadcastProof runs on SQLite and on D1: who a broadcast reaches, the one batch that writes it, the pause, and the summary.
func userBroadcastProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, id := range []string{"g1", "g2"} {
		exec(`INSERT INTO user_group (id, name, created_at) VALUES (?, ?, 1)`, "bc_"+id, id)
	}
	person := func(id, group string) {
		exec(`INSERT INTO user (id, name, group_id, all_nodes, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, ?, 1, 1, ?, x'01', 1)`,
			"bc_"+id, id, "bc_"+group, []byte(id))
	}
	chat := func(id string, muted int) {
		exec(`INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, muted, linked_at) VALUES (?, ?, ?, x'01', 'en', ?, 1)`, "chat_"+id, "bc_"+id, []byte(id), muted)
	}
	device := func(id, notify string, hasKey bool, revoked any) {
		var key any // unique per device
		if hasKey {
			key = []byte(fmt.Sprintf("%032s", id)) // 32 bytes
		}
		exec(`INSERT INTO device (id, user_id, first_seen_at, last_seen_at, created_at, key_hash, app_notify, revoked_at) VALUES (?, ?, 1, 1, 1, ?, ?, ?)`,
			"dev_"+id, "bc_"+id, key, notify, revoked)
	}
	for _, id := range []string{"tg", "muted", "app", "both", "offapp", "revoked", "nokey", "none", "dis", "expired", "mutedapp"} {
		person(id, "g1")
	}
	person("g2tg", "g2")
	person("extra", "g2")
	exec(`INSERT INTO user_extra_group (user_id, group_id) VALUES ('bc_extra', 'bc_g1')`)
	exec(`UPDATE user SET disabled = 1 WHERE id = 'bc_dis'`)
	exec(`UPDATE user SET status = 'expired' WHERE id = 'bc_expired'`)
	for _, id := range []string{"tg", "both", "dis", "expired", "g2tg", "extra"} {
		chat(id, 0)
	}
	chat("muted", 1)
	chat("mutedapp", 1)
	device("app", "on", true, nil)
	device("both", "on", true, nil)
	device("mutedapp", "on", true, nil)
	device("offapp", "off", true, nil)
	device("revoked", "on", true, int64(5))
	device("nokey", "on", false, nil)
	// more than 100 people: the ids go in as one JSON argument, never one parameter each (D1 takes 100)
	exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 105)
		INSERT INTO user (id, name, group_id, all_nodes, period_start, sub_token_hash, sub_token_enc, created_at)
		SELECT 'bc_bulk' || i, 'bulk' || i, 'bc_g2', 1, 1, cast('bulk' || i AS blob), x'01', 1 FROM n`)
	exec(`INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at)
		SELECT 'chat_' || id, id, cast(id AS blob), x'01', 'en', 1 FROM user WHERE id LIKE 'bc_bulk%'`)

	// the numbers
	reach := func(b UserBroadcast) UserBroadcastReach {
		t.Helper()
		r, err := st.CountUserBroadcast(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// all: the disabled one is left out, the expired one is not, whoever has no channel is in no_channel only
	if r := reach(UserBroadcast{Audience: "all"}); r != (UserBroadcastReach{Reach: 7 + 105, NoChannel: 5, Telegram: 5 + 105, App: 3}) {
		t.Fatalf("all: %+v", r)
	}
	if r := reach(UserBroadcast{Audience: "all", Channels: UserNoticeTelegram}); r != (UserBroadcastReach{Reach: 5 + 105, NoChannel: 7, Telegram: 5 + 105}) {
		t.Fatalf("all by Telegram: %+v", r) // the muted chat does not count, so "mutedapp" and "app" have nothing by Telegram
	}
	if r := reach(UserBroadcast{Audience: "all", Channels: UserNoticeApp}); r != (UserBroadcastReach{Reach: 3, NoChannel: 114, App: 3}) {
		t.Fatalf("all by the app: %+v", r)
	}
	// a group: its own people and the people who have it as an extra group
	if r := reach(UserBroadcast{Audience: "group", IDs: []string{"bc_g1"}}); r != (UserBroadcastReach{Reach: 6, NoChannel: 5, Telegram: 4, App: 3}) {
		t.Fatalf("group: %+v", r)
	}
	if r := reach(UserBroadcast{Audience: "group", IDs: []string{"bc_g2"}}); r.Reach != 2+105 {
		t.Fatalf("group 2: %+v", r)
	}
	if r := reach(UserBroadcast{Audience: "group", IDs: []string{"bc_g1", "bc_g2"}}); r.Reach != 7+105 {
		t.Fatalf("both groups: %+v", r)
	}
	if r := reach(UserBroadcast{Audience: "group"}); r != (UserBroadcastReach{}) {
		t.Fatalf("no group: %+v", r)
	}
	// users: more than 100 ids, most of them nobody
	ids := []string{"bc_app", "bc_none", "bc_dis", "bc_tg"}
	for i := range 130 {
		ids = append(ids, fmt.Sprintf("bc_gone%d", i))
	}
	if r := reach(UserBroadcast{Audience: "users", IDs: ids}); r != (UserBroadcastReach{Reach: 2, NoChannel: 1, Telegram: 1, App: 1}) {
		t.Fatalf("users: %+v", r)
	}
	var bulk []string
	for i := 1; i <= 105; i++ {
		bulk = append(bulk, fmt.Sprintf("bc_bulk%d", i))
	}
	if r := reach(UserBroadcast{Audience: "users", IDs: bulk}); r.Reach != 105 {
		t.Fatalf("users, 105 ids: %+v", r)
	}
	if _, err := st.CountUserBroadcast(ctx, UserBroadcast{Audience: "everybody"}); !errors.Is(err, ErrUserBroadcastAudience) {
		t.Fatalf("audience: %v", err)
	}

	// the setting
	if g := ResolveUserBroadcastSettings(nil).GapMin; g != 10 {
		t.Fatalf("default pause %d", g)
	}
	for _, bad := range []string{`{"gap_min":-1}`, `{"gap_min":1441}`, `{}`, `x`} {
		if g := ResolveUserBroadcastSettings(map[string]string{UserBroadcastSettingKey: bad}).GapMin; g != 10 {
			t.Fatalf("%s: pause %d", bad, g)
		}
	}
	if g := ResolveUserBroadcastSettings(map[string]string{UserBroadcastSettingKey: `{"gap_min":0}`}).GapMin; g != 0 {
		t.Fatalf("a pause of 0 is a pause of 0: %d", g)
	}

	// the send: one batch, the rows of the people with a channel
	text := "Works on Saturday\nback at noon"
	// a send that reaches nobody writes no rows and does not start the pause: the next one, at once, passes
	if _, n, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "users", IDs: []string{"bc_none"}, Text: "nobody"}, now); err != nil || n != 0 {
		t.Fatalf("an empty send: %d %v", n, err)
	}
	if last, _, _, err := st.UserBroadcastLast(ctx); err != nil || last != "" {
		t.Fatalf("an empty send left a last broadcast: %q %v", last, err)
	}
	id, n, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "group", IDs: []string{"bc_g1"}, Text: text, Loud: true}, now)
	if err != nil || n != 6 {
		t.Fatalf("send: %v %d", err, n)
	}
	rows := func(id string) int {
		return count(`SELECT count(*) FROM user_notice WHERE dedupe >= ? AND dedupe < ?`, "broadcast:"+id+":", "broadcast:"+id+";")
	}
	if got := rows(id); got != 6 {
		t.Fatalf("rows: %d", got)
	}
	for user, want := range map[string]int{"bc_tg": 1, "bc_app": 2, "bc_both": 3, "bc_mutedapp": 2, "bc_expired": 1, "bc_extra": 1} {
		if n := count(`SELECT count(*) FROM user_notice WHERE user_id = ? AND kind = 'broadcast' AND channels = ? AND loud = 1 AND approval = '' AND approval_text = ? AND params_json = '{"want":3}'
			AND due_at = ? AND created_at = ? AND done_at = 0`, user, want, text, now.Unix(), now.Unix()); n != 1 {
			t.Fatalf("%s: no row with channels %d", user, want)
		}
	}
	if n := count(`SELECT count(*) FROM user_notice WHERE user_id IN ('bc_none', 'bc_muted', 'bc_offapp', 'bc_revoked', 'bc_nokey', 'bc_dis', 'bc_g2tg')`); n != 0 {
		t.Fatalf("rows for people it does not reach: %d", n)
	}

	// the pause: inside it nothing is written; at its end the next one goes
	if _, _, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "all", Text: "again"}, now.Add(10*time.Minute-time.Second)); !errors.Is(err, ErrUserBroadcastTooSoon) {
		t.Fatalf("inside the pause: %v", err)
	}
	if n := count(`SELECT count(*) FROM user_notice`); n != 6 {
		t.Fatalf("a refused send wrote %d rows", n-6)
	}
	next, err := st.UserBroadcastNext(ctx, now.Add(time.Minute))
	if err != nil || !next.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("next: %v %v", next, err)
	}
	if next, err = st.UserBroadcastNext(ctx, now.Add(10*time.Minute)); err != nil || !next.IsZero() {
		t.Fatalf("the pause is over: %v %v", next, err)
	}
	second, n, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "users", IDs: []string{"bc_tg", "bc_none"}, Channels: UserNoticeApp, Text: "second"}, now.Add(10*time.Minute))
	if err != nil || n != 0 || second == id {
		t.Fatalf("second: %v %d %q", err, n, second) // bc_tg has no app, bc_none nothing: nobody
	}
	// a send that wrote nothing does not start the pause: the last broadcast is still the first, and the next may go at once
	if last, at, _, err := st.UserBroadcastLast(ctx); err != nil || last != id || !at.Equal(now) {
		t.Fatalf("last: %q %v %v", last, at, err)
	}
	if next, err = st.UserBroadcastNext(ctx, now.Add(10*time.Minute)); err != nil || !next.IsZero() {
		t.Fatalf("an empty send held the pause: %v %v", next, err)
	}
	// a pause of 0 never holds
	if err := st.ApplyUserNoticeChanges(ctx, nil, nil, UserNoticeSettingsChange{Broadcast: &UserBroadcastSettings{GapMin: 0}}); err != nil {
		t.Fatal(err)
	}
	third, n, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "users", IDs: []string{"bc_tg"}, Channels: UserNoticeTelegram, Text: "third"}, now.Add(10*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("third: %v %d", err, n)
	}
	if n := count(`SELECT count(*) FROM user_notice WHERE user_id = 'bc_tg' AND dedupe LIKE 'broadcast:' || ? || ':%' AND channels = 1 AND loud = 0 AND params_json = '{"want":1}'`, third); n != 1 {
		t.Fatal("the request's channels and silence were not kept")
	}

	// the settings change: a stale plan writes nothing, the range is checked
	stale := UserNoticeSettingsChange{Broadcast: &UserBroadcastSettings{GapMin: 30}, BroadcastWas: `{"gap_min":3}`}
	if err := st.ApplyUserNoticeChanges(ctx, nil, nil, stale); !errors.Is(err, ErrUserNoticeStale) {
		t.Fatalf("stale: %v", err)
	}
	var bad UserNoticeValueError
	if err := st.ApplyUserNoticeChanges(ctx, nil, nil, UserNoticeSettingsChange{Broadcast: &UserBroadcastSettings{GapMin: 1441}, BroadcastWas: `{"gap_min":0}`}); !errors.As(err, &bad) || bad.Code != "broadcast_gap_invalid" {
		t.Fatalf("range: %v", err)
	}
	stale.BroadcastWas = `{"gap_min":0}`
	if err := st.ApplyUserNoticeChanges(ctx, nil, nil, stale); err != nil {
		t.Fatal(err)
	}
	global, _ := st.UserNotifySettings(ctx)
	if ResolveUserBroadcastSettings(global).GapMin != 30 {
		t.Fatalf("pause %v", global[UserBroadcastSettingKey])
	}

	// two sends at once: one passes, the others find the pause
	exec(`DELETE FROM user_notify_setting WHERE key = 'broadcast.last'`)
	exec(`DELETE FROM user_notice`)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed, tooSoon := 0, 0
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, n, err := st.SendUserBroadcast(ctx, UserBroadcast{Audience: "group", IDs: []string{"bc_g1"}, Text: "race"}, now)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && n == 6:
				passed++
			case errors.Is(err, ErrUserBroadcastTooSoon):
				tooSoon++
			default:
				t.Errorf("race: %d %v", n, err)
			}
		}()
	}
	wg.Wait()
	if passed != 1 || tooSoon != 5 {
		t.Fatalf("passed %d, too soon %d", passed, tooSoon)
	}
	if n := count(`SELECT count(*) FROM user_notice`); n != 6 {
		t.Fatalf("the race wrote %d rows", n)
	}

	// the summary, by dedupe: only the rows of this broadcast, channels apart
	last, _, _, _ := st.UserBroadcastLast(ctx)
	mark := func(user, result string, taken int) {
		exec(`UPDATE user_notice SET done_at = ?, result = ?, app_taken_count = ? WHERE user_id = ?`, now.Unix()+1, result, taken, user)
	}
	mark("bc_tg", "sent", 0)
	mark("bc_expired", "unlinked", 0)
	mark("bc_extra", "dropped", 0)
	mark("bc_app", "sent", 2) // the app only: not a Telegram result, one person who has it
	mark("bc_mutedapp", "sent", 0)
	// bc_both: still pending for Telegram, and its app took it
	exec(`UPDATE user_notice SET app_taken_count = 1 WHERE user_id = 'bc_both'`)
	// a broadcast of another id and a notice of another kind must not be counted
	exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at) VALUES ('other', 'bc_tg', 'broadcast', 'broadcast:other:bc_tg', '{}', 0, 1, 1, 1)`)
	exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at) VALUES ('other2', 'bc_tg', 'expired', 'expired:bc_tg', '{}', 0, 1, 1, 1)`)
	sum, err := st.UserBroadcastSummary(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	want := UserBroadcastStatus{ID: last, Text: "race", People: 6, TGPeople: 4, AppPeople: 3, Pending: 1, Sent: 1, Blocked: 1, Dropped: 1, AppTaken: 2}
	byID, err := st.UserBroadcastSummary(ctx, last)
	if err != nil || !sum.SentAt.Equal(now) || !byID.SentAt.Equal(now) {
		t.Fatalf("sent at: %v %v %v", sum.SentAt, byID.SentAt, err)
	}
	sum.SentAt, byID.SentAt = time.Time{}, time.Time{}
	if sum != want || byID != want {
		t.Fatalf("summary %+v, by id %+v, want %+v", sum, byID, want)
	}
	if empty, err := st.UserBroadcastSummary(ctx, "nothing"); err != nil || empty != (UserBroadcastStatus{ID: "nothing"}) {
		t.Fatalf("an id with no rows: %+v %v", empty, err)
	}
}
