//go:build !js

package nodecheck

// The sites of the site access check (backend-checks-plan PR2). The list is the owner's decision (plan, section 5) and lives here, in
// the panel: it goes out in every command, so a site added or taken off needs no release of the agent.
//
// The starting list is the base of the lists of vernette/censorcheck (MIT, (c) 2025 Nikita Skryabin, https://github.com/vernette/censorcheck:
// the geoblock list and the DPI list), cut and added to for what the people of the panel use. Attribution is kept here as the licence asks.
//
// Markers are phrases of the pages that say "not here, not for your country": the agent looks for them, in lower case, in the page it
// got and in the address a redirect leads to. A marker is a phrase of one site, never a generic "not available in your country": those
// words turn up in the FAQ and the translation tables of pages that are open. A site with no marker is judged by the layers of the
// network and by the common block pages of internal/node/blockpage; a page that nothing recognises stays "unknown", never "blocked".
// The markers are written from the pages' known texts and are the part of the list most likely to go stale; check them against a
// node that is really refused before relying on them.

const (
	siteGroupGeo = "geo_restricted" // sites that refuse some countries
	siteGroupRU  = "blocked_in_ru"  // sites that are blocked in Russia and wanted by the people of a VPN
)

// siteDef is one site of the list.
type siteDef struct {
	ID      string // [a-z0-9_]{1,32}
	Host    string
	Path    string
	Group   string // "" for a control
	Markers []string
	Control bool
}

// siteList is the list in the order of the command: the controls come first (the agent sends them first anyway).
var siteList = []siteDef{
	// controls: open everywhere; they are not shown, they tell a node without a network from a shut site
	{ID: "ctl_cloudflare", Host: "www.cloudflare.com", Path: "/cdn-cgi/trace", Control: true},
	{ID: "ctl_wikipedia", Host: "www.wikipedia.org", Path: "/", Control: true},
	{ID: "ctl_debian", Host: "www.debian.org", Path: "/", Control: true},

	// regional restrictions: streaming, AI services, shops of apps, developer services
	{ID: "spotify", Host: "www.spotify.com", Path: "/", Group: siteGroupGeo},
	{ID: "netflix", Host: "www.netflix.com", Path: "/", Group: siteGroupGeo, Markers: []string{"netflix isn't available in your country", "netflix is not available in your country"}},
	{ID: "disneyplus", Host: "www.disneyplus.com", Path: "/", Group: siteGroupGeo, Markers: []string{"disney+ isn't available in your region", "disney+ is not available in your region"}},
	{ID: "hulu", Host: "www.hulu.com", Path: "/", Group: siteGroupGeo, Markers: []string{"hulu is only available in the u.s"}},
	{ID: "chatgpt", Host: "chatgpt.com", Path: "/", Group: siteGroupGeo, Markers: []string{"chatgpt is not available in your country", "services are not available in your country"}},
	{ID: "claude", Host: "claude.ai", Path: "/", Group: siteGroupGeo, Markers: []string{"app unavailable in region"}},
	{ID: "copilot", Host: "copilot.microsoft.com", Path: "/", Group: siteGroupGeo},
	{ID: "patreon", Host: "www.patreon.com", Path: "/", Group: siteGroupGeo},
	{ID: "google_play", Host: "play.google.com", Path: "/store", Group: siteGroupGeo},
	{ID: "app_store", Host: "apps.apple.com", Path: "/", Group: siteGroupGeo},
	{ID: "twitch", Host: "www.twitch.tv", Path: "/", Group: siteGroupGeo},
	{ID: "mongodb", Host: "www.mongodb.com", Path: "/", Group: siteGroupGeo},

	// blocked in Russia, wanted by the people: messengers, video, social networks, tools to get round blocks, trackers
	{ID: "youtube", Host: "www.youtube.com", Path: "/", Group: siteGroupRU},
	{ID: "discord", Host: "discord.com", Path: "/", Group: siteGroupRU},
	{ID: "instagram", Host: "www.instagram.com", Path: "/", Group: siteGroupRU},
	{ID: "facebook", Host: "www.facebook.com", Path: "/", Group: siteGroupRU},
	{ID: "x", Host: "x.com", Path: "/", Group: siteGroupRU},
	{ID: "linkedin", Host: "www.linkedin.com", Path: "/", Group: siteGroupRU},
	{ID: "telegram_web", Host: "web.telegram.org", Path: "/", Group: siteGroupRU},
	{ID: "whatsapp_web", Host: "web.whatsapp.com", Path: "/", Group: siteGroupRU},
	{ID: "signal", Host: "signal.org", Path: "/", Group: siteGroupRU},
	{ID: "rutracker", Host: "rutracker.org", Path: "/forum/index.php", Group: siteGroupRU},
	{ID: "amnezia", Host: "amnezia.org", Path: "/", Group: siteGroupRU},
	{ID: "outline", Host: "getoutline.org", Path: "/", Group: siteGroupRU},
}

// siteByID finds a site of the list.
func siteByID(id string) (siteDef, bool) {
	for _, s := range siteList {
		if s.ID == id {
			return s, true
		}
	}
	return siteDef{}, false
}
