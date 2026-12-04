package access

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The notices of the owner's actions (store/user_owner.go) written through the real calls: each path of the owner writes its one
// row, what the person does on their own page writes none, a person with no chat gets none.

// noticeDedupes are the dedupe keys of the kind's rows, sorted.
func (e *env) noticeDedupes(kind string) []string {
	e.t.Helper()
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT dedupe FROM user_notice WHERE kind = ? ORDER BY dedupe`, kind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (e *env) chat(user string) {
	e.t.Helper()
	e.sql(`INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at) VALUES (?, ?, ?, x'01', 'en', ?)`,
		"utc_"+user, user, []byte("mac-"+user), e.clock.Add(-48*time.Hour).Unix())
}

func TestOwnerNoticeLinkRotated(t *testing.T) {
	f := newFixture(t)
	e := f.e
	chatty := e.userBare("chatty", f.group, nil).User.Id
	bare := e.userBare("bare", f.group, nil).User.Id
	e.chat(chatty)
	rotate := func(user string) {
		t.Helper()
		must(e.s.GetSubscriptionLink(e.ctx, req(&adminv1.GetSubscriptionLinkRequest{UserId: user, Rotate: true})))
	}
	must(e.s.GetSubscriptionLink(e.ctx, req(&adminv1.GetSubscriptionLinkRequest{UserId: chatty}))) // reading the link tells no one
	if got := e.noticeDedupes("link_rotated"); len(got) != 0 {
		t.Fatalf("a read wrote %q", got)
	}
	rotate(chatty)
	rotate(bare)
	if got := e.noticeDedupes("link_rotated"); len(got) != 1 || !strings.HasPrefix(got[0], "link_rotated:"+chatty+":") {
		t.Fatalf("rows %q", got)
	}
	rotate(chatty)
	if got := e.noticeDedupes("link_rotated"); len(got) != 2 {
		t.Errorf("a second rotation: %q", got)
	}
}

func TestOwnerNoticeDeviceRemoved(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	e.chat(f.user)
	own := f.add(f.user, "mine").Device
	owners := f.add(f.user, "owners").Device
	// the person removes a device on their own page: no row
	if err := e.s.RevokeOwnDevice(e.ctx, "user:"+f.user, f.user, own.Id); err != nil {
		t.Fatal(err)
	}
	if got := e.noticeDedupes("device_removed"); len(got) != 0 {
		t.Fatalf("the person's own removal wrote %q", got)
	}
	// the owner removes one (the admin panel; MCP's device_revoke is this call): one row, with the type and no name
	must(e.s.RevokeDevice(e.ctx, req(&adminv1.RevokeDeviceRequest{DeviceId: owners.Id})))
	if got, want := e.noticeDedupes("device_removed"), []string{"device_removed:" + owners.Id}; !reflect.DeepEqual(got, want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	var params string
	e.st.R.QueryRowContext(e.ctx, `SELECT params_json FROM user_notice WHERE kind = 'device_removed'`).Scan(&params)
	if !strings.Contains(params, `"platform":"ios"`) || !strings.Contains(params, `"name":""`) || strings.Contains(params, "owners") {
		t.Errorf("params = %s", params)
	}
}

func TestOwnerNoticeTelegramKey(t *testing.T) {
	f := newTGFix(t)
	alice := f.person("alice", true)
	bob := f.person("bob", true)
	f.chat(alice.Id)
	for _, u := range []string{alice.Id, bob.Id} {
		must(f.s.IssueTelegramKey(f.ctx, req(&adminv1.IssueTelegramKeyRequest{UserId: u})))
	}
	if got := f.noticeDedupes("tg_key_changed"); len(got) != 0 {
		t.Fatalf("issuing wrote %q", got)
	}
	must(f.s.RotateTelegramKey(f.ctx, req(&adminv1.RotateTelegramKeyRequest{UserId: alice.Id})))
	must(f.s.RotateTelegramKey(f.ctx, req(&adminv1.RotateTelegramKeyRequest{UserId: bob.Id}))) // no chat
	if got := f.noticeDedupes("tg_key_changed"); len(got) != 1 {
		t.Fatalf("after a rotation: %q", got)
	}
	// revoking the key, and turning the Telegram app off (which takes the key back): one row each
	must(f.s.RevokeTelegramKey(f.ctx, req(&adminv1.RevokeTelegramKeyRequest{UserId: alice.Id})))
	if got := f.noticeDedupes("tg_key_changed"); len(got) != 2 {
		t.Fatalf("after a revoke: %q", got)
	}
	must(f.s.IssueTelegramKey(f.ctx, req(&adminv1.IssueTelegramKeyRequest{UserId: alice.Id})))
	f.clock = f.clock.Add(time.Minute)
	if err := f.apps(alice, true, true, false); err != nil {
		t.Fatal(err)
	}
	if got := f.noticeDedupes("tg_key_changed"); len(got) != 3 {
		t.Fatalf("after the app was turned off: %q", got)
	}
}

// A critical change of an AmneziaWG profile makes the keys stale: the producer finds them, once per person and profile.
func TestOwnerNoticeAWGReconfigFromAProfileChange(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	bob := e.user("bob", f.group, amnOnly()).User
	e.chat(f.user)
	f.add(f.user, "a")
	f.add(f.user, "a2")
	f.add(bob.Id, "b")
	plan := map[string]store.UserNoticeKindSettings{}
	plan["awg_reconfig"], _ = store.ResolveUserNoticeKind("awg_reconfig", nil, nil)
	produce := func() int64 {
		t.Helper()
		got, err := e.st.ProduceUserStatusNotices(e.ctx, e.clock, 100, plan)
		if err != nil {
			t.Fatal(err)
		}
		return got["awg_reconfig"]
	}
	if n := produce(); n != 0 {
		t.Fatalf("keys that are up to date made %d rows", n)
	}
	e.clock = e.clock.Add(time.Minute)
	ver := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: f.profile}))).Msg.Profile.Version
	s1 := 30
	if e.profileSettings(f.profile).Obfuscation.S1 == s1 {
		s1 = 31
	}
	crit := fmt.Sprintf(`{"obfuscation":{"s1":%d}}`, s1)
	must(e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: f.profile, ExpectedVersion: ver, SettingsJson: &crit})))
	e.clock = e.clock.Add(time.Minute)
	if n := produce(); n != 1 { // alice has two stale keys and a chat, bob has no chat
		t.Fatalf("after a critical change: %d rows", n)
	}
	if got := e.noticeDedupes("awg_reconfig"); len(got) != 1 || got[0] != fmt.Sprintf("awg_reconfig:%s:%s:1", f.user, f.profile) {
		t.Fatalf("rows %q", got)
	}
	if n := produce(); n != 0 {
		t.Errorf("a repeat made %d rows", n)
	}
}
