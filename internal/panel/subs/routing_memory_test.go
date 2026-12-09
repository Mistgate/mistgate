package subs_test

import (
	"slices"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
)

// iOS caps a VPN Network Extension at about 50 MB (tvOS the same): the geosite:category-ads-all list in the routing profile of Happ and
// INCY made Happ 6 on iOS 27 stop the tunnel. A device on those platforms, and one that does not say its OS, gets the profile without it.

const adsRule = "geosite:category-ads-all"

func TestRoutingProfileLeavesOutTheAdListOnMemoryLimitedDevices(t *testing.T) {
	m := newM3Rig(t)
	now := time.Now()
	if err := m.st.DNS().Create(m.ctx, store.DNSPreset{ID: "dns_ads", Name: "ads", ServersJSON: `[{"kind":"plain","address":"1.1.1.1"}]`, SplitJSON: `[]`,
		Transport: "plain", BlockAds: true, BlockMax: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	h, _ := m.handler(func(c *subs.Config) {
		c.Routing = subs.HappRouting(dns.New(m.st))
		c.MinInterval, c.MaxPerHour = -1, -1
	})
	_, tok := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DnsPresetId = "dns_ads" })

	for _, ua := range []string{happUA, incyUA} {
		for osName, wantAds := range map[string]bool{
			"iOS": false, "iPadOS": false, "iPhone OS": false, "tvOS": false, "AppleTV": false, "": false, "SomethingNew": false,
			"Android": true, "Windows": true, "macOS": true, "Linux": true,
		} {
			var hdr []string
			if osName != "" {
				hdr = []string{"X-Device-Os", osName}
			}
			_, _, prof := routingLink(t, fetch(h, "/"+tok, ua, hdr...).Header().Get("Routing"))
			block := strList(prof["BlockSites"])
			if got := slices.Contains(block, adsRule); got != wantAds {
				t.Errorf("%s with X-Device-Os %q: ad list present = %v, want %v (BlockSites %v)", ua, osName, got, wantAds, block)
			}
			if !slices.Contains(block, "domain:max.ru") { // the small explicit blocks stay everywhere
				t.Errorf("%s with X-Device-Os %q: the Max block is gone: %v", ua, osName, block)
			}
		}
	}
}

// The owner's own profile takes only the DNS fields of the person's preset, never its ad rules: it is the same for every device.
func TestOwnRoutingProfileIgnoresThePresetsAdListForEveryDevice(t *testing.T) {
	m := newM3Rig(t)
	now := time.Now()
	if err := m.st.DNS().Create(m.ctx, store.DNSPreset{ID: "dns_ads", Name: "ads", ServersJSON: `[{"kind":"plain","address":"1.1.1.1"}]`, SplitJSON: `[]`,
		Transport: "plain", BlockAds: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	h, cache := m.handler(func(c *subs.Config) {
		c.Routing = subs.HappRouting(dns.New(m.st))
		c.MinInterval, c.MaxPerHour = -1, -1
	})
	_, tok := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DnsPresetId = "dns_ads" })
	saveRouting(t, m, cache, routingEntry(ownProfile, false)) // every group
	var seen []string
	for _, osName := range []string{"iOS", "Android", ""} {
		var hdr []string
		if osName != "" {
			hdr = []string{"X-Device-Os", osName}
		}
		link := fetch(h, "/"+tok, happUA, hdr...).Header().Get("Routing")
		_, _, prof := routingLink(t, link)
		if block := strList(prof["BlockSites"]); slices.Contains(block, adsRule) || !slices.Contains(block, "geosite:category-ads") {
			t.Errorf("X-Device-Os %q: the owner's block list is not what the owner wrote: %v", osName, block)
		}
		seen = append(seen, link)
	}
	if seen[0] != seen[1] || seen[1] != seen[2] {
		t.Error("the owner's profile differs by device")
	}
}
