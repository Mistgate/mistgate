package usernotifyrpc

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram"
	"github.com/mistgate/mistgate/internal/panel/vault"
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

func TestJournalAndPerDayMapping(t *testing.T) {
	stored := `{"days":45}`
	settings := noticeSettings(map[string]string{store.UserJournalSettingKey: stored})
	if settings.Journal.Days != 45 || settings.Journal.StoredJson != stored {
		t.Fatalf("journal: %v", settings.Journal)
	}
	c, err := settingsChange(&usernotifyv1.ApplyUserNoticeChangesRequest{Journal: &usernotifyv1.UserJournalSettingsChange{Value: &usernotifyv1.UserJournalSettings{Days: 90}, StoredJson: stored}})
	if err != nil || c.Journal.Days != 90 || c.JournalWas != stored {
		t.Fatalf("journal change: %+v %v", c, err)
	}
	p := noticePatch(&usernotifyv1.SetUserNoticeKindRequest{PerDay: 12})
	if p.PerDay == nil || *p.PerDay != 12 || noticeValues(store.UserNoticeKindSettings{PerDay: 12}).PerDay != 12 {
		t.Fatalf("per_day: %+v", p)
	}
	if _, err := settingsChange(&usernotifyv1.ApplyUserNoticeChangesRequest{Journal: &usernotifyv1.UserJournalSettingsChange{}}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("missing journal: %v", err)
	}
}

// A real service over a real store: what the screen reads and what the owner's plan writes.
func newRoundTrip(t *testing.T) (rpc, context.Context) {
	t.Helper()
	r, ctx, _ := newRoundTripStore(t)
	return r, ctx
}

func newRoundTripStore(t *testing.T) (rpc, context.Context, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	vlt, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := telegram.New(telegram.Config{Store: st, Vault: vlt, StepUp: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	return rpc{svc}, auth.WithAdmin(context.Background(), store.Admin{ID: "adm_o", DisplayName: "Owner", Role: store.RoleOwner}), st
}

func (r rpc) settings(t *testing.T, ctx context.Context) *usernotifyv1.UserNoticeSettings {
	t.Helper()
	resp, err := r.GetUserNoticeSettings(ctx, connect.NewRequest(&usernotifyv1.Empty{}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg
}

func (r rpc) kind(t *testing.T, ctx context.Context, kind string) *usernotifyv1.UserNoticeKind {
	t.Helper()
	for _, k := range r.settings(t, ctx).Kinds {
		if k.Kind == kind {
			return k
		}
	}
	t.Fatalf("no kind %s", kind)
	return nil
}

func apply(r rpc, ctx context.Context, m *usernotifyv1.ApplyUserNoticeChangesRequest) error {
	_, err := r.ApplyUserNoticeChanges(ctx, connect.NewRequest(m))
	return err
}

// The journal's retention and the daily cap are read with their default and stored text, written by the plan's apply with the text
// it saw (a stale one is refused whole), and a value out of range or on the wrong kind is InvalidArgument with the field's code.
func TestJournalAndPerDayRoundTrip(t *testing.T) {
	r, ctx := newRoundTrip(t)
	got := r.settings(t, ctx)
	if got.Journal.Days != 30 || got.Journal.StoredJson != "" {
		t.Fatalf("journal default: %v", got.Journal)
	}
	if k := r.kind(t, ctx, "torrent"); k.Value.PerDay != 1 || k.Default.PerDay != 1 || k.Changed {
		t.Fatalf("torrent default: %v", k)
	}
	if k := r.kind(t, ctx, "expired"); k.Value.PerDay != 0 {
		t.Fatalf("expired has a per_day: %v", k)
	}

	change := func(was string, days int32, perDay int32, kindWas string) *usernotifyv1.ApplyUserNoticeChangesRequest {
		return &usernotifyv1.ApplyUserNoticeChangesRequest{
			Journal: &usernotifyv1.UserJournalSettingsChange{Value: &usernotifyv1.UserJournalSettings{Days: days}, StoredJson: was},
			Kinds:   []*usernotifyv1.UserNoticeChange{{Patch: &usernotifyv1.SetUserNoticeKindRequest{Kind: "torrent", PerDay: perDay}, StoredJson: kindWas}},
		}
	}
	for name, tc := range map[string]struct {
		m    *usernotifyv1.ApplyUserNoticeChangesRequest
		want string
	}{
		"journal 6":       {change("", 6, 2, ""), "journal_days_invalid"},
		"journal 366":     {change("", 366, 2, ""), "journal_days_invalid"},
		"per_day 25":      {change("", 45, 25, ""), "per_day_invalid"},
		"per_day on kind": {&usernotifyv1.ApplyUserNoticeChangesRequest{Kinds: []*usernotifyv1.UserNoticeChange{{Patch: &usernotifyv1.SetUserNoticeKindRequest{Kind: "expired", PerDay: 2}}}}, "param_not_for_kind"},
	} {
		if err := apply(r, ctx, tc.m); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want InvalidArgument %s", name, err, tc.want)
		}
	}
	if got = r.settings(t, ctx); got.Journal.StoredJson != "" || r.kind(t, ctx, "torrent").Changed {
		t.Fatalf("a refused change wrote something: %v", got)
	}

	if err := apply(r, ctx, change("", 45, 3, "")); err != nil {
		t.Fatal(err)
	}
	got = r.settings(t, ctx)
	if got.Journal.Days != 45 || got.Journal.StoredJson != `{"days":45}` {
		t.Fatalf("journal: %v", got.Journal)
	}
	if k := r.kind(t, ctx, "torrent"); k.Value.PerDay != 3 || k.Default.PerDay != 1 || !k.Changed {
		t.Fatalf("torrent: %v", k)
	}
	// the plan saw the old text: the whole change is refused, the per_day too
	if err := apply(r, ctx, change("", 90, 5, "")); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "plan_stale") {
		t.Fatalf("stale: %v", err)
	}
	if k := r.kind(t, ctx, "torrent"); k.Value.PerDay != 3 || r.settings(t, ctx).Journal.Days != 45 {
		t.Fatal("a stale change wrote part of itself")
	}
	// the setting-by-setting RPC takes per_day too
	if _, err := r.SetUserNoticeKind(ctx, connect.NewRequest(&usernotifyv1.SetUserNoticeKindRequest{Kind: "device_limit", PerDay: 24})); err != nil {
		t.Fatal(err)
	}
	if k := r.kind(t, ctx, "device_limit"); k.Value.PerDay != 24 {
		t.Fatalf("device_limit: %v", k)
	}
	// and the retention only has to be a change to count as one
	if err := apply(r, ctx, &usernotifyv1.ApplyUserNoticeChangesRequest{Journal: &usernotifyv1.UserJournalSettingsChange{Value: &usernotifyv1.UserJournalSettings{Days: 7}, StoredJson: `{"days":45}`}}); err != nil {
		t.Fatal(err)
	}
	if got = r.settings(t, ctx); got.Journal.Days != 7 {
		t.Fatalf("journal 7: %v", got.Journal)
	}
}

// The samples: every key in one language, or in all five with the language on each text; any admin or token reads them, and an
// unknown language is refused.
func TestListUserNoticeSamples(t *testing.T) {
	r, ctx := newRoundTrip(t)
	list := func(ctx context.Context, lang string) ([]*usernotifyv1.UserNoticeSample, error) {
		resp, err := r.ListUserNoticeSamples(ctx, connect.NewRequest(&usernotifyv1.UserNoticeSamplesRequest{Lang: lang}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Samples, nil
	}
	ru, err := list(ctx, "ru")
	if err != nil || len(ru) != 17 {
		t.Fatalf("ru: %d samples, %v", len(ru), err)
	}
	for _, s := range ru {
		if s.Lang != "ru" || s.Kind == "" || strings.Contains(s.Kind, ":") || s.Text == "" {
			t.Fatalf("ru sample: %v", s)
		}
	}
	all, err := list(auth.WithAdmin(context.Background(), store.Admin{ID: "adm_v", Role: store.RoleHelper}), "")
	if err != nil || len(all) != 5*17 {
		t.Fatalf("all: %d samples, %v", len(all), err)
	}
	seen := map[string]bool{}
	for _, s := range all {
		id := s.Lang + "/" + s.Kind
		if seen[id] || s.Text == "" {
			t.Fatalf("sample %s twice or empty", id)
		}
		seen[id] = true
	}
	for _, lang := range []string{"en", "ru", "zh", "tr", "fa"} {
		if !seen[lang+"/torrent"] || !seen[lang+"/incident_fixed"] {
			t.Errorf("%s misses a key", lang)
		}
	}
	if _, err := list(ctx, "de"); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "lang_invalid") {
		t.Errorf("de: %v", err)
	}
	if _, err := list(context.Background(), "en"); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("no admin: %v", err)
	}
}

// The history of a person is what the messages carry: the text in the language asked for, the attempts, the count of what was not
// delivered; the journal (ListUserNotices, which MCP reads) has the attempts and no text; a token gets nothing of the history.
func TestListUserNoticeHistory(t *testing.T) {
	r, ctx, st := newRoundTripStore(t)
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_a', 'a', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_a', 'a', 'grp_a', 1, x'01', x'02', 1)`,
		`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, attempts, done_at, result)
			VALUES ('n1', 'usr_a', 'expired', 'd1', '{"expires":1790000000}', 0, 1, 100, 100, 5, 200, 'dropped')`,
		`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval, approval_text)
			VALUES ('n2', 'usr_a', 'expired', 'd2', '{}', 0, 1, 300, 300, 'approved', 'Продлим в понедельник')`,
	} {
		if _, err := st.W.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := r.ListUserNoticeHistory(ctx, connect.NewRequest(&usernotifyv1.ListUserNoticeHistoryRequest{UserId: "usr_a", Lang: "ru"}))
	if err != nil || len(resp.Msg.Items) != 2 || resp.Msg.NotDelivered != 1 || resp.Msg.NextCursor != "" {
		t.Fatalf("history: %v %v", resp, err)
	}
	if it := resp.Msg.Items[0]; it.Notice.Id != "n2" || it.Text != "Продлим в понедельник" || it.Notice.Approval != "approved" {
		t.Errorf("owner's words: %v", it)
	}
	if it := resp.Msg.Items[1]; it.Notice.Id != "n1" || it.Notice.Attempts != 5 || it.Notice.Result != "dropped" || !strings.Contains(it.Text, "Доступ закончился") {
		t.Errorf("rendered: %v", it)
	}
	journal, err := r.ListUserNotices(ctx, connect.NewRequest(&usernotifyv1.ListUserNoticesRequest{UserId: "usr_a"}))
	if err != nil || len(journal.Msg.Notices) != 2 || journal.Msg.Notices[1].Attempts != 5 {
		t.Fatalf("journal: %v %v", journal, err)
	}
	if dump := journal.Msg.String(); strings.Contains(dump, "Продлим") || strings.Contains(dump, "1790000000") {
		t.Errorf("the journal carries the text: %s", dump)
	}
	token := auth.WithAdmin(context.Background(), store.Admin{ID: "mcp:tok_1", Role: store.RoleOwner})
	if _, err := r.ListUserNoticeHistory(token, connect.NewRequest(&usernotifyv1.ListUserNoticeHistoryRequest{UserId: "usr_a"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("a token reads the history: %v", err)
	}
	if _, err := r.ListUserNoticeHistory(ctx, connect.NewRequest(&usernotifyv1.ListUserNoticeHistoryRequest{})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("no person: %v", err)
	}
}
