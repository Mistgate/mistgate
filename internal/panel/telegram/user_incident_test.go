package telegram

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// incidentEnv is a draftEnv with the incident kind registered and a fleet of one node that a person's whole subscription depends
// on, so that the store's own producer (not a hand-made row) makes the incident and its notices.
func incidentEnv(t *testing.T, settings map[string]string) *draftEnv {
	t.Helper()
	e := newDraftEnv(t)
	e.svc.kinds[userKindIncident] = userIncidentKinds()[userKindIncident]
	for k, v := range settings {
		if err := e.st.SetUserNotifySetting(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	now := e.clk.now()
	if err := e.st.Access().CreateProfile(context.Background(), store.AccessProfile{ID: "prf_inc", Protocol: "awg", Name: "incident", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Access().CreateGroup(context.Background(), store.AccessGroup{ID: "grp_inc", Name: "incident", ProfileIDs: []string{"prf_inc"}, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES ('nod_ia','a','a.example.com','active',1,?)`, now.Unix()-1200)
	e.exec(`INSERT INTO inbound (id,profile_id,node_id,created_at,updated_at) VALUES ('inb_ia','prf_inc','nod_ia',1,1)`)
	return e
}

func (e *draftEnv) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.st.W.Exec(q, args...); err != nil {
		e.t.Fatalf("%s: %v", q, err)
	}
}

// incidentUser makes a person with a device on the node and a chat in each language; the chats are linked before anything falls.
func (e *draftEnv) incidentUser(user string, chats map[int64]string) (rows map[int64]string) {
	e.t.Helper()
	e.exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES (?,?,'grp_inc',1,1,?,x'01',1)`, user, user, []byte(user))
	e.exec(`INSERT INTO device (id,user_id,hwid_hash,kind,first_seen_at,last_seen_at,created_at) VALUES (?,?,?,'key',1,1,1)`, "dev_"+user, user, []byte(user))
	e.exec(`INSERT INTO device_credential (id,device_id,user_id,protocol,profile_id,path,secret_enc,data_json,config_epoch,created_at) VALUES (?,?,?,'awg','prf_inc','',x'01','{}',0,1)`, "cred_"+user, "dev_"+user, user)
	rows = map[int64]string{}
	for _, chat := range slices.Sorted(maps.Keys(chats)) { // linked in this order, which is the order they are sent to
		rows[chat] = e.joinChat(user, chat, chats[chat])
	}
	e.reset()
	return rows
}

// fall opens the alert of the node and lets it age past the time an incident waits for.
func (e *draftEnv) fall() {
	e.t.Helper()
	e.exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alert_a','no_traffic',3,'nod_ia','t',?,?,1,?)`,
		e.clk.now().Unix(), e.clk.now().Unix(), e.clk.now().Unix())
	e.clk.advance(11 * time.Minute)
}

// recover ends the alert and lets the recovery time pass.
func (e *draftEnv) recover() {
	e.t.Helper()
	e.exec(`UPDATE health_alert SET resolved_at = ? WHERE id = 'alert_a'`, e.clk.now().Unix())
	e.clk.advance(6 * time.Minute)
}

func (e *draftEnv) produceIncidents() {
	e.t.Helper()
	if err := e.svc.ProduceUserIncidents(context.Background()); err != nil {
		e.t.Fatalf("incidents pass: %v", err)
	}
}

// noticeOf is the id of the only notice of a kind of text, alert or edit.
func (e *draftEnv) noticeOf(edit bool) string {
	e.t.Helper()
	var id string
	q := `SELECT id FROM user_notice WHERE dedupe LIKE 'incident_all_down:%' AND dedupe NOT LIKE '%:resolved'`
	if edit {
		q = `SELECT id FROM user_notice WHERE dedupe LIKE '%:resolved'`
	}
	if err := e.st.R.QueryRow(q).Scan(&id); err != nil {
		e.t.Fatalf("notice (edit %v): %v", edit, err)
	}
	return id
}

var incidentAuto = map[string]string{"notice.incident_all_down": `{"mode":"auto"}`}

// sentAlert makes the incident and sends its alert to two chats (ru and en); it says the row ids of the chats.
func sentAlert(t *testing.T, settings map[string]string) (e *draftEnv, ru, en string) {
	t.Helper()
	e = incidentEnv(t, settings)
	rows := e.incidentUser("usr_a", map[int64]string{500: "ru", 501: "en"})
	e.fall()
	e.produceIncidents()
	e.pass()
	return e, rows[500], rows[501]
}

// One incident is one message to each chat, in its language; when the access is back the edit row makes the sender call
// editMessageText on the same chat and message, and sends nothing new.
func TestIncidentAlertThenEdit(t *testing.T) {
	e, ru, en := sentAlert(t, incidentAuto)
	alert := e.noticeOf(false)
	refs := e.refs(alert)
	sent := e.sentMsgs()
	if st := e.state(alert); st.Result != store.UserNoticeSent || len(refs) != 2 || refs[ru] == 0 || refs[en] == 0 || len(sent) != 2 {
		t.Fatalf("alert: %+v refs %v sent %+v", st, refs, sent)
	}
	for _, m := range sent {
		want := map[int64]string{500: incidentText("ru", nil), 501: incidentText("en", nil)}[m.Chat]
		if m.Text != want || want == "" || m.ID != refs[ru] && m.ID != refs[en] {
			t.Errorf("message %+v, want %q", m, want)
		}
	}
	if e.utg.count("editMessageText") != 0 {
		t.Fatal("an edit before the incident ended")
	}

	e.recover()
	e.produceIncidents()
	var open int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_incident WHERE resolved_at = 0`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("incident still open: %d %v", open, err)
	}
	edit := e.noticeOf(true)
	at := e.clk.now().Format("15:04")
	e.pass()
	if st := e.state(edit); st.Result != store.UserNoticeSent {
		t.Fatalf("edit: %+v", st)
	}
	if got := e.utg.count("sendMessage"); got != 2 {
		t.Fatalf("%d sendMessage calls, the edit must send none", got)
	}
	e.utg.mu.Lock()
	edits := append([]editedMsg(nil), e.utg.edits...)
	e.utg.mu.Unlock()
	if len(edits) != 2 {
		t.Fatalf("edits %+v", edits)
	}
	for _, d := range edits {
		lang := map[int64]string{500: "ru", 501: "en"}[d.Chat]
		want := map[int64]int64{500: refs[ru], 501: refs[en]}[d.Chat]
		if d.ID != want || want == 0 || d.Buttons != 0 || !strings.Contains(d.Text, at) || d.Text != incidentText(lang, userParams{"edit": true, "resolved": float64(e.clk.now().Unix()), "tz": float64(0)}) {
			t.Errorf("edit %+v, want message %d at %s", d, want, at)
		}
	}
	// the edit is done once: another pass does not call Telegram again
	e.clk.advance(time.Minute)
	e.pass()
	if got := e.utg.count("editMessageText"); got != 2 {
		t.Fatalf("%d edit calls after a second pass", got)
	}
}

// A message the person deleted (Telegram answers 400) is done for that chat; the other chat is still edited and the row ends sent.
func TestIncidentEditOfDeletedMessageSparesOtherChats(t *testing.T) {
	e, ru, en := sentAlert(t, incidentAuto)
	refs := e.refs(e.noticeOf(false))
	e.recover()
	e.produceIncidents()
	edit := e.noticeOf(true)
	e.utg.mu.Lock()
	e.utg.editPlan = []planned{{status: http.StatusBadRequest, desc: "Bad Request: message to edit not found"}}
	e.utg.mu.Unlock()
	e.pass()
	e.utg.mu.Lock()
	edits := append([]editedMsg(nil), e.utg.edits...)
	e.utg.mu.Unlock()
	if st := e.state(edit); st.Result != store.UserNoticeSent || st.Attempts != 0 || len(e.refs(edit)) != 2 {
		t.Fatalf("edit row: %+v", st)
	}
	if e.utg.count("editMessageText") != 2 || len(edits) != 1 || edits[0].ID != refs[en] && edits[0].ID != refs[ru] {
		t.Fatalf("calls %d, edits %+v", e.utg.count("editMessageText"), edits)
	}
	if len(e.chats("usr_a")) != 2 {
		t.Fatal("a refused edit forgot a chat")
	}
}

// A failure that may pass (5xx) is tried again for that chat only: the chat that was edited is not edited twice.
func TestIncidentEditRetriesOnlyTheFailedChat(t *testing.T) {
	e, _, _ := sentAlert(t, incidentAuto)
	e.recover()
	e.produceIncidents()
	edit := e.noticeOf(true)
	e.utg.mu.Lock()
	e.utg.editPlan = []planned{{status: http.StatusInternalServerError, desc: "temporary"}}
	e.utg.mu.Unlock()
	e.pass()
	if st := e.state(edit); st.Result != "" || st.Attempts != 1 || len(e.refs(edit)) != 1 {
		t.Fatalf("after the failure: %+v refs %v", st, e.refs(edit))
	}
	e.clk.advance(2 * time.Minute)
	e.pass()
	if st := e.state(edit); st.Result != store.UserNoticeSent || len(e.refs(edit)) != 2 {
		t.Fatalf("after the retry: %+v", st)
	}
	e.utg.mu.Lock()
	edits := len(e.utg.edits)
	e.utg.mu.Unlock()
	if edits != 2 || e.utg.count("editMessageText") != 3 || e.utg.count("sendMessage") != 2 {
		t.Fatalf("edits %d, calls %d, sends %d", edits, e.utg.count("editMessageText"), e.utg.count("sendMessage"))
	}
}

// A refused token is not "message gone": the edit waits, it is not counted as done.
func TestIncidentEditWaitsWhenTokenRefused(t *testing.T) {
	e, _, _ := sentAlert(t, incidentAuto)
	e.recover()
	e.produceIncidents()
	edit := e.noticeOf(true)
	e.utg.mu.Lock()
	e.utg.editPlan = []planned{{status: http.StatusUnauthorized, desc: "Unauthorized"}}
	e.utg.mu.Unlock()
	e.pass()
	if st := e.state(edit); st.Result != "" || len(e.refs(edit)) != 0 || st.Attempts != 0 {
		t.Fatalf("a refused token ended the edit: %+v", st)
	}
}

// The owner's own text wins over the template; template 2 and 3 are their own texts, in every language, and an unknown one reads as 1.
func TestIncidentOwnTextAndTemplates(t *testing.T) {
	e, _, _ := sentAlert(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"template":2,"own":"Работаем над доступом"}`})
	for _, m := range e.sentMsgs() {
		if m.Text != "Работаем над доступом" {
			t.Errorf("own text lost: %+v", m)
		}
	}
	for tpl := 1; tpl <= 3; tpl++ {
		e, _, _ = sentAlert(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"template":` + strconv.Itoa(tpl) + `}`})
		sent := e.sentMsgs()
		if len(sent) != 2 {
			t.Fatalf("template %d: sent %+v", tpl, sent)
		}
		for _, m := range sent {
			want := map[int64]string{500: incidentText("ru", userParams{"incident_template": float64(tpl)}), 501: incidentText("en", userParams{"incident_template": float64(tpl)})}[m.Chat]
			if m.Text != want || want != incidentTemplates[tpl-1].in(map[int64]string{500: "ru", 501: "en"}[m.Chat]) {
				t.Errorf("template %d reads as %q, want %q", tpl, m.Text, want)
			}
		}
	}
}

// The three templates differ in every language, and a number that is not one of them reads as 1.
func TestIncidentTemplatesAreTheirOwn(t *testing.T) {
	for _, lang := range []string{"ru", "en", "zh", "tr", "fa"} {
		seen := map[string]int{}
		for tpl := 1; tpl <= 3; tpl++ {
			got := incidentText(lang, userParams{"incident_template": float64(tpl)})
			if got == "" || strings.ContainsAny(got, "?/") || strings.Contains(got, "http") {
				t.Errorf("%s template %d: %q", lang, tpl, got)
			}
			if was, dup := seen[got]; dup {
				t.Errorf("%s: template %d reads as %d", lang, tpl, was)
			}
			seen[got] = tpl
		}
		for _, bad := range []any{nil, float64(0), float64(4), "2"} {
			if got := incidentText(lang, userParams{"incident_template": bad}); got != incidentText(lang, nil) || got != incidentTemplates[0].in(lang) {
				t.Errorf("%s: %v reads as %q", lang, bad, got)
			}
		}
	}
}

// The time of the restored text is the closing time shifted by the panel's time zone, in minutes.
func TestIncidentRestoredTextHonoursTimezone(t *testing.T) {
	at := float64(time.Date(2026, 12, 4, 12, 2, 0, 0, time.UTC).Unix())
	for tz, want := range map[float64]string{0: "12:02", 150: "14:32", -90: "10:32"} {
		for _, lang := range []string{"ru", "en", "zh", "tr", "fa", "xx"} {
			if got := incidentText(lang, userParams{"edit": map[string]any{}, "resolved": at, "tz": tz}); !strings.Contains(got, want) || strings.Contains(got, "?") {
				t.Errorf("%s tz %v: %q", lang, tz, got)
			}
		}
	}
}

// Ask mode: the owner's card counts the person; approving it after the incident has closed does not send the alert.
func TestIncidentApprovedAfterItClosedIsSkipped(t *testing.T) {
	e := incidentEnv(t, nil) // incident_all_down asks by default
	e.incidentUser("usr_a", map[int64]string{500: "ru"})
	e.fall()
	e.produceIncidents()
	alert := e.noticeOf(false)
	e.settle()
	e.drafts()
	c := e.card()
	if !strings.Contains(c.Text, draftLabel(userKindIncident, e.lang)) || !strings.Contains(c.Text, draftPeople.in(e.lang)+": 1") || strings.Contains(c.Text, "?") {
		t.Fatalf("the card = %q", c.Text)
	}
	e.recover()
	e.produceIncidents()
	e.tg.press(ownerChat, ownerChat, c.ID, c.Buttons[0])
	e.hear()
	if got := e.approvals(); got["approved"] != 1 {
		t.Fatalf("approvals %v", got)
	}
	e.pass()
	if st := e.state(alert); st.Result != store.UserNoticeSkippedStale || st.Refs != "{}" {
		t.Fatalf("alert after the incident closed: %+v", st)
	}
	if e.utg.count("sendMessage") != 0 {
		t.Fatal("the alert was sent after the incident closed")
	}
	var edits int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM user_notice WHERE dedupe LIKE '%:resolved'`).Scan(&edits); err != nil || edits != 0 {
		t.Fatalf("an edit row for an alert that was never sent: %d %v", edits, err)
	}
}

// The alert reached chat A and failed in chat B (5xx), then the incident closed as recovered before the retry: the row ends sent
// (not skipped_stale), B gets nothing new, and the producer can make the edit row that rewrites the message in A.
func TestIncidentRetryAfterItClosedKeepsTheSentAlert(t *testing.T) {
	e := incidentEnv(t, incidentAuto)
	rows := e.incidentUser("usr_a", map[int64]string{500: "ru", 501: "en"})
	e.fall()
	e.produceIncidents()
	alert := e.noticeOf(false)
	e.utg.mu.Lock()
	e.utg.sendPlan = []planned{{}, {status: http.StatusInternalServerError, desc: "temporary"}} // chat 500 is first, 501 fails
	e.utg.mu.Unlock()
	e.pass()
	refs := e.refs(alert)
	if st := e.state(alert); st.Result != "" || st.Attempts != 1 || len(refs) != 1 || refs[rows[500]] == 0 {
		t.Fatalf("after the failure: %+v refs %v", st, refs)
	}
	e.recover() // also lets the retry come due
	e.produceIncidents()
	e.pass()
	if st := e.state(alert); st.Result != store.UserNoticeSent || len(e.refs(alert)) != 1 {
		t.Fatalf("the retry after the incident closed: %+v", st)
	}
	if got := e.utg.count("sendMessage"); got != 2 {
		t.Fatalf("%d sendMessage calls, want the 2 of the first pass", got)
	}
	e.produceIncidents() // the alert is sent now, so the edit row can be made
	edit := e.noticeOf(true)
	e.pass()
	e.utg.mu.Lock()
	edits := append([]editedMsg(nil), e.utg.edits...)
	e.utg.mu.Unlock()
	if st := e.state(edit); st.Result != store.UserNoticeSent || len(edits) != 1 || edits[0].Chat != 500 || edits[0].ID != refs[rows[500]] {
		t.Fatalf("edit %+v, edits %+v", e.state(edit), edits)
	}
}

func TestIncidentGroupAudienceEndToEnd(t *testing.T) {
	e := incidentEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"scope":"group"}`})
	e.incidentUser("usr_affected", map[int64]string{700: "en"})
	e.exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES ('usr_informed','informed','grp_inc',1,1,?,x'01',1)`, []byte("usr_informed"))
	e.joinChat("usr_informed", 701, "en")
	e.reset()
	e.fall()
	e.produceIncidents()
	e.pass()
	messages := e.sentMsgs()
	if len(messages) != 2 {
		t.Fatalf("messages: %+v", messages)
	}
	for _, m := range messages {
		want := incidentText("en", nil)
		if m.Chat == 701 {
			want = incidentText("en", userParams{"soft": 1.0})
		}
		if m.Text != want {
			t.Errorf("chat %d: got %q, want %q", m.Chat, m.Text, want)
		}
	}
	e.recover()
	e.produceIncidents()
	e.pass()
	if got := e.utg.count("editMessageText"); got != 2 {
		t.Fatalf("edits: %d", got)
	}
}

// A soft incident is closed by the upgrade a page at a time: a notice of one whose person has an incident of their own open is
// stale, whatever the pass of the producer got to.
func TestIncidentSoftNoticeIsStaleWhileThePersonHasAnIncident(t *testing.T) {
	e := incidentEnv(t, map[string]string{"notice.incident_all_down": `{"mode":"auto"}`, "incidents": `{"scope":"group"}`})
	e.incidentUser("usr_affected", map[int64]string{700: "en"})
	e.exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES ('usr_informed','informed','grp_inc',1,1,?,x'01',1)`, []byte("usr_informed"))
	e.joinChat("usr_informed", 701, "en")
	e.reset()
	e.fall()
	e.produceIncidents()
	e.exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('inc_own','usr_informed',?,'["nod_ia"]')`, e.clk.now().Unix())
	var soft string
	if err := e.st.R.QueryRow(`SELECT n.id FROM user_notice n JOIN user_incident i ON i.id = n.incident_id WHERE i.user_id = 'usr_informed' AND i.soft = 1`).Scan(&soft); err != nil {
		t.Fatal(err)
	}
	e.pass()
	if st := e.state(soft); st.Result != store.UserNoticeSkippedStale {
		t.Fatalf("soft notice of a person with an incident of their own: %+v", st)
	}
	if messages := e.sentMsgs(); len(messages) != 1 || messages[0].Chat != 700 {
		t.Fatalf("messages: %+v", messages)
	}
}
