package subs

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The user page is one self-contained HTML response: web/dist/sub.html carries one
// inline module script and one <!--MG_DATA--> marker; the server replaces the marker with the page data and
// allows exactly that script by hash in the CSP. No asset is ever requested under the subscription prefix.

const (
	pageFile   = "sub.html"
	pageMarker = "<!--MG_DATA-->"
)

var scriptRe = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
var linkRe = regexp.MustCompile(`(?is)<link\b[^>]*\brel\s*=\s*["']?(?:stylesheet|modulepreload)`)

// pageTemplate is sub.html split at the marker, with the hash of its inline script.
type pageTemplate struct {
	head, tail string
	hash       string // base64 of the sha256 of the script text, for the CSP
}

// loadPage reads and checks sub.html from dist. A build that is missing or does not have the expected shape
// is an error (the caller falls back to the base64 list): better than serving a page that cannot run.
func loadPage(dist fs.FS) (*pageTemplate, error) {
	raw, err := fs.ReadFile(dist, pageFile)
	if err != nil {
		return nil, err
	}
	html := string(raw)
	if strings.Count(html, pageMarker) != 1 {
		return nil, errors.New("sub.html must contain exactly one " + pageMarker)
	}
	if linkRe.MatchString(html) {
		return nil, errors.New("sub.html links a stylesheet or module: the page must be self-contained")
	}
	var script string
	n := 0
	for _, m := range scriptRe.FindAllStringSubmatch(html, -1) {
		attrs := strings.ToLower(m[1])
		if strings.Contains(attrs, "src=") || strings.Contains(attrs, "src ") {
			return nil, errors.New("sub.html loads an external script: the page must be self-contained")
		}
		if !strings.Contains(attrs, "module") {
			return nil, errors.New("sub.html has an inline script that is not the module")
		}
		script, n = m[2], n+1
	}
	if n != 1 {
		return nil, errors.New("sub.html must contain exactly one inline module script")
	}
	sum := sha256.Sum256([]byte(script))
	head, tail, _ := strings.Cut(html, pageMarker)
	return &pageTemplate{head: head, tail: tail, hash: base64.StdEncoding.EncodeToString(sum[:])}, nil
}

// csp is the Content-Security-Policy of the page; ancestors is 'none' for the public page and 'self' for the
// admin preview.
func (p *pageTemplate) csp(ancestors string) string {
	// connect-src 'self' is for the self-service calls of the Amnezia section (devices.go), and nothing else.
	return "default-src 'none'; script-src 'sha256-" + p.hash + "'; style-src 'unsafe-inline'; img-src 'self' data:; " +
		"font-src data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors " + ancestors
}

// render puts the page data in place of the marker. json.Marshal escapes <, > and & as < ..., so nothing
// in the data (a user named "</script>...") can end the data block or open a comment.
func (p *pageTemplate) render(d pageData) ([]byte, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return []byte(p.head + `<script type="application/json" id="mg-data">` + string(b) + `</script>` + p.tail), nil
}

// ---- page data, version 1 ----

type pageData struct {
	V               int              `json:"v"`
	Lang            string           `json:"lang"`
	Brand           pageBrand        `json:"brand"`
	Title           string           `json:"title"`
	SubscriptionURL string           `json:"subscription_url"`
	QR              *pageQR          `json:"qr"`           // the code of SubscriptionURL for the QR card; null when the owner has it off or there is no link
	ServerCount     int              `json:"server_count"` // servers (nodes) the link carries ("all your servers (3) are already there")
	ServerLoads     []pageServer     `json:"server_loads"` // kept for the old page; derived from Servers
	User            pageUser         `json:"user"`
	Announcement    string           `json:"announcement"`
	SupportURL      string           `json:"support_url"`
	Options         pageOptions      `json:"options"`
	Apps            []pageApp        `json:"apps"`
	Access          pageAccess       `json:"access"`
	Telegram        *pageTelegram    `json:"telegram"`
	TrustTunnel     *pageTrustTunnel `json:"trust_tunnel"`
	Devices         []pageDevice     `json:"devices"`
	// DevicesEndpoint is where the page removes and renames the devices of its person: POST <it>/<device id>/revoke and
	// /rename {"label"} (the calls the Amnezia section makes, now for every device the person may change; see pageDevice.CanRemove).
	// "" in the admin's preview, which cannot write, and when the owner switched self-service off.
	DevicesEndpoint string `json:"devices_endpoint"`
	// LinkDeviceLimit is the mode of the device limit for the apps on the link: "track" (counted, nobody refused), "enforce" or
	// "strict" (the apps that report no device ID are refused). The page words the shared place and the full limit by it.
	LinkDeviceLimit string `json:"link_device_limit"`
	// TGNotify switches on the block "Notifications in Telegram": null when there is no bot to link to, self-service is off or the page
	// cannot write (see notify_tg.go).
	TGNotify *pageTGNotify `json:"tg_notify"`
	Amnezia  *pageAmnezia  `json:"amnezia"` // null unless the user has the Amnezia app and a usable AWG profile (or keys to remove)
	// WireGuard are the plain WireGuard keys the owner gave the person, managed at DevicesEndpoint. Absent without them.
	WireGuard []pageWireGuard `json:"wireguard,omitempty"`
	// Servers are the person's servers, one per node; DNS and DNSPresets are the choice of DNS for each of them.
	Servers    []pageNode      `json:"servers"`
	DNS        pageDNS         `json:"dns"`
	DNSPresets []pageDNSPreset `json:"dns_presets"`
	// Locked is set on the page of a token whose password was not entered: only Lang, Brand and Title are real, the
	// rest is empty, and UnlockURL is where the form posts the password.
	// Announcements are the owner's announcements that are on now (pinned first, then the newest), in the language of the page; empty when
	// the owner turned "Show announcement" off. WhatsNew
	// is the panel's own release notes as short text. FAQ is the questions and answers, cut to this panel's settings. ServerPicker is
	// which servers fit each need of "pick a server for ..." (empty while no server has fresh checks). None of them holds anything of a
	// person, an address or an internal name; the checks of each server are in servers[].checks.
	Announcements []pageAnnouncement `json:"announcements"`
	WhatsNew      []pageRelease      `json:"whats_new"`
	FAQ           []pageFAQGroup     `json:"faq"`
	ServerPicker  []pagePick         `json:"server_picker"`
	Locked        bool               `json:"locked"`
	UnlockURL     string             `json:"unlock_url"`
}

// pageServer is how busy one node is, as coarse as the page may say it: a person who shares a node with one other
// sees nothing finer than the level, never the rates (they would tell when the other one streams).
type pageServer struct {
	Name  string `json:"name"`
	Level string `json:"level"` // "low" | "medium" | "high"
}

type pageBrand struct {
	Parts   []string `json:"parts"`
	LogoSVG string   `json:"logo_svg"`
	Accent  string   `json:"accent"`
}

type pageUser struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	ExpiresUnix   int64  `json:"expires_unix"`
	UsedBytes     uint64 `json:"used_bytes"`
	QuotaBytes    uint64 `json:"quota_bytes"`
	QuotaReset    string `json:"quota_reset"`
	NextResetUnix int64  `json:"next_reset_unix"`
	DeviceLimit   int    `json:"device_limit"`
	DevicesUsed   int    `json:"devices_used"`
	DevicesIdle   int    `json:"devices_idle"`
}

type pageOptions struct {
	ShowAnnouncement bool `json:"show_announcement"`
	ShowSupport      bool `json:"show_support"`
	ShowQR           bool `json:"show_qr"`
}

type pageApp struct {
	Platform    string `json:"platform"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	DownloadURL string `json:"download_url"`
	AddURL      string `json:"add_url"`
	Description string `json:"description"` // one plain-text line for the card; the page shows it as text
	Recommended bool   `json:"recommended"`
}

// pageTelegram is the person's Telegram proxy block: null when Telegram is off for them, else the links of the key they hold
// (none while they hold none). Like every server of the page a link is named by its country and place, never by the panel's
// node or profile name.
type pageTelegram struct {
	Links []pageTelegramLink `json:"links"`
}

type pageTelegramLink struct {
	// Label is what the page shows: the server ("Germany · Frankfurt") and, for a twin, "· IPv6" or "· via RU" in the
	// language of the page, like the names the apps list.
	Label string `json:"label"`
	// NodeID is the id of the server the link is for, the one servers[] carries: the page tells the twins of a country apart by it.
	NodeID      string `json:"node_id"`
	CountryCode string `json:"country_code"`
	Place       string `json:"place"`
	// NodeName and Host (not for a twin) only while the owner shows node names, as in servers[].
	NodeName string `json:"node_name,omitempty"`
	Host     string `json:"host,omitempty"`
	// IPv6: the node's IPv6 entry. Relay: the link goes through a relay of an entry node whose country code is Via.
	IPv6  bool    `json:"ipv6,omitempty"`
	Relay bool    `json:"relay,omitempty"`
	Via   string  `json:"via,omitempty"`
	URL   string  `json:"url"`
	QR    *pageQR `json:"qr"` // the code of URL
}

// pageTrustTunnel is the official app's key links. A skipped self-signed inbound is included with a note and no URL.
type pageTrustTunnel struct {
	Links []pageTrustTunnelLink `json:"links"`
}

type pageTrustTunnelLink struct {
	Label       string  `json:"label"`
	NodeID      string  `json:"node_id"` // the server's id, as in servers[] (see pageTelegramLink)
	CountryCode string  `json:"country_code"`
	Place       string  `json:"place"`
	NodeName    string  `json:"node_name,omitempty"` // with Host, as in pageTelegramLink
	Host        string  `json:"host,omitempty"`
	HasIPv6     bool    `json:"has_ipv6"`       // the server gives IPv6 out
	IPv6        bool    `json:"ipv6,omitempty"` // the link goes to the node's IPv6 entry
	Relay       bool    `json:"relay,omitempty"`
	Via         string  `json:"via,omitempty"`
	Note        string  `json:"note,omitempty"`
	URL         string  `json:"url"`
	QR          *pageQR `json:"qr"` // the code of URL (null with no URL)
}

type pageAccess struct {
	Happ        bool `json:"happ"`
	Amnezia     bool `json:"amnezia"`
	Telegram    bool `json:"telegram"`
	TrustTunnel bool `json:"trust_tunnel"`
}

// pageWireGuard is one plain WireGuard key. The page never makes or replaces one; its files (one per server) are the answer of
// <DevicesEndpoint>/<id>/configs.
type pageWireGuard struct {
	ID                string `json:"id"`
	Platform          string `json:"platform"`
	Label             string `json:"label"`
	LastHandshakeUnix int64  `json:"last_handshake_unix"`
	Online            bool   `json:"online"`
	Stale             bool   `json:"stale"` // the settings of a server changed: the device needs the file again
}

type pageDevice struct {
	ID           string `json:"id"`
	Platform     string `json:"platform"`
	Model        string `json:"model"`
	App          string `json:"app"`
	LastSeenUnix int64  `json:"last_seen_unix"`
	Online       bool   `json:"online"`
	// Kind is "link" (an app that reports a device ID), "shared" (the common place of the apps that report none) or "key" (an
	// AmneziaVPN key). CanRemove and CanRename: the person may remove or rename it here, which is every device but the shared
	// place, while the owner allows self-service and the page can write (see DevicesEndpoint).
	Kind      string `json:"kind"`
	CanRemove bool   `json:"can_remove"`
	CanRename bool   `json:"can_rename"`
	// OSVersion and Client are what the app last said about itself ("18.1", "Happ/3.4.2"); "" when it said nothing.
	OSVersion string `json:"os_version"`
	Client    string `json:"client"`
}

var platformName = map[adminv1.Platform]string{
	adminv1.Platform_PLATFORM_IOS: "ios", adminv1.Platform_PLATFORM_ANDROID: "android", adminv1.Platform_PLATFORM_WINDOWS: "windows",
	adminv1.Platform_PLATFORM_MACOS: "macos", adminv1.Platform_PLATFORM_LINUX: "linux",
}

// buildPageData assembles the data of one user's page. link is the subscription URL, title the effective
// subscription title.
// preview is the admin's framed preview: nothing on it can write.
func buildPageData(v access.SubView, link, title, lang string, set *adminv1.SubscriptionSettings, b instance.Settings, now time.Time, preview bool, ex pageExtras) pageData {
	pageName := v.SubscriptionName
	if pageName == "" {
		pageName = v.UserName
	}
	parts := []string{b.BrandHead}
	if b.BrandTail != "" {
		parts = append(parts, b.BrandTail)
	}
	opt := set.GetUserPage()
	d := pageData{
		V: 1, Lang: lang, Title: title, SubscriptionURL: link, ServerCount: linkNodes(v),
		Brand: pageBrand{Parts: parts, LogoSVG: b.LogoSVG, Accent: b.Accent},
		User: pageUser{
			Name: pageName, Status: v.Status, ExpiresUnix: unixOrZero(v.Expires), UsedBytes: v.Up + v.Down, QuotaBytes: v.Total,
			QuotaReset: v.QuotaReset, NextResetUnix: unixOrZero(v.NextReset), DeviceLimit: v.DeviceLimit, DevicesUsed: v.DevicesUsed, DevicesIdle: v.DevicesIdle,
		},
		SupportURL: set.GetSupportUrl(),
		Options:    pageOptions{ShowAnnouncement: opt.GetShowAnnouncement(), ShowSupport: opt.GetShowSupport(), ShowQR: opt.GetShowQr()},
		Apps:       []pageApp{}, Devices: []pageDevice{},
		Access: pageAccess{Happ: v.AccessHapp, Amnezia: v.AccessAmnezia, Telegram: v.AccessTelegram, TrustTunnel: v.AccessTrustTunnel}, LinkDeviceLimit: store.LinkModeOf(v.LinkMode),
	}
	if d.User.QuotaReset == "" {
		d.User.QuotaReset = access.ResetNone
	}
	for _, a := range set.GetApps() {
		kind := "happ"
		if a.Kind == adminv1.App_APP_AMNEZIA {
			kind = "amnezia"
		}
		d.Apps = append(d.Apps, pageApp{
			Platform: platformName[a.Platform], Kind: kind, Name: a.Name, DownloadURL: a.DownloadUrl,
			AddURL: addURL(a.AddLinkTemplate, link, title), Description: a.Description, Recommended: a.Recommended,
		})
	}
	if subsettings.SelfService(set) && !preview && link != "" {
		d.DevicesEndpoint = link + "/devices"
	}
	for _, dv := range v.Devices {
		own := d.DevicesEndpoint != "" && dv.Kind != "shared" && dv.Kind != "telegram" && dv.Kind != "trusttunnel" // key devices are issued and revoked by the owner
		d.Devices = append(d.Devices, pageDevice{ID: dv.ID, Platform: dv.Platform, Model: dv.Model, App: dv.App, LastSeenUnix: unixOrZero(dv.LastSeen), Online: dv.Online,
			Kind: dv.Kind, CanRemove: own, CanRename: own, OSVersion: dv.OSVersion, Client: dv.Client})
	}
	if opt.GetShowQr() {
		d.QR = pageQROf(link)
	}
	if v.NotifyBot != "" && subsettings.SelfService(set) && !preview && link != "" {
		d.TGNotify = &pageTGNotify{Endpoint: link + "/telegram"}
	}
	for _, k := range v.WireGuard {
		d.WireGuard = append(d.WireGuard, pageWireGuard{ID: k.ID, Platform: k.Platform, Label: k.Label, LastHandshakeUnix: unixOrZero(k.LastHandshake),
			Online: online(k.LastHandshake, now), Stale: k.Stale && k.Ready})
	}
	d.Amnezia = amneziaData(v, link, subsettings.SelfService(set), subsettings.RUDirect(set), preview, now)
	if v.AppTelegram {
		d.Telegram = pageTelegramOf(v, lang, subsettings.ShowNodeNames(set))
	}
	if v.AppTrustTunnel {
		d.TrustTunnel = pageTrustTunnelOf(v, lang, subsettings.ShowNodeNames(set))
	}
	d.Servers = pageServers(v, set, lang)
	d.ServerLoads = serverLoadsOf(d.Servers)
	d.DNS, d.DNSPresets = pageDNSOf(v, set, link, preview), pageDNSPresets(v, lang)
	// "Show announcement" off: the owner's announcements are not sent at all, as the one text is not (an empty list, never null)
	d.Announcements, d.WhatsNew = []pageAnnouncement{}, ex.WhatsNew
	if opt.GetShowAnnouncement() {
		d.Announcement, d.Announcements = set.GetAnnouncement(), ex.Announcements
	}
	d.ServerPicker = pageServerChecks(d.Servers, ex.Reach, lang)
	checks := slices.ContainsFunc(d.Servers, func(s pageNode) bool { return s.Checks != nil })
	d.FAQ = pageFAQOf(lang, faqCondOf(v, opt.GetShowSupport() && set.GetSupportUrl() != "", opt.GetShowQr(), d.DNS.Enabled, checks, d.Servers))
	return d
}

// linkNodes counts the nodes the subscription link carries, for any app (two profiles on one node are one server).
func linkNodes(v access.SubView) int {
	n := 0
	for _, node := range v.Nodes {
		if slices.ContainsFunc(node.Conns, func(c access.SubConn) bool { return c.Way == "link" }) {
			n++
		}
	}
	return n
}

// loadLevel is the level of a load percentage: high from 80 (where the page suggests another server), medium from 50.
func loadLevel(percent int) string {
	switch {
	case percent >= 80:
		return "high"
	case percent >= 50:
		return "medium"
	}
	return "low"
}

// lockedPageData is the page data of a locked page: the brand and the unlock address, no user, no apps, no link.
func lockedPageData(link, title, lang string, b instance.Settings) pageData {
	parts := []string{b.BrandHead}
	if b.BrandTail != "" {
		parts = append(parts, b.BrandTail)
	}
	return pageData{
		V: 1, Lang: lang, Title: title, Brand: pageBrand{Parts: parts, LogoSVG: b.LogoSVG, Accent: b.Accent},
		Apps: []pageApp{}, Devices: []pageDevice{}, ServerLoads: []pageServer{}, Servers: []pageNode{}, DNSPresets: []pageDNSPreset{},
		Announcements: []pageAnnouncement{}, WhatsNew: []pageRelease{}, FAQ: []pageFAQGroup{}, ServerPicker: []pagePick{},
		DNS: pageDNS{RefreshHours: subsettings.DefaultUpdateHours}, Locked: true, UnlockURL: link + "/unlock",
	}
}

// addURL renders an app's one-tap "add" link from its template: {url} is the subscription URL as it is,
// {url_enc} the URL percent-encoded, {name_enc} the subscription title percent-encoded. One pass, so a title
// that itself contains "{url}" is not expanded. "" when the template or the link is empty (the page then
// offers to copy the link).
func addURL(tmpl, link, title string) string {
	if tmpl == "" || link == "" {
		return ""
	}
	return strings.NewReplacer("{url}", link, "{url_enc}", pctEncode(link), "{name_enc}", pctEncode(title)).Replace(tmpl)
}

// pctEncode is url.QueryEscape with %20 for a space (a "+" is not a space in a path or in app schemes).
func pctEncode(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
