package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// userEnv is an env with a second fake Telegram for the bot of the people, so the owner's bot and the people's can be told apart.
type userEnv struct {
	*env
	utg *fakeTG
}

func newUserEnv(t *testing.T, opts ...option) *userEnv {
	t.Helper()
	utg := newFakeTG(t)
	utg.username, utg.botID = "mist_people_bot", 987654321
	e := newEnv(t, append([]option{func(c *Config) { c.UserAPIBase = utg.srv.URL }}, opts...)...)
	return &userEnv{env: e, utg: utg}
}

// setUserBot stores the people's bot directly (the RPC path has its own test).
func (e *userEnv) setUserBot() {
	e.t.Helper()
	if _, err := e.st.SetUserTelegramBot(context.Background(), store.UserTelegramBot{
		Token: e.svc.vault.Seal([]byte(testToken), userTokenRecordID), BotID: e.utg.botID, Username: e.utg.username}, e.clk.now()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *userEnv) addUser(id string) {
	e.t.Helper()
	if _, err := e.st.W.Exec(`INSERT OR IGNORE INTO user_group (id, name, created_at) VALUES ('grp_a', 'a', 1)`); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.W.Exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_a', 1, ?, x'02', 1)`,
		id, "name-"+id, []byte(id)); err != nil {
		e.t.Fatal(err)
	}
}

// sayAs queues a message from a private chat with the language its Telegram client reports.
func (f *fakeTG) sayAs(chat int64, lang, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.updates = append(f.updates, tgUpdate{UpdateID: f.nextID, Message: &tgMessage{Chat: tgChat{ID: chat, Type: "private"}, From: &tgFrom{LanguageCode: lang}, Text: text}})
}

// poll runs one poll of the people's bot and fails the test on an error.
func (e *userEnv) poll() {
	e.t.Helper()
	if _, err := e.svc.pollUserBot(context.Background()); err != nil {
		e.t.Fatalf("poll: %v", err)
	}
}

// code makes a link code for a person and returns it.
func (e *userEnv) code(user string) string {
	e.t.Helper()
	code, _, err := e.svc.newUserCode(context.Background(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	return code
}

// join links a chat the way a person does: sends "/start <code>" and lets the bot hear it.
func (e *userEnv) join(user string, chat int64, lang string) {
	e.t.Helper()
	e.utg.sayAs(chat, lang, "/start "+e.code(user))
	e.poll()
}

func (e *userEnv) chats(user string) []store.UserTelegramChat {
	e.t.Helper()
	c, err := e.st.UserTelegramChats(context.Background(), user)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *userEnv) userAudit() []string {
	var out []string
	for _, a := range e.auditActions() {
		if strings.HasPrefix(a, "user_telegram") {
			out = append(out, a)
		}
	}
	return out
}

func only(t *testing.T, got []string) string {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("messages = %q, want exactly one", got)
	}
	return got[0]
}

func TestUserLinkFlow(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	code := e.code("usr_a")
	if len(code) != 26 {
		t.Errorf("code %q has %d characters, want 26 (128 bits)", code, len(code))
	}

	e.utg.sayAs(500, "ru-RU", "/start "+code)
	e.poll()
	if got := only(t, e.utg.sentTo(500)); got != userWelcome.ru {
		t.Errorf("welcome = %q", got)
	}
	chats := e.chats("usr_a")
	if len(chats) != 1 || chats[0].Lang != "ru" || chats[0].Muted || !chats[0].LinkedAt.Equal(e.clk.now()) {
		t.Fatalf("chats = %+v", chats)
	}
	if id, err := e.svc.openChatID(chats[0]); err != nil || id != 500 {
		t.Errorf("sealed chat id = %d, %v", id, err)
	}
	if strings.Contains(string(chats[0].ChatEnc), "500") || strings.Contains(string(chats[0].ChatMAC), "500") {
		t.Error("the chat id is stored in the clear")
	}
	if a := e.userAudit(); len(a) != 1 || !strings.HasPrefix(a[0], "user_telegram_link ") || strings.Contains(a[0], "500") {
		t.Errorf("audit = %v", a)
	}
	if e.tg.total() != 0 {
		t.Error("the owner's bot sent something")
	}

	// the code is spent
	e.utg.sayAs(501, "en", "/start "+code)
	e.poll()
	if got := only(t, e.utg.sentTo(501)); got != userBadCode.en {
		t.Errorf("a spent code is answered %q", got)
	}
	if len(e.chats("usr_a")) != 1 {
		t.Error("a spent code linked a chat")
	}

	// the position in the updates is remembered by the bot's own row, and the card shows the poll worked
	b, _ := e.st.UserTelegramBot(context.Background())
	if b.Offset == 0 || b.LastError != "" || b.LastOK.IsZero() {
		t.Errorf("poll state = %+v", b)
	}
	last := b.Offset
	e.poll()
	e.utg.mu.Lock()
	next := e.utg.offsets[len(e.utg.offsets)-1]
	e.utg.mu.Unlock()
	if next != last {
		t.Errorf("the next poll asked from %d, the stored offset was %d", next, last)
	}
	if got := e.utg.sentTo(500); len(got) != 1 {
		t.Errorf("an update was handled twice: %q", got)
	}
}

func TestUserLinkLanguages(t *testing.T) {
	for _, tc := range []struct{ code, panel, want string }{
		{"ru", "en", "ru"}, {"RU", "en", "ru"}, {"zh-hans", "en", "zh"}, {"zh_CN", "en", "zh"}, {"tr", "ru", "tr"}, {"fa-IR", "en", "fa"},
		{"pt-BR", "ru", "ru"}, {"", "tr", "tr"}, {"de", "xx", "en"}, {"en-GB", "ru", "en"},
	} {
		if got := userLang(tc.code, tc.panel); got != tc.want {
			t.Errorf("userLang(%q, %q) = %q, want %q", tc.code, tc.panel, got, tc.want)
		}
	}
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.utg.sayAs(1, "pt-BR", "/start "+e.code("usr_a")) // not a language of the panel: the panel's own, English here
	e.poll()
	if got := only(t, e.utg.sentTo(1)); got != userWelcome.en || e.chats("usr_a")[0].Lang != "en" {
		t.Errorf("fallback: %q, %+v", got, e.chats("usr_a"))
	}
	// every text exists in all five languages, says no word of what the bot must not say, and holds no link
	for name, tx := range map[string]userText{"welcome": userWelcome, "new": userNewChat, "bad": userBadCode, "taken": userTaken, "stopped": userStopped, "muted": userMuted, "unmuted": userUnmuted} {
		for lang, s := range map[string]string{"ru": tx.ru, "en": tx.en, "zh": tx.zh, "tr": tx.tr, "fa": tx.fa} {
			low := strings.ToLower(s)
			if s == "" || strings.Contains(low, "vpn") || strings.Contains(low, "прокси") || strings.Contains(low, "обход") || strings.Contains(low, "http") || strings.ContainsAny(s, "<>&") {
				t.Errorf("%s/%s: %q", name, lang, s)
			}
		}
	}
	if tx := userLimitText("fa", 3); !strings.Contains(tx, "3") || userLimitText("xx", 3) != userLimitText("en", 3) {
		t.Errorf("limit text: %q", tx)
	}
}

func TestStrangersGetNoAnswer(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.join("usr_a", 10, "en")
	before := e.utg.total()
	for _, text := range []string{"hello", "/start", "/stop", "/mute", "/unmute", "/status", "/start@mist_people_bot", "give me the link"} {
		e.utg.sayAs(99, "en", text)
	}
	// a group, even with a good code
	code := e.code("usr_a")
	e.utg.mu.Lock()
	e.utg.nextID++
	e.utg.updates = append(e.utg.updates, tgUpdate{UpdateID: e.utg.nextID, Message: &tgMessage{Chat: tgChat{ID: -77, Type: "group"}, Text: "/start " + code}})
	e.utg.mu.Unlock()
	e.poll()
	if got := e.utg.total(); got != before {
		t.Errorf("strangers got answers: %v", e.utg.sent[before:])
	}
	if len(e.chats("usr_a")) != 1 {
		t.Error("a group linked a chat")
	}
	// the group did not spend the code
	e.utg.sayAs(11, "en", "/start "+code)
	e.poll()
	if len(e.chats("usr_a")) != 2 {
		t.Error("the code was spent by a group")
	}
}

// An admin who writes to the bot of the people hears nothing, and the people's bot never writes to an admin's chat; the owner's
// own bot does not react to a person's chat either.
func TestAdminChatGetsNothingFromThePeoplesBot(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.setBot()
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.link(owner, 80)
	e.addUser("usr_a")
	e.join("usr_a", 10, "en")
	e.join("usr_a", 11, "ru") // a second chat is announced to the first, not to the admin
	for _, text := range []string{"/start", "/mute", "/stop", "/unmute"} {
		e.utg.sayAs(80, "en", text)
	}
	e.poll()
	if got := e.utg.sentTo(80); len(got) != 0 {
		t.Fatalf("the admin's chat got %q from the people's bot", got)
	}
	if e.tg.total() != 0 {
		t.Errorf("the owner's bot sent %v", e.tg.sent)
	}
	// the owner's bot hears a person's code and does nothing with it
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tok, _ := e.svc.token(ctx)
	code := e.code("usr_a")
	for _, text := range []string{"/start " + code, "/stop", "/mute"} {
		e.svc.handleMessage(ctx, tok, tgMessage{Chat: tgChat{ID: 10, Type: "private"}, Text: text})
	}
	if e.tg.total() != 0 || len(e.chats("usr_a")) != 2 {
		t.Errorf("the owner's bot reacted to a person's chat: %v, %d chats", e.tg.sent, len(e.chats("usr_a")))
	}
	if ok, _ := e.st.HasPendingUserTelegramCode(ctx, e.clk.now()); !ok {
		t.Error("the owner's bot spent a person's code")
	}
}

func TestUserBotMustNotBeTheOwners(t *testing.T) {
	e := newUserEnv(t)
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.utg.botID = e.tg.botID // the same bot behind both tokens
	e.setBot()
	_, err := rpc{e.svc}.SetUserBot(e.ctxAs(owner), connect.NewRequest(&adminv1.SetUserBotRequest{Token: testToken}))
	if connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "user_bot_same_as_owner") {
		t.Fatalf("SetUserBot with the owner's bot: %v", err)
	}
	if _, err := e.st.UserTelegramBot(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refused bot was stored: %v", err)
	}
	if e.utg.webhooks != 0 {
		t.Error("the refused bot's webhook was deleted")
	}

	// the other way round: the owner points theirs at the people's bot
	e2 := newUserEnv(t)
	o2 := e2.addAdmin("adm_o", "Owner", store.RoleOwner)
	e2.setUserBot()
	e2.tg.botID = e2.utg.botID
	_, err = e2.rpcSetBot(o2, testToken, false)
	if connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "telegram_bot_is_users_bot") {
		t.Fatalf("SetTelegramBot with the people's bot: %v", err)
	}
	if _, err := e2.st.TelegramBot(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refused owner bot was stored: %v", err)
	}

	// and when it happens anyway (an old row), the people's bot is not polled and the card says so
	e3 := newUserEnv(t)
	e3.utg.botID = e3.tg.botID
	e3.setBot()
	e3.setUserBot()
	if ran, err := e3.svc.pollUserBot(context.Background()); ran || err != nil {
		t.Errorf("poll of a bot the owner uses: ran=%v err=%v", ran, err)
	}
	if e3.utg.count("getUpdates") != 0 {
		t.Error("the people's bot was polled although it is the owner's")
	}
	card, err := e3.svc.userBotProto(context.Background())
	if err != nil || card.State != userBotSameAsOwner {
		t.Errorf("card = %+v, %v", card, err)
	}
}

// Several polls that hear the same code (in several isolates, from several chats) link exactly one chat.
func TestUserLinkCodeRace(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	other := func() *Service {
		s, err := New(Config{Store: e.st, Vault: e.svc.vault, StepUp: e.svc.cfg.StepUp, APIBase: e.tg.srv.URL, UserAPIBase: e.utg.srv.URL, Now: e.clk.now})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	svcs := []*Service{e.svc, other(), other(), other()}
	code := e.code("usr_a")
	tok := testTokenRedacted()
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			svcs[i%len(svcs)].handleUserMessage(context.Background(), tok, tgMessage{Chat: tgChat{ID: int64(900 + i), Type: "private"}, Text: "/start " + code})
		}()
	}
	close(start)
	wg.Wait()
	if n := len(e.chats("usr_a")); n != 1 {
		t.Fatalf("%d chats linked by one code, want 1", n)
	}
	e.utg.mu.Lock()
	var welcomes, refusals int
	for _, m := range e.utg.sent {
		switch m.Text {
		case userWelcome.en:
			welcomes++
		case userBadCode.en:
			refusals++
		}
	}
	e.utg.mu.Unlock()
	if welcomes != 1 || refusals != 7 {
		t.Errorf("welcomes = %d, refusals = %d, want 1 and 7", welcomes, refusals)
	}
}

func TestUserChatLimit(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.addUser("usr_b")
	for i := range 3 {
		e.join("usr_a", int64(100+i), "en")
	}
	e.join("usr_a", 103, "ru")
	if n := len(e.chats("usr_a")); n != 3 {
		t.Fatalf("%d chats, want the default limit of 3", n)
	}
	if got := e.utg.sentTo(103); len(got) != 1 || got[0] != userLimitText("ru", 3) || !strings.Contains(got[0], "3") {
		t.Errorf("the refusal = %q", got)
	}
	// the limit is the person's own, or everybody's, and 1 to 10
	if _, ok := limitValue("0"); ok {
		t.Error("0 is a limit")
	}
	if _, ok := limitValue("11"); ok {
		t.Error("11 is a limit")
	}
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	r, ctx := rpc{e.svc}, e.ctxAs(owner)
	set := func(user string, n int32) error {
		_, err := r.SetUserTelegramChatLimit(ctx, connect.NewRequest(&adminv1.SetUserTelegramChatLimitRequest{UserId: user, Limit: n}))
		return err
	}
	if err := set("", 4); err != nil {
		t.Fatal(err)
	}
	e.join("usr_a", 103, "en")
	if n := len(e.chats("usr_a")); n != 4 {
		t.Errorf("after the limit of everybody went to 4: %d chats", n)
	}
	if err := set("usr_b", 1); err != nil {
		t.Fatal(err)
	}
	e.join("usr_b", 200, "en")
	e.join("usr_b", 201, "en")
	if n := len(e.chats("usr_b")); n != 1 {
		t.Errorf("a person with a limit of 1 has %d chats", n)
	}
	list, err := r.ListUserTelegramChats(ctx, connect.NewRequest(&adminv1.ListUserTelegramChatsRequest{UserId: "usr_b"}))
	if err != nil || list.Msg.ChatLimit != 1 || list.Msg.ChatLimitOverride != 1 {
		t.Errorf("list = %+v, %v", list, err)
	}
	if err := set("usr_b", 0); err != nil {
		t.Fatal(err)
	}
	if err := set("", 0); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.userChatLimit(context.Background(), "usr_b"); got != 3 {
		t.Errorf("limit after both settings were removed = %d, want the default 3", got)
	}
	for _, bad := range []int32{-1, 11} {
		if err := set("", bad); connectCode(err) != connect.CodeInvalidArgument {
			t.Errorf("limit %d: %v", bad, err)
		}
	}
	if err := set("usr_missing", 2); connectCode(err) != connect.CodeNotFound {
		t.Errorf("limit of a missing person: %v", err)
	}
	if err := set("", 2); err != nil {
		t.Fatal(err)
	}
	// BeginUserTelegramLink refuses a person who is full already
	_, err = r.BeginUserTelegramLink(ctx, connect.NewRequest(&adminv1.BeginUserTelegramLinkRequest{UserId: "usr_a"}))
	if connectCode(err) != connect.CodeResourceExhausted {
		t.Errorf("a link for a person who has 4 chats under a limit of 2: %v", err)
	}
}

func TestNewChatIsToldToTheOthers(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.join("usr_a", 301, "ru")
	e.join("usr_b", 399, "en")
	if got := e.utg.sentTo(301); len(got) != 1 {
		t.Fatalf("the first chat heard %q", got)
	}
	e.join("usr_a", 302, "en")
	e.join("usr_a", 303, "tr")
	if got := e.utg.sentTo(301); len(got) != 3 || got[1] != userNewChat.ru || got[2] != userNewChat.ru {
		t.Errorf("the first chat heard %q", got)
	}
	if got := e.utg.sentTo(302); len(got) != 2 || got[0] != userWelcome.en || got[1] != userNewChat.en {
		t.Errorf("the second chat heard %q", got)
	}
	if got := e.utg.sentTo(303); len(got) != 1 || got[0] != userWelcome.tr {
		t.Errorf("the newest chat heard %q", got)
	}
	if got := e.utg.sentTo(399); len(got) != 1 {
		t.Errorf("another person's chat heard %q", got)
	}
	if a := e.userAudit(); len(a) != 4 {
		t.Errorf("audit = %v", a)
	}

	// the same chat linking again says welcome and tells nobody
	e.join("usr_a", 302, "en")
	if got := e.utg.sentTo(301); len(got) != 3 {
		t.Errorf("a repeated link was announced: %q", got)
	}
	if n := len(e.chats("usr_a")); n != 3 {
		t.Errorf("%d chats", n)
	}
	// a chat of another person is refused and told what to do
	e.join("usr_b", 302, "en")
	if got := e.utg.sentTo(302); got[len(got)-1] != userTaken.en {
		t.Errorf("a chat that belongs to another person heard %q", got)
	}
	if n := len(e.chats("usr_b")); n != 1 {
		t.Errorf("another person's chat was taken: %d", n)
	}
}

func TestStopAndMute(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.join("usr_a", 400, "en")
	e.join("usr_a", 401, "ru")
	muted := func(chat int64) bool {
		c, err := e.st.UserTelegramChatByMAC(context.Background(), e.svc.chatMAC(chat))
		if err != nil {
			e.t.Fatal(err)
		}
		return c.Muted
	}
	say := func(chat int64, text string) {
		e.utg.sayAs(chat, "en", text)
		e.poll()
	}
	last := func(chat int64) string { g := e.utg.sentTo(chat); return g[len(g)-1] }

	say(400, "/mute")
	if !muted(400) || last(400) != userMuted.en || muted(401) {
		t.Errorf("after /mute: %v %v %q", muted(400), muted(401), last(400))
	}
	say(400, "/mute") // a switch
	if muted(400) || last(400) != userUnmuted.en {
		t.Errorf("after /mute twice: %v %q", muted(400), last(400))
	}
	say(400, "/mute")
	say(400, "/unmute") // the hidden synonym only switches off
	say(400, "/unmute")
	if muted(400) || last(400) != userUnmuted.en {
		t.Errorf("after /unmute: %v %q", muted(400), last(400))
	}
	say(400, "/MUTE@mist_people_bot")
	if !muted(400) {
		t.Error("a command with the bot's name or capitals was not heard")
	}
	say(400, "/start") // a linked chat that says /start is told the way things are
	if last(400) != userWelcome.en {
		t.Errorf("/start of a linked chat: %q", last(400))
	}

	say(401, "/stop")
	if last(401) != userStopped.ru {
		t.Errorf("/stop answer = %q", last(401))
	}
	if n := len(e.chats("usr_a")); n != 1 {
		t.Errorf("%d chats after /stop, want 1", n)
	}
	n := e.utg.total()
	say(401, "/mute")
	say(401, "/stop")
	say(401, "hello")
	if e.utg.total() != n {
		t.Errorf("an unlinked chat was answered: %v", e.utg.sent[n:])
	}
	if got := e.userAudit(); !strings.HasPrefix(got[0], "user_telegram_unlink ") || !strings.Contains(got[0], `"by":"chat"`) { // newest first
		t.Errorf("audit = %v", got)
	}
}

// A chat that cannot be written to is forgotten: when the bot answers it (403, or 400 "chat not found") and when it tells it of a new chat.
func TestUserChatGoneIsUnlinked(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.join("usr_a", 500, "en")
	e.join("usr_a", 501, "en")

	// the welcome of the next chat goes through; the news to the first two fails: 500 blocked the bot, 501 is gone
	e.utg.mu.Lock()
	e.utg.sendPlan = []planned{{}, {status: 403, desc: "Forbidden: bot was blocked by the user"}, {status: 400, desc: "Bad Request: chat not found"}}
	e.utg.mu.Unlock()
	e.join("usr_a", 502, "en")
	chats := e.chats("usr_a")
	if len(chats) != 1 {
		t.Fatalf("chats = %d, want only the new one", len(chats))
	}
	if id, _ := e.svc.openChatID(chats[0]); id != 502 {
		t.Errorf("the chat left is %d", id)
	}

	// a person who blocks the bot right after linking
	e.utg.mu.Lock()
	e.utg.sendPlan = []planned{{status: 403, desc: "Forbidden: bot was blocked by the user"}}
	e.utg.mu.Unlock()
	e.addUser("usr_b")
	e.join("usr_b", 600, "en")
	if n := len(e.chats("usr_b")); n != 0 {
		t.Errorf("a chat that blocked the bot at once is still linked")
	}
	// any other failure keeps the chat
	e.utg.mu.Lock()
	e.utg.sendPlan = []planned{{status: 500, desc: "oops"}}
	e.utg.mu.Unlock()
	e.join("usr_b", 601, "en")
	if n := len(e.chats("usr_b")); n != 1 {
		t.Errorf("a failed answer unlinked the chat")
	}
}

func TestSetClearAndStateOfTheUserBot(t *testing.T) {
	e := newUserEnv(t)
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	helper := e.addAdmin("adm_h", "Helper", store.RoleHelper)
	r := rpc{e.svc}
	get := func() *adminv1.UserBot {
		resp, err := r.GetUserBot(e.ctxAs(helper), connect.NewRequest(&adminv1.GetUserBotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if raw, _ := json.Marshal(resp.Msg); strings.Contains(string(raw), "AAFake") {
			t.Fatalf("the card carries the token: %s", raw)
		}
		return resp.Msg.Bot
	}
	if b := get(); b.Configured || b.State != "" || b.ChatLimit != 3 || b.ChatLimitDefault != 3 {
		t.Errorf("no bot: %+v", b)
	}

	set := func(a store.Admin, token string) (*adminv1.SetUserBotResponse, error) {
		resp, err := r.SetUserBot(e.ctxAs(a), connect.NewRequest(&adminv1.SetUserBotRequest{Token: token}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	for _, tc := range []struct {
		name  string
		admin store.Admin
		token string
		want  connect.Code
	}{
		{"a helper", helper, testToken, connect.CodePermissionDenied},
		{"an API token", store.Admin{ID: "token:tok_1", Role: store.RoleOwner}, testToken, connect.CodePermissionDenied},
		{"a malformed token", owner, "nope", connect.CodeInvalidArgument},
		{"a token Telegram refuses", owner, "987654321:BBFakeFakeFakeFakeFakeFakeFakeFake_y", connect.CodeFailedPrecondition},
	} {
		if _, err := set(tc.admin, tc.token); connectCode(err) != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := e.st.UserTelegramBot(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a refused call stored a bot")
	}
	deny := newUserEnv(t, func(c *Config) {
		c.StepUp = func(context.Context) error {
			return connect.NewError(connect.CodePermissionDenied, errors.New("step-up required"))
		}
	})
	o2 := deny.addAdmin("adm_o", "Owner", store.RoleOwner)
	if _, err := (rpc{deny.svc}).SetUserBot(deny.ctxAs(o2), connect.NewRequest(&adminv1.SetUserBotRequest{Token: testToken})); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("SetUserBot without a step-up: %v", err)
	}
	if _, err := (rpc{deny.svc}).ClearUserBot(deny.ctxAs(o2), connect.NewRequest(&adminv1.ClearUserBotRequest{})); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("ClearUserBot without a step-up: %v", err)
	}

	resp, err := set(owner, " "+testToken+" ")
	if err != nil {
		t.Fatal(err)
	}
	if b := resp.Bot; !b.Configured || b.Username != "mist_people_bot" || b.State != "ok" || resp.DroppedChats != 0 {
		t.Errorf("after set: %+v", resp)
	}
	if e.utg.webhooks != 1 {
		t.Errorf("deleteWebhook called %d times", e.utg.webhooks)
	}
	row, _ := e.st.UserTelegramBot(context.Background())
	if strings.Contains(string(row.Token), "AAFake") {
		t.Error("the stored token is not sealed")
	}
	if pt, err := e.svc.vault.Open(row.Token, userTokenRecordID); err != nil || string(pt) != testToken {
		t.Errorf("the stored token does not open: %v", err)
	}
	if _, err := e.svc.vault.Open(row.Token, tokenRecordID); err == nil {
		t.Error("the people's token opens as the owner's")
	}
	for _, a := range e.userAudit() {
		if strings.Contains(a, "AAFake") || strings.Contains(a, "123456789:") {
			t.Errorf("audit holds the token: %s", a)
		}
	}

	// chats, a pending code and the counts on the card
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.join("usr_a", 1, "en")
	e.join("usr_a", 2, "en")
	e.join("usr_b", 3, "en")
	e.code("usr_b")
	if err := e.st.SetUserTelegramChatLastSent(context.Background(), "usr_a", e.chats("usr_a")[0].ID, e.clk.now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b := get(); b.LinkedPeople != 2 || b.LinkedChats != 3 || b.LastSentUnix != e.clk.now().Add(time.Hour).Unix() || b.State != "ok" {
		t.Errorf("card = %+v", b)
	}

	// the same bot again keeps everything; another bot drops the chats
	if resp, err := set(owner, testToken); err != nil || resp.DroppedChats != 0 || len(e.chats("usr_a")) != 2 {
		t.Errorf("the same bot again: %+v, %v", resp, err)
	}
	e.utg.botID = 555555555
	if resp, err := set(owner, testToken); err != nil || resp.DroppedChats != 3 || len(e.chats("usr_a")) != 0 {
		t.Errorf("another bot: %+v, %v", resp, err)
	}
	if ok, _ := e.st.HasPendingUserTelegramCode(context.Background(), e.clk.now()); ok {
		t.Error("a pending code survived another bot")
	}

	e.join("usr_a", 1, "en")
	cleared, err := r.ClearUserBot(e.ctxAs(owner), connect.NewRequest(&adminv1.ClearUserBotRequest{}))
	if err != nil || cleared.Msg.DroppedChats != 1 || cleared.Msg.Bot.Configured || cleared.Msg.Bot.State != "" {
		t.Errorf("clear: %+v, %v", cleared, err)
	}
	if _, err := e.st.UserTelegramBot(context.Background()); !errors.Is(err, store.ErrNotFound) || len(e.chats("usr_a")) != 0 {
		t.Error("clear left the bot or a chat")
	}
	if a := e.userAudit(); !strings.HasPrefix(a[0], "user_telegram_bot_clear ") {
		t.Errorf("audit = %v", a)
	}
}

func TestUserBotStateFollowsThePoll(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	state := func() string {
		c, err := e.svc.userBotProto(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return c.State
	}
	if state() != "ok" {
		t.Errorf("fresh bot: %q", state())
	}
	for _, tc := range []struct {
		plan planned
		want string
	}{
		{planned{status: 409, desc: "Conflict: terminated by other getUpdates request"}, "conflict"},
		{planned{status: 502, desc: "bad gateway"}, "unreachable"},
		{planned{status: 401, desc: "Unauthorized"}, "unauthorized"},
	} {
		e.utg.mu.Lock()
		e.utg.pollPlan = []planned{tc.plan}
		e.utg.mu.Unlock()
		if _, err := e.svc.pollUserBot(context.Background()); err == nil {
			t.Errorf("%s: no error", tc.want)
		}
		if got := state(); got != tc.want {
			t.Errorf("after %d: state %q, want %q", tc.plan.status, got, tc.want)
		}
	}
	e.poll() // a good poll clears it
	if state() != "ok" {
		t.Errorf("after a good poll: %q", state())
	}
	if b, _ := e.st.UserTelegramBot(context.Background()); b.LastOK.IsZero() {
		t.Error("a good poll did not record its time")
	}
}

func TestUserLinkRPCs(t *testing.T) {
	e := newUserEnv(t)
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.addUser("usr_a")
	r, ctx := rpc{e.svc}, e.ctxAs(owner)
	begin := func(user string) (*adminv1.BeginUserTelegramLinkResponse, error) {
		resp, err := r.BeginUserTelegramLink(ctx, connect.NewRequest(&adminv1.BeginUserTelegramLinkRequest{UserId: user}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	list := func() *adminv1.ListUserTelegramChatsResponse {
		resp, err := r.ListUserTelegramChats(ctx, connect.NewRequest(&adminv1.ListUserTelegramChatsRequest{UserId: "usr_a"}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	if _, err := begin("usr_a"); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "user_bot_not_configured") {
		t.Errorf("without a bot: %v", err)
	}
	if l := list(); l.BotConfigured || len(l.Chats) != 0 || l.PendingExpiresUnix != 0 || l.ChatLimit != 3 {
		t.Errorf("list without a bot: %+v", l)
	}
	e.setUserBot()
	if _, err := begin("usr_none"); connectCode(err) != connect.CodeNotFound {
		t.Errorf("a missing person: %v", err)
	}
	if _, err := begin(""); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("no person: %v", err)
	}
	if _, err := (rpc{e.svc}).BeginUserTelegramLink(e.ctxAs(store.Admin{ID: "token:t", Role: store.RoleOwner}), connect.NewRequest(&adminv1.BeginUserTelegramLinkRequest{UserId: "usr_a"})); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("a token: %v", err)
	}

	first, err := begin("usr_a")
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "https://t.me/mist_people_bot?start="
	if !strings.HasPrefix(first.DeepLink, prefix) || len(strings.TrimPrefix(first.DeepLink, prefix)) != 26 ||
		first.ExpiresUnix != e.clk.now().Add(15*time.Minute).Unix() {
		t.Errorf("link = %+v", first)
	}
	if l := list(); !l.BotConfigured || l.PendingExpiresUnix != first.ExpiresUnix {
		t.Errorf("list with a code: %+v", l)
	}
	// a new code replaces the old one
	second, _ := begin("usr_a")
	codeOf := func(l *adminv1.BeginUserTelegramLinkResponse) string { return strings.TrimPrefix(l.DeepLink, prefix) }
	e.utg.sayAs(1, "en", "/start "+codeOf(first))
	e.poll()
	if len(e.chats("usr_a")) != 0 || only(t, e.utg.sentTo(1)) != userBadCode.en {
		t.Error("the replaced code still worked")
	}
	// a cancelled code is dead, cancelling twice is fine
	for range 2 {
		if _, err := r.CancelUserTelegramLink(ctx, connect.NewRequest(&adminv1.CancelUserTelegramLinkRequest{UserId: "usr_a"})); err != nil {
			t.Fatal(err)
		}
	}
	e.utg.sayAs(2, "en", "/start "+codeOf(second))
	e.poll()
	if l := list(); len(e.chats("usr_a")) != 0 || l.PendingExpiresUnix != 0 {
		t.Errorf("a cancelled code worked: %+v", l)
	}
	// an expired code is refused
	third, _ := begin("usr_a")
	e.clk.advance(16 * time.Minute)
	e.utg.sayAs(3, "en", "/start "+codeOf(third))
	e.poll()
	if len(e.chats("usr_a")) != 0 || list().PendingExpiresUnix != 0 {
		t.Error("an expired code worked")
	}

	// chats: listed without a Telegram chat id, muted, unlinked
	e.join("usr_a", 4242, "fa")
	l := list()
	if len(l.Chats) != 1 || l.Chats[0].Lang != "fa" || l.Chats[0].Muted || l.Chats[0].LastSentUnix != 0 {
		t.Fatalf("list = %+v", l)
	}
	if raw, _ := json.Marshal(l); strings.Contains(string(raw), "4242") {
		t.Errorf("the list carries the chat id: %s", raw)
	}
	id := l.Chats[0].Id
	if _, err := r.SetUserTelegramChatMuted(ctx, connect.NewRequest(&adminv1.SetUserTelegramChatMutedRequest{UserId: "usr_a", ChatId: id, Muted: true})); err != nil {
		t.Fatal(err)
	}
	if !list().Chats[0].Muted {
		t.Error("the chat was not muted")
	}
	if _, err := r.SetUserTelegramChatMuted(ctx, connect.NewRequest(&adminv1.SetUserTelegramChatMutedRequest{UserId: "usr_a", ChatId: "utc_none", Muted: true})); connectCode(err) != connect.CodeNotFound {
		t.Errorf("muting a missing chat: %v", err)
	}
	if _, err := r.UnlinkUserTelegramChat(ctx, connect.NewRequest(&adminv1.UnlinkUserTelegramChatRequest{UserId: "usr_other", ChatId: id})); err != nil || len(list().Chats) != 1 {
		t.Errorf("another person's unlink: %v", err)
	}
	for range 2 {
		if _, err := r.UnlinkUserTelegramChat(ctx, connect.NewRequest(&adminv1.UnlinkUserTelegramChatRequest{UserId: "usr_a", ChatId: id})); err != nil {
			t.Fatal(err)
		}
	}
	if len(list().Chats) != 0 {
		t.Error("the chat was not unlinked")
	}
	n := 0
	for _, a := range e.userAudit() {
		if strings.HasPrefix(a, "user_telegram_unlink ") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d unlink audit rows for one unlink: %v", n, e.userAudit())
	}
}

func TestUserCodeDiesWithThePerson(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.join("usr_a", 1, "en")
	e.code("usr_a")
	if _, err := e.st.W.Exec(`DELETE FROM user WHERE id = 'usr_a'`); err != nil {
		t.Fatal(err)
	}
	if len(e.chats("usr_a")) != 0 {
		t.Fatal("the chat outlived the person")
	}
	if ok, _ := e.st.HasPendingUserTelegramCode(context.Background(), e.clk.now()); ok {
		t.Error("the code outlived the person")
	}
}

// The edge asks Telegram only while a person's code waits, and only one isolate at a time.
func TestEdgePollsThePeoplesBotOnlyForAPendingCode(t *testing.T) {
	e := newUserEnv(t, func(c *Config) { c.Edge = true })
	e.setUserBot()
	e.addUser("usr_a")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.svc.PollPendingUserLink(ctx); err != nil || e.utg.count("getUpdates") != 0 {
		t.Fatalf("no code: err=%v calls=%d", err, e.utg.count("getUpdates"))
	}
	e.utg.sayAs(7, "en", "/start "+e.code("usr_a"))
	if err := e.svc.PollPendingUserLink(ctx); err != nil {
		t.Fatal(err)
	}
	if e.utg.count("getUpdates") != 1 || len(e.chats("usr_a")) != 1 || only(t, e.utg.sentTo(7)) != userWelcome.en {
		t.Errorf("polls = %d, chats = %d, answers = %q", e.utg.count("getUpdates"), len(e.chats("usr_a")), e.utg.sentTo(7))
	}
	if e.tg.count("getUpdates") != 0 {
		t.Error("the owner's bot was polled")
	}
	// the code is spent: the next tick is quiet again
	if err := e.svc.PollPendingUserLink(ctx); err != nil || e.utg.count("getUpdates") != 1 {
		t.Errorf("after the code was spent: err=%v calls=%d", err, e.utg.count("getUpdates"))
	}

	// a held lease keeps a second isolate away from Telegram
	e.code("usr_a")
	if ok, err := e.st.TakeLease(ctx, userPollLease, "other-isolate", time.Minute, e.clk.now()); err != nil || !ok {
		t.Fatal(err)
	}
	if err := e.svc.PollPendingUserLink(ctx); err != nil || e.utg.count("getUpdates") != 1 {
		t.Errorf("with the lease held elsewhere: err=%v calls=%d", err, e.utg.count("getUpdates"))
	}
	// and the lease is let go after a poll
	if err := e.st.ReleaseLease(ctx, userPollLease, "other-isolate"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PollPendingUserLink(ctx); err != nil || e.utg.count("getUpdates") != 2 {
		t.Fatalf("poll: err=%v calls=%d", err, e.utg.count("getUpdates"))
	}
	if ok, err := e.st.TakeLease(ctx, userPollLease, "next", time.Minute, e.clk.now()); err != nil || !ok {
		t.Errorf("the lease was not released: %v", err)
	}

	// no bot: nothing happens
	e.code("usr_a")
	if _, err := e.st.ClearUserTelegramBot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PollPendingUserLink(ctx); err != nil {
		t.Errorf("no bot: %v", err)
	}
}

// On the VPS the loop polls for ever and hears a code; a change of the bot makes it look again.
func TestUserPollLoopOnTheVPS(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.run()
	e.utg.sayAs(5, "ru", "/start "+e.code("usr_a"))
	waitFor(t, "the welcome", func() bool { return len(e.utg.sentTo(5)) == 1 })
	if got := e.utg.sentTo(5)[0]; got != userWelcome.ru {
		t.Errorf("welcome = %q", got)
	}
	// the loop does not touch the owner's bot
	if e.tg.count("getUpdates") != 0 {
		t.Error("the owner's bot was polled with no owner bot set")
	}
	// the bot is cleared: the loop notices and waits; a new bot starts it again
	if _, err := e.st.ClearUserTelegramBot(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.svc.userBotChanged()
	e.addUser("usr_b")
	e.setUserBot()
	e.svc.userBotChanged()
	e.utg.sayAs(6, "en", "/start "+e.code("usr_b"))
	waitFor(t, "the welcome of the new bot", func() bool { return len(e.utg.sentTo(6)) == 1 })
}

// A failing poll backs off and is stored on the card; the loop survives a 401 and recovers.
func TestUserPollLoopBacksOffOnErrors(t *testing.T) {
	var waits atomic.Int32
	e := newUserEnv(t, func(c *Config) {
		c.Wait = func(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
			waits.Add(1)
			select {
			case <-ctx.Done():
				return false
			case <-time.After(5 * time.Millisecond):
				return true
			}
		}
	})
	e.setUserBot()
	e.utg.mu.Lock()
	e.utg.badToken = true
	e.utg.mu.Unlock()
	e.run()
	waitFor(t, "the card to say the token is refused", func() bool {
		c, err := e.svc.userBotProto(context.Background())
		return err == nil && c.State == "unauthorized"
	})
	if waits.Load() == 0 {
		t.Error("the loop did not wait after a failure")
	}
	e.utg.mu.Lock()
	e.utg.badToken = false
	e.utg.mu.Unlock()
	waitFor(t, "the card to recover", func() bool {
		c, err := e.svc.userBotProto(context.Background())
		return err == nil && c.State == "ok"
	})
}

// What is stored about a failed poll is a code, never Telegram's words (they can hold the token).
func TestUserPollErrorIsACodeNotAMessage(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.utg.mu.Lock()
	e.utg.pollPlan = []planned{{status: 502, desc: "bad gateway for bot" + testToken}}
	e.utg.mu.Unlock()
	_, err := e.svc.pollUserBot(context.Background())
	if err == nil || strings.Contains(err.Error(), "AAFake") {
		t.Errorf("error = %v", err)
	}
	b, _ := e.st.UserTelegramBot(context.Background())
	if b.LastError != "unreachable" {
		t.Errorf("the stored error is %q: a code, never a message", b.LastError)
	}
}

// The edge tick reads once whether a code waits for either bot and polls only the bot that has one.
func TestEdgePollsOnlyTheBotWithACodeWaiting(t *testing.T) {
	e := newUserEnv(t, func(c *Config) { c.Edge = true })
	e.setUserBot()
	e.setBot()
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.addUser("usr_a")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	polls := func() (admin, people int) { return e.tg.count("getUpdates"), e.utg.count("getUpdates") }

	if err := e.svc.PollPendingLinkCodes(ctx); err != nil {
		t.Fatal(err)
	}
	if a, p := polls(); a != 0 || p != 0 {
		t.Fatalf("nothing waits, polls = %d, %d", a, p)
	}
	e.code("usr_a")
	if err := e.svc.PollPendingLinkCodes(ctx); err != nil {
		t.Fatal(err)
	}
	if a, p := polls(); a != 0 || p != 1 {
		t.Fatalf("a person's code waits, polls = %d, %d", a, p)
	}
	if _, _, err := e.svc.newCode(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.PollPendingLinkCodes(ctx); err != nil {
		t.Fatal(err)
	}
	if a, p := polls(); a != 1 || p != 2 {
		t.Fatalf("both wait, polls = %d, %d", a, p)
	}
}
