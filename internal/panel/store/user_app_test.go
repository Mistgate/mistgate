//go:build !js

package store

import (
	"context"
	"testing"
	"time"
)

func TestUserAppSQLite(t *testing.T) { userAppProof(t, openTemp(t)) }

// A plain read of the events writes nothing: no device update, no receipt, no counter. The app's switch is written when it changes.
func TestAppChannelWritesOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	s := openUserNotify(t, "usr_u")
	execT(t, s, `INSERT INTO device (id, user_id, first_seen_at, last_seen_at, created_at) VALUES ('dev_u', 'usr_u', 1, 1, 1)`)
	n := testNotice("event", "usr_u")
	n.Kind = "broadcast"
	enqueue(t, s, n)
	execT(t, s, `CREATE TABLE zz_writes (what TEXT NOT NULL)`)
	execT(t, s, `CREATE TRIGGER zz_dev AFTER UPDATE ON device BEGIN INSERT INTO zz_writes VALUES ('device'); END`)
	execT(t, s, `CREATE TRIGGER zz_taken AFTER INSERT ON user_notice_taken BEGIN INSERT INTO zz_writes VALUES ('taken'); END`)
	execT(t, s, `CREATE TRIGGER zz_notice AFTER UPDATE OF app_taken_count ON user_notice BEGIN INSERT INTO zz_writes VALUES ('notice'); END`)
	writes := func() (n int) {
		t.Helper()
		if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM zz_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	step := func(what string, want int, f func() error) {
		t.Helper()
		if err := f(); err != nil {
			t.Fatal(err)
		}
		if got := writes(); got != want {
			t.Fatalf("%s: %d writes in all, want %d", what, got, want)
		}
	}
	take := func() error { _, err := s.TakeUserAppEvents(ctx, "usr_u", "dev_u", userNotifyNow); return err }
	step("a read of no events", 0, take)
	if ok, err := s.SetUserNoticeAppText(ctx, "event", "text", "", time.Time{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	step("the first receipt: the receipt and the count", 2, take)
	step("the same receipt again", 2, take)
	step("the switch set", 3, func() error { return s.SetDeviceAppNotify(ctx, "usr_u", "dev_u", "on", time.Now()) })
	step("the same switch again", 3, func() error { return s.SetDeviceAppNotify(ctx, "usr_u", "dev_u", "on", time.Now()) })
	step("the switch changed", 4, func() error { return s.SetDeviceAppNotify(ctx, "usr_u", "dev_u", "off", time.Now()) })
}
