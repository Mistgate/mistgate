package access

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The nodes do not take the keys of a parked device. So its keys are not handed out and not replaced: the same refusal as for a
// new device, with the old key alive. Once a place is free both work, also before the next pass of ParkIdleDevices.
func TestParkedDeviceKeysAreRefused(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	idle, busy := f.add(f.user, "tablet").Device, f.add(f.user, "phone").Device
	e.sql(`INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET v = excluded.v`, store.SettingLinkDeviceLimit, store.LinkModeEnforce)
	e.sql(`UPDATE user SET device_limit = 1`)
	old := e.s.now().Add(-40 * 24 * time.Hour).Unix()
	e.sql(`UPDATE device SET created_at = ?, last_connected_at = ?, parked_at = ? WHERE id = ?`, old, old, e.s.now().Unix(), idle.Id)

	served := func() (out []string) {
		for _, c := range f.desired() {
			out = append(out, c.CredID)
		}
		return out
	}
	keys := func() int {
		return e.count(`SELECT count(*) FROM device_credential WHERE device_id = ? AND revoked_at IS NULL`, idle.Id)*100 +
			e.count(`SELECT count(*) FROM device_credential WHERE device_id = ?`, idle.Id)
	}
	calls := map[string]func() error{
		"the admin's configs": func() error {
			_, err := e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: idle.Id}))
			return err
		},
		"the person's configs": func() error { _, _, err := e.s.DeviceConfigs(e.ctx, "user:"+f.user, f.user, idle.Id); return err },
		"the admin's new key": func() error {
			_, err := e.s.RotateDeviceKeys(e.ctx, req(&adminv1.RotateDeviceKeysRequest{DeviceId: idle.Id}))
			return err
		},
		"the person's new key": func() error { _, _, err := e.s.RotateDevice(e.ctx, "user:"+f.user, f.user, idle.Id); return err },
	}
	if len(served()) != 1 {
		t.Fatalf("the node gets the keys %v, want those of the phone alone", served())
	}
	before := keys()
	for what, call := range calls {
		err := call()
		wantCode(t, err, connect.CodeFailedPrecondition)
		if err != nil && !strings.Contains(err.Error(), "device_limit: 1/1: phone") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if keys() != before {
		t.Errorf("the keys of the parked device changed: %d, then %d", before, keys())
	}
	// the other device of the same person is not touched by this
	if _, _, err := e.s.DeviceConfigs(e.ctx, "", "", busy.Id); err != nil {
		t.Errorf("the phone's configs: %v", err)
	}

	// idle by now, but the last pass was before that: the device is parked first, and not after it got a key
	e.sql(`UPDATE node SET stats_at = ?, stats_gap_at = 0, stats_blind_at = 0`, e.s.now().Unix())
	e.sql(`UPDATE inbound SET enabled_at = 0`)
	e.sql(`INSERT INTO inbound_traffic (inbound_id, used_at, blind_at) VALUES (?, ?, 0) ON CONFLICT (inbound_id) DO UPDATE SET used_at = excluded.used_at, blind_at = 0`, f.inbound, e.s.now().Unix())
	for what, call := range calls {
		e.sql(`UPDATE device SET parked_at = 0 WHERE id = ?`, idle.Id)
		if err := call(); err == nil || !strings.Contains(err.Error(), "device_limit") {
			t.Errorf("%s before the pass: %v", what, err)
		}
	}
	if keys() != before {
		t.Errorf("the keys of the idle device changed: %d, then %d", before, keys())
	}

	for what, call := range calls { // each from the parked state, with the place just freed
		e.sql(`UPDATE user SET device_limit = 2`)
		e.sql(`UPDATE device SET parked_at = ? WHERE id = ?`, e.s.now().Unix(), idle.Id)
		e.resetNotify()
		if err := call(); err != nil {
			t.Errorf("%s with a free place: %v", what, err)
		}
		if e.notify.n.Load() == 0 {
			t.Errorf("%s: the nodes were not told that the device is back", what)
		}
		if got := served(); len(got) != 2 {
			t.Errorf("%s: the node gets %v", what, got)
		}
	}
	if live := e.count(`SELECT count(*) FROM device_credential WHERE device_id = ? AND revoked_at IS NULL`, idle.Id); live != 1 {
		t.Errorf("%d live keys", live)
	}
}
