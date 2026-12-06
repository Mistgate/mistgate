package store

import (
	"context"
	"testing"
	"time"
)

func userNoticeWeekProof(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	cutoff := now.Add(-7 * 24 * time.Hour).Unix()
	statements := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO user_group (id, name, created_at) VALUES ('week_group', 'week', 1)`, nil},
		{`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('week_user', 'week', 'week_group', 1, x'ff', x'02', 1)`, nil},
	}
	for _, st := range statements {
		if _, err := s.W.ExecContext(ctx, st.q, st.args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		id, result, approval string
		channels             int
		done                 int64
	}{
		{"sent", "sent", "", 1, cutoff}, {"old", "sent", "", 1, cutoff - 1},
		{"dropped", "dropped", "", 1, cutoff}, {"unlinked", "unlinked", "", 1, cutoff},
		{"queued", "", "", 1, 0}, {"approved", "", "approved", 3, 0},
		{"pending", "", "pending", 1, 0}, {"app", "", "", 2, 0},
		{"app-sent", "sent", "", 2, cutoff}, {"app-dropped", "dropped", "", 2, cutoff}, // the app's own: not in the bot's week
	} {
		_, err := s.W.ExecContext(ctx, `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval, done_at, result) VALUES (?, 'week_user', 'expired', ?, '{}', 0, ?, 1, 1, ?, ?, ?)`, row.id, row.id, row.channels, row.approval, row.done, row.result)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, ts := range []int64{cutoff, cutoff - 1} {
		if _, err := s.W.ExecContext(ctx, `INSERT INTO audit (ts, actor, action, params, result) VALUES (?, 'test', 'user_telegram_unlink', '{"by":"blocked"}', 'ok')`, ts); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.UserNoticeWeekCounts(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := (UserNoticeCounts{Sent: 1, Failed: 2, Blocked: 1, Queued: 2}); got != want {
		t.Fatalf("counts: got %+v, want %+v", got, want)
	}
}
