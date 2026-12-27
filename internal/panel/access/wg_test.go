package access

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols/awg"
	"github.com/mistgate/mistgate/internal/plugin"
)

// wgTunnelName is what wg-quick and the official apps take for a tunnel's name, the file name without ".conf".
var wgTunnelName = regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}\.conf$`)

func TestWireGuardFileNames(t *testing.T) {
	used := map[string]bool{}
	for _, tc := range []struct{ head, node, suffix, want string }{
		{"mistgate", "-de", "", "mistgate-de.conf"},
		{"mistgate", "-de", "-ipv6", "mistgat-de-ipv6.conf"},
		{"mistgate", "-de", "-via-nl", "mistg-de-via-nl.conf"},
		{"mistgate", "-de-2", "-via-nl", "mis-de-2-via-nl.conf"},
		{"mistgate", "-de", "-via-nl", "mis-de-via-nl-2.conf"}, // the same path twice
		{"a-very-long-brand-name", "-de", "", "a-very-long-de.conf"},
		{"mistgate", "-frankfurt-am-main", "", "frankfurt-am-m.conf"},
		{"mistgate", "-frankfurt-am-main", "", "frankfurt-am-2.conf"},
		{"mistgate", "-frankfurt-am-main", "-ipv6", "frankfurt-ipv6.conf"},
		{"mistgate", "-frankfurt-am-main", "-via-entry", "fran-via-entry.conf"},
	} {
		got := wgFileName(tc.head, tc.node, tc.suffix, used)
		if got != tc.want || !wgTunnelName.MatchString(got) {
			t.Errorf("wgFileName(%q, %q, %q) = %q, want %q", tc.head, tc.node, tc.suffix, got, tc.want)
		}
	}
}

func TestWireGuardKeysAreTheOwners(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	// Two nodes of one country, an IPv6 entry and a relay: the longest file names there are.
	e.node("nod_de2", "de2", "de2.example.com", "active")
	e.sql(`UPDATE node SET country_code = 'DE' WHERE id IN (?, 'nod_de2')`, f.nodeID)
	e.sql(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, entryAddr, f.nodeID)
	e.sql(`INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at) VALUES ('nod_fi1', 'fi1', '198.51.100.21', 'FI', 'active', 'relay-forward/1', 2)`)

	p := e.awgProfile("router", `{"version":"wg"}`)
	in := e.inbound(p.Id, f.nodeID)
	e.inbound(p.Id, "nod_de2")
	e.sql(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, state, check_json, created_at, updated_at)
		VALUES ('rly_fi1', ?, 'nod_fi1', 'udp', 8443, 1, 'active', ?, 1, 1)`, in.Id, e.passingRelayJSON(in.Id, "udp", 8443))
	g := e.group("wg", p.Id)
	uid := e.user("router-owner", g, amnOnly()).User.Id
	token := e.tokenOf(uid)
	creds := func() int {
		return e.count(`SELECT count(*) FROM device_credential WHERE user_id = ? AND revoked_at IS NULL`, uid)
	}

	// No link format issues a key or lists the server, whatever the client claims to speak.
	fetchAll := func() {
		t.Helper()
		for _, format := range []plugin.ClientFormat{plugin.FormatURIList, plugin.FormatMihomo, plugin.FormatMistgate, plugin.FormatSingbox} {
			v := must(e.s.SubscriptionWith(e.ctx, token, SubOptions{Format: format, Capabilities: []string{"awg=wg"}}))
			if len(v.Lines) != 0 || len(v.Servers) != 0 || len(v.AWGProfiles) != 0 || len(v.Nodes) != 0 || v.AccessAmnezia {
				t.Errorf("%s: lines %d, profiles %+v, nodes %+v, amnezia %v", format, len(v.Lines), v.AWGProfiles, v.Nodes, v.AccessAmnezia)
			}
		}
	}
	fetchAll()
	if n := creds(); n != 0 {
		t.Fatalf("a fetch of the link issued %d WireGuard keys", n)
	}

	// The person's own calls do not find the profile.
	by := "user:" + uid
	_, _, err := e.s.AddAWGDevice(e.ctx, by, uid, p.Id, "linux", "mine")
	wantCode(t, err, connect.CodeNotFound)

	// The owner gives a key: a .conf for every way in, nothing of AmneziaWG in it, names a WireGuard app accepts.
	dev, configs, err := e.s.AddAWGDevice(e.ctx, "admin", uid, p.Id, "linux", "router")
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 4 {
		t.Fatalf("configs = %d, want de, de IPv6, de through fi, de 2", len(configs))
	}
	files := map[string]bool{}
	var ipv6, relayed bool
	for _, c := range configs {
		ipv6, relayed = ipv6 || c.IPv6, relayed || c.ViaNodeID != ""
		if c.AWGVersion != awg.VersionWG || c.VPNKey != "" || len(c.MinClients) != 0 || contains(c.Warnings, "amnezia_desktop_mtu") {
			t.Errorf("config = %+v", c)
		}
		if !wgTunnelName.MatchString(c.ConfFilename) || files[c.ConfFilename] {
			t.Errorf("file name %q (of %v)", c.ConfFilename, files)
		}
		files[c.ConfFilename] = true
		for _, k := range []string{"Jc", "Jmin", "Jmax", "S1", "S4", "H1", "H4", "I1", "HeaderProtectionKey", "DisableCookies"} {
			if strings.Contains(c.Conf, "\n"+k+" =") {
				t.Errorf("%s: the .conf has %s", c.ConfFilename, k)
			}
		}
		if !strings.Contains(c.Conf, "PresharedKey = ") || !strings.Contains(c.Conf, "PersistentKeepalive = 25") {
			t.Errorf("conf:\n%s", c.Conf)
		}
	}
	if !ipv6 || !relayed {
		t.Errorf("configs = %+v", configs)
	}

	// The key counts in the person's limit and is theirs to fetch and rename, not to replace. Another person does not find it.
	held := creds()
	fetchAll()
	v := must(e.s.Subscription(e.ctx, token))
	if len(v.Devices) != 0 || v.DevicesUsed != 1 || len(v.WireGuard) != 1 || v.WireGuard[0] != (SubWireGuard{ID: dev.ID, Platform: "linux", Label: "router", Ready: true}) {
		t.Errorf("page: devices %+v, WireGuard %+v, used %d", v.Devices, v.WireGuard, v.DevicesUsed)
	}
	_, _, err = e.s.RotateDevice(e.ctx, by, uid, dev.ID)
	wantCode(t, err, connect.CodeNotFound)
	stranger := e.user("stranger", g, amnOnly()).User.Id
	_, _, err = e.s.DeviceConfigs(e.ctx, "user:"+stranger, stranger, dev.ID)
	wantCode(t, err, connect.CodeNotFound)
	_, err = e.s.RelabelDevice(e.ctx, stranger, dev.ID, "x")
	wantCode(t, err, connect.CodeNotFound)
	wantCode(t, e.s.RevokeOwnDevice(e.ctx, "user:"+stranger, stranger, dev.ID), connect.CodeNotFound)
	_, own, err := e.s.DeviceConfigs(e.ctx, by, uid, dev.ID)
	if err != nil || len(own) != 4 || own[0].Conf != configs[0].Conf || own[0].ConfFilename != configs[0].ConfFilename {
		t.Errorf("the person's files: %d, %v", len(own), err)
	}
	if d, err := e.s.RelabelDevice(e.ctx, uid, dev.ID, "home"); err != nil || d.Model != "home" {
		t.Errorf("rename: %+v %v", d, err)
	}
	if creds() != held {
		t.Errorf("keys %d -> %d", held, creds())
	}
	// The owner still can.
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: dev.ID})))
	must(e.s.RotateDeviceKeys(e.ctx, req(&adminv1.RotateDeviceKeysRequest{DeviceId: dev.ID})))
	must(e.s.RevokeDevice(e.ctx, req(&adminv1.RevokeDeviceRequest{DeviceId: dev.ID})))

	// The user's card: a WireGuard profile alone gives no access by the person's page.
	card := func() bool {
		return must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: uid}))).Msg.User.AccessAmnezia
	}
	if card() {
		t.Error("access_amnezia of a person with plain WireGuard alone")
	}
	other := e.awgProfile("phone", "")
	e.inbound(other.Id, f.nodeID)
	must(e.s.UpdateGroup(e.ctx, req(&adminv1.UpdateGroupRequest{GroupId: g, ProfileIds: &adminv1.ProfileIds{Values: []string{p.Id, other.Id}}})))
	if !card() {
		t.Error("no access_amnezia with an AmneziaWG profile beside it")
	}

	// The preview names it and says what it is instead of scoring it.
	prev := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: "awg", SettingsJson: `{"version":"wg"}`}))).Msg
	if len(prev.Errors) != 0 || prev.ClientLabel != "WireGuard · .conf" || prev.ObfuscationScore != nil || len(prev.Warnings) != 1 || prev.Warnings[0].Code != "wg_visible" || prev.Warnings[0].Message == "" ||
		!strings.Contains(prev.Summary, "WireGuard") || !strings.Contains(prev.ClientPreview, "[Interface]") || strings.Contains(prev.ClientPreview, "Jc =") {
		t.Errorf("preview = %+v", prev)
	}
	for _, format := range prev.Formats {
		if format.Ok {
			t.Errorf("format %v carries plain WireGuard", format.Format)
		}
	}
}

// peers are the credentials the node is to hold for a profile.
func (e *env) peers(nodeID, profileID string) []plugin.UserCred {
	e.t.Helper()
	for _, in := range must(e.s.Desired(e.ctx, nodeID)) {
		if in.Spec.ProfileID == profileID {
			return in.Creds
		}
	}
	return nil
}

// A plain WireGuard profile is never turned into AmneziaWG or made of it: a key a person made for themself would become a
// WireGuard key nobody gave them.
func TestWireGuardIsNeverConverted(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg"}`)
	refused := func(profileID, settings string) {
		t.Helper()
		before := e.settingsOf(profileID)
		version := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: profileID}))).Msg.Profile.Version
		for _, dry := range []bool{true, false} {
			_, err := e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: profileID, ExpectedVersion: version, SettingsJson: &settings, DryRun: dry}))
			wantCode(t, err, connect.CodeInvalidArgument)
			var ce *connect.Error
			if !asConnect(err, &ce) || len(ce.Details()) != 1 {
				t.Fatalf("dry %v: %v", dry, err)
			}
			detail := must(ce.Details()[0].Value())
			if fe, ok := detail.(*adminv1.FieldError); !ok || fe.Pointer != "/version" || fe.Code != "wg_convert" {
				t.Errorf("dry %v: %+v", dry, detail)
			}
		}
		if !jsonEqual(before, e.settingsOf(profileID)) {
			t.Error("a refused change was stored")
		}
	}
	// A bare version, and a whole neutral block: the form sends either.
	refused(f.profile, `{"version":"wg"}`)
	refused(f.profile, `{"version":"wg","obfuscation":{"jc":0,"jmin":0,"jmax":0,"s1":0,"s2":0,"s3":0,"s4":0,"h1":"1","h2":"2","h3":"3","h4":"4","i1":"","i2":"","i3":"","i4":"","i5":"","content_padding_addition":"","rekey_after_time":"","rekey_timeout":"","reject_after_time":"","keepalive_timeout":"","max_handshake_attempts":"","random_trailers":false,"disable_cookies":false,"per_device_signature":false,"persistent_keepalive":"25"}}`)
	refused(wg.Id, `{"version":"2.0"}`)
	refused(wg.Id, `{"version":"3.1"}`)

	// Between the AmneziaWG versions, and within WireGuard, settings change as before.
	change := func(profileID, settings string) {
		t.Helper()
		version := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: profileID}))).Msg.Profile.Version
		must(e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: profileID, ExpectedVersion: version, SettingsJson: &settings})))
	}
	change(f.profile, `{"version":"2.0","obfuscation":{"content_padding_addition":"","rekey_after_time":"","rekey_timeout":"","reject_after_time":"","keepalive_timeout":"","max_handshake_attempts":"","random_trailers":false,"disable_cookies":false,"persistent_keepalive":"25"}}`)
	change(f.profile, `{"version":"3.1"}`)
	change(wg.Id, `{"obfuscation":{"persistent_keepalive":"20"}}`)
}

// The device_limit message names the keys that fill the limit, the WireGuard ones too: the person sees them on their page.
func TestWireGuardDeviceLimitNamesTheKeys(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg"}`)
	e.inbound(wg.Id, f.nodeID)
	g := e.group("both", f.profile, wg.Id)
	uid := e.user("two", g, amnOnly(func(m *adminv1.CreateUserRequest) { m.DeviceLimit = 2 })).User.Id
	if _, _, err := e.s.AddAWGDevice(e.ctx, "admin", uid, wg.Id, "linux", "owners-router"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.AddAWGDevice(e.ctx, "user:"+uid, uid, f.profile, "ios", "my-phone"); err != nil {
		t.Fatal(err)
	}
	_, _, err := e.s.AddAWGDevice(e.ctx, "user:"+uid, uid, f.profile, "ios", "third")
	wantCode(t, err, connect.CodeFailedPrecondition)
	if msg := err.Error(); !strings.Contains(msg, "device_limit: 2/2") || !strings.Contains(msg, "my-phone") || !strings.Contains(msg, "owners-router") {
		t.Errorf("to the person: %q", msg)
	}
	_, _, err = e.s.AddAWGDevice(e.ctx, "admin", uid, f.profile, "ios", "third")
	if err == nil || !strings.Contains(err.Error(), "owners-router") || !strings.Contains(err.Error(), "my-phone") {
		t.Errorf("to the admin: %v", err)
	}
}

// A WireGuard peer leaves the nodes like any other: on removal, with a switched-off person and with the group.
func TestWireGuardPeersLeaveTheNode(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg"}`)
	e.inbound(wg.Id, f.nodeID)
	g := e.group("wg", wg.Id)
	uid := e.user("router-owner", g, amnOnly()).User.Id
	give := func() string {
		t.Helper()
		d, _, err := e.s.AddAWGDevice(e.ctx, "admin", uid, wg.Id, "linux", "router")
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	want := func(when string, n int) {
		t.Helper()
		if got := e.peers(f.nodeID, wg.Id); len(got) != n {
			t.Errorf("%s: %d peers, want %d", when, len(got), n)
		}
	}
	id := give()
	want("given", 1)
	must(e.s.RevokeDevice(e.ctx, req(&adminv1.RevokeDeviceRequest{DeviceId: id})))
	want("revoked", 0)
	give()
	must(e.s.SetUsersEnabled(e.ctx, req(&adminv1.SetUsersEnabledRequest{UserIds: []string{uid}, Enabled: false})))
	want("person switched off", 0)
	must(e.s.SetUsersEnabled(e.ctx, req(&adminv1.SetUsersEnabledRequest{UserIds: []string{uid}, Enabled: true})))
	want("switched on", 1)
	must(e.s.UpdateGroup(e.ctx, req(&adminv1.UpdateGroupRequest{GroupId: g, ProfileIds: &adminv1.ProfileIds{}})))
	want("profile taken out of the group", 0)
}

// The WARP twin of a WireGuard profile is WireGuard too: neutral, and not for the link.
func TestWireGuardTwinStaysWireGuard(t *testing.T) {
	e := newEnv(t)
	e.node("nod_de1", "de1", "de1.example.com", "active")
	p := e.awgProfile("router", `{"version":"wg"}`)
	e.inbound(p.Id, "nod_de1")
	g := e.group("wg", p.Id)
	uid := e.user("router-owner", g, amnOnly()).User.Id
	tw, err := e.twin(p.Id, "warp", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := e.settingsOf(tw.Profile.Id)
	ob := got["obfuscation"].(map[string]any)
	if got["version"] != "wg" || got["egress"] != "warp" || ob["jc"] != float64(0) || ob["s1"] != float64(0) || ob["h1"] != "1" || ob["h4"] != "4" || ob["i1"] != "" {
		t.Errorf("twin = %v", got)
	}
	v := must(e.s.SubscriptionWith(e.ctx, e.tokenOf(uid), SubOptions{Format: plugin.FormatMihomo}))
	if len(v.Lines) != 0 || len(v.AWGProfiles) != 0 || e.count(`SELECT count(*) FROM device_credential WHERE user_id = ?`, uid) != 0 {
		t.Errorf("the link has the twin: %d lines, %+v", len(v.Lines), v.AWGProfiles)
	}
}

// What the admin's screens need beside the settings: which profile is plain WireGuard, how full its network is, who holds its keys.
func TestAWGProfileTellsItsVersionAndKeys(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg","subnet4":"10.99.0.0/24"}`)
	e.inbound(wg.Id, f.nodeID)
	g := e.group("wg", wg.Id, f.profile)
	bob, carol := e.user("bob", g, amnOnly()).User.Id, e.user("carol", g, amnOnly()).User.Id
	profile := func(id string) *adminv1.GetProfileResponse {
		t.Helper()
		return must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: id}))).Msg
	}
	counts := func(when string, used, keys, owners uint32) {
		t.Helper()
		if r := profile(wg.Id); r.AwgAddressesUsed != used || r.AwgAddressesTotal != 253 || r.AwgKeys != keys || r.AwgKeyOwners != owners {
			t.Errorf("%s: %d of %d addresses, %d keys of %d people; want %d of 253, %d of %d", when, r.AwgAddressesUsed, r.AwgAddressesTotal, r.AwgKeys, r.AwgKeyOwners, used, keys, owners)
		}
	}
	counts("no keys", 0, 0, 0)
	give := func(uid, platform string) string {
		t.Helper()
		return must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: wg.Id, Platform: platform}))).Msg.Device.Id
	}
	e.sql(`INSERT INTO health_probe_cred (inbound_id, cred_id, secret_enc, data_json, created_at, awg_idx) SELECT id, 'crd_probe', x'01', '{}', 1, 250 FROM inbound WHERE profile_id = ?`, wg.Id)
	counts("the panel's own check has an address", 1, 0, 0)
	e.sql(`DELETE FROM health_probe_cred`)
	first := give(bob, "router")
	give(bob, "computer")
	give(carol, "phone")
	counts("three keys", 3, 3, 2)
	e.sql(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, entryAddr, f.nodeID)
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: first}))) // its IPv6 file has a key and an address of its own
	counts("a key over IPv6", 4, 3, 2)
	must(e.s.RevokeDevice(e.ctx, req(&adminv1.RevokeDeviceRequest{DeviceId: first})))
	counts("one taken back", 4, 2, 2) // its addresses rest for a day
	e.clock = e.clock.Add(25 * time.Hour)
	counts("a day later", 2, 2, 2)

	if r := profile(f.profile); r.Profile.AwgVersion != "3.1" || r.Inbounds[0].AwgVersion != "3.1" {
		t.Errorf("AmneziaWG: %q, %q", r.Profile.AwgVersion, r.Inbounds[0].AwgVersion)
	}
	if r := profile(wg.Id); r.Profile.AwgVersion != "wg" || r.Inbounds[0].AwgVersion != "wg" {
		t.Errorf("WireGuard: %q, %q", r.Profile.AwgVersion, r.Inbounds[0].AwgVersion)
	}
	got := map[string]string{}
	page := must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: bob}))).Msg
	for _, p := range page.Profiles {
		got[p.Id] = p.AwgVersion
	}
	// the node with both kinds names both, and each alone when the other is off
	access := func(when string, usable, all []string) {
		t.Helper()
		nodes := must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: bob}))).Msg.NodeAccess
		if len(nodes) != 1 || nodes[0].NodeId != f.nodeID {
			t.Fatalf("%s: nodes %v, want %s alone", when, nodes, f.nodeID)
		}
		if na := nodes[0]; !slices.Equal(slices.Sorted(slices.Values(na.Protocols)), usable) || !slices.Equal(slices.Sorted(slices.Values(na.NodeProtocols)), all) {
			t.Errorf("%s: the node has %v and gives %v, want %v and %v", when, na.NodeProtocols, na.Protocols, all, usable)
		}
	}
	access("both", []string{"awg", "wg"}, []string{"awg", "wg"})
	e.sql(`UPDATE inbound SET enabled = 0 WHERE profile_id = ?`, f.profile)
	access("WireGuard alone", []string{"wg"}, []string{"wg"})
	e.sql(`UPDATE inbound SET enabled = 1 WHERE profile_id = ?`, f.profile)
	e.sql(`UPDATE user SET app_amnezia = 0, app_happ = 1, app_mistgate_off = 0 WHERE id = ?`, bob)
	access("the AmneziaVPN switch off", nil, []string{"awg", "wg"})
	e.sql(`UPDATE user SET app_amnezia = 1 WHERE id = ?`, bob)
	if got[wg.Id] != "wg" || got[f.profile] != "3.1" {
		t.Errorf("the person's profiles: %v", got)
	}
	// A key the subscription made is not one the owner gave.
	must(e.s.SubscriptionWith(e.ctx, e.tokenOf(bob), SubOptions{Format: plugin.FormatMihomo}))
	if r := profile(f.profile); r.AwgAddressesUsed == 0 || r.AwgKeys != 0 || r.AwgKeyOwners != 0 {
		t.Errorf("a key of the link: %d addresses, %d keys of %d", r.AwgAddressesUsed, r.AwgKeys, r.AwgKeyOwners)
	}
	// Its device lists AmneziaWG only while a node has it: WireGuard does not come with the link.
	linked := func(when string, want bool) {
		t.Helper()
		n := 0
		for _, d := range must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: bob}))).Msg.Devices {
			if d.AwgProfileId == "" {
				if n++; slices.Contains(d.Protocols, "awg") != want {
					t.Errorf("%s: the device of the link has %v, want awg: %v", when, d.Protocols, want)
				}
			}
		}
		if n != 1 {
			t.Errorf("%s: %d devices of the link, want 1", when, n)
		}
	}
	linked("both", true)
	e.sql(`UPDATE inbound SET enabled = 0 WHERE profile_id = ?`, f.profile)
	linked("WireGuard alone", false)
	e.sql(`UPDATE inbound SET enabled = 1 WHERE profile_id = ?`, f.profile)
	hy := e.profile("hy", "")
	if r := profile(hy.Id); r.Profile.AwgVersion != "" || r.AwgAddressesTotal != 0 {
		t.Errorf("Hysteria2: %+v", r)
	}

	// Only the owners of the keys are named for a new file, not everyone the change touches.
	port := `{"port":51999}`
	impactOf := func() *adminv1.ProfileImpact {
		return must(e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: wg.Id, ExpectedVersion: profile(wg.Id).Profile.Version, SettingsJson: &port, DryRun: true}))).Msg.Impact
	}
	dave := e.user("dave", g, amnOnly()).User.Id
	e.online[dave] = f.nodeID // the restart cuts off dave too, who holds no key
	if imp := impactOf(); !contains(imp.AffectedUserNames, "dave") || imp.DevicesNeedReissue != 2 || strings.Join(imp.KeyOwnerNames, " ") != "bob carol" {
		t.Errorf("impact = %+v", imp)
	}
	// Everyone who needs a new file is named, however many they are.
	for i := range 55 {
		id := e.user(fmt.Sprintf("user%02d", i), g, amnOnly()).User.Id
		must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: id, ProfileId: wg.Id, Platform: "other"})))
	}
	if imp := impactOf(); imp.DevicesNeedReissue != 57 || len(imp.KeyOwnerNames) != 57 || !contains(imp.AffectedUserNames, "user54") {
		t.Errorf("%d keys, owners %v, affected %v", imp.DevicesNeedReissue, imp.KeyOwnerNames, imp.AffectedUserNames)
	}
}

// The owner often sets the router up themself, so they are told that the DNS in a file is old, and their fetch delivers the new
// one like the person's own. An AmneziaWG key is the person's to refresh: nothing here says it is stale.
func TestWireGuardKeyTellsTheOwnerItsDNSIsOld(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg"}`)
	e.inbound(wg.Id, f.nodeID)
	uid := e.user("bob", e.group("both", wg.Id, f.profile), amnOnly()).User.Id
	e.offer(f.nodeID, "dns_builtin_adblock", "dns_builtin_adblock", "dns_builtin_standard")
	key := func(profile string) string {
		return must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: profile, Platform: "other"}))).Msg.Device.Id
	}
	plain, amn := key(wg.Id), key(f.profile)
	want := func(when string, stale bool) {
		t.Helper()
		got := map[string]bool{}
		for _, d := range must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: uid}))).Msg.Devices {
			got[d.Id] = d.DnsStale
		}
		if want := map[string]bool{plain: stale, amn: false}; !maps.Equal(got, want) {
			t.Errorf("%s: dns_stale = %v, want %v", when, got, want)
		}
	}
	page := func(when string, stale bool) {
		t.Helper()
		v := must(e.s.Subscription(e.ctx, e.tokenOf(uid)))
		if len(v.WireGuard) != 1 || v.WireGuard[0].ID != plain || v.WireGuard[0].Stale != stale || !v.WireGuard[0].Ready {
			t.Errorf("%s: the page has %+v, want stale %v", when, v.WireGuard, stale)
		}
	}
	want("just given", false)
	page("just given", false)
	e.offer(f.nodeID, "dns_builtin_standard", "dns_builtin_adblock", "dns_builtin_standard")
	want("the node's default changed", true)
	page("the node's default changed", true)
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: amn})))
	want("another key fetched", true)
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: plain})))
	want("the file fetched", false)
	page("the file fetched", false)

	// The person's own fetch counts the same.
	e.offer(f.nodeID, "dns_builtin_adblock", "dns_builtin_adblock", "dns_builtin_standard")
	page("changed again", true)
	if _, _, err := e.s.DeviceConfigs(e.ctx, "user:"+uid, uid, plain); err != nil {
		t.Fatal(err)
	}
	want("the person fetched the file", false)
	page("the person fetched the file", false)

	// Fetched while a server is off: the device keeps that server's older file, so it is still told of.
	e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	nl := e.inbound(wg.Id, "nod_nl1")
	e.offer("nod_nl1", "dns_builtin_adblock", "dns_builtin_adblock", "dns_builtin_standard")
	fetch := func() {
		t.Helper()
		must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: plain})))
	}
	fetch()
	want("a second server", false)
	e.offer("nod_nl1", "dns_builtin_standard", "dns_builtin_adblock", "dns_builtin_standard")
	e.sql(`UPDATE inbound SET enabled = 0 WHERE id = ?`, nl.Id)
	fetch()
	want("the second server is off", false)
	e.sql(`UPDATE inbound SET enabled = 1 WHERE id = ?`, nl.Id)
	want("the second server is back", true)
	fetch()
	want("both files fetched", false)

	// New keys start a new record: what the old file of a server that is off held is of no use to anyone.
	e.offer("nod_nl1", "dns_builtin_adblock", "dns_builtin_adblock", "dns_builtin_standard")
	e.sql(`UPDATE inbound SET enabled = 0 WHERE id = ?`, nl.Id)
	must(e.s.RotateDeviceKeys(e.ctx, req(&adminv1.RotateDeviceKeysRequest{DeviceId: plain})))
	e.sql(`UPDATE inbound SET enabled = 1 WHERE id = ?`, nl.Id)
	want("replaced while the second server is off", false)
}

// The record of an AmneziaWG key is what it was before plain WireGuard: the servers of the last fetch, no other.
func TestAmneziaWGKeyRecordsTheServersOfTheLastFetch(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	e.node("nod_nl1", "nl1", "nl1.example.com", "active")
	nl := e.inbound(f.profile, "nod_nl1")
	uid := e.user("bob", e.group("awg", f.profile), amnOnly()).User.Id
	id := must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: f.profile, Platform: "other"}))).Msg.Device.Id
	recorded := func() bool {
		t.Helper()
		if _, _, err := e.s.DeviceConfigs(e.ctx, "user:"+uid, uid, id); err != nil {
			t.Fatal(err)
		}
		dev, err := e.st.Access().AWGDevice(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := dev.DNSSig["nod_nl1"]
		return ok
	}
	if !recorded() {
		t.Fatal("the second server is not recorded")
	}
	e.sql(`UPDATE inbound SET enabled = 0 WHERE id = ?`, nl.Id)
	if recorded() {
		t.Error("a server that gave no file is still recorded")
	}
}

// The same for the list of Russian services a "ru-direct" key holds.
func TestWireGuardKeyTellsTheOwnerItsRouteListIsOld(t *testing.T) {
	f := newAWGFixture(t)
	e := f.e
	wg := e.awgProfile("router", `{"version":"wg"}`)
	e.inbound(wg.Id, f.nodeID)
	uid := e.user("bob", e.group("wg", wg.Id), amnOnly()).User.Id
	id := must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: wg.Id, Platform: "router", Route: awg.RouteRUDirect}))).Msg.Device.Id
	want := func(when string, stale bool) {
		t.Helper()
		if ds := must(e.s.GetUser(e.ctx, req(&adminv1.GetUserRequest{UserId: uid}))).Msg.Devices; len(ds) != 1 || ds[0].Id != id || ds[0].RouteStale != stale || ds[0].DnsStale {
			t.Errorf("%s: devices = %v, want one with route_stale = %v", when, ds, stale)
		}
	}
	want("just given", false)
	e.sql(`UPDATE device_credential SET dns_sig = json_set(dns_sig, '$._ru', '2020-01-01') WHERE device_id = ? AND path = ''`, id)
	want("the list moved on", true)
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: id})))
	want("the file fetched", false)
}
