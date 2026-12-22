package dns

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

// The node's resolver in a preset: every format with the fallbacks alone, with .53 and with .54, and the two cases where .54
// does not replace the app's ad rule (a split, and a node that does not block).

// nodePreset is a preset that asks for no ads: its servers are the fallbacks of the address.
func nodePreset(addr string) Preset {
	return Preset{Name: "node", Servers: variantServers("quad9/standard", "cloudflare/standard"), Transport: KindPlain, BlockAds: true, NodeResolver: addr}
}

type nodeCase struct {
	name string
	p    Preset
	// node is the address the answer hands out, "" = none; split: the preset sends .ru direct; ads: the app keeps its rule.
	node       string
	split, ads bool
}

func nodeCases() []nodeCase {
	block := dnsdefaults.NodeResolverBlock
	split := nodePreset(block)
	split.SplitDirect, split.Split = true, []SplitRule{{Suffixes: []string{"ru"}, Servers: variantServers("yandex/basic")}}
	partial := nodePreset(block)
	partial.SomeNodeUnblocked = true
	return []nodeCase{
		{name: "fallback", p: nodePreset(""), ads: true},
		{name: "node", p: nodePreset(dnsdefaults.NodeResolver), node: "192.0.2.53", ads: true},
		{name: "block", p: nodePreset(block), node: "192.0.2.54"},
		{name: "block with split", p: split, node: "192.0.2.54", split: true, ads: true},
		{name: "block, not every node", p: partial, node: "192.0.2.54", ads: true},
	}
}

// eachNodeCase runs f for every case, as it is and IPv4-only: the node's address is IPv4 and the flag changes nothing.
func eachNodeCase(t *testing.T, f func(t *testing.T, c nodeCase)) {
	for _, c := range nodeCases() {
		t.Run(c.name, func(t *testing.T) { f(t, c) })
		c.p.IPv4Only = true
		t.Run(c.name+", ipv4 only", func(t *testing.T) { f(t, c) })
	}
}

func compact(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNodeResolverSingbox(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		d, err := c.p.SingboxDNS("G")
		if err != nil {
			t.Fatal(err)
		}
		remote := "9.9.9.9"
		if c.node != "" {
			remote = c.node
		}
		var split, rules []string
		if c.ads {
			rules = append(rules, `{"rule_set":["geosite-category-ads-all"],"action":"predefined","rcode":"NXDOMAIN"}`)
		}
		if c.split {
			split = append(split, `{"type":"udp","tag":"split-1","server":"77.88.8.8"},`)
			rules = append(rules, `{"domain_suffix":["ru"],"action":"route","server":"split-1"}`)
		}
		want := `{"servers":[{"type":"udp","tag":"remote","server":"` + remote + `","detour":"G"},` + strings.Join(split, "") +
			`{"type":"tcp","tag":"node-resolver","server":"9.9.9.9"}],` // the names of the nodes: always a fallback
		if len(rules) > 0 {
			want += `"rules":[` + strings.Join(rules, ",") + `],`
		}
		want += `"final":"remote","strategy":"ipv4_only"}`
		if got := compact(t, d.Section); got != want {
			t.Errorf("dns:\n got %s\nwant %s", got, want)
		}
		if d.TunnelOnly != (c.node != "") {
			t.Errorf("tunnel only = %v", d.TunnelOnly)
		}
		if (len(d.BlockSets) == 1) != c.ads || (len(d.RuleSets) == 1) != c.ads {
			t.Errorf("ad rule: block sets %v, rule sets %v", d.BlockSets, d.RuleSets)
		}
	})
}

func TestNodeResolverXray(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		d, err := c.p.XrayDNS()
		if err != nil {
			t.Fatal(err)
		}
		servers := `{"address":"9.9.9.9"},{"address":"1.1.1.1"},{"address":"149.112.112.112"},{"address":"1.0.0.1"}`
		if c.node != "" {
			servers = `{"address":"` + c.node + `"},` + servers
		}
		if c.split {
			servers += `,{"address":"77.88.8.8","domains":["domain:ru"],"skipFallback":true},{"address":"77.88.8.1","domains":["domain:ru"],"skipFallback":true}`
		}
		want := `{"tag":"dns-internal","queryStrategy":"UseIPv4","servers":[` + servers + `]}`
		if got := compact(t, d.Section); got != want {
			t.Errorf("dns:\n got %s\nwant %s", got, want)
		}
		if got := slices.Equal(d.Block, []string{"geosite:category-ads-all"}); got != c.ads || (!c.ads && len(d.Block) != 0) {
			t.Errorf("block = %v", d.Block)
		}
	})
}

func TestNodeResolverHapp(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		h, err := HappRouting(c.p)
		if err != nil {
			t.Fatal(err)
		}
		remote, domestic, direct, block := "9.9.9.9", "9.9.9.9", "", "" // Domestic is asked outside the VPN: never the node's
		if c.node != "" {
			remote = c.node
		}
		if c.split {
			domestic, direct = "77.88.8.8", `"domain:ru"`
		}
		if c.ads {
			block = `"geosite:category-ads-all"`
		}
		want := `{"Name":"DNS","GlobalProxy":"true","RemoteDNSType":"DoU","RemoteDNSDomain":"","RemoteDNSIP":"` + remote + `",` +
			`"DomesticDNSType":"DoU","DomesticDNSDomain":"","DomesticDNSIP":"` + domestic + `","LastUpdated":"","DnsHosts":{},` +
			`"DirectSites":[` + direct + `],"DirectIp":[],"ProxySites":[],"ProxyIp":[],"BlockSites":[` + block + `],"BlockIp":[],` +
			`"DomainStrategy":"IPIfNonMatch","FakeDNS":"false"}`
		if got := decode(t, h); got != want {
			t.Errorf("profile:\n got %s\nwant %s", got, want)
		}
		if r, err := HappRulesOf(c.p); err != nil || r.AdList != c.ads {
			t.Errorf("summary: %+v %v", r, err)
		}
	})
}

// AmneziaWG keys and TrustTunnel: the node's resolver and nothing next to it.
func TestNodeResolverAmneziaWG(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		eps, _ := c.p.EndpointsFor(ClientAmneziaWG)
		want := []string{"plain:9.9.9.9", "plain:1.1.1.1", "plain:149.112.112.112", "plain:1.0.0.1"}
		if c.node != "" {
			want = []string{"plain:" + c.node}
		}
		eq(t, "endpoints", line(eps), want)
	})
}

// Mihomo's dns section and its ad rule are the same whatever the node hands out.
func TestNodeResolverNotInMihomo(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		without := c.p
		without.NodeResolver, without.SomeNodeUnblocked = "", false
		got, want := mustDNS(t, c.p, "G"), mustDNS(t, without, "G")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v\nwant %+v", got, want)
		}
		eq(t, "nameserver", got.Nameserver, []string{"9.9.9.9#G", "1.1.1.1#G", "149.112.112.112#G", "1.0.0.1#G"})
		if len(got.Block) != 1 {
			t.Errorf("block = %v", got.Block)
		}
	})
}

// The owner's routing profile gets the node's resolver only when it keeps that address inside the tunnel.
func TestNodeResolverForRoutingProfile(t *testing.T) {
	for _, c := range []struct {
		global   string
		directIP []string
		node     bool
	}{
		{"true", nil, true},
		{"true", []string{"geoip:ru", "10.0.0.0/8", "192.0.2.128/25", "192.0.2.1", "2001:db8::/32"}, true},
		{"true", []string{"geoip:ru", "geoip:private"}, false},
		{"true", []string{"GEOIP:PRIVATE"}, false},
		{"true", []string{"ext:geoip.dat:private"}, false},
		{"true", []string{"geoip:!cn"}, false},
		{"true", []string{"192.0.2.0/24"}, false},
		{"true", []string{"192.0.0.0/8"}, false},
		{"true", []string{"0.0.0.0/0"}, false},
		{"true", []string{"192.0.2.53"}, false},
		{"false", nil, false},
		{"", nil, false},
	} {
		p := nodePreset(dnsdefaults.NodeResolver).ForRoutingProfile(c.global, c.directIP)
		f, err := ProfileDNSOf(p)
		if err != nil {
			t.Fatal(err)
		}
		want := "9.9.9.9"
		if c.node {
			want = "192.0.2.53"
		}
		if f.RemoteIP != want || f.DomesticIP != "9.9.9.9" {
			t.Errorf("GlobalProxy %q, DirectIp %v: remote %s domestic %s, want remote %s", c.global, c.directIP, f.RemoteIP, f.DomesticIP, want)
		}
	}
}
