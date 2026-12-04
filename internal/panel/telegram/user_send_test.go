package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// sendEnv is a userEnv whose waits are recorded and cost nothing, with a few kinds of notice registered.
type sendEnv struct {
	*userEnv
	mu    sync.Mutex
	waits []time.Duration
	logs  *lockedBuf
}

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newSendEnv(t *testing.T, opts ...option) *sendEnv {
	t.Helper()
	logs := &lockedBuf{}
	se := &sendEnv{logs: logs}
	all := append([]option{func(c *Config) {
		c.Log = slog.New(slog.NewTextHandler(logs, nil))
		c.Wait = func(ctx context.Context, d time.Duration, _ <-chan struct{}) bool {
			se.mu.Lock()
			se.waits = append(se.waits, d)
			se.mu.Unlock()
			select {
			case <-ctx.Done():
				return false
			case <-time.After(2 * time.Millisecond):
				return true
			}
		}
	}}, opts...)
	se.userEnv = newUserEnv(t, all...)
	se.setUserBot()
	se.svc.kinds = map[string]userKind{
		"expired": {text: func(lang string, _ userParams) string {
			return map[string]string{"ru": "Срок вышел", "en": "Expired"}[lang] + "." + lang
		}},
		"quota_warn": {text: func(lang string, p userParams) string { return fmt.Sprintf("Traffic %v%% (%s)", p["pct"], lang) }},
		"broadcast":  {text: func(_ string, p userParams) string { s, _ := p["text"].(string); return s }},
		"renewed": {text: func(string, userParams) string { return "never" },
			fresh: func(context.Context, *Service, store.UserNotice) (bool, error) { return false, nil }},
		"broken_check": {text: func(string, userParams) string { return "never" },
			fresh: func(context.Context, *Service, store.UserNotice) (bool, error) { return false, errors.New("boom") }},
	}
	return se
}

func (e *sendEnv) maxWait() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	var m time.Duration
	for _, d := range e.waits {
		m = max(m, d)
	}
	return m
}

// notice enqueues a notice for Telegram and the app that is due now.
func (e *sendEnv) notice(id, user, kind string, loud bool, params string) {
	e.t.Helper()
	e.noticeFor(id, user, kind, loud, params, store.UserNoticeTelegram|store.UserNoticeApp)
}

func (e *sendEnv) noticeFor(id, user, kind string, loud bool, params string, channels int) {
	e.t.Helper()
	if params == "" {
		params = "{}"
	}
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: id, UserID: user, Kind: kind, Dedupe: "d-" + id, ParamsJSON: params,
		Loud: loud, Channels: channels, CreatedAt: e.clk.now(), DueAt: e.clk.now()})
	if err != nil || !ok {
		e.t.Fatalf("enqueue %s: %v %v", id, ok, err)
	}
}

// pass runs one pass of the sender and fails the test on an error.
func (e *sendEnv) pass() int {
	e.t.Helper()
	n, err := e.svc.sendUserNotices(context.Background())
	if err != nil {
		e.t.Fatalf("pass: %v", err)
	}
	return n
}

// reset forgets what the fake Telegram has received so far (the welcomes of the joins).
func (e *sendEnv) reset() {
	e.utg.mu.Lock()
	e.utg.sent = nil
	e.utg.calls["sendMessage"] = 0
	e.utg.mu.Unlock()
}

// joinAll links a chat with a language for a person and says its row id.
func (e *sendEnv) joinChat(user string, chat int64, lang string) string {
	e.t.Helper()
	e.join(user, chat, lang)
	e.clk.advance(time.Second) // chats are listed by the time they were linked: a second apart, in the order of the calls
	for _, c := range e.chats(user) {
		if id, _ := e.svc.openChatID(c); id == chat {
			return c.ID
		}
	}
	e.t.Fatalf("chat %d did not link", chat)
	return ""
}

type noticeState struct {
	Done, Due           time.Time
	Result, Refs, Lease string
	TGSent, Attempts    int
}

func (e *sendEnv) state(id string) noticeState {
	e.t.Helper()
	var s noticeState
	var done, due int64
	err := e.st.R.QueryRow(`SELECT done_at, due_at, result, tg_message_refs, lease_id, tg_sent, attempts FROM user_notice WHERE id = ?`, id).
		Scan(&done, &due, &s.Result, &s.Refs, &s.Lease, &s.TGSent, &s.Attempts)
	if err != nil {
		e.t.Fatalf("notice %s: %v", id, err)
	}
	if done > 0 {
		s.Done = time.Unix(done, 0).UTC()
	}
	s.Due = time.Unix(due, 0).UTC()
	return s
}

func (e *sendEnv) refs(id string) map[string]int64 {
	e.t.Helper()
	m := map[string]int64{}
	if err := json.Unmarshal([]byte(e.state(id).Refs), &m); err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *sendEnv) sentMsgs() []sentMsg {
	e.utg.mu.Lock()
	defer e.utg.mu.Unlock()
	return append([]sentMsg(nil), e.utg.sent...)
}

func (e *sendEnv) plan(p ...planned) {
	e.utg.mu.Lock()
	e.utg.sendPlan = p
	e.utg.mu.Unlock()
}

// Notices of one person become one message per chat, in the language of the chat, loud when any line is loud; a chat that is not
// known to Telegram's languages gets the panel's. The result keeps the message ids by chat row id, never the chat id.
func TestUserSendGluesPerChatInItsLanguageAndSound(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	ruChat := e.joinChat("usr_a", 500, "ru")
	enChat := e.joinChat("usr_a", 501, "en")
	e.joinChat("usr_b", 600, "en")
	oddChat := e.joinChat("usr_b", 601, "en")
	if err := e.st.SetUserTelegramChatLang(context.Background(), "usr_b", oddChat, "xx"); err != nil {
		t.Fatal(err)
	}
	e.reset()

	e.notice("n1", "usr_a", "expired", true, "")
	e.notice("n2", "usr_a", "quota_warn", false, `{"pct": 80}`)
	e.notice("n3", "usr_b", "quota_warn", false, `{"pct": 90}`)
	if n := e.pass(); n != 3 {
		t.Fatalf("the pass took %d notices", n)
	}

	got := e.sentMsgs()
	if len(got) != 4 {
		t.Fatalf("%d messages, want one per chat: %+v", len(got), got)
	}
	ru, en := e.utg.sentTo(500), e.utg.sentTo(501)
	if len(ru) != 1 || ru[0] != "Срок вышел.ru\n\nTraffic 80% (ru)" || len(en) != 1 || en[0] != "Expired.en\n\nTraffic 80% (en)" {
		t.Errorf("a: ru = %q, en = %q", ru, en)
	}
	panelLang, _ := e.svc.panel(context.Background())
	if msg := only(t, e.utg.sentTo(601)); msg != fmt.Sprintf("Traffic 90%% (%s)", userLang("xx", string(panelLang))) {
		t.Errorf("a chat of an unknown language got %q", msg)
	}
	for _, m := range got {
		loud := m.Chat == 500 || m.Chat == 501
		if m.Silent == loud {
			t.Errorf("chat %d: silent = %v, but loud = %v (one loud line makes the message loud, none makes it silent)", m.Chat, m.Silent, loud)
		}
	}

	for _, id := range []string{"n1", "n2"} {
		st := e.state(id)
		refs := e.refs(id)
		if st.Result != store.UserNoticeSent || st.TGSent != 2 || st.Lease != "" || len(refs) != 2 || refs[ruChat] == 0 || refs[enChat] == 0 || refs[ruChat] == refs[enChat] {
			t.Errorf("%s: %+v refs %v", id, st, refs)
		}
		if strings.Contains(st.Refs, "500") || strings.Contains(st.Refs, "501") {
			t.Errorf("%s: the refs hold a Telegram chat id: %s", id, st.Refs)
		}
	}
	if st := e.state("n3"); st.Result != store.UserNoticeSent || st.TGSent != 2 {
		t.Errorf("n3: %+v", st)
	}
	for _, c := range e.chats("usr_a") {
		if !c.LastSentAt.Equal(e.clk.now()) {
			t.Errorf("a chat that got a message has last_sent_at %v", c.LastSentAt)
		}
	}
	// nothing is left: another pass costs no call
	calls := e.utg.count("sendMessage")
	if n := e.pass(); n != 0 || e.utg.count("sendMessage") != calls {
		t.Errorf("an empty outbox: %d notices, %d new calls", n, e.utg.count("sendMessage")-calls)
	}
}

// /mute holds announcements only: the other notices still come.
func TestUserSendMutedChatSkipsOnlyBroadcast(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.joinChat("usr_a", 500, "en")
	talk := e.joinChat("usr_a", 501, "en")
	quiet := e.joinChat("usr_b", 600, "en")
	if err := e.svc.st.SetUserTelegramChatMuted(context.Background(), "usr_a", talk, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.st.SetUserTelegramChatMuted(context.Background(), "usr_b", quiet, true); err != nil {
		t.Fatal(err)
	}
	e.reset()
	e.notice("b1", "usr_a", "broadcast", false, `{"text":"Maintenance tonight"}`)
	e.notice("b2", "usr_a", "expired", true, "")
	e.notice("b3", "usr_b", "broadcast", false, `{"text":"Maintenance tonight"}`)
	e.pass()

	if got := e.utg.sentTo(500); len(got) != 2 || got[0] != "Maintenance tonight" || got[1] != "Expired.en" {
		t.Errorf("the chat that listens: %q", got)
	}
	if got := e.utg.sentTo(501); len(got) != 1 || got[0] != "Expired.en" {
		t.Errorf("the muted chat: %q, want the notice that is not an announcement", got)
	}
	if got := e.utg.sentTo(600); len(got) != 0 {
		t.Errorf("a person whose only chat is muted got an announcement: %q", got)
	}
	if st := e.state("b3"); st.Result != store.UserNoticeUnlinked || st.TGSent != 0 { // nothing went out: not "sent"
		t.Errorf("an announcement nobody was to get: %+v", st)
	}
	if st := e.state("b1"); st.TGSent != 1 {
		t.Errorf("b1: %+v", st)
	}
}

// A notice for the app alone is not the sender's: it stays unleased and unfinished for the app to pull; one for both channels
// finishes with Telegram and is still the app's.
func TestUserSendLeavesAppOnlyNoticesAlone(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.noticeFor("app", "usr_a", "expired", true, "", store.UserNoticeApp)
	if n := e.pass(); n != 0 || e.utg.count("sendMessage") != 0 {
		t.Fatalf("an app-only notice: %d taken, %d sent", n, e.utg.count("sendMessage"))
	}
	e.notice("both", "usr_a", "expired", true, "")
	if n := e.pass(); n != 1 {
		t.Fatalf("pass took %d, want the notice with Telegram only", n)
	}
	if st := e.state("app"); !st.Done.IsZero() || st.Lease != "" || st.Result != "" {
		t.Errorf("the app-only notice was touched: %+v", st)
	}
	if st := e.state("both"); st.Result != store.UserNoticeSent {
		t.Errorf("both: %+v", st)
	}
	pulled, err := e.st.UserNoticesToRender(context.Background(), e.clk.now(), 10)
	if err != nil || len(pulled) != 0 {
		t.Errorf("the app channel has %d notices to render, %v; status notices are excluded", len(pulled), err)
	}
}

// A kind the sender does not know is dropped with a code, never sent raw; a notice that is no longer true is skipped as stale.
func TestUserSendUnknownAndStaleKinds(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.notice("mystery", "usr_a", "mystery_kind", true, `{"secret":"do not print"}`)
	e.notice("old", "usr_a", "renewed", true, "")
	e.notice("sick", "usr_a", "broken_check", true, "")
	e.notice("fine", "usr_a", "expired", true, "")
	e.pass()
	if st := e.state("mystery"); st.Result != store.UserNoticeDropped {
		t.Errorf("unknown kind: %+v", st)
	}
	if st := e.state("old"); st.Result != store.UserNoticeSkippedStale {
		t.Errorf("stale: %+v", st)
	}
	// a check that failed is not an answer: the notice waits and keeps its attempts
	if st := e.state("sick"); st.Result != "" || st.Attempts != 0 || !st.Due.Equal(e.clk.now().Add(time.Minute)) {
		t.Errorf("a failed freshness check: %+v", st)
	}
	if got := only(t, e.utg.sentTo(500)); got != "Expired.en" {
		t.Errorf("message = %q", got)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "user_telegram_kind_unknown") || strings.Contains(logs, "do not print") || strings.Contains(logs, "Expired") {
		t.Errorf("logs: %s", logs)
	}
}

// 429 stops the pass, nothing is spent, and the notices come back when Telegram said.
func TestUserSendRateLimitWaitsRetryAfter(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_b", 600, "en")
	e.reset()
	e.notice("a", "usr_a", "expired", true, "")
	e.notice("b", "usr_b", "expired", true, "")
	e.plan(planned{status: 429, retryAfter: 7, desc: "Too Many Requests: retry after 7"})
	e.pass()
	for _, id := range []string{"a", "b"} {
		st := e.state(id)
		if st.Result != "" || st.Attempts != 0 || st.Lease != "" || !st.Due.Equal(e.clk.now().Add(7*time.Second)) {
			t.Errorf("%s after 429: %+v", id, st)
		}
	}
	if e.utg.count("sendMessage") != 1 {
		t.Errorf("%d sends after a 429, the pass should have stopped", e.utg.count("sendMessage"))
	}
	if n := e.pass(); n != 0 {
		t.Errorf("a notice is taken before retry_after: %d", n)
	}
	e.clk.advance(7 * time.Second)
	if n := e.pass(); n != 2 {
		t.Fatalf("after retry_after: %d notices", n)
	}
	if e.state("a").Result != store.UserNoticeSent || e.state("b").Result != store.UserNoticeSent || len(e.sentMsgs()) != 2 {
		t.Errorf("after the wait: %+v %+v", e.state("a"), e.state("b"))
	}
	if !strings.Contains(e.logs.String(), "user_telegram_rate_limited") {
		t.Errorf("no code in the logs: %s", e.logs.String())
	}
}

// A server error is tried again after 1, 2, 4 ... 64 minutes; the eighth failure drops the notice.
func TestUserSendRetriesThenDrops(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.notice("n", "usr_a", "expired", true, "")
	for attempt := 1; attempt <= 8; attempt++ {
		e.plan(planned{status: 502, desc: "Bad Gateway"})
		if n := e.pass(); n != 1 {
			t.Fatalf("attempt %d: the pass took %d notices", attempt, n)
		}
		st := e.state("n")
		if attempt < 8 {
			pause := time.Duration(1<<(attempt-1)) * time.Minute
			if st.Result != "" || st.Attempts != attempt || !st.Due.Equal(e.clk.now().Add(pause)) || st.Lease != "" {
				t.Fatalf("attempt %d: %+v, want a retry in %v", attempt, st, pause)
			}
			e.clk.advance(pause - time.Second)
			if n := e.pass(); n != 0 {
				t.Fatalf("attempt %d: taken a second early", attempt)
			}
			e.clk.advance(time.Second)
		} else if st.Result != store.UserNoticeDropped || st.TGSent != 0 {
			t.Fatalf("the eighth failure: %+v", st)
		}
	}
	if e.utg.count("sendMessage") != 8 {
		t.Errorf("%d attempts, want 8", e.utg.count("sendMessage"))
	}
	if !strings.Contains(e.logs.String(), "user_telegram_notice_dropped") {
		t.Errorf("logs: %s", e.logs.String())
	}
}

// The person blocked the bot: that chat is forgotten and the others still get it; with none left the notice is "unlinked".
func TestUserSendForgetsChatsThatAreGone(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.addUser("usr_c")
	e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_a", 501, "en")
	e.joinChat("usr_b", 600, "en")
	e.reset()
	e.notice("a", "usr_a", "expired", true, "")
	e.notice("b", "usr_b", "expired", true, "")
	e.notice("c", "usr_c", "expired", true, "") // no chat at all
	e.plan(planned{status: 403, desc: "Forbidden: bot was blocked by the user"}, planned{}, planned{status: 400, desc: "Bad Request: chat not found"})
	e.pass()

	if counts, err := e.st.UserNoticeWeekCounts(context.Background(), e.clk.now()); err != nil || counts.Blocked != 2 {
		t.Errorf("blocked audit: %+v %v", counts, err)
	}
	if chats := e.chats("usr_a"); len(chats) != 1 {
		t.Fatalf("usr_a has %d chats, the blocked one should be gone", len(chats))
	} else if id, _ := e.svc.openChatID(chats[0]); id != 501 {
		t.Errorf("the chat left is %d", id)
	}
	if len(e.chats("usr_b")) != 0 {
		t.Error("a chat that is not found stays linked")
	}
	if st := e.state("a"); st.Result != store.UserNoticeSent || st.TGSent != 1 {
		t.Errorf("a: %+v", st)
	}
	for _, id := range []string{"b", "c"} {
		if st := e.state(id); st.Result != store.UserNoticeUnlinked || st.TGSent != 0 || st.Attempts != 0 {
			t.Errorf("%s: %+v", id, st)
		}
	}
	if got := e.utg.sentTo(501); len(got) != 1 {
		t.Errorf("the chat that is fine got %q", got)
	}
}

// A refused token costs no attempt: the card says so, the queue waits, and a later success clears it.
func TestUserSendUnauthorizedWaitsWithoutSpendingAttempts(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.notice("n", "usr_a", "expired", true, "")
	e.utg.mu.Lock()
	e.utg.badToken = true
	e.utg.mu.Unlock()
	for range 3 {
		e.pass()
		e.clk.advance(time.Minute)
	}
	if st := e.state("n"); st.Result != "" || st.Attempts != 0 || st.Lease != "" {
		t.Errorf("after three refusals: %+v", st)
	}
	b, _ := e.st.UserTelegramBot(context.Background())
	if b.LastError != "unauthorized" {
		t.Errorf("the card says %q", b.LastError)
	}
	if c, err := e.svc.userBotStatus(context.Background()); err != nil || c.State != "unauthorized" {
		t.Errorf("state = %q, %v", c.State, err)
	}
	if !strings.Contains(e.logs.String(), "user_telegram_unauthorized") || strings.Contains(e.logs.String(), testToken) {
		t.Errorf("logs: %s", e.logs.String())
	}

	e.utg.mu.Lock()
	e.utg.badToken = false
	e.utg.mu.Unlock()
	if n := e.pass(); n != 1 {
		t.Fatalf("the token works again, the pass took %d", n)
	}
	b, _ = e.st.UserTelegramBot(context.Background())
	if st := e.state("n"); st.Result != store.UserNoticeSent || b.LastError != "" || b.LastOK.IsZero() {
		t.Errorf("after recovery: %+v, card error %q, last ok %v", st, b.LastError, b.LastOK)
	}
	// a conflict of the poller is the poller's: a send does not clear it
	if _, err := e.st.SaveUserTelegramBotPoll(context.Background(), 5, "conflict", time.Time{}); err != nil {
		t.Fatal(err)
	}
	e.notice("m", "usr_a", "expired", true, "")
	e.pass()
	if b, _ = e.st.UserTelegramBot(context.Background()); b.LastError != "conflict" {
		t.Errorf("a send cleared the poller's error: %q", b.LastError)
	}
}

// A retry after a partial send goes only to the chats that do not have the message yet.
func TestUserSendRetryDoesNotRepeatToChatsThatGotIt(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	first := e.joinChat("usr_a", 500, "en")
	second := e.joinChat("usr_a", 501, "en")
	e.reset()
	e.notice("n", "usr_a", "expired", true, "")
	e.plan(planned{}, planned{status: 500, desc: "oops"})
	e.pass()
	st := e.state("n")
	refs := e.refs("n")
	if st.Result != "" || st.Attempts != 1 || len(refs) != 1 || refs[first] == 0 {
		t.Fatalf("after the partial send: %+v refs %v", st, refs)
	}
	if len(e.utg.sentTo(500)) != 1 || len(e.utg.sentTo(501)) != 0 {
		t.Fatalf("sent to 500: %q, to 501: %q", e.utg.sentTo(500), e.utg.sentTo(501))
	}
	e.clk.advance(time.Minute)
	e.pass()
	st = e.state("n")
	refs = e.refs("n")
	if st.Result != store.UserNoticeSent || st.TGSent != 2 || refs[first] == 0 || refs[second] == 0 {
		t.Errorf("after the retry: %+v refs %v", st, refs)
	}
	if len(e.utg.sentTo(500)) != 1 || len(e.utg.sentTo(501)) != 1 {
		t.Errorf("the retry repeated a message: 500 %q, 501 %q", e.utg.sentTo(500), e.utg.sentTo(501))
	}
}

// The pace: a chat is written to once a second at most, the bot 20 times a second.
func TestUserSendPace(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_b", 600, "en")
	e.reset()
	e.notice("a1", "usr_a", "expired", true, "")
	e.pass()
	if e.maxWait() != 0 {
		t.Fatalf("the first message waited %v", e.maxWait())
	}
	e.notice("a2", "usr_a", "quota_warn", true, `{"pct":1}`)
	e.notice("b1", "usr_b", "expired", true, "")
	e.pass()
	e.mu.Lock()
	waits := append([]time.Duration(nil), e.waits...)
	e.mu.Unlock()
	// the second message to chat 500 waits out the second; the one after it, to another chat, only the bot's gap behind that (the
	// fake clock stands still while the waits are not waited)
	if len(waits) != 2 || waits[0] != time.Second || waits[1] != time.Second+time.Second/20 {
		t.Errorf("waits = %v", waits)
	}
	if len(e.sentMsgs()) != 3 {
		t.Errorf("sent %d", len(e.sentMsgs()))
	}
}

// One chat's notices that do not fit one message go out as several, each as loud as its own lines, each row pointing to its message.
func TestUserSendLongNoticesSplitIntoMessages(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	chat := e.joinChat("usr_a", 500, "en")
	e.reset()
	long := strings.Repeat("x", 2000)
	e.notice("l1", "usr_a", "broadcast", false, `{"text":"`+long+`"}`)
	e.notice("l2", "usr_a", "broadcast", true, `{"text":"`+long+`"}`)
	e.notice("l3", "usr_a", "broadcast", false, `{"text":"`+long+`"}`)
	e.pass()
	got := e.sentMsgs()
	if len(got) != 3 || !got[0].Silent || got[1].Silent || !got[2].Silent {
		t.Fatalf("messages: %+v", got)
	}
	for i, id := range []string{"l1", "l2", "l3"} {
		if refs := e.refs(id); refs[chat] != got[i].ID || e.state(id).Result != store.UserNoticeSent {
			t.Errorf("%s: refs %v, message %d", id, refs, got[i].ID)
		}
	}
	if e.maxWait() < time.Second {
		t.Errorf("messages to one chat came without a second between them: max wait %v", e.maxWait())
	}
}

// Text a person or the owner wrote is plain text: it cannot inject markup.
func TestUserSendEscapesText(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.notice("n", "usr_a", "broadcast", false, `{"text":"a <b>bold</b> & c"}`)
	e.pass()
	if got := only(t, e.utg.sentTo(500)); got != "a &lt;b&gt;bold&lt;/b&gt; &amp; c" {
		t.Errorf("message = %q", got)
	}
}

// The owner's own text of a draft replaces the rendered one.
func TestUserSendApprovedTextReplacesTheRenderedOne(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: "d", UserID: "usr_a", Kind: "expired", Dedupe: "d-d", ParamsJSON: "{}", Loud: true,
		Channels: store.UserNoticeTelegram, CreatedAt: e.clk.now(), DueAt: e.clk.now(), Approval: store.UserNoticeApprovalPending})
	if err != nil || !ok {
		t.Fatal(err)
	}
	if e.pass() != 0 {
		t.Fatal("a draft was sent before the owner approved it")
	}
	if ok, err := e.st.SetUserNoticeApproval(context.Background(), "d", store.UserNoticeApprovalApproved, "In the owner's words", e.clk.now()); err != nil || !ok {
		t.Fatal(err)
	}
	e.pass()
	if got := only(t, e.utg.sentTo(500)); got != "In the owner's words" {
		t.Errorf("message = %q", got)
	}
}

// The people's bot that is the owner's own is not used to send either.
func TestUserSendWaitsWhenTheBotIsTheOwners(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	if _, err := e.st.SetTelegramBot(context.Background(), store.TelegramBotRow{Token: e.svc.vault.Seal([]byte(testToken), tokenRecordID), BotID: e.utg.botID, Username: "x_bot"}, e.clk.now()); err != nil {
		t.Fatal(err)
	}
	e.notice("n", "usr_a", "expired", true, "")
	e.pass()
	if st := e.state("n"); st.Result != "" || st.Attempts != 0 || e.utg.count("sendMessage") != 0 {
		t.Errorf("sent through the owner's bot: %+v", st)
	}
}

// On the edge a tick with nothing due costs one read and no call to Telegram; with something due it sends a bounded batch.
func TestUserSendOnTheEdge(t *testing.T) {
	e := newSendEnv(t, func(c *Config) { c.Edge = true })
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	ctx := context.Background()
	if err := e.svc.SendUserNotices(ctx); err != nil || e.utg.count("sendMessage") != 0 {
		t.Fatalf("nothing due: %v, %d sends", err, e.utg.count("sendMessage"))
	}
	for i := range 25 {
		e.notice(fmt.Sprintf("n%02d", i), "usr_a", "expired", true, "")
	}
	if err := e.svc.SendUserNotices(ctx); err != nil {
		t.Fatal(err)
	}
	sent := 0
	for i := range 25 {
		if e.state(fmt.Sprintf("n%02d", i)).Result == store.UserNoticeSent {
			sent++
		}
	}
	if sent != userSendEdgeBatch {
		t.Errorf("one tick finished %d notices, want the batch of %d", sent, userSendEdgeBatch)
	}
	if err := e.svc.SendUserNotices(ctx); err != nil {
		t.Fatal(err)
	}
	if e.state("n24").Result != store.UserNoticeSent {
		t.Error("the next tick did not take the rest")
	}
}

// A pass cut short (the tick's time is up, the panel stops) puts what it did not send back at once, and remembers what it did.
func TestUserSendCutShortKeepsWhatWasSent(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	first := e.joinChat("usr_a", 500, "en")
	e.joinChat("usr_a", 501, "en")
	e.reset()
	e.notice("n", "usr_a", "expired", true, "")

	started := make(chan struct{})
	e.utg.mu.Lock()
	e.utg.blockSendCall = e.utg.calls["sendMessage"] + 2 // the second send hangs
	e.utg.blockSendStarted = started
	e.utg.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	if _, err := e.svc.sendUserNotices(ctx); err != nil {
		t.Fatal(err)
	}
	st := e.state("n")
	refs := e.refs("n")
	if st.Result != "" || st.Attempts != 0 || st.Lease != "" || !st.Due.Equal(e.clk.now()) || len(refs) != 1 || refs[first] == 0 {
		t.Fatalf("after a cut-short pass: %+v refs %v", st, refs)
	}
	if n := e.pass(); n != 1 {
		t.Fatalf("the notice is not due at once: %d", n)
	}
	if st := e.state("n"); st.Result != store.UserNoticeSent || st.TGSent != 2 || len(e.utg.sentTo(500)) != 1 || len(e.utg.sentTo(501)) != 1 {
		t.Errorf("after the next pass: %+v", st)
	}
}

// The VPS loop sends what arrives and ends with its context.
func TestUserSendLoopOnTheVPS(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.run()
	e.notice("n", "usr_a", "expired", true, "")
	waitFor(t, "the notice to be sent", func() bool { return e.state("n").Result == store.UserNoticeSent })
	if got := only(t, e.utg.sentTo(500)); got != "Expired.en" {
		t.Errorf("message = %q", got)
	}
}

// ---- the "Test" button of a chat

func TestTestUserChat(t *testing.T) {
	e := newSendEnv(t)
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.addUser("usr_a")
	e.addUser("usr_b")
	ctx := e.ctxAs(owner)
	ru := e.joinChat("usr_a", 500, "ru")
	other := e.joinChat("usr_b", 600, "en")
	e.reset()

	if err := e.svc.TestUserChat(ctx, "usr_a", ru); err != nil {
		t.Fatal(err)
	}
	if got := only(t, e.utg.sentTo(500)); got != userTest.ru {
		t.Errorf("test message = %q", got)
	}
	if m := e.sentMsgs()[0]; m.Silent {
		t.Error("the test is silent")
	}
	if n := countRows(t, e, `SELECT count(*) FROM user_notice`); n != 0 {
		t.Errorf("the test went through the outbox: %d rows", n)
	}
	if a := e.userAudit(); len(a) == 0 || !strings.HasPrefix(a[0], "user_telegram_test ") || strings.Contains(a[0], "500") {
		t.Errorf("audit = %v", a)
	}
	// one test in ten seconds per chat
	if err := e.svc.TestUserChat(ctx, "usr_a", ru); connectCode(err) != connect.CodeResourceExhausted {
		t.Errorf("a second test at once: %v", err)
	}
	e.clk.advance(11 * time.Second)

	// not this person's chat, not a chat at all, a token, nobody
	if err := e.svc.TestUserChat(ctx, "usr_a", other); connectCode(err) != connect.CodeNotFound {
		t.Errorf("another person's chat: %v", err)
	}
	if err := e.svc.TestUserChat(ctx, "usr_a", "utc_none"); connectCode(err) != connect.CodeNotFound {
		t.Errorf("a missing chat: %v", err)
	}
	if err := e.svc.TestUserChat(e.ctxAs(store.Admin{ID: "token:t", Role: store.RoleOwner}), "usr_a", ru); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("a token: %v", err)
	}
	if err := e.svc.TestUserChat(context.Background(), "usr_a", ru); err == nil {
		t.Error("no session")
	}

	// a refused token shows on the card
	e.utg.mu.Lock()
	e.utg.badToken = true
	e.utg.mu.Unlock()
	if err := e.svc.TestUserChat(ctx, "usr_a", ru); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "telegram_unauthorized") {
		t.Errorf("a refused token: %v", err)
	}
	if b, _ := e.st.UserTelegramBot(ctx); b.LastError != "unauthorized" {
		t.Errorf("the card says %q", b.LastError)
	}
	e.utg.mu.Lock()
	e.utg.badToken = false
	e.utg.mu.Unlock()
	e.clk.advance(11 * time.Second)

	// no answer is "unreachable", the chat stays; a blocked bot unlinks the chat
	e.plan(planned{status: 502, desc: "Bad Gateway"})
	if err := e.svc.TestUserChat(ctx, "usr_a", ru); connectCode(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "telegram_unreachable") || len(e.chats("usr_a")) != 1 {
		t.Errorf("a failed test: %v", err)
	}
	e.clk.advance(11 * time.Second)
	e.plan(planned{status: 403, desc: "Forbidden: bot was blocked by the user"})
	if err := e.svc.TestUserChat(ctx, "usr_a", ru); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "telegram_blocked") {
		t.Errorf("a blocked bot: %v", err)
	}
	if len(e.chats("usr_a")) != 0 {
		t.Error("the chat that blocked the bot is still linked")
	}
	if counts, err := e.st.UserNoticeWeekCounts(ctx, e.clk.now()); err != nil || counts.Blocked != 1 {
		t.Errorf("blocked audit: %+v %v", counts, err)
	}

	// no bot
	if _, err := e.st.ClearUserTelegramBot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.TestUserChat(ctx, "usr_b", other); connectCode(err) != connect.CodeNotFound { // its chat went with the bot
		t.Errorf("without a bot: %v", err)
	}
}

func TestUserTestTextExistsInEveryLanguage(t *testing.T) {
	for lang, s := range map[string]string{"ru": userTest.ru, "en": userTest.en, "zh": userTest.zh, "tr": userTest.tr, "fa": userTest.fa} {
		low := strings.ToLower(s)
		if s == "" || strings.Contains(low, "vpn") || strings.Contains(low, "http") || strings.ContainsAny(s, "<>&") {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if userTest.in("xx") != userTest.en {
		t.Error("a language the panel does not speak gets English")
	}
}

func countRows(t *testing.T, e *sendEnv, query string) int {
	t.Helper()
	var n int
	if err := e.st.R.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUserBotOwnerTest(t *testing.T) {
	e := newSendEnv(t)
	owner := e.addAdmin("adm_owner_test", "Owner", store.RoleOwner)
	helper := e.addAdmin("adm_helper_test", "Helper", store.RoleHelper)
	ctx := e.ctxAs(owner)
	e.addUser("usr_owner_test")
	e.joinChat("usr_owner_test", 987, "en")
	if err := e.svc.TestUserBot(e.ctxAs(helper)); connectCode(err) != connect.CodePermissionDenied {
		t.Fatalf("helper: %v", err)
	}
	if err := e.svc.TestUserBot(ctx); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "owner_chat_not_linked") {
		t.Fatalf("missing link: %v", err)
	}
	if err := e.st.BindTelegramChat(ctx, owner.ID, 987, e.clk.now()); err != nil {
		t.Fatal(err)
	}
	e.plan(planned{status: 403, desc: "Forbidden: bot was blocked by the user"})
	if err := e.svc.TestUserBot(ctx); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "telegram_not_started") {
		t.Fatalf("not started: %v", err)
	}
	if len(e.chats("usr_owner_test")) != 1 {
		t.Fatal("owner test removed a person's chat")
	}
	if c, err := e.st.UserNoticeWeekCounts(context.Background(), e.clk.now()); err != nil || c.Blocked != 0 {
		t.Fatalf("the owner test audited a blocked person: %+v %v", c, err)
	}
	if err := e.svc.TestUserBot(ctx); connectCode(err) != connect.CodeResourceExhausted {
		t.Fatalf("rate limit: %v", err)
	}
	e.clk.advance(11 * time.Second)
	e.plan(planned{status: 400, desc: "Bad Request: chat not found"})
	if err := e.svc.TestUserBot(ctx); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "telegram_not_started") {
		t.Fatalf("chat not found: %v", err)
	}
	e.clk.advance(11 * time.Second)
	if err := e.svc.TestUserBot(ctx); err != nil {
		t.Fatalf("test: %v", err)
	}
}

func TestUserSendSkipsAppOnlyNotice(t *testing.T) {
	e := newSendEnv(t)
	e.addUser("usr_a")
	e.noticeFor("app_only", "usr_a", "expired", false, "", store.UserNoticeApp)
	if n := e.pass(); n != 0 {
		t.Fatal("sent app-only notice", n)
	}
	state := e.state("app_only")
	if !state.Done.IsZero() || state.Result != "" || state.Attempts != 0 || state.TGSent != 0 {
		t.Fatal("app-only notice changed by Telegram sender", state)
	}
}
