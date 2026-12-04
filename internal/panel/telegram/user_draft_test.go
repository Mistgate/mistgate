package telegram

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// draftEnv is a sendEnv with the owner's bot set and one owner (chat 5001) linked to it.
type draftEnv struct {
	*sendEnv
	owner store.Admin
	lang  string
}

const ownerChat = 5001

func newDraftEnv(t *testing.T) *draftEnv {
	t.Helper()
	se := newSendEnv(t)
	se.setBot()
	owner := se.addAdmin("adm_owner", "Owner", store.RoleOwner)
	se.link(owner, ownerChat)
	return &draftEnv{sendEnv: se, owner: owner, lang: se.svc.draftLang(context.Background())}
}

// pending writes a draft row (mode ask) of a kind for a person, made now.
func (e *draftEnv) pending(id, user, kind, params string) {
	e.t.Helper()
	if params == "" {
		params = "{}"
	}
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: id, UserID: user, Kind: kind, Dedupe: "d-" + id, ParamsJSON: params,
		Loud: true, Channels: store.UserNoticeTelegram, CreatedAt: e.clk.now(), DueAt: e.clk.now(), Approval: store.UserNoticeApprovalPending})
	if err != nil || !ok {
		e.t.Fatalf("enqueue %s: %v %v", id, ok, err)
	}
}

// people makes n people with a chat each, ids usr_0 ... and chats 2000 ...
func (e *draftEnv) people(n int) {
	e.t.Helper()
	for i := range n {
		e.addUser(fmt.Sprintf("usr_%d", i))
	}
}

func (e *draftEnv) drafts() {
	e.t.Helper()
	if err := e.svc.userDraftPass(context.Background()); err != nil {
		e.t.Fatalf("drafts pass: %v", err)
	}
}

// settle lets the rows made so far be joined into a draft.
func (e *draftEnv) settle() { e.clk.advance(userDraftSettle + time.Second) }

// cards are the messages with buttons the owner's bot sent, in order.
func (e *draftEnv) cards() []sentMsg {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	var out []sentMsg
	for _, m := range e.tg.sent {
		if len(m.Buttons) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// card is the only card there is.
func (e *draftEnv) card() sentMsg {
	e.t.Helper()
	cards := e.cards()
	if len(cards) != 1 {
		e.t.Fatalf("%d cards, want 1: %+v", len(cards), cards)
	}
	return cards[0]
}

func (e *draftEnv) edits() []editedMsg {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	return append([]editedMsg(nil), e.tg.edits...)
}

func (e *draftEnv) answers() []string {
	e.tg.mu.Lock()
	defer e.tg.mu.Unlock()
	return append([]string(nil), e.tg.answers...)
}

// hear lets the owner's bot hear what was queued, the way the edge does.
func (e *draftEnv) hear() {
	e.t.Helper()
	if err := e.svc.pollAdminLink(context.Background()); err != nil {
		e.t.Fatalf("poll: %v", err)
	}
}

// approvals counts the rows of the draft kinds by their approval.
func (e *draftEnv) approvals() map[string]int {
	e.t.Helper()
	rows, err := e.st.R.Query(`SELECT approval, count(*) FROM user_notice GROUP BY approval`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var a string
		var n int
		if err := rows.Scan(&a, &n); err != nil {
			e.t.Fatal(err)
		}
		out[a] = n
	}
	return out
}

func (e *draftEnv) auditCount(action string) int {
	e.t.Helper()
	var n int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM audit WHERE action = ?`, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *draftEnv) draftRow(id string) store.UserDraft {
	e.t.Helper()
	d, err := e.st.UserDraft(context.Background(), id)
	if err != nil {
		e.t.Fatalf("draft %s: %v", id, err)
	}
	return d
}

func draftID(data string) string {
	_, id, _ := strings.Cut(strings.TrimPrefix(data, "ud:"), ":")
	return id
}

// A new draft is shown to the owner once: one card with the kind, the number of people, the text as they read it and when it burns,
// two buttons, and nothing that names a person, a chat or a link. Before the settle time the rows may still be joined by more, so
// nothing is shown; a pass again, and a restart (another Service on the same store), show nothing twice.
func TestDraftShownOnce(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.drafts()
	if len(e.cards()) != 0 {
		t.Fatalf("a card before the rows settled: %+v", e.cards())
	}
	e.settle()
	e.drafts()
	c := e.card()
	if c.Chat != ownerChat || len(c.Buttons) != 2 || !strings.HasPrefix(c.Buttons[0], "ud:s:") || !strings.HasPrefix(c.Buttons[1], "ud:n:") || c.Silent {
		t.Errorf("the card = %+v", c)
	}
	for _, b := range c.Buttons {
		if len(b) > 64 {
			t.Errorf("callback_data of %d bytes", len(b))
		}
	}
	sample := "Expired." // the test kind says its language after the dot
	if e.lang == "ru" {
		sample = "Срок вышел."
	}
	for _, want := range []string{draftLabel("expired", e.lang), fmt.Sprintf("%s: 2", draftPeople.in(e.lang)), sample, "UTC"} {
		if !strings.Contains(c.Text, want) {
			t.Errorf("the card lacks %q: %q", want, c.Text)
		}
	}
	for _, leak := range []string{"usr_", "name-", fmt.Sprint(ownerChat), "http", "t.me"} {
		if strings.Contains(c.Text, leak) {
			t.Errorf("the card names %q: %q", leak, c.Text)
		}
	}
	e.hear()
	if got := e.tg.allowedUpdates(); len(got) != 2 || got[1] != "callback_query" {
		t.Errorf("allowed_updates of the owner's bot = %v", got)
	}
	// both rows are one draft, and the card is its row
	id := draftID(c.Buttons[0])
	var same int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_notice WHERE draft_id = ?`, id).Scan(&same); err != nil || same != 2 {
		t.Errorf("rows of the draft %s: %d %v", id, same, err)
	}
	if d := e.draftRow(id); d.ShownAt.IsZero() || d.Pending != 2 {
		t.Errorf("the card row = %+v", d)
	}

	e.drafts()
	e.clk.advance(time.Minute)
	e.drafts()
	restarted, err := New(e.svc.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.userDraftPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.card()
	if admin, _, err := e.st.PendingTelegramLinkCodes(context.Background(), e.clk.now()); err != nil || !admin {
		t.Errorf("the owner's bot is polled while a card is open: %v %v", admin, err)
	}
}

// The drafts of one kind that wait together are one card for the whole batch, with its own buttons; another kind is another card,
// and a row that comes after the card was shown is a new draft with a new card (the first one is not changed).
func TestDraftsOfAKindAreOneCard(t *testing.T) {
	e := newDraftEnv(t)
	e.people(41)
	for i := range 40 {
		e.pending(fmt.Sprintf("a%d", i), fmt.Sprintf("usr_%d", i), "expired", "")
	}
	e.pending("b0", "usr_0", "quota_warn", `{"pct": 80}`)
	e.pending("b1", "usr_1", "quota_warn", `{"pct": 80}`)
	e.settle()
	e.drafts()
	cards := e.cards()
	if len(cards) != 2 || cards[0].Buttons[0] == cards[1].Buttons[0] {
		t.Fatalf("%d cards, want 2 (one per kind): %+v", len(cards), cards)
	}
	var batch sentMsg
	for _, c := range cards {
		if strings.Contains(c.Text, draftLabel("expired", e.lang)) {
			batch = c
		}
	}
	if !strings.Contains(batch.Text, fmt.Sprintf("%s: 40", draftPeople.in(e.lang))) {
		t.Errorf("no card of 40 people: %+v", cards)
	}
	// the buttons of the batch decide all 40 rows
	var rows int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_notice WHERE draft_id = ?`, draftID(batch.Buttons[0])).Scan(&rows); err != nil || rows != 40 {
		t.Errorf("rows of the batch: %d %v", rows, err)
	}
	e.tg.press(ownerChat, ownerChat, batch.ID, batch.Buttons[1])
	e.hear()
	if got := e.approvals(); got["dismissed"] != 40 || got["pending"] != 2 {
		t.Errorf("approvals = %v", got)
	}
	// a row that comes after the card was shown is a draft of its own, with a card of its own
	e.pending("late", "usr_40", "expired", "")
	e.settle()
	e.drafts()
	if len(e.cards()) != 3 {
		t.Errorf("a late row is a card of its own: %d cards", len(e.cards()))
	}
}

// "Send" approves every row of the draft: the card is edited to say how many, its buttons go, the owner's press is in the audit, and
// the people get their notice.
func TestDraftSend(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.joinChat("usr_0", 2000, "en")
	e.joinChat("usr_1", 2001, "ru")
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	if n := e.pass(); n != 0 || len(e.sentMsgs()) != 0 {
		t.Fatalf("a draft that waits was sent: %d %v", n, e.sentMsgs())
	}

	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	if got := e.approvals(); got["approved"] != 2 || len(got) != 1 {
		t.Fatalf("approvals = %v", got)
	}
	want := fmt.Sprintf(draftSent.in(e.lang), 2)
	edits := e.edits()
	if len(edits) != 1 || edits[0].Chat != ownerChat || edits[0].ID != c.ID || edits[0].Buttons != 0 || !strings.HasSuffix(edits[0].Text, want) {
		t.Errorf("edits = %+v, want one ending with %q", edits, want)
	}
	if got := e.answers(); len(got) != 1 || got[0] != want {
		t.Errorf("answers = %q", got)
	}
	if d := e.draftRow(draftID(c.Buttons[0])); d.Outcome == "" || d.Outcome != store.UserDraftSent || d.People != 2 {
		t.Errorf("the card is not closed as sent: %+v", d)
	}
	if e.auditCount("user_draft_send") != 1 {
		t.Error("the press is not in the audit")
	}
	var params string
	if err := e.st.R.QueryRow(`SELECT params FROM audit WHERE action = 'user_draft_send'`).Scan(&params); err != nil || strings.Contains(params, "usr_") || strings.Contains(params, "name-") {
		t.Errorf("audit params %q %v", params, err)
	}
	if admin, _, err := e.st.PendingTelegramLinkCodes(context.Background(), e.clk.now()); err != nil || admin {
		t.Errorf("the owner's bot is still polled with no card open: %v %v", admin, err)
	}

	if n := e.pass(); n != 2 {
		t.Fatalf("the sender took %d notices", n)
	}
	if got := len(e.sentMsgs()); got != 2 {
		t.Errorf("%d messages to people, want 2", got)
	}
	if got := e.utg.sentTo(2001); len(got) != 1 || got[0] != "Срок вышел.ru" {
		t.Errorf("the second person got %q", got)
	}
}

// "Don't send" dismisses every row: nobody gets anything, and the card says so.
func TestDraftDismiss(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.joinChat("usr_0", 2000, "en")
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1])
	e.hear()
	if got := e.approvals(); got["dismissed"] != 2 || len(got) != 1 {
		t.Fatalf("approvals = %v", got)
	}
	if edits := e.edits(); len(edits) != 1 || !strings.HasSuffix(edits[0].Text, draftDismissed.in(e.lang)) {
		t.Errorf("edits = %+v", edits)
	}
	if n := e.pass(); n != 0 || len(e.sentMsgs()) != 0 {
		t.Errorf("a dismissed draft was sent: %d %v", n, e.sentMsgs())
	}
	if e.auditCount("user_draft_dismiss") != 1 {
		t.Error("the press is not in the audit")
	}
}

// A press counts only from the private chat of the owner, on the card that was sent to him for that draft. Everything else is
// ignored with no answer and no change; a press on a card the draft does not know is answered "gone" and changes nothing.
func TestDraftPressIsChecked(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	helper := e.addAdmin("adm_helper", "Helper", store.RoleHelper)
	e.link(helper, 6001)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	data := c.Buttons[0]

	for name, press := range map[string]func(){
		"a chat that is linked to nobody": func() { e.tg.press(7777, 7777, c.ID, data) },
		"a helper's chat":                 func() { e.tg.press(6001, 6001, c.ID, data) },
		"another person in the chat":      func() { e.tg.press(9999, ownerChat, c.ID, data) },
		"data of another feature":         func() { e.tg.press(ownerChat, ownerChat, c.ID, "x:s:"+draftID(data)) },
		"an unknown button":               func() { e.tg.press(ownerChat, ownerChat, c.ID, "ud:z:"+draftID(data)) },
		"data that is too long":           func() { e.tg.press(ownerChat, ownerChat, c.ID, "ud:s:"+strings.Repeat("x", 80)) },
		"data with no draft":              func() { e.tg.press(ownerChat, ownerChat, c.ID, "ud:s:") },
		"a chat the owner is not in":      func() { e.tg.press(ownerChat, -ownerChat, c.ID, data) },
	} {
		press()
		e.hear()
		if got := e.approvals(); got["pending"] != 1 || len(got) != 1 {
			t.Fatalf("%s changed the rows: %v", name, got)
		}
		if len(e.answers()) != 0 || len(e.edits()) != 0 {
			t.Fatalf("%s was answered: %q %+v", name, e.answers(), e.edits())
		}
	}
	// the owner, but another message than the card of this draft, and a draft that does not exist
	e.tg.press(ownerChat, ownerChat, c.ID+1, data)
	e.tg.press(ownerChat, ownerChat, c.ID, "ud:s:dg_expired_1")
	e.hear()
	if got := e.approvals(); got["pending"] != 1 || len(got) != 1 {
		t.Fatalf("a wrong card changed the rows: %v", got)
	}
	if got := e.answers(); len(got) != 2 || got[0] != draftGone.in(e.lang) || got[1] != draftGone.in(e.lang) {
		t.Errorf("answers = %q", got)
	}
	if e.auditCount("user_draft_send") != 0 {
		t.Error("a refused press is in the audit as a decision")
	}
	// and the real one still works afterwards
	e.tg.press(ownerChat, ownerChat, c.ID, data)
	e.hear()
	if got := e.approvals(); got["approved"] != 1 {
		t.Errorf("the owner's press did not work: %v", got)
	}
}

// A second press on a decided card changes nothing: the first decision stands, and there is one audit row.
func TestDraftPressTwice(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1]) // "Don't send" after "Send"
	e.hear()
	if got := e.approvals(); got["approved"] != 2 || len(got) != 1 {
		t.Errorf("approvals = %v", got)
	}
	if e.auditCount("user_draft_send") != 1 || e.auditCount("user_draft_dismiss") != 0 {
		t.Error("a repeated press is in the audit")
	}
	want := fmt.Sprintf(draftSent.in(e.lang), 2)
	if got := e.answers(); len(got) != 3 || got[1] != want || got[2] != want {
		t.Errorf("answers = %q, each press says how it ended", got)
	}
	if len(e.edits()) != 1 {
		t.Errorf("the card was edited %d times", len(e.edits()))
	}
}

// A draft nobody answers burns after its time: the rows are finished as expired, nothing goes to people, and the card says so.
func TestDraftExpires(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.joinChat("usr_0", 2000, "en")
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	e.clk.advance(29 * time.Minute)
	e.drafts()
	if len(e.edits()) != 0 || e.approvals()["pending"] != 2 {
		t.Fatalf("it burned too early: %v %+v", e.approvals(), e.edits())
	}
	e.clk.advance(2 * time.Minute)
	e.drafts()
	if got := e.approvals(); got["expired"] != 2 || len(got) != 1 {
		t.Fatalf("approvals = %v", got)
	}
	if edits := e.edits(); len(edits) != 1 || edits[0].ID != c.ID || edits[0].Buttons != 0 || !strings.HasSuffix(edits[0].Text, draftExpired.in(e.lang)) {
		t.Errorf("edits = %+v", edits)
	}
	if d := e.draftRow(draftID(c.Buttons[0])); d.Outcome == "" || d.Outcome != store.UserDraftExpired {
		t.Errorf("the card = %+v", d)
	}
	if e.pass() != 0 || len(e.sentMsgs()) != 0 {
		t.Error("an expired draft was sent")
	}
	if e.auditCount("user_draft_expire") != 1 {
		t.Error("the burn is not in the audit")
	}
	// a press that comes late finds a closed card and changes nothing
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	if got := e.approvals(); got["expired"] != 2 || len(got) != 1 {
		t.Errorf("a late press changed the rows: %v", got)
	}
	if got := e.answers(); len(got) != 1 || got[0] != draftExpired.in(e.lang) {
		t.Errorf("answers = %q", got)
	}
}

// With "auto_send" a draft nobody answers goes out by itself at the end of its time, and the card says it was sent. The time is the
// setting too.
func TestDraftAutoSend(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.joinChat("usr_0", 2000, "en")
	e.joinChat("usr_1", 2001, "en")
	e.reset()
	if err := e.st.SetUserNotifySetting(context.Background(), store.UserDraftsSettingKey, `{"ttl_min":10,"auto_send":true}`); err != nil {
		t.Fatal(err)
	}
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	if !strings.Contains(c.Text, strings.SplitN(draftAuto.in(e.lang), "%s", 2)[0]) {
		t.Errorf("the card does not say it goes by itself: %q", c.Text)
	}
	e.clk.advance(9 * time.Minute)
	e.drafts()
	if e.approvals()["pending"] != 2 {
		t.Fatal("it went out too early")
	}
	e.clk.advance(2 * time.Minute)
	e.drafts()
	if got := e.approvals(); got["approved"] != 2 || len(got) != 1 {
		t.Fatalf("approvals = %v", got)
	}
	if edits := e.edits(); len(edits) != 1 || !strings.HasSuffix(edits[0].Text, fmt.Sprintf(draftSent.in(e.lang), 2)) {
		t.Errorf("edits = %+v", edits)
	}
	if n := e.pass(); n != 2 || len(e.sentMsgs()) != 2 {
		t.Errorf("the people got %d messages", len(e.sentMsgs()))
	}
	if e.auditCount("user_draft_auto_send") != 1 {
		t.Error("the automatic send is not in the audit")
	}
}

// Without the owner's bot or an owner chat nothing is shown, the rows stay pending (the draft is not lost), and they burn in time.
func TestDraftWithNobodyToShow(t *testing.T) {
	se := newSendEnv(t) // no bot of the owner, no admin
	e := &draftEnv{sendEnv: se, lang: "en"}
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	if e.tg.total() != 0 || e.approvals()["pending"] != 1 {
		t.Fatalf("a draft with nobody to show: %d messages, %v", e.tg.total(), e.approvals())
	}
	var cards int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_draft`).Scan(&cards); err != nil || cards != 0 {
		t.Errorf("a card row with no owner: %d %v", cards, err)
	}
	// the owner appears in time: the draft is shown then
	e.setBot()
	e.link(e.addAdmin("adm_owner", "Owner", store.RoleOwner), ownerChat)
	e.drafts()
	e.card()
	// and one that is never shown burns
	e2 := &draftEnv{sendEnv: newSendEnv(t), lang: "en"}
	e2.people(1)
	e2.pending("n1", "usr_0", "expired", "")
	e2.clk.advance(31 * time.Minute)
	e2.drafts()
	if got := e2.approvals(); got["expired"] != 1 {
		t.Errorf("approvals = %v", got)
	}
}

// A card that did not go is sent again, not twice: a failure leaves the draft unshown, the next pass sends what is missing. A second
// owner gets a card too, and a press of one of them closes both.
func TestDraftSendRetriesAndTwoOwners(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	second := e.addAdmin("adm_owner2", "Second", store.RoleOwner)
	e.link(second, 5002)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.tg.mu.Lock()
	e.tg.sendPlan = []planned{{}, {status: 500, desc: "boom"}} // the first copy goes, the second fails
	e.tg.mu.Unlock()
	e.drafts()
	if got := e.cards(); len(got) != 1 {
		t.Fatalf("%d cards after a failure", len(got))
	}
	id := draftID(e.cards()[0].Buttons[0])
	if d := e.draftRow(id); !d.ShownAt.IsZero() {
		t.Fatal("a draft that was not shown to every owner is marked shown")
	}
	e.drafts()
	cards := e.cards()
	if len(cards) != 2 || cards[0].Chat == cards[1].Chat {
		t.Fatalf("cards = %+v, want one per owner and no repeat", cards)
	}
	if d := e.draftRow(id); d.ShownAt.IsZero() {
		t.Fatal("the draft is not marked shown")
	}
	e.drafts()
	if len(e.cards()) != 2 {
		t.Error("a shown draft was sent again")
	}
	var second5002 sentMsg
	for _, c := range cards {
		if c.Chat == 5002 {
			second5002 = c
		}
	}
	e.tg.press(5002, 5002, second5002.ID, second5002.Buttons[0])
	e.hear()
	edits := e.edits()
	if len(edits) != 2 || edits[0].Chat == edits[1].Chat {
		t.Errorf("both cards are edited once: %+v", edits)
	}
	if e.auditCount("user_draft_send") != 1 {
		t.Error("audit")
	}
	var actor string
	if err := e.st.R.QueryRow(`SELECT actor FROM audit WHERE action = 'user_draft_send'`).Scan(&actor); err != nil || actor != "adm_owner2" {
		t.Errorf("the decision is the second owner's: %q %v", actor, err)
	}
}

// An edit that fails now leaves the card open for the next pass; one Telegram refuses for good (the message is gone) lets it go.
func TestDraftEditRetries(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	e.tg.mu.Lock()
	e.tg.editPlan = []planned{{status: 500, desc: "boom"}}
	e.tg.mu.Unlock()
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1])
	e.hear()
	id := draftID(c.Buttons[0])
	if d := e.draftRow(id); d.Outcome != "" || e.approvals()["dismissed"] != 1 {
		t.Fatalf("the decision stands, the card stays open until its edit goes: %+v", d)
	}
	e.drafts()
	if d := e.draftRow(id); d.Outcome == "" || len(e.edits()) != 1 {
		t.Errorf("the next pass edits and closes it: %+v %+v", d, e.edits())
	}

	// a message the owner deleted
	e.pending("n2", "usr_0", "quota_warn", "")
	e.settle()
	e.drafts()
	c2 := e.cards()[1]
	e.tg.mu.Lock()
	e.tg.editPlan = []planned{{status: 400, desc: "Bad Request: message to edit not found"}}
	e.tg.mu.Unlock()
	e.tg.press(ownerChat, ownerChat, c2.ID, c2.Buttons[1])
	e.hear()
	if d := e.draftRow(draftID(c2.Buttons[0])); d.Outcome == "" {
		t.Error("a card that cannot be edited ever stays open")
	}
}

// The card of a device's notice names the type and not the label the owner may have switched on in the person's own text.
func TestDraftLeavesTheDeviceNameOut(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.svc.kinds["device_removed"] = userOwnerKinds()["device_removed"]
	e.pending("n1", "usr_0", "device_removed", `{"platform":"ios","name":"Masha iPhone"}`)
	e.settle()
	e.drafts()
	c := e.card()
	if strings.Contains(c.Text, "Masha") || !strings.Contains(c.Text, "iPhone") {
		t.Errorf("the card = %q", c.Text)
	}
}

// The VPS: the loops show the card and hear the press on their own, and the people's bot asks for messages only.
func TestDraftsOnTheVPSLoops(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.joinChat("usr_0", 2000, "en")
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.clk.advance(time.Minute)
	e.run()
	waitFor(t, "the card", func() bool { return len(e.cards()) == 1 })
	c := e.cards()[0]
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	waitFor(t, "the edit", func() bool { return len(e.edits()) == 1 })
	waitFor(t, "the message to the person", func() bool { return len(e.sentMsgs()) == 1 })
	if got := e.utg.allowedUpdates(); len(got) != 1 || got[0] != "message" {
		t.Errorf("allowed_updates of the people's bot = %v", got)
	}
	if got := e.tg.allowedUpdates(); len(got) != 2 {
		t.Errorf("allowed_updates of the owner's bot = %v", got)
	}
}

// The settings of the drafts: a bad value is the default, never an instant burn or a draft that waits for ever.
func TestDraftSettingsDefaults(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		ttl  time.Duration
		auto bool
	}{
		{"", 30 * time.Minute, false},
		{`{"ttl_min":45,"auto_send":true}`, 45 * time.Minute, true},
		{`{"ttl_min":0}`, 30 * time.Minute, false},
		{`{"ttl_min":1441,"auto_send":true}`, 30 * time.Minute, true},
		{`{"ttl_min":"x","auto_send":"yes"}`, 30 * time.Minute, false},
		{`not json`, 30 * time.Minute, false},
	} {
		got := store.ResolveUserDraftSettings(map[string]string{store.UserDraftsSettingKey: tc.raw})
		if got.TTL != tc.ttl || got.AutoSend != tc.auto {
			t.Errorf("%q: %+v", tc.raw, got)
		}
	}
}
