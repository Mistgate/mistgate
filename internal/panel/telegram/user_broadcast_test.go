package telegram

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

func TestValidateUserBroadcast(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		channels int
		want     string
	}{
		{"plain", "  hello  ", 0, ""},
		{"1000 runes", strings.Repeat("x", 1000), 0, ""},
		{"1000 runes of 3 bytes", strings.Repeat("中", 1000), 0, ""},
		{"1001 runes", strings.Repeat("x", 1001), 0, "too_long"},
		{"empty", "", 0, "empty"},
		{"blank", " \n\t ", 0, "empty"},
		{"a link, to both", "see https://example.com", 0, "link"},
		{"a link, to Telegram", "write t.me/x", store.UserNoticeTelegram, "link"},
		{"a bare domain", "Visit example.com", 0, "link"},
		{"a bare domain, to Telegram", "Visit example.com", store.UserNoticeTelegram, "link"},
		{"a bare domain, to the app only", "Visit example.com", store.UserNoticeApp, ""},
		{"no domain: a version, a tool, a number", "Node.js v2.0 needs 5.5 GB, т.е. a lot", 0, ""},
		{"a link, to the app only", "see https://example.com", store.UserNoticeApp, ""},
		{"a link, to Telegram and the app", "WWW.example.com", 3, "link"},
	}
	for _, tc := range cases {
		got, problem := ValidateUserBroadcast(tc.text, tc.channels)
		if problem != tc.want || (problem == "" && got != strings.TrimSpace(tc.text)) {
			t.Errorf("%s: %q, %q; want %q", tc.name, got, problem, tc.want)
		}
	}
}

func TestBroadcastRegistered(t *testing.T) {
	k, ok := defaultUserKinds()[userKindBroadcast]
	if !ok || k.text("en", userParams{"text": "hello\nworld"}) != "hello\nworld" {
		t.Fatal("broadcast renderer missing or changed text")
	}
}

// A broadcast is a message of its own, with the text as the owner wrote it, never glued to another notice of the person.
func TestUserBroadcastSentSeparately(t *testing.T) {
	e := newSendEnv(t)
	e.svc.kinds[userKindBroadcast] = defaultUserKinds()[userKindBroadcast] // the real renderer, next to the test kinds
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	_, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{
		ID: "broadcast", UserID: "usr_a", Kind: userKindBroadcast, Dedupe: "broadcast",
		ParamsJSON: `{"want":3}`, ApprovalText: "Hello\nworld", Channels: store.UserNoticeTelegram,
		CreatedAt: e.clk.now(), DueAt: e.clk.now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.noticeFor("other", "usr_a", "expired", false, "{}", store.UserNoticeTelegram)
	e.pass()
	msgs := e.utg.sentTo(500)
	if len(msgs) != 2 || (msgs[0] != "Hello\nworld" && msgs[1] != "Hello\nworld") || strings.Contains(msgs[0]+msgs[1], "Hello\nworld\n") {
		t.Fatalf("messages: %q", msgs)
	}
}

// The whole way: the owner sends, the people with an unmuted chat get the text as written, the one who muted gets nothing, the
// app's text is the same, and the pause holds a second send.
func TestUserBroadcastEndToEnd(t *testing.T) {
	e := newSendEnv(t)
	e.svc.kinds = defaultUserKinds()
	ctx := context.Background()
	owner := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))
	for _, u := range []string{"usr_a", "usr_b", "usr_c", "usr_d", "usr_e"} {
		e.addUser(u)
	}
	e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_b", 501, "ru")
	muted := e.joinChat("usr_c", 502, "en")
	if err := e.st.SetUserTelegramChatMuted(ctx, "usr_c", muted, true); err != nil {
		t.Fatal(err)
	}
	// usr_d has only the app, usr_e nothing
	if _, err := e.st.W.Exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_d','usr_d',x'dd','link',?,1,1,1,'on')`, []byte(strings.Repeat("d", 32))); err != nil {
		t.Fatal(err)
	}
	e.reset()

	text := "Works tonight: 00:00-02:00 & a <short> break"
	check, err := e.svc.CheckUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: text})
	if err != nil || check.Problem != "" || check.Reach != 3 || check.NoChannel != 2 || check.Telegram != 2 || check.App != 1 {
		t.Fatalf("check: %+v %v", check, err)
	}
	id, reach, next, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "  " + text + "\n", Loud: true})
	if err != nil || id == "" || reach != 3 || !next.Equal(e.clk.now().Add(10*time.Minute)) {
		t.Fatalf("send: %q %d %v %v", id, reach, next, err)
	}
	e.pass()
	want := "Works tonight: 00:00-02:00 &amp; a &lt;short&gt; break" // plain text, the way HTML mode shows it as written
	for chat, n := range map[int64]int{500: 1, 501: 1, 502: 0} {
		if got := e.utg.sentTo(chat); len(got) != n || (n == 1 && got[0] != want) {
			t.Errorf("chat %d: %q", chat, got)
		}
	}
	// the app's text is the owner's text, as written
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := e.st.TakeUserAppEvents(ctx, "usr_d", "app_d", e.clk.now())
	if err != nil || len(events) != 1 || events[0].Text != text || events[0].Kind != "broadcast" || !events[0].Loud {
		t.Fatalf("the app's event: %+v %v", events, err)
	}
	sum, _, err := e.svc.UserBroadcastSummary(owner, "")
	if err != nil || sum.ID != id || sum.People != 3 || sum.Sent != 2 || sum.Pending != 0 || sum.AppTaken != 1 || sum.Text != text {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	// the pause: a second send is refused, Check says so with the numbers
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "again"}); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "too_soon") {
		t.Fatalf("second send: %v", err)
	}
	if c, _ := e.svc.CheckUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "again"}); c.Problem != "too_soon" || c.Next.IsZero() || c.Reach != 3 {
		t.Fatalf("check inside the pause: %+v", c)
	}
	e.clk.advance(10 * time.Minute)
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "users", IDs: []string{"usr_e"}, Text: "nobody"}); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "nobody") {
		t.Fatalf("a person with no channel: %v", err)
	}
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "users", Text: "empty audience"}); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "nobody") {
		t.Fatalf("an empty audience: %v", err)
	}
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: strings.Repeat("x", 1001)}); connectCode(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "too_long") {
		t.Fatalf("a long text: %v", err)
	}
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "see t.me/x"}); connectCode(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "link") {
		t.Fatalf("a link: %v", err)
	}
	if _, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "everyone", Text: "x"}); connectCode(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "audience_invalid") {
		t.Fatalf("an audience: %v", err)
	}
	if audit := strings.Join(e.auditActions(), "\n"); !strings.Contains(audit, "user_broadcast_send") || strings.Contains(audit, "Works tonight") {
		t.Fatalf("audit:\n%s", audit)
	}
}

// A person who muted their only chat after the audience was chosen got nothing by Telegram: the row does not end as "sent" and the
// summary does not count it so; the app part of the same row is still counted.
func TestUserBroadcastMutedAfterTheSelection(t *testing.T) {
	e := newSendEnv(t)
	e.svc.kinds = defaultUserKinds()
	ctx := context.Background()
	owner := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))
	for _, u := range []string{"usr_a", "usr_b"} {
		e.addUser(u)
	}
	chatA := e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_b", 501, "en")
	// usr_a has the app too, usr_b only the chat
	if _, err := e.st.W.Exec(`INSERT INTO device (id,user_id,hwid_hash,kind,key_hash,first_seen_at,last_seen_at,created_at,app_notify) VALUES ('app_a','usr_a',x'aa','link',?,1,1,1,'on')`, []byte(strings.Repeat("a", 32))); err != nil {
		t.Fatal(err)
	}
	e.reset()
	id, reach, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "Hello"})
	if err != nil || reach != 2 {
		t.Fatalf("send: %q %d %v", id, reach, err)
	}
	if err := e.st.SetUserTelegramChatMuted(ctx, "usr_a", chatA, true); err != nil { // muted after the choice
		t.Fatal(err)
	}
	e.pass()
	if got := e.utg.sentTo(500); len(got) != 0 {
		t.Fatalf("a muted chat was written to: %q", got)
	}
	if got := e.utg.sentTo(501); len(got) != 1 {
		t.Fatalf("the other chat: %q", got)
	}
	var result string
	if err := e.st.R.QueryRow(`SELECT result FROM user_notice WHERE user_id = 'usr_a' AND kind = 'broadcast'`).Scan(&result); err != nil || result == store.UserNoticeSent || result == "" {
		t.Fatalf("the row of the muted person ended as %q: %v", result, err)
	}
	if err := e.svc.RenderUserAppNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, err := e.st.TakeUserAppEvents(ctx, "usr_a", "app_a", e.clk.now()); err != nil || len(ev) != 1 {
		t.Fatalf("the app part: %+v %v", ev, err)
	}
	sum, _, err := e.svc.UserBroadcastSummary(owner, id)
	if err != nil || sum.People != 2 || sum.Sent != 1 || sum.Blocked != 1 || sum.Pending != 0 || sum.AppTaken != 1 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
}

// Only the owner sends. A helper or a token that has no approved plan of user_broadcast is refused; they and every admin may check and read.
func TestUserBroadcastWhoMay(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	helper := e.ctxAs(e.addAdmin("adm_h", "Helper", store.RoleHelper))
	req := store.UserBroadcast{Audience: "all", Text: "hello"}
	if _, _, _, err := e.svc.SendUserBroadcast(helper, req); connectCode(err) != connect.CodePermissionDenied {
		t.Fatalf("a helper sends: %v", err)
	}
	if _, _, _, err := e.svc.SendUserBroadcast(context.Background(), req); connectCode(err) != connect.CodeUnauthenticated {
		t.Fatalf("nobody sends: %v", err)
	}
	if c, err := e.svc.CheckUserBroadcast(helper, req); err != nil || c.Reach != 1 {
		t.Fatalf("a helper checks: %+v %v", c, err)
	}
	if _, _, err := e.svc.UserBroadcastSummary(helper, ""); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_notice`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused send wrote %d rows, %v", n, err)
	}
}

// Two owners send together: one passes.
func TestUserBroadcastConcurrentSends(t *testing.T) {
	e := newSendEnv(t)
	owner := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed, soon := 0, 0
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, err := e.svc.SendUserBroadcast(owner, store.UserBroadcast{Audience: "all", Text: "hello"})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				passed++
			} else if strings.Contains(err.Error(), "too_soon") {
				soon++
			} else {
				t.Errorf("send: %v", err)
			}
		}()
	}
	wg.Wait()
	if passed != 1 || soon != 3 {
		t.Fatalf("passed %d, too soon %d", passed, soon)
	}
}
