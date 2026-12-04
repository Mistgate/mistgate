package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// userAppProof runs the app channel on a store (SQLite and the D1 stand-in): what the app pulls, the receipts and their count, the
// device's switch, and the cascades (a device, the journal's purge).
func userAppProof(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(3_000_000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string, args ...any) (n int) {
		t.Helper()
		if err := s.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('ag', 'ag', 1)`)
	for _, id := range []string{"au", "au2"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'ag', 1, ?, x'02', 1)`, id, id, []byte(id))
	}
	for _, d := range [][2]string{{"dev1", "au"}, {"dev2", "au"}, {"dev3", "au2"}} {
		exec(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES (?, ?, ?, 1, 1, 1)`, d[0], d[1], []byte(d[0]))
	}
	exec(`INSERT INTO user_incident (id, user_id, opened_at, resolved_at, nodes_json) VALUES ('inc-closed', 'au', 2999000, 2999500, '[]')`)
	exec(`INSERT INTO user_incident (id, user_id, opened_at, nodes_json) VALUES ('inc-open', 'au', 2999600, '[]')`)
	add := func(id, user, kind string, channels int, created int64, approval, result, params string, incident any) {
		t.Helper()
		done := int64(0)
		if result != "" {
			done = created
		}
		exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval, done_at, result, incident_id)
			VALUES (?, ?, ?, ?, ?, 0, ?, ?, 1, ?, ?, ?, ?)`, id, user, kind, id, params, channels, created, approval, done, result, incident)
	}
	week := now.Add(-7 * 24 * time.Hour).Unix()
	add("e-broadcast", "au", "broadcast", 3, 2_999_900, "", "", "{}", nil)
	add("e-app-only", "au", "broadcast", 2, 2_999_800, "approved", "", "{}", nil)
	add("e-incident-closed", "au", "incident_all_down", 2, 2_999_100, "", "", "{}", "inc-closed")
	add("e-incident-open", "au", "incident_all_down", 3, 2_999_700, "", "", "{}", "inc-open")
	add("e-torrent", "au", "torrent", 2, 2_999_000, "", "", "{}", nil)
	add("x-edit-row", "au", "incident_all_down", 2, 2_999_950, "", "", `{"edit":{"c":1},"resolved":2999500}`, "inc-closed")
	add("x-status-kind", "au", "expired", 3, 2_999_950, "", "", "{}", nil)
	add("x-pending", "au", "broadcast", 3, 2_999_950, "pending", "", "{}", nil)
	add("x-dismissed", "au", "broadcast", 3, 2_999_950, "dismissed", "dismissed", "{}", nil)
	add("x-expired-draft", "au", "broadcast", 3, 2_999_950, "expired", "expired", "{}", nil)
	add("x-telegram-only", "au", "broadcast", 1, 2_999_950, "", "", "{}", nil)
	add("x-stale", "au", "broadcast", 3, 2_999_950, "", "skipped_stale", "{}", nil)
	add("x-old", "au", "broadcast", 3, week-1, "", "sent", "{}", nil)
	add("x-other-person", "au2", "broadcast", 3, 2_999_950, "", "", "{}", nil)
	add("old-app-only", "au", "broadcast", 2, 5, "", "", "{}", nil)

	got, err := s.UserAppNotices(ctx, "au", now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range got {
		ids = append(ids, n.ID)
	}
	want := []string{"e-broadcast", "e-app-only", "e-incident-open", "e-incident-closed", "e-torrent"}
	if !slices.Equal(ids, want) {
		t.Fatalf("the app pulls %v, want %v", ids, want)
	}
	resolved, err := s.UserIncidentsResolved(ctx, []string{"inc-closed", "inc-open", "nope"})
	if err != nil || len(resolved) != 1 || resolved["inc-closed"] != 2999500 {
		t.Fatalf("resolved = %v, %v; want only the closed incident", resolved, err)
	}

	// The receipts: once per device, whatever is repeated; a device of another person, and a gone one, take nothing.
	taken := func(id string) int {
		return count(`SELECT app_taken_count FROM user_notice WHERE id = ?`, id)
	}
	for range 2 {
		if err := s.MarkUserNoticesTaken(ctx, "au", "dev1", ids); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkUserNoticesTaken(ctx, "au", "dev2", ids[:2]); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkUserNoticesTaken(ctx, "au", "dev3", ids); err != nil { // the device of another person
		t.Fatal(err)
	}
	if err := s.MarkUserNoticesTaken(ctx, "au", "nobody", ids); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkUserNoticesTaken(ctx, "au", "dev1", nil); err != nil {
		t.Fatal(err)
	}
	if a, b, c := taken("e-broadcast"), taken("e-app-only"), taken("e-torrent"); a != 2 || b != 2 || c != 1 {
		t.Errorf("taken counts = %d %d %d, want 2 2 1", a, b, c)
	}
	if n := count(`SELECT count(*) FROM user_notice_taken`); n != 7 {
		t.Errorf("%d receipts, want 7", n)
	}
	if n := taken("x-other-person"); n != 0 {
		t.Errorf("a notice of another person was taken %d times", n)
	}

	// The switch of the device: on, off, nothing else; the same value again changes nothing.
	for _, v := range []string{"on", "on", "off"} {
		if err := s.SetDeviceAppNotify(ctx, "au", "dev1", v); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDeviceAppNotify(ctx, "au", "dev1", "maybe"); err == nil {
		t.Error("an unknown value was accepted")
	}
	if err := s.SetDeviceAppNotify(ctx, "au2", "dev1", "on"); err != nil { // not the device's person: nothing matches
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM device WHERE id = 'dev1' AND app_notify = 'off'`); n != 1 {
		t.Errorf("the switch is not off")
	}

	// A device that goes takes its receipts, the count of the notice stays what it was.
	exec(`DELETE FROM device WHERE id = 'dev2'`)
	if n := count(`SELECT count(*) FROM user_notice_taken WHERE device_id = 'dev2'`); n != 0 {
		t.Errorf("%d receipts of a deleted device", n)
	}
	if n := count(`SELECT count(*) FROM user_notice_taken`); n != 5 {
		t.Errorf("%d receipts after the device left, want 5", n)
	}

	// The journal's purge removes an old app-only notice, and with it its receipts.
	if err := s.MarkUserNoticesTaken(ctx, "au", "dev1", []string{"old-app-only"}); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM user_notice_taken WHERE notice_id = 'old-app-only'`); n != 1 {
		t.Fatalf("the old notice was not taken (%d)", n)
	}
	if _, err := s.PurgeUserJournal(ctx, now, 30); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM user_notice WHERE id = 'old-app-only'`); n != 0 {
		t.Fatalf("the purge left the old app-only notice")
	}
	if n := count(`SELECT count(*) FROM user_notice_taken WHERE notice_id = 'old-app-only'`); n != 0 {
		t.Errorf("%d receipts of a purged notice", n)
	}
	if n := count(`SELECT count(*) FROM user_notice_taken`); n != 5 {
		t.Errorf("%d receipts after the purge, want the 5 of the notices that stay", n)
	}
}
