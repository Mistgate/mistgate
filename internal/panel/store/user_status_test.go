//go:build !js

package store

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	hour = int64(3600)
	day  = 24 * hour
)

// statusNow is hour aligned, so the hourly traffic of the tests lines up with the hour of the cut.
var statusNow = userNotifyNow

func nowU() int64 { return statusNow.Unix() }

// statusPlan is every kind at its default, with the changes of mutate.
func statusPlan(mutate func(map[string]UserNoticeKindSettings)) map[string]UserNoticeKindSettings {
	plan := map[string]UserNoticeKindSettings{}
	for _, kind := range UserStatusKinds {
		plan[kind], _ = ResolveUserNoticeKind(kind, nil, nil)
	}
	if mutate != nil {
		mutate(plan)
	}
	return plan
}

func openStatus(t *testing.T, users ...string) *Store {
	t.Helper()
	s := openUserNotify(t, users...)
	execT(t, s, `INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_1', 'de1', 'de1.example.com', 'active', 1)`)
	return s
}

func setUser(t *testing.T, s *Store, id, set string, args ...any) {
	t.Helper()
	execT(t, s, `UPDATE user SET `+set+` WHERE id = ?`, append(args, id)...)
}

func linkChatAt(t *testing.T, s *Store, user string, at int64) {
	t.Helper()
	execT(t, s, `INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at) VALUES (?, ?, ?, x'01', 'en', ?)`,
		fmt.Sprintf("utc_%s_%d", user, at), user, []byte(fmt.Sprintf("%s-%d", user, at)), at)
}

func produce(t *testing.T, s *Store, now int64, limit int, plan map[string]UserNoticeKindSettings) map[string]int64 {
	t.Helper()
	got, err := s.ProduceUserStatusNotices(context.Background(), time.Unix(now, 0).UTC(), limit, plan)
	if err != nil {
		t.Fatalf("produce: %v", err)
	}
	return got
}

// keys are the dedupe keys of the notices of a kind ("" = every kind), sorted.
func keys(t *testing.T, s *Store, kind string) []string {
	t.Helper()
	rows, err := s.R.QueryContext(context.Background(), `SELECT dedupe FROM user_notice WHERE kind = ? OR ? = '' ORDER BY dedupe`, kind, kind)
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

func wantKeys(t *testing.T, s *Store, kind string, want ...string) {
	t.Helper()
	got := keys(t, s, kind)
	if want == nil {
		want = []string{}
	}
	sort.Strings(want)
	if got == nil {
		got = []string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s notices = %q, want %q", kind, got, want)
	}
}

func TestResolveUserNoticeKind(t *testing.T) {
	r := func(kind string, global, own map[string]string) UserNoticeKindSettings {
		got, ok := ResolveUserNoticeKind(kind, global, own)
		if !ok {
			t.Fatalf("%s: not a kind", kind)
		}
		return got
	}
	// the defaults: the policy of the kind, the thresholds of the spec
	if got := r("expiry_soon", nil, nil); got.Mode != "auto" || got.Loud || got.Channels != 3 || !reflect.DeepEqual(got.Days, []int{3, 1}) || got.Percent != 0 {
		t.Errorf("expiry_soon default = %+v", got)
	}
	if got := r("quota_warn", nil, nil); got.Percent != 80 || got.Days != nil || got.Loud {
		t.Errorf("quota_warn default = %+v", got)
	}
	if got := r("expired", nil, nil); !got.Loud || got.Mode != "auto" {
		t.Errorf("expired default = %+v", got)
	}
	if got := r("incident_all_down", nil, nil); got.Mode != "ask" {
		t.Errorf("incident_all_down default = %+v", got)
	}
	if _, ok := ResolveUserNoticeKind("nonsense", nil, nil); ok {
		t.Error("an unknown kind resolved")
	}

	// the owner's settings change a field at a time; days come back largest first
	global := map[string]string{
		"notice.expiry_soon": `{"mode":"ask","loud":true,"channels":1,"days":[1,7,3]}`,
		"notice.quota_warn":  `{"percent":90}`,
		"notice.expired":     `{"mode":"off"}`,
	}
	if got := r("expiry_soon", global, nil); got.Mode != "ask" || !got.Loud || got.Channels != 1 || !reflect.DeepEqual(got.Days, []int{7, 3, 1}) {
		t.Errorf("expiry_soon set = %+v", got)
	}
	if got := r("quota_warn", global, nil); got.Percent != 90 || got.Mode != "auto" {
		t.Errorf("quota_warn set = %+v", got)
	}
	if got := r("expired", global, nil); got.Mode != "off" || !got.Loud {
		t.Errorf("expired set = %+v", got)
	}

	// what does not make sense is ignored, field by field: a bad row never silences or floods a kind
	bad := map[string]string{
		"notice.expiry_soon": `{"mode":"loud","channels":9,"days":[3,3]}`,
		"notice.quota_warn":  `{"percent":100,"mode":"ask"}`,
		"notice.quota_over":  `not json`,
		"notice.restored":    `{"days":[2],"percent":50}`, // thresholds belong to two kinds only
	}
	if got := r("expiry_soon", bad, nil); got.Mode != "auto" || got.Channels != 3 || !reflect.DeepEqual(got.Days, []int{3, 1}) {
		t.Errorf("expiry_soon bad = %+v", got)
	}
	if got := r("quota_warn", bad, nil); got.Percent != 80 || got.Mode != "ask" {
		t.Errorf("quota_warn bad = %+v", got)
	}
	if got := r("quota_over", bad, nil); got.Mode != "auto" {
		t.Errorf("quota_over bad = %+v", got)
	}
	if got := r("restored", bad, nil); got.Days != nil || got.Percent != 0 {
		t.Errorf("restored bad = %+v", got)
	}

	// a person's own off wins over the owner's mode; nothing else of theirs changes
	own := map[string]string{UserNoticeOffKey: `["quota_warn", "torrent"]`}
	if got := r("quota_warn", global, own); got.Mode != "off" || got.Percent != 90 {
		t.Errorf("quota_warn own off = %+v", got)
	}
	if got := r("expiry_soon", global, own); got.Mode != "ask" {
		t.Errorf("expiry_soon with another kind off = %+v", got)
	}
	if got := r("expiry_soon", global, map[string]string{UserNoticeOffKey: `{"x":1}`}); got.Mode != "ask" {
		t.Errorf("a bad own value switched a kind off: %+v", got)
	}
}

func TestHasUserTelegramChats(t *testing.T) {
	s := openStatus(t, "usr_a")
	ctx := context.Background()
	if has, err := s.HasUserTelegramChats(ctx); err != nil || has {
		t.Fatalf("no chat: %v %v", has, err)
	}
	linkChatAt(t, s, "usr_a", 5)
	if has, err := s.HasUserTelegramChats(ctx); err != nil || !has {
		t.Fatalf("a chat: %v %v", has, err)
	}
}

// expiry_soon: one row per threshold crossed, once; a renewal is a new event; nothing for the past or for people with no chat.
func TestProduceExpirySoon(t *testing.T) {
	s := openStatus(t, "usr_a", "usr_late", "usr_old", "usr_nochat", "usr_off", "usr_forever")
	now := nowU()
	exp := now + 3*day - 60 // the 3-day mark passed a minute ago
	for _, u := range []string{"usr_a", "usr_late", "usr_old", "usr_nochat", "usr_off"} {
		setUser(t, s, u, `expires_at = ?`, exp)
	}
	setUser(t, s, "usr_old", `expires_at = ?`, now+3*day-25*hour) // the mark passed 25 hours ago: before the cut
	setUser(t, s, "usr_off", `disabled = 1, status = 'disabled'`)
	linkChatAt(t, s, "usr_a", now-10*day)
	linkChatAt(t, s, "usr_a", now-5*day) // the first chat counts
	linkChatAt(t, s, "usr_late", now-30) // linked after the mark
	linkChatAt(t, s, "usr_old", now-10*day)
	linkChatAt(t, s, "usr_off", now-10*day)
	linkChatAt(t, s, "usr_forever", now-10*day)

	got := produce(t, s, now, 100, statusPlan(nil))
	if got["expiry_soon"] != 1 {
		t.Fatalf("made %v", got)
	}
	wantKeys(t, s, "expiry_soon", fmt.Sprintf("expiry_soon:usr_a:%d:3", exp))
	n := noticeByDedupe(t, s, fmt.Sprintf("expiry_soon:usr_a:%d:3", exp))
	if n.Loud || n.Channels != UserNoticeTelegram || n.Approval != "" || !n.DueAt.Equal(statusNow) || n.ParamsJSON != fmt.Sprintf(`{"days":3,"expires":%d}`, exp) {
		t.Errorf("row = %+v", n)
	}

	// the same minute again, and a later one: no repeat
	if got := produce(t, s, now+60, 100, statusPlan(nil)); got["expiry_soon"] != 0 {
		t.Errorf("repeat made %v", got)
	}
	// the 1-day mark: usr_a and usr_late both have a chat by then and are inside the day; usr_old's term is further off
	got = produce(t, s, exp-day+10, 100, statusPlan(nil))
	wantKeys(t, s, "expiry_soon", fmt.Sprintf("expiry_soon:usr_a:%d:3", exp), fmt.Sprintf("expiry_soon:usr_a:%d:1", exp),
		fmt.Sprintf("expiry_soon:usr_late:%d:1", exp))
	if n := noticeByDedupe(t, s, fmt.Sprintf("expiry_soon:usr_a:%d:1", exp)); n.ParamsJSON != fmt.Sprintf(`{"days":1,"expires":%d}`, exp) {
		t.Errorf("1-day params = %s", n.ParamsJSON)
	}
	// a renewal is a new event with new keys, and the old ones stay: producing again changes nothing until the new marks
	setUser(t, s, "usr_a", `expires_at = ?`, exp+30*day)
	if got := produce(t, s, exp-day+20, 100, statusPlan(nil)); got["expiry_soon"] != 0 {
		t.Errorf("after the renewal made %v", got)
	}
	exp2 := exp + 30*day
	produce(t, s, exp2-3*day+5, 100, statusPlan(nil))
	if k := keys(t, s, "expiry_soon"); !contains(k, fmt.Sprintf("expiry_soon:usr_a:%d:3", exp2)) {
		t.Errorf("the renewed term got no row: %q", k)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func noticeByDedupe(t *testing.T, s *Store, dedupe string) UserNotice {
	t.Helper()
	n, err := scanUserNotice(s.R.QueryRowContext(context.Background(), `SELECT `+userNoticeColumns+` FROM user_notice WHERE dedupe = ?`, dedupe))
	if err != nil {
		t.Fatalf("notice %s: %v", dedupe, err)
	}
	return n
}

func TestProduceExpired(t *testing.T) {
	s := openStatus(t, "usr_a", "usr_late", "usr_old", "usr_nochat", "usr_live", "usr_off")
	now := nowU()
	setUser(t, s, "usr_a", `expires_at = ?, status = 'expired'`, now-60)
	setUser(t, s, "usr_late", `expires_at = ?, status = 'expired'`, now-600)
	setUser(t, s, "usr_old", `expires_at = ?, status = 'expired'`, now-25*hour)
	setUser(t, s, "usr_nochat", `expires_at = ?, status = 'expired'`, now-60)
	setUser(t, s, "usr_live", `expires_at = ?`, now+day)
	setUser(t, s, "usr_off", `expires_at = ?, disabled = 1, status = 'disabled'`, now-60)
	linkChatAt(t, s, "usr_a", now-10*day)
	linkChatAt(t, s, "usr_late", now-60) // linked after the term ended
	linkChatAt(t, s, "usr_old", now-10*day)
	linkChatAt(t, s, "usr_live", now-10*day)
	linkChatAt(t, s, "usr_off", now-10*day)

	if got := produce(t, s, now, 100, statusPlan(nil)); got["expired"] != 1 {
		t.Fatalf("made %v", got)
	}
	wantKeys(t, s, "expired", fmt.Sprintf("expired:usr_a:%d", now-60))
	n := noticeByDedupe(t, s, fmt.Sprintf("expired:usr_a:%d", now-60))
	if !n.Loud || n.ParamsJSON != fmt.Sprintf(`{"expires":%d}`, now-60) {
		t.Errorf("row = %+v", n)
	}
	if got := produce(t, s, now+60, 100, statusPlan(nil)); got["expired"] != 0 {
		t.Errorf("repeat made %v", got)
	}
	// renewed and ended again: a new term is a new event
	setUser(t, s, "usr_a", `expires_at = ?`, now+60)
	produce(t, s, now+120, 100, statusPlan(nil))
	if k := keys(t, s, "expired"); len(k) != 2 {
		t.Errorf("the second end of the term: %q", k)
	}
}

// quota_warn and quota_over: the crossing is read off the hourly traffic; use that was there before the chat is not news.
func TestProduceQuota(t *testing.T) {
	s := openStatus(t, "usr_recent", "usr_old", "usr_late", "usr_fresh", "usr_over", "usr_overold", "usr_stale", "usr_free")
	now := nowU()
	for _, u := range []string{"usr_recent", "usr_old", "usr_late", "usr_fresh"} {
		setUser(t, s, u, `quota_bytes = 1000, used_bytes = 850, period_start = ?`, now-20*day)
	}
	setUser(t, s, "usr_over", `quota_bytes = 1000, used_bytes = 1000, status = 'limited', period_start = ?`, now-20*day)
	setUser(t, s, "usr_overold", `quota_bytes = 1000, used_bytes = 1200, status = 'limited', period_start = ?`, now-20*day)
	setUser(t, s, "usr_stale", `quota_bytes = 1000, used_bytes = 1000, period_start = ?`, now-20*day) // status not yet recomputed: still active
	setUser(t, s, "usr_free", `quota_bytes = 0, used_bytes = 5000, period_start = ?`, now-20*day)
	for _, u := range []string{"usr_recent", "usr_old", "usr_over", "usr_overold", "usr_stale", "usr_free"} {
		linkChatAt(t, s, u, now-10*day)
	}
	linkChatAt(t, s, "usr_late", now-2*hour) // linked two hours ago
	linkChatAt(t, s, "usr_fresh", now-2*hour)
	bucket := func(user string, at, bytes int64) {
		execT(t, s, `INSERT INTO traffic_bucket (user_id, node_id, protocol, hour_start, bytes_up, bytes_down) VALUES (?, 'nod_1', 'hysteria2', ?, ?, 0)`, user, at, bytes)
	}
	bucket("usr_recent", now-3*hour, 200) // 650 before it, 850 after: crossed after the cut
	bucket("usr_old", now-30*hour, 900)   // the use is all older than a day: crossed long ago
	bucket("usr_late", now-10*hour, 900)  // crossed before the chat was linked
	bucket("usr_fresh", now-hour, 200)    // crossed after the chat was linked
	bucket("usr_over", now-hour, 300)
	bucket("usr_overold", now-40*hour, 1200)
	bucket("usr_stale", now-hour, 300)

	got := produce(t, s, now, 100, statusPlan(nil))
	if got["quota_warn"] != 2 || got["quota_over"] != 1 {
		t.Fatalf("made %v", got)
	}
	p := fmt.Sprintf("%d", now-20*day)
	wantKeys(t, s, "quota_warn", "quota_warn:usr_recent:"+p+":80", "quota_warn:usr_fresh:"+p+":80")
	wantKeys(t, s, "quota_over", "quota_over:usr_over:"+p)
	if n := noticeByDedupe(t, s, "quota_warn:usr_recent:"+p+":80"); n.Loud || n.ParamsJSON != fmt.Sprintf(`{"pct":80,"used":850,"quota":1000,"period":%s,"reset":"month"}`, p) {
		t.Errorf("warn row = %+v", n)
	}
	if n := noticeByDedupe(t, s, "quota_over:usr_over:"+p); !n.Loud || n.ParamsJSON != fmt.Sprintf(`{"used":1000,"quota":1000,"period":%s,"reset":"month"}`, p) {
		t.Errorf("over row = %+v", n)
	}
	if got := produce(t, s, now+60, 100, statusPlan(nil)); got["quota_warn"]+got["quota_over"] != 0 {
		t.Errorf("repeat made %v", got)
	}

	// a new period starts over: new keys, and the percent is part of the key
	setUser(t, s, "usr_recent", `period_start = ?, used_bytes = 100`, now+1)
	if got := produce(t, s, now+120, 100, statusPlan(nil)); got["quota_warn"] != 0 {
		t.Errorf("under the threshold in the new period made %v", got)
	}
	setUser(t, s, "usr_recent", `used_bytes = 900`)
	bucket("usr_recent", now+hour, 800)
	if got := produce(t, s, now+2*hour, 100, statusPlan(nil)); got["quota_warn"] != 1 {
		t.Errorf("the new period made %v", got)
	}
	plan := statusPlan(func(p map[string]UserNoticeKindSettings) {
		w := p["quota_warn"]
		w.Percent = 85
		p["quota_warn"] = w
	})
	// the percent is part of the key: a second threshold is a second event, for usr_fresh (850 of 1000) and for usr_recent's new period
	if got := produce(t, s, now+2*hour, 100, plan); got["quota_warn"] != 2 {
		t.Errorf("a second threshold made %v", got)
	}
	if k := keys(t, s, "quota_warn"); !contains(k, "quota_warn:usr_fresh:"+p+":85") {
		t.Errorf("keys = %q", k)
	}
}

// restored: only for a person who was sent "expired" or "quota_over", once, when their access is active again.
func TestProduceRestored(t *testing.T) {
	s := openStatus(t, "usr_a", "usr_b", "usr_c", "usr_d")
	now := nowU()
	for _, u := range []string{"usr_a", "usr_b", "usr_c", "usr_d"} {
		linkChatAt(t, s, u, now-10*day)
	}
	sent := func(id, user, kind, result string, doneAt int64) {
		execT(t, s, `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result)
			VALUES (?, ?, ?, ?, '{}', 1, 1, ?, ?, ?, ?)`, id, user, kind, "d-"+id, doneAt-5, doneAt-5, doneAt, result)
	}
	// usr_a was sent "expired", then "quota_over" later; usr_b's was dropped; usr_c's is still queued; usr_d was never told
	sent("n_a1", "usr_a", "expired", "sent", now-3*day)
	sent("n_a2", "usr_a", "quota_over", "sent", now-2*day)
	sent("n_b", "usr_b", "expired", "dropped", now-2*day)
	execT(t, s, `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at) VALUES ('n_c', 'usr_c', 'expired', 'd-n_c', '{}', 1, 1, 1, 1)`)
	for _, u := range []string{"usr_a", "usr_b", "usr_c", "usr_d"} {
		setUser(t, s, u, `status = 'expired'`)
	}

	// the access is not back: nothing
	if got := produce(t, s, now, 100, statusPlan(nil)); got["restored"] != 0 {
		t.Fatalf("while expired made %v", got)
	}
	for _, u := range []string{"usr_a", "usr_b", "usr_c", "usr_d"} {
		setUser(t, s, u, `status = 'active'`)
	}
	if got := produce(t, s, now, 100, statusPlan(nil)); got["restored"] != 1 {
		t.Fatalf("made %v", got)
	}
	wantKeys(t, s, "restored", "restored:n_a2") // the newest one only
	n := noticeByDedupe(t, s, "restored:n_a2")
	if n.UserID != "usr_a" || n.Loud || n.Channels != UserNoticeTelegram || n.ParamsJSON != `{"after":"quota_over","notice":"n_a2"}` {
		t.Errorf("row = %+v", n)
	}
	// again and again: once, and the older notice of the same person does not come back after it
	for i := 1; i <= 2; i++ {
		if got := produce(t, s, now+int64(i)*60, 100, statusPlan(nil)); got["restored"] != 0 {
			t.Errorf("repeat %d made %v", i, got)
		}
	}
	// a new end of the access that was sent, and a new return, is a new event
	sent("n_a3", "usr_a", "expired", "sent", now+3600)
	setUser(t, s, "usr_a", `status = 'expired'`)
	if got := produce(t, s, now+3700, 100, statusPlan(nil)); got["restored"] != 0 {
		t.Errorf("while expired again made %v", got)
	}
	setUser(t, s, "usr_a", `status = 'active'`)
	if got := produce(t, s, now+3800, 100, statusPlan(nil)); got["restored"] != 1 {
		t.Errorf("the second return made %v", got)
	}
	wantKeys(t, s, "restored", "restored:n_a2", "restored:n_a3")
	// the sweep lags behind the clock: stored "active" while the term ended is not a return
	sent("n_e", "usr_c", "expired", "sent", now+3000)
	setUser(t, s, "usr_c", `status = 'active', expires_at = ?`, now+3500)
	if got := produce(t, s, now+3600, 100, statusPlan(nil)); got["restored"] != 0 {
		t.Errorf("an ended term still stored as active made %v", got)
	}
	setUser(t, s, "usr_c", `expires_at = ?`, now+30*day)
	if got := produce(t, s, now+3700, 100, statusPlan(nil)); got["restored"] != 1 {
		t.Errorf("the return after the renewal made %v", got)
	}
	// a notice older than the journal keeps nothing alive
	sent("n_d", "usr_d", "expired", "sent", now-40*day)
	if got := produce(t, s, now+3900, 100, statusPlan(nil)); got["restored"] != 0 {
		t.Errorf("an old notice made %v", got)
	}
}

// off makes nothing, ask makes drafts, a person's own off is honoured, a kind with no Telegram channel is left alone, and a page
// is a page.
func TestProduceModesAndPages(t *testing.T) {
	s := openStatus(t, "usr_a", "usr_b", "usr_c")
	now := nowU()
	for _, u := range []string{"usr_a", "usr_b", "usr_c"} {
		setUser(t, s, u, `expires_at = ?, status = 'expired'`, now-60)
		linkChatAt(t, s, u, now-10*day)
	}
	execT(t, s, `INSERT INTO user_notify_override (user_id, key, value_json) VALUES ('usr_b', 'notice_off', '["expired","torrent"]')`)
	execT(t, s, `INSERT INTO user_notify_override (user_id, key, value_json) VALUES ('usr_c', 'notice_off', 'garbage')`) // not JSON: ignored

	if got := produce(t, s, now, 100, statusPlan(func(p map[string]UserNoticeKindSettings) {
		e := p["expired"]
		e.Mode = "off"
		p["expired"] = e
	})); got["expired"] != 0 || len(got) != len(UserStatusKinds)-1 {
		t.Fatalf("off made %v", got)
	}
	if got := produce(t, s, now, 100, statusPlan(func(p map[string]UserNoticeKindSettings) {
		e := p["expired"]
		e.Channels = UserNoticeApp
		p["expired"] = e
	})); got["expired"] != 0 {
		t.Fatalf("an app-only kind made %v", got)
	}

	ask := statusPlan(func(p map[string]UserNoticeKindSettings) {
		e := p["expired"]
		e.Mode, e.Loud = "ask", false
		p["expired"] = e
	})
	if got := produce(t, s, now, 1, ask); got["expired"] != 1 { // a page of one
		t.Fatalf("page 1 made %v", got)
	}
	if got := produce(t, s, now, 1, ask); got["expired"] != 1 {
		t.Fatalf("page 2 made %v", got)
	}
	if got := produce(t, s, now, 1, ask); got["expired"] != 0 { // usr_b switched it off
		t.Fatalf("page 3 made %v", got)
	}
	wantKeys(t, s, "expired", fmt.Sprintf("expired:usr_a:%d", now-60), fmt.Sprintf("expired:usr_c:%d", now-60))
	n := noticeByDedupe(t, s, fmt.Sprintf("expired:usr_a:%d", now-60))
	if n.Approval != UserNoticeApprovalPending || n.Loud || n.DraftID != "" {
		t.Errorf("draft = %+v", n)
	}
	// a draft is not sent until the owner approves it
	if ids := leaseIDs(t, s, statusNow.Add(time.Minute), 10); len(ids) != 0 {
		t.Errorf("a draft was leased: %v", ids)
	}
	if got := produce(t, s, now, 100, nil); got != nil {
		t.Errorf("an empty plan made %v", got)
	}
	if got, err := s.ProduceUserStatusNotices(context.Background(), statusNow, 0, ask); err != nil || got != nil {
		t.Errorf("no page: %v %v", got, err)
	}
	for _, d := range keys(t, s, "") {
		if strings.Contains(d, "usr_b") {
			t.Errorf("a person who switched it off got %s", d)
		}
	}
}

func TestUserStatusProofOnSQLite(t *testing.T) { userStatusProof(t, openTemp(t)) }
