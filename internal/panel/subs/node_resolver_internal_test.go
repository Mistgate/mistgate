package subs

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/panel/dns"
)

// The node's resolver (dns.Preset.NodeResolver) in the documents the assemblers write. The dns blocks themselves are tested
// in internal/panel/dns; the documents without the address are the existing goldens.

var nodeResolvers = []string{"", dnsdefaults.NodeResolver, dnsdefaults.NodeResolverBlock}

func nodeDocPreset(addr string) *dns.Preset {
	return &dns.Preset{Name: "node", Transport: dns.KindPlain, BlockAds: true, NodeResolver: addr,
		Servers: []dns.Server{{Variant: "quad9/standard"}, {Variant: "cloudflare/standard"}}}
}

// The Mistgate app, protocols other than AmneziaWG: the node's resolver is the only one, even for a preset that prefers DoH
// (the app would send every question to a DoH entry), and the app keeps its ad block.
func TestClientSyncDNSOfTheNodeResolver(t *testing.T) {
	const tail = `"split":[],"split_direct":false,"block_ads":true,"block_max":false,"ipv4_only":false}`
	fallback := `{"transport":"plain","servers":[{"transport":"plain","address":"9.9.9.9"},{"transport":"plain","address":"1.1.1.1"},` +
		`{"transport":"plain","address":"149.112.112.112"},{"transport":"plain","address":"1.0.0.1"}],` + tail
	for _, addr := range nodeResolvers {
		want := fallback
		if addr != "" {
			want = `{"transport":"plain","servers":[{"transport":"plain","address":"` + addr + `"}],` + tail
		}
		b, err := json.Marshal(clientDNSOf(*nodeDocPreset(addr)))
		if err != nil || string(b) != want {
			t.Errorf("%q: %v\n got %s\nwant %s", addr, err, b, want)
		}
		if addr == "" {
			continue
		}
		p := *nodeDocPreset(addr)
		p.Transport = dns.KindDoH
		if b, err = json.Marshal(clientDNSOf(p)); err != nil || string(b) != want {
			t.Errorf("%q, DoH preset: %v\n got %s\nwant %s", addr, err, b, want)
		}
	}
}

// sing-box: the node's resolver answers through the tunnel only, so the selector offers no `direct`; the outbound itself
// stays, the route rules use it.
func TestSingboxSelectorWithTheNodeResolver(t *testing.T) {
	lines := fixtures(t, singboxFragments)
	for _, addr := range nodeResolvers {
		for _, auto := range []bool{false, true} {
			b, err := singboxProfile{title: "Example VPN", lines: lines, names: jsonNames, preset: nodeDocPreset(addr), autoSelect: auto}.build()
			if err != nil {
				t.Fatal(err)
			}
			obs := decodeObject(t, b)["outbounds"].([]any)
			var members []string
			for _, m := range obs[0].(map[string]any)["outbounds"].([]any) {
				members = append(members, m.(string))
			}
			want := len(lines) // every server
			if auto {
				want++
			}
			if addr == "" {
				want++
			}
			if len(members) != want || slices.Contains(members, "direct") != (addr == "") {
				t.Errorf("%q auto %v: selector %v", addr, auto, members)
			}
			if last := obs[len(obs)-1].(map[string]any); last["type"] != "direct" || last["tag"] != "direct" {
				t.Errorf("%q auto %v: last outbound %v", addr, auto, last)
			}
		}
	}
}

// Xray JSON: with .54 no blackhole outbound is left, the node blocks.
func TestXrayJSONWithTheNodeResolver(t *testing.T) {
	lines := fixtures(t, xrayFragments)
	for _, addr := range nodeResolvers {
		b, err := xrayProfile{lines: lines, names: jsonNames, preset: nodeDocPreset(addr)}.build()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"proxy", "direct", "dns-out", "block"}
		if addr == dnsdefaults.NodeResolverBlock {
			want = want[:3]
		}
		for i, cfg := range decodeArray(t, b) {
			if tags := tagsOf(t, cfg["outbounds"]); !slices.Equal(tags, want) {
				t.Errorf("%q config %d: outbound tags %v", addr, i, tags)
			}
		}
	}
}

// Mihomo: the profile is byte for byte the same, its AmneziaWG proxies aside (their DNS comes with the line).
func TestMihomoProfileIgnoresTheNodeResolver(t *testing.T) {
	var first []byte
	for _, addr := range nodeResolvers {
		b, err := mihomoProfile{title: "Example VPN", lines: []string{fixture(t, hy2Line)}, names: []string{"de1"}, preset: nodeDocPreset(addr)}.build()
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = b
		}
		if !bytes.Equal(b, first) || bytes.Contains(b, []byte("192.0.2.")) {
			t.Errorf("%q: the profile differs:\n%s", addr, b)
		}
	}
}

// The owner's routing profile: the node's resolver goes in only when the profile does not send it outside the tunnel.
func TestRoutingForTheNodeResolver(t *testing.T) {
	for _, c := range []struct{ directIP, remote string }{
		{"geoip:ru", "192.0.2.53"},
		{"geoip:private", "9.9.9.9"},
	} {
		set := &adminv1.SubscriptionSettings{RoutingProfiles: []*adminv1.RoutingProfile{
			{Profile: `{"Name":"own","GlobalProxy":"true","DirectIp":["` + c.directIP + `"]}`},
		}}
		for _, app := range []string{"happ", "incy"} {
			got := routingFor(context.Background(), set, "", "u", app, nil, func() *dns.Preset { return nodeDocPreset(dnsdefaults.NodeResolver) }, slog.Default())
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got.Header, app+"://routing/onadd/"))
			var prof struct{ RemoteDNSIP, DomesticDNSIP string }
			if err != nil || json.Unmarshal(raw, &prof) != nil {
				t.Fatalf("%s %s: %q", app, c.directIP, got.Header)
			}
			if prof.RemoteDNSIP != c.remote || prof.DomesticDNSIP != "9.9.9.9" {
				t.Errorf("%s %s: %+v, want remote %s", app, c.directIP, prof, c.remote)
			}
		}
	}
}
