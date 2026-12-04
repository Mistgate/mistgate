package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func noticePtr[T any](v T) *T { return &v }

// userNoticeApplyProof runs on SQLite and on D1:
// the changes of a plan are written together, and only while every setting is what the plan saw.
func userNoticeApplyProof(t *testing.T, s *Store) {
	ctx := context.Background()
	for _, q := range []string{`INSERT INTO user_group (id, name, created_at) VALUES ('grp_na', 'na', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_a', 'a', 'grp_na', 1, x'01', x'02', 1)`} {
		if _, err := s.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetUserNotifySetting(ctx, UserNoticeSettingPrefix+"quota_warn", `{"loud":true}`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserNotifyOverride(ctx, "usr_a", UserNoticeOffKey, `["torrent"]`); err != nil {
		t.Fatal(err)
	}
	kinds := []UserNoticeChange{
		{Kind: "expiry_soon", Patch: UserNoticeKindPatch{Mode: noticePtr("ask")}},
		{Kind: "quota_warn", Patch: UserNoticeKindPatch{Percent: noticePtr(90)}, Was: `{"loud":true}`},
	}
	person := &UserNoticeOffChange{UserID: "usr_a", Off: []string{"restored", "expired"}, Was: `["torrent"]`}
	read := func() string {
		global, _ := s.UserNotifySettings(ctx)
		own, _ := s.UserNotifyOverrides(ctx, "usr_a")
		return fmt.Sprint(global, own)
	}
	before := read()

	// each stored value that moved makes the whole plan stale and nothing is written
	for name, move := range map[string]func(){
		"a kind that had none": func() { _ = s.SetUserNotifySetting(ctx, UserNoticeSettingPrefix+"expiry_soon", `{"loud":true}`) },
		"a kind that had one":  func() { _ = s.SetUserNotifySetting(ctx, UserNoticeSettingPrefix+"quota_warn", `{"loud":false}`) },
		"the person's list":    func() { _ = s.DeleteUserNotifyOverride(ctx, "usr_a", UserNoticeOffKey) },
	} {
		move()
		if err := s.ApplyUserNoticeChanges(ctx, kinds, person); !errors.Is(err, ErrUserNoticeStale) {
			t.Fatalf("%s moved: %v", name, err)
		}
		// whatever the move left, the three writes of the plan are not there
		global, _ := s.UserNotifySettings(ctx)
		own, _ := s.UserNotifyOverrides(ctx, "usr_a")
		if strings.Contains(global[UserNoticeSettingPrefix+"quota_warn"], "90") || strings.Contains(global[UserNoticeSettingPrefix+"expiry_soon"], "ask") || strings.Contains(own[UserNoticeOffKey], "restored") {
			t.Fatalf("%s moved and the plan wrote: %v %v", name, global, own)
		}
		// put it back
		_ = s.DeleteUserNotifySetting(ctx, UserNoticeSettingPrefix+"expiry_soon")
		_ = s.SetUserNotifySetting(ctx, UserNoticeSettingPrefix+"quota_warn", `{"loud":true}`)
		_ = s.SetUserNotifyOverride(ctx, "usr_a", UserNoticeOffKey, `["torrent"]`)
	}
	if read() != before {
		t.Fatalf("a stale plan left a mark: %s, was %s", read(), before)
	}

	drafts := UserDraftSettings{TTL: 20 * time.Minute, AutoSend: true}
	incidents := UserIncidentSettings{OpenAfter: 2 * time.Minute, Recover: time.Minute, Cooldown: time.Hour, Template: 2, Own: "hello", Scope: "group"}
	settings := UserNoticeSettingsChange{Drafts: &drafts, Incidents: &incidents}
	journal := UserJournalSettings{Days: 60}
	journalChange := UserNoticeSettingsChange{Journal: &journal}
	if err := s.ApplyUserNoticeChanges(ctx, nil, nil, journalChange); err != nil {
		t.Fatal(err)
	}
	globalJournal, err := s.UserNotifySettings(ctx)
	if err != nil || ResolveUserJournalSettings(globalJournal) != journal || globalJournal[UserJournalSettingKey] != `{"days":60}` {
		t.Fatalf("journal: %v %v", globalJournal, err)
	}
	if err := s.ApplyUserNoticeChanges(ctx, kinds, nil, journalChange); !errors.Is(err, ErrUserNoticeStale) {
		t.Fatalf("journal guard: %v", err)
	}
	for _, days := range []int{6, 366} {
		bad := UserNoticeSettingsChange{Journal: &UserJournalSettings{Days: days}, JournalWas: globalJournal[UserJournalSettingKey]}
		if err := s.ApplyUserNoticeChanges(ctx, nil, nil, bad); !errors.As(err, new(UserNoticeValueError)) {
			t.Fatalf("journal days %d: %v", days, err)
		}
	}
	if err := s.DeleteUserNotifySetting(ctx, UserJournalSettingKey); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUserNotifySetting(ctx, UserIncidentsSettingKey, `{}`); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyUserNoticeChanges(ctx, kinds, person, settings); !errors.Is(err, ErrUserNoticeStale) {
		t.Fatalf("incident guard: %v", err)
	}
	global, _ := s.UserNotifySettings(ctx)
	if global[UserDraftsSettingKey] != "" || strings.Contains(global[UserNoticeSettingPrefix+"quota_warn"], "90") {
		t.Fatal("stale settings wrote part of plan")
	}
	if err := s.DeleteUserNotifySetting(ctx, UserIncidentsSettingKey); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyUserNoticeChanges(ctx, nil, nil, settings); err != nil {
		t.Fatal(err)
	}
	global, _ = s.UserNotifySettings(ctx)
	if ResolveUserDraftSettings(global) != drafts || ResolveUserIncidentSettings(global) != incidents {
		t.Fatalf("settings: %v", global)
	}
	if err := s.ApplyUserNoticeChanges(ctx, nil, nil, settings); !errors.Is(err, ErrUserNoticeStale) {
		t.Fatalf("draft guard: %v", err)
	}
	// a value that makes no sense is refused before anything is written, with the rest of the plan
	for _, bad := range []UserNoticeSettingsChange{
		{Drafts: &UserDraftSettings{TTL: 1441 * time.Minute}},
		{Incidents: &UserIncidentSettings{OpenAfter: time.Minute, Template: 1, Scope: "nobody"}},
	} {
		if err := s.ApplyUserNoticeChanges(ctx, kinds, nil, bad); !errors.As(err, new(UserNoticeValueError)) {
			t.Fatalf("a bad setting: %v", err)
		}
	}
	if global, _ = s.UserNotifySettings(ctx); strings.Contains(global[UserNoticeSettingPrefix+"quota_warn"], "90") {
		t.Fatal("a refused setting left part of the plan")
	}
	if err := s.DeleteUserNotifySetting(ctx, UserDraftsSettingKey); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserNotifySetting(ctx, UserIncidentsSettingKey); err != nil {
		t.Fatal(err)
	}

	// a person who is gone (deleted after the service looked, before the batch) stops the plan: nothing else of it is written
	for _, off := range [][]string{{"torrent"}, nil} {
		if err := s.ApplyUserNoticeChanges(ctx, kinds, &UserNoticeOffChange{UserID: "usr_gone", Off: off}); !errors.Is(err, ErrUserNoticeStale) {
			t.Fatalf("a person who is gone, off %v: %v", off, err)
		}
		if read() != before {
			t.Fatalf("a person who is gone, and the plan wrote: %s", read())
		}
	}

	// a value that makes no sense stops the plan before anything runs
	bad := append([]UserNoticeChange{{Kind: "expiry_soon", Patch: UserNoticeKindPatch{Mode: noticePtr("ask")}}}, UserNoticeChange{Kind: "expired", Patch: UserNoticeKindPatch{Percent: noticePtr(5)}})
	if err := s.ApplyUserNoticeChanges(ctx, bad, nil); !errors.As(err, new(UserNoticeValueError)) {
		t.Errorf("a bad value: %v", err)
	}
	if err := s.ApplyUserNoticeChanges(ctx, []UserNoticeChange{{Kind: "nonsense", Reset: true}}, nil); !errors.Is(err, ErrUserNoticeKind) {
		t.Errorf("an unknown kind: %v", err)
	}
	if err := s.ApplyUserNoticeChanges(ctx, []UserNoticeChange{{Kind: "expired", Reset: true}, {Kind: "expired", Reset: true}}, nil); err == nil {
		t.Error("a kind twice")
	}
	if read() != before {
		t.Fatalf("a refused plan left a mark: %s", read())
	}

	if err := s.ApplyUserNoticeChanges(ctx, kinds, person); err != nil {
		t.Fatal(err)
	}
	global, _ = s.UserNotifySettings(ctx)
	own, _ := s.UserNotifyOverrides(ctx, "usr_a")
	if global[UserNoticeSettingPrefix+"expiry_soon"] != `{"mode":"ask"}` || global[UserNoticeSettingPrefix+"quota_warn"] != `{"loud":true,"percent":90}` || own[UserNoticeOffKey] != `["expired","restored"]` {
		t.Errorf("applied: %v %v", global, own)
	}
	// the same plan again is stale (it saw the old values); a reset and an empty list take the keys away
	if err := s.ApplyUserNoticeChanges(ctx, kinds, person); !errors.Is(err, ErrUserNoticeStale) {
		t.Errorf("a second apply: %v", err)
	}
	err = s.ApplyUserNoticeChanges(ctx, []UserNoticeChange{{Kind: "expiry_soon", Reset: true, Was: `{"mode":"ask"}`}}, &UserNoticeOffChange{UserID: "usr_a", Was: `["expired","restored"]`})
	if global, _ = s.UserNotifySettings(ctx); err != nil || global[UserNoticeSettingPrefix+"expiry_soon"] != "" {
		t.Errorf("reset: %v %v", err, global)
	}
	if own, _ = s.UserNotifyOverrides(ctx, "usr_a"); own[UserNoticeOffKey] != "" {
		t.Errorf("the list stayed: %v", own)
	}
}
