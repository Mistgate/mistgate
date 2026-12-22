// Package subs serves the public subscription endpoint: GET <prefix>/<token> returns base64 of the user's
// client lines (hysteria2:// and vless:// URIs) with the headers Happ and other Xray/sing-box apps read, or, for a client the
// settings send to the Mihomo format, a Mihomo YAML profile (mihomo.go), to the Xray JSON format an array of Xray configs (xrayjson.go), to the
// sing-box format a sing-box profile (singbox.go; a hidden ?format=xray-json|sing-box on the link picks one of the two for a request); a browser gets the user page. Under the same
// prefix the page's self-service endpoints manage the user's AmneziaWG devices (devices.go), the kl!ck app sends the reports
// of its local server check (probe.go) and a client enrols its device by the link (clientenrol.go). Unknown tokens get the decoy, so the endpoint cannot be told from any other path of the site.
//
// Abuse protection, all in memory and bounded, none of it logging a token or an address:
//   - Per-client-network miss limit: a network that guesses too many unknown links is blocked for a while. A blocked network
//     still gets every link the process knows to exist (TokenIndex), and a small budget of database checks for the rest.
//   - per token: fetches within MinInterval are answered from a cache of the rendered response (no
//     database work), with hourly limits per token and client network and a larger per-token ceiling;
//   - link sharing: distinct client networks (/24, /48) seen per token per day are counted (never stored
//     as addresses), and above SharedNets one subscription_shared_suspect event is written for that day;
//   - self-service writes (add, configs, rotate, revoke, rename a device, pick a DNS): a separate per-token-and-network
//     counter and a larger per-token ceiling, so that the fetch budget above is not shared with them.
package subs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"hash/maphash"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/clientprobe"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/httpserver/ratelimit"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/pagereach"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Source resolves a token; *access.Service implements it.
type Source interface {
	Subscription(ctx context.Context, token string) (access.SubView, error)
}

// TokenChecker lets a Source confirm a cached link without building the subscription view.
//
// The same one-row read that confirms the link also returns the state of the person's page password (generation, removed). A page
// answered from a cached view takes its lock from that fresh state, so a changed or removed password counts at once and the
// check costs no read more than before.
type TokenChecker interface {
	CheckSubscriptionToken(ctx context.Context, token string) (access.PageState, error)
}

var _ TokenChecker = (*access.Service)(nil)

// TokenIndex lets a Source say that a token is one it knows exists, from memory, without a database call. For a request from
// a network blocked for guessing it is what tells a real link the process has not served yet from a guess: a token the
// index knows is served normally, and only the others spend the network's small budget of database checks (takeColdLookup).
type TokenIndex interface {
	KnownSubscriptionToken(ctx context.Context, token string) bool
}

var _ TokenIndex = (*access.Service)(nil)

// FormatSource is a Source that can also render a client format (the Mihomo profile needs the proxies of the Mihomo
// format); *access.Service implements it. A Source without it serves the Mihomo rule the base64 list.
type FormatSource interface {
	SubscriptionWith(ctx context.Context, token string, opt access.SubOptions) (access.SubView, error)
}

// Events receives the "link shared" and "answer too large" signals; *store.Store implements it.
type Events interface {
	InsertEvent(ctx context.Context, e store.EventRow) error
	RecordSubscriptionLarge(ctx context.Context, userID, format string, bytes int, gzip bool, now time.Time) error
}

// Routing supplies the Happ `routing` header value for a user (the effective DNS preset rendered as a Happ
// routing profile); the DNS module implements it. "" = send no header. opts (dns.NoAdList) change what the profile carries.
type Routing interface {
	HappRouting(ctx context.Context, userID string, opts ...dns.RoutingOption) (string, error)
}

// EventSharedSuspect is the event code written when one link is used from many networks.
const EventSharedSuspect = "subscription_shared_suspect"

// largeAnswerBytes: some mobile networks cut a TLS connection to foreign hosts after 16 KB. The handshake with its certificates takes
// 2 to 4 KB of them, so an answer over 12 KB may never arrive whole.
const largeAnswerBytes = 12 << 10

// Config of the handler. Zero values of the limits mean the defaults below; a negative value switches
// that protection off.
type Config struct {
	// Prefix is the secret path prefix the handler is mounted under ("/k3xq8"). It is stripped from the
	// request path when present, so the handler works whether or not the mux already stripped it.
	Prefix string
	// Title is the subscription name apps show (profile-title) when neither the settings nor Brand give one.
	Title string
	// BaseURL is the public subscription address up to and including the prefix ("https://sub.example.com/k3xq8");
	// the user's link is BaseURL + "/" + token. Empty: derived from the request (Host, TLS), good enough for tests.
	BaseURL string
	// BaseURLFunc, when set, is BaseURL of the moment and wins over it: a panel whose public address changes while it runs
	// (a subscription host, design/adr/0018-panel-behind-nat.md).
	BaseURLFunc func() string

	// Settings is the subscription settings cache (what the admin edits); nil = the built-in defaults.
	Settings *subsettings.Cache
	// Brand returns the instance brand at request time (a rename shows up without a restart, within
	// BrandTTL); nil = a brand named Title.
	Brand func(ctx context.Context) (instance.Settings, error)
	// Routing, if set, adds the Happ `routing` header for Happ-like clients.
	Routing Routing
	// DNS resolves the DNS preset of a user's link apps for the dns section of the Mihomo, Xray JSON and sing-box profiles; nil =
	// the Routing when it can do that (HappRouting's can), else the profile has no dns section.
	DNS Effective
	// Dist holds the build with sub.html (the user page); nil = the embedded web/dist. When the page is not
	// there or has the wrong shape, browsers get the base64 list and one line is logged.
	Dist fs.FS

	// ClientIP returns the client address of a request; the default is auth.ClientIPFrom of the request
	// context (the public listener resolves it under the trusted-proxy rules). An invalid address
	// (unknown client) is never limited or counted.
	ClientIP func(*http.Request) netip.Addr
	// ClientASN is an in-process lookup against the VPS edition's networks table. It is called only for X-Mistgate-Direct: 1;
	// nil in the edge edition and when no trusted table is loaded.
	ClientASN func(netip.Addr) uint32
	// Events, if set, receives subscription_shared_suspect events. Log, if set, gets their write errors.
	Events Events
	Log    *slog.Logger
	// AfterResponse runs work that must not delay a response (on Cloudflare the Worker waits for it); nil = a goroutine.
	AfterResponse func(func())
	// Limiter is the shared backend for security-sensitive subscription limits. Nil uses bounded in-memory state.
	Limiter securitylimit.Limiter
	// ProbeReports keeps the reports of the kl!ck probe (POST <prefix>/<token>/probe). The owner's switch is read with the
	// settings (Settings.ProbeReports); while it is on, the app answers carry Probe-Report. Nil = the panel takes none.
	ProbeReports ProbeStore
	// ClientDebug keeps the logs people send for support (POST <prefix>/client/debug, internal/panel/clientdebug); sync tells the app
	// about it. Nil in the Cloudflare edition: sync says debug.intake false and the route answers 403 debug_off.
	ClientDebug ClientDebug
	// ClientEvents serves the notifications of the app in sync (telegram.UserAppSync): it records the device's "notify" switch and
	// returns the events of a client that announced "events=1" in X-Mistgate-Caps. Called only when the client said either; nil = the
	// panel has none, sync is the same as before. An error is logged and sync goes on without the events.
	ClientEvents func(ctx context.Context, dev store.AccessDevice, now time.Time, n access.ClientNotify) ([]store.UserAppEvent, error)
	// Mirror keeps the answers of the apps for the subscription mirrors; nil = none.
	Mirror Mirror
	// ClientDebugSlotWait is how long a delivery of logs waits for the one slot of the process (it unpacks, cleans and stores one at a
	// time); zero = 8 seconds. ClientDebugAttemptsPerHour is how many deliveries a person may bring to the reading of the body in an
	// hour, broken ones too; zero = 6, negative = no limit.
	ClientDebugSlotWait        time.Duration
	ClientDebugAttemptsPerHour int
	// ClientDebugReaders is how many bodies of deliveries of logs are read at once (each is held in memory up to ClientDebugMaxWire, from
	// one device at a time); one more is refused with 503 retry before its body is read. Zero = 8.
	ClientDebugReaders int
	// Announcements lists the owner's announcements for the user page (the store's); nil = none. Releases lists the releases the running panel has
	// reached, newest first, for "What's new" (the Updates screen's notes); nil = none. Reach reads what the node checks know of nodes, for
	// "what opens on this server"; nil = no checks on the page (the Cloudflare edition). A failing source shows nothing and is logged.
	Announcements func(ctx context.Context) ([]store.Announcement, error)
	Releases      func() []Release
	Reach         pagereach.Source
	// Now is the clock (tests); default time.Now.
	Now func() time.Time

	MissLimit   int           // unknown tokens per MissWindow before the block; default 20
	MissWindow  time.Duration // default 1 minute
	BlockFor    time.Duration // default 15 minutes
	MinInterval time.Duration // cache lifetime of a token's data; default 10 seconds
	MaxPerHour  int           // fetches per token and client network per hour; default 60; token ceiling is 600
	SharedNets  int           // distinct client networks per token per day before the event; default 8
	MaxKeys     int           // clients and tokens tracked per table (memory bound); default securitylimit.DefaultMaxKeysPerName
	// MaxWritesPerHour is the self-service writes (device add, configs, rotate, revoke, rename, pick a DNS) per token and client
	// network an hour; default 20, with a 100 per-token ceiling. Negative disables both. Separate from MaxPerHour.
	MaxWritesPerHour int
	// MaxEnrolsPerHour is the client API enrolments (POST <link>/client/enrol) per link an hour, on top of the writes above;
	// default enrolPerHour, negative = no limit (tests).
	MaxEnrolsPerHour int
	BrandTTL         time.Duration // how long a read of the brand is reused; default 5 seconds

	// PageKey is the key of the page passwords and their cookies (vault.Derive(pagepass.KeyLabel)). Empty = the
	// page never asks for a password. With a key, the page and its self-service calls are gated while the
	// settings say so (subsettings.PagePassword); the subscription itself never is.
	PageKey []byte
	// UnlockTries is how many password entries one token and client network get within UnlockWindow before the answer is
	// "try later"; defaults 5 and 10 minutes, with a 50 per-token ceiling. UnlockTries negative disables both.
	UnlockTries  int
	UnlockWindow time.Duration
}

func (c *Config) defaults() {
	if c.ClientIP == nil {
		c.ClientIP = func(r *http.Request) netip.Addr { return auth.ClientIPFrom(r.Context()) }
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.MissLimit == 0 {
		c.MissLimit = 20
	}
	if c.MissWindow == 0 {
		c.MissWindow = time.Minute
	}
	if c.BlockFor == 0 {
		c.BlockFor = 15 * time.Minute
	}
	if c.MinInterval == 0 {
		c.MinInterval = 10 * time.Second
	}
	if c.MaxPerHour == 0 {
		c.MaxPerHour = 60
	}
	if c.SharedNets == 0 {
		c.SharedNets = 8
	}
	if c.MaxKeys <= 0 {
		c.MaxKeys = securitylimit.DefaultMaxKeysPerName
	}
	if c.MaxWritesPerHour == 0 {
		c.MaxWritesPerHour = 20
	}
	if c.MaxEnrolsPerHour == 0 {
		c.MaxEnrolsPerHour = enrolPerHour
	}
	if c.DNS == nil {
		c.DNS, _ = c.Routing.(Effective)
	}
	if c.UnlockTries == 0 {
		c.UnlockTries = 5
	}
	if c.UnlockWindow == 0 {
		c.UnlockWindow = 10 * time.Minute
	}
	if c.BrandTTL == 0 {
		c.BrandTTL = 5 * time.Second
	}
	if c.Limiter == nil {
		c.Limiter = securitylimit.NewMemory(c.Now, c.MaxKeys)
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
}

const (
	// Hours between automatic refreshes by the app for users without access: short, so that an admin's fix
	// (quota raised, term extended) reaches them soon. Fixed value, not a setting.
	updateHoursNoAccess = 1

	// announceMax is the longest announcement Happ displays (characters).
	announceMax = 200

	tokenMin, tokenMax = 20, 64 // the issued tokens are 43 characters; anything outside is not ours

	maxFetchesPerTokenHour = 600
	maxWritesPerTokenHour  = 100
	maxUnlocksPerToken     = 50

	// The database checks a blocked network may spend on a token nothing vouches for (takeColdLookup): 30 at once, then one
	// every two seconds, so at most 60 in any minute.
	coldTokenLookupBurst  = 30
	coldTokenLookupRefill = 2 * time.Second
)

// tokenState is what is remembered about one valid token. Nothing in it is an address.
type tokenState struct {
	mu       sync.Mutex
	userName string

	cached map[viewKey]cachedView // the data of the last fetch per view format and device, reused for MinInterval
	expire *time.Timer            // empties cached MinInterval after the last fetch (see remember)

	day      int64               // unix day of nets
	nets     map[uint64]struct{} // keyed hashes of the networks seen today, capped
	reported bool                // the event for this day was written
	largeDay int64               // unix day the subscription_large event was last handed to the store
}

// viewKey says whose view a cached fetch is. A device has credentials of its own, so a view is the device's: two HWIDs
// within MinInterval must not be served each other's keys. hwid is the canonical HWID of the request ("" for none).
type viewKey struct {
	format    plugin.ClientFormat
	hwid      string
	noLinkAWG bool
}

// maxCachedViews bounds the views one token keeps: MaxPerHour fetches an hour bound it too, but that limit can be off.
const maxCachedViews = 64

// cachedView is one cached fetch.
type cachedView struct {
	v   *access.SubView
	at  time.Time
	app bool // made for an app's fetch (the device was touched, no page data); else for the page
}

type handler struct {
	*common
	src    Source
	fsrc   FormatSource // src when it can render a format, else nil
	dev    Devices      // src when it manages devices, else nil
	pdns   PageDNS      // src when it takes the DNS pick of the page, else nil
	ptg    PageTelegram // src when it serves the Telegram notifications block of the page, else nil
	enrol  ClientEnrol  // src when it enrols client API devices, else nil
	client ClientAPI    // src when it serves client API sync and leave, else nil
	cop    *http.CrossOriginProtection
	decoy  http.Handler
	prefix string

	debugBusy    sync.Map      // device id -> struct{}: the devices whose delivery of logs is being read
	debugReaders chan struct{} // the places of the bodies being read (ClientDebugReaders)

	seed   maphash.Seed
	tokens *ratelimit.Map[*tokenState]
}

// Handler returns the subscription endpoint. decoy answers everything that is not a valid request for a
// known token.
func Handler(src Source, decoy http.Handler, cfg Config) http.Handler {
	cfg.defaults()
	c := newCommon(cfg)
	h := &handler{
		common: c, src: src, decoy: decoy, cop: http.NewCrossOriginProtection(),
		prefix: strings.TrimRight(cfg.Prefix, "/"),
		seed:   maphash.MakeSeed(),
		tokens: ratelimit.NewMap[*tokenState](cfg.MaxKeys),
	}
	h.fsrc, _ = src.(FormatSource)
	h.dev, _ = src.(Devices)
	h.pdns, _ = src.(PageDNS)
	h.ptg, _ = src.(PageTelegram)
	h.enrol, _ = src.(ClientEnrol)
	h.client, _ = src.(ClientAPI)
	readers := cfg.ClientDebugReaders
	if readers <= 0 {
		readers = 8
	}
	h.debugReaders = make(chan struct{}, readers)
	return h
}

// checkOrigin is the cross-origin check of a request that changes something. Behind a proxy that rewrites Host the Origin of
// a browser is still the public address, which is trusted: the one of the moment, which can change while the panel runs.
func (h *handler) checkOrigin(r *http.Request) error {
	if o := r.Header.Get("Origin"); o != "" && o == originOf(h.baseURL()) {
		return nil
	}
	return h.cop.Check(r)
}

// originOf is "scheme://host[:port]" of a base URL, "" when it has none.
func originOf(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	now := h.cfg.Now()
	ip := h.cfg.ClientIP(r)
	client := ""
	if ip.IsValid() {
		client = auth.SourceKey(ip)
	}
	if route := clientAPIRoute(r, h.prefix); route != "" {
		h.serveClientAPI(w, r, route, client)
		return
	}
	token, sub, ok := routeOf(r, h.prefix)
	checkedColdToken := false
	var coldPage access.PageState // the page password state the cold lookup read
	if client != "" && h.blocked(r.Context(), client) {
		if !ok {
			h.decoy.ServeHTTP(w, r)
			return
		}
		if _, known := h.tokens.Get(token); !known && !h.indexed(r.Context(), token) {
			// Neither served by this process nor known to its index: a stranger's guess or a link the index has not seen yet.
			// Both get the decoy, except for the few lookups the network's budget allows, which find the second kind.
			checker, ok := h.src.(TokenChecker)
			if !ok || !h.takeColdLookup(r.Context(), client) {
				h.decoy.ServeHTTP(w, r)
				return
			}
			page, err := checker.CheckSubscriptionToken(r.Context(), token)
			if errors.Is(err, access.ErrUnknownToken) {
				h.decoy.ServeHTTP(w, r)
				return
			}
			if err != nil {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			checkedColdToken, coldPage = true, page
		}
	}
	if !ok {
		h.miss(r.Context(), client)
		h.decoy.ServeHTTP(w, r)
		return
	}
	if IsLinkPreview(r.UserAgent()) {
		// A link pasted into a chat: the messenger's server opens it for a preview. It gets the decoy, and the person's
		// subscription, devices and limits never see it.
		h.decoy.ServeHTTP(w, r)
		return
	}
	switch {
	case sub == "unlock":
		h.serveUnlock(w, r, token, client, now)
		return
	case sub == "dns":
		h.serveDNS(w, r, token, client, now)
		return
	case sub == "probe":
		h.serveProbe(w, r, token, client, now)
		return
	case sub == "telegram" || strings.HasPrefix(sub, "telegram/"):
		h.serveTelegram(w, r, token, sub, client, now)
		return
	case sub == "client/enrol":
		h.serveEnrol(w, r, token, client, now)
		return
	case sub != "":
		h.serveDevices(w, r, token, sub, client, now)
		return
	}

	// What the client gets decides which view of the user is built: the Mihomo profile, the Xray JSON array and the
	// sing-box profile need the outbounds of their own format (the Mihomo one also gives the device that fetches it its AWG
	// credentials), everything else the URI list.
	set := h.settings(r.Context())
	_, sf, _ := Choose(set, r.UserAgent())
	sf = formatParam(r, sf)
	format := viewFormat(sf, h.fsrc != nil)
	noLinkAWG := !subsettings.LinkAWG(set)

	// Only an app counts as "the app received the subscription": a browser (the page, or the decoy) does not.
	app := sf != adminv1.SubFormat_SUB_FORMAT_USER_PAGE && sf != adminv1.SubFormat_SUB_FORMAT_DECOY
	var hint access.DeviceHint
	if app {
		hint = deviceHint(r) // a browser has no device to report
	}
	key := viewKey{format: format, hwid: hint.HWID, noLinkAWG: format == plugin.FormatMihomo && noLinkAWG}
	st, known := h.tokens.Get(token)
	admitted := false
	if known {
		res, retry, suspect := st.admit(r.Context(), h, token, client, ip, now, key, app)
		if retry > 0 {
			tooMany(w, retry)
			return
		}
		if suspect != "" {
			h.suspect(suspect)
		}
		if res != nil {
			checker, ok := h.src.(TokenChecker)
			page := coldPage
			if !ok {
				res = nil // a source that cannot confirm the token cannot serve a cached view
			} else if !checkedColdToken {
				var err error
				if page, err = checker.CheckSubscriptionToken(r.Context(), token); errors.Is(err, access.ErrUnknownToken) {
					h.tokens.Delete(token)
					h.miss(r.Context(), client)
					h.decoy.ServeHTTP(w, r)
					return
				} else if err != nil {
					http.Error(w, "internal error", http.StatusInternalServerError)
					return
				}
			}
			if res != nil {
				view := *res
				view.Page = page // the cached view may hold an older password state; the check above just read the current one
				h.notSupported(w, r, hint, app)
				h.respondMeasured(w, r, token, view, set, sf, format, st, app, now)
				return
			}
		}
		admitted = true
	}

	made := h.cfg.Now()
	v, err := h.fetch(r.Context(), token, format, hint, app, !app, noLinkAWG)
	if errors.Is(err, access.ErrUnknownToken) {
		h.tokens.Delete(token) // a rotated or deleted link stops being remembered
		if !checkedColdToken {
			h.miss(r.Context(), client)
		}
		h.decoy.ServeHTTP(w, r)
		return
	}
	if err != nil {
		// Not logged here: the access module logged the cause, and this handler must never write a
		// token or an address anywhere.
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if !admitted {
		st = h.tokens.GetOrCreate(token, func() *tokenState { return &tokenState{} })
		if _, retry, suspect := st.admit(r.Context(), h, token, client, ip, now, key, app); retry > 0 {
			tooMany(w, retry)
			return
		} else if suspect != "" {
			h.suspect(suspect)
		}
	}
	st.remember(v, key, now, app, h.cfg.MinInterval)
	h.notSupported(w, r, hint, app)
	h.respondMeasured(w, r, token, v, set, sf, format, st, app, now)
	if app {
		h.keepForMirrors(r, token, v, set, sf, format, hint, made)
	}
}

// notSupported tells an app that sent an X-HWID header the panel cannot use (not [A-Za-z0-9=-]{10,64}) that it was taken for
// an app with no device ID: X-Hwid-Not-Supported, as Remnawave does. The view is the one of a request without a HWID (and may
// come from the cache), so the header is set apart from it.
func (h *handler) notSupported(w http.ResponseWriter, r *http.Request, hint access.DeviceHint, app bool) {
	if app && hint.HWID == "" && firstHeader(r, "X-Hwid") != "" {
		w.Header().Set(subhdr.XHwidNotSupported, "true")
	}
}

// fetch builds the view of a token in a format; a Source that cannot render formats gets the URI list. touch: an app
// asked, so its device is made and marked as having received the subscription (the page view and its calls write nothing).
// device is what the app says about itself. page: the view carries the data only the page shows (the DNS of each server);
// an app's fetch and the checks of a call do without it.
func (h *handler) fetch(ctx context.Context, token string, format plugin.ClientFormat, device access.DeviceHint, touch, page, noLinkAWG bool) (access.SubView, error) {
	if h.fsrc == nil {
		return h.src.Subscription(ctx, token)
	}
	var name func(access.SubServer) string
	if page {
		settings, lang := h.settings(ctx), h.brand(ctx).Language
		template, showNode := pageNameTemplate(settings), subsettings.ShowNodeNames(settings)
		name = func(server access.SubServer) string {
			if !showNode {
				server.Node = "" // what a server without a country falls back to
			}
			return remarks([]access.SubServer{server}, template, lang)[0]
		}
	}
	return h.fsrc.SubscriptionWith(ctx, token, access.SubOptions{
		Format: format, Device: device, NoTouch: !touch, NoPageData: !page, NoLinkAWG: noLinkAWG,
		IncludeTrustTunnel: page, Name: name,
		IncludeEffectiveDNS: format != plugin.FormatURIList && h.cfg.DNS != nil,
	})
}

// remember keeps the user name and, for keep (MinInterval), the data of a fetch per view format and device; app: an app's
// fetch made it. The data is dropped keep after the last fetch: it is never served later, and a token that is not fetched
// again soon (apps refresh about hourly) would hold it, a few KB per user, for as long as the panel runs.
func (st *tokenState) remember(v access.SubView, key viewKey, now time.Time, app bool, keep time.Duration) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.userName = v.UserName
	if key.format == plugin.FormatMihomo {
		for old := range st.cached {
			if old.format == key.format && old.hwid == key.hwid && old.noLinkAWG != key.noLinkAWG {
				delete(st.cached, old) // the switch changed the view; an older response may hold a revoked peer
			}
		}
	}
	if keep <= 0 {
		return
	}
	if st.cached == nil {
		st.cached = map[viewKey]cachedView{}
	}
	if _, replaced := st.cached[key]; !replaced && len(st.cached) >= maxCachedViews {
		return // a flood of different HWIDs: the ones already kept stay, the rest are rendered each time
	}
	st.cached[key] = cachedView{v: &v, at: now, app: app}
	if st.expire == nil {
		st.expire = time.AfterFunc(keep, st.drop)
	} else {
		st.expire.Reset(keep) // a timer firing during this call may drop this view early: one more render, never a stale answer
	}
}

// answerCounter captures the headers at the first write and counts bytes actually written.
type answerCounter struct {
	http.ResponseWriter
	bytes       int
	gzip        bool
	wroteHeader bool
}

func (w *answerCounter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.bytes = 17
		for name, values := range w.Header() {
			for _, value := range values {
				w.bytes += len(name) + len(value) + 4
			}
		}
		w.gzip = w.Header().Get(subhdr.ContentEncoding) == "gzip"
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerCounter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

// respondMeasured is respond that, for an app's GET, counts the bytes on the wire (headers estimated, body as sent) and records the
// subscription_large event above largeAnswerBytes. The store keeps it to one a day per person; largeDay only saves its queries.
func (h *handler) respondMeasured(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings, sf adminv1.SubFormat, format plugin.ClientFormat, st *tokenState, app bool, now time.Time) {
	if !app || r.Method != http.MethodGet || h.cfg.Events == nil {
		h.respond(w, r, token, v, set, sf, format)
		return
	}
	cw := &answerCounter{ResponseWriter: w}
	h.respond(cw, r, token, v, set, sf, format)
	if cw.bytes <= largeAnswerBytes {
		return
	}
	st.mu.Lock()
	day := now.UTC().Unix() / 86400
	seen := st.largeDay == day
	st.largeDay = day
	st.mu.Unlock()
	if seen {
		return
	}
	name := "list"
	switch format {
	case plugin.FormatMihomo:
		name = "mihomo"
	case plugin.FormatXrayJSON:
		name = "xray-json"
	case plugin.FormatSingbox:
		name = "sing-box"
	}
	h.after(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := h.cfg.Events.RecordSubscriptionLarge(ctx, v.UserID, name, cw.bytes, cw.gzip, now); err != nil && h.cfg.Log != nil {
			h.cfg.Log.Warn("write subscription event", "code", "subscription_large_event_write_failed", "err", err)
		}
	})
}

// respond renders the answer for a valid token from its data, the settings and the brand of this moment
// (only the data is cached, so an edit of the settings or a rename shows up without waiting for MinInterval).
// sf is the format chosen for this request, format the one the view was built in (the URI list unless the Source can
// render the format sf asks for).
func (h *handler) respond(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings, sf adminv1.SubFormat, format plugin.ClientFormat) {
	switch sf {
	case adminv1.SubFormat_SUB_FORMAT_DECOY:
		h.decoy.ServeHTTP(w, r) // "pretend the link does not exist"
		return
	case adminv1.SubFormat_SUB_FORMAT_USER_PAGE:
		if h.page != nil {
			if h.gated(set, v.Page) && !h.unlocked(r, token, v.Page) {
				h.writeLocked(w, r, h.link(r, token))
				return
			}
			h.writePage(w, r, v, h.link(r, token), "'none'", false)
			return
		}
		h.noPage.Do(func() {
			h.cfg.Log.Warn("user page is not available, serving the base64 list to browsers", "code", "subscription_page_unavailable", "err", h.pageErr)
		})
	case adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML:
		if format == plugin.FormatMihomo { // a Source without formats leaves the rule on the base64 list
			h.writeMihomo(w, r, token, v, set)
			return
		}
	case adminv1.SubFormat_SUB_FORMAT_XRAY_JSON:
		if format == plugin.FormatXrayJSON {
			h.writeXrayJSON(w, r, token, v, set)
			return
		}
	case adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON:
		if format == plugin.FormatSingbox {
			h.writeSingbox(w, r, token, v, set)
			return
		}
	}
	h.writeList(w, r, token, v, set)
}

// viewFormat is the format the view of a request is built in for the serving format sf: the Xray JSON and sing-box outbounds,
// the Mihomo proxies, else the URI list (also when the Source cannot render formats: canFormat false).
func viewFormat(sf adminv1.SubFormat, canFormat bool) plugin.ClientFormat {
	if canFormat {
		switch sf {
		case adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML:
			return plugin.FormatMihomo
		case adminv1.SubFormat_SUB_FORMAT_XRAY_JSON:
			return plugin.FormatXrayJSON
		case adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON:
			return plugin.FormatSingbox
		}
	}
	return plugin.FormatURIList
}

// formatParam is the hidden ?format= of the link (xray-json, sing-box): it picks the JSON format for this request whatever the
// User-Agent rules say, so that a format can be tried in an app that no rule names, before a rule is written for it. It grants
// nothing beyond what a rule can: a decoy stays the decoy, an unknown value is ignored, and it is read only after the token was
// found (an unknown token gets the decoy whatever the query says). The user page never shows a link with it.
func formatParam(r *http.Request, sf adminv1.SubFormat) adminv1.SubFormat {
	if r.URL.RawQuery == "" || sf == adminv1.SubFormat_SUB_FORMAT_DECOY {
		return sf
	}
	switch r.URL.Query().Get("format") {
	case "xray-json":
		return adminv1.SubFormat_SUB_FORMAT_XRAY_JSON
	case "sing-box":
		return adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON
	}
	return sf
}

// appNote is the one entry an app gets instead of servers, "" while it gets servers: the reason the subscription does not work
// (stateNote); for the link list the Mihomo-only servers; for the JSON formats, which never answer an active person with nothing,
// that none of their servers work in this app (noServersNote).
func (h *handler) appNote(v access.SubView, lang string, format plugin.ClientFormat) string {
	if note := stateNote(v, lang, h.cfg.Now()); note != "" {
		return note
	}
	if format == plugin.FormatXrayJSON || format == plugin.FormatSingbox {
		if v.Status == access.StatusActive && len(v.Lines) == 0 {
			return noServersNote(lang)
		}
		return ""
	}
	return mihomoOnlyNote(v, lang)
}

// linkPreset is the DNS preset the document of a link carries (Mihomo, Xray JSON, sing-box): the one read with the view, else the
// preset of the user's link apps; nil when there is none (no DNS module, or it failed: the document has no dns section).
func (h *handler) linkPreset(ctx context.Context, v access.SubView) *dns.Preset {
	return linkPresetOf(ctx, v, h.cfg.DNS, h.cfg.Log)
}

// linkPresetOf is linkPreset for whoever has the DNS module (e may be nil).
func linkPresetOf(ctx context.Context, v access.SubView, e Effective, log *slog.Logger) *dns.Preset {
	if v.EffectiveDNS != nil {
		return v.EffectiveDNS
	}
	if e == nil || v.UserID == "" {
		return nil
	}
	pre, err := e.LinkEffective(ctx, v.UserID)
	if err != nil {
		log.Warn("profile: no dns section", "code", "subscription_dns_unavailable", "err", err)
		return nil
	}
	return &pre
}

// happPing is the ping-type value of each choice of SubscriptionSettings.happ_ping; the app's default has none.
var happPing = map[adminv1.HappPing]string{adminv1.HappPing_HAPP_PING_TCP: "tcp"}

// headers sets what every subscription answer carries: the name, usage and term the apps show, the refresh
// interval, the user's page and the announcement and support link. format is the one of the answer (the Happ and INCY `routing`
// header is set by writeList: it goes out with the link list only).
func (h *handler) headers(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings, b instance.Settings, format plugin.ClientFormat) {
	ctx := r.Context()
	hd := w.Header()
	hd[subhdr.CacheControl] = headerCacheNoStore[:1:1]
	hd[subhdr.XContentTypeOptions] = headerNoSniff[:1:1]
	hd.Set(subhdr.ProfileTitle, b64(h.title(set, b)))
	hd.Set(subhdr.SubscriptionUserinfo, userinfo(v))
	hours := int(set.GetUpdateIntervalHours())
	if hours == 0 {
		hours = subsettings.DefaultUpdateHours
	}
	if v.Status != access.StatusActive || v.Refusal != "" {
		hours = updateHoursNoAccess
	}
	hd.Set(subhdr.ProfileUpdateInterval, strconv.Itoa(hours))
	hd.Set(subhdr.ProfileWebPageURL, h.link(r, token))
	ann := set.GetAnnouncement()
	if note := h.appNote(v, b.Language, format); note != "" {
		ann = note // the reason the app stopped working is the announcement that matters now
	}
	if a := cutAnnounce(ann, announceMax); a != "" {
		hd.Set(subhdr.Announce, b64(a))
	}
	if u := set.GetSupportUrl(); u != "" {
		hd.Set(subhdr.SupportURL, u)
	}
	if h.probeOn(ctx) {
		// kl!ck sends the reports of its local server check only to a panel that says it takes them, and of what version.
		hd.Set(subhdr.ProbeReport, strconv.Itoa(clientprobe.Version))
	}
	if clientCapsPresent(r) && h.cfg.Settings != nil && h.cfg.Settings.ClientAPIEnabled(ctx) {
		// This is written only by the app response writers; the public HTML page has its own writer above.
		hd.Set(subhdr.MistgateClientAPI, "1")
	}
	if v.Refusal != "" {
		// The headers of Remnawave, 3x-ui and v2RayTun, so the apps that read them say the same: the HWID check is on, and
		// the limit is reached or the app has no device ID to give. A blocked device gets neither: the limit is not why,
		// and an app that reads the flag would tell the person to free a place; the announcement says what happened.
		hd.Set(subhdr.XHwidActive, "true")
		switch v.Refusal {
		case access.RefusalNoDeviceID:
			hd.Set(subhdr.XHwidNotSupported, "true")
		case access.RefusalDeviceLimit:
			hd.Set(subhdr.XHwidMaxDevicesReached, "true")
		}
		hd.Set(subhdr.XHwidLimit, strconv.Itoa(v.DeviceLimit))
	}
	if ping, ok := happPing[set.GetHappPing()]; ok && isHapp(r.UserAgent()) {
		// The headers the old Remnawave setups sent Happ: how to ping the servers, show the delay in ms, and whether to ping
		// when the app opens. Only Happ reads them, and only when the owner chose something other than the app's default.
		hd.Set(subhdr.PingType, ping)
		hd.Set(subhdr.PingResult, "time")
		onOpen := "0"
		if set.GetHappPingOnOpen() {
			onOpen = "1"
		}
		hd.Set(subhdr.SubscriptionPingOnopenEnabled, onOpen)
	}
	if v.Status == access.StatusActive && v.Refusal == "" {
		// The owner's own headers go with an answer that serves the person, never with a refusal or a note that says why there are no
		// servers.
		setOwnHeaders(hd, subsettings.ResponseHeadersFor(set, v.GroupID, formatOf(format)))
	}
}

// setOwnHeaders puts the owner's headers into the answer under the name the owner wrote (a header name is case-insensitive and the
// apps that read these may want their own spelling). It is the one place that names a header by data, not by a subhdr constant:
// the settings do not take a name of subhdr.Reserved, which is every name the code of this package sets.
func setOwnHeaders(dst http.Header, list []subsettings.SentHeader) {
	for _, e := range list {
		dst[e.Name] = []string{e.Value}
	}
}

func clientCapsPresent(r *http.Request) bool {
	for _, value := range r.Header.Values("X-Mistgate-Caps") {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

// mihomoProfileOf is what the Mihomo profile of a view is built from: the proxies of the view (named like the base64 list names its
// servers, never with the load percentage: see remarks), or the one entry that says why there are none. The preset is the caller's.
func mihomoProfileOf(v access.SubView, set *adminv1.SubscriptionSettings, title, lang string, now time.Time, log *slog.Logger) mihomoProfile {
	p := mihomoProfile{title: title, groupID: v.GroupID, lines: v.Lines, autoSelect: subsettings.LinkAutoSelect(set), autoSecs: subsettings.LinkAutoInterval(set), log: log}
	if note := stateNote(v, lang, now); note != "" {
		p.lines, p.names, p.note = []string{placeholderProxy}, []string{note}, true
	} else if !subsettings.LinkAWG(set) && len(v.Lines) == 0 && len(v.AWGProfiles) > 0 {
		p.lines, p.names, p.note = []string{placeholderProxy}, []string{noServersNote(lang)}, true
	} else if len(v.Servers) == len(v.Lines) && len(v.Servers) > 0 {
		p.names = remarks(v.Servers, set.GetServerNameTemplate(), lang)
	}
	return p
}

// writeMihomo answers with the Mihomo YAML profile: the template of the person's group around their servers (see
// subsettings.MihomoTemplateFor), else the built-in profile: the servers, one select group and the dns section of the user's
// effective preset. A person who gets a note instead of servers, or has none, gets the built-in profile. gzip when the client accepts it.
func (h *handler) writeMihomo(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings) {
	ctx := r.Context()
	b := h.brand(ctx)
	p := mihomoProfileOf(v, set, h.title(set, b), b.Language, h.cfg.Now(), h.cfg.Log)
	p.preset = h.linkPreset(ctx, v)
	var tplName, tplText string
	if t := subsettings.MihomoTemplateFor(set, v.GroupID); t != nil {
		tplName, tplText = t.Name, t.Yaml
	}
	body, _, _, err := p.render(tplName, tplText)
	if err != nil {
		code := "subscription_mihomo_render_failed"
		if errors.Is(err, subsettings.ErrMihomoFilterBudget) {
			code = "mihomo_template_filter_budget"
		}
		h.cfg.Log.Error("mihomo profile", "code", code, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.writeDocument(w, r, token, v, set, b, headerContentTypeYAML, body, plugin.FormatMihomo)
}

// writeDocument sends a profile (Mihomo YAML, Xray JSON, sing-box JSON): the headers every answer carries, the content type, the
// file name the app saves it under, and gzip when the client accepts it.
func (h *handler) writeDocument(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings, b instance.Settings, contentType []string, body []byte, format plugin.ClientFormat) {
	h.headers(w, r, token, v, set, b, format)
	hd := w.Header()
	hd[subhdr.ContentType] = contentType[:1:1]
	hd.Set(subhdr.ContentDisposition, "attachment; filename*=UTF-8''"+pctEncode(h.title(set, b)))
	if _, ok := hd[subhdr.Vary]; ok {
		hd.Add(subhdr.Vary, "Accept-Encoding")
	} else {
		hd[subhdr.Vary] = headerVaryAcceptEncoding[:1:1]
	}
	if acceptsGzip(r) {
		body = gzipped(body)
		hd[subhdr.ContentEncoding] = headerContentEncodingGzip[:1:1]
	}
	w.Write(body)
}

// writeList answers with the base64 list of share links and the headers apps read.
func (h *handler) writeList(w http.ResponseWriter, r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings) {
	b := h.brand(r.Context())
	h.headers(w, r, token, v, set, b, plugin.FormatURIList)
	// The Happ and INCY routing profile goes with the link list only (the other formats carry their own DNS, and the app's routing
	// profile is global: it would act on the person's other subscriptions too). A link too long for the header is a line after the servers.
	rt := h.routing(r, v, set)
	if rt.Header != "" {
		w.Header().Set(subhdr.Routing, rt.Header)
	}
	lines := h.lines(v, set, b, isHapp(r.UserAgent()))
	if rt.Body != "" && v.Refusal == "" {
		lines = append(lines[:len(lines):len(lines)], rt.Body)
	}
	w.Header()[subhdr.ContentType] = headerContentTypePlainText[:1:1]
	body := []byte(base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n"))))
	hd := w.Header()
	if _, ok := hd[subhdr.Vary]; ok {
		hd.Add(subhdr.Vary, "Accept-Encoding")
	} else {
		hd[subhdr.Vary] = headerVaryAcceptEncoding[:1:1]
	}
	if acceptsGzip(r) {
		body = gzipped(body)
		hd[subhdr.ContentEncoding] = headerContentEncodingGzip[:1:1]
	}
	w.Write(body)
}

// lines are the share links with their remarks (server names) rendered from the template; a view without
// Servers (a fake source) keeps its Lines as they are. A person without access gets the one entry that says why.
// happ: the client is Happ, whose names carry the load percentage.
func (h *handler) lines(v access.SubView, set *adminv1.SubscriptionSettings, b instance.Settings, happ bool) []string {
	if note := h.appNote(v, b.Language, plugin.FormatURIList); note != "" {
		return []string{withRemark(placeholderURI, note)}
	}
	if len(v.Servers) == 0 {
		return v.Lines
	}
	names := happRemarks(v.Servers, set.GetServerNameTemplate(), b.Language, happ)
	out := make([]string, len(v.Servers))
	for i, s := range v.Servers {
		out[i] = withRemark(s.URI, names[i])
	}
	return out
}

func b64(s string) string { return "base64:" + base64.StdEncoding.EncodeToString([]byte(s)) }

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// tooMany is the answer to a valid link fetched too often. Only the holder of the token can get it.
func tooMany(w http.ResponseWriter, retry time.Duration) {
	secs := int((retry + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set(subhdr.RetryAfter, strconv.Itoa(secs))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}

// blocked reports whether the client network is in its BlockFor period.
func (h *handler) blocked(ctx context.Context, client string) bool {
	if client == "" || h.cfg.MissLimit < 0 || h.cfg.MissWindow <= 0 || h.cfg.BlockFor <= 0 {
		return false
	}
	d, err := h.cfg.Limiter.Peek(ctx, h.missWindow(), "c:"+client)
	return err != nil || !d.Allowed
}

// miss counts one unknown token (or a request under the prefix that is no token at all) against the client.
func (h *handler) miss(ctx context.Context, client string) {
	if client == "" || h.cfg.MissLimit < 0 || h.cfg.MissWindow <= 0 || h.cfg.BlockFor <= 0 {
		return
	}
	_, err := h.cfg.Limiter.Record(ctx, h.missWindow(), "c:"+client)
	if err != nil && h.cfg.Log != nil {
		h.cfg.Log.Warn("subscription miss limit unavailable", "code", "subscription_miss_limit_unavailable")
	}
}

func (h *handler) missWindow() securitylimit.Window {
	return securitylimit.Window{
		Name: "subscription-miss", Limit: h.cfg.MissLimit, Span: h.cfg.MissWindow, Lockout: h.cfg.BlockFor,
	}
}

// indexed reports whether the Source knows the token exists without a database call (see TokenIndex).
func (h *handler) indexed(ctx context.Context, token string) bool {
	ix, ok := h.src.(TokenIndex)
	return ok && ix.KnownSubscriptionToken(ctx, token)
}

// takeColdLookup spends one of the network's database checks for a token nothing vouches for: coldTokenLookupBurst at once,
// then one every coldTokenLookupRefill, however many tokens the network sends. A known token never needs one (the index,
// or this process serving it before); an unknown one is turned away at the decoy as before, so the answer does not tell
// the two apart. It fails closed: a limiter that cannot answer spends nothing and the request gets the decoy.
func (h *handler) takeColdLookup(ctx context.Context, client string) bool {
	d, err := h.cfg.Limiter.Take(ctx, securitylimit.Bucket{
		Name: "subscription-cold-lookup", Burst: coldTokenLookupBurst, Refill: coldTokenLookupRefill,
	}, "c:"+client)
	return err == nil && d.Allowed
}

func tokenClientLimitKey(token, client string) string {
	sum := sha256.Sum256([]byte("token-client\x00" + token + "\x00" + client))
	return "tc:" + hex.EncodeToString(sum[:])
}

func (h *handler) fetchAdmit(ctx context.Context, token, client string) time.Duration {
	if h.cfg.MaxPerHour < 0 {
		return 0
	}
	if client != "" {
		d, err := h.cfg.Limiter.Record(ctx, h.fetchClientWindow(), tokenClientLimitKey(token, client))
		if err != nil {
			return time.Hour
		}
		if !d.Allowed {
			return d.RetryAfter
		}
	}
	d, err := h.cfg.Limiter.Record(ctx, h.fetchTokenWindow(), "t:"+token)
	if err != nil {
		return time.Hour
	}
	if !d.Allowed {
		return d.RetryAfter
	}
	return 0
}

func (h *handler) fetchClientWindow() securitylimit.Window {
	return securitylimit.Window{Name: "subscription-fetch-client", Limit: h.cfg.MaxPerHour, Span: time.Hour}
}

func (h *handler) fetchTokenWindow() securitylimit.Window {
	return securitylimit.Window{Name: "subscription-fetch-token", Limit: maxFetchesPerTokenHour, Span: time.Hour}
}

// admit counts one fetch of the token: against the hourly cap (retry > 0: refused), towards the day's
// distinct networks (suspect is the user name, non-empty once per day when the threshold is crossed), and
// returns the cached response when it is younger than MinInterval.
func (st *tokenState) admit(ctx context.Context, h *handler, token, client string, ip netip.Addr, now time.Time, key viewKey, app bool) (res *access.SubView, retry time.Duration, suspect string) {
	if retry = h.fetchAdmit(ctx, token, client); retry > 0 {
		return nil, retry, ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if h.cfg.SharedNets > 0 && ip.IsValid() {
		if day := now.UTC().Unix() / 86400; day != st.day {
			st.day, st.nets, st.reported = day, nil, false
		}
		// A keyed hash of the network, in memory only; the set stops growing one past the
		// threshold, so a token costs at most SharedNets+1 words however many networks use it.
		if len(st.nets) <= h.cfg.SharedNets {
			if st.nets == nil {
				st.nets = map[uint64]struct{}{}
			}
			st.nets[maphash.String(h.seed, networkOf(ip))] = struct{}{}
		}
		if len(st.nets) > h.cfg.SharedNets && !st.reported {
			st.reported = true
			suspect = st.userName
			if suspect == "" {
				suspect = "?"
			}
		}
	}
	// A view made for the page does not stand in for an app's fetch (that one must reach the device), nor the other way round (the page's data).
	if c, ok := st.cached[key]; ok && h.cfg.MinInterval > 0 && now.Sub(c.at) < h.cfg.MinInterval && c.app == app {
		res = c.v
	}
	return res, 0, suspect
}

// networkOf is the /24 (IPv4) or /48 (IPv6) the address belongs to.
func networkOf(ip netip.Addr) string {
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	return netip.PrefixFrom(ip, bits).Masked().String()
}

// after runs work off the response: through cfg.AfterResponse, or in a goroutine when that is nil.
func (h *handler) after(work func()) {
	if h.cfg.AfterResponse == nil {
		go work()
		return
	}
	h.cfg.AfterResponse(work)
}

// suspect writes the once-a-day "link shared" event: a count, never an address.
func (h *handler) suspect(user string) {
	if h.cfg.Events == nil {
		return
	}
	if user == "?" {
		user = ""
	}
	e := store.EventRow{
		Time: h.cfg.Now(), Severity: 2, Code: EventSharedSuspect, Source: "panel",
		Params: map[string]string{"user": user, "networks": strconv.Itoa(h.cfg.SharedNets + 1), "period": "day"},
	}
	h.after(func() { // off the request: the event table has one writer
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := h.cfg.Events.InsertEvent(ctx, e); err != nil && h.cfg.Log != nil {
			h.cfg.Log.Warn("write subscription event", "code", "subscription_shared_event_write_failed", "err", err)
		}
	})
}

// routeOf splits a request under the prefix into the token and what follows it: GET/HEAD <prefix>/<token> is the
// subscription itself (sub ""), POST <prefix>/<token>/devices[/<id>/<action>] a self-service call (sub "devices..."), POST <prefix>/<token>/dns the pick of a DNS (sub "dns"), POST <prefix>/<token>/telegram[/...] the notifications block (sub "telegram..."), POST <prefix>/<token>/unlock the page password,
// POST <prefix>/<token>/probe a report of the kl!ck probe.
// Anything else is not ours (ok false).
func routeOf(r *http.Request, prefix string) (token, sub string, ok bool) {
	p := r.URL.Path
	if prefix != "" {
		p = strings.TrimPrefix(p, prefix)
	}
	p, found := strings.CutPrefix(p, "/")
	if !found {
		return "", "", false
	}
	token, sub, _ = strings.Cut(p, "/")
	if len(token) < tokenMin || len(token) > tokenMax {
		return "", "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return "", "", false
		}
	}
	switch {
	case sub == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		return token, "", true
	case r.Method == http.MethodPost && (sub == "unlock" || sub == "dns" || sub == "probe" || sub == "client/enrol" || sub == "devices" || sub == "telegram" || strings.HasPrefix(sub, "telegram/") || strings.HasPrefix(sub, "devices/")):
		return token, sub, true
	}
	return "", "", false
}

// userinfo is the de-facto standard header: used traffic, quota (0 = unlimited) and term end (0 = never).
func userinfo(v access.SubView) string {
	var exp int64
	if !v.Expires.IsZero() {
		exp = v.Expires.Unix()
	}
	return "upload=" + strconv.FormatUint(v.Up, 10) + "; download=" + strconv.FormatUint(v.Down, 10) +
		"; total=" + strconv.FormatUint(v.Total, 10) + "; expire=" + strconv.FormatInt(exp, 10)
}
