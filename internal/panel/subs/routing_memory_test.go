package subs_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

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

// adsPreset stores a custom preset that blocks ads (and Max) and returns the rig's id of it.
func adsPreset(t *testing.T, m *m3rig) string {
	t.Helper()
	now := time.Now()
	if err := m.st.DNS().Create(m.ctx, store.DNSPreset{ID: "dns_ads2", Name: "ads2", ServersJSON: `[{"kind":"plain","address":"1.1.1.1"}]`, SplitJSON: `[]`,
		Transport: "plain", BlockAds: true, BlockMax: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	return "dns_ads2"
}

// The Xray JSON answer (Happ, v2RayTun, Streisand and others read it on iOS too) leaves the ad list out for the same devices.
func TestXrayJSONLeavesOutTheAdListOnMemoryLimitedDevices(t *testing.T) {
	m := newM3Rig(t)
	id := adsPreset(t, m)
	h, _ := m.handler(func(c *subs.Config) { c.MinInterval, c.MaxPerHour = -1, -1 })
	_, tok := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DnsPresetId = id })
	for osName, wantAds := range map[string]bool{
		"iOS": false, "iPadOS": false, "tvOS": false, "": false, "Android": true, "Windows": true, "macOS": true, "Linux": true,
	} {
		var hdr []string
		if osName != "" {
			hdr = []string{"X-Device-Os", osName}
		}
		body := fetch(h, "/"+tok+"?format=xray-json", v2rayNGUA, hdr...).Body.String()
		if got := strings.Contains(body, adsRule); got != wantAds {
			t.Errorf("X-Device-Os %q: ad list in the Xray JSON = %v, want %v", osName, got, wantAds)
		}
		if !strings.Contains(body, "domain:max.ru") || !strings.Contains(body, `"blackhole"`) {
			t.Errorf("X-Device-Os %q: the Max block (and its blackhole) is gone", osName)
		}
	}
}

// A refused device (over the device limit) still gets the DNS profile of its preset, by the same rule.
func TestRefusedDeviceGetsTheProfileByTheSameAdListRule(t *testing.T) {
	m := newM3Rig(t)
	id := adsPreset(t, m)
	m.setLinkMode(store.LinkModeEnforce)
	h, _ := m.handler(func(c *subs.Config) {
		c.Routing = subs.HappRouting(dns.New(m.st))
		c.MinInterval, c.MaxPerHour = -1, -1
		c.AfterResponse = func(f func()) { f() }
	})
	_, tok := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DeviceLimit = 1; c.DnsPresetId = id })
	if rec := fetch(h, "/"+tok, happUA, "X-HWID", hwidA, "X-Device-Os", "Android"); rec.Header().Get("X-Hwid-Max-Devices-Reached") != "" {
		t.Fatal("the first device was refused")
	}
	for osName, wantAds := range map[string]bool{"iOS": false, "Android": true} {
		rec := fetch(h, "/"+tok, happUA, "X-HWID", hwidB, "X-Device-Os", osName)
		if rec.Header().Get("X-Hwid-Max-Devices-Reached") != "true" {
			t.Fatalf("%s: the second device was not refused", osName)
		}
		_, _, prof := routingLink(t, rec.Header().Get("Routing"))
		if got := slices.Contains(strList(prof["BlockSites"]), adsRule); got != wantAds {
			t.Errorf("refused %s: ad list = %v, want %v", osName, got, wantAds)
		}
	}
}

// The admin's preview of the answer headers has a User-Agent and no OS: it shows what a device that does not say its OS gets.
func TestPreviewResponseHeadersLeavesOutTheAdList(t *testing.T) {
	m := newM3Rig(t)
	id := adsPreset(t, m)
	alice, _ := m.newUser("alice", func(c *adminv1.CreateUserRequest) { c.DnsPresetId = id })
	svc := headerService(m)
	svc.RoutingWith(subs.HappRouting(dns.New(m.st)))
	for _, ua := range []string{happUA, incyUA} {
		r, err := svc.PreviewResponseHeaders(m.ctx, connect.NewRequest(&adminv1.PreviewResponseHeadersRequest{UserId: alice, UserAgent: ua}))
		if err != nil {
			t.Fatal(err)
		}
		var link string
		for _, hd := range r.Msg.Headers {
			if hd.Name == "routing" {
				link = hd.Value
			}
		}
		_, _, prof := routingLink(t, link)
		if block := strList(prof["BlockSites"]); slices.Contains(block, adsRule) || !slices.Contains(block, "domain:max.ru") {
			t.Errorf("%s: preview BlockSites %v", ua, block)
		}
	}
}
