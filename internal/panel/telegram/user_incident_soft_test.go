package telegram

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The soft incident (store.UserIncidentSoftParams) is the warning to a person who is not hit but whose group or fleet is. The
// detector that makes these rows comes later; here the rows are made by hand: an open user_incident and its notice.

var softParams = userParams{"soft": float64(1)}

// incidentRow makes an open incident of a person and the notice of it; approval and text are the notice's own.
func (e *draftEnv) incidentRow(id, user, params, approval, text string) (notice string) {
	e.t.Helper()
	e.exec(`INSERT INTO user_incident (id, user_id, opened_at, nodes_json) VALUES (?, ?, ?, '[]')`, id, user, e.clk.now().Unix())
	notice = "unn_" + id
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: notice, UserID: user, Kind: userKindIncident, Dedupe: "incident_all_down:" + id,
		ParamsJSON: params, Loud: true, Channels: store.UserNoticeTelegram, CreatedAt: e.clk.now(), DueAt: e.clk.now(), Approval: approval, ApprovalText: text, IncidentID: id})
	if err != nil || !ok {
		e.t.Fatalf("enqueue %s: %v %v", notice, ok, err)
	}
	e.exec(`UPDATE user_incident SET notice_id = ? WHERE id = ?`, notice, id)
	return notice
}

func (e *draftEnv) closeIncident(id string) {
	e.t.Helper()
	e.exec(`UPDATE user_incident SET resolved_at = ?, closed_by = 'recovered' WHERE id = ?`, e.clk.now().Unix(), id)
}

// The sender says the soft text in the language of the chat, silently, and never puts the owner's words in it: neither the own text
// of the settings nor the text the owner wrote on the card (approval_text). The people hit still get them, and a sound.
func TestSoftIncidentIsSilentAndIgnoresTheOwnersWords(t *testing.T) {
	e := incidentEnv(t, map[string]string{"incidents": `{"own":"Работаем над доступом"}`})
	e.incidentUser("usr_a", map[int64]string{500: "ru", 501: "en"})
	e.incidentUser("usr_b", map[int64]string{502: "ru"})
	e.incidentUser("usr_c", map[int64]string{503: "ru"})
	e.incidentUser("usr_d", map[int64]string{504: "ru"})
	approved := store.UserNoticeApprovalApproved
	e.incidentRow("soft_a", "usr_a", store.UserIncidentSoftParams, approved, "Слова владельца")
	e.incidentRow("hit_b", "usr_b", "{}", approved, "")
	e.incidentRow("hit_c", "usr_c", "{}", approved, "Слова владельца")
	e.incidentRow("soft_d", "usr_d", store.UserIncidentSoftParams, approved, "") // no words on the card: the own text of the settings is still not for it
	e.pass()

	want := map[int64]struct {
		text   string
		silent bool
	}{
		500: {incidentText("ru", softParams), true},
		501: {incidentText("en", softParams), true},
		502: {"Работаем над доступом", false},
		503: {"Слова владельца", false},
		504: {incidentText("ru", softParams), true},
	}
	sent := e.sentMsgs()
	if len(sent) != len(want) {
		t.Fatalf("sent %+v", sent)
	}
	for _, m := range sent {
		if w := want[m.Chat]; m.Text != w.text || m.Silent != w.silent || w.text == "" {
			t.Errorf("chat %d: %+v, want %q silent %v", m.Chat, m, w.text, w.silent)
		}
	}
	if incidentText("ru", softParams) == incidentText("ru", nil) || incidentText("en", softParams) == incidentText("en", nil) {
		t.Fatal("the soft text reads as the alert")
	}
}

// The soft text is worded in the five languages and an unknown one reads as the panel's.
func TestSoftIncidentTextInEveryLanguage(t *testing.T) {
	seen := map[string]string{}
	for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
		got := incidentText(lang, softParams)
		if got == "" || strings.Contains(got, "VPN") || strings.Contains(got, "?") {
			t.Errorf("%s: %q", lang, got)
		}
		if other, dup := seen[got]; dup {
			t.Errorf("%s and %s read the same: %q", lang, other, got)
		}
		seen[got] = lang
		if got == incidentText(lang, nil) {
			t.Errorf("%s: the soft text is the alert", lang)
		}
	}
}

// The edit row ("restored") of a soft incident rewrites the soft message in the chat that got it, like the alert of a person hit.
func TestSoftIncidentEditRewritesTheSoftMessage(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	rows := e.incidentUser("usr_a", map[int64]string{500: "ru"})
	soft := e.incidentRow("soft_a", "usr_a", store.UserIncidentSoftParams, "", "")
	e.pass()
	refs := e.refs(soft)
	if sent := e.sentMsgs(); len(sent) != 1 || sent[0].Text != incidentText("ru", softParams) || !sent[0].Silent || refs[rows[500]] != sent[0].ID {
		t.Fatalf("sent %+v refs %v", sent, refs)
	}
	e.closeIncident("soft_a")
	params := map[string]any{"edit": refs, "resolved": float64(e.clk.now().Unix()), "tz": float64(0)}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	edit := e.incidentEdit("soft_a", "usr_a", string(raw))
	e.pass()
	if st := e.state(edit); st.Result != store.UserNoticeSent {
		t.Fatalf("edit: %+v", st)
	}
	e.utg.mu.Lock()
	edits := append([]editedMsg(nil), e.utg.edits...)
	e.utg.mu.Unlock()
	if len(edits) != 1 || edits[0].Chat != 500 || edits[0].ID != refs[rows[500]] || edits[0].Text != incidentText("ru", params) {
		t.Fatalf("edits %+v", edits)
	}
	if got := e.utg.count("sendMessage"); got != 1 {
		t.Fatalf("%d sendMessage calls, the edit must send none", got)
	}
}

func (e *draftEnv) incidentEdit(id, user, params string) string {
	e.t.Helper()
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: "unn_" + id + "_edit", UserID: user, Kind: userKindIncident, Dedupe: "incident_all_down:" + id + ":resolved",
		ParamsJSON: params, Loud: true, Channels: store.UserNoticeTelegram, CreatedAt: e.clk.now(), DueAt: e.clk.now(), IncidentID: id})
	if err != nil || !ok {
		e.t.Fatalf("enqueue the edit of %s: %v %v", id, ok, err)
	}
	return "unn_" + id + "_edit"
}

// Ask mode: approving a soft row after its incident closed sends nothing, like the alert of a person hit.
func TestSoftIncidentApprovedAfterItClosedIsSkipped(t *testing.T) {
	e := incidentEnv(t, nil) // incident_all_down asks by default
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	soft := e.incidentRow("soft_a", "usr_a", store.UserIncidentSoftParams, store.UserNoticeApprovalPending, "")
	e.settle()
	e.drafts()
	c := e.card()
	e.closeIncident("soft_a")
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	e.pass()
	if st := e.state(soft); st.Result != store.UserNoticeSkippedStale || st.Refs != "{}" {
		t.Fatalf("soft row after the incident closed: %+v", st)
	}
	if e.utg.count("sendMessage") != 0 {
		t.Fatal("a soft notice was sent after the incident closed")
	}
}

// cardOf makes the card of the pending rows of the incidents and says its text.
func (e *draftEnv) cardOf() string {
	e.t.Helper()
	e.settle()
	e.drafts()
	return e.card().Text
}

// The card of a draft with soft rows counts the people hit and the people warned apart, shows the text of the people hit as the
// example and the soft text under "to the others"; the owner's own text of the settings is the example, not the soft text.
func TestDraftCardOfIncidentWithSoftRows(t *testing.T) {
	for _, own := range []string{"", "Работаем над доступом"} {
		e := incidentEnv(t, map[string]string{"incidents": `{"own":"` + own + `"}`})
		for i, u := range []string{"usr_a", "usr_b", "usr_c"} {
			e.incidentUser(u, map[int64]string{int64(500 + i): "ru"})
		}
		pending := store.UserNoticeApprovalPending
		e.incidentRow("hit_a", "usr_a", "{}", pending, "")
		e.incidentRow("soft_b", "usr_b", store.UserIncidentSoftParams, pending, "")
		e.incidentRow("soft_c", "usr_c", store.UserIncidentSoftParams, pending, "")
		text := e.cardOf()

		example := incidentText(e.lang, nil)
		if own != "" {
			example = own
		}
		for _, want := range []string{draftAffected.in(e.lang) + ": 1\n" + draftInformed.in(e.lang) + ": 2", draftExample.in(e.lang) + "\n" + example,
			draftOthers.in(e.lang) + "\n" + escapeUserText(incidentText(e.lang, softParams))} {
			if !strings.Contains(text, want) {
				t.Errorf("own %q: no %q in the card %q", own, want, text)
			}
		}
		if strings.Contains(text, draftPeople.in(e.lang)) || strings.Index(text, draftExample.in(e.lang)) > strings.Index(text, draftOthers.in(e.lang)) {
			t.Errorf("own %q: the card %q", own, text)
		}
		if strings.Count(text, escapeUserText(incidentText(e.lang, softParams))) != 1 {
			t.Errorf("own %q: the soft text is not said once: %q", own, text)
		}
	}
}

// A draft of the warned only has no text of the people hit to show. A draft with no soft row is the card it was.
func TestDraftCardOfIncidentWithSoftRowsOnlyAndWithNone(t *testing.T) {
	e := incidentEnv(t, nil)
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.incidentUser("usr_b", map[int64]string{501: "ru"})
	pending := store.UserNoticeApprovalPending
	e.incidentRow("soft_a", "usr_a", store.UserIncidentSoftParams, pending, "")
	e.incidentRow("soft_b", "usr_b", store.UserIncidentSoftParams, pending, "")
	text := e.cardOf()
	if !strings.Contains(text, draftAffected.in(e.lang)+": 0\n"+draftInformed.in(e.lang)+": 2") || strings.Contains(text, draftExample.in(e.lang)) ||
		!strings.Contains(text, draftOthers.in(e.lang)+"\n"+escapeUserText(incidentText(e.lang, softParams))) {
		t.Errorf("only soft rows: %q", text)
	}

	e = incidentEnv(t, nil)
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.incidentRow("hit_a", "usr_a", "{}", pending, "")
	text = e.cardOf()
	if !strings.Contains(text, draftPeople.in(e.lang)+": 1") || !strings.Contains(text, draftExample.in(e.lang)+"\n"+incidentText(e.lang, nil)) ||
		strings.Contains(text, draftAffected.in(e.lang)) || strings.Contains(text, draftInformed.in(e.lang)) || strings.Contains(text, draftOthers.in(e.lang)) {
		t.Errorf("no soft rows: %q", text)
	}
}

// The example on the card is the template of the settings, as the people hit will read it.
func TestDraftCardShowsTheIncidentTemplate(t *testing.T) {
	for tpl := 1; tpl <= 3; tpl++ {
		e := incidentEnv(t, map[string]string{"incidents": `{"template":` + strconv.Itoa(tpl) + `}`})
		e.incidentUser("usr_a", map[int64]string{500: "ru"})
		e.incidentRow("hit_a", "usr_a", "{}", store.UserNoticeApprovalPending, "")
		if want := draftExample.in(e.lang) + "\n" + incidentTemplates[tpl-1].in(e.lang); !strings.Contains(e.cardOf(), want) {
			t.Errorf("template %d: no %q in the card", tpl, want)
		}
	}
}

// The owner's reply on the card of an incident with soft rows sets the text of the people hit only: the soft rows keep none and
// the warned still get the template.
func TestDraftEditTextSkipsSoftRows(t *testing.T) {
	e := incidentEnv(t, nil)
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.incidentUser("usr_b", map[int64]string{501: "ru"})
	pending := store.UserNoticeApprovalPending
	hit := e.incidentRow("hit_a", "usr_a", "{}", pending, "")
	soft := e.incidentRow("soft_b", "usr_b", store.UserIncidentSoftParams, pending, "")
	e.settle()
	e.drafts()
	c := e.card()
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "Службу вернём к вечеру")
	e.hear()
	if got := e.ownerSays(); got != draftSaved.in(e.lang) {
		t.Fatalf("answered %q", got)
	}
	if got := e.noticeText(hit) + "|" + e.noticeText(soft); got != "Службу вернём к вечеру|" {
		t.Fatalf("approval_text of the rows: %q", got)
	}
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	e.pass()
	for _, m := range e.sentMsgs() {
		if want := map[int64]string{500: "Службу вернём к вечеру", 501: incidentText("ru", softParams)}[m.Chat]; m.Text != want {
			t.Errorf("chat %d got %q, want %q", m.Chat, m.Text, want)
		}
	}
}

// On a card of the warned only there is no text to change: the owner is told so, and nothing is stored or redrawn.
func TestDraftEditTextOfSoftRowsOnlyIsRefused(t *testing.T) {
	e := incidentEnv(t, nil)
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	soft := e.incidentRow("soft_a", "usr_a", store.UserIncidentSoftParams, store.UserNoticeApprovalPending, "")
	e.settle()
	e.drafts()
	c := e.card()
	e.tg.replyTo(ownerChat, ownerChat, c.ID, "Службу вернём к вечеру")
	e.hear()
	if got := e.ownerSays(); got != draftSoftOnly.in(e.lang) {
		t.Fatalf("answered %q", got)
	}
	if got := e.noticeText(soft); got != "" || len(e.edits()) != 0 {
		t.Fatalf("stored %q, card edits %+v", got, e.edits())
	}
	if got := e.approvals(); got["pending"] != 1 || len(got) != 1 {
		t.Fatalf("approvals %v", got)
	}
	for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
		if draftSoftOnly.in(lang) == "" {
			t.Errorf("no text in %s", lang)
		}
	}
}

func (e *draftEnv) noticeText(id string) string {
	e.t.Helper()
	var text string
	if err := e.st.R.QueryRow(`SELECT approval_text FROM user_notice WHERE id = ?`, id).Scan(&text); err != nil {
		e.t.Fatal(err)
	}
	return text
}
