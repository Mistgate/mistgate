//go:build !js

package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The table of the settings: 14 kinds in four groups, in the order of the screen, each kind the default of the code.
func TestUserNoticeKindViewsAreTheTableOfTheScreen(t *testing.T) {
	views := UserNoticeKindViews(nil)
	var groups []string
	count := map[string]int{}
	for _, v := range views {
		if len(groups) == 0 || groups[len(groups)-1] != v.Group {
			groups = append(groups, v.Group)
		}
		count[v.Group]++
		if v.Changed || !v.Value.equal(v.Default) {
			t.Errorf("%s changed with no setting: %+v", v.Kind, v)
		}
		if _, ok := DefaultUserNoticeKinds()[v.Kind]; !ok {
			t.Errorf("%s is not a kind", v.Kind)
		}
	}
	if len(views) != 14 || fmt.Sprint(groups) != "[term_traffic access_devices failures violations]" ||
		count["term_traffic"] != 5 || count["access_devices"] != 5 || count["failures"] != 3 || count["violations"] != 1 {
		t.Errorf("the table: %d kinds, groups %v, counts %v", len(views), groups, count)
	}
	if views[0].Kind != "expiry_soon" || fmt.Sprint(views[0].Value.Days) != "[3 1]" || views[2].Value.Percent != 80 || views[13].Kind != "torrent" {
		t.Errorf("the first kinds: %+v %+v", views[0], views[2])
	}
}

// A bad value is an error, never ignored; a good one lands in the stored JSON, and a patch that brings a kind back to its default
// leaves no key.
func TestPatchUserNoticeKind(t *testing.T) {
	code := func(err error) string {
		var bad UserNoticeValueError
		if errors.As(err, &bad) {
			return bad.Code
		}
		if err != nil {
			return err.Error()
		}
		return ""
	}
	for _, tc := range []struct {
		name string
		kind string
		p    UserNoticeKindPatch
		want string
	}{
		{"mode", "expired", UserNoticeKindPatch{Mode: ptrTo("sometimes")}, "mode_invalid"},
		{"channels low", "expired", UserNoticeKindPatch{Channels: ptrTo(0)}, "channels_invalid"},
		{"channels high", "expired", UserNoticeKindPatch{Channels: ptrTo(4)}, "channels_invalid"},
		{"days out of range", "expiry_soon", UserNoticeKindPatch{Days: []int{3, 366}}, "days_invalid"},
		{"days zero", "expiry_soon", UserNoticeKindPatch{Days: []int{0}}, "days_invalid"},
		{"days repeated", "expiry_soon", UserNoticeKindPatch{Days: []int{3, 3}}, "days_invalid"},
		{"days six", "expiry_soon", UserNoticeKindPatch{Days: []int{1, 2, 3, 4, 5, 6}}, "days_invalid"},
		{"percent 100", "quota_warn", UserNoticeKindPatch{Percent: ptrTo(100)}, "percent_invalid"},
		{"percent 0", "quota_warn", UserNoticeKindPatch{Percent: ptrTo(0)}, "percent_invalid"},
		{"days for another kind", "quota_warn", UserNoticeKindPatch{Days: []int{3}}, "param_not_for_kind"},
		{"percent for another kind", "expiry_soon", UserNoticeKindPatch{Percent: ptrTo(50)}, "param_not_for_kind"},
		{"device name for another kind", "expired", UserNoticeKindPatch{DeviceName: ptrTo(true)}, "param_not_for_kind"},
		{"no such kind", "broadcast", UserNoticeKindPatch{Mode: ptrTo("off")}, ErrUserNoticeKind.Error()},
	} {
		if got, err := PatchUserNoticeKind(tc.kind, "", tc.p); code(err) != tc.want || got != "" {
			t.Errorf("%s: %q, %v; want the error %s", tc.name, got, err, tc.want)
		}
	}

	// good values: kept, and read back by the resolver
	cur, err := PatchUserNoticeKind("expiry_soon", "", UserNoticeKindPatch{Mode: ptrTo("ask"), Days: []int{1, 7, 3}, Channels: ptrTo(UserNoticeApp)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ResolveUserNoticeKind("expiry_soon", map[string]string{"notice.expiry_soon": cur}, nil)
	if got.Mode != "ask" || fmt.Sprint(got.Days) != "[7 3 1]" || got.Channels != UserNoticeApp || got.Loud {
		t.Errorf("after the patch: %+v from %s", got, cur)
	}
	// a second patch changes its own fields only
	cur, err = PatchUserNoticeKind("expiry_soon", cur, UserNoticeKindPatch{Loud: ptrTo(true)})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = ResolveUserNoticeKind("expiry_soon", map[string]string{"notice.expiry_soon": cur}, nil)
	if got.Mode != "ask" || !got.Loud || fmt.Sprint(got.Days) != "[7 3 1]" {
		t.Errorf("after the second patch: %+v from %s", got, cur)
	}
	// a row that is not JSON is as good as none
	if cur, err = PatchUserNoticeKind("expired", "{not json", UserNoticeKindPatch{Mode: ptrTo("ask")}); err != nil || !strings.Contains(cur, `"ask"`) {
		t.Errorf("a patch over a bad row: %q %v", cur, err)
	}
	// back to the defaults: no key to keep
	if cur, err = PatchUserNoticeKind("expired", `{"mode":"off"}`, UserNoticeKindPatch{Mode: ptrTo("auto")}); err != nil || cur != "" {
		t.Errorf("a patch to the default leaves %q, %v", cur, err)
	}
	// the three parameters of their own kinds
	for _, tc := range []struct {
		kind string
		p    UserNoticeKindPatch
	}{{"quota_warn", UserNoticeKindPatch{Percent: ptrTo(95)}}, {"device_removed", UserNoticeKindPatch{DeviceName: ptrTo(true)}}} {
		if cur, err = PatchUserNoticeKind(tc.kind, "", tc.p); err != nil || cur == "" {
			t.Errorf("%s: %q %v", tc.kind, cur, err)
		}
	}
}

func TestUserNoticeOffList(t *testing.T) {
	off, err := NormalizeUserNoticeOff([]string{" torrent", "expired", "torrent", "link_rotated"})
	if err != nil || !slices.Equal(off, []string{"expired", "link_rotated", "torrent"}) {
		t.Errorf("normalized: %v %v", off, err)
	}
	for _, bad := range [][]string{{"broadcast"}, {"expired", "nonsense"}, {""}} {
		if _, err := NormalizeUserNoticeOff(bad); !errors.Is(err, ErrUserNoticeKind) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	if off, err := NormalizeUserNoticeOff(nil); err != nil || len(off) != 0 {
		t.Errorf("none: %v %v", off, err)
	}
	// what is stored resolves: a kind switched off for the person is off for them only
	own := map[string]string{UserNoticeOffKey: `["torrent", " expired ", "gone_kind"]`}
	if got := UserNoticeOff(own); !slices.Equal(got, []string{"expired", "torrent"}) {
		t.Errorf("off: %v", got)
	}
	if k, _ := ResolveUserNoticeKind("expired", nil, own); k.Mode != "off" {
		t.Errorf("expired for the person: %+v", k)
	}
	if k, _ := ResolveUserNoticeKind("restored", nil, own); k.Mode != "auto" {
		t.Errorf("restored for the person: %+v", k)
	}
	if got := UserNoticeOff(map[string]string{UserNoticeOffKey: "{broken"}); got != nil {
		t.Errorf("a broken row: %v", got)
	}
}

// The journal: newest first, one person's or everybody's, the not delivered ones, pages by cursor, and none of the sensitive columns.
func TestUserNoticeLog(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_a", "usr_b")
	at := func(i int) time.Time { return userNotifyNow.Add(time.Duration(i) * time.Minute) }
	for i, n := range []struct{ id, user, kind string }{
		{"n1", "usr_a", "expired"}, {"n2", "usr_b", "quota_over"}, {"n3", "usr_a", "restored"}, {"n4", "usr_a", "torrent"}, {"n5", "usr_b", "expired"},
	} {
		x := testNotice(n.id, n.user)
		x.Kind, x.CreatedAt, x.DueAt = n.kind, at(i), at(i)
		x.ParamsJSON = `{"secret_marker":"params-text"}`
		x.ApprovalText = "the owner's own words"
		x.TGMessageRefs = `{"utc_1":7}`
		enqueue(t, s, x)
	}
	// n1 sent to two chats, n2 dropped, n3 unlinked, n4 not finished, n5 expired draft
	execT(t, s, `UPDATE user_notice SET done_at = ?, result = 'sent', tg_sent = 2, app_taken_count = 1 WHERE id = 'n1'`, at(10).Unix())
	execT(t, s, `UPDATE user_notice SET done_at = ?, result = 'dropped' WHERE id = 'n2'`, at(10).Unix())
	execT(t, s, `UPDATE user_notice SET done_at = ?, result = 'unlinked' WHERE id = 'n3'`, at(10).Unix())
	execT(t, s, `UPDATE user_notice SET approval = 'pending' WHERE id = 'n4'`)
	execT(t, s, `UPDATE user_notice SET done_at = ?, result = 'expired', approval = 'expired' WHERE id = 'n5'`, at(10).Unix())

	ids := func(rows []UserNoticeLogEntry) string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	all, err := s.UserNoticeLog(ctx, "", false, 0, "", 50)
	if err != nil || ids(all) != "n5 n4 n3 n2 n1" {
		t.Fatalf("everybody: %s %v", ids(all), err)
	}
	if rows, _ := s.UserNoticeLog(ctx, "usr_a", false, 0, "", 50); ids(rows) != "n4 n3 n1" {
		t.Errorf("one person: %s", ids(rows))
	}
	if rows, _ := s.UserNoticeLog(ctx, "", true, 0, "", 50); ids(rows) != "n3 n2" {
		t.Errorf("not delivered: %s", ids(rows))
	}
	if rows, _ := s.UserNoticeLog(ctx, "usr_a", true, 0, "", 50); ids(rows) != "n3" {
		t.Errorf("one person's not delivered: %s", ids(rows))
	}
	if rows, _ := s.UserNoticeLog(ctx, "usr_nobody", false, 0, "", 50); len(rows) != 0 {
		t.Errorf("nobody: %s", ids(rows))
	}
	// pages end where the next begins
	first, _ := s.UserNoticeLog(ctx, "", false, 0, "", 2)
	last := first[len(first)-1]
	second, _ := s.UserNoticeLog(ctx, "", false, last.CreatedAt.Unix(), last.ID, 2)
	if ids(first) != "n5 n4" || ids(second) != "n3 n2" {
		t.Errorf("pages: %s | %s", ids(first), ids(second))
	}
	// the facts of a row
	byID := map[string]UserNoticeLogEntry{}
	for _, r := range all {
		byID[r.ID] = r
	}
	if r := byID["n1"]; r.Result != "sent" || r.TGSent != 2 || r.AppTaken != 1 || r.Channels != UserNoticeTelegram|UserNoticeApp || !r.DoneAt.Equal(at(10)) || !r.CreatedAt.Equal(at(0)) || r.Kind != "expired" || r.UserID != "usr_a" {
		t.Errorf("n1: %+v", r)
	}
	if r := byID["n4"]; r.Approval != "pending" || !r.DoneAt.IsZero() || r.Result != "" {
		t.Errorf("n4: %+v", r)
	}
	// the entry has no field for the text, the parameters or the message refs, and nothing of them is in any value
	typ := reflect.TypeOf(UserNoticeLogEntry{})
	for i := 0; i < typ.NumField(); i++ {
		if n := typ.Field(i).Name; strings.Contains(n, "Param") || strings.Contains(n, "Text") || strings.Contains(n, "Ref") || strings.Contains(n, "Chat") {
			t.Errorf("the journal entry has a field %s", n)
		}
	}
	if dump := fmt.Sprintf("%+v", all); strings.Contains(dump, "params-text") || strings.Contains(dump, "own words") || strings.Contains(dump, "utc_1") {
		t.Errorf("the journal leaks a column: %s", dump)
	}
}

// Two edits of different fields of one kind, made at once, both survive: a patch is a compare-and-swap on the stored value.
func TestUpdateUserNoticeKindLosesNoEdit(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t)
	patches := []UserNoticeKindPatch{{Mode: ptr("ask")}, {Loud: ptr(true)}, {Channels: ptr(UserNoticeTelegram)}, {Days: []int{7, 3}}}
	errs := make(chan error, len(patches))
	for _, p := range patches {
		go func() { _, err := s.UpdateUserNoticeKind(ctx, "expiry_soon", p); errs <- err }()
	}
	for range patches {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	global, _ := s.UserNotifySettings(ctx)
	got, _ := ResolveUserNoticeKind("expiry_soon", global, nil)
	if got.Mode != "ask" || !got.Loud || got.Channels != UserNoticeTelegram || fmt.Sprint(got.Days) != "[7 3]" {
		t.Errorf("an edit was lost: %+v from %s", got, global[UserNoticeSettingPrefix+"expiry_soon"])
	}
	// back to the defaults field by field: the key goes with the last
	for _, p := range []UserNoticeKindPatch{{Mode: ptr("auto")}, {Loud: ptr(false)}, {Channels: ptr(UserNoticeTelegram | UserNoticeApp)}, {Days: []int{3, 1}}} {
		if _, err := s.UpdateUserNoticeKind(ctx, "expiry_soon", p); err != nil {
			t.Fatal(err)
		}
	}
	if global, _ = s.UserNotifySettings(ctx); len(global) != 0 {
		t.Errorf("the key stayed: %v", global)
	}
	if _, err := s.UpdateUserNoticeKind(ctx, "expiry_soon", UserNoticeKindPatch{Mode: ptr("maybe")}); !errors.As(err, new(UserNoticeValueError)) {
		t.Errorf("a bad mode: %v", err)
	}
}

func TestApplyUserNoticeChanges(t *testing.T) { userNoticeApplyProof(t, openUserNotify(t)) }
func TestUserJournalPurge(t *testing.T)       { userJournalPurgeProof(t, openUserNotify(t)) }
func TestUserJournalEdit(t *testing.T)        { userJournalEditProof(t, openUserNotify(t)) }
func TestUserNoticeHistory(t *testing.T)      { userNoticeHistoryProof(t, openUserNotify(t)) }

func TestKeyDownParameters(t *testing.T) {
	d, ok := ResolveUserNoticeKind("incident_key_down", nil, nil)
	if !ok || d.Mode != "auto" || d.Loud || d.Channels != 3 || d.QuietMin != 15 || d.UsualHours != 12 || d.CooldownMin != 360 || !d.RequireCause || d.CauseBeforeMin != 180 || d.CauseAfterMin != 60 || d.QuietMaxHours != 24 {
		t.Fatalf("defaults: %+v", d)
	}
	cases := []struct {
		name   string
		lo, hi int
		patch  func(*int) UserNoticeKindPatch
	}{
		{"quiet_min", 5, 240, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{QuietMin: v} }},
		{"usual_hours", 1, 24, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{UsualHours: v} }},
		{"cooldown_min", 0, 1440, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{CooldownMin: v} }},
		{"cause_before_min", 0, 1440, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{CauseBeforeMin: v} }},
		{"cause_after_min", 0, 1440, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{CauseAfterMin: v} }},
		{"quiet_max_hours", 1, 168, func(v *int) UserNoticeKindPatch { return UserNoticeKindPatch{QuietMaxHours: v} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, v := range []int{tc.lo, tc.hi} {
				if _, err := PatchUserNoticeKind("incident_key_down", "", tc.patch(&v)); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range []int{tc.lo - 1, tc.hi + 1} {
				_, err := PatchUserNoticeKind("incident_key_down", "", tc.patch(&v))
				var e UserNoticeValueError
				if !errors.As(err, &e) || e.Code != tc.name+"_invalid" {
					t.Fatalf("%d: %v", v, err)
				}
			}
			v := tc.lo
			_, err := PatchUserNoticeKind("expired", "", tc.patch(&v))
			var e UserNoticeValueError
			if !errors.As(err, &e) || e.Code != "param_not_for_kind" {
				t.Fatal(err)
			}
		})
	}
	p := UserNoticeKindPatch{QuietMin: ptrTo(20), UsualHours: ptrTo(3), CooldownMin: ptrTo(0), RequireCause: ptrTo(false), CauseBeforeMin: ptrTo(0), CauseAfterMin: ptrTo(0), QuietMaxHours: ptrTo(2), DeviceName: ptrTo(true)}
	raw, err := PatchUserNoticeKind("incident_key_down", "", p)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ResolveUserNoticeKind("incident_key_down", map[string]string{"notice.incident_key_down": raw}, nil)
	if got.QuietMin != 20 || got.UsualHours != 3 || got.CooldownMin != 0 || got.RequireCause || got.CauseBeforeMin != 0 || got.CauseAfterMin != 0 || got.QuietMaxHours != 2 || !got.DeviceName {
		t.Fatalf("round trip: %+v", got)
	}
	_, err = PatchUserNoticeKind("expired", "", UserNoticeKindPatch{RequireCause: ptrTo(false)})
	var e UserNoticeValueError
	if !errors.As(err, &e) || e.Code != "param_not_for_kind" {
		t.Fatal(err)
	}
}
