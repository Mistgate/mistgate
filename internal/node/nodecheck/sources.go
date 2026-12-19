// Package nodecheck is what a node's agent does for the panel's node checks (proto/mistgate/agent/v1 "NODE CHECKS"). The IP region
// check asks public "me" services what country they see the node in; the address of the node is never put into a request: every
// source below answers about whoever asks.
package nodecheck

import (
	"context"
	"net/netip"
	"net/url"
	"regexp"
)

// The groups of a source (the panel judges each group on its own).
const (
	GeoDB    = "geo_db"
	Services = "services"
	Flags    = "flags"
)

// Why a source gave no value (spec 0.1). Reasons are words of this list only.
const (
	ReasonOK          = "ok"
	ReasonNoAnswer    = "no_answer"     // no connection, a timeout, a refusal to talk
	ReasonLimited     = "limited"       // 429 or 403: the source limits this address
	ReasonParser      = "parser_broken" // an answer came and does not look like it used to
	ReasonNoFamily    = "unsupported_family"
	ReasonUnsupported = "unsupported" // a source id this agent does not know
)

// Flag values.
const (
	Yes           = "yes"
	No            = "no"
	OriginalsOnly = "originals_only"
)

// Source is one place the check asks. Every URL is a "me" request: nothing in it names the node.
type Source struct {
	ID    string
	Group string
	URL   string
	// Plain is a source that has no https at all (ip-api.com's free service): the only one fetched over http, never redirected.
	Plain bool
	// V6 says the source can be reached over IPv6; one that cannot answers unsupported_family on a v6 run.
	V6 bool
	// Page is a web page rather than an API: it gets a browser's User-Agent.
	Page bool
	// Raw lets the parser see a 403: for a flag the refusal itself is the answer. A 429 is never an answer.
	Raw bool
	// Fragile is a source that reads a marker out of a page that changes without notice.
	Fragile bool
	// OptIn is a source that is asked only when the panel names it: an empty list of ids means every source that is not OptIn,
	// so an old panel that sends no list never makes a node call a service the owner has not agreed to.
	OptIn bool

	parse func(Response) (Reading, error)
	// run replaces the one request of parse for a source that needs two (netflix).
	run func(ctx context.Context, c *client) (Reading, error)
}

// Info is what the panel needs to know of a source.
type Info struct {
	ID, Group string
	// Host is the name of the service the source asks (never an address): the owner sees whom a switch lets the node call.
	Host    string
	V6      bool
	Fragile bool
	Plain   bool
	OptIn   bool
}

// Reading is what a source said.
type Reading struct {
	Country string // geo_db and services: ISO 3166-1 alpha-2
	Value   string // flags: yes | no | originals_only
	Egress  netip.Addr
	Anon    string // geo_db: yes | no | "" (a proxy, VPN or Tor, as the source says)
	Type    string // geo_db: hosting | mobile | "" (as the source says)
}

var countryRE = regexp.MustCompile(`^[A-Z]{2}$`)

// The tool's own User-Agent for APIs; a page gets the browser's, because a page answers a tool with a challenge or a stub.
const (
	userAgentAPI     = "Mistgate-NodeCheck/1.0"
	userAgentBrowser = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

// table is the sources, in the order they are asked; the first is the canary. A source is here only with a fixture of a real answer
// in testdata (see testdata/README.md): spotify, ipapi.is and the key-bound services are left out because they have none.
var table = []Source{
	{ID: "cloudflare", Group: GeoDB, URL: "https://www.cloudflare.com/cdn-cgi/trace", V6: true, parse: parseCloudflare},
	{ID: "ipinfo", Group: GeoDB, URL: "https://ipinfo.io/json", V6: false, parse: parseJSONCountry("country")},
	{ID: "ipwho_is", Group: GeoDB, URL: "https://ipwho.is/", V6: true, parse: parseIPWho},
	{ID: "country_is", Group: GeoDB, URL: "https://api.country.is/", V6: true, parse: parseJSONCountry("country")},
	{ID: "geojs", Group: GeoDB, URL: "https://get.geojs.io/v1/ip/country.json", V6: true, parse: parseJSONCountry("country")},
	{ID: "ipquery", Group: GeoDB, URL: "https://api.ipquery.io/?format=json", V6: false, parse: parseIPQuery},
	{ID: "ip2location_io", Group: GeoDB, URL: "https://api.ip2location.io/", V6: true, OptIn: true, parse: parseIP2LocationIO},
	{ID: "ipapi_co", Group: GeoDB, URL: "https://ipapi.co/json/", V6: true, parse: parseIPAPICo},
	{ID: "ip_api", Group: GeoDB, URL: "http://ip-api.com/json/?fields=status,message,countryCode,proxy,hosting,mobile", Plain: true, V6: false, parse: parseIPAPI},

	{ID: "google", Group: Services, URL: "https://www.google.com/", V6: true, Page: true, Fragile: true, parse: parseRegexp(`"MgUcDb":"([A-Z]{2})"`)},
	{ID: "youtube", Group: Services, URL: "https://www.youtube.com/", V6: true, Page: true, Fragile: true, parse: parseRegexp(`"GL":"([A-Z]{2})"`)},
	{ID: "apple", Group: Services, URL: "https://gspe1-ssl.ls.apple.com/pep/gcc", V6: true, parse: parseApple},
	{ID: "steam", Group: Services, URL: "https://store.steampowered.com/", V6: true, Page: true, parse: parseSteam},
	{ID: "ookla", Group: Services, URL: "https://www.speedtest.net/api/js/config-sdk", V6: true, parse: parseOokla},
	{ID: "jetbrains", Group: Services, URL: "https://data.services.jetbrains.com/geo", V6: false, parse: parseJSONCountry("code")},
	{ID: "bing", Group: Services, URL: "https://www.bing.com/search?q=cats", V6: true, Page: true, Fragile: true, parse: parseRegexp(`Region:"([A-Z]{2})"`)},

	{ID: "search_captcha", Group: Flags, URL: "https://www.google.com/search?q=cats", V6: true, Page: true, Raw: true, Fragile: true, parse: parseSearchCaptcha},
	{ID: "youtube_premium", Group: Flags, URL: "https://www.youtube.com/premium", V6: true, Page: true, Raw: true, Fragile: true, parse: parseYouTubeFlag(`"GL":"[A-Z]{2}"`)},
	{ID: "youtube_music", Group: Flags, URL: "https://music.youtube.com/", V6: true, Page: true, Raw: true, Fragile: true, parse: parseYouTubeFlag(`"INNERTUBE_CONTEXT_CLIENT_NAME":67`)},
	{ID: "chatgpt", Group: Flags, URL: "https://api.openai.com/compliance/cookie_requirements", V6: true, Raw: true, parse: parseChatGPT},
	{ID: "reddit_guest", Group: Flags, URL: "https://www.reddit.com/", V6: true, Page: true, Raw: true, parse: parseReddit},
	// URL is for the panel's list of hosts only: the run asks netflixOriginal and netflixLicensed itself (run replaces the one request).
	{ID: "netflix", Group: Flags, URL: netflixOriginal, V6: true, Page: true, Raw: true, run: runNetflix},
}

// Sources lists the table for the panel, which keeps the group of every id and asks for the ones it wants.
func Sources() []Info {
	out := make([]Info, len(table))
	for i, s := range table {
		out[i] = Info{ID: s.ID, Group: s.Group, Host: hostOf(s.URL), V6: s.V6, Fragile: s.Fragile, Plain: s.Plain, OptIn: s.OptIn}
	}
	return out
}

func hostOf(rawurl string) string {
	u, err := url.Parse(rawurl)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// Canary is the source whose silence means the node has no network (or, over IPv6, no IPv6).
const Canary = "cloudflare"
