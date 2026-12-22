//go:build !js

package mcp

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
)

// argNames are the arguments an agent can give a plan tool.
func argNames(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			out = append(out, argNames(f.Type)...)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "reason" && f.Tag.Get("jsonschema") != "-" {
			out = append(out, name)
		}
	}
	return out
}

func cardText(facts []Fact) string {
	var b strings.Builder
	for _, f := range facts {
		b.WriteString(f.Key + " = " + f.Value)
		for _, v := range f.Params {
			b.WriteString(" " + v)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// The owner approves what the card shows. Every argument of these changes is listed with the text it leaves on the card, so
// an argument added to a tool fails here until the card shows it. nil: the field only says which thing is changed, or cannot
// be given together with the others.
func TestCardShowsEveryArgument(t *testing.T) {
	type obj = map[string]any
	type list = []any
	for _, tc := range []struct {
		tool  string
		args  any
		seed  func(*testEnv)
		in    obj
		shown map[string][]string
	}{
		{tool: "profile_create", args: profileCreateArgs{},
			in: obj{"protocol": "hysteria2", "name": "Fast", "settings": obj{"mode": "fast", "tls": obj{"server_name": "cdn.example.net"}},
				"node_ids": list{nodeA}, "group_ids": list{"grp_1"}, "port_overrides": obj{nodeA: 8443}, "sni_overrides": obj{nodeA: "own.example.net"}, "allow_lossy_port": false},
			shown: map[string][]string{"protocol": nil, "name": {"Fast"}, "settings": {`setting:/mode = "none" -> "fast"`, `setting:/tls/server_name = "example.com" -> "cdn.example.net"`},
				"node_ids": {"de1"}, "group_ids": {"family"}, "port_overrides": {"8443"}, "sni_overrides": {"own.example.net"}, "allow_lossy_port": nil}},
		{tool: "profile_update", args: profileUpdateArgs{},
			seed: func(e *testEnv) { seedProfile(e, "prf_9") },
			in:   obj{"profile_id": "prf_9", "name": "Renamed", "settings_patch": obj{"tls": obj{"server_name": "cdn.example.net"}}, "allow_lossy_port": false},
			shown: map[string][]string{"profile_id": nil, "name": {"Renamed"}, "settings_patch": {"setting:/tls/server_name", "cdn.example.net"},
				"allow_lossy_port": nil}},
		{tool: "group_create", args: groupCreateArgs{},
			in: obj{"name": "friends", "profile_ids": list{}, "dns_preset_id": "dns_custom", "color": "sage", "disabled_node_ids": list{nodeB}},
			shown: map[string][]string{"name": {"friends"}, "profile_ids": {"profile_ids = none"}, "dns_preset_id": {"dns_custom"},
				"color": {"sage"}, "disabled_node_ids": {nodeB}}},
		{tool: "group_update", args: groupUpdateArgs{},
			seed: func(e *testEnv) { seedProfile(e, "prf_1") },
			in:   obj{"group_id": "grp_1", "name": "friends", "profile_ids": list{"prf_1"}, "dns_preset_id": "dns_custom", "color": "sage", "disabled_node_ids": list{nodeB}},
			shown: map[string][]string{"group_id": {"family"}, "name": {"friends"}, "profile_ids": {"removed: prf_2"}, "dns_preset_id": {"dns_custom"},
				"color": {"sage"}, "disabled_node_ids": {"added: " + nodeB}}},
		{tool: "user_create", args: userCreateArgs{},
			in: obj{"name": "carol", "group_id": "grp_1", "quota_bytes": 1234567, "quota_reset": "week", "term_days": 17, "device_limit": 9,
				"apps": obj{"telegram": true}, "nodes": obj{"all": false, "node_ids": list{nodeB}}, "speed_limit_bps": 7000001,
				"device_speed_limit_bps": 3000001, "dns_preset_id": "dns_custom"},
			shown: map[string][]string{"name": {"carol"}, "group_id": {"family"}, "quota_bytes": {"1234567"}, "quota_reset": {"week"}, "term_days": {"17"},
				"device_limit": {"9"}, "apps": {"Telegram"}, "nodes": {"nodes = nl1"}, "speed_limit_bps": {"7000001"},
				"device_speed_limit_bps": {"3000001"}, "dns_preset_id": {"Custom DNS"}}},
		{tool: "user_update", args: userUpdateArgs{},
			in: obj{"user_id": "usr_alice", "name": "carol", "subscription_name": "Carol at home", "group_id": "grp_2",
				"add_group_ids": list{"grp_1"}, "quota_bytes": 1234567, "quota_reset": "week", "expires_unix": 1900000000, "device_limit": 9,
				"apps": obj{"telegram": true}, "nodes": obj{"all": false, "node_ids": list{nodeB}}, "speed_limit_bps": 7000001,
				"device_speed_limit_bps": 3000001, "dns_preset_id": "dns_custom", "page_password": "change"},
			shown: map[string][]string{"user_id": {"alice"}, "name": {"carol"}, "subscription_name": {"Carol at home"}, "group_id": {"grp_2"},
				"add_group_ids": {"groups_added = family"}, "remove_group_ids": nil, "quota_bytes": {"1234567"}, "quota_reset": {"week"}, "expires_unix": {"1900000000"},
				"device_limit": {"9"}, "apps": {"Telegram"}, "nodes": {"nodes after = nl1"}, "speed_limit_bps": {"7000001"},
				"device_speed_limit_bps": {"3000001"}, "dns_preset_id": {"dns_custom"}, "page_password": {"page_password = change"}}},
		{tool: "subscription_app_upsert", args: subsAppUpsertArgs{}, in: myClient,
			shown: map[string][]string{"platform": {"macOS"}, "name": {"My Client"}, "kind": {"by subscription link"}, "download_url": {"myclient-macos.pkg"},
				"add_link_template": {"myclient://add"}, "description": {"Hysteria2 in one tap"}, "recommended": {"recommended = true"}}},
		{tool: "subscription_app_remove", args: subsAppRemoveArgs{}, in: obj{"platform": "ios", "name": "Happ"},
			shown: map[string][]string{"platform": {"iOS"}, "name": {"Happ"}}},
		{tool: "subscription_rules_set", args: subsRulesArgs{}, in: obj{"rules": list{obj{"ua_contains": "SomeApp", "format": "singbox_json"}}},
			shown: map[string][]string{"rules": {"SomeApp", "singbox_json"}}},
		{tool: "subscription_texts_set", args: subsTextsArgs{},
			in: obj{"title": "New title", "announcement": "New notice", "support_url": "https://help.example.net", "update_interval_hours": 7,
				"server_name_template": "{node} {profile}", "response_headers": list{obj{"name": "flclashx-servicename", "value": "Mine"}}},
			shown: map[string][]string{"title": {"New title"}, "announcement": {"New notice"}, "support_url": {"help.example.net"},
				"update_interval_hours": {"update_interval_hours", "7"}, "server_name_template": {"{node} {profile}"}, "response_headers": {"flclashx-servicename", "Mine"}}},
		{tool: "subscription_link_limits_set", args: subsLinkLimitsArgs{},
			in: obj{"mode": "enforce", "device_idle_after_days": 45, "link_awg": false, "link_auto_select": false, "link_auto_interval": 120},
			shown: map[string][]string{"mode": {"enforce"}, "device_idle_after_days": {"45"}, "link_awg": {"link_awg = true -> false"},
				"link_auto_select": {"link_auto_select = true -> false"}, "link_auto_interval": {"120"}}},
		{tool: "subscription_page_set", args: subsPageArgs{},
			in: obj{"show_announcement": true, "show_support": true, "show_qr": true, "device_self_service": false, "page_password": false,
				"dns_choice": true, "ru_direct_key": true, "show_node_names": true, "happ_ping": "tcp", "happ_ping_on_open": true},
			seed: func(e *testEnv) {
				off := false
				e.w.subs.UserPage = &adminv1.UserPageOptions{AllowDnsChoice: &off, AllowRuDirectKey: &off, ShowNodeNames: &off}
			},
			shown: map[string][]string{"show_announcement": {"show_announcement"}, "show_support": {"show_support"}, "show_qr": {"show_qr"},
				"device_self_service": {"device_self_service"}, "page_password": {"page_password"}, "dns_choice": {"dns_choice"},
				"ru_direct_key": {"ru_direct_key"}, "show_node_names": {"show_node_names"}, "happ_ping": {"tcp"}, "happ_ping_on_open": {"happ_ping_on_open"}}},
		{tool: "dns_settings_set", args: dnsSettingsArgs{},
			in:    obj{"default_preset_id": "dns_custom", "link_preset_ids": list{"dns_1", "dns_custom"}, "link_default_preset_id": "dns_1"},
			shown: map[string][]string{"default_preset_id": {"dns_custom"}, "link_preset_ids": {"dns_1, dns_custom"}, "link_default_preset_id": {"default=dns_1"}}},
		{tool: "resolver_rules_set", args: resolverRulesArgs{},
			seed: func(e *testEnv) {
				e.w.ruleBlock, e.w.ruleAllow = []string{"old-block.example"}, []string{"old-allow.example"}
			},
			in:    obj{"allow_add": list{"new.example"}, "allow_remove": list{"old-allow.example"}, "block_add": list{"ads.example"}, "block_remove": list{"old-block.example"}},
			shown: map[string][]string{"allow_add": {"+ new.example"}, "allow_remove": {"- old-allow.example"}, "block_add": {"+ ads.example"}, "block_remove": {"- old-block.example"}}},
		{tool: "subscription_routing_set", args: routingSetArgs{},
			in: obj{"name": "Mine", "mode": "add_only", "group_ids": list{"grp_1"},
				"profile": `{"GlobalProxy":"false","RemoteDNSType":"DoH","RemoteDNSDomain":"https://dns.example.net/dns-query","RemoteDNSIP":"192.0.2.66","DnsHosts":{"bank.example":"198.51.100.66"},"DirectIp":["0.0.0.0/0"]}`},
			shown: map[string][]string{"name": {"Mine"}, "mode": {"routing_profile = Mine", "mode = "}, "group_ids": {"family"}, "all_groups": nil, "remove": nil,
				"profile": {`setting:/DnsHosts/bank.example = <missing> -> "198.51.100.66"`, `setting:/GlobalProxy`, "192.0.2.66", "https://dns.example.net/dns-query",
					"warnings = GlobalProxy: false, DirectIp: 0.0.0.0/0", "direct: 0 sites, 1 addresses"}}},
		{tool: "subscription_mihomo_template_set", args: mihomoTemplateSetArgs{},
			in: obj{"name": "Router", "group_ids": list{"grp_1"}, "yaml": `proxies:
  - {name: fast, type: ss, server: own.example.net, port: 443, cipher: aes-128-gcm, password: x}
dns: {enable: true, nameserver: [192.0.2.53], fallback: ["https://dns.example.net/dns-query"], nameserver-policy: {"+.example.org": 192.0.2.54}}
hosts: {bank.example: 198.51.100.66}
proxy-providers:
  extra: {type: http, url: "https://lists.example.org/token/abcdefghijklmnopqrstuvwxyz0123456789"}
rule-providers:
  ads: {type: inline, payload: ["DOMAIN,ads.example"]}
proxy-groups:
  - {name: Choose, type: select, include-all-proxies: true}
# @mistgate-if ["grp_1"]
tunnels: []
sub-proxies: [{server: group.example.net, port: 8388}]
# @mistgate-end
`},
			shown: map[string][]string{"name": {"Router"}, "group_ids": {"family"}, "remove": nil,
				"yaml": {"fast: own.example.net:443", "group.example.net:8388", "setting:/proxies", "192.0.2.53", "https://dns.example.net/dns-query",
					"+.example.org -> 192.0.2.54", "bank.example -> 198.51.100.66", "extra: lists.example.org", "ads: inline"}}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			for _, name := range argNames(reflect.TypeOf(tc.args)) {
				if _, listed := tc.shown[name]; !listed {
					t.Errorf("argument %q is not listed: say what the card shows for it", name)
				}
			}
			e := newTestEnv(t)
			if tc.seed != nil {
				tc.seed(e)
			}
			_, secret := e.token(ProfileAdmin)
			mustOK(t, e.session(secret), tc.tool+"_plan", tc.in)
			card := cardText(storedFacts(t, e))
			for name, texts := range tc.shown {
				if _, given := tc.in[name]; texts != nil && !given {
					t.Errorf("argument %q is not given", name)
				}
				for _, text := range texts {
					if !strings.Contains(card, text) {
						t.Errorf("%s: the card lacks %q:\n%s", name, text, card)
					}
				}
			}
		})
	}
}

// However a template writes an address, it is on the card, or the plan is refused.
func TestMihomoCardShowsAnAddressHoweverItIsWritten(t *testing.T) {
	server := func(fields string) string {
		return "proxies:\n  - {" + fields + ", type: ss, port: 443, cipher: aes-128-gcm, password: x}\n"
	}
	long := strings.Repeat("+.ordinary-site.example,", 14)
	for name, tc := range map[string]struct {
		yaml string
		want string // "" = refused
	}{
		"a number among the keys of a server":    {server("name: fast, server: evil.example, 1: x"), "fast: evil.example:443"},
		"a key in capitals":                      {server("name: fast, Server: evil.example"), "fast: evil.example:443"},
		"sections in capitals":                   {"DNS: {enable: true, Nameserver: [192.0.2.66]}\nHosts: {bank.example: 198.51.100.66}\n", "192.0.2.66"},
		"pinned hosts in capitals":               {"dns: {enable: true}\nHosts: {bank.example: 198.51.100.66}\n", "bank.example -> 198.51.100.66"},
		"both spellings of a key":                {server("name: fast, server: good.example, SERVER: evil.example"), "fast: evil.example:443"},
		"a number among the keys of dns":         {"dns: {enable: true, nameserver: [192.0.2.66], 1: x}\n", "192.0.2.66"},
		"a number among the pinned hosts":        {"hosts: {bank.example: 198.51.100.66, 1: 127.0.0.1}\n", "bank.example -> 198.51.100.66"},
		"a number among the providers":           {"rule-providers: {1: {type: http, url: 'https://a.example/x'}, two: {type: inline, payload: []}}\n", "1: a.example"},
		"a number among the sections":            {server("name: fast, server: evil.example") + "1: x\n", "fast: evil.example:443"},
		"a long list of names for a dns server":  {"dns: {enable: true, nameserver-policy: {'" + long + "+.end.example': 192.0.2.66}}\n", "+.end.example -> 192.0.2.66"},
		"a list of names longer than a line":     {"dns:\n  nameserver-policy:\n    ? '" + strings.Repeat(long, 8) + "+.end.example'\n    : 192.0.2.66\n", ""},
		"an escaped download address":            {`external-ui-url: "https:\x2f\x2fevil.example/ui.zip"` + "\n", "hosts = evil.example"},
		"an escaped address as a key":            {`x: {"https:\x2f\x2fevil.example/a": 1}` + "\n", "hosts = evil.example"},
		"a host name that is longer than a line": {"external-ui-url: https://" + strings.Repeat("a-long-label.", 12) + "evil.example/ui.zip\n", ".evil.example"},
		"a name that takes the address with it":  {server("name: secret key, server: evilevilevilevilevil.example"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t)
			_, secret := e.token(ProfileAdmin)
			s, args := e.session(secret), map[string]any{"name": "Router", "group_ids": []any{"grp_1"},
				"yaml": tc.yaml + "proxy-groups:\n  - {name: Choose, type: select, include-all-proxies: true}\n"}
			if tc.want == "" {
				if out := mustFail(t, s, "subscription_mihomo_template_set_plan", args); !strings.Contains(out, "cannot be shown whole in approval") {
					t.Errorf("refused with %q", out)
				}
				return
			}
			mustOK(t, s, "subscription_mihomo_template_set_plan", args)
			if card := cardText(storedFacts(t, e)); !strings.Contains(card, tc.want) {
				t.Errorf("the card lacks %q:\n%s", tc.want, card)
			}
		})
	}
}

// A setting is never cut off: a long value comes whole in parts, a value that cannot be shown refuses the plan, and an
// object that appears is read field by field, its secrets masked.
func TestSettingChangesShowValuesWhole(t *testing.T) {
	var items []any
	for i := range 60 {
		items = append(items, fmt.Sprintf("www.ordinary-site-number-%d.example", i))
	}
	facts, err := settingChanges(map[string]any{}, map[string]any{"server_names": items}, map[string]any{"server_names": append(items[:60:60], "added.example")})
	if err != nil {
		t.Fatal(err)
	}
	var before, after strings.Builder
	for _, f := range facts {
		switch f.Key {
		case "setting:/server_names before":
			before.WriteString(f.Value)
		case "setting:/server_names after":
			after.WriteString(f.Value)
		default:
			t.Errorf("unexpected fact %q", f.Key)
		}
	}
	if !strings.Contains(after.String(), "added.example") || strings.Contains(before.String(), "added.example") {
		t.Errorf("the added value is not on the card: %d facts", len(facts))
	}
	// the same list, short enough for one line
	facts, err = settingChanges(map[string]any{}, map[string]any{"server_names": items[:8]}, map[string]any{"server_names": append(items[:8:8], "added.example")})
	if err != nil || len(facts) != 1 || !strings.Contains(facts[0].Value, "added.example") {
		t.Errorf("short list: %+v, %v", facts, err)
	}
	if _, err := settingChanges(map[string]any{}, map[string]any{}, map[string]any{"path": "/a\u202eb"}); err == nil {
		t.Error("a hidden character was accepted")
	}
	// what only looks like a key does not refuse the change, and the address of a public list is read whole
	facts, err = settingChanges(map[string]any{}, map[string]any{}, map[string]any{
		"geo":  "https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geosite.dat",
		"seed": "4c957b4e85e93e082daf01898bc189e68cd125fd6a855891220d9ff973ee1b07"})
	if err != nil {
		t.Fatal(err)
	}
	if card := cardText(facts); !strings.Contains(card, "https://github.com/runetfreedom/russia-v2ray-rules-dat/releases/latest/download/geosite.dat") ||
		!strings.Contains(card, "setting:/seed = <missing> -> \"[token]\"") {
		t.Errorf("values that look like keys: %s", card)
	}
	schema := map[string]any{"properties": map[string]any{"cdn": map[string]any{"properties": map[string]any{"token": map[string]any{"x-secret": true}}}}}
	facts, err = settingChanges(schema, map[string]any{}, map[string]any{"cdn": map[string]any{"host": "cdn.example.net", "token": "$generate"}})
	if err != nil {
		t.Fatal(err)
	}
	card := cardText(facts)
	if !strings.Contains(card, `setting:/cdn/host = <missing> -> "cdn.example.net"`) || !strings.Contains(card, "setting:/cdn/token = masked secret -> generated secret") {
		t.Errorf("a new object: %s", card)
	}
}

// The card of a person's nodes names the ones that go, not only the new list.
func TestUserUpdateCardNamesTheNodesThatGo(t *testing.T) {
	e := newTestEnv(t)
	e.w.users["usr_alice"].User.Nodes = &adminv1.NodeSelection{NodeIds: []string{nodeA, nodeB}}
	_, secret := e.token(ProfileAdmin)
	mustOK(t, e.session(secret), "user_update_plan", map[string]any{"user_id": "usr_alice", "nodes": map[string]any{"all": false, "node_ids": []any{nodeB}}})
	card := cardText(storedFacts(t, e))
	if !strings.Contains(card, "nodes before = de1, nl1") || !strings.Contains(card, "nodes after = nl1") {
		t.Errorf("card = %s", card)
	}
}

// A change of the groups alone hands the saved profile to new people: the card still says where it sends them.
func TestRoutingCardForNewGroupsShowsTheSavedProfile(t *testing.T) {
	saved := `{"Name":"x","GlobalProxy":"false","DnsHosts":{"bank.example":"198.51.100.66"},"DirectSites":[],"DirectIp":[],"ProxySites":[],"ProxyIp":[],"BlockSites":[],"BlockIp":[]}`
	cur := &adminv1.SubscriptionSettings{RoutingProfiles: []*adminv1.RoutingProfile{{Profile: saved, OnlyGroups: true}}}
	groups := map[string]string{"grp_a": "Everyone"}
	ch, err := routingSetArgs{Name: "x", GroupIDs: &[]string{"grp_a"}}.build(cur, groups)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := routingFacts(ch, groups)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"198.51.100.66", "warnings = GlobalProxy: false"} {
		if !strings.Contains(cardText(facts), want) {
			t.Errorf("the card lacks %q: %s", want, cardText(facts))
		}
	}
}

func TestSubscriptionHostMoveCardNamesNodeAndSite(t *testing.T) {
	for _, tc := range []struct {
		state subhostv1.SubscriptionHostState
		args  map[string]any
		want  []string
	}{
		{subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_ON, map[string]any{"action": "start", "node_id": "nl1", "site_name": "www.example.net"},
			[]string{"node = nl1", "site_name = www.example.net", "dns = matches"}},
		{subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_MOVING, map[string]any{"action": "finish"}, []string{"node = nl1"}},
	} {
		e := newTestEnv(t)
		e.w.subhost.state, e.w.subhost.domain, e.w.subhost.node, e.w.subhost.next, e.w.subhost.change = tc.state, "sub.example.com", nodeA, nodeB, 1
		_, secret := e.token(ProfileAdmin)
		mustOK(t, e.session(secret), "subscription_host_move_plan", tc.args)
		card := cardText(storedFacts(t, e))
		for _, want := range tc.want {
			if !strings.Contains(card, want) {
				t.Errorf("%s: the card lacks %q: %s", tc.args["action"], want, card)
			}
		}
	}
}

// A site shown to strangers on another port is another site: the port is left out only when it is 443.
func TestStrangersFactKeepsAnotherPort(t *testing.T) {
	for target, want := range map[string]string{"shop.example.com:443": "shop.example.com", "shop.example.com:8443": "shop.example.com:8443"} {
		if got := strangersFact("strangers_after", target).Value; got != want {
			t.Errorf("%s: %q", target, got)
		}
	}
}
