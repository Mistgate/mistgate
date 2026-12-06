package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The text of what the app shows is made by the tick, from the same renderers as Telegram's, in the language of the person's chat;
// the incident alert has the app bit only for a person with an app device that reports notify=on, and the edit row never.
func TestUserAppTextsOfIncidents(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	ctx := context.Background()
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.incidentUser("usr_b", map[int64]string{501: "en"})
	e.incidentUser("usr_c", map[int64]string{502: "en"})
	key := func(b byte) []byte { return []byte(strings.Repeat(string(rune('a'+b)), 32)) }
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, key(0))
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_b','usr_b',x'bb','link',?,1,1,1,'off')`, key(1))
	// usr_c has no app: the alert is for Telegram alone
	e.fall()
	e.produceIncidents()
	chans := func(user string) (c int) {
		e.t.Helper()
		if err := e.st.R.QueryRow(`SELECT channels FROM user_notice WHERE user_id = ? AND dedupe NOT LIKE '%:resolved'`, user).Scan(&c); err != nil {
			e.t.Fatal(user, err)
		}
		return c
	}
	if a, b, c := chans("usr_a"), chans("usr_b"), chans("usr_c"); a != 3 || b != 1 || c != 1 {
		t.Fatalf("channels = %d %d %d, want 3 1 1", a, b, c)
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
	if err != nil || len(events) != 1 || events[0].Text != incidentTemplates[0].ru || events[0].Kind != userKindIncident || events[0].ResolvedAt != 0 {
		t.Fatalf("events of usr_a: %+v %v", events, err)
	}
	if other, err := e.st.TakeUserAppEvents(ctx, "usr_b", "dev_usr_b", e.clk.now()); err != nil || len(other) != 0 {
		t.Fatalf("events of a person with no app on: %+v %v", other, err)
	}
	// the owner's own words, set later, are not in what was made; and a pass renders nothing twice
	if err := e.st.SetUserNotifySetting(ctx, store.UserIncidentsSettingKey, `{"own":"We are on it"}`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if again, _ := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now()); len(again) != 1 || again[0].Text != incidentTemplates[0].ru {
		t.Fatalf("a text made is made once: %+v", again)
	}
	// the incident ends: the event says when, and the "restored" edit row (Telegram's) is no event
	e.recover()
	e.produceIncidents()
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	events, err = e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
	if err != nil || len(events) != 1 || events[0].ResolvedAt == 0 {
		t.Fatalf("after the recovery: %+v %v", events, err)
	}
}

// The owner's own text of an approved notice is the event; it is cut at 1000 characters; a notice of a kind with no renderer and no
// text of the owner's is no event; the text is in the panel's language for a person with no chat.
func TestUserAppTextsOfOwnersWords(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	ctx := context.Background()
	long := strings.Repeat("я", appTextMaxRunes+50)
	for _, n := range []store.UserNotice{
		{ID: "b", Kind: "broadcast", ApprovalText: long, Approval: store.UserNoticeApprovalApproved, Loud: true},
		{ID: "t", Kind: "torrent"},
		{ID: "x", Kind: "expired"}, // a status notice: the app knows it itself, it is never rendered
	} {
		n.UserID, n.Dedupe, n.Channels, n.CreatedAt, n.DueAt, n.ParamsJSON = "usr_a", "d-"+n.ID, store.UserNoticeApp, e.clk.now(), e.clk.now(), "{}"
		if ok, err := e.st.EnqueueUserNotice(ctx, n); err != nil || !ok {
			t.Fatal(n.ID, ok, err)
		}
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
	if err != nil || len(events) != 1 || events[0].ID != "b" || len([]rune(events[0].Text)) != appTextMaxRunes || !events[0].Loud {
		t.Fatalf("events: %+v %v", events, err)
	}
	if left, err := e.st.UserNoticesToRender(ctx, e.clk.now(), 10); err != nil || len(left) != 0 {
		t.Fatalf("left to render: %v %v", left, err)
	}
}

// An alert whose incident ended while it waited is no event: the renderer gives it "" by the sender's own freshness rule. An alert
// the sender finds stale after it was rendered stays out of sync too.
func TestUserAppStaleIncidentIsNoEvent(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	ctx := context.Background()
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, []byte(strings.Repeat("a", 32)))
	events := func() []store.UserAppEvent {
		e.t.Helper()
		got, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
		if err != nil {
			e.t.Fatal(err)
		}
		return got
	}
	e.fall()
	e.produceIncidents()
	e.recover()
	e.produceIncidents() // the incident is over before the alert was rendered
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if got := events(); len(got) != 0 {
		t.Fatalf("an alert of an ended incident is an event: %+v", got)
	}
	var text *string
	if err := e.st.R.QueryRow(`SELECT app_text FROM user_notice WHERE dedupe NOT LIKE '%:resolved'`).Scan(&text); err != nil || text == nil || *text != "" {
		t.Fatalf("app_text of a stale alert = %v, %v; want the empty string (done, nothing to show)", text, err)
	}
}

func TestUserAppAlertStaleAfterRender(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	ctx := context.Background()
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, []byte(strings.Repeat("a", 32)))
	events := func() []store.UserAppEvent {
		e.t.Helper()
		got, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
		if err != nil {
			e.t.Fatal(err)
		}
		return got
	}
	// Rendered while true, found stale by the sender later: the result keeps it out of sync.
	e.fall()
	e.produceIncidents()
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if got := events(); len(got) != 1 {
		t.Fatalf("an open incident's alert: %+v", got)
	}
	e.recover()
	e.produceIncidents()
	if err := e.svc.SendUserNotices(ctx); err != nil {
		t.Fatal(err)
	}
	var result string
	if err := e.st.R.QueryRow(`SELECT result FROM user_notice WHERE app_text <> '' AND dedupe NOT LIKE '%:resolved'`).Scan(&result); err != nil || result != store.UserNoticeSkippedStale {
		t.Fatalf("result = %q, %v; want skipped_stale", result, err)
	}
	if got := events(); len(got) != 0 {
		t.Fatalf("an alert the sender skipped as stale is shown: %+v", got)
	}
}

// A failed read of the person's chats is not "no chat": the row stays unrendered for the next tick, and is then made in the chat's
// language, not the panel's.
func TestUserAppChatReadErrorRetries(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	ctx := context.Background()
	e.incidentUser("usr_a", map[int64]string{500: "en"})
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, []byte(strings.Repeat("a", 32)))
	e.fall()
	e.produceIncidents()
	e.exec(`ALTER TABLE user_telegram_chat RENAME TO user_telegram_chat_gone`)
	if err := e.svc.RenderUserAppNotices(ctx); err == nil {
		t.Fatal("a failed read of the chats is not reported")
	}
	if left, err := e.st.UserNoticesToRender(ctx, e.clk.now(), 10); err != nil || len(left) != 1 {
		t.Fatalf("left to render after the failure: %v %v", left, err)
	}
	e.exec(`ALTER TABLE user_telegram_chat_gone RENAME TO user_telegram_chat`)
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now())
	if err != nil || len(got) != 1 || got[0].Text != incidentTemplates[0].en {
		t.Fatalf("events: %+v %v; want the text in the chat's language", got, err)
	}
}

// An incident that only the app tells (no Telegram bit) and that ended before the owner approved it, with the owner's own words, is no
// event: the renderer checks it is still true whatever the text, and ends the row itself, as no sender will lease it.
func TestUserAppOnlyApprovedAfterRecovery(t *testing.T) {
	e := incidentEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"ask","channels":2}`})
	ctx := context.Background()
	e.incidentUser("usr_a", nil)
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, []byte(strings.Repeat("a", 32)))
	e.fall()
	e.produceIncidents()
	id := e.noticeOf(false)
	e.recover()
	e.produceIncidents() // the incident is over; the owner answers late
	if ok, err := e.st.SetUserNoticeApproval(ctx, id, store.UserNoticeApprovalApproved, "We are fixing it", e.clk.now()); err != nil || !ok {
		t.Fatal("approve", ok, err)
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	var channels int
	var text *string
	var result string
	var done int64
	if err := e.st.R.QueryRow(`SELECT channels, app_text, result, done_at FROM user_notice WHERE id = ?`, id).Scan(&channels, &text, &result, &done); err != nil {
		t.Fatal(err)
	}
	if channels != store.UserNoticeApp || text == nil || *text != "" || result != store.UserNoticeSkippedStale || done == 0 {
		t.Fatalf("channels %d, app_text %v, result %q, done_at %d; want 2, empty, skipped_stale, set", channels, text, result, done)
	}
	if got, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now()); err != nil || len(got) != 0 {
		t.Fatalf("a stale approved alert is shown: %+v %v", got, err)
	}
}

// The tick finishes a notice that only the app carries when it makes its text: sent with a text, dropped with none (as the sender
// calls a notice with nothing to say), at once, and the app still gets the event. A notice that Telegram also carries is the sender's,
// and one that waits for the owner is not rendered, so stays open.
func TestUserAppOnlyNoticeIsFinalized(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	ctx := context.Background()
	for _, n := range []store.UserNotice{
		{ID: "sent", Kind: "broadcast", ApprovalText: "Hello", Approval: store.UserNoticeApprovalApproved, Channels: store.UserNoticeApp},
		{ID: "empty", Kind: "torrent", Channels: store.UserNoticeApp},
		{ID: "both", Kind: "broadcast", ApprovalText: "Hello", Approval: store.UserNoticeApprovalApproved, Channels: store.UserNoticeApp | store.UserNoticeTelegram},
		{ID: "waits", Kind: "broadcast", ApprovalText: "Hello", Approval: store.UserNoticeApprovalPending, Channels: store.UserNoticeApp},
	} {
		n.UserID, n.Dedupe, n.CreatedAt, n.DueAt, n.ParamsJSON = "usr_a", "d-"+n.ID, e.clk.now(), e.clk.now(), "{}"
		if ok, err := e.st.EnqueueUserNotice(ctx, n); err != nil || !ok {
			t.Fatal(n.ID, ok, err)
		}
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"sent": store.UserNoticeSent, "empty": store.UserNoticeDropped, "both": "", "waits": ""} {
		st := e.state(id)
		if st.Result != want || st.Done.IsZero() != (want == "") {
			t.Errorf("%s: result %q done %v, want result %q", id, st.Result, st.Done, want)
		}
	}
	if got, err := e.st.TakeUserAppEvents(ctx, "usr_a", "dev_usr_a", e.clk.now()); err != nil || len(got) != 2 {
		t.Fatalf("events after the notices were finished: %+v %v", got, err)
	}
	if n, err := e.st.UserNoticeNotDeliveredCount(ctx, "usr_a"); err != nil || n != 0 { // app-only rows are never counted as not delivered
		t.Fatalf("not delivered: %d %v", n, err)
	}
}
