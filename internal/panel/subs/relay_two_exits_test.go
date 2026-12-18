package subs_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// One entry carrying the servers of two exits (issue #47): the exits de1 and de2 (both DE) run the same Hysteria2 server, and fi1
// relays each on its own port (8443 and 8444). A person gets four servers, the two twins named in the order the exits were made,
// and the Auto group of every format picks among all four. The files in testdata are what each format answers.

// secondExit adds the exit de2 (DE) with the rig's server on it and a relay of it through fi1 on port 8444.
func (m *relayRig) secondExit(t *testing.T) {
	t.Helper()
	if _, err := m.st.W.Exec(`INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at) VALUES ('nod_3', 'de2', 'de2.example.com', 'DE', 'active', '', 3)`); err != nil {
		t.Fatal(err)
	}
	var profile string
	if err := m.st.R.QueryRow(`SELECT profile_id FROM inbound WHERE id = ?`, m.exit).Scan(&profile); err != nil {
		t.Fatal(err)
	}
	in := must(m.svc.CreateInbound(m.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: profile, NodeId: "nod_3"}))).Msg.Inbound
	if _, err := m.st.W.Exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, state, check_json, created_at, updated_at)
		VALUES ('rly_2', ?, 'nod_2', 'udp', 8444, 1, 'active', ?, 2, 2)`, in.Id, successfulRelayCheck(t, m.st, in.Id, "udp", 8444)); err != nil {
		t.Fatal(err)
	}
}

func TestRelayTwoExitsInEveryFormat(t *testing.T) {
	m := newRelayRig(t)
	m.secondExit(t)
	tok := m.token("alice")

	list := fetch(m.h, "/"+tok, happUA)
	body := decode(t, list.Body.String())
	secret := secretOf.FindStringSubmatch(body)
	if list.Code != 200 || secret == nil {
		t.Fatalf("list: %d %q", list.Code, body)
	}
	masked := func(s string) string { return strings.ReplaceAll(s, secret[1], "<secret>") }
	lines := strings.Split(body, "\n")
	if len(lines) != 4 {
		t.Fatalf("the list has %d lines, want two servers and a twin of each:\n%s", len(lines), body)
	}
	// The names are numbered in the order the exits were made, a twin after the server it stands for.
	var hosts []string
	for _, l := range lines {
		_, rest, _ := strings.Cut(l, "@")
		host, _, _ := strings.Cut(rest, "/")
		hosts = append(hosts, host)
	}
	if want := []string{"de1.example.com:4443", "fi1.example.com:8443", "de2.example.com:4443", "fi1.example.com:8444"}; !slices.Equal(hosts, want) {
		t.Errorf("addresses %q, want %q", hosts, want)
	}
	goldenFile(t, "relay_two_exits_list.golden", masked(strings.Join(lines, "\n"))+"\n")

	for _, c := range []struct{ file, path, ua string }{
		{"relay_two_exits_mihomo.yaml", "/" + tok, mihomoUA},
		{"relay_two_exits_xray.json", "/" + tok + "?format=xray-json", happUA},
		{"relay_two_exits_singbox.json", "/" + tok, sfaUA},
	} {
		rec := fetch(m.h, c.path, c.ua)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", c.file, rec.Code, rec.Body.String())
		}
		goldenFile(t, c.file, masked(rec.Body.String()))
	}
}

// Auto of each format lists all four servers, the twins included.
func TestRelayTwoExitsAreAllInAuto(t *testing.T) {
	m := newRelayRig(t)
	m.secondExit(t)
	tok := m.token("alice")
	names := []string{
		"\U0001F1E9\U0001F1EA DE · Hysteria2 premium", "\U0001F1E9\U0001F1EA DE · Hysteria2 premium · via FI",
		"\U0001F1E9\U0001F1EA DE · Hysteria2 premium 2", "\U0001F1E9\U0001F1EA DE · Hysteria2 premium · via FI 2",
	}

	rec := fetch(m.h, "/"+tok, mihomoUA)
	p := parseYAML(t, rec.Body.Bytes())
	var proxies []string
	for _, proxy := range p.Proxies {
		proxies = append(proxies, proxy["name"].(string))
	}
	if !slices.Equal(proxies, names) {
		t.Errorf("Mihomo proxies %q, want %q", proxies, names)
	}
	var auto []string
	for _, g := range p.Groups {
		if g.Name == "Auto" && g.Type == "url-test" {
			auto = g.Proxies
		}
	}
	if !slices.Equal(auto, names) {
		t.Errorf("Mihomo Auto (url-test) = %q, want %q", auto, names)
	}

	var sing struct {
		Outbounds []struct {
			Type, Tag, Server string
			ServerPort        int      `json:"server_port"`
			Outbounds         []string `json:"outbounds"`
		}
	}
	if err := json.Unmarshal(fetch(m.h, "/"+tok, sfaUA).Body.Bytes(), &sing); err != nil {
		t.Fatal(err)
	}
	auto = nil
	for _, o := range sing.Outbounds {
		if o.Tag == "Auto" && o.Type == "urltest" {
			auto = o.Outbounds
		}
	}
	if !slices.Equal(auto, names) {
		t.Errorf("sing-box Auto (urltest) = %q, want %q", auto, names)
	}

	// Xray: one outbound per server, all of them the balancer's selector prefix, and the strategy is the least ping.
	var configs []struct {
		Remarks   string
		Outbounds []struct{ Tag string }
		Routing   struct {
			Balancers []struct {
				Tag      string
				Selector []string
				Strategy struct{ Type string }
			}
		}
	}
	if err := json.Unmarshal(fetch(m.h, "/"+tok+"?format=xray-json", happUA).Body.Bytes(), &configs); err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, c := range configs {
		if c.Remarks != "Auto" {
			continue
		}
		seen = true
		proxy := 0
		for _, o := range c.Outbounds {
			if strings.HasPrefix(o.Tag, "proxy-") {
				proxy++
			}
		}
		if proxy != 4 || len(c.Routing.Balancers) != 1 || c.Routing.Balancers[0].Strategy.Type != "leastPing" || !slices.Equal(c.Routing.Balancers[0].Selector, []string{"proxy-"}) {
			t.Errorf("Xray Auto: %d proxy outbounds, balancers %+v", proxy, c.Routing.Balancers)
		}
	}
	if !seen {
		t.Error("Xray has no Auto configuration")
	}
}

// The Mistgate app is told of the servers of both exits, each with a direct path and one through the relay.
func TestSyncPathsOfTwoExitsThroughOneEntry(t *testing.T) {
	e := newSyncEnv(t, nil)
	e.addRelay(e.inboundOf(e.profile), "FI", "udp")
	if _, err := e.st.W.Exec(`INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at) VALUES ('nod_3', 'de2', 'de2.example.com', 'DE', 'active', '', 3)`); err != nil {
		t.Fatal(err)
	}
	in := must(e.svc.CreateInbound(e.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: e.profile, NodeId: "nod_3"}))).Msg.Inbound
	if _, err := e.st.W.Exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, state, check_json, created_at, updated_at)
		VALUES ('rly_two', ?, 'nod_2', 'udp', 8444, 1, 'active', ?, 2, 2)`, in.Id, successfulRelayCheck(t, e.st, in.Id, "udp", 8444)); err != nil {
		t.Fatal(err)
	}
	_, token := e.person("alice", nil)
	b := e.mustSync(e.enrolDevice(token, hwidA).Key)

	var got []string
	ports := map[float64]bool{}
	for _, s := range b.Servers {
		for _, p := range s.Paths {
			if p.Protocol != "hysteria2" {
				continue
			}
			got = append(got, p.Via)
			if p.Via == "relay" {
				ports[p.Settings["port"].(float64)] = true
				if p.ViaCountry != "FI" || p.Settings["server"] != "fi1.example.com" {
					t.Errorf("a relay path: %+v", p)
				}
			}
		}
	}
	if slices.Compare(got, []string{"direct", "relay", "direct", "relay"}) != 0 || len(ports) != 2 || !ports[8443] || !ports[8444] {
		t.Errorf("hysteria2 paths %v, relay ports %v; want a direct and a relay path of each of the two servers, on 8443 and 8444", got, ports)
	}
	assertNoInternals(t, "two exits", b.raw)
}
