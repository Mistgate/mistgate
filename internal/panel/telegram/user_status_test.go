package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// statusEnv is a sendEnv that speaks with the real status kinds, not the test ones.
func newStatusEnv(t *testing.T, opts ...option) *sendEnv {
	t.Helper()
	e := newSendEnv(t, opts...)
	e.svc.kinds = defaultUserKinds()
	return e
}

func (e *sendEnv) setUser(user, set string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.Exec(`UPDATE user SET `+set+` WHERE id = ?`, append(args, user)...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *sendEnv) produce() {
	e.t.Helper()
	if err := e.svc.ProduceUserStatus(context.Background()); err != nil {
		e.t.Fatalf("produce: %v", err)
	}
}

func (e *sendEnv) dedupes(kind string) []string {
	e.t.Helper()
	rows, err := e.st.R.Query(`SELECT dedupe FROM user_notice WHERE kind = ? ORDER BY dedupe`, kind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (e *sendEnv) resultOf(dedupe string) string {
	e.t.Helper()
	var r string
	if err := e.st.R.QueryRow(`SELECT result FROM user_notice WHERE dedupe = ?`, dedupe).Scan(&r); err != nil {
		e.t.Fatalf("notice %s: %v", dedupe, err)
	}
	return r
}

// The words are the owner's, as the mock shows them: the same numbers, the same dates, filled from the params.
func TestUserStatusTextsAreTheMocks(t *testing.T) {
	dec14 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC).Unix()
	dec1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix()
	kinds := defaultUserKinds()
	render := func(kind, lang string, p userParams) string { return kinds[kind].text(lang, p) }
	soon := userParams{"days": 3.0, "expires": float64(dec14)}
	for lang, want := range map[string]string{
		"ru": "Доступ закончится через 3 дня, 14 декабря. Чтобы продлить, напишите тому, кто вас подключил",
		"en": "Your access ends in 3 days, on December 14. To extend it, contact the person who set it up for you",
		"zh": "您的访问将在 3 天后（12 月 14 日）到期。如需续期，请联系为您开通的人",
	} {
		if got := render("expiry_soon", lang, soon); got != want {
			t.Errorf("expiry_soon %s = %q", lang, got)
		}
	}
	for lang, want := range map[string]string{
		"ru": "Доступ закончился 14 декабря. Устройства не подключатся, пока его не продлят",
		"en": "Your access ended on December 14. Devices won’t connect until it’s extended",
		"zh": "您的访问已于 12 月 14 日到期。续期之前设备将无法连接",
	} {
		if got := render("expired", lang, userParams{"expires": float64(dec14)}); got != want {
			t.Errorf("expired %s = %q", lang, got)
		}
	}
	quota := userParams{"pct": 80.0, "used": float64(80 << 30), "quota": float64(100 << 30), "period": float64(dec1), "reset": "month"}
	for lang, want := range map[string]string{
		"ru": "Потрачено 80% трафика: 80 ГБ из 100 ГБ. Новый период начнётся 1 января",
		"en": "You’ve used 80% of your data: 80 GB of 100 GB. A new period starts on January 1",
		"zh": "流量已使用 80%：100 GB 中的 80 GB。新周期将于 1 月 1 日开始",
	} {
		if got := render("quota_warn", lang, quota); got != want {
			t.Errorf("quota_warn %s = %q", lang, got)
		}
	}
	for lang, want := range map[string]string{
		"ru": "Трафик на этот период закончился. Доступ вернётся 1 января или раньше, если лимит увеличат",
		"en": "Your data for this period has run out. Access returns on January 1, or sooner if the limit is raised",
		"zh": "本周期流量已用完。访问将于 1 月 1 日恢复，若提高限额则会更早恢复",
	} {
		if got := render("quota_over", lang, quota); got != want {
			t.Errorf("quota_over %s = %q", lang, got)
		}
	}
	for lang, want := range map[string]string{
		"ru": "Доступ снова работает. Если устройство не подключается, откройте приложение и обновите его",
		"en": "Your access works again. If a device doesn’t connect, open the app and refresh it",
		"zh": "您的访问已恢复。如果设备无法连接，请打开应用并刷新",
	} {
		if got := render("restored", lang, userParams{}); got != want {
			t.Errorf("restored %s = %q", lang, got)
		}
	}

	// a quota that never starts over names no date; the numbers follow the quota and the language
	none := userParams{"days": 1.0, "expires": float64(dec14), "pct": 80.0, "used": float64(8 << 30), "quota": float64(10 << 30), "period": float64(dec1), "reset": "none"}
	if got := render("quota_warn", "en", none); got != "You’ve used 80% of your data: 8 GB of 10 GB" {
		t.Errorf("no new period: %q", got)
	}
	if got := render("quota_over", "ru", none); got != "Трафик закончился. Доступ вернётся, если лимит увеличат" {
		t.Errorf("over with no new period: %q", got)
	}
	if got := render("quota_warn", "ru", userParams{"pct": 80.0, "used": float64(1<<30 + 1<<29), "quota": float64(1 << 31), "reset": "none"}); !strings.Contains(got, "1,5 ГБ из 2 ГБ") || !strings.Contains(got, "75%") && !strings.Contains(got, "80%") {
		t.Errorf("a fraction of a gigabyte: %q", got)
	}

	// ru plural, the date and the days in the other languages
	for n, want := range map[int]string{1: "1 день", 2: "2 дня", 5: "5 дней", 11: "11 дней", 21: "21 день", 24: "24 дня", 112: "112 дней"} {
		if got := userDays("ru", n); got != want {
			t.Errorf("userDays(ru, %d) = %q", n, got)
		}
	}
	if userDays("en", 1) != "1 day" || userDays("en", 2) != "2 days" || userDate("tr", dec14) != "14 Aralık" || userDate("fa", dec14) != "۱۴ دسامبر" {
		t.Error("days and dates in en, tr, fa")
	}

	all := userParams{"days": 3.0, "expires": float64(dec14), "pct": 80.0, "used": float64(80 << 30), "quota": float64(100 << 30), "period": float64(dec1), "reset": "month"}
	// every text exists in all five languages and says what the bot may say: no link, none of the words the panel avoids
	for _, kind := range store.UserStatusKinds {
		for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
			for name, p := range map[string]userParams{"dated": all, "none": none} {
				s := render(kind, lang, p)
				low := strings.ToLower(s)
				if s == "" || strings.Contains(low, "vpn") || strings.Contains(low, "прокси") || strings.Contains(low, "обход") || strings.Contains(low, "http") ||
					strings.Contains(low, "t.me") || strings.ContainsAny(s, "<>&") {
					t.Errorf("%s/%s/%s: %q", kind, lang, name, s)
				}
			}
		}
	}
	// a row with no usable numbers says nothing (the sender drops it) rather than a sentence with a hole in it
	if render("expired", "en", userParams{}) != "" || render("expiry_soon", "en", userParams{}) != "" || render("quota_warn", "en", userParams{}) != "" {
		t.Error("a notice with no params was rendered")
	}
}

// From the state of a person to the message in their chat: made once, sent in their language, quiet or loud by kind.
func TestUserStatusEndToEnd(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	start := e.clk.now()

	// the 3-day mark passes after the chat was linked
	end := start.Add(3*24*time.Hour + time.Hour)
	e.setUser("usr_a", `expires_at = ?`, end.Unix())
	e.produce()
	if got := e.dedupes("expiry_soon"); len(got) != 0 {
		t.Fatalf("before the mark: %q", got)
	}
	e.clk.advance(2 * time.Hour)
	e.produce()
	e.produce()
	key := fmt.Sprintf("expiry_soon:usr_a:%d:3", end.Unix())
	if got := e.dedupes("expiry_soon"); len(got) != 1 || got[0] != key {
		t.Fatalf("after the mark: %q", got)
	}
	e.pass()
	msgs := e.utg.sentTo(500)
	want := "Your access ends in 3 days, on " + userDate("en", end.Unix()) + ". To extend it, contact the person who set it up for you"
	if len(msgs) != 1 || msgs[0] != want {
		t.Fatalf("messages = %q, want %q", msgs, want)
	}
	if m := e.sentMsgs(); !m[0].Silent {
		t.Error("expiry_soon is quiet by default")
	}

	// the term ends: loud, once; the sweep (here by hand) marks the person expired
	e.clk.advance(3*24*time.Hour + time.Hour)
	e.produce()
	if got := e.dedupes("expired"); len(got) != 1 {
		t.Fatalf("expired: %q", got)
	}
	e.pass()
	if got := e.utg.sentTo(500); len(got) != 2 || !strings.HasPrefix(got[1], "Your access ended on "+userDate("en", end.Unix())) {
		t.Fatalf("messages = %q", got)
	}
	if m := e.sentMsgs(); m[1].Silent {
		t.Error("expired is loud by default")
	}
	e.setUser("usr_a", `status = 'expired'`)
	e.produce()
	if e.dedupes("restored") != nil {
		t.Fatalf("restored while expired: %q", e.dedupes("restored"))
	}

	// the term is renewed: restored, quiet, once
	e.setUser("usr_a", `expires_at = ?, status = 'active'`, e.clk.now().Add(30*24*time.Hour).Unix())
	e.produce()
	e.produce()
	if got := e.dedupes("restored"); len(got) != 1 {
		t.Fatalf("restored: %q", got)
	}
	e.pass()
	got := e.utg.sentTo(500)
	if len(got) != 3 || got[2] != "Your access works again. If a device doesn’t connect, open the app and refresh it" {
		t.Fatalf("messages = %q", got)
	}
	if m := e.sentMsgs(); !m[2].Silent {
		t.Error("restored is quiet by default")
	}
	e.produce()
	if n := e.pass(); n != 0 {
		t.Errorf("a finished history made %d more notices", n)
	}
}

// A notice that is no longer true when its turn comes is not sent: renewed, a new period, a raised quota.
func TestUserStatusFreshChecks(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	now := e.clk.now()
	period := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Unix() // the monthly quota period that is running
	// a person at 85% of the quota whose 1-day mark passes now: a warning and that mark are made
	e.setUser("usr_a", `expires_at = ?, quota_bytes = 1000, used_bytes = 850, period_start = ?, quota_reset = 'month'`, now.Add(24*time.Hour).Unix(), period)
	e.clk.advance(time.Second)
	if _, err := e.st.W.Exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_1', 'n', 'n.example.com', 'active', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`INSERT INTO traffic_bucket (user_id, node_id, protocol, hour_start, bytes_up, bytes_down) VALUES ('usr_a', 'nod_1', 'hysteria2', ?, 300, 0)`,
		e.clk.now().Unix()/3600*3600); err != nil {
		t.Fatal(err)
	}
	e.produce()
	if len(e.dedupes("expiry_soon")) != 1 || len(e.dedupes("quota_warn")) != 1 {
		t.Fatalf("made %q and %q", e.dedupes("expiry_soon"), e.dedupes("quota_warn"))
	}

	// before they are sent: the term is renewed (the mark is no longer true) and the quota is raised
	e.setUser("usr_a", `expires_at = ?, quota_bytes = 100000`, e.clk.now().Add(60*24*time.Hour).Unix())
	e.pass()
	if got := e.utg.sentTo(500); len(got) != 0 {
		t.Errorf("stale notices were sent: %q", got)
	}
	for _, d := range append(e.dedupes("expiry_soon"), e.dedupes("quota_warn")...) {
		if r := e.resultOf(d); r != store.UserNoticeSkippedStale {
			t.Errorf("%s: %s", d, r)
		}
	}
	// and with the term and quota as they were, the same kinds are true
	for _, tc := range []struct {
		kind, params string
		set          string
		args         []any
		fresh        bool
	}{
		{"expired", `{"expires":%d}`, `expires_at = ?`, []any{now.Add(-time.Hour).Unix()}, true},
		{"expired", `{"expires":%d}`, `expires_at = ?`, []any{now.Add(time.Hour).Unix()}, false},
		{"expired", `{"expires":%d}`, `expires_at = ?, disabled = 1`, []any{now.Add(-time.Hour).Unix()}, false},
		{"expiry_soon", `{"days":3,"expires":%d}`, `expires_at = ?`, []any{now.Add(48 * time.Hour).Unix()}, true},
		{"quota_over", `{"period":` + fmt.Sprint(period) + `,"used":1000,"quota":1000,"reset":"month"}`, `quota_bytes = 1000, used_bytes = 1000, expires_at = NULL`, nil, true},
		{"quota_over", `{"period":` + fmt.Sprint(period) + `}`, `quota_bytes = 1000, used_bytes = 1000, expires_at = NULL, period_start = 1`, nil, false}, // the sweep has not run: the period is over
		{"quota_over", `{"period":1,"used":1000,"quota":1000,"reset":"month"}`, `quota_bytes = 1000, used_bytes = 1000, expires_at = NULL`, nil, false},
		{"quota_over", `{"period":` + fmt.Sprint(period) + `}`, `quota_bytes = 1000, used_bytes = 100, expires_at = NULL`, nil, false},
		{"quota_warn", `{"pct":80,"period":` + fmt.Sprint(period) + `}`, `quota_bytes = 1000, used_bytes = 900, expires_at = NULL`, nil, true},
		{"quota_warn", `{"pct":80,"period":` + fmt.Sprint(period) + `}`, `quota_bytes = 1000, used_bytes = 1000, expires_at = NULL`, nil, false}, // over: quota_over's
		{"restored", `{}`, `quota_bytes = 1000, used_bytes = 100, expires_at = NULL`, nil, true},
		{"restored", `{}`, `quota_bytes = 1000, used_bytes = 1000, expires_at = NULL`, nil, false},
	} {
		e.setUser("usr_a", `disabled = 0, quota_bytes = 0, used_bytes = 0, expires_at = NULL, period_start = ?`, period)
		params := tc.params
		if strings.Contains(params, "%d") {
			params = fmt.Sprintf(params, tc.args[0])
		}
		e.setUser("usr_a", tc.set, tc.args...)
		n := store.UserNotice{UserID: "usr_a", ParamsJSON: params}
		ok, err := defaultUserKinds()[tc.kind].fresh(context.Background(), e.svc, n)
		if err != nil || ok != tc.fresh {
			t.Errorf("%s %s with %s: fresh = %v, %v; want %v", tc.kind, params, tc.set, ok, err, tc.fresh)
		}
	}
	// a person who is gone: nothing to tell
	if ok, err := defaultUserKinds()["restored"].fresh(context.Background(), e.svc, store.UserNotice{UserID: "usr_gone"}); err != nil || ok {
		t.Errorf("a missing person: %v %v", ok, err)
	}
}

// A person with no chat gets nothing; the owner's settings decide: off makes nothing, ask makes a draft that does not go out, the
// per-person off is honoured; with no chat anywhere a pass reads one row.
func TestUserStatusModes(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.addUser("usr_none")
	ctx := context.Background()
	past := e.clk.now().Add(-time.Minute).Unix()
	for _, u := range []string{"usr_a", "usr_b", "usr_none"} {
		e.setUser(u, `expires_at = ?`, past)
	}
	e.produce() // no chat anywhere: nothing to do
	if len(e.dedupes("expired")) != 0 {
		t.Fatal("a person with no chat got a notice")
	}
	e.clk.advance(-time.Hour) // the chats are linked before the event
	e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_b", 600, "en")
	e.clk.advance(time.Hour)
	e.reset()

	set := func(kind, value string) {
		t.Helper()
		if err := e.st.SetUserNotifySetting(ctx, store.UserNoticeSettingPrefix+kind, value); err != nil {
			t.Fatal(err)
		}
	}
	set("expired", `{"mode":"off"}`)
	e.produce()
	if len(e.dedupes("expired")) != 0 {
		t.Fatal("an off kind made a notice")
	}
	set("expired", `{"mode":"ask","loud":false}`)
	if err := e.st.SetUserNotifyOverride(ctx, "usr_b", store.UserNoticeOffKey, `["expired"]`); err != nil {
		t.Fatal(err)
	}
	e.produce()
	got := e.dedupes("expired")
	if len(got) != 1 || got[0] != fmt.Sprintf("expired:usr_a:%d", past) {
		t.Fatalf("ask: %q (usr_b switched it off, usr_none has no chat)", got)
	}
	var approval string
	var loud bool
	if err := e.st.R.QueryRow(`SELECT approval, loud FROM user_notice WHERE kind = 'expired'`).Scan(&approval, &loud); err != nil || approval != store.UserNoticeApprovalPending || loud {
		t.Fatalf("draft: %q %v %v", approval, loud, err)
	}
	if n := e.pass(); n != 0 || len(e.utg.sentTo(500)) != 0 {
		t.Errorf("a draft went out: %d, %q", n, e.utg.sentTo(500))
	}
	set("expired", `{"mode":"auto"}`) // the draft stays what it is: one event, one row
	e.produce()
	if len(e.dedupes("expired")) != 1 {
		t.Errorf("a second row for the event: %q", e.dedupes("expired"))
	}
}

func TestUserStatusOnTheEdgeIsOneReadWithNoChat(t *testing.T) {
	e := newStatusEnv(t, func(c *Config) { c.Edge = true })
	e.addUser("usr_a")
	e.setUser("usr_a", `expires_at = ?`, e.clk.now().Add(-time.Minute).Unix())
	if err := e.svc.ProduceUserStatus(context.Background()); err != nil || len(e.dedupes("expired")) != 0 {
		t.Fatalf("no chat: %v %q", err, e.dedupes("expired"))
	}
	if _, err := e.st.W.Exec(`DELETE FROM user_notice`); err != nil {
		t.Fatal(err)
	}
	// the VPS loop makes a pass of its own and stops with its context
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.userStatusLoop(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the status loop did not stop")
	}
}

// The params are what the text is rendered from and a person's own data: no name, no chat id.
func TestUserStatusRowsHoldNoPersonalData(t *testing.T) {
	e := newStatusEnv(t)
	e.addUser("usr_a")
	e.setUser("usr_a", `name = 'Alice Example'`)
	e.joinChat("usr_a", 987654, "en")
	e.setUser("usr_a", `expires_at = ?`, e.clk.now().Add(-time.Second).Unix())
	e.produce()
	var params string
	if err := e.st.R.QueryRow(`SELECT params_json FROM user_notice WHERE kind = 'expired'`).Scan(&params); err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(params), &back); err != nil || len(back) != 1 || strings.Contains(params, "Alice") || strings.Contains(params, "987654") {
		t.Errorf("params = %s, %v", params, err)
	}
}
