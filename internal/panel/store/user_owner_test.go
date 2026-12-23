//go:build !js

package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// ownerWorld is a store with people who have a Telegram chat (usr_a, usr_b), one who has none (usr_nochat) and one who switched the
// kinds off for themselves (usr_off).
func ownerWorld(t *testing.T) *Store {
	t.Helper()
	s := openStatus(t, "usr_a", "usr_b", "usr_nochat", "usr_off")
	for _, u := range []string{"usr_a", "usr_b", "usr_off"} {
		linkChatAt(t, s, u, nowU()-10*day)
	}
	execT(t, s, `INSERT INTO user_notify_override (user_id, key, value_json) VALUES ('usr_off', 'notice_off', '["link_rotated","device_removed","tg_key_changed"]')`)
	return s
}

// noticeKeys are the dedupe keys of a kind's rows.
func noticeKeys(t *testing.T, s *Store, kind string) []string {
	t.Helper()
	return keys(t, s, kind)
}

func setKind(t *testing.T, s *Store, kind, json string) {
	t.Helper()
	if err := s.SetUserNotifySetting(context.Background(), UserNoticeSettingPrefix+kind, json); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerLinkRotated(t *testing.T) {
	ctx := context.Background()
	s := ownerWorld(t)
	a := s.Access()
	now := userNotifyNow

	// the owner's rotation: the new token and one row, in the batch
	if err := a.SetSubToken(ctx, "usr_a", []byte("hash-a-2-000000000000000000000000"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	if got, want := noticeKeys(t, s, "link_rotated"), []string{"link_rotated:usr_a:686173682d612d32"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	n := noticeRow(t, s, mustID(t, s, "link_rotated"))
	if !n.Loud || n.Channels != UserNoticeTelegram || n.Approval != UserNoticeApprovalNone || n.ParamsJSON != "{}" || !n.DueAt.Equal(now) || n.UserID != "usr_a" {
		t.Errorf("row = %+v", n)
	}
	// a second rotation is a second event, the same token never two rows
	if err := a.SetSubToken(ctx, "usr_a", []byte("hash-a-3-000000000000000000000000"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	if len(noticeKeys(t, s, "link_rotated")) != 2 {
		t.Fatalf("two rotations: %q", noticeKeys(t, s, "link_rotated"))
	}
	// no chat, and a person who switched the kind off: the link changes, no row
	for _, u := range []string{"usr_nochat", "usr_off"} {
		if err := a.SetSubToken(ctx, u, []byte("hash-"+u+"-0000000000000000000000"), []byte{1}, now); err != nil {
			t.Fatal(err)
		}
	}
	if len(noticeKeys(t, s, "link_rotated")) != 2 {
		t.Errorf("a person with no chat or with the kind off got a row: %q", noticeKeys(t, s, "link_rotated"))
	}
	// the change did not happen (the hash is another person's): no row
	before := len(noticeKeys(t, s, ""))
	if err := a.SetSubToken(ctx, "usr_b", []byte("hash-a-3-000000000000000000000000"), []byte{1}, now); err == nil {
		t.Fatal("a token hash that is taken was accepted")
	}
	if err := a.SetSubToken(ctx, "usr_gone", []byte("hash-g-0000000000000000000000000"), []byte{1}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if got := len(noticeKeys(t, s, "")); got != before {
		t.Errorf("a rotation that failed left %d new rows", got-before)
	}
	// ask makes a draft, off makes nothing
	setKind(t, s, "link_rotated", `{"mode":"ask","loud":false}`)
	if err := a.SetSubToken(ctx, "usr_b", []byte("hash-b-2-000000000000000000000000"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	var approval string
	var loud int
	if err := s.R.QueryRowContext(ctx, `SELECT approval, loud FROM user_notice WHERE user_id = 'usr_b' AND kind = 'link_rotated'`).Scan(&approval, &loud); err != nil ||
		approval != UserNoticeApprovalPending || loud != 0 {
		t.Errorf("ask: %q %d %v", approval, loud, err)
	}
	setKind(t, s, "link_rotated", `{"mode":"off"}`)
	if err := a.SetSubToken(ctx, "usr_b", []byte("hash-b-3-000000000000000000000000"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	if len(noticeKeys(t, s, "link_rotated")) != 3 {
		t.Errorf("off: %q", noticeKeys(t, s, "link_rotated"))
	}
	setKind(t, s, "link_rotated", `{"channels":2}`) // the app only: nothing for Telegram
	if err := a.SetSubToken(ctx, "usr_b", []byte("hash-b-4-000000000000000000000000"), []byte{1}, now); err != nil {
		t.Fatal(err)
	}
	if len(noticeKeys(t, s, "link_rotated")) != 3 {
		t.Errorf("app only: %q", noticeKeys(t, s, "link_rotated"))
	}
}

func mustID(t *testing.T, s *Store, kind string) string {
	t.Helper()
	var id string
	if err := s.R.QueryRowContext(context.Background(), `SELECT id FROM user_notice WHERE kind = ? ORDER BY created_at, id LIMIT 1`, kind).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// ownerDevice inserts a live device of a person.
func ownerDevice(t *testing.T, s *Store, id, user, kind, platform, model string, seen, connected int64, hwid bool) {
	t.Helper()
	var h any
	if hwid {
		h = []byte("hwid-" + id)
	}
	execT(t, s, `INSERT INTO device (id, user_id, hwid_hash, kind, platform, model, first_seen_at, last_seen_at, last_connected_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, 1)`, id, user, h, kind, platform, model, seen, connected)
}

func TestOwnerDeviceRemoved(t *testing.T) {
	ctx := context.Background()
	s := ownerWorld(t)
	a := s.Access()
	now := userNotifyNow
	seen, connected := nowU()-5*day, nowU()-2*day
	ownerDevice(t, s, "dev_phone", "usr_a", "link", "ios", "iPhone Alice", seen, connected, true)
	ownerDevice(t, s, "dev_pad", "usr_a", "link", "ios", "iPad Alice", seen, 0, true)
	ownerDevice(t, s, "dev_blocked", "usr_a", "link", "android", "Pixel", seen, 0, true)
	ownerDevice(t, s, "dev_own", "usr_a", "link", "windows", "PC", seen, 0, true)
	ownerDevice(t, s, "dev_nochat", "usr_nochat", "link", "ios", "x", seen, 0, true)
	ownerDevice(t, s, "dev_off", "usr_off", "link", "ios", "x", seen, 0, true)

	if uid, err := a.RevokeDeviceByOwner(ctx, "dev_phone", now); err != nil || uid != "usr_a" {
		t.Fatalf("revoke: %q %v", uid, err)
	}
	if got, want := noticeKeys(t, s, "device_removed"), []string{"device_removed:dev_phone"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	n := noticeRow(t, s, mustID(t, s, "device_removed"))
	// the type and the last time the device was seen (the later of the fetch and the connection), no name by default
	if want := fmt.Sprintf(`{"platform":"ios","pad":0,"last":%d,"name":""}`, connected); n.ParamsJSON != want || !n.Loud || n.Channels != UserNoticeTelegram {
		t.Errorf("row = %+v, want params %s", n, want)
	}
	// a device that is gone is not removed twice, and the failed call leaves nothing
	if _, err := a.RevokeDeviceByOwner(ctx, "dev_phone", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("again: %v", err)
	}
	// the person's own removal, and the panel's, tell no one
	if _, err := a.RevokeDevice(ctx, "dev_own", now); err != nil {
		t.Fatal(err)
	}
	// blocking is the owner's too
	if uid, err := a.BlockDevice(ctx, "dev_blocked", now); err != nil || uid != "usr_a" {
		t.Fatalf("block: %q %v", uid, err)
	}
	// no chat, kind switched off by the person
	for _, d := range []string{"dev_nochat", "dev_off"} {
		if _, err := a.RevokeDeviceByOwner(ctx, d, now); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := noticeKeys(t, s, "device_removed"), []string{"device_removed:dev_blocked", "device_removed:dev_phone"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	// the name goes in only when the owner switched it on, and an iPad is told from an iPhone
	setKind(t, s, "device_removed", `{"device_name":true}`)
	if _, err := a.RevokeDeviceByOwner(ctx, "dev_pad", now); err != nil {
		t.Fatal(err)
	}
	var params string
	if err := s.R.QueryRowContext(ctx, `SELECT params_json FROM user_notice WHERE dedupe = 'device_removed:dev_pad'`).Scan(&params); err != nil ||
		params != fmt.Sprintf(`{"platform":"ios","pad":1,"last":%d,"name":"iPad Alice"}`, seen) {
		t.Errorf("named: %s %v", params, err)
	}
	// a plain WireGuard key is named by its type alone: the label is the owner's, and the person's page does not show the key
	for id, version := range map[string]string{"dev_wg": "wg", "dev_awg": "3.1"} {
		ownerDevice(t, s, id, "usr_b", "key", "router", "NAS of the office", seen, 0, true)
		execT(t, s, `INSERT INTO profile (id, protocol, name, settings_json, created_at, updated_at) VALUES (?, 'awg', ?, json_object('version', ?), 1, 1)`, "prf_"+id, id, version)
		execT(t, s, `INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, config_epoch, created_at)
			VALUES (?, ?, 'usr_b', 'awg', ?, '', x'01', '{}', 0, 1)`, "crd_"+id, id, "prf_"+id)
		if _, err := a.RevokeDeviceByOwner(ctx, id, now); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"platform":"router","pad":0,"last":%d,"name":"%s"}`, seen, map[string]string{"3.1": "NAS of the office"}[version])
		if err := s.R.QueryRowContext(ctx, `SELECT params_json FROM user_notice WHERE dedupe = ?`, "device_removed:"+id).Scan(&params); err != nil || params != want {
			t.Errorf("%s: %s %v, want %s", version, params, err, want)
		}
	}
	// "device_name" belongs to this kind only
	if set, _ := ResolveUserNoticeKind("link_rotated", map[string]string{"notice.link_rotated": `{"device_name":true}`}, nil); set.DeviceName {
		t.Error("device_name is on for another kind")
	}
	// off and ask
	ownerDevice(t, s, "dev_ask", "usr_b", "link", "ios", "x", seen, 0, true)
	ownerDevice(t, s, "dev_off2", "usr_b", "key", "ios", "x", seen, 0, true)
	setKind(t, s, "device_removed", `{"mode":"ask"}`)
	if _, err := a.RevokeDeviceByOwner(ctx, "dev_ask", now); err != nil {
		t.Fatal(err)
	}
	var approval string
	if err := s.R.QueryRowContext(ctx, `SELECT approval FROM user_notice WHERE dedupe = 'device_removed:dev_ask'`).Scan(&approval); err != nil || approval != UserNoticeApprovalPending {
		t.Errorf("ask: %q %v", approval, err)
	}
	setKind(t, s, "device_removed", `{"mode":"off"}`)
	if _, err := a.RevokeDeviceByOwner(ctx, "dev_off2", now); err != nil {
		t.Fatal(err)
	}
	if len(noticeKeys(t, s, "device_removed")) != 6 {
		t.Errorf("off: %q", noticeKeys(t, s, "device_removed"))
	}
}

func TestOwnerTelegramKey(t *testing.T) {
	ctx := context.Background()
	s := ownerWorld(t)
	a := s.Access()
	now := userNotifyNow
	add := func(user, dev, cred string) {
		t.Helper()
		err := a.AddTelegramKey(ctx, TelegramKeyAdd{
			Device: AccessDevice{ID: dev, UserID: user, Platform: "other", Model: "Telegram proxy", Client: "telegram"},
			Cred:   AccessCred{ID: cred, Protocol: TelegramProtocol, SecretEnc: []byte{1}, DataJSON: "{}"},
		}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	add("usr_a", "dev_tga", "crd_tga")
	add("usr_nochat", "dev_tgn", "crd_tgn")
	// issuing a key tells no one; a new key in its place does
	if len(noticeKeys(t, s, "tg_key_changed")) != 0 {
		t.Fatalf("issue wrote a row: %q", noticeKeys(t, s, "tg_key_changed"))
	}
	if _, err := a.RotateTelegramKey(ctx, "usr_a", AccessCred{ID: "crd_tga2", Protocol: TelegramProtocol, SecretEnc: []byte{2}, DataJSON: "{}"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RotateTelegramKey(ctx, "usr_nochat", AccessCred{ID: "crd_tgn2", Protocol: TelegramProtocol, SecretEnc: []byte{2}, DataJSON: "{}"}, now); err != nil {
		t.Fatal(err)
	}
	if got, want := noticeKeys(t, s, "tg_key_changed"), []string{"tg_key_changed:crd_tga2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	n := noticeRow(t, s, mustID(t, s, "tg_key_changed"))
	if n.Loud || n.Channels != UserNoticeTelegram || n.ParamsJSON != "{}" {
		t.Errorf("row = %+v", n)
	}
	// a key that is not there is not rotated, and leaves no row
	if _, err := a.RotateTelegramKey(ctx, "usr_b", AccessCred{ID: "crd_none", Protocol: TelegramProtocol, SecretEnc: []byte{2}, DataJSON: "{}"}, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no key: %v", err)
	}
	// revoking is the other half of "changed or revoked"
	if had, err := a.RevokeTelegramKey(ctx, "usr_a", now.Add(time.Minute)); err != nil || !had {
		t.Fatalf("revoke: %v %v", had, err)
	}
	if had, err := a.RevokeTelegramKey(ctx, "usr_nochat", now); err != nil || !had {
		t.Fatalf("revoke: %v %v", had, err)
	}
	if got := noticeKeys(t, s, "tg_key_changed"); len(got) != 2 || got[0] != "tg_key_changed:crd_tga2" || got[1] != fmt.Sprintf("tg_key_changed:dev_tga:%d", now.Add(time.Minute).Unix()) {
		t.Fatalf("rows %q", got)
	}
	if had, err := a.RevokeTelegramKey(ctx, "usr_a", now); err != nil || had {
		t.Fatalf("revoke again: %v %v", had, err)
	}
	if len(noticeKeys(t, s, "tg_key_changed")) != 2 {
		t.Errorf("a second revoke wrote a row: %q", noticeKeys(t, s, "tg_key_changed"))
	}
}

// awgFixture is a profile and an AmneziaWG key of a person; the profile's epoch is 1 and the key was made for epoch keyEpoch.
func awgFixture(t *testing.T, s *Store, user, profile, dev string, idx int, keyEpoch, updatedAt int64) {
	t.Helper()
	if profile != "" {
		execT(t, s, `INSERT OR IGNORE INTO profile (id, protocol, name, settings_json, version, created_at, updated_at) VALUES (?, 'awg', ?, '{}', 1, 1, ?)`, profile, profile, updatedAt)
		execT(t, s, `UPDATE profile SET critical_epoch = 1, updated_at = ? WHERE id = ?`, updatedAt, profile)
	}
	ownerDevice(t, s, dev, user, "key", "ios", "key "+dev, 1, 0, true)
	execT(t, s, `INSERT INTO device_credential (id, device_id, user_id, protocol, profile_id, path, secret_enc, data_json, config_epoch, created_at)
		VALUES ('crd_'||?, ?, ?, 'awg', ?, '', x'01', '{}', ?, 1)`, dev, dev, user, profile, keyEpoch)
	execT(t, s, `INSERT INTO awg_peer (credential_id, profile_id, idx, public_key, created_at) VALUES ('crd_'||?, ?, ?, ?, 1)`, dev, profile, idx, "pub_"+dev)
}

func TestAWGReconfigProducer(t *testing.T) {
	ctx := context.Background()
	s := openStatus(t, "usr_a", "usr_b", "usr_nochat", "usr_off", "usr_old", "usr_ok")
	for _, u := range []string{"usr_a", "usr_b", "usr_off", "usr_old", "usr_ok"} {
		linkChatAt(t, s, u, nowU()-10*day)
	}
	execT(t, s, `INSERT INTO user_notify_override (user_id, key, value_json) VALUES ('usr_off', 'notice_off', '["awg_reconfig"]')`)
	recent := nowU() - 3600
	// usr_a has two stale keys of one profile: one row; usr_b's key follows another profile that changed a month ago; usr_ok's key is
	// up to date; usr_old's profile changed before they linked a chat
	awgFixture(t, s, "usr_a", "prf_a", "dev_a1", 2, 0, recent)
	awgFixture(t, s, "usr_a", "prf_a", "dev_a2", 3, 0, recent)
	awgFixture(t, s, "usr_b", "prf_old", "dev_b1", 4, 0, nowU()-30*day)
	awgFixture(t, s, "usr_nochat", "prf_a", "dev_n1", 5, 0, recent)
	awgFixture(t, s, "usr_off", "prf_a", "dev_o1", 6, 0, recent)
	awgFixture(t, s, "usr_ok", "prf_a", "dev_k1", 7, 1, recent)
	execT(t, s, `UPDATE user_telegram_chat SET linked_at = ? WHERE user_id = 'usr_old'`, nowU())
	awgFixture(t, s, "usr_old", "prf_a", "dev_old1", 8, 0, recent)

	plan := statusPlan(nil)
	if got := produce(t, s, nowU(), 100, plan); got["awg_reconfig"] != 1 {
		t.Fatalf("made %v", got)
	}
	if got, want := keys(t, s, "awg_reconfig"), []string{"awg_reconfig:usr_a:prf_a:1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	var loud, channels int64
	var params string
	if err := s.R.QueryRowContext(ctx, `SELECT loud, channels, params_json FROM user_notice WHERE kind = 'awg_reconfig'`).Scan(&loud, &channels, &params); err != nil ||
		loud != 1 || channels != UserNoticeTelegram || params != `{"profile":"prf_a","epoch":1}` {
		t.Errorf("row: %d %d %s %v", loud, channels, params, err)
	}
	// once: a repeat makes nothing
	if got := produce(t, s, nowU()+60, 100, plan); got["awg_reconfig"] != 0 {
		t.Errorf("repeat: %v", got)
	}
	execT(t, s, `UPDATE profile SET critical_epoch = 2, updated_at = ? WHERE id = 'prf_a'`, nowU()+90)
	// a new epoch is a new event: usr_a again, usr_ok (its key is behind now), and usr_old (the change is after they linked a chat)
	if got := produce(t, s, nowU()+120, 100, plan); got["awg_reconfig"] != 3 {
		t.Errorf("second epoch: %v", got)
	}
	// off
	plan["awg_reconfig"] = UserNoticeKindSettings{Mode: "off", Channels: 3}
	execT(t, s, `UPDATE profile SET critical_epoch = 3, updated_at = ? WHERE id = 'prf_a'`, nowU()+150)
	if got := produce(t, s, nowU()+180, 100, plan); len(got) != 5 {
		t.Errorf("off: %v", got)
	}
}

func TestUserOwnerProofOnSQLite(t *testing.T) { userOwnerProof(t, openTemp(t)) }
