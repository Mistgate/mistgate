package usernotifyrpc

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A change with no patch is a bad request, not a panic. The service behind is never reached (it is nil here), so the whole list is
// checked first.
func TestApplyUserNoticeChangesNeedsAPatchInEveryChange(t *testing.T) {
	good := &usernotifyv1.UserNoticeChange{Patch: &usernotifyv1.SetUserNoticeKindRequest{Kind: "expired", Mode: "off"}}
	for name, kinds := range map[string][]*usernotifyv1.UserNoticeChange{
		"no patch":            {{ToDefault: true}},
		"a nil change":        {nil},
		"the second has none": {good, {StoredJson: "{}"}},
	} {
		_, err := rpc{}.ApplyUserNoticeChanges(context.Background(), connect.NewRequest(&usernotifyv1.ApplyUserNoticeChangesRequest{Kinds: kinds}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Get shows the defaults when nothing is stored (stored_json empty), then the stored values with their text, which a plan guards on.
func TestNoticeSettingsShowDefaultsThenStored(t *testing.T) {
	got := noticeSettings(map[string]string{})
	d, i := got.Drafts, got.Incidents
	if d.TtlMin != 30 || d.AutoSend || d.StoredJson != "" || i.OpenAfterMin != 10 || i.RecoverMin != 5 || i.CooldownMin != 60 || i.Template != 1 || i.Own != "" || i.Scope != "affected" || i.StoredJson != "" || len(got.Kinds) != 13 {
		t.Fatalf("defaults: %v", got)
	}
	drafts, incidents := `{"ttl_min":20,"auto_send":true}`, `{"open_after_min":3,"recover_min":0,"cooldown_min":0,"template":3,"own":"hi","scope":"all"}`
	got = noticeSettings(map[string]string{store.UserDraftsSettingKey: drafts, store.UserIncidentsSettingKey: incidents})
	d, i = got.Drafts, got.Incidents
	if d.TtlMin != 20 || !d.AutoSend || d.StoredJson != drafts || i.OpenAfterMin != 3 || i.RecoverMin != 0 || i.CooldownMin != 0 || i.Template != 3 || i.Own != "hi" || i.Scope != "all" || i.StoredJson != incidents {
		t.Fatalf("stored: %v", got)
	}
}

// A change with no value is a bad request; a full one maps minute for minute with the text the plan saw.
func TestSettingsChange(t *testing.T) {
	for name, m := range map[string]*usernotifyv1.ApplyUserNoticeChangesRequest{
		"drafts":    {Drafts: &usernotifyv1.UserDraftSettingsChange{}},
		"incidents": {Incidents: &usernotifyv1.UserIncidentSettingsChange{}},
	} {
		if _, err := settingsChange(m); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s with no value: %v", name, err)
		}
	}
	if c, err := settingsChange(&usernotifyv1.ApplyUserNoticeChangesRequest{}); err != nil || c.Drafts != nil || c.Incidents != nil {
		t.Errorf("none: %v %v", c, err)
	}
	c, err := settingsChange(&usernotifyv1.ApplyUserNoticeChangesRequest{
		Drafts:    &usernotifyv1.UserDraftSettingsChange{Value: &usernotifyv1.UserDraftSettings{TtlMin: 20, AutoSend: true}, StoredJson: "d"},
		Incidents: &usernotifyv1.UserIncidentSettingsChange{Value: &usernotifyv1.UserIncidentSettings{OpenAfterMin: 3, RecoverMin: 2, CooldownMin: 1, Template: 2, Own: "hi", Scope: "group"}, StoredJson: "i"},
	})
	if err != nil || c.DraftsWas != "d" || c.IncidentsWas != "i" || *c.Drafts != (store.UserDraftSettings{TTL: 20 * time.Minute, AutoSend: true}) ||
		*c.Incidents != (store.UserIncidentSettings{OpenAfter: 3 * time.Minute, Recover: 2 * time.Minute, Cooldown: time.Minute, Template: 2, Own: "hi", Scope: "group"}) {
		t.Errorf("mapped: %+v %v", c, err)
	}
}
