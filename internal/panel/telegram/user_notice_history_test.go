package telegram

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// historyEnv is an incident environment with a person and a reader who is a signed-in admin of any role.
func historyEnv(t *testing.T, settings map[string]string) (*draftEnv, context.Context) {
	t.Helper()
	e := incidentEnv(t, settings)
	e.incidentUser("usr_a", map[int64]string{500: "ru", 501: "en"})
	e.incidentUser("usr_b", map[int64]string{502: "en"})
	return e, e.ctxAs(e.addAdmin("adm_r", "Reader", store.RoleReadonly))
}

// history reads the whole of one person's history (one page).
func (e *draftEnv) history(ctx context.Context, user, lang string) ([]UserNoticeHistoryItem, int) {
	e.t.Helper()
	items, next, notDelivered, err := e.svc.UserNoticeHistory(ctx, user, "", 200, "", lang)
	if err != nil || next != "" {
		e.t.Fatalf("history of %s: %q %v", user, next, err)
	}
	return items, notDelivered
}

func itemOf(t *testing.T, items []UserNoticeHistoryItem, id string) UserNoticeHistoryItem {
	t.Helper()
	for _, it := range items {
		if it.Notice.ID == id {
			return it
		}
	}
	t.Fatalf("no notice %s in %d items", id, len(items))
	return UserNoticeHistoryItem{}
}

// A notice reads in the language that was asked for (the panel's when none), through the registry of the kinds the sender writes with;
// the owner's own words of an approved draft win; a kind with no text, or a text the kind has nothing to say for, is "", not an error.
func TestUserNoticeHistoryText(t *testing.T) {
	e, ctx := historyEnv(t, nil)
	e.svc.kinds = defaultUserKinds() // the real registry, not the stand-ins of the sender's tests
	e.svc.kinds["blank"] = userKind{text: func(string, userParams) string { return "" }}
	e.svc.kinds["mute"] = userKind{}
	exp := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Unix()
	e.noticeFor("n_exp", "usr_a", "expired", false, fmt.Sprintf(`{"expires":%d,"want":3}`, exp), store.UserNoticeTelegram)
	e.noticeFor("n_nokind", "usr_a", "no_such_kind", false, "", store.UserNoticeTelegram)
	e.noticeFor("n_blank", "usr_a", "blank", false, "", store.UserNoticeTelegram)   // a kind with nothing to say
	e.noticeFor("n_mute", "usr_a", "mute", false, "", store.UserNoticeTelegram)     // a kind with no text at all
	e.noticeFor("n_noexp", "usr_a", "expired", false, "", store.UserNoticeTelegram) // no "expires": the text is empty
	ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: "n_own", UserID: "usr_a", Kind: "expired", Dedupe: "d-own", ParamsJSON: fmt.Sprintf(`{"expires":%d}`, exp),
		Channels: store.UserNoticeTelegram, CreatedAt: e.clk.now(), DueAt: e.clk.now(), Approval: store.UserNoticeApprovalApproved, ApprovalText: "Продлим в понедельник"})
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
		items, _ := e.history(ctx, "usr_a", lang)
		want := expiredText(lang, userParams{"expires": float64(exp)})
		if got := itemOf(t, items, "n_exp"); got.Text != want || want == "" || got.WantedChannels != 3 || got.Notice.Kind != "expired" {
			t.Errorf("%s: %+v, want %q", lang, got, want)
		}
		if got := itemOf(t, items, "n_own").Text; got != "Продлим в понедельник" {
			t.Errorf("%s: the owner's words: %q", lang, got)
		}
		for _, id := range []string{"n_nokind", "n_blank", "n_mute", "n_noexp"} {
			if got := itemOf(t, items, id); got.Text != "" || got.WantedChannels != 0 || len(got.Nodes) != 0 || got.RestoredUnix != 0 {
				t.Errorf("%s %s: %+v", lang, id, got)
			}
		}
	}
	ru, _ := e.history(ctx, "usr_a", "ru")
	en, _ := e.history(ctx, "usr_a", "en")
	if itemOf(t, ru, "n_exp").Text == itemOf(t, en, "n_exp").Text {
		t.Error("the language changed nothing")
	}
	// no language: the panel's own (the test panel speaks English)
	if def, _ := e.history(ctx, "usr_a", ""); itemOf(t, def, "n_exp").Text != itemOf(t, en, "n_exp").Text {
		t.Errorf("the default language: %q", itemOf(t, def, "n_exp").Text)
	}
	if _, _, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "", 0, "", "klingon"); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("a language the panel does not speak: %v", err)
	}
}

// An incident: the alert reads as the sender wrote it (the owner's own words of the settings, else the template), the nodes by name,
// and when access came back. A soft incident is the soft text whatever the owner's words are. A node that was deleted still renders.
func TestUserNoticeHistoryIncident(t *testing.T) {
	e, ctx := historyEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"template":2}`})
	e.fall()
	e.produceIncidents()
	alert := e.noticeOf(false)
	items, _ := e.history(ctx, "usr_a", "en")
	got := itemOf(t, items, alert)
	if want := incidentTemplates[1].in("en"); got.Text != want || !slices.Equal(got.Nodes, []string{"a"}) || got.RestoredUnix != 0 {
		t.Fatalf("open incident: %+v, want text %q", got, want)
	}
	// the settings are read when the history is, as the sender reads them when it sends: the owner's own words
	if err := e.st.SetUserNotifySetting(context.Background(), "incidents", `{"template":2,"own":"Работаем над доступом"}`); err != nil {
		t.Fatal(err)
	}
	items, _ = e.history(ctx, "usr_a", "en")
	if got := itemOf(t, items, alert); got.Text != "Работаем над доступом" {
		t.Errorf("own words: %q", got.Text)
	}
	if err := e.st.SetUserNotifySetting(context.Background(), "incidents", `{"template":2}`); err != nil {
		t.Fatal(err)
	}
	e.pass() // the alert is sent (only then is there a message to edit)

	e.recover()
	e.produceIncidents()
	var resolved int64
	if err := e.st.R.QueryRow(`SELECT resolved_at FROM user_incident`).Scan(&resolved); err != nil || resolved == 0 {
		t.Fatalf("resolved: %d %v", resolved, err)
	}
	edit := e.noticeOf(true)
	items, _ = e.history(ctx, "usr_a", "en")
	for _, id := range []string{alert, edit} {
		if it := itemOf(t, items, id); it.RestoredUnix != resolved || !slices.Equal(it.Nodes, []string{"a"}) {
			t.Errorf("%s: %+v, want restored %d", id, it, resolved)
		}
	}
	at := time.Unix(resolved, 0).UTC().Format("15:04")
	if got := itemOf(t, items, edit).Text; !strings.Contains(got, at) || got != incidentText("en", userParams{"edit": true, "resolved": float64(resolved), "tz": float64(0)}) {
		t.Errorf("the edit reads %q, want the time %s", got, at)
	}
	// an incident that was not fixed by recovery has no restored time
	e.exec(`UPDATE user_incident SET closed_by = 'silent'`)
	items, _ = e.history(ctx, "usr_a", "en")
	if it := itemOf(t, items, alert); it.RestoredUnix != 0 {
		t.Errorf("restored although it was not: %+v", it)
	}
	// a deleted node still renders, by its id; the ones that exist by name
	e.exec(`UPDATE user_incident SET nodes_json = '["nod_ia","nod_gone"]'`)
	items, _ = e.history(ctx, "usr_a", "en")
	if it := itemOf(t, items, alert); !slices.Equal(it.Nodes, []string{"a", "nod_gone"}) {
		t.Errorf("nodes: %v", it.Nodes)
	}
}

func TestUserNoticeHistorySoftIncident(t *testing.T) {
	e, ctx := historyEnv(t, map[string]string{"incidents": `{"own":"Работаем над доступом"}`})
	soft := e.incidentRow("inc_soft", "usr_b", `{"soft":1}`, store.UserNoticeApprovalApproved, "the owner's words on the card")
	items, _ := e.history(ctx, "usr_b", "ru")
	if got := itemOf(t, items, soft); got.Text != incidentSoft.ru || strings.Contains(got.Text, "Работаем") || strings.Contains(got.Text, "owner") {
		t.Errorf("the soft incident reads %q", got.Text)
	}
	// the person hit has the owner's words of the card, then of the settings
	hit := e.incidentRow("inc_hit", "usr_a", `{}`, store.UserNoticeApprovalApproved, "the owner's words on the card")
	e.clk.advance(time.Second)
	items, _ = e.history(ctx, "usr_a", "ru")
	if got := itemOf(t, items, hit).Text; got != "the owner's words on the card" {
		t.Errorf("the card's words: %q", got)
	}
}

// Pages come in order and end where the next begins: a row that arrives after the first page does not shift the second, rows of one
// second are told apart by id, the limit is bounded, and a bad cursor or filter is refused.
func TestUserNoticeHistoryPages(t *testing.T) {
	e, ctx := historyEnv(t, nil)
	for i := range 5 { // all of one second: the id decides
		e.noticeFor(fmt.Sprintf("n_%d", i), "usr_a", "expired", false, "", store.UserNoticeTelegram)
	}
	e.noticeFor("n_b", "usr_b", "expired", false, "", store.UserNoticeTelegram)
	ids := func(items []UserNoticeHistoryItem) string {
		var out []string
		for _, it := range items {
			out = append(out, it.Notice.ID)
		}
		return strings.Join(out, " ")
	}
	p1, next, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "", 2, "", "en")
	if err != nil || ids(p1) != "n_4 n_3" || next == "" {
		t.Fatalf("page 1: %s %q %v", ids(p1), next, err)
	}
	e.clk.advance(time.Minute)
	e.noticeFor("n_new", "usr_a", "expired", false, "", store.UserNoticeTelegram) // newer than the first page
	p2, next, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "", 2, next, "en")
	if err != nil || ids(p2) != "n_2 n_1" || next == "" {
		t.Fatalf("page 2: %s %q %v", ids(p2), next, err)
	}
	p3, next, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "", 2, next, "en")
	if err != nil || ids(p3) != "n_0" || next != "" {
		t.Fatalf("page 3: %s %q %v", ids(p3), next, err)
	}
	if first, _, _, _ := e.svc.UserNoticeHistory(ctx, "usr_a", "", 1000, "", "en"); len(first) != 6 || ids(first) != "n_new n_4 n_3 n_2 n_1 n_0" {
		t.Errorf("everything: %s", ids(first))
	}
	if first, _, _, _ := e.svc.UserNoticeHistory(ctx, "usr_a", "", 0, "", "en"); len(first) != 6 {
		t.Errorf("the default limit: %d", len(first))
	}
	big := e.noticeBig(noticeLogMax + 5)
	if rows, next, _, err := e.svc.UserNoticeHistory(ctx, big, "", 100000, "", "en"); err != nil || len(rows) != noticeLogMax || next == "" {
		t.Errorf("a huge limit: %d rows, next %q, %v", len(rows), next, err)
	}
	for name, call := range map[string]func() error{
		"filter": func() error { _, _, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "all", 0, "", "en"); return err },
		"cursor": func() error {
			_, _, _, err := e.svc.UserNoticeHistory(ctx, "usr_a", "", 0, "garbage", "en")
			return err
		},
		"no user":  func() error { _, _, _, err := e.svc.UserNoticeHistory(ctx, "", "", 0, "", "en"); return err },
		"a person": func() error { _, _, _, err := e.svc.UserNoticeHistory(ctx, "usr_nobody", "", 0, "", "en"); return err },
	} {
		want := connect.CodeInvalidArgument
		if name == "a person" {
			want = connect.CodeNotFound
		}
		if connectCode(call()) != want {
			t.Errorf("a bad %s: %v", name, call())
		}
	}
}

// noticeBig makes a person with n notices of one second and returns the id.
func (e *draftEnv) noticeBig(n int) string {
	e.t.Helper()
	e.addUser("usr_big")
	for i := range n {
		e.noticeFor(fmt.Sprintf("big_%03d", i), "usr_big", "expired", false, "", store.UserNoticeTelegram)
	}
	return "usr_big"
}

// not_delivered is the person's own count (given up or no chat), whatever the page or the filter; the filter lists just those.
func TestUserNoticeHistoryNotDelivered(t *testing.T) {
	e, ctx := historyEnv(t, nil)
	for i, r := range []struct{ user, result string }{{"usr_a", "dropped"}, {"usr_a", "unlinked"}, {"usr_a", "sent"}, {"usr_a", ""}, {"usr_a", "dropped"}, {"usr_b", "dropped"}, {"usr_b", "sent"}} {
		id := fmt.Sprintf("n_%d", i)
		e.noticeFor(id, r.user, "expired", false, "", store.UserNoticeTelegram)
		if r.result != "" {
			e.exec(`UPDATE user_notice SET done_at = ?, result = ? WHERE id = ?`, e.clk.now().Unix(), r.result, id)
		}
	}
	for user, want := range map[string]int{"usr_a": 3, "usr_b": 1} {
		all, count := e.history(ctx, user, "en")
		if count != want {
			t.Errorf("%s: %d not delivered, want %d (of %d)", user, count, want, len(all))
		}
		only, next, count, err := e.svc.UserNoticeHistory(ctx, user, "not_delivered", 1, "", "en") // a page of one: the count is still the person's
		if err != nil || count != want || len(only) != 1 || (want > 1) != (next != "") {
			t.Errorf("%s filtered: %d items, next %q, count %d, %v", user, len(only), next, count, err)
		}
	}
	e.addUser("usr_none")
	if items, count := e.history(ctx, "usr_none", "en"); count != 0 || len(items) != 0 {
		t.Errorf("a person with nothing: %d", count)
	}
}

// Every signed-in admin reads it; no API token and no MCP agent does, whatever the role of the token, and nobody unknown.
func TestUserNoticeHistoryIsForSessionsOnly(t *testing.T) {
	e, _ := historyEnv(t, nil)
	e.noticeFor("n_1", "usr_a", "expired", false, `{"expires":1790000000}`, store.UserNoticeTelegram)
	for name, a := range map[string]store.Admin{
		"owner":    e.owner,
		"helper":   e.addAdmin("adm_h", "Helper", store.RoleHelper),
		"readonly": e.addAdmin("adm_x", "Reader", store.RoleReadonly),
	} {
		if items, _, _, err := e.svc.UserNoticeHistory(e.ctxAs(a), "usr_a", "", 0, "", "en"); err != nil || len(items) != 1 || items[0].Text == "" {
			t.Errorf("%s: %v %+v", name, err, items)
		}
	}
	for name, a := range map[string]store.Admin{
		"mcp token":    {ID: "mcp:tok_1", Role: store.RoleOwner},
		"api token":    {ID: "token:tok_1", Role: store.RoleOwner},
		"mcp helper":   {ID: "mcp:tok_2", Role: store.RoleHelper},
		"api readonly": {ID: "token:tok_3", Role: store.RoleReadonly},
	} {
		items, _, count, err := e.svc.UserNoticeHistory(e.ctxAs(a), "usr_a", "", 0, "", "en")
		if connectCode(err) != connect.CodePermissionDenied || len(items) != 0 || count != 0 {
			t.Errorf("%s: %v %+v", name, err, items)
		}
	}
	if _, _, _, err := e.svc.UserNoticeHistory(context.Background(), "usr_a", "", 0, "", "en"); connectCode(err) == 0 {
		t.Error("nobody signed in reads it")
	}
	// the token reads the journal without the text, as before
	rows, _, err := e.svc.UserNotices(e.ctxAs(store.Admin{ID: "mcp:tok_1", Role: store.RoleHelper}), "usr_a", "", 0, "")
	if err != nil || len(rows) != 1 {
		t.Errorf("the journal for a token: %v %+v", err, rows)
	}
}

// A sent alert reads as it was sent: the template and the owner's own words the sender used are kept with the result, and a change of
// the settings afterwards does not rewrite what the person got. An alert that was not sent yet reads by the settings of the day.
func TestUserNoticeHistoryKeepsTheWordsThatWereSent(t *testing.T) {
	for name, c := range map[string]struct{ settings, was string }{
		"template": {`{"template":2}`, incidentTemplates[1].in("en")},
		"own":      {`{"template":2,"own":"Работаем над доступом"}`, "Работаем над доступом"},
	} {
		e, ctx := historyEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": c.settings})
		e.fall()
		e.produceIncidents()
		alert := e.noticeOf(false)
		e.pass()
		if st := e.state(alert); st.Result != store.UserNoticeSent {
			t.Fatalf("%s: %+v", name, st)
		}
		for i, now := range []string{`{"template":3}`, `{"template":3,"own":"Новый текст"}`, `{"template":1}`} {
			if err := e.st.SetUserNotifySetting(context.Background(), "incidents", now); err != nil {
				t.Fatal(err)
			}
			for _, lang := range []string{"en", "ru"} {
				items, _ := e.history(ctx, "usr_a", lang)
				want := c.was
				if name == "template" {
					want = incidentTemplates[1].in(lang)
				}
				if got := itemOf(t, items, alert).Text; got != want {
					t.Errorf("%s, settings %d, %s: %q, want %q", name, i, lang, got, want)
				}
			}
		}
	}
	// the other person's alert that was not sent follows the settings
	e, ctx := historyEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"template":2}`})
	e.fall()
	e.produceIncidents()
	alert := e.noticeOf(false)
	if err := e.st.SetUserNotifySetting(context.Background(), "incidents", `{"template":3}`); err != nil {
		t.Fatal(err)
	}
	if items, _ := e.history(ctx, "usr_a", "en"); itemOf(t, items, alert).Text != incidentTemplates[2].in("en") {
		t.Errorf("an unsent alert: %q", itemOf(t, items, alert).Text)
	}
}
