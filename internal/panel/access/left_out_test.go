package access

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

func (e *env) deviceOf(userID string, hint DeviceHint) *adminv1.Device {
	e.t.Helper()
	id := ""
	if err := e.st.R.QueryRow(`SELECT id FROM device WHERE user_id = ? AND hwid_hash IS ? AND kind = 'link' AND revoked_at IS NULL`, userID, hwidOf(userID, hint)).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	for _, d := range must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: userID}))).Msg.Devices {
		if d.Id == id {
			return d
		}
	}
	e.t.Fatalf("device %s is not on the card", id)
	return nil
}

func leftOutOf(d *adminv1.Device) string {
	var out []string
	for _, l := range d.LeftOut {
		out = append(out, l.NodeName+"/"+l.ProfileName+":"+l.Note)
	}
	slices.Sort(out)
	s := strings.Join(out, " ")
	if d.LeftOutAll {
		s += " all"
	}
	return s
}

// For every profile kind and format: the servers the card calls left out and the servers of the real subscription are together
// all the servers of the person, and none is in both.
func TestLeftOutAgreesWithTheRealSubscription(t *testing.T) {
	e := newEnv(t)
	e.syncAfterResponse()
	e.node("nod_de1", "de1", "de1.example.com", "active")
	var ids []string
	for i, c := range formatMatrix {
		if c.protocol == "awg" {
			continue
		}
		p := must(e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Protocol: c.protocol, Name: fmt.Sprintf("p%d", i), SettingsJson: c.settings}))).Msg.Profile
		node := fmt.Sprintf("nod_%d", i) // a node each: no quarrel over ports
		e.node(node, fmt.Sprintf("n%d", i), fmt.Sprintf("n%d.example.com", i), "active")
		in := e.inbound(p.Id, node)
		if strings.Contains(c.settings, "self_signed") {
			e.sql(`UPDATE inbound SET cert_pin_sha256 = ? WHERE id = ?`, strings.Repeat("cd", 32), in.Id)
		}
		ids = append(ids, p.Id)
	}
	u := e.user("alice", e.group("g", ids...), nil).User
	token := e.tokenOf(u.Id)
	some := 0
	for _, f := range profileFormatOrder {
		v := fetchAs(e, token, phone(), f.render)
		d := e.deviceOf(u.Id, phone())
		if d.SubFormat != f.api {
			t.Errorf("%s: the card says format %v", f.render, d.SubFormat)
		}
		if len(v.Servers)+len(d.LeftOut) != len(ids) || d.LeftOutAll {
			t.Errorf("%s: %d servers in the subscription, %d left out, want %d together (all=%v)", f.render, len(v.Servers), len(d.LeftOut), len(ids), d.LeftOutAll)
		}
		some += len(d.LeftOut)
	}
	if some == 0 {
		t.Error("no format left anything out: the test checks nothing")
	}
}

// The count is by server, not by profile: of one profile, the node with a self-signed certificate is left out and a server that
// no format can give yet (its pin unknown), is switched off or has no way in is not counted at all.
func TestLeftOutCountsServersOfThePerson(t *testing.T) {
	e := newEnv(t)
	e.syncAfterResponse()
	for _, n := range []string{"de1", "nl1", "fi1", "est1"} {
		e.node("nod_"+n, n, n+".example.com", "active")
	}
	self := e.profile("self", `{"tls_mode":"self_signed"}`)
	good := must(e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Protocol: "vless", Name: "good",
		SettingsJson: `{"transport":"tcp","reality":{"target":"www.example.org:443"}}`}))).Msg.Profile
	hidden := e.vlessProfile("hidden") // XHTTP, not given to alice
	pinned, second, unpinned := e.inbound(self.Id, "nod_de1"), e.inbound(self.Id, "nod_est1"), e.inbound(self.Id, "nod_nl1")
	e.inbound(good.Id, "nod_fi1")
	e.inbound(hidden.Id, "nod_est1")
	for _, id := range []string{pinned.Id, second.Id} {
		e.sql(`UPDATE inbound SET cert_pin_sha256 = ? WHERE id = ?`, strings.Repeat("cd", 32), id)
	}
	e.group("other", hidden.Id)
	u := e.user("alice", e.group("g", self.Id, good.Id), nil).User
	token := e.tokenOf(u.Id)
	check := func(step, want string) {
		t.Helper()
		if got := leftOutOf(e.deviceOf(u.Id, phone())); got != want {
			t.Errorf("%s: left out %q, want %q", step, got, want)
		}
	}
	fetchAs(e, token, phone(), plugin.FormatSingbox)
	check("unpinned nl1 is in no format", "de1/self:self_signed est1/self:self_signed")
	e.sql(`UPDATE inbound SET cert_pin_sha256 = ? WHERE id = ?`, strings.Repeat("ab", 32), unpinned.Id)
	check("nl1 has reported its pin", "de1/self:self_signed est1/self:self_signed nl1/self:self_signed")
	e.sql(`UPDATE inbound SET enabled = 0 WHERE id = ?`, unpinned.Id)
	check("nl1 is off", "de1/self:self_signed est1/self:self_signed")
	e.sql(`UPDATE inbound SET direct_in_subscriptions = 0 WHERE id = ?`, second.Id)
	check("est1 has no way in", "de1/self:self_signed")
	e.sql(`UPDATE inbound SET enabled = 0 WHERE profile_id = ?`, good.Id)
	check("nothing else is left", "de1/self:self_signed all")

	// A person without access has no servers for another reason.
	e.sql(`UPDATE user SET disabled = 1 WHERE id = ?`, u.Id)
	if d := e.deviceOf(u.Id, phone()); d.SubFormat != 0 || len(d.LeftOut) != 0 || d.LeftOutAll {
		t.Errorf("a disabled person: %v %q", d.SubFormat, leftOutOf(d))
	}
}

// The shared place and an enrolled Mistgate app never get the line, whatever they fetched.
func TestLeftOutIsForAppsWithAFormatOfTheirOwn(t *testing.T) {
	e := newEnv(t)
	e.syncAfterResponse()
	e.node("nod_de1", "de1", "de1.example.com", "active")
	p := e.vlessProfile("web")
	e.inbound(p.Id, "nod_de1")
	u := e.user("alice", e.group("g", p.Id), nil).User
	token := e.tokenOf(u.Id)
	fetchAs(e, token, phone(), plugin.FormatSingbox)
	if got := leftOutOf(e.deviceOf(u.Id, phone())); got != "de1/web:xhttp all" {
		t.Fatalf("the phone: %q", got)
	}
	fetchAs(e, token, DeviceHint{}, plugin.FormatSingbox)
	e.clock = e.clock.Add(2 * time.Hour)
	fetchAs(e, token, DeviceHint{}, plugin.FormatSingbox)
	if d := e.deviceOf(u.Id, DeviceHint{}); d.SubFormat != 0 || len(d.LeftOut) != 0 {
		t.Errorf("the shared place: %v %q", d.SubFormat, leftOutOf(d))
	}
	if n := e.count(`SELECT count(*) FROM device WHERE hwid_hash IS NULL AND sub_format <> ''`); n != 0 {
		t.Error("the shared place remembers a format")
	}
	e.sql(`UPDATE device SET key_hash = zeroblob(32), enrol_token_hash = zeroblob(32) WHERE hwid_hash IS NOT NULL`)
	if d := e.deviceOf(u.Id, phone()); d.SubFormat != 0 || len(d.LeftOut) != 0 {
		t.Errorf("an enrolled app: %v %q", d.SubFormat, leftOutOf(d))
	}
}

// AmneziaWG is left out of the link list, unless the owner took it off the link: then it is no loss.
func TestLeftOutAWGFollowsTheLinkSwitch(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	e.syncAfterResponse()
	e.sql(`UPDATE user SET app_happ = 1 WHERE id = ?`, f.user)
	fetchAs(e, e.tokenOf(f.user), phone(), plugin.FormatURIList)
	d := e.deviceOf(f.user, phone())
	if len(d.LeftOut) != 1 || d.LeftOut[0].Note != "awg" || !d.LeftOutAll {
		t.Fatalf("with AmneziaWG on the link: %q", leftOutOf(d))
	}
	if err := e.st.SetSettings(e.ctx, map[string]string{subsettings.Key: `{"link_awg":false}`}); err != nil {
		t.Fatal(err)
	}
	if d := e.deviceOf(f.user, phone()); len(d.LeftOut) != 0 || d.LeftOutAll {
		t.Errorf("with AmneziaWG off the link: %q", leftOutOf(d))
	}
	// Settings that cannot be read cost the card this list, not the card.
	if err := e.st.SetSettings(e.ctx, map[string]string{subsettings.Key: `{`}); err != nil {
		t.Fatal(err)
	}
	if d := e.deviceOf(f.user, phone()); d.SubFormat != adminv1.SubFormat_SUB_FORMAT_BASE64_URIS || len(d.LeftOut) != 0 || d.LeftOutAll {
		t.Errorf("with unreadable settings: %v %q", d.SubFormat, leftOutOf(d))
	}
}

// The format is written with the device, again only when it changes or with the hourly touch, and never by a page view.
func TestFetchRemembersTheFormat(t *testing.T) {
	f := newFixture(t)
	e := f.e
	u := e.userBare("alice", f.group, nil).User
	token := e.tokenOf(u.Id)
	touches := make(chan bool, 4)
	e.s.SetTouchHookForTest(func(started bool) { touches <- started })
	stored := func() (format string, seen int64) {
		t.Helper()
		if err := e.st.R.QueryRow(`SELECT sub_format, last_seen_at FROM device WHERE user_id = ? AND hwid_hash IS NOT NULL`, u.Id).Scan(&format, &seen); err != nil {
			t.Fatal(err)
		}
		return
	}
	born := e.clock.Unix()
	fetchAs(e, token, phone(), plugin.FormatURIList)
	assertNoTouchStarted(t, touches)
	if format, _ := stored(); format != string(plugin.FormatURIList) {
		t.Fatalf("a new device has format %q", format)
	}
	// The first HWID of a person takes the shared device over, with its own format.
	bob := e.userBare("bob", f.group, nil).User
	fetchAs(e, e.tokenOf(bob.Id), DeviceHint{}, plugin.FormatURIList)
	fetchAs(e, e.tokenOf(bob.Id), phone(), plugin.FormatXrayJSON)
	assertNoTouchStarted(t, touches)
	if n := e.count(`SELECT count(*) FROM device WHERE user_id = ? AND hwid_hash IS NOT NULL AND sub_format = 'xray-json'`, bob.Id); n != 1 {
		t.Fatal("the device taken over does not have the format of its first fetch")
	}
	e.clock = e.clock.Add(time.Minute)
	fetchAs(e, token, phone(), plugin.FormatURIList)
	assertNoTouchStarted(t, touches)

	fetchAs(e, token, phone(), plugin.FormatSingbox) // within the hour, but another format
	waitTouchEvent(t, touches, true)
	waitTouchEvent(t, touches, false)
	if format, seen := stored(); format != string(plugin.FormatSingbox) || seen != born { // the time waits for its hour
		t.Fatalf("after a change: %q at +%d s", format, seen-born)
	}
	fetchAs(e, token, phone(), plugin.FormatSingbox)
	assertNoTouchStarted(t, touches)
	must(e.s.SubscriptionWith(e.ctx, token, SubOptions{Device: phone(), Format: plugin.FormatMihomo, NoTouch: true}))
	assertNoTouchStarted(t, touches)
	if format, _ := stored(); format != string(plugin.FormatSingbox) {
		t.Errorf("a view that touches nothing wrote %q", format)
	}
}

// A server that is given only through an entry node is still one server of the person, and stops being one when the relay goes off.
func TestLeftOutCountsAServerBehindARelayOnce(t *testing.T) {
	f := newTwinFix(t)
	f.syncAfterResponse()
	p := f.vlessWith("web", `{"reality":{"target":"www.example.org:443"}}`)
	exit := f.inbound(p.Id, "nod_de1")
	r := must(f.create(exit.Id, "nod_fi1", 8443))
	f.switchOn(r.Id)
	u := f.user("alice", f.group("g2", p.Id), nil).User
	fetchAs(f.env, f.tokenOf(u.Id), phone(), plugin.FormatSingbox)
	for _, direct := range []int{1, 0} {
		f.sql(`UPDATE inbound SET direct_in_subscriptions = ? WHERE id = ?`, direct, exit.Id)
		if got := leftOutOf(f.deviceOf(u.Id, phone())); got != "de1/web:xhttp all" {
			t.Errorf("direct=%d: left out %q", direct, got)
		}
	}
	f.sql(`UPDATE relay SET enabled = 0 WHERE id = ?`, r.Id)
	if got := leftOutOf(f.deviceOf(u.Id, phone())); got != "" {
		t.Errorf("no way in: left out %q", got)
	}
}

// Telegram has links of its own: its proxy is not a server the subscription could carry.
func TestLeftOutSkipsTelegram(t *testing.T) {
	f := newTGFix(t)
	f.syncAfterResponse()
	u := f.person("alice", true)
	for _, format := range []plugin.ClientFormat{plugin.FormatURIList, plugin.FormatSingbox} {
		fetchAs(f.env, f.tokens["alice"], phone(), format)
		if d := f.deviceOf(u.Id, phone()); d.SubFormat == 0 || len(d.LeftOut) != 0 {
			t.Errorf("%s: format %v, left out %q", format, d.SubFormat, leftOutOf(d))
		}
	}
}
