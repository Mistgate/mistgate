//go:build !js

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// pendingNotice enqueues a draft row of a kind for a person, made at created, with an optional draft id and params.
func pendingNotice(t *testing.T, s *Store, id, user, kind, draft, params string, created time.Time) {
	t.Helper()
	n := testNotice(id, user)
	n.Kind, n.DraftID, n.Approval, n.CreatedAt, n.ParamsJSON = kind, draft, UserNoticeApprovalPending, created, params
	if params == "" {
		n.ParamsJSON = "{}"
	}
	enqueue(t, s, n)
}

// The rows with no draft that wait together become one draft per kind, once they have settled; the rows of an incident keep their
// own draft id and get their card when the last of them is settled; a second pass changes nothing.
func TestGroupUserDrafts(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v", "usr_w")
	now := userNotifyNow
	pendingNotice(t, s, "e1", "usr_u", "expiry_soon", "", `{"days":3}`, now.Add(-time.Minute))
	pendingNotice(t, s, "e2", "usr_v", "expiry_soon", "", `{"days":1}`, now.Add(-time.Minute))
	pendingNotice(t, s, "q1", "usr_u", "quota_warn", "", "", now.Add(-time.Minute))
	pendingNotice(t, s, "fresh", "usr_w", "expiry_soon", "", "", now.Add(-time.Second)) // still being written
	pendingNotice(t, s, "i1", "usr_u", "incident_all_down", "dr_inc", "", now.Add(-time.Minute))
	pendingNotice(t, s, "i2", "usr_v", "incident_all_down", "dr_inc", "", now.Add(-time.Second)) // the incident is not settled yet
	pendingNotice(t, s, "ok", "usr_w", "link_rotated", "dr_done", "", now.Add(-time.Minute))
	execT(t, s, `UPDATE user_notice SET approval = 'approved' WHERE id = 'ok'`) // decided: no card

	settled := now.Add(-10 * time.Second)
	if err := s.GroupUserDrafts(ctx, now, settled); err != nil {
		t.Fatal(err)
	}
	drafts, err := s.OpenUserDrafts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 2 {
		t.Fatalf("%d drafts, want one per settled kind: %+v", len(drafts), drafts)
	}
	byKind := map[string]UserDraft{}
	for _, d := range drafts {
		byKind[d.Kind] = d
	}
	e, q := byKind["expiry_soon"], byKind["quota_warn"]
	if e.Pending != 2 || q.Pending != 1 || e.ID == q.ID || !e.ShownAt.IsZero() || !e.CreatedAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("expiry_soon = %+v, quota_warn = %+v", e, q)
	}
	if e.Sample != `{"days":3}` {
		t.Errorf("the sample is the first row's params: %q", e.Sample)
	}
	for id, want := range map[string]string{"e1": e.ID, "e2": e.ID, "q1": q.ID, "fresh": "", "i1": "dr_inc", "i2": "dr_inc"} {
		if got := noticeRow(t, s, id).DraftID; got != want {
			t.Errorf("%s joined %q, want %q", id, got, want)
		}
	}
	if len(e.ID) > 40 {
		t.Errorf("the draft id %q cannot be in a 64-byte callback_data with its prefix", e.ID)
	}

	// again: nothing new; later, the fresh row and the incident are settled
	if err := s.GroupUserDrafts(ctx, now, settled); err != nil {
		t.Fatal(err)
	}
	if drafts, _ := s.OpenUserDrafts(ctx); len(drafts) != 2 {
		t.Fatalf("a repeat made %d drafts", len(drafts))
	}
	later := now.Add(time.Minute)
	if err := s.GroupUserDrafts(ctx, later, later.Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	drafts, _ = s.OpenUserDrafts(ctx)
	if len(drafts) != 4 {
		t.Fatalf("%d drafts, want 4: %+v", len(drafts), drafts)
	}
	inc, err := s.UserDraft(ctx, "dr_inc")
	if err != nil || inc.Kind != "incident_all_down" || inc.Pending != 2 {
		t.Fatalf("the incident draft = %+v %v", inc, err)
	}
	if _, err := s.UserDraft(ctx, "dr_done"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a decided draft got a card: %v", err)
	}
	if _, err := s.UserDraft(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown draft: %v", err)
	}
	// rows of one draft that wait together are counted as people
	pendingNotice(t, s, "e3", "usr_u", "expiry_soon", e.ID, "", now)
	if d, _ := s.UserDraft(ctx, e.ID); d.Pending != 2 {
		t.Errorf("a person with two rows counts once: %+v", d)
	}
}

// The state of a card follows its rows, the card closes once, and the poll check and the work check see it.
func TestUserDraftLifecycle(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	now := userNotifyNow
	if p, o, err := s.UserDraftWork(ctx); err != nil || p || o {
		t.Fatalf("work with nothing: %v %v %v", p, o, err)
	}
	pendingNotice(t, s, "a1", "usr_u", "expired", "", "", now)
	pendingNotice(t, s, "a2", "usr_v", "expired", "", "", now)
	if p, o, err := s.UserDraftWork(ctx); err != nil || !p || o {
		t.Fatalf("a draft waits: %v %v %v", p, o, err)
	}
	if admin, _, err := s.PendingTelegramLinkCodes(ctx, now); err != nil || admin {
		t.Fatalf("no card is open, the owner's bot is not polled: %v %v", admin, err)
	}
	if err := s.GroupUserDrafts(ctx, now.Add(time.Minute), now); err != nil {
		t.Fatal(err)
	}
	d := func() UserDraft {
		drafts, err := s.OpenUserDrafts(ctx)
		if err != nil || len(drafts) != 1 {
			t.Fatalf("open drafts = %+v %v", drafts, err)
		}
		return drafts[0]
	}()
	if err := s.SetUserDraftShown(ctx, d.ID, `{"adm_a":7}`, now); err != nil {
		t.Fatal(err)
	}
	if admin, _, err := s.PendingTelegramLinkCodes(ctx, now); err != nil || !admin {
		t.Fatalf("a card is open, the owner's bot is polled: %v %v", admin, err)
	}
	if got, _ := s.UserDraft(ctx, d.ID); got.Msgs != `{"adm_a":7}` || !got.ShownAt.Equal(now) || got.Pending != 2 {
		t.Fatalf("after show: %+v", got)
	}
	if n, err := s.SetUserNoticeApprovalByDraft(ctx, d.ID, UserNoticeApprovalApproved, "", now); err != nil || n != 2 {
		t.Fatalf("approve: %d %v", n, err)
	}
	if got, _ := s.UserDraft(ctx, d.ID); got.Pending != 0 || got.Approved != 2 || got.Outcome != "" {
		t.Fatalf("after the decision the card is still open and counts the rows: %+v", got)
	}
	if ok, err := s.CloseUserDraft(ctx, d.ID, UserDraftSent, 2, now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("close: %v %v", ok, err)
	}
	if ok, _ := s.CloseUserDraft(ctx, d.ID, UserDraftExpired, 9, now); ok {
		t.Fatal("a card closed twice")
	}
	got, _ := s.UserDraft(ctx, d.ID)
	if got.Outcome != UserDraftSent || got.People != 2 {
		t.Fatalf("closed = %+v", got)
	}
	if p, o, err := s.UserDraftWork(ctx); err != nil || p || o {
		t.Fatalf("work after: %v %v %v", p, o, err)
	}
	if admin, _, _ := s.PendingTelegramLinkCodes(ctx, now); admin {
		t.Fatal("a closed card keeps the owner's bot polled")
	}
	if err := s.SetUserDraftShown(ctx, d.ID, `{}`, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.UserDraft(ctx, d.ID); again.Msgs != `{"adm_a":7}` {
		t.Fatal("a closed card was changed")
	}
	// a person who goes away takes their rows with them: the card then counts none and can close
	pendingNotice(t, s, "b1", "usr_u", "expired", "", "", now.Add(time.Hour))
	if err := s.GroupUserDrafts(ctx, now.Add(2*time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	execT(t, s, `DELETE FROM user WHERE id = 'usr_u'`)
	drafts, _ := s.OpenUserDrafts(ctx)
	if len(drafts) != 1 || drafts[0].Pending != 0 || drafts[0].Sample != "{}" {
		t.Fatalf("a card with no rows = %+v", drafts)
	}
	// retention
	if n, err := s.PurgeUserDrafts(ctx, now); err != nil || n != 0 {
		t.Fatalf("purge before: %d %v", n, err)
	}
	if n, err := s.PurgeUserDrafts(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}
	if countT(t, s, `SELECT count(*) FROM user_draft`) != 1 {
		t.Fatal("the purge took an open card")
	}
}

// The draft that waited past its time goes out whole when the setting says so; one that did not wait that long does not.
func TestApproveOverdueUserNotices(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u", "usr_v")
	now := userNotifyNow
	pendingNotice(t, s, "old-1", "usr_u", "expired", "dr_old", "", now.Add(-time.Hour))
	pendingNotice(t, s, "old-2", "usr_v", "expired", "dr_old", "", now.Add(-10*time.Minute))
	pendingNotice(t, s, "fresh", "usr_u", "expired", "dr_fresh", "", now.Add(-10*time.Minute))
	pendingNotice(t, s, "solo-old", "usr_v", "quota_warn", "", "", now.Add(-time.Hour))
	if n, err := s.ApproveOverdueUserNotices(ctx, now, 30*time.Minute); err != nil || n != 3 {
		t.Fatalf("approve: %d %v", n, err)
	}
	for id, want := range map[string]string{"old-1": UserNoticeApprovalApproved, "old-2": UserNoticeApprovalApproved, "solo-old": UserNoticeApprovalApproved, "fresh": UserNoticeApprovalPending} {
		if got := noticeRow(t, s, id); got.Approval != want || !got.DoneAt.IsZero() || got.ApprovalText != "" {
			t.Errorf("%s: %+v", id, got)
		}
	}
	if n, err := s.ApproveOverdueUserNotices(ctx, now, 30*time.Minute); err != nil || n != 0 {
		t.Fatalf("approve twice: %d %v", n, err)
	}
	if ids := leaseIDs(t, s, now, 10); !sameIDs(ids, "old-1", "old-2", "solo-old") {
		t.Errorf("leased after approval: %v", ids)
	}
}

func TestResolveUserDraftSettings(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		ttl  time.Duration
		auto bool
	}{
		{"", 30 * time.Minute, false},
		{`{}`, 30 * time.Minute, false},
		{`{"ttl_min":1}`, time.Minute, false},
		{`{"ttl_min":1440,"auto_send":true}`, 24 * time.Hour, true},
		{`{"ttl_min":-5,"auto_send":true}`, 30 * time.Minute, true},
		{`{"ttl_min":1441}`, 30 * time.Minute, false},
		{`{"ttl_min":2.5}`, 30 * time.Minute, false},
		{`[1]`, 30 * time.Minute, false},
	} {
		got := ResolveUserDraftSettings(map[string]string{UserDraftsSettingKey: tc.raw})
		if got.TTL != tc.ttl || got.AutoSend != tc.auto {
			t.Errorf("%q: %+v", tc.raw, got)
		}
	}
}

func TestUserDraftMigrationUpDown(t *testing.T) {
	ctx := context.Background()
	s, p := openProvider(t)
	if _, err := p.UpTo(ctx, 165); err != nil {
		t.Fatal(err)
	}
	has := func() int {
		return countT(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'user_draft'`)
	}
	if has() != 0 {
		t.Fatal("the table is there before its migration")
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if has() != 1 {
		t.Fatal("the table is not there")
	}
	if _, err := p.DownTo(ctx, 165); err != nil {
		t.Fatal(err)
	}
	if has() != 0 {
		t.Fatal("down left the table")
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	// the check ties a card's close time to its outcome
	execT(t, s, `INSERT INTO user_draft (id, kind, created_at) VALUES ('d1', 'expired', 1)`)
	if _, err := s.W.ExecContext(ctx, `UPDATE user_draft SET closed_at = 5 WHERE id = 'd1'`); err == nil {
		t.Fatal("a closed card with no outcome was accepted")
	}
}

func TestUserDraftProofOnSQLite(t *testing.T) { userDraftProof(t, openTemp(t)) }
