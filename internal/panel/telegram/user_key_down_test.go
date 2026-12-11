package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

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
