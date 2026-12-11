package subs_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The block "Notifications in Telegram" of the page, against the real access module and database: it exists only with a bot that is
// not the owner's, behind the page password and the self-service switch; a person reaches their own chats only and never the Telegram
// chat id; a link is one code, held as a hash; the chat limit counts.

type tgAnswerBody struct {
	Bot       string `json:"bot"`
	Limit     int    `json:"limit"`
	ExpiresIn int    `json:"expires_in"`
	URL       string `json:"url"`
	Error     string `json:"error"`
	Chats     []struct {
		ID         string `json:"id"`
		Lang       string `json:"lang"`
		Muted      bool   `json:"muted"`
		LinkedUnix int64  `json:"linked_unix"`
	} `json:"chats"`
}

func tgBody(t *testing.T, rec *httptest.ResponseRecorder) tgAnswerBody {
	t.Helper()
	var a tgAnswerBody
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatalf("not JSON (%d): %v %q", rec.Code, err, rec.Body.String())
	}
	return a
}

func (g *gate) setUserBot(t *testing.T, botID int64) {
	t.Helper()
	if _, err := g.st.SetUserTelegramBot(g.ctx, store.UserTelegramBot{Token: []byte("sealed"), BotID: botID, Username: "example_people_bot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// chat links a chat to a person straight in the store (what the bot does when the person sends /start); enc stands for the sealed id.
func (g *gate) chat(t *testing.T, user, mac string) {
	t.Helper()
	if err := g.st.LinkUserTelegramChat(g.ctx, user, []byte(mac), []byte("SEALED-"+mac), "ru", 10, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestTelegramBlockOfThePage(t *testing.T) {
	g := newGate(t, func(c *subs.Config) { c.MinInterval = -1 })
	uid, tok := g.newUser("alice", nil)
	other, otherTok := g.newUser("bob", nil)
	cookie := ck(cookieOf(t, g.unlock(t, tok, g.password(uid))))
	otherCookie := ck(cookieOf(t, g.unlock(t, otherTok, g.password(other))))
	c, oc := call{g.h, t, tok}, call{g.h, t, otherTok}
	tgNotify := func() any { return dataOf(t, g.page(tok, "Cookie", cookie))["tg_notify"] }

	// no bot: no block, and the calls say so
	if tgNotify() != nil {
		t.Error("the page offers the block without a bot")
	}
	if a := tgBody(t, c.post("/telegram", "{}", "Cookie", cookie)); a.Bot != "" || len(a.Chats) != 0 {
		t.Errorf("state without a bot: %+v", a)
	}
	if rec := c.post("/telegram/link", "{}", "Cookie", cookie); rec.Code != 409 || tgBody(t, rec).Error != "no_bot" {
		t.Errorf("a link without a bot: %d %s", rec.Code, rec.Body)
	}

	// the owner's own bot is not the people's bot: a link to it would never be taken
	if _, err := g.st.W.Exec(`INSERT INTO telegram_bot (id, token, bot_id, username, updated_at) VALUES (1, x'00', 7, 'owner_bot', 1)`); err != nil {
		t.Fatal(err)
	}
	g.setUserBot(t, 7)
	if tgNotify() != nil {
		t.Error("the page offers the owner's own bot")
	}
	g.setUserBot(t, 8)
	n, _ := tgNotify().(map[string]any)
	if n == nil || !strings.HasSuffix(n["endpoint"].(string), "/"+tok+"/telegram") {
		t.Fatalf("tg_notify = %v", n)
	}

	// behind the page password: no cookie, no block
	if rec := c.post("/telegram", "{}"); rec.Code != 401 || tgBody(t, rec).Error != "locked" {
		t.Errorf("without the cookie: %d %s", rec.Code, rec.Body)
	}
	if d := dataOf(t, g.page(tok)); d["tg_notify"] != nil || d["locked"] != true {
		t.Errorf("a locked page carries the block: %v", d["tg_notify"])
	}

	st := tgBody(t, c.post("/telegram", "{}", "Cookie", cookie))
	if st.Bot != "example_people_bot" || st.Limit != 3 || st.ExpiresIn != 0 || len(st.Chats) != 0 {
		t.Fatalf("state: %+v", st)
	}

	// a link: one code, held as its hash, 15 minutes
	rec := c.post("/telegram/link", "{}", "Cookie", cookie)
	a := tgBody(t, rec)
	code, ok := strings.CutPrefix(a.URL, "https://t.me/example_people_bot?start=")
	if rec.Code != 200 || !ok || len(code) != 26 || a.ExpiresIn < 890 || a.ExpiresIn > 900 {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
	if got := tgBody(t, c.post("/telegram", "{}", "Cookie", cookie)); got.ExpiresIn < 890 || got.URL != "" {
		t.Errorf("state while it waits: %+v", got)
	}
	var held string
	if err := g.st.R.QueryRow(`SELECT hash FROM user_telegram_code WHERE user_id = ?`, uid).Scan(&held); err != nil || held == code || held != store.UserTelegramCodeHash(code) {
		t.Errorf("the code is not held as its hash: %q (%v)", held, err)
	}
	if who, err := g.st.TakeUserTelegramCode(g.ctx, store.UserTelegramCodeHash(code), time.Now()); err != nil || who != uid {
		t.Errorf("the code belongs to %q (%v), want the person", who, err)
	}
	if got := tgBody(t, c.post("/telegram", "{}", "Cookie", cookie)); got.ExpiresIn != 0 {
		t.Errorf("a taken code still waits: %+v", got)
	}

	// the bot links two chats: the page lists them without any id of Telegram
	g.chat(t, uid, "aa")
	g.chat(t, uid, "bb")
	g.chat(t, other, "cc")
	rec = c.post("/telegram", "{}", "Cookie", cookie)
	if strings.Contains(rec.Body.String(), "SEALED") || strings.Contains(rec.Body.String(), `"mac"`) {
		t.Errorf("the answer carries chat material: %s", rec.Body)
	}
	st = tgBody(t, rec)
	if len(st.Chats) != 2 || st.Chats[0].Lang != "ru" || st.Chats[0].Muted || !strings.HasPrefix(st.Chats[0].ID, "utc_") || st.Chats[0].LinkedUnix == 0 {
		t.Fatalf("chats: %+v", st.Chats)
	}
	mine, foreign := st.Chats[0].ID, tgBody(t, oc.post("/telegram", "{}", "Cookie", otherCookie)).Chats[0].ID

	// announcements of one chat; a chat that is not theirs is not found, and stays as it was
	if a := tgBody(t, c.post("/telegram/"+mine+"/mute", `{"muted":true}`, "Cookie", cookie)); !a.Chats[0].Muted || st.Chats[1].Muted {
		t.Errorf("mute: %+v", a.Chats)
	}
	if a := tgBody(t, c.post("/telegram/"+mine+"/mute", `{"muted":false}`, "Cookie", cookie)); a.Chats[0].Muted {
		t.Errorf("unmute: %+v", a.Chats)
	}
	if rec := c.post("/telegram/"+foreign+"/mute", `{"muted":true}`, "Cookie", cookie); rec.Code != 404 {
		t.Errorf("another person's chat: %d %s", rec.Code, rec.Body)
	}
	if rec := c.post("/telegram/"+foreign+"/unlink", "{}", "Cookie", cookie); rec.Code != 200 || len(tgBody(t, rec).Chats) != 2 {
		t.Errorf("unlinking another person's chat: %d %s", rec.Code, rec.Body)
	}
	if left := tgBody(t, oc.post("/telegram", "{}", "Cookie", otherCookie)).Chats; len(left) != 1 || left[0].Muted {
		t.Errorf("the other person's chat was touched: %+v", left)
	}
	if rec := c.post("/telegram/not-a-chat!/mute", `{}`, "Cookie", cookie); rec.Code != 404 {
		t.Errorf("a malformed chat id: %d", rec.Code)
	}
	if rec := c.post("/telegram/"+mine+"/wipe", "{}", "Cookie", cookie); rec.Code != 404 {
		t.Errorf("an unknown action: %d", rec.Code)
	}

	// the limit: the person's own wins, and a link is refused before a code is made
	if err := g.st.SetUserNotifyOverride(g.ctx, uid, store.UserTelegramChatLimitKey, "2"); err != nil {
		t.Fatal(err)
	}
	if rec := c.post("/telegram/link", "{}", "Cookie", cookie); rec.Code != 409 || tgBody(t, rec).Error != "chat_limit" {
		t.Errorf("a link at the limit: %d %s", rec.Code, rec.Body)
	}
	if _, err := g.st.UserTelegramCodeExpiry(g.ctx, uid, time.Now()); err == nil {
		t.Error("a refused link left a code")
	}

	// unlink one, then a link, then cancel it
	if a := tgBody(t, c.post("/telegram/"+mine+"/unlink", "{}", "Cookie", cookie)); len(a.Chats) != 1 || a.Limit != 2 {
		t.Errorf("unlink: %+v", a)
	}
	if rec := c.post("/telegram/"+mine+"/unlink", "{}", "Cookie", cookie); rec.Code != 200 {
		t.Errorf("unlinking a chat that is gone: %d", rec.Code)
	}
}

// A change is a write of the page and spends its hourly budget; reading the block (the page does it every few seconds while it waits
// for Telegram) does not.
func TestTelegramBlockReadsAreFree(t *testing.T) {
	g := newGate(t, func(c *subs.Config) { c.MinInterval = -1; c.MaxWritesPerHour = 2 })
	uid, tok := g.newUser("alice", nil)
	cookie := ck(cookieOf(t, g.unlock(t, tok, g.password(uid))))
	c := call{g.h, t, tok}
	g.setUserBot(t, 8)
	for i := 0; i < 10; i++ {
		if rec := c.post("/telegram", "{}", "Cookie", cookie); rec.Code != 200 {
			t.Fatalf("read %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	for _, p := range []string{"/telegram/link", "/telegram/cancel"} {
		if rec := c.post(p, "{}", "Cookie", cookie); rec.Code != 200 {
			t.Fatalf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if rec := c.post("/telegram/link", "{}", "Cookie", cookie); rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Errorf("over the budget of writes: %d %s", rec.Code, rec.Body)
	}
}

func TestTelegramBlockCancelAndSwitches(t *testing.T) {
	g := newGate(t, func(c *subs.Config) { c.MinInterval = -1 })
	uid, tok := g.newUser("alice", nil)
	cookie := ck(cookieOf(t, g.unlock(t, tok, g.password(uid))))
	c := call{g.h, t, tok}
	g.setUserBot(t, 8)

	if a := tgBody(t, c.post("/telegram/link", "{}", "Cookie", cookie)); a.ExpiresIn == 0 {
		t.Fatalf("link: %+v", a)
	}
	if a := tgBody(t, c.post("/telegram/cancel", "{}", "Cookie", cookie)); a.ExpiresIn != 0 || a.URL != "" {
		t.Errorf("cancel: %+v", a)
	}
	for _, action := range []string{"user_telegram_link_begin", "user_telegram_link_cancel"} {
		var n int
		if err := g.st.R.QueryRow(`SELECT count(*) FROM audit WHERE action = ? AND actor = ? AND params LIKE ?`, action, "user:"+uid, `%"user_id":"`+uid+`"%`).Scan(&n); err != nil || n != 1 {
			t.Errorf("audit of %s: %d (%v)", action, n, err)
		}
	}
	if rec := c.post("/telegram", `{"x":1}`, "Cookie", cookie); rec.Code != 400 {
		t.Errorf("an unknown field: %d", rec.Code)
	}
	if rec := c.post("/telegram", "{}", "Cookie", cookie, "Sec-Fetch-Site", "cross-site"); rec.Code != 403 {
		t.Errorf("another origin: %d", rec.Code)
	}
	if rec := fetch(g.h, "/"+tok+"/telegram", chrome, "Cookie", cookie); rec.Code == 200 && strings.Contains(rec.Body.String(), "example_people_bot") {
		t.Error("GET answers the block")
	}

	// the owner switches self-service off: the block goes, the calls refuse
	set := subsettings.Defaults()
	set.UserPage.AllowDeviceSelfService = new(bool)
	if _, err := g.cache.Update(g.ctx, set); err != nil {
		t.Fatal(err)
	}
	if rec := c.post("/telegram", "{}", "Cookie", cookie); rec.Code != 403 || tgBody(t, rec).Error != "self_service_disabled" {
		t.Errorf("switched off: %d %s", rec.Code, rec.Body)
	}
	if dataOf(t, g.page(tok, "Cookie", cookie))["tg_notify"] != nil {
		t.Error("the page offers the block with self-service off")
	}

	// an unknown link gets the decoy, not an answer about a bot
	if rec := (call{g.h, t, strings.Repeat("z", 43)}).post("/telegram", "{}"); rec.Body.String() != decoyBody {
		t.Errorf("an unknown token: %d %s", rec.Code, rec.Body)
	}
}
