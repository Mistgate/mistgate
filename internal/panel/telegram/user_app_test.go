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
