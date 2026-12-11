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

func ptr[T any](v T) *T { return &v }

func kindOf(t *testing.T, views []store.UserNoticeKindView, kind string) store.UserNoticeKindView {
	t.Helper()
	for _, v := range views {
		if v.Kind == kind {
			return v
		}
	}
	t.Fatalf("no kind %s", kind)
	return store.UserNoticeKindView{}
}

// The owner's changes of a kind: partial, checked against the ranges (a bad value is InvalidArgument, nothing is stored), flagged as
// changed, audited, and returned to the defaults by a reset.
func TestUserNoticeKindSettings(t *testing.T) {
	e := newUserEnv(t)
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	ctx := e.ctxAs(owner)

	views, err := e.svc.UserNoticeSettings(ctx)
	if err != nil || len(views) != 14 {
		t.Fatalf("the table: %d kinds, %v", len(views), err)
	}
	for _, v := range views {
		if v.Changed {
			t.Errorf("%s changed on a fresh panel", v.Kind)
		}
	}

	v, err := e.svc.SetUserNoticeKind(ctx, "expiry_soon", store.UserNoticeKindPatch{Mode: ptr("ask"), Days: []int{1, 7, 3}})
	if err != nil || !v.Changed || v.Value.Mode != "ask" || fmt.Sprint(v.Value.Days) != "[7 3 1]" || v.Default.Mode != "auto" || fmt.Sprint(v.Default.Days) != "[3 1]" {
		t.Fatalf("set expiry_soon: %+v %v", v, err)
	}
	// the second change keeps the first
	v, err = e.svc.SetUserNoticeKind(ctx, "expiry_soon", store.UserNoticeKindPatch{Loud: ptr(true)})
	if err != nil || v.Value.Mode != "ask" || !v.Value.Loud || fmt.Sprint(v.Value.Days) != "[7 3 1]" {
		t.Fatalf("second change: %+v %v", v, err)
	}
	views, _ = e.svc.UserNoticeSettings(ctx)
	if !kindOf(t, views, "expiry_soon").Changed || kindOf(t, views, "expired").Changed {
		t.Error("the changed flag is not on exactly the kind that changed")
	}
	// what is stored is what the notice producers read
	global, _ := e.st.UserNotifySettings(ctx)
	if got, _ := store.ResolveUserNoticeKind("expiry_soon", global, nil); got.Mode != "ask" || !got.Loud {
		t.Errorf("the producers' view: %+v", got)
	}

	for name, tc := range map[string]struct {
		kind string
		p    store.UserNoticeKindPatch
		want string
	}{
		"mode":        {"expired", store.UserNoticeKindPatch{Mode: ptr("maybe")}, "mode_invalid"},
		"channels":    {"expired", store.UserNoticeKindPatch{Channels: ptr(9)}, "channels_invalid"},
		"days":        {"expiry_soon", store.UserNoticeKindPatch{Days: []int{400}}, "days_invalid"},
		"percent":     {"quota_warn", store.UserNoticeKindPatch{Percent: ptr(100)}, "percent_invalid"},
		"wrong kind":  {"expired", store.UserNoticeKindPatch{Percent: ptr(50)}, "param_not_for_kind"},
		"unknown":     {"broadcast", store.UserNoticeKindPatch{Mode: ptr("off")}, "kind_unknown"},
		"empty patch": {"expired", store.UserNoticeKindPatch{}, "nothing_to_change"},
	} {
		_, err := e.svc.SetUserNoticeKind(ctx, tc.kind, tc.p)
		if connectCode(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want InvalidArgument %s", name, err, tc.want)
		}
	}
	if global, _ = e.st.UserNotifySettings(ctx); len(global) != 1 {
		t.Errorf("a refused change stored something: %v", global)
	}

	// back to the defaults: the key goes, the flag goes, and a second reset changes nothing
	for range 2 {
		if v, err = e.svc.ResetUserNoticeKind(ctx, "expiry_soon"); err != nil || v.Changed || v.Value.Mode != "auto" || fmt.Sprint(v.Value.Days) != "[3 1]" {
			t.Fatalf("reset: %+v %v", v, err)
		}
	}
	if global, _ = e.st.UserNotifySettings(ctx); len(global) != 0 {
		t.Errorf("settings after the reset: %v", global)
	}
	if _, err := e.svc.ResetUserNoticeKind(ctx, "nonsense"); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("reset of an unknown kind: %v", err)
	}
	// a change that brings a kind to its default is not "changed"
	if v, err = e.svc.SetUserNoticeKind(ctx, "expired", store.UserNoticeKindPatch{Mode: ptr("auto")}); err != nil || v.Changed {
		t.Errorf("a change to the default: %+v %v", v, err)
	}

	audit := strings.Join(e.auditActions(), "\n")
	for _, want := range []string{"user_notice_kind_set", "user_notice_kind_reset"} {
		if !strings.Contains(audit, want) {
			t.Errorf("no audit row %s in\n%s", want, audit)
		}
	}
}

// The reads are for every admin and a token; the changes are the owner's alone, whatever a helper or a token with the role of a helper
// asks (the approved plan of the MCP tool is what lets a token through, and that is tested against the real middleware in cmd/mistgate).
func TestUserNoticeRoles(t *testing.T) {
	e := newUserEnv(t)
	e.addUser("usr_a")
	roles := map[string]store.Admin{
		"owner":    e.addAdmin("adm_o", "Owner", store.RoleOwner),
		"helper":   e.addAdmin("adm_h", "Helper", store.RoleHelper),
		"readonly": e.addAdmin("adm_r", "Reader", store.RoleReadonly),
		"token":    {ID: "mcp:tok_1", Role: store.RoleHelper},
	}
	for name, a := range roles {
		ctx := e.ctxAs(a)
		if _, err := e.svc.UserNoticeSettings(ctx); err != nil {
			t.Errorf("%s reads the settings: %v", name, err)
		}
		if _, _, err := e.svc.UserNoticeOff(ctx, "usr_a"); err != nil {
			t.Errorf("%s reads the overrides: %v", name, err)
		}
		if _, _, err := e.svc.UserNotices(ctx, "", "", 0, ""); err != nil {
			t.Errorf("%s reads the journal: %v", name, err)
		}
		_, set := e.svc.SetUserNoticeKind(ctx, "expired", store.UserNoticeKindPatch{Mode: ptr("off")})
		_, reset := e.svc.ResetUserNoticeKind(ctx, "expired")
		_, off := e.svc.SetUserNoticeOff(ctx, "usr_a", []string{"torrent"})
		for what, err := range map[string]error{"set": set, "reset": reset, "off": off} {
			if want := connect.CodePermissionDenied; name != "owner" && connectCode(err) != want {
				t.Errorf("%s %s: %v, want PermissionDenied", name, what, err)
			} else if name == "owner" && err != nil {
				t.Errorf("owner %s: %v", what, err)
			}
		}
	}
	// nobody signed in
	if _, err := e.svc.UserNoticeSettings(context.Background()); connectCode(err) != connect.CodeUnauthenticated {
		t.Errorf("no caller: %v", err)
	}
}

// The kinds switched off for one person: replace, order, validate, clear, and the notices of the producers see them.
func TestUserNoticeOverrides(t *testing.T) {
	e := newUserEnv(t)
	e.addUser("usr_a")
	e.addUser("usr_b")
	ctx := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))

	off, err := e.svc.SetUserNoticeOff(ctx, "usr_a", []string{"torrent", "expired", "torrent", "link_rotated"})
	if err != nil || !slices.Equal(off, []string{"expired", "link_rotated", "torrent"}) {
		t.Fatalf("set: %v %v", off, err)
	}
	if got, _, err := e.svc.UserNoticeOff(ctx, "usr_a"); err != nil || !slices.Equal(got, off) {
		t.Errorf("read back: %v %v", got, err)
	}
	if got, _, _ := e.svc.UserNoticeOff(ctx, "usr_b"); len(got) != 0 {
		t.Errorf("the other person: %v", got)
	}
	own, _ := e.st.UserNotifyOverrides(ctx, "usr_a")
	if k, _ := store.ResolveUserNoticeKind("expired", nil, own); k.Mode != "off" {
		t.Errorf("the producers' view of the person: %+v", k)
	}
	// a replacement, not a merge
	if off, err = e.svc.SetUserNoticeOff(ctx, "usr_a", []string{"restored"}); err != nil || !slices.Equal(off, []string{"restored"}) {
		t.Errorf("replace: %v %v", off, err)
	}
	if _, err := e.svc.SetUserNoticeOff(ctx, "usr_a", []string{"restored", "nonsense"}); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("an unknown kind: %v", err)
	}
	if got, _, _ := e.svc.UserNoticeOff(ctx, "usr_a"); !slices.Equal(got, []string{"restored"}) {
		t.Errorf("after a refused change: %v", got)
	}
	if _, err := e.svc.SetUserNoticeOff(ctx, "usr_nobody", []string{"torrent"}); connectCode(err) != connect.CodeNotFound {
		t.Errorf("a person who does not exist: %v", err)
	}
	if _, _, err := e.svc.UserNoticeOff(ctx, "usr_nobody"); connectCode(err) != connect.CodeNotFound {
		t.Errorf("read of a person who does not exist: %v", err)
	}
	if _, _, err := e.svc.UserNoticeOff(ctx, ""); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("read with no person: %v", err)
	}
	// an empty list removes the setting; the chat limit of the same person is not touched
	if err := e.svc.SetUserChatLimit(ctx, "usr_a", 2); err != nil {
		t.Fatal(err)
	}
	if off, err = e.svc.SetUserNoticeOff(ctx, "usr_a", nil); err != nil || len(off) != 0 {
		t.Errorf("clear: %v %v", off, err)
	}
	own, _ = e.st.UserNotifyOverrides(ctx, "usr_a")
	if _, there := own[store.UserNoticeOffKey]; there || len(own) != 1 {
		t.Errorf("overrides after the clear: %v", own)
	}
	if !strings.Contains(strings.Join(e.auditActions(), "\n"), "user_notice_off_set") {
		t.Error("no audit row of the change")
	}
}

// The journal: a page at a time, one person's, the not delivered; the answer holds no chat id and no text.
func TestUserNoticeJournal(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.addUser("usr_a")
	e.addUser("usr_b")
	e.join("usr_a", 777001, "en")
	ctx := e.ctxAs(e.addAdmin("adm_r", "Reader", store.RoleReadonly))
	base := e.clk.now()
	for i := range 5 {
		user := "usr_a"
		if i%2 == 1 {
			user = "usr_b"
		}
		_, err := e.st.EnqueueUserNotice(context.Background(), store.UserNotice{ID: fmt.Sprintf("unl_%d", i), UserID: user, Kind: "expired", Dedupe: fmt.Sprintf("d%d", i),
			ParamsJSON: `{"device":"Masha iPhone"}`, Channels: store.UserNoticeTelegram, CreatedAt: base.Add(time.Duration(i) * time.Minute), DueAt: base})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.W.Exec(`UPDATE user_notice SET done_at = ?, result = 'dropped' WHERE id IN ('unl_1', 'unl_3')`, base.Unix()+100); err != nil {
		t.Fatal(err)
	}
	ids := func(rows []store.UserNoticeLogEntry) string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	page1, next, err := e.svc.UserNotices(ctx, "", "", 2, "")
	if err != nil || ids(page1) != "unl_4 unl_3" || next == "" {
		t.Fatalf("page 1: %s %q %v", ids(page1), next, err)
	}
	page2, next2, err := e.svc.UserNotices(ctx, "", "", 2, next)
	if err != nil || ids(page2) != "unl_2 unl_1" || next2 == "" {
		t.Fatalf("page 2: %s %q %v", ids(page2), next2, err)
	}
	page3, next3, err := e.svc.UserNotices(ctx, "", "", 2, next2)
	if err != nil || ids(page3) != "unl_0" || next3 != "" {
		t.Fatalf("page 3: %s %q %v", ids(page3), next3, err)
	}
	if rows, _, err := e.svc.UserNotices(ctx, "usr_b", "not_delivered", 0, ""); err != nil || ids(rows) != "unl_3 unl_1" {
		t.Errorf("one person's not delivered: %s %v", ids(rows), err)
	}
	if rows, _, _ := e.svc.UserNotices(ctx, "usr_a", "", 0, ""); ids(rows) != "unl_4 unl_2 unl_0" {
		t.Errorf("one person: %s", ids(rows))
	}
	if rows, _, _ := e.svc.UserNotices(ctx, "", "", 100000, ""); len(rows) != 5 {
		t.Errorf("a huge limit: %d rows", len(rows))
	}
	for name, call := range map[string]func() error{
		"filter":  func() error { _, _, err := e.svc.UserNotices(ctx, "", "everything", 0, ""); return err },
		"cursor":  func() error { _, _, err := e.svc.UserNotices(ctx, "", "", 0, "garbage"); return err },
		"cursor2": func() error { _, _, err := e.svc.UserNotices(ctx, "", "", 0, "-5:unl_1"); return err },
	} {
		if connectCode(call()) != connect.CodeInvalidArgument {
			t.Errorf("a bad %s is not InvalidArgument", name)
		}
	}
	if _, _, err := e.svc.UserNotices(ctx, "usr_nobody", "", 0, ""); connectCode(err) != connect.CodeNotFound {
		t.Errorf("a person who does not exist: %v", err)
	}
	if dump := fmt.Sprintf("%+v %+v", page1, page2); strings.Contains(dump, "777001") || strings.Contains(dump, "Masha") {
		t.Errorf("the journal leaks a chat or a name: %s", dump)
	}
}

// The changes of a plan come together: the owner's, refused when a stored value is no longer the one the plan saw (FailedPrecondition,
// nothing written), and audited once.
func TestApplyUserNoticeChanges(t *testing.T) {
	e := newUserEnv(t)
	e.addUser("usr_a")
	owner := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))
	helper := e.ctxAs(e.addAdmin("adm_h", "Helper", store.RoleHelper))
	kinds := []store.UserNoticeChange{{Kind: "expiry_soon", Patch: store.UserNoticeKindPatch{Mode: ptr("ask")}}, {Kind: "quota_warn", Patch: store.UserNoticeKindPatch{Percent: ptr(90)}}}
	person := &store.UserNoticeOffChange{UserID: "usr_a", Off: []string{"torrent"}}

	if err := e.svc.ApplyUserNoticeChanges(helper, kinds, person); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("a helper: %v", err)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, nil, nil); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("nothing: %v", err)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, kinds, &store.UserNoticeOffChange{UserID: "usr_nobody"}); connectCode(err) != connect.CodeNotFound {
		t.Errorf("no such person: %v", err)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, []store.UserNoticeChange{{Kind: "expiry_soon", Was: `{"loud":true}`, Patch: store.UserNoticeKindPatch{Mode: ptr("ask")}}}, nil); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "plan_stale") {
		t.Errorf("a stale plan: %v", err)
	}
	if global, _ := e.st.UserNotifySettings(owner); len(global) != 0 {
		t.Fatalf("a refused apply wrote: %v", global)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, []store.UserNoticeChange{{Kind: "expired", Patch: store.UserNoticeKindPatch{Mode: ptr("maybe")}}}, nil); connectCode(err) != connect.CodeInvalidArgument {
		t.Errorf("a bad value: %v", err)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, kinds, person); err != nil {
		t.Fatal(err)
	}
	views, _ := e.svc.UserNoticeSettings(owner)
	if k := kindOf(t, views, "expiry_soon"); k.Value.Mode != "ask" || k.Stored != `{"mode":"ask"}` {
		t.Errorf("expiry_soon: %+v", k)
	}
	if off, stored, _ := e.svc.UserNoticeOff(owner, "usr_a"); fmt.Sprint(off) != "[torrent]" || stored != `["torrent"]` {
		t.Errorf("the person: %v %s", off, stored)
	}
	if n := strings.Count(strings.Join(e.auditActions(), "\n"), "user_notice_changes_apply"); n != 1 {
		t.Errorf("%d audit rows", n)
	}
}

// The drafts' and incidents' settings: read as effective values with the stored text, written whole by the owner's plan, a bad value
// is InvalidArgument naming the field, a stale one FailedPrecondition, and a helper may neither read nor write them.
func TestUserNoticeDraftsAndIncidentsSettings(t *testing.T) {
	e := newUserEnv(t)
	owner := e.ctxAs(e.addAdmin("adm_o", "Owner", store.RoleOwner))
	helper := e.ctxAs(e.addAdmin("adm_h", "Helper", store.RoleHelper))

	drafts := &store.UserDraftSettings{TTL: 20 * time.Minute, AutoSend: true}
	incidents := &store.UserIncidentSettings{OpenAfter: 2 * time.Minute, Recover: time.Minute, Cooldown: time.Hour, Template: 2, Own: "hello", Scope: "all"}
	if err := e.svc.ApplyUserNoticeChanges(helper, nil, nil, store.UserNoticeSettingsChange{Drafts: drafts}); connectCode(err) != connect.CodePermissionDenied {
		t.Errorf("a helper writes: %v", err)
	}
	for name, bad := range map[string]store.UserNoticeSettingsChange{
		"ttl_min_invalid":  {Drafts: &store.UserDraftSettings{TTL: 1441 * time.Minute}},
		"scope_invalid":    {Incidents: &store.UserIncidentSettings{OpenAfter: time.Minute, Template: 1, Scope: "nobody"}},
		"own_invalid":      {Incidents: &store.UserIncidentSettings{OpenAfter: time.Minute, Template: 1, Scope: "all", Own: "t.me/x"}},
		"template_invalid": {Incidents: &store.UserIncidentSettings{OpenAfter: time.Minute, Template: 4, Scope: "all"}},
	} {
		if err := e.svc.ApplyUserNoticeChanges(owner, nil, nil, bad); connectCode(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, nil, nil, store.UserNoticeSettingsChange{Drafts: drafts, DraftsWas: `{"ttl_min":5}`}); connectCode(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "plan_stale") {
		t.Errorf("a stale plan: %v", err)
	}
	if global, _ := e.svc.UserNoticeGlobalSettings(owner); len(global) != 0 {
		t.Fatalf("a refused apply wrote: %v", global)
	}
	if err := e.svc.ApplyUserNoticeChanges(owner, nil, nil, store.UserNoticeSettingsChange{Drafts: drafts, Incidents: incidents}); err != nil {
		t.Fatal(err)
	}
	global, err := e.svc.UserNoticeGlobalSettings(owner)
	if err != nil || store.ResolveUserDraftSettings(global) != *drafts || store.ResolveUserIncidentSettings(global) != *incidents {
		t.Fatalf("stored: %v %v", global, err)
	}
	if n := strings.Count(strings.Join(e.auditActions(), "\n"), "user_notice_changes_apply"); n != 1 {
		t.Errorf("%d audit rows", n)
	}
}
