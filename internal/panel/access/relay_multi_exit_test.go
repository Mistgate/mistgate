package access

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/plugin"
)

// One entry carrying the servers of several exits (issue #47): fi1 relays VLESS and Hysteria2 of both de1 and nl1. Each server is
// its own relay with its own port on the entry and its own twin in every subscription.

// multiExitFix is newTwinFix with VLESS and Hysteria2 on both exits, de1 (DE) and nl1 (NL), and a group that gives both profiles.
type multiExitFix struct {
	*relayFix
	vless, hy2 *adminv1.ProfileSummary
	group      string
	// servers by "<protocol> <exit node id>"
	servers map[string]*adminv1.Inbound
}

func newMultiExitFix(t *testing.T) *multiExitFix {
	t.Helper()
	f := &multiExitFix{relayFix: newTwinFix(t), servers: map[string]*adminv1.Inbound{}}
	f.vless = must(f.s.CreateProfile(f.ctx, req(&adminv1.CreateProfileRequest{
		Protocol: "vless", Name: "vless", SettingsJson: `{"transport":"tcp","reality":{"target":"www.example.org:443"}}`,
	}))).Msg.Profile
	f.hy2 = f.base
	for _, exit := range []string{"nod_de1", "nod_nl1"} {
		f.servers["vless "+exit] = f.inbound(f.vless.Id, exit)
		if exit == "nod_de1" {
			f.servers["hy2 "+exit] = f.relayFix.server // the fixture's own server
		} else {
			f.servers["hy2 "+exit] = f.inbound(f.hy2.Id, exit)
		}
	}
	f.group = f.relayFix.group("g", f.vless.Id, f.hy2.Id)
	return f
}

// relayAll makes the four relays of fi1 with a generated port each, in this order, and switches them on.
func (f *multiExitFix) relayAll() []*adminv1.Relay {
	var out []*adminv1.Relay
	for _, key := range []string{"vless nod_de1", "hy2 nod_de1", "vless nod_nl1", "hy2 nod_nl1"} {
		r := must(f.create(f.servers[key].Id, "nod_fi1", 0))
		f.switchOn(r.Id)
		out = append(out, r)
	}
	return out
}

func TestOneEntryGetsADistinctPortForEachServerOfSeveralExits(t *testing.T) {
	f := newMultiExitFix(t)
	rs := f.relayAll()
	// A VLESS server is TCP and a Hysteria2 one UDP: the two may hold 443 side by side, a second server of the same kind may not.
	type bind struct {
		network string
		port    uint32
	}
	seen := map[bind]string{}
	for _, r := range rs {
		b := bind{r.Network, r.Port}
		if other, ok := seen[b]; ok {
			t.Errorf("relay %s and %s both listen on %s %d of the entry", r.Id, other, b.network, b.port)
		}
		seen[b] = r.Id
	}
	if rs[0].Network != "tcp" || rs[0].Port != 443 || rs[1].Network != "udp" || rs[1].Port != 443 {
		t.Errorf("the first VLESS and Hysteria2 relays: %s %d, %s %d; want tcp 443 and udp 443", rs[0].Network, rs[0].Port, rs[1].Network, rs[1].Port)
	}
	if rs[2].Network != "tcp" || rs[2].Port == 443 || rs[3].Network != "udp" || rs[3].Port == 443 {
		t.Errorf("the second VLESS and Hysteria2 relays took 443 again: %s %d, %s %d", rs[2].Network, rs[2].Port, rs[3].Network, rs[3].Port)
	}
	// Each relay keeps its own exit, and the entry lists all four.
	for i, key := range []string{"vless nod_de1", "hy2 nod_de1", "vless nod_nl1", "hy2 nod_nl1"} {
		if rs[i].InboundId != f.servers[key].Id || rs[i].ViaNodeName != "fi1" || rs[i].ExitNodeName != strings.TrimPrefix(key[strings.IndexByte(key, ' ')+1:], "nod_") {
			t.Errorf("relay %d = %+v, want the %s server through fi1", i, rs[i], key)
		}
	}
	if got := must(f.s.ListRelays(f.ctx, req(&adminv1.ListRelaysRequest{NodeId: "nod_fi1"}))).Msg.Relays; len(got) != 4 {
		t.Errorf("the entry lists %d relays, want 4", len(got))
	}
}

// ListRelays reads the servers of its relays in one batch; each message is still the one relayMsg makes for that relay alone.
func TestListRelaysOfSeveralExitsEqualsTheMessageOfEachRelay(t *testing.T) {
	f := newMultiExitFix(t)
	f.relayAll()
	got := must(f.s.ListRelays(f.ctx, req(&adminv1.ListRelaysRequest{NodeId: "nod_fi1"}))).Msg.Relays
	if len(got) != 4 {
		t.Fatalf("the entry lists %d relays, want 4", len(got))
	}
	for _, m := range got {
		link, err := f.st.RelayLink(f.ctx, m.Id)
		if err != nil {
			t.Fatal(err)
		}
		if want := f.s.relayMsg(f.ctx, link); !proto.Equal(m, want) {
			t.Errorf("relay %s: ListRelays %v, relayMsg %v", m.Id, m, want)
		}
		if m.ExitPort == 0 || m.ExitNodeName == "" {
			t.Errorf("relay %s lost its server: exit port %d, exit %q", m.Id, m.ExitPort, m.ExitNodeName)
		}
	}
}

func TestSubscriptionHasATwinForEachExitOfOneEntry(t *testing.T) {
	f := newMultiExitFix(t)
	rs := f.relayAll()
	token := f.tokenOf(f.user("alice", f.group, nil).User.Id)
	// the entry port that the relay of each server holds, by its node and profile
	want := map[string]uint32{
		"nod_de1/vless": rs[0].Port, "nod_de1/" + f.hy2.Name: rs[1].Port,
		"nod_nl1/vless": rs[2].Port, "nod_nl1/" + f.hy2.Name: rs[3].Port,
	}
	for _, format := range []plugin.ClientFormat{plugin.FormatURIList, plugin.FormatMihomo, plugin.FormatXrayJSON, plugin.FormatSingbox} {
		v := f.twinView(token, format)
		seen := map[string]bool{}
		direct := 0
		for _, s := range v.Servers {
			if s.Mark == "" {
				direct++
				continue
			}
			key := s.NodeID + "/" + s.Profile
			port, ok := want[key]
			if !ok || seen[key] {
				t.Errorf("%s: an unexpected or repeated twin %q", format, key)
				continue
			}
			seen[key] = true
			atPort := regexp.MustCompile(`(:|port"?:\s*|server_port"?:\s*)` + strconv.Itoa(int(port)) + `\b`)
			if s.Mark != "via:FI" || !strings.Contains(s.URI, "fi1.example.com") || !atPort.MatchString(s.URI) {
				t.Errorf("%s: twin of %s is not that server through fi1 on port %d:\n%s", format, key, port, s.URI)
			}
		}
		if len(seen) != len(want) || direct != len(want) {
			t.Errorf("%s: %d twins and %d direct servers, want %d of each", format, len(seen), direct, len(want))
		}
	}
}

// An AmneziaWG key belongs to a person's device, the profile and the way in: fi1 is one way to both exits, so the servers of
// de1 and nl1 through it share the key of relay:nod_fi1 (the peer of the profile is on both exits), each on its own entry port.
func TestAWGOneEntryToTwoExitsIssuesOneKeyAndTwoTwins(t *testing.T) {
	f := newTwinFix(t)
	p := f.awgProfile("awg31", "")
	var ports = map[string]uint32{"nod_de1": 8443, "nod_nl1": 9443}
	for _, exit := range []string{"nod_de1", "nod_nl1"} {
		f.switchOn(must(f.create(f.inbound(p.Id, exit).Id, "nod_fi1", ports[exit])).Id)
	}
	group := f.group("g", p.Id)
	alice := f.user("alice", group, nil).User

	v := f.mihomoAWG(f.tokenOf(alice.Id))
	if len(v.Servers) != 4 {
		t.Fatalf("servers = %d, want the server of each exit and its twin through fi1", len(v.Servers))
	}
	keys := map[string]map[string]bool{"direct": {}, "relay:nod_fi1": {}}
	twinPorts := map[string]string{} // exit node -> the entry port of its twin
	for _, s := range v.Servers {
		set, ok := keys[s.PathKey]
		if !ok {
			t.Fatalf("a server on the path %q: %+v", s.PathKey, s)
		}
		set[awgPrivateKey(t, s.URI)] = true
		if s.PathKey != "direct" {
			if !strings.Contains(s.URI, `server: "fi1.example.com"`) || s.Mark != "via:FI" {
				t.Errorf("twin of %s: mark %q\n%s", s.NodeID, s.Mark, s.URI)
			}
			if _, dup := twinPorts[s.NodeID]; dup {
				t.Errorf("two twins of %s", s.NodeID)
			}
			twinPorts[s.NodeID] = strings.Join(regexp.MustCompile(`(?m)^\s*port: (\d+)`).FindStringSubmatch(s.URI)[1:], "")
		}
	}
	if len(keys["direct"]) != 1 || len(keys["relay:nod_fi1"]) != 1 {
		t.Errorf("distinct keys: direct %d, through fi1 %d; want one each", len(keys["direct"]), len(keys["relay:nod_fi1"]))
	}
	for k := range keys["direct"] {
		if keys["relay:nod_fi1"][k] {
			t.Error("the twins carry the direct key")
		}
	}
	if twinPorts["nod_de1"] != "8443" || twinPorts["nod_nl1"] != "9443" {
		t.Errorf("twin ports by exit: %v, want the relay port of each", twinPorts)
	}
	for path, want := range map[string]int{"": 1, "relay:nod_fi1": 1} {
		if n := f.count(`SELECT count(*) FROM device_credential WHERE user_id = ? AND protocol = 'awg' AND path = ? AND revoked_at IS NULL`, alice.Id, path); n != want {
			t.Errorf("live keys of path %q = %d, want %d", path, n, want)
		}
	}
	if n := f.count(`SELECT count(*) FROM awg_peer WHERE released_at = 0 AND credential_id IN (SELECT id FROM device_credential WHERE user_id = ? AND revoked_at IS NULL)`, alice.Id); n != 2 {
		t.Errorf("live peers = %d, want the direct key's and the key through fi1", n)
	}

	// The static key of AmneziaVPN: a config for each server and way, the two through fi1 on the one key.
	bob := f.user("bob", group, amnOnly()).User
	_, configs, err := f.s.AddAWGDevice(f.ctx, "", bob.Id, p.Id, "ios", "bob-phone")
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 4 {
		t.Fatalf("configs = %d, want two direct and two through fi1", len(configs))
	}
	files, vpnKeys, via := map[string]bool{}, map[string]bool{}, map[string]string{}
	relayKeys := map[string]bool{}
	for _, c := range configs {
		if files[c.ConfFilename] || vpnKeys[c.VPNKey] || !strings.HasPrefix(c.VPNKey, "vpn://") {
			t.Errorf("config %q repeats a file name or a vpn:// key", c.ConfFilename)
		}
		files[c.ConfFilename], vpnKeys[c.VPNKey] = true, true
		if c.ViaNodeID == "" {
			continue
		}
		if c.ViaNodeID != "nod_fi1" || !strings.Contains(c.Conf, "Endpoint = fi1.example.com:"+twinPorts[c.NodeID]+"\n") && !strings.Contains(c.Conf, "Endpoint = fi1.example.com:"+twinPorts[c.NodeID]+"\r") {
			t.Errorf("config of %s through %s: file %q\n%s", c.NodeID, c.ViaNodeID, c.ConfFilename, c.Conf)
		}
		via[c.NodeID] = c.ConfFilename
		relayKeys[regexp.MustCompile(`PrivateKey = (\S+)`).FindStringSubmatch(c.Conf)[1]] = true
	}
	if len(via) != 2 || len(relayKeys) != 1 {
		t.Errorf("configs through fi1 by exit: %v with %d distinct keys, want one for each exit and one key", via, len(relayKeys))
	}
	if n := f.count(`SELECT count(*) FROM device_credential WHERE user_id = ? AND protocol = 'awg' AND path = 'relay:nod_fi1' AND revoked_at IS NULL`, bob.Id); n != 1 {
		t.Errorf("live keys of bob through fi1 = %d, want one", n)
	}
}
