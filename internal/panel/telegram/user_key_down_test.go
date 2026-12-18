package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// A person with the app channel only has no message to edit: the recovery row (app bit only, "edit" empty) is never sent to a chat,
// is not an event of its own, and ends without a retry, while the alert's event shows when access came back.
func TestKeyDownRecoveryAppOnly(t *testing.T) {
	e, ctx := historyEnv(t, nil)
	e.svc.kinds = defaultUserKinds()
	now := e.clk.now()
	e.exec(`UPDATE device SET last_seen_at=123 WHERE id='dev_usr_a'`)
	e.exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('key_alert_cause','node_down',3,'nod_ia','t',123,123,123,123)`)
	params := `{"device":"dev_usr_a","since":123,"nodes":["nod_ia"],"alt":true,"name":""}`
	resolved := now.Unix() + 30
	for id, n := range map[string]store.UserNotice{
		"key_alert": {Dedupe: "incident_key_down:dev_usr_a:123", ParamsJSON: params},
		"key_edit":  {Dedupe: "incident_key_down:dev_usr_a:123:resolved", ParamsJSON: fmt.Sprintf(`{"edit":{},"resolved":%d,"tz":0}`, resolved)},
	} {
		n.ID, n.UserID, n.Kind, n.Channels, n.CreatedAt, n.DueAt = id, "usr_a", userKindKeyDown, store.UserNoticeApp, now, now
		if ok, err := e.st.EnqueueUserNotice(context.Background(), n); err != nil || !ok {
			t.Fatalf("enqueue %s: %v %v", id, ok, err)
		}
	}
	e.pass()
	if err := e.svc.RenderUserAppNotices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.sentMsgs()) != 0 {
		t.Fatalf("sent to chats: %+v", e.sentMsgs())
	}
	e.utg.mu.Lock()
	edits := len(e.utg.edits)
	e.utg.mu.Unlock()
	if edits != 0 {
		t.Fatalf("edits: %d", edits)
	}
	var result string
	var done int64
	var text *string
	if err := e.st.R.QueryRowContext(ctx, `SELECT result,done_at,app_text FROM user_notice WHERE id='key_edit'`).Scan(&result, &done, &text); err != nil || done == 0 || result != store.UserNoticeDropped || text == nil || *text != "" {
		t.Fatalf("recovery row: %q %d %v %v", result, done, text, err)
	}
	events, err := e.st.TakeUserAppEvents(context.Background(), "usr_a", "dev_usr_a", now)
	if err != nil || len(events) != 1 || events[0].ID != "key_alert" || events[0].ResolvedAt != resolved {
		t.Fatalf("events: %+v %v", events, err)
	}
}

func TestKeyDownDeliveryAppAndHistory(t *testing.T) {
	e, ctx := historyEnv(t, nil)
	e.svc.kinds = defaultUserKinds()
	now := e.clk.now()
	if _, err := e.st.W.ExecContext(ctx, `UPDATE device SET last_seen_at=123 WHERE id='dev_usr_a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('key_alert_cause','node_down',3,'nod_ia','t',123,123,123,123)`); err != nil {
		t.Fatal(err)
	}
	params := `{"device":"dev_usr_a","since":123,"nodes":["nod_ia","nod_gone"],"alt":true,"name":""}`
	add := func(id, dedupe, data string, channels int) {
		t.Helper()
		ok, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: id, UserID: "usr_a", Kind: userKindKeyDown, Dedupe: dedupe, ParamsJSON: data, Channels: channels, CreatedAt: now, DueAt: now})
		if err != nil || !ok {
			t.Fatalf("enqueue %s: %v %v", id, ok, err)
		}
	}
	add("key_alert", "incident_key_down:dev_usr_a:123", params, 3)
	e.noticeFor("other", "usr_a", "broadcast", false, `{"text":"hello"}`, 1)
	e.pass()
	refs := e.refs("key_alert")
	if len(refs) != 2 || len(e.sentMsgs()) != 4 {
		t.Fatalf("separate messages: refs %v sent %+v", refs, e.sentMsgs())
	}
	if err := e.svc.RenderUserAppNotices(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, err := e.st.TakeUserAppEvents(context.Background(), "usr_a", "dev_usr_a", now)
	if err != nil || len(events) != 1 || events[0].Kind != userKindKeyDown || events[0].ResolvedAt != 0 || events[0].Text != incidentKeyDownText("ru", parseUserParams(params)) {
		t.Fatalf("open event: %+v %v", events, err)
	}
	before, _ := e.history(ctx, "usr_a", "en")
	if got := itemOf(t, before, "key_alert"); !slices.Equal(got.Nodes, []string{"a", "nod_gone"}) || got.RestoredUnix != 0 {
		t.Fatalf("open history: %+v", got)
	}
	editRefs, _ := json.Marshal(refs)
	resolved := now.Unix() + 30
	edit := fmt.Sprintf(`{"edit":%s,"resolved":%d,"tz":0}`, editRefs, resolved)
	add("key_edit", "incident_key_down:dev_usr_a:123:resolved", edit, 3)
	e.pass()
	if err := e.svc.RenderUserAppNotices(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.utg.mu.Lock()
	edits := append([]editedMsg(nil), e.utg.edits...)
	e.utg.mu.Unlock()
	if len(edits) != 2 || len(e.sentMsgs()) != 4 {
		t.Fatalf("edits %+v sent %+v", edits, e.sentMsgs())
	}
	for _, m := range edits {
		lang := map[int64]string{500: "ru", 501: "en"}[m.Chat]
		if m.Text != incidentKeyDownText(lang, parseUserParams(edit)) || m.ID != refs[e.chats("usr_a")[map[int64]int{500: 0, 501: 1}[m.Chat]].ID] {
			t.Errorf("edit %+v refs %v", m, refs)
		}
	}
	events, err = e.st.TakeUserAppEvents(context.Background(), "usr_a", "dev_usr_a", now)
	if err != nil || len(events) != 1 || events[0].ResolvedAt != resolved {
		t.Fatalf("resolved event: %+v %v", events, err)
	}
	items, _ := e.history(ctx, "usr_a", "en")
	for _, id := range []string{"key_alert", "key_edit"} {
		got := itemOf(t, items, id)
		if got.RestoredUnix != resolved || !slices.Equal(got.Nodes, []string{"a", "nod_gone"}) {
			t.Errorf("%s: %+v", id, got)
		}
	}
}
