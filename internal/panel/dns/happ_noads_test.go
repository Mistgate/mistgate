package dns

import (
	"slices"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// A device under the iOS memory limit gets the profile without the ad list; the small domain blocks and everything else stay.
func TestHappRoutingNoAdList(t *testing.T) {
	p := adsPresets()["china_ads"]
	p.BlockMax = true
	full, err := HappRouting(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, full); !strings.Contains(got, `"BlockSites":["geosite:category-ads-all","domain:max.ru","domain:oneme.ru"]`) {
		t.Errorf("normal profile changed: %s", got)
	}
	limited, err := HappRouting(p, NoAdList)
	if err != nil {
		t.Fatal(err)
	}
	got := decode(t, limited)
	if strings.Contains(got, "category-ads-all") {
		t.Errorf("the ad list is still there: %s", got)
	}
	if !strings.Contains(got, `"DirectSites":["geosite:cn"],"DirectIp":["geoip:cn"],"ProxySites":[],"ProxyIp":[],"BlockSites":["domain:max.ru","domain:oneme.ru"]`) {
		t.Errorf("the rest of the profile changed: %s", got)
	}
	// INCY reads the same profile under its own scheme
	h, err := AppRouting(p, "incy", NoAdList)
	if err != nil || !strings.HasPrefix(h, "incy://routing/onadd/") || strings.Contains(decode(t, "happ://routing/onadd/"+strings.TrimPrefix(h, "incy://routing/onadd/")), "category-ads-all") {
		t.Errorf("incy: %q %v", h, err)
	}
	// a preset without BlockAds is the same with the option
	std := adsPresets()["ads"]
	std.BlockAds = false
	a, _ := HappRouting(std)
	if b, _ := HappRouting(std, NoAdList); a != b {
		t.Errorf("NoAdList changed a preset without BlockAds")
	}
}

func TestHappRoutingNotesNameTheLeftOutAdList(t *testing.T) {
	p := adsPresets()["ads"]
	if n := HappRoutingNotes(p); slices.ContainsFunc(n, func(s string) bool { return strings.Contains(s, "left out") }) {
		t.Errorf("the normal profile says it leaves the list out: %v", n)
	}
	if n := HappRoutingNotes(p, NoAdList); !slices.ContainsFunc(n, func(s string) bool { return strings.Contains(s, "category-ads-all") && strings.Contains(s, "left out") }) {
		t.Errorf("notes: %v", n)
	}
}

func TestHappRulesOf(t *testing.T) {
	p := adsPresets()["china_ads"]
	r, err := HappRulesOf(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.DirectSites != 1 || r.DirectIP != 1 || r.BlockSites != 0 || !r.AdList || !slices.Equal(r.GeoSites, []string{"cn"}) || !slices.Equal(r.GeoIP, []string{"cn"}) {
		t.Errorf("rules: %+v", r)
	}
}

func TestPresetOfProto(t *testing.T) {
	in := &adminv1.DnsPreset{Id: "x", Name: "n", BlockAds: true, BlockMax: true, SplitDirect: true,
		Servers: []*adminv1.DnsServer{{Kind: adminv1.DnsServerKind_DNS_SERVER_KIND_PLAIN, Address: "1.1.1.1"}},
		Split: []*adminv1.DnsSplitRule{{Suffixes: []string{".ru"}, Geo: []string{"ru"},
			Servers: []*adminv1.DnsServer{{Kind: adminv1.DnsServerKind_DNS_SERVER_KIND_PLAIN, Address: "77.88.8.8"}}}}}
	h, err := HappRouting(PresetOf(in), NoAdList)
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(t, h); !strings.Contains(got, `"BlockSites":["domain:max.ru","domain:oneme.ru"]`) || !strings.Contains(got, "geosite:") {
		t.Errorf("profile of a proto preset: %s", got)
	}
}

func TestXrayDNSNoAdList(t *testing.T) {
	p := adsPresets()["china_ads"]
	p.BlockMax = true
	full, err := p.XrayDNS()
	if err != nil || !slices.Equal(full.Block, []string{"geosite:category-ads-all", "domain:max.ru", "domain:oneme.ru"}) {
		t.Fatalf("normal: %v %v", full.Block, err)
	}
	limited, err := p.XrayDNS(NoAdList)
	if err != nil || !slices.Equal(limited.Block, []string{"domain:max.ru", "domain:oneme.ru"}) {
		t.Errorf("limited: %v %v", limited.Block, err)
	}
	if !slices.Equal(limited.DirectGeo, full.DirectGeo) || !slices.Equal(limited.Direct, full.Direct) {
		t.Error("NoAdList changed the split")
	}
}
