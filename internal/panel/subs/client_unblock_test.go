package subs_test

import (
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/health"
)

// A device blocked for longer than a removed one is kept (90 days) is unblocked, and the hourly retention pass runs before its
// app comes back. The key still answers device_removed, which tells the app to enrol again; with the row gone it would be an
// unknown key, and the app would get the stub. The row goes 90 days after the unblock.
func TestUnblockedDeviceOutlivesTheRetentionPass(t *testing.T) {
	e := newSyncEnv(t, nil)
	_, tok := e.person("alice", nil)
	now := time.Now()
	old := e.enrolDevice(tok, hwidA)
	if _, err := e.st.Access().BlockDevice(e.ctx, old.DeviceID, now.Add(-100*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	retention := func(at time.Time) {
		health.New(e.st, nil, nil, nil, health.Config{Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return at }}).Retention(e.ctx)
	}
	retention(now)
	assertJSONError(t, "blocked", e.sync(old.Key), 401, "device_blocked")

	must(e.svc.UnblockDevice(e.ctx, connect.NewRequest(&adminv1.UnblockDeviceRequest{DeviceId: old.DeviceID})))
	retention(now.Add(time.Hour))
	assertJSONError(t, "unblocked", e.sync(old.Key), 401, "device_removed")

	again := e.enrolOK(tok, hwidA)
	if again.DeviceID == old.DeviceID {
		t.Fatal("the blocked device itself came back")
	}
	if rec := e.sync(again.Key); rec.Code != 200 {
		t.Fatalf("the new key: %d %s", rec.Code, rec.Body.String())
	}

	retention(now.Add(91 * 24 * time.Hour))
	var left int
	if err := e.st.R.QueryRow(`SELECT count(*) FROM device WHERE id = ?`, old.DeviceID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows of the old device 91 days after the unblock = %d, %v; want 0", left, err)
	}
}
