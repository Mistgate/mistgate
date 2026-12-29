package telegram

import (
	"context"
	"encoding/json"
	"errors"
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
	e.pendingIn(id, "", user, kind, params)
}

// pendingIn is pending for a row that carries the id of a draft (an incident's rows do).
func (e *draftEnv) pendingIn(id, draft, user, kind, params string) {
	e.t.Helper()
	if params == "" {
		params = "{}"
	}
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: id, UserID: user, Kind: kind, Dedupe: "d-" + id, ParamsJSON: params, DraftID: draft,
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
// three buttons, and nothing that names a person, a chat or a link. Before the settle time the rows may still be joined by more, so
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
	if c.Chat != ownerChat || len(c.Buttons) != 3 || !strings.HasPrefix(c.Buttons[0], "ud:s:") || !strings.HasPrefix(c.Buttons[1], "ud:n:") || c.Silent {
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
	// owner decision 7: the card of the other chat says where it was decided, the card that was pressed does not; neither has buttons
	elsewhere := draftElsewhere.in(e.lang)
	for _, ed := range edits {
		if ed.Buttons != 0 || strings.Contains(ed.Text, elsewhere) != (ed.Chat == ownerChat) {
			t.Errorf("the edit of chat %d: %d buttons, %q", ed.Chat, ed.Buttons, ed.Text)
		}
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

// Who decided is on record with the decision: an edit that fails and is retried by a later pass (which was not at the press) still
// tells the other owner's card where it was decided, and the card of the one who pressed never says it.
func TestDraftElsewhereSurvivesARetriedEdit(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	second := e.addAdmin("adm_owner2", "Second", store.RoleOwner)
	e.link(second, 5002)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	cards := e.cards()
	if len(cards) != 2 {
		t.Fatalf("%d cards", len(cards))
	}
	var press sentMsg
	for _, c := range cards {
		if c.Chat == 5002 {
			press = c
		}
	}
	e.tg.mu.Lock()
	e.tg.editPlan = []planned{{status: 500, desc: "boom"}} // the first edit of the press fails: the draft stays decided but open
	e.tg.mu.Unlock()
	e.tg.press(5002, 5002, press.ID, press.Buttons[0])
	e.hear()
	id := draftID(press.Buttons[0])
	if d := e.draftRow(id); d.Outcome != "" || !strings.Contains(d.Msgs, store.UserDraftDecidedByKey+"adm_owner2") {
		t.Fatalf("decided, not closed, and the decider is on record: %+v", d)
	}
	e.drafts() // a later pass, with nothing of the press in hand
	elsewhere := draftElsewhere.in(e.lang)
	last := map[int64]editedMsg{}
	for _, ed := range e.edits() {
		last[ed.Chat] = ed
	}
	if len(last) != 2 {
		t.Fatalf("both cards are edited: %+v", e.edits())
	}
	for chat, ed := range last {
		if ed.Buttons != 0 || strings.Contains(ed.Text, elsewhere) != (chat == ownerChat) {
			t.Errorf("the edit of chat %d: %d buttons, %q", chat, ed.Buttons, ed.Text)
		}
	}
	if d := e.draftRow(id); d.Outcome == "" {
		t.Error("the retried pass did not close the card")
	}
}

// The card of a device's notice names the type and not the label the owner may have switched on in the person's own text.
func TestDraftLeavesTheDeviceNameOut(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.svc.userKinds()["device_removed"] = userOwnerKinds()["device_removed"]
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
	// The fake shows the card before its id is on record, and its press has no date: one made in between is of a card nobody knows.
	// A dated one is heard again (TestDraftPressIsKeptUntilItCanBeHeard).
	waitFor(t, "the card's id on record", func() bool { return parseDraftMsgs(e.draftRow(draftID(c.Buttons[0])).Msgs)[e.owner.ID] == c.ID })
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	// the press and a pass of the loop may both edit the card (Telegram answers the second "not modified"): at least one does
	waitFor(t, "the edit", func() bool { return len(e.edits()) >= 1 })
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

// A press that is heard after the deadline of the draft is not a decision: the deadline is. The button is checked in the statement
// that decides, so it does not matter that the pass that burns the draft has not run yet; the card says it burned, and with
// auto_send what the deadline does is send, whichever button it was.
func TestDraftPressAfterTheDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, setting string
		button        int
		approval      string
		audit         string
	}{
		{"burns", "", 0, "expired", "user_draft_expire"},
		{"burns on a skip", "", 1, "expired", "user_draft_expire"},
		{"auto send", `{"ttl_min":30,"auto_send":true}`, 0, "approved", "user_draft_auto_send"},
		{"auto send on a skip", `{"ttl_min":30,"auto_send":true}`, 1, "approved", "user_draft_auto_send"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDraftEnv(t)
			e.people(2)
			if tc.setting != "" {
				if err := e.st.SetUserNotifySetting(context.Background(), store.UserDraftsSettingKey, tc.setting); err != nil {
					t.Fatal(err)
				}
			}
			e.pending("n1", "usr_0", "expired", "")
			e.pending("n2", "usr_1", "expired", "")
			e.settle()
			e.drafts()
			c := e.card()
			e.clk.advance(31 * time.Minute) // no pass ran: the rows still wait
			if e.approvals()["pending"] != 2 {
				t.Fatal("the draft was settled before the press")
			}
			e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[tc.button])
			e.hear()
			if got := e.approvals(); got[tc.approval] != 2 || len(got) != 1 {
				t.Fatalf("approvals = %v, want both %s", got, tc.approval)
			}
			if e.auditCount("user_draft_send")+e.auditCount("user_draft_dismiss") != 0 || e.auditCount(tc.audit) != 1 {
				t.Errorf("the audit has the press as a decision, or lacks %s", tc.audit)
			}
			outcome, people := draftResult(e.draftRow(draftID(c.Buttons[0])))
			if want := draftStatus(e.lang, outcome, people); len(e.answers()) != 1 || e.answers()[0] != want || len(e.edits()) != 1 || !strings.HasSuffix(e.edits()[0].Text, want) {
				t.Errorf("answers %q, edits %+v, want the card to say %q", e.answers(), e.edits(), want)
			}
		})
	}
}

// The card fixes what the draft is: rows that come with the id of a draft after its card was made are a draft of their own, and the
// buttons decide exactly the rows the card counted.
func TestDraftCompositionIsFixed(t *testing.T) {
	e := newDraftEnv(t)
	e.people(3)
	e.pendingIn("i1", "dr_inc", "usr_0", "expired", "")
	e.pendingIn("i2", "dr_inc", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	if !strings.Contains(c.Text, fmt.Sprintf("%s: 2", draftPeople.in(e.lang))) || draftID(c.Buttons[0]) != "dr_inc" {
		t.Fatalf("the card = %+v", c)
	}
	e.pendingIn("i3", "dr_inc", "usr_2", "expired", "") // the incident goes on after the owner saw the card
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	if got := e.approvals(); got["approved"] != 2 || got["pending"] != 1 || len(got) != 2 {
		t.Fatalf("the press decided what the card did not count: %v", got)
	}
	var approved int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_notice WHERE id = 'i3' AND approval = 'pending' AND draft_id LIKE 'dr!_inc~%' ESCAPE '!'`).Scan(&approved); err != nil || approved != 1 {
		t.Errorf("the late row is not a draft of its own: %d %v", approved, err)
	}
	e.settle()
	e.drafts()
	if cards := e.cards(); len(cards) != 2 || !strings.Contains(cards[1].Buttons[0], "dr_inc~") {
		t.Errorf("the late row has no card of its own: %+v", cards)
	}
}

// Cards that are shown and still wait do not crowd out a new one (a read of the oldest 20 would), nor do decided cards whose edit
// keeps failing.
func TestDraftsDoNotStarve(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	const shown = 24
	for i := range shown {
		e.pendingIn(fmt.Sprintf("n%d", i), fmt.Sprintf("dr_%02d", i), "usr_0", "expired", "")
	}
	e.settle()
	for range shown/userDraftShowMax + 1 {
		e.drafts()
	}
	if len(e.cards()) != shown {
		t.Fatalf("%d cards, want %d", len(e.cards()), shown)
	}
	e.pending("new", "usr_0", "quota_warn", "")
	e.settle()
	e.drafts()
	if cards := e.cards(); len(cards) != shown+1 || !strings.Contains(cards[shown].Text, draftLabel("quota_warn", e.lang)) {
		t.Fatalf("the new draft is not shown among %d: %d cards", shown, len(e.cards()))
	}
	// 22 of them are decided and their edits fail: they stay open, 20 at a time, and the next new draft is still shown
	e.tg.mu.Lock()
	for range 200 {
		e.tg.editPlan = append(e.tg.editPlan, planned{status: 500, desc: "boom"})
	}
	e.tg.mu.Unlock()
	for _, c := range e.cards()[:22] {
		e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1])
	}
	e.hear()
	e.pending("newer", "usr_0", "restored", "")
	e.settle()
	e.drafts()
	if cards := e.cards(); len(cards) != shown+2 {
		t.Fatalf("a new draft is crowded out by decided cards: %d cards", len(cards))
	}
}

// The pass stops before its lease ends, and the id of a card that went out is on record even when the pass ran out of time right
// after it: a press on that card is then believed.
func TestDraftPassEndsInsideItsLease(t *testing.T) {
	hold := userDraftHold
	userDraftHold = userStoreTimeout + 500*time.Millisecond
	defer func() { userDraftHold = hold }()
	e := newDraftEnv(t)
	e.people(1)
	e.link(e.addAdmin("adm_owner2", "Second", store.RoleOwner), 5002)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	started := make(chan struct{})
	e.tg.mu.Lock()
	e.tg.blockSendCall = e.tg.calls["sendMessage"] + 2 // the first copy goes, the second hangs
	e.tg.blockSendStarted = started
	e.tg.mu.Unlock()
	begin := time.Now()
	if err := e.svc.userDraftPass(context.Background()); err != nil && !errors.Is(err, context.DeadlineExceeded) { // out of time, and says so
		t.Fatal(err)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("the pass took %v with a send that hangs: it outlives its lease of %v", took, userDraftHold)
	}
	<-started
	d := e.draftRow(draftID(e.cards()[0].Buttons[0]))
	if got := parseDraftMsgs(d.Msgs); len(got) != 1 || !d.ShownAt.IsZero() {
		t.Fatalf("the id of the card that went out is not on record: %+v", d)
	}
	userDraftHold = hold
	e.drafts() // the lease is free again: the missing copy goes, the first is not sent twice
	if cards := e.cards(); len(cards) != 2 || e.draftRow(d.ID).ShownAt.IsZero() {
		t.Fatalf("cards = %+v", cards)
	}
}

// A press that cannot be carried out yet because the id of its card is not on record is not lost: the offset of the poll stays
// before it and it is heard again. One that still has no card on record after the pass that sent it could write is answered once.
func TestDraftPressIsKeptUntilItCanBeHeard(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	id := draftID(c.Buttons[0])
	d := e.draftRow(id)
	// the card went out, and the write of its id has not happened (a crash, a slow database)
	if err := e.st.SetUserDraftShown(context.Background(), id, "{}", time.Time{}); err != nil {
		t.Fatal(err)
	}
	e.tg.pressDate = e.clk.now().Unix()
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	if err := e.svc.pollAdminLink(context.Background()); err == nil {
		t.Fatal("a press that could not be carried out was taken as heard")
	}
	if got := e.approvals(); got["pending"] != 1 || len(got) != 1 {
		t.Fatalf("approvals = %v", got)
	}
	if err := e.st.SetUserDraftShown(context.Background(), id, d.Msgs, d.ShownAt); err != nil {
		t.Fatal(err)
	}
	e.hear()
	if got := e.approvals(); got["approved"] != 1 || len(got) != 1 {
		t.Fatalf("the kept press was not carried out: %v", got)
	}
	e.tg.mu.Lock()
	offsets := append([]int64(nil), e.tg.offsets...)
	e.tg.mu.Unlock()
	if n := len(offsets); n < 2 || offsets[n-1] != offsets[n-2] {
		t.Errorf("the offset moved past a press that was not heard: %v", offsets)
	}
	// a draft that was shown and has no card for this admin: answered "gone", and the queue moves on
	e.pending("n2", "usr_0", "quota_warn", "")
	e.settle()
	e.drafts()
	c2 := e.cards()[1]
	if err := e.st.SetUserDraftShown(context.Background(), draftID(c2.Buttons[0]), "{}", e.clk.now()); err != nil {
		t.Fatal(err)
	}
	e.clk.advance(userDraftHold + time.Second) // long enough for the pass that sent the card to have written its id
	e.tg.press(ownerChat, ownerChat, c2.ID, c2.Buttons[0])
	e.hear()
	if got := e.answers(); got[len(got)-1] != draftGone.in(e.lang) || e.approvals()["pending"] != 1 {
		t.Errorf("answers = %q, approvals = %v", got, e.approvals())
	}
}

// On the edge the queue of the owner's bot is read, without waiting, before anything is burned or sent: the press of a card that is
// in time is carried out, one on a draft past its time is answered by the deadline, and an idle tick does not call Telegram.
func TestDraftsOnTheEdgeHearPressesFirst(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	ctx := context.Background()
	if err := e.svc.UserDrafts(ctx); err != nil || e.tg.total() != 0 {
		t.Fatalf("an idle tick called Telegram: %v %d", err, e.tg.total())
	}
	e.pending("old", "usr_0", "expired", "")
	e.settle()
	e.drafts() // shown at once on the edge too: the tick below runs this pass
	e.clk.advance(20 * time.Minute)
	e.pending("young", "usr_1", "quota_warn", "")
	e.settle()
	e.drafts()
	cards := e.cards()
	if len(cards) != 2 {
		t.Fatalf("cards = %+v", cards)
	}
	e.clk.advance(10 * time.Minute) // "old" is past its time, "young" is not
	for _, c := range cards {
		e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	}
	if err := e.svc.UserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.approvals(); got["approved"] != 1 || got["expired"] != 1 || len(got) != 2 {
		t.Fatalf("approvals = %v", got)
	}
	e.tg.mu.Lock()
	timeouts := append([]int(nil), e.tg.timeouts...)
	e.tg.mu.Unlock()
	if len(timeouts) != 1 || timeouts[0] != 0 {
		t.Errorf("the queue was read with timeouts %v, want one without waiting", timeouts)
	}
	if first, edit := e.tg.firstCall("getUpdates"), e.tg.firstCall("editMessageText"); first < 0 || edit < first {
		t.Errorf("a card was edited (call %d) before the queue was read (call %d)", edit, first)
	}
}

// A decided card whose edit keeps failing is let go six hours after it was decided, not six hours after the draft was made.
func TestDraftGivesUpFromTheDecision(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	if err := e.st.SetUserNotifySetting(context.Background(), store.UserDraftsSettingKey, `{"ttl_min":1440}`); err != nil {
		t.Fatal(err)
	}
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	id := draftID(c.Buttons[0])
	e.tg.mu.Lock()
	for range 20 {
		e.tg.editPlan = append(e.tg.editPlan, planned{status: 500, desc: "boom"})
	}
	e.tg.mu.Unlock()
	e.clk.advance(7 * time.Hour) // the draft is older than the time of giving up when the owner answers
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1])
	e.hear()
	open := func(after time.Duration) bool {
		e.clk.advance(after)
		e.drafts()
		return e.draftRow(id).Outcome == ""
	}
	if !open(0) || !open(5*time.Hour) {
		t.Fatal("the card was let go before six hours had passed since the decision")
	}
	if open(61 * time.Minute) {
		t.Fatal("the card was not let go six hours after the decision")
	}
}

// A press on a card whose id never got on record (the write failed and the next pass sent another card) is answered "gone" once the
// pass that sent it could not be writing any more, and the queue behind it moves on.
func TestDraftUnrecordedCardDoesNotStallTheQueue(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_0", "quota_warn", "")
	e.settle()
	e.drafts()
	cards := e.cards()
	if len(cards) != 2 {
		t.Fatalf("cards = %+v", cards)
	}
	if err := e.st.SetUserDraftShown(context.Background(), draftID(cards[0].Buttons[0]), "{}", e.clk.now()); err != nil { // never recorded
		t.Fatal(err)
	}
	e.tg.pressDate = e.clk.now().Unix()
	e.tg.press(ownerChat, ownerChat, cards[0].ID, cards[0].Buttons[0])
	e.tg.press(ownerChat, ownerChat, cards[1].ID, cards[1].Buttons[0]) // behind it, on a card that is on record
	if err := e.svc.pollAdminLink(context.Background()); err == nil || e.approvals()["approved"] != 0 {
		t.Fatalf("a fresh press on an unrecorded card was not kept: %v %v", err, e.approvals())
	}
	e.clk.advance(userDraftHold + time.Second)
	e.hear()
	if got := e.approvals(); got["approved"] != 1 || got["pending"] != 1 {
		t.Fatalf("the press behind it was not carried out: %v", got)
	}
	if got := e.answers(); got[0] != draftGone.in(e.lang) {
		t.Errorf("answers = %q", got)
	}
	e.hear() // nothing is heard again
	if len(e.answers()) != 2 {
		t.Errorf("answers = %q", e.answers())
	}
}

// On the edge a tick that did not read the queue (another isolate holds the poll, or Telegram failed) burns nothing: a press in
// the queue may be in time. The next tick that did read it settles what is overdue.
func TestDraftsAreNotBurnedWhenTheQueueWasNotRead(t *testing.T) {
	for name, block := range map[string]func(e *draftEnv) func(){
		"another isolate holds the poll": func(e *draftEnv) func() {
			if ok, err := e.st.TakeLease(context.Background(), "telegram-poll", "other", time.Hour, e.clk.now()); err != nil || !ok {
				e.t.Fatal(ok, err)
			}
			return func() {
				if err := e.st.ReleaseLease(context.Background(), "telegram-poll", "other"); err != nil {
					e.t.Fatal(err)
				}
			}
		},
		"Telegram failed": func(e *draftEnv) func() {
			e.tg.mu.Lock()
			e.tg.pollPlan = []planned{{status: 502, desc: "bad gateway"}}
			e.tg.mu.Unlock()
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDraftEnv(t)
			e.people(1)
			e.pending("n1", "usr_0", "expired", "")
			e.settle()
			e.drafts()
			e.card()
			e.clk.advance(31 * time.Minute)
			unblock := block(e)
			if err := e.svc.UserDrafts(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := e.approvals(); got["pending"] != 1 || len(got) != 1 {
				t.Fatalf("a draft was settled with the queue unread: %v", got)
			}
			unblock()
			if err := e.svc.UserDrafts(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := e.approvals(); got["expired"] != 1 || len(got) != 1 {
				t.Fatalf("the overdue draft was not settled by the next tick: %v", got)
			}
		})
	}
}

// The owner presses a button while the pass is still sending the copies to the other owners: the pass sends no more cards with live
// buttons, it edits the ones there are, this pass's own included, and the draft is closed.
func TestDraftDecidedWhileTheCardsGo(t *testing.T) {
	for _, after := range []int{1, 2} { // after the first copy, and after the last
		t.Run(fmt.Sprint("after copy ", after), func(t *testing.T) {
			e := newDraftEnv(t)
			e.people(1)
			e.link(e.addAdmin("adm_owner2", "Second", store.RoleOwner), 5002)
			e.pending("n1", "usr_0", "expired", "")
			e.settle()
			e.tg.mu.Lock()
			e.tg.afterSend = func(n int) {
				if n == after {
					if c, err := e.st.SetUserNoticeApprovalByDraft(context.Background(), "dg_expired_"+fmt.Sprint(e.clk.now().UnixMilli()), store.UserNoticeApprovalDismissed, "", e.clk.now()); err != nil || c != 1 {
						t.Errorf("the press: %d %v", c, err)
					}
				}
			}
			e.tg.mu.Unlock()
			e.drafts()
			cards, edits := e.cards(), e.edits()
			if len(cards) != after || len(edits) != after {
				t.Fatalf("%d cards and %d edits, want %d of each", len(cards), len(edits), after)
			}
			for _, ed := range edits {
				if ed.Buttons != 0 || !strings.HasSuffix(ed.Text, draftDismissed.in(e.lang)) {
					t.Errorf("a card is left as it was: %+v", ed)
				}
			}
			if d := e.draftRow(draftID(cards[0].Buttons[0])); d.Outcome != store.UserDraftDismissed {
				t.Errorf("the draft is not closed: %+v", d)
			}
			e.drafts()
			if len(e.cards()) != after {
				t.Error("a decided draft was sent again")
			}
		})
	}
}

// A pass whose lease is nearly spent by the time it has it does not start: the budget counts from when the lease was taken, not
// from when the calls before it ended.
func TestDraftPassBudgetCountsFromTheLease(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	base, step := e.svc.now, 40*time.Second
	var calls int
	e.svc.now = func() time.Time { calls++; return base().Add(time.Duration(calls) * step) } // every look at the clock costs 40 s
	e.drafts()
	if len(e.cards()) != 0 {
		t.Fatalf("a pass with no time left sent %d cards", len(e.cards()))
	}
	e.svc.now = base
	e.drafts()
	e.card() // the lease was given back: the next pass is not held up by it
}

// The rows that come with the id of an incident after its card was made are the next draft of that incident, not rows of the draft
// of their kind: two incidents of one kind never mix.
func TestDraftLateRowsKeepTheirIncident(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.pendingIn("a1", "dr_a", "usr_0", "expired", "")
	e.pendingIn("b1", "dr_b", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	if len(e.cards()) != 2 {
		t.Fatalf("cards = %+v", e.cards())
	}
	e.pendingIn("a2", "dr_a", "usr_1", "expired", "")
	e.pendingIn("b2", "dr_b", "usr_0", "expired", "")
	e.pendingIn("a3", "dr_a", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	got := map[string]string{}
	for _, id := range []string{"a1", "a2", "a3", "b1", "b2"} {
		var d string
		if err := e.st.R.QueryRow(`SELECT draft_id FROM user_notice WHERE id = ?`, id).Scan(&d); err != nil {
			t.Fatal(err)
		}
		got[id] = d
	}
	if got["a1"] != "dr_a" || got["b1"] != "dr_b" || !strings.HasPrefix(got["a2"], "dr_a~") || !strings.HasPrefix(got["b2"], "dr_b~") ||
		got["a2"] != got["a3"] || got["a2"] == got["b2"] {
		t.Errorf("draft ids = %v: the late rows of an incident are one draft of that incident", got)
	}
	if len(e.cards()) != 4 {
		t.Errorf("%d cards, want one for each of the four drafts", len(e.cards()))
	}
}

// A read of the draft that fails does not say it is still open: the pass sends no more cards and stops, and the next pass looks again.
func TestDraftPassStopsWhenTheDraftCannotBeRead(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.link(e.addAdmin("adm_owner2", "Second", store.RoleOwner), 5002)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.tg.mu.Lock()
	e.tg.afterSend = func(n int) {
		if n == 1 {
			_ = e.st.R.Close() // the reads fail from here on, the writes do not
		}
	}
	e.tg.mu.Unlock()
	if err := e.svc.userDraftPass(context.Background()); err == nil {
		t.Fatal("a pass that could not read the draft went on")
	}
	if len(e.cards()) != 1 {
		t.Fatalf("%d cards, want only the one that was out before the read failed", len(e.cards()))
	}
	var msgs string
	var shown int64
	if err := e.st.W.QueryRow(`SELECT msgs, shown_at FROM user_draft`).Scan(&msgs, &shown); err != nil || shown != 0 || len(parseDraftMsgs(msgs)) != 1 {
		t.Errorf("the card that went out is on record and the draft is not shown yet: %q %d %v", msgs, shown, err)
	}
}

// replyTo queues a message that answers a card: by whom, in which chat, to which message, with what text and entities.
func (f *fakeTG) replyTo(from, chat, card int64, text string, entities ...string) {
	ents := []map[string]string{}
	for _, t := range entities {
		ents = append(ents, map[string]string{"type": t})
	}
	raw, _ := json.Marshal(map[string]any{"chat": map[string]any{"id": chat, "type": "private"}, "from": map[string]any{"id": from}, "text": text,
		"reply_to_message": map[string]any{"message_id": card}, "entities": ents})
	var m tgMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.updates = append(f.updates, tgUpdate{UpdateID: f.nextID, Message: &m})
}

// ownerSays is what the owner's chat last got from the bot.
func (e *draftEnv) ownerSays() string {
	e.t.Helper()
	msgs := e.tg.sentTo(ownerChat)
	if len(msgs) == 0 {
		e.t.Fatal("the owner got nothing")
	}
	return msgs[len(msgs)-1]
}

// "Edit text" only tells the owner what to do (an alert) and changes nothing.
func TestDraftEditButton(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	if len(c.Buttons) != 3 || !strings.HasPrefix(c.Buttons[2], "ud:e:") {
		t.Fatalf("buttons = %v", c.Buttons)
	}
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[2])
	e.hear()
	if got := e.answers(); len(got) != 1 || got[0] != draftEditHint.in(e.lang) {
		t.Errorf("answers = %q", got)
	}
	if got := e.approvals(); got["pending"] != 1 || len(got) != 1 || len(e.edits()) != 0 || e.draftRow(draftID(c.Buttons[2])).Text != "" {
		t.Errorf("the press changed something: %v %+v", got, e.edits())
	}
}

// The owner's reply to a card sets the text of the draft: the card shows it with its three buttons, the last reply wins, and
// "Send" then gives the people that text. What is not the owner's reply to a card is not heard, and a refused text stores nothing.
func TestDraftEditReply(t *testing.T) {
	e := newDraftEnv(t)
	e.people(2)
	e.joinChat("usr_0", 2000, "en")
	e.joinChat("usr_1", 2001, "ru")
	helper := e.addAdmin("adm_helper", "Helper", store.RoleHelper)
	e.link(helper, 6001)
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.pending("n2", "usr_1", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	id := draftID(c.Buttons[0])
	nothing := func(name string) {
		t.Helper()
		e.hear()
		if d := e.draftRow(id); d.Text != "" || len(e.edits()) != 0 {
			t.Fatalf("%s: stored %q, edits %+v", name, d.Text, e.edits())
		}
	}
	before := len(e.tg.sentTo(ownerChat))
	e.tg.replyTo(7777, 7777, c.ID, "a stranger")
	e.tg.replyTo(6001, 6001, c.ID, "a helper")
	e.tg.replyTo(9999, ownerChat, c.ID, "another person in the chat")
	e.tg.replyTo(ownerChat, ownerChat, c.ID+1, "a message that is no card")
	nothing("not the owner's reply to a card")
	if len(e.tg.sentTo(ownerChat)) != before || len(e.tg.sentTo(7777)) != 0 || len(e.tg.sentTo(6001)) != 0 {
		t.Fatal("something that is not the owner's reply was answered")
	}
	// the owner's /start in a reply to a message that is no card is still the link code's business
	e.tg.replyTo(ownerChat, ownerChat, c.ID+1, "/start")
	e.hear()
	if len(e.tg.sentTo(ownerChat)) != before+1 {
		t.Fatal("a reply that is no draft's did not reach the link code handler")
	}
	for text, want := range map[string]userText{
		"visit HTTPS://example.com":    draftNoLink,
		"see www.example.com":          draftNoLink,
		"write t.me/someone":           draftNoLink,
		"open tg://resolve?domain=abc": draftNoLink,
		"   ":                          draftLength,
		strings.Repeat("я", 1001):      draftLength,
	} {
		e.tg.replyTo(ownerChat, ownerChat, c.ID, text)
		nothing(text)
		if got := e.ownerSays(); got != want.in(e.lang) {
			t.Fatalf("%q was answered %q", text, got)
		}
	}
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "see example", "url")
	nothing("a url entity")
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "click here", "bold", "text_link")
	nothing("a text_link entity")
	if e.ownerSays() != draftNoLink.in(e.lang) {
		t.Fatal("the entity was not refused with the reason")
	}

	e.tg.replyTo(ownerChat, ownerChat, c.ID, "first text")
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "  Служба вернётся к вечеру  ")
	e.hear()
	if d := e.draftRow(id); d.Text != "Служба вернётся к вечеру" {
		t.Fatalf("the last reply did not win: %q", d.Text)
	}
	edits := e.edits()
	if len(edits) != 2 || edits[1].ID != c.ID || edits[1].Buttons != 3 || !strings.Contains(edits[1].Text, "Служба вернётся к вечеру") || strings.Contains(edits[1].Text, "first text") {
		t.Fatalf("the card was not redrawn with the text and three buttons: %+v", edits)
	}
	if e.ownerSays() != draftSaved.in(e.lang) {
		t.Fatalf("no confirmation: %q", e.ownerSays())
	}
	if got := e.approvals(); got["pending"] != 2 || len(got) != 1 {
		t.Fatalf("a reply decided something: %v", got)
	}

	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	e.pass()
	got := e.sentMsgs()
	if len(got) != 2 {
		t.Fatalf("sent %+v", got)
	}
	for _, m := range got {
		if m.Text != "Служба вернётся к вечеру" {
			t.Errorf("the people got %q, not the owner's text", m.Text)
		}
	}
}

// A card that Telegram could not edit when the reply came (a 5xx) is edited when the reply is heard again, and the owner is told
// "saved" once, when every copy is right. A copy that is gone for good (a 4xx) does not hold the reply.
func TestDraftEditRedrawIsRetried(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	id := draftID(c.Buttons[0])
	e.tg.editPlan = []planned{{status: 502, desc: "Bad Gateway"}}
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "the new text")
	if err := e.svc.pollAdminLink(context.Background()); err == nil {
		t.Fatal("a failed edit of the card was not reported, so the reply is not heard again")
	}
	if e.ownerSays() == draftSaved.in(e.lang) {
		t.Fatal("saved was said with the old card on screen")
	}
	e.hear()
	edits := e.edits()
	if len(edits) == 0 || !strings.Contains(edits[len(edits)-1].Text, "the new text") || edits[len(edits)-1].Buttons != 3 {
		t.Fatalf("the retry did not redraw the card: %+v", edits)
	}
	if got := e.ownerSays(); got != draftSaved.in(e.lang) {
		t.Fatalf("after the retry: %q", got)
	}
	if d := e.draftRow(id); d.Text != "the new text" {
		t.Fatalf("text = %q", d.Text)
	}
	e.hear() // and nothing is heard a third time
	if n := len(e.tg.sentTo(ownerChat)); n != 2 {
		t.Fatalf("the owner got %d messages (the card and one confirmation)", n)
	}

	// a card that is gone for good does not hold up the queue
	e.tg.editPlan = []planned{{status: 400, desc: "Bad Request: message to edit not found"}}
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "again")
	e.hear()
	if got := e.ownerSays(); got != draftSaved.in(e.lang) || e.draftRow(id).Text != "again" {
		t.Fatalf("a refused edit held the reply: %q", got)
	}
}

// A reply that comes after "Send" or "Don't send" or the burning changes nothing and is told the draft is gone; a "Send" before any
// reply gives the people the rendered text, which the late reply does not replace.
func TestDraftEditTooLate(t *testing.T) {
	for name, finish := range map[string]func(e *draftEnv, c sentMsg){
		"sent":                            func(e *draftEnv, c sentMsg) { e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0]); e.hear() },
		"dismissed":                       func(e *draftEnv, c sentMsg) { e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[1]); e.hear() },
		"burnt":                           func(e *draftEnv, c sentMsg) { e.clk.advance(time.Hour); e.drafts() },
		"burnt, before the clock was run": func(e *draftEnv, c sentMsg) { e.clk.advance(time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newDraftEnv(t)
			e.people(1)
			e.joinChat("usr_0", 2000, "en")
			e.reset()
			e.pending("n1", "usr_0", "expired", "")
			e.settle()
			e.drafts()
			c := e.card()
			finish(e, c)
			e.tg.replyTo(ownerChat, ownerChat, c.ID, "too late")
			e.hear()
			if got := e.ownerSays(); got != draftGone.in(e.lang) {
				t.Fatalf("answered %q", got)
			}
			if d := e.draftRow(draftID(c.Buttons[0])); d.Text != "" {
				t.Fatalf("a late text was stored: %q", d.Text)
			}
			e.pass()
			for _, m := range e.sentMsgs() {
				if strings.Contains(m.Text, "too late") {
					t.Fatalf("a late text went out: %q", m.Text)
				}
			}
			if name == "sent" && len(e.sentMsgs()) != 1 {
				t.Fatalf("Send before the reply did not send the template: %+v", e.sentMsgs())
			}
		})
	}
}

// A reply heard just after the deadline, before the pass that burns or sends the draft has run, stores nothing: the clock decides.
func TestDraftEditAtTheDeadline(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	e.joinChat("usr_0", 2000, "en")
	e.reset()
	e.pending("n1", "usr_0", "expired", "")
	e.settle()
	e.drafts()
	c := e.card()
	e.clk.advance(30*time.Minute - e.clk.now().Sub(e.draftRow(draftID(c.Buttons[0])).CreatedAt))
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "exactly then")
	e.hear()
	if d := e.draftRow(draftID(c.Buttons[0])); d.Text != "" {
		t.Fatalf("a text landed at the deadline: %q", d.Text)
	}
	if e.ownerSays() != draftGone.in(e.lang) {
		t.Fatalf("answered %q", e.ownerSays())
	}
}

// The card of an incident shows the owner's own words from the settings when there are any.
func TestDraftCardShowsIncidentOwnText(t *testing.T) {
	e := newDraftEnv(t)
	e.people(1)
	if err := e.st.SetUserNotifySetting(context.Background(), "incidents", `{"own":"Мы знаем о сбое и чиним его"}`); err != nil {
		t.Fatal(err)
	}
	e.pendingIn("incident", "dr_incident", "usr_0", userKindIncident, "")
	e.settle()
	e.drafts()
	if c := e.card(); !strings.Contains(c.Text, "Мы знаем о сбое и чиним его") {
		t.Fatalf("incident card: %+v", c)
	}
}
