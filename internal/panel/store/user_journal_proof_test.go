package store

import (
	"context"
	"testing"
	"time"
)

// userJournalPurgeProof runs the retention on a store (SQLite and the D1 stand-in): what goes, what stays whatever its age, and the
// page limit. The cutoff is second 1000; "old" rows are at second 2, "new" ones at 2000.
func userJournalPurgeProof(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string) int {
		t.Helper()
		var n int
		if err := s.R.QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('jg', 'jg', 1)`)
	for _, id := range []string{"ju", "ju2"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'jg', 1, ?, x'02', 1)`, id, id, []byte(id))
	}
	// one open incident (its message is an old finished notice) and one resolved long ago, one resolved lately
	exec(`INSERT INTO user_incident (id, user_id, opened_at, nodes_json, notice_id) VALUES ('inc-open', 'ju', 1, '[]', 'msg-open')`)
	exec(`INSERT INTO user_incident (id, user_id, opened_at, resolved_at, nodes_json) VALUES ('inc-old', 'ju2', 1, 2, '[]')`)
	exec(`INSERT INTO user_incident (id, user_id, opened_at, resolved_at, nodes_json) VALUES ('inc-new', 'ju2', 1, 2000, '[]')`)
	// a card still open, one closed long ago, one closed lately, one closed long ago whose rows still wait
	exec(`INSERT INTO user_draft (id, kind, created_at) VALUES ('dr-open', 'expired', 1)`)
	exec(`INSERT INTO user_draft (id, kind, created_at, closed_at, outcome) VALUES ('dr-old', 'expired', 1, 2, 'sent')`)
	exec(`INSERT INTO user_draft (id, kind, created_at, closed_at, outcome) VALUES ('dr-new', 'expired', 1, 2000, 'sent')`)
	exec(`INSERT INTO user_draft (id, kind, created_at, closed_at, outcome) VALUES ('dr-busy', 'expired', 1, 2, 'sent')`)
	notice := func(id string, channels int, created, done int64, approval, incident, draft any) {
		t.Helper()
		result := ""
		if done > 0 {
			result = "sent"
		}
		exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result, approval, incident_id, draft_id)
			VALUES (?, 'ju', 'expired', ?, '{}', 0, ?, ?, 1, ?, ?, ?, ?, ?)`, id, id, channels, created, done, result, approval, incident, draft)
	}
	var gone, kept []string
	for _, n := range []struct {
		id              string
		channels        int
		created, done   int64
		approval        string
		incident, draft any
		gone            bool
	}{
		{"fin-old", 1, 1, 2, "", nil, nil, true},
		{"fin-old-both", 3, 1, 2, "", nil, nil, true},
		{"fin-edge", 1, 1, 1000, "", nil, nil, false}, // done_at = the cutoff: not older
		{"fin-new", 1, 1, 2000, "", nil, nil, false},
		{"fin-of-open-incident", 1, 1, 2, "", "inc-open", nil, false},
		{"msg-open", 1, 1, 2, "", nil, nil, false}, // the message of the open incident
		{"fin-of-old-incident", 1, 1, 2, "", "inc-old", nil, true},
		{"fin-of-open-draft", 1, 1, 2, "", nil, "dr-open", false},
		{"fin-of-old-draft", 1, 1, 2, "", nil, "dr-old", true},
		{"tg-unfinished", 1, 1, 0, "", nil, nil, false},
		{"both-unfinished", 3, 1, 0, "", nil, nil, false},
		{"tg-pending", 1, 1, 0, "pending", nil, "dr-open", false},
		{"tg-of-closed-draft", 1, 1, 0, "approved", nil, "dr-busy", false},
		{"app-old", 2, 1, 0, "", nil, nil, true},
		{"app-new", 2, 1500, 0, "", nil, nil, false},
		{"app-pending", 2, 1, 0, "pending", nil, "dr-open", false},
		{"app-pending-own", 2, 1, 0, "pending", nil, nil, false},
		{"app-of-open-draft", 2, 1, 0, "", nil, "dr-open", false},
		{"app-of-open-incident", 2, 1, 0, "", "inc-open", nil, false},
	} {
		notice(n.id, n.channels, n.created, n.done, n.approval, n.incident, n.draft)
		if n.gone {
			gone = append(gone, n.id)
		} else {
			kept = append(kept, n.id)
		}
	}
	cutoff := time.Unix(1000, 0)
	more, err := s.PurgeUserJournal(ctx, cutoff)
	if err != nil || more {
		t.Fatalf("purge: more %v, %v", more, err)
	}
	for _, id := range gone {
		if count(`SELECT count(*) FROM user_notice WHERE id = '`+id+`'`) != 0 {
			t.Errorf("notice %s is still there", id)
		}
	}
	for _, id := range kept {
		if count(`SELECT count(*) FROM user_notice WHERE id = '`+id+`'`) != 1 {
			t.Errorf("notice %s was removed", id)
		}
	}
	if more, err = s.PurgeUserJournal(ctx, cutoff); err != nil || more { // nothing due: one read
		t.Fatalf("second purge: more %v, %v", more, err)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM user_incident WHERE id = 'inc-open'`: 1,
		`SELECT count(*) FROM user_incident WHERE id = 'inc-old'`:  0,
		`SELECT count(*) FROM user_incident WHERE id = 'inc-new'`:  1,
		`SELECT count(*) FROM user_draft WHERE id = 'dr-open'`:     1,
		`SELECT count(*) FROM user_draft WHERE id = 'dr-old'`:      0,
		`SELECT count(*) FROM user_draft WHERE id = 'dr-new'`:      1,
		`SELECT count(*) FROM user_draft WHERE id = 'dr-busy'`:     1, // a row of it is unfinished
	} {
		if got := count(q); got != want {
			t.Errorf("%s: %d, want %d", q, got, want)
		}
	}

	// pages: userJournalPages pages of userJournalPage rows go in a run and the rest in the next one
	total := userJournalPages*userJournalPage + 20
	exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
		INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, done_at, result)
		SELECT 'bulk-' || i, 'ju', 'expired', 'bulk-' || i, '{}', 0, 1, 1, 1, 2, 'sent' FROM c`, total)
	if more, err = s.PurgeUserJournal(ctx, cutoff); err != nil || !more {
		t.Fatalf("a long journal: more %v, %v", more, err)
	}
	if got := count(`SELECT count(*) FROM user_notice WHERE id LIKE 'bulk-%'`); got != 20 {
		t.Fatalf("after one run %d bulk rows are left, want 20", got)
	}
	if more, err = s.PurgeUserJournal(ctx, cutoff); err != nil || more {
		t.Fatalf("the rest: more %v, %v", more, err)
	}
	if got := count(`SELECT count(*) FROM user_notice WHERE id LIKE 'bulk-%'`); got != 0 {
		t.Fatalf("%d bulk rows are left", got)
	}
}

func TestUserNoticePerDay(t *testing.T) {
	for _, kind := range []string{"device_limit", "torrent"} {
		if got, _ := ResolveUserNoticeKind(kind, nil, nil); got.PerDay != 1 {
			t.Fatalf("%s default per_day %d", kind, got.PerDay)
		}
		for _, n := range []int{1, 2, 24} {
			value, err := PatchUserNoticeKind(kind, "", UserNoticeKindPatch{PerDay: &n})
			if err != nil {
				t.Fatalf("%s %d: %v", kind, n, err)
			}
			if got, _ := ResolveUserNoticeKind(kind, map[string]string{UserNoticeSettingPrefix + kind: value}, nil); got.PerDay != n {
				t.Fatalf("%s %d: %+v", kind, n, got)
			}
		}
		for _, n := range []int{-1, 0, 25} {
			if _, err := PatchUserNoticeKind(kind, "", UserNoticeKindPatch{PerDay: &n}); err == nil || err.Error() != "store: notice setting: per_day_invalid" {
				t.Fatalf("%s %d: %v", kind, n, err)
			}
		}
	}
	// the default is not a stored change; a stored value out of range is the default
	one := 1
	if v, err := PatchUserNoticeKind("torrent", "", UserNoticeKindPatch{PerDay: &one}); err != nil || v != "" {
		t.Fatalf("per_day 1 stores %q, %v", v, err)
	}
	if got, _ := ResolveUserNoticeKind("torrent", map[string]string{UserNoticeSettingPrefix + "torrent": `{"per_day":99}`}, nil); got.PerDay != 1 {
		t.Fatalf("stored 99: %+v", got)
	}
	for _, kind := range []string{"expired", "quota_warn", "expiry_soon"} {
		if _, err := PatchUserNoticeKind(kind, "", UserNoticeKindPatch{PerDay: &one}); err == nil || err.Error() != "store: notice setting: param_not_for_kind" {
			t.Fatalf("%s: %v", kind, err)
		}
		if got, _ := ResolveUserNoticeKind(kind, map[string]string{UserNoticeSettingPrefix + kind: `{"per_day":5}`}, nil); got.PerDay != 0 {
			t.Fatalf("%s took a per_day: %+v", kind, got)
		}
	}
}

func TestUserJournalSettings(t *testing.T) {
	for stored, want := range map[string]int{"": 30, `{}`: 30, `{"days":7}`: 7, `{"days":365}`: 365, `{"days":6}`: 30, `{"days":366}`: 30, `nonsense`: 30} {
		if got := ResolveUserJournalSettings(map[string]string{UserJournalSettingKey: stored}).Days; got != want {
			t.Errorf("%q: %d, want %d", stored, got, want)
		}
	}
}
