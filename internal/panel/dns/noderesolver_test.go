package dns

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

// The node's resolver in a preset: every format with the fallbacks alone, with .53 and with .54. Only sing-box leaves its ad
// rule to .54, and not with a split nor with a node that may not block.

// nodePreset is a preset that asks for no ads, on nodes that all block: its servers are the fallbacks of the address.
func nodePreset(addr string) Preset {
	return Preset{Name: "node", Servers: variantServers("quad9/standard", "cloudflare/standard"), Transport: KindPlain, BlockAds: true, NodeResolver: addr, AllNodesBlock: true}
}

type nodeCase struct {
	name string
	p    Preset
	// node is the address the answer hands out, "" = none; split: the preset sends .ru direct; ads: sing-box keeps its rule.
	node       string
	split, ads bool
}

func nodeCases() []nodeCase {
	block := dnsdefaults.NodeResolverBlock
	ru := []SplitRule{{Suffixes: []string{"ru"}, Servers: variantServers("yandex/basic")}}
	split, off, empty, partial := nodePreset(block), nodePreset(block), nodePreset(block), nodePreset(block)
	split.SplitDirect, split.Split = true, ru
	off.Split = ru
	empty.SplitDirect = true
	partial.AllNodesBlock = false
	return []nodeCase{
		{name: "fallback", p: nodePreset(""), ads: true},
		{name: "node", p: nodePreset(dnsdefaults.NodeResolver), node: "192.0.2.53", ads: true},
		{name: "block", p: nodePreset(block), node: "192.0.2.54"},
		{name: "block with split", p: split, node: "192.0.2.54", split: true, ads: true},
		{name: "block, split switched off", p: off, node: "192.0.2.54"},
		{name: "block, split switch without a split", p: empty, node: "192.0.2.54"},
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
		var split, rules, notes []string
		if len(c.p.Split) > 0 && !c.p.SplitDirect {
			notes = append(notes, "split ignored (SplitDirect off)")
		}
		if c.node == "" { // with the node's resolver the preset's servers are not dropped: they answer for the node names
			notes = append(notes, "3 fallback resolver(s) dropped: sing-box takes one main resolver")
		}
		if c.split {
			notes = append(notes, "split rule 1: 1 fallback resolver(s) dropped: sing-box takes one resolver per rule")
		}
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
		eq(t, "notes", d.Notes, notes)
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
		eq(t, "block", d.Block, []string{"geosite:category-ads-all"})
	})
}

func TestNodeResolverHapp(t *testing.T) {
	eachNodeCase(t, func(t *testing.T, c nodeCase) {
		h, err := HappRouting(c.p)
		if err != nil {
			t.Fatal(err)
		}
		remote, domestic, direct := "9.9.9.9", "9.9.9.9", "" // Domestic is asked outside the VPN: never the node's
		if c.node != "" {
			remote = c.node
		}
		if c.split {
			domestic, direct = "77.88.8.8", `"domain:ru"`
		}
		want := `{"Name":"DNS","GlobalProxy":"true","RemoteDNSType":"DoU","RemoteDNSDomain":"","RemoteDNSIP":"` + remote + `",` +
			`"DomesticDNSType":"DoU","DomesticDNSDomain":"","DomesticDNSIP":"` + domestic + `","LastUpdated":"","DnsHosts":{},` +
			`"DirectSites":[` + direct + `],"DirectIp":[],"ProxySites":[],"ProxyIp":[],"BlockSites":["geosite:category-ads-all"],"BlockIp":[],` +
			`"DomainStrategy":"IPIfNonMatch","FakeDNS":"false"}`
		if got := decode(t, h); got != want {
			t.Errorf("profile:\n got %s\nwant %s", got, want)
		}
		if r, err := HappRulesOf(c.p); err != nil || !r.AdList {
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
		without.NodeResolver, without.AllNodesBlock = "", false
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

// A preset that prefers DoH: the node's resolver is plain all the same, the preset's DoH server keeps the other places.
func TestNodeResolverWithADoHPreset(t *testing.T) {
	p := Preset{Name: "doh", Servers: variantServers("adguard/default"), Transport: KindDoH, NodeResolver: dnsdefaults.NodeResolver}
	sb, err := p.SingboxDNS("G")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"servers":[{"type":"udp","tag":"remote","server":"192.0.2.53","detour":"G"},` +
		`{"type":"https","tag":"node-resolver","server":"94.140.14.14","tls":{"server_name":"dns.adguard-dns.com"}}],"final":"remote","strategy":"ipv4_only"}`
	if got := compact(t, sb.Section); got != want {
		t.Errorf("sing-box:\n got %s\nwant %s", got, want)
	}
	x, err := p.XrayDNS()
	if err != nil {
		t.Fatal(err)
	}
	want = `{"tag":"dns-internal","queryStrategy":"UseIPv4","hosts":{"dns.adguard-dns.com":"94.140.14.14"},` +
		`"servers":[{"address":"192.0.2.53"},{"address":"https://dns.adguard-dns.com/dns-query"}]}`
	if got := compact(t, x.Section); got != want {
		t.Errorf("xray:\n got %s\nwant %s", got, want)
	}
	h, err := HappRouting(p)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"Name":"DNS","GlobalProxy":"true","RemoteDNSType":"DoU","RemoteDNSDomain":"","RemoteDNSIP":"192.0.2.53",` +
		`"DomesticDNSType":"DoH","DomesticDNSDomain":"https://dns.adguard-dns.com/dns-query","DomesticDNSIP":"94.140.14.14","LastUpdated":"",` +
		`"DnsHosts":{"dns.adguard-dns.com":"94.140.14.14"},"DirectSites":[],"DirectIp":[],"ProxySites":[],"ProxyIp":[],"BlockSites":[],"BlockIp":[],` +
		`"DomainStrategy":"IPIfNonMatch","FakeDNS":"false"}`
	if got := decode(t, h); got != want {
		t.Errorf("happ:\n got %s\nwant %s", got, want)
	}
}

// .54 takes the place of the ad list only: the messenger's domains are not the node's business and stay blocked in the app.
func TestNodeResolverKeepsTheMaxBlock(t *testing.T) {
	p := nodePreset(dnsdefaults.NodeResolverBlock)
	p.BlockMax = true
	sb, err := p.SingboxDNS("G")
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "sing-box block domains", sb.BlockDomains, []string{"max.ru", "oneme.ru"})
	if got, want := compact(t, sb.Section.Rules), `[{"domain_suffix":["max.ru","oneme.ru"],"action":"predefined","rcode":"NXDOMAIN"}]`; got != want {
		t.Errorf("sing-box rules:\n got %s\nwant %s", got, want)
	}
	x, err := p.XrayDNS()
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "xray block", x.Block, []string{"geosite:category-ads-all", "domain:max.ru", "domain:oneme.ru"})
	h, err := HappRouting(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, h); !strings.Contains(got, `"BlockSites":["geosite:category-ads-all","domain:max.ru","domain:oneme.ru"]`) {
		t.Errorf("happ: %s", got)
	}
}

// The owner's routing profile gets the node's resolver only when it sends that address through the tunnel.
func TestNodeResolverForRoutingProfile(t *testing.T) {
	for _, c := range []struct {
		global            string
		directIP, blockIP []string
		node              bool
	}{
		{global: "true", node: true},
		{global: "", node: true}, // left out means "true"
		{global: "true", directIP: []string{"geoip:ru", "10.0.0.0/8", "192.0.2.128/25", "192.0.2.1", "2001:db8::/32"}, node: true},
		{global: "true", blockIP: []string{"geoip:ru", "10.0.0.0/8"}, node: true},
		{global: "true", directIP: []string{"geoip:ru", "geoip:private"}},
		{global: "true", directIP: []string{"GEOIP:PRIVATE"}},
		{global: "true", directIP: []string{"ext:geoip.dat:private"}},
		{global: "true", directIP: []string{"geoip:!cn"}},
		{global: "true", directIP: []string{"192.0.2.0/24"}},
		{global: "true", directIP: []string{"192.0.0.0/8"}},
		{global: "true", directIP: []string{"0.0.0.0/0"}},
		{global: "true", directIP: []string{"192.0.2.53"}},
		{global: "true", blockIP: []string{"geoip:private"}},
		{global: "true", blockIP: []string{"192.0.2.0/24"}},
		{global: "", directIP: []string{"geoip:private"}},
		{global: "false"},
	} {
		p := nodePreset(dnsdefaults.NodeResolver).ForRoutingProfile(c.global, c.directIP, c.blockIP)
		f, err := ProfileDNSOf(p)
		if err != nil {
			t.Fatal(err)
		}
		want := "9.9.9.9"
		if c.node {
			want = "192.0.2.53"
		}
		if f.RemoteIP != want || f.DomesticIP != "9.9.9.9" {
			t.Errorf("GlobalProxy %q, DirectIp %v, BlockIp %v: remote %s domestic %s, want remote %s", c.global, c.directIP, c.blockIP, f.RemoteIP, f.DomesticIP, want)
		}
	}
}
