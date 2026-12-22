package access

import (
	"regexp"
	"strings"
	"testing"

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

	// The key is not on the person's page and not theirs to fetch, change or remove; it counts in their limit.
	held := creds()
	fetchAll()
	v := must(e.s.Subscription(e.ctx, token))
	if len(v.Devices) != 0 || v.DevicesUsed != 1 {
		t.Errorf("page: devices %+v, used %d", v.Devices, v.DevicesUsed)
	}
	_, _, err = e.s.DeviceConfigs(e.ctx, by, uid, dev.ID)
	wantCode(t, err, connect.CodeNotFound)
	_, _, err = e.s.RotateDevice(e.ctx, by, uid, dev.ID)
	wantCode(t, err, connect.CodeNotFound)
	_, err = e.s.RelabelDevice(e.ctx, uid, dev.ID, "x")
	wantCode(t, err, connect.CodeNotFound)
	wantCode(t, e.s.RevokeOwnDevice(e.ctx, by, uid, dev.ID), connect.CodeNotFound)
	if creds() != held {
		t.Errorf("keys %d -> %d", held, creds())
	}
	// The owner still can.
	must(e.s.GetDeviceConfigs(e.ctx, req(&adminv1.GetDeviceConfigsRequest{DeviceId: dev.ID})))
	must(e.s.RotateDeviceKeys(e.ctx, req(&adminv1.RotateDeviceKeysRequest{DeviceId: dev.ID})))
	must(e.s.RevokeDevice(e.ctx, req(&adminv1.RevokeDeviceRequest{DeviceId: dev.ID})))

	// The preview names it and says what it is instead of scoring it.
	prev := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: "awg", SettingsJson: `{"version":"wg"}`}))).Msg
	if len(prev.Errors) != 0 || prev.ObfuscationScore != nil || len(prev.Warnings) != 1 || prev.Warnings[0].Code != "wg_visible" || prev.Warnings[0].Message == "" ||
		!strings.Contains(prev.Summary, "WireGuard") || !strings.Contains(prev.ClientPreview, "[Interface]") || strings.Contains(prev.ClientPreview, "Jc =") {
		t.Errorf("preview = %+v", prev)
	}
	for _, format := range prev.Formats {
		if format.Ok {
			t.Errorf("format %v carries plain WireGuard", format.Format)
		}
	}
}
