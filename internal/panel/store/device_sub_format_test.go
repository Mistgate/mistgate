package store

import (
	"context"
	"testing"
	"time"
)

// touchFormats: a touch that is not due yet writes only when it carries a format other than the stored one, and an empty
// format (a node's touch, the shared place) leaves the stored one. seen is the stored last_seen_at, which stays: it is not due.
func touchFormats(t *testing.T, s *Store, id string, seen time.Time) {
	t.Helper()
	for i, step := range []struct {
		format, want string
	}{{"singbox", "singbox"}, {"", "singbox"}, {"uri-list", "uri-list"}} {
		now := seen.Add(time.Minute)
		if err := s.Access().TouchDevice(context.Background(), id, now, now.Add(-time.Hour), "", "", step.format); err != nil {
			t.Fatal(err)
		}
		var format string
		var last int64
		if err := s.R.QueryRowContext(context.Background(), `SELECT sub_format, last_seen_at FROM device WHERE id = ?`, id).Scan(&format, &last); err != nil {
			t.Fatal(err)
		}
		if format != step.want || last != seen.Unix() {
			t.Fatalf("step %d: format %q seen %d, want %q %d", i, format, last, step.want, seen.Unix())
		}
	}
	due := seen.Add(2 * time.Hour) // a due touch without a format moves the time and keeps the format
	if err := s.Access().TouchDevice(context.Background(), id, due, due.Add(-time.Hour), "", "", ""); err != nil {
		t.Fatal(err)
	}
	var format string
	if err := s.R.QueryRowContext(context.Background(), `SELECT sub_format FROM device WHERE id = ? AND last_seen_at = ?`, id, due.Unix()).Scan(&format); err != nil || format != "uri-list" {
		t.Fatalf("after a due touch without a format: %q, %v", format, err)
	}
}
