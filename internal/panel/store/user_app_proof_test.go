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

	// What the tick renders: the kinds the app shows, with the app channel, approved or needing no approval, due, fresh, not stale;
	// oldest first. The edit row of an incident is one of them, and is given no text; the rest are given one.
	todo, err := s.UserNoticesToRender(ctx, now, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range todo {
		ids = append(ids, n.ID)
	}
	if want := []string{"e-torrent", "e-incident-closed", "e-incident-open", "e-app-only", "e-broadcast", "x-edit-row", "x-other-person"}; !slices.Equal(ids, want) {
		t.Fatalf("to render %v, want %v", ids, want)
	}
	if few, err := s.UserNoticesToRender(ctx, now, 2); err != nil || len(few) != 2 || few[0].ID != "e-torrent" {
		t.Fatalf("a page of two: %v %v", few, err)
	}
	if got, err := s.TakeUserAppEvents(ctx, "au", "dev1", now); err != nil || len(got) != 0 {
		t.Fatalf("events before any text: %v %v", got, err)
	}
	// A notice that was rendered and then ended as no delivery (the sender found it stale, the owner dismissed it, its draft expired)
	// is not pulled, whatever its text.
	exec(`UPDATE user_notice SET app_text = 'leaked' WHERE id IN ('x-stale', 'x-dismissed', 'x-expired-draft')`)
	for _, id := range ids {
		text, result := "text "+id, UserNoticeSent
		if id == "x-edit-row" {
			text, result = "", UserNoticeDropped
		}
		if ok, err := s.SetUserNoticeAppText(ctx, id, text, result, now); err != nil || !ok {
			t.Fatalf("text of %s: %v %v", id, ok, err)
		}
	}
	if ok, err := s.SetUserNoticeAppText(ctx, "e-broadcast", "other", "", time.Time{}); err != nil || ok {
		t.Fatalf("a text is set once: %v %v", ok, err)
	}
	if again, err := s.UserNoticesToRender(ctx, now, 100); err != nil || len(again) != 0 {
		t.Fatalf("rendered notices come again: %v %v", again, err)
	}
	// The tick finishes what only the app carries, in the write that gives the text: sent (dropped when there is no text), at now. A
	// notice that Telegram also carries is the sender's to finish, and one that waits for the owner is not rendered at all.
	for id, want := range map[string]string{"e-app-only": "sent", "e-incident-closed": "sent", "e-torrent": "sent", "x-edit-row": "dropped", "e-broadcast": "", "e-incident-open": "", "x-pending": "", "x-other-person": ""} {
		var result string
		var done int64
		if err := s.R.QueryRowContext(ctx, `SELECT result, done_at FROM user_notice WHERE id = ?`, id).Scan(&result, &done); err != nil {
			t.Fatal(id, err)
		}
		if result != want || (want != "" && done != now.Unix()) || (want == "" && done != 0) {
			t.Errorf("%s: result %q done_at %d, want result %q", id, result, done, want)
		}
	}
	// An app-only notice that was made available is not "Не дошли": only the one with no text to give is.
	if rows, err := s.UserNoticeLog(ctx, "au", true, 0, "", 50); err != nil || len(rows) != 1 || rows[0].ID != "x-edit-row" {
		t.Errorf("not delivered: %+v %v", rows, err)
	}
	got, err := s.TakeUserAppEvents(ctx, "au", "dev1", now) // the first device takes them (finished or not)
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	want := []string{"e-broadcast", "e-app-only", "e-incident-open", "e-incident-closed", "e-torrent"}
	if !slices.Equal(ids, want) {
		t.Fatalf("the app pulls %v, want %v", ids, want)
	}
	if got[0].Text != "text e-broadcast" || got[0].Kind != "broadcast" || got[0].At != 2_999_900 || got[0].ResolvedAt != 0 || got[3].ResolvedAt != 2999500 || got[2].ResolvedAt != 0 {
		t.Fatalf("events = %+v", got)
	}

	// The receipts: once per device, whatever is repeated; a device of another person, and a gone one, take nothing.
	taken := func(id string) int {
		return count(`SELECT app_taken_count FROM user_notice WHERE id = ?`, id)
	}
	for _, d := range []string{"dev1", "dev1", "dev2", "dev3", "nobody"} {
		if _, err := s.TakeUserAppEvents(ctx, "au", d, now); err != nil {
			t.Fatal(d, err)
		}
	}
	for _, id := range want {
		if n := taken(id); n != 2 {
			t.Errorf("%s taken %d times by two devices, want 2", id, n)
		}
	}
	if n := count(`SELECT count(*) FROM user_notice_taken`); n != 10 {
		t.Errorf("%d receipts, want 10", n)
	}
	if n := taken("x-other-person"); n != 0 {
		t.Errorf("a notice of another person was taken %d times", n)
	}

	// The switch of the device: on, off, nothing else; the same value again changes nothing.
	for _, v := range []string{"on", "on", "off"} {
		if err := s.SetDeviceAppNotify(ctx, "au", "dev1", v, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetDeviceAppNotify(ctx, "au", "dev1", "maybe", time.Now()); err == nil {
		t.Error("an unknown value was accepted")
	}
	if err := s.SetDeviceAppNotify(ctx, "au2", "dev1", "on", time.Now()); err != nil { // not the device's person: nothing matches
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
	exec(`INSERT INTO user_notice_taken (notice_id, device_id) VALUES ('old-app-only', 'dev1')`)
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
	// A finished app-only notice ages out like any finished one, by its done_at; the unfinished one of Telegram stays.
	if _, err := s.PurgeUserJournal(ctx, now.Add(31*24*time.Hour), 30); err != nil {
		t.Fatal(err)
	}
	if a, b := count(`SELECT count(*) FROM user_notice WHERE id = 'e-app-only'`), count(`SELECT count(*) FROM user_notice WHERE id = 'e-broadcast'`); a != 0 || b != 1 {
		t.Errorf("after the retention: finished app-only %d (want 0), unfinished both-channel %d (want 1)", a, b)
	}
}
