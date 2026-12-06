package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// userDraftProof runs on SQLite and on D1: the drafts of ask mode are joined into one draft per kind, each draft gets one card row,
// the card follows what its rows say, and a draft that waited too long burns or goes out whole.
func userDraftProof(t *testing.T, st *Store) {
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_ud', 'ud', 1)`)
	for i, u := range []string{"usr_a", "usr_b", "usr_c"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'grp_ud', 1, ?, x'02', 1)`,
			u, "name-"+u, []byte{byte(i + 1), 7, 7, 7, 7, 7, 7, 7})
	}
	row := func(id, user, kind, draft string, created time.Time) {
		t.Helper()
		ok, err := st.EnqueueUserNotice(ctx, UserNotice{ID: id, UserID: user, Kind: kind, Dedupe: "d-" + id, ParamsJSON: `{"k":"` + id + `"}`, Channels: UserNoticeTelegram,
			CreatedAt: created, DueAt: created, DraftID: draft, Approval: UserNoticeApprovalPending})
		if err != nil || !ok {
			t.Fatalf("enqueue %s: %v %v", id, ok, err)
		}
	}
	if p, o, err := st.UserDraftWork(ctx); err != nil || p || o {
		t.Fatalf("work with nothing: %v %v %v", p, o, err)
	}
	row("e1", "usr_a", "expiry_soon", "", now.Add(-time.Hour))
	row("e2", "usr_b", "expiry_soon", "", now.Add(-time.Hour))
	row("q1", "usr_a", "quota_warn", "", now.Add(-time.Hour))
	row("late", "usr_c", "expiry_soon", "", now.Add(-time.Second))
	row("i1", "usr_a", "incident_all_down", "dr_inc", now.Add(-time.Hour))
	if p, _, err := st.UserDraftWork(ctx); err != nil || !p {
		t.Fatalf("work with drafts: %v %v", p, err)
	}
	for range 2 { // twice: the second pass changes nothing
		if err := st.GroupUserDrafts(ctx, now, now.Add(-10*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	drafts, err := st.OpenUserDrafts(ctx)
	if err != nil || len(drafts) != 3 {
		t.Fatalf("open drafts = %+v %v", drafts, err)
	}
	byKind := map[string]UserDraft{}
	for _, d := range drafts {
		byKind[d.Kind] = d
	}
	e := byKind["expiry_soon"]
	if e.Pending != 2 || !e.CreatedAt.Equal(now.Add(-time.Hour)) || e.Sample != `{"k":"e1"}` || byKind["quota_warn"].Pending != 1 || byKind["incident_all_down"].ID != "dr_inc" {
		t.Fatalf("drafts = %+v", byKind)
	}
	if e.ID == byKind["quota_warn"].ID || e.ID == "" || len(e.ID) > 40 {
		t.Fatalf("draft ids: %q %q", e.ID, byKind["quota_warn"].ID)
	}
	if got := noticeDraftOf(t, st, "late"); got != "" {
		t.Fatalf("a row that has not settled joined %q", got)
	}

	if err := st.SetUserDraftShown(ctx, e.ID, `{"adm_x":41}`, now); err != nil {
		t.Fatal(err)
	}
	if d, err := st.UserDraftByCard(ctx, "adm_x", 41); err != nil || d.ID != e.ID || d.Text != "" {
		t.Fatalf("card lookup: %+v %v", d, err)
	}
	for _, c := range []struct {
		admin string
		msg   int64
	}{{"adm_x", 42}, {"adm_x", 0}, {"adm_y", 41}} {
		if _, err := st.UserDraftByCard(ctx, c.admin, c.msg); !errors.Is(err, ErrNotFound) {
			t.Fatalf("not the card of %s: %v", c.admin, err)
		}
	}
	// the deadline is part of the statement: a draft that has waited ttl (to the second) takes no text, though nobody has burnt it yet
	for _, ttl := range []time.Duration{30 * time.Minute, time.Hour} {
		if n, err := st.SetUserDraftText(ctx, e.ID, "overdue", now, ttl); err != nil || n != 0 {
			t.Fatalf("text of a draft that waited %v: %d %v", ttl, n, err)
		}
	}
	if d, err := st.UserDraft(ctx, e.ID); err != nil || d.Text != "" || d.Pending != 2 {
		t.Fatalf("an overdue text was stored: %+v %v", d, err)
	}
	if n, err := st.SetUserDraftText(ctx, e.ID, "owner text", now, time.Hour+time.Second); err != nil || n != 2 {
		t.Fatalf("set text: %d %v", n, err)
	}
	if d, err := st.UserDraft(ctx, e.ID); err != nil || d.Text != "owner text" {
		t.Fatalf("draft text: %+v %v", d, err)
	}
	if admin, _, err := st.PendingTelegramLinkCodes(ctx, now); err != nil || !admin {
		t.Fatalf("a card is open: %v %v", admin, err)
	}
	// a quarter of an hour later the draft of expiry_soon has waited 61 minutes: it burns whole, the others (the incident and the quota
	// draft are just as old, so they burn too); a fresher row of the same kind stays
	if n, err := st.ExpireUserNoticeApprovals(ctx, now, 30*time.Minute); err != nil || n != 4 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if n, err := st.SetUserDraftText(ctx, e.ID, "too late", now, 30*time.Minute); err != nil || n != 0 {
		t.Fatalf("decided text: %d %v", n, err)
	}
	if d, err := st.UserDraftByCard(ctx, "adm_x", 41); err != nil || d.ID != e.ID || d.Text != "owner text" || d.Pending != 0 {
		t.Fatalf("the card of a burnt draft: %+v %v", d, err)
	}
	got, err := st.UserDraft(ctx, e.ID)
	if err != nil || got.Pending != 0 || got.Expired != 2 || got.Msgs != `{"adm_x":41}` || got.ShownAt.IsZero() {
		t.Fatalf("after the burn = %+v %v", got, err)
	}
	if ok, err := st.CloseUserDraft(ctx, e.ID, UserDraftExpired, got.Expired, now); err != nil || !ok {
		t.Fatalf("close: %v %v", ok, err)
	}
	if ok, _ := st.CloseUserDraft(ctx, e.ID, UserDraftExpired, 2, now); ok {
		t.Fatal("closed twice")
	}
	if closed, err := st.UserDraft(ctx, e.ID); err != nil || closed.Outcome != UserDraftExpired || closed.People != 2 {
		t.Fatalf("closed = %+v %v", closed, err)
	}

	// the other way: the same wait with "auto_send" approves them (what is still pending: the fresh row, once it has waited)
	later := now.Add(2 * time.Hour)
	if n, err := st.ApproveOverdueUserNotices(ctx, later, 30*time.Minute); err != nil || n != 1 {
		t.Fatalf("approve: %d %v", n, err)
	}
	if got := noticeApproval(t, st, "late"); got != UserNoticeApprovalApproved {
		t.Fatalf("late = %q", got)
	}
	if n, err := st.PurgeUserDrafts(ctx, later); err != nil || n != 1 {
		t.Fatalf("purge: %d %v", n, err)
	}

	// The button is the check of the deadline, in one statement, and the card fixes what the draft is: a row that comes with the id
	// of a draft that has its card is a draft of its own, so the button decides exactly the rows the card counted.
	t0 := later
	row("b1", "usr_a", "link_rotated", "dr_b", t0)
	row("b2", "usr_b", "link_rotated", "dr_b", t0)
	if err := st.GroupUserDrafts(ctx, t0, t0); err != nil {
		t.Fatal(err)
	}
	row("b3", "usr_c", "link_rotated", "dr_b", t0)
	next := noticeDraftOf(t, st, "b3")
	if !strings.HasPrefix(next, "dr_b~") || len(next) > 40 {
		t.Fatalf("a row that comes after the card is not the next draft of its incident: %q", next)
	}
	row("b3x", "usr_a", "link_rotated", "dr_b", t0) // before that draft has its card, the late rows are one draft
	if got := noticeDraftOf(t, st, "b3x"); got != next {
		t.Fatalf("late rows of one incident are two drafts: %q %q", got, next)
	}
	if err := st.GroupUserDrafts(ctx, t0, t0); err != nil { // the card of that one, and then the next generation
		t.Fatal(err)
	}
	row("b4", "usr_c", "link_rotated", "dr_b", t0)
	row("b5", "usr_c", "link_rotated", "dr_other", t0) // another incident has its own chain
	third, other := noticeDraftOf(t, st, "b4"), noticeDraftOf(t, st, "b5")
	if !strings.HasPrefix(third, "dr_b~") || third == next || other != "dr_other" {
		t.Fatalf("the chain of an incident: %q after %q, another incident: %q", third, next, other)
	}
	fresh, err := st.UnshownUserDrafts(ctx, 5)
	if err != nil || len(fresh) == 0 || fresh[0].ID != "dr_b" || fresh[0].Pending != 2 {
		t.Fatalf("unshown = %+v %v", fresh, err)
	}
	if n, err := st.DecideUserDraftBy(ctx, "dr_b", UserNoticeApprovalApproved, t0.Add(30*time.Minute), 30*time.Minute, "adm_x"); err != nil || n != 0 {
		t.Fatalf("a press at the deadline decided %d rows (%v)", n, err)
	}
	if d, err := st.UserDraft(ctx, "dr_b"); err != nil || strings.Contains(d.Msgs, UserDraftDecidedByKey) {
		t.Fatalf("a press that decided nothing is on record: %+v %v", d, err)
	}
	exec(`UPDATE user_notice SET approval_text = ? WHERE id = ?`, "owner text", "b1")
	if n, err := st.DecideUserDraftBy(ctx, "dr_b", UserNoticeApprovalApproved, t0.Add(29*time.Minute), 30*time.Minute, "adm_x"); err != nil || n != 2 {
		t.Fatalf("a press in time decided %d rows (%v)", n, err)
	}
	// the decider is on record with the decision, and saving the cards afterwards (a pass that did not see the press) keeps it
	if d, err := st.UserDraft(ctx, "dr_b"); err != nil || !strings.Contains(d.Msgs, UserDraftDecidedByKey+"adm_x") {
		t.Fatalf("the decider is not on record: %+v %v", d, err)
	}
	if err := st.SetUserDraftShown(ctx, "dr_b", `{"adm_x":41}`, t0); err != nil {
		t.Fatal(err)
	}
	if d, err := st.UserDraft(ctx, "dr_b"); err != nil || !strings.Contains(d.Msgs, UserDraftDecidedByKey+"adm_x") || !strings.Contains(d.Msgs, `"adm_x":41`) {
		t.Fatalf("the cards were saved over the record: %+v %v", d, err)
	}
	var savedText string
	if err := st.R.QueryRowContext(ctx, `SELECT approval_text FROM user_notice WHERE id = ?`, "b1").Scan(&savedText); err != nil || savedText != "owner text" {
		t.Fatalf("owner text = %q: %v", savedText, err)
	}
	if got := noticeApproval(t, st, "b3"); got != UserNoticeApprovalPending {
		t.Fatalf("the row of the next draft was decided: %q", got)
	}
	if n, err := st.DecideUserDraft(ctx, "dr_b", UserNoticeApprovalDismissed, t0, time.Hour); err != nil || n != 0 {
		t.Fatalf("a decided draft was decided again: %d %v", n, err)
	}
	decided, err := st.DecidedUserDrafts(ctx)
	found := false
	for _, d := range decided {
		found = found || (d.ID == "dr_b" && d.Approved == 2 && d.DecidedAt.IsZero())
	}
	if err != nil || !found {
		t.Fatalf("decided = %+v %v", decided, err)
	}
	for _, at := range []time.Time{t0.Add(time.Hour), t0.Add(2 * time.Hour)} { // the first mark stays
		if err := st.MarkUserDraftDecided(ctx, "dr_b", at); err != nil {
			t.Fatal(err)
		}
	}
	if d, err := st.UserDraft(ctx, "dr_b"); err != nil || !d.DecidedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("decided_at = %+v %v", d, err)
	}

	// Retention takes cards away, in any order: a late row never gets the id of a card that exists, whatever is left of the chain.
	live := func(id string) string {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM user_draft WHERE id = ?`, noticeDraftOf(t, st, id)).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s was given the id %q of a card that exists (%d %v)", id, noticeDraftOf(t, st, id), n, err)
		}
		return noticeDraftOf(t, st, id)
	}
	row("c1", "usr_a", "link_rotated", "dr_c", t0)
	if err := st.GroupUserDrafts(ctx, t0, t0); err != nil {
		t.Fatal(err)
	}
	var gens []string
	for _, id := range []string{"c2", "c3", "c4"} {
		row(id, "usr_a", "link_rotated", "dr_c", t0)
		gens = append(gens, live(id))
		if err := st.GroupUserDrafts(ctx, t0, t0); err != nil {
			t.Fatal(err)
		}
	}
	if gens[0] == gens[1] || gens[1] == gens[2] || gens[0] == gens[2] {
		t.Fatalf("generations repeat: %v", gens)
	}
	for i, gone := range []string{gens[0], "dr_c"} { // the middle of the chain, then its base
		if _, err := st.W.ExecContext(ctx, `DELETE FROM user_draft WHERE id = ?`, gone); err != nil {
			t.Fatal(err)
		}
		id := "c" + string(rune('5'+i))
		row(id, "usr_a", "link_rotated", "dr_c", t0)
		live(id)
		if err := st.GroupUserDrafts(ctx, t0, t0); err != nil {
			t.Fatal(err)
		}
	}
	userDraftInformedProof(t, st, row)
}

// userDraftInformedProof: the people of an incident draft whose row is a soft incident are counted apart (Informed, a part of
// Pending), and the sample of the card is never the soft row, whichever is the oldest.
func userDraftInformedProof(t *testing.T, st *Store, row func(id, user, kind, draft string, created time.Time)) {
	ctx := context.Background()
	at := time.Unix(1_800_100_000, 0).UTC()
	soft := func(id, user, kind, draft string, approval string) {
		t.Helper()
		ok, err := st.EnqueueUserNotice(ctx, UserNotice{ID: id, UserID: user, Kind: kind, Dedupe: "d-" + id, ParamsJSON: UserIncidentSoftParams, Channels: UserNoticeTelegram,
			CreatedAt: at.Add(-time.Hour), DueAt: at, DraftID: draft, Approval: approval})
		if err != nil || !ok {
			t.Fatalf("enqueue %s: %v %v", id, ok, err)
		}
	}
	soft("s1", "usr_b", "incident_all_down", "dr_soft", UserNoticeApprovalPending) // the oldest row of the draft is a soft one
	soft("s2", "usr_c", "incident_all_down", "dr_soft", UserNoticeApprovalPending)
	row("h1", "usr_a", "incident_all_down", "dr_soft", at)
	soft("s3", "usr_a", "incident_all_down", "dr_softonly", UserNoticeApprovalPending)
	soft("s4", "usr_b", "expiry_soon", "dr_notincident", UserNoticeApprovalPending) // only the incident kind has soft rows
	if err := st.GroupUserDrafts(ctx, at, at); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]struct {
		pending, informed int
		sample            string
	}{
		"dr_soft":        {3, 2, `{"k":"h1"}`},
		"dr_softonly":    {1, 1, `{}`},
		"dr_notincident": {1, 0, `{}`},
	} {
		d, err := st.UserDraft(ctx, id)
		if err != nil || d.Pending != want.pending || d.Informed != want.informed || d.Sample != want.sample {
			t.Fatalf("%s = %+v %v, want %+v", id, d, err, want)
		}
	}
	// the owner's own text goes to the rows of the people hit only; a draft of the warned only takes none
	text := func(id string) string {
		t.Helper()
		var got string
		if err := st.R.QueryRowContext(ctx, `SELECT approval_text FROM user_notice WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if n, err := st.SetUserDraftText(ctx, "dr_soft", "owner words", at, 2*time.Hour); err != nil || n != 1 {
		t.Fatalf("text of a mixed draft: %d %v", n, err)
	}
	if text("h1") != "owner words" || text("s1") != "" || text("s2") != "" {
		t.Fatalf("texts: %q %q %q", text("h1"), text("s1"), text("s2"))
	}
	if n, err := st.SetUserDraftText(ctx, "dr_softonly", "owner words", at, 2*time.Hour); err != nil || n != 0 || text("s3") != "" {
		t.Fatalf("text of a draft of the warned only: %d %v %q", n, err, text("s3"))
	}
	// a decided row is no longer waiting, so it is not counted as informed either
	if _, err := st.W.ExecContext(ctx, `UPDATE user_notice SET approval = 'approved' WHERE id = 's1'`); err != nil {
		t.Fatal(err)
	}
	if d, err := st.UserDraft(ctx, "dr_soft"); err != nil || d.Pending != 2 || d.Informed != 1 || d.Approved != 1 {
		t.Fatalf("after one is approved: %+v %v", d, err)
	}
}

func noticeDraftOf(t *testing.T, st *Store, id string) string {
	t.Helper()
	n, err := scanUserNotice(st.R.QueryRowContext(context.Background(), `SELECT `+userNoticeColumns+` FROM user_notice WHERE id = ?`, id))
	if err != nil {
		t.Fatal(err)
	}
	return n.DraftID
}

func noticeApproval(t *testing.T, st *Store, id string) string {
	t.Helper()
	n, err := scanUserNotice(st.R.QueryRowContext(context.Background(), `SELECT `+userNoticeColumns+` FROM user_notice WHERE id = ?`, id))
	if err != nil {
		t.Fatal(err)
	}
	return n.Approval
}
