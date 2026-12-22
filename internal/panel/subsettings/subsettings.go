// Package subsettings holds the subscription settings of the installation (SubscriptionService): names and
// texts, the apps the public user page recommends, the server-name template and the format rules. They are
// stored as one protojson value in the setting table under Key, validated on the way in, and read at request
// time through a small cache that Update invalidates.
//
// default_dns_preset_id and link_dns are not part of the stored document: the DNS module owns the instance default preset
// and the offer for the link apps (one source of truth), and SubscriptionService reads and writes them through that module.
package subsettings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Key is the setting-table key of the stored document.
const Key = "subscription_settings"

// Limits enforced by Validate.
const (
	MaxRules = 50
	MaxApps  = 30

	maxTitle        = 100
	maxAnnouncement = 1000
	maxURL          = 2048
	maxTemplate     = 1000
	maxName         = 100
	maxDescription  = 80
	maxUA           = 100
	maxIntervalH    = 72 // the admin's "Refresh every" field and the docs: 1-72 hours (0 = DefaultUpdateHours)
)

// ErrInvalid wraps refusals of invalid documents (the RPC maps it to INVALID_ARGUMENT).
var ErrInvalid = errors.New("invalid subscription settings")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// DefaultNameTemplate is the server-name template of a fresh install and of an empty template: the country and profile,
// so servers using different protocols or exits stay recognizable in the client's list. Migration 00035 moves
// installations off the previous "{flag} {country}" default.
const DefaultNameTemplate = "{flag} {country} · {profile}"

// Official AmneziaVPN downloads (amnezia.org/downloads): the stores on phones, the site everywhere else.
const (
	amneziaIOS     = "https://apps.apple.com/us/app/amneziavpn/id1600529900"
	amneziaAndroid = "https://play.google.com/store/apps/details?id=org.amnezia.vpn"
	amneziaSite    = "https://amnezia.org/downloads"
)

// DefaultUpdateHours is what an interval of 0 means.
const DefaultUpdateHours = 12

// m3Rules are the format rules of the Mihomo profile: the Mihomo core names itself `mihomo/<version>` (Mihomo-based
// and Clash Meta apps) and the Clash family `clash...`; both get the Mihomo YAML.
var m3Rules = []string{"mihomo", "clash"}

// singboxRule is the format rule of the sing-box profile: the official sing-box apps (SFA, SFI, SFM) name themselves
// `SFA (sing-box 1.14.3; ...)` and read nothing but their own JSON. It is the last default rule, so a Clash-like UA that also
// says "sing-box" (Hiddify: `... like ClashMeta v2ray sing-box`) keeps the Mihomo profile.
const singboxRule = "sing-box"

// klickRelease is the release page of kl!ck (github.com/vbu00/klick): the asset names carry the version and the
// Windows and macOS builds are released separately, so the page, not a file, is the stable link.
const klickRelease = "https://github.com/vbu00/klick/releases/latest"

// Defaults are the settings of a fresh install: on Windows and macOS kl!ck leads the page (recommended, with its
// klick://add link) and Happ follows; on iOS and Android Happ is recommended with the happ://add link; AmneziaVPN for
// the Amnezia kind on every platform, from the store on a phone; Mihomo clients (kl!ck is one) get the YAML profile;
// users may manage their own AmneziaWG devices on the page.
func Defaults() *adminv1.SubscriptionSettings {
	happ := func(p adminv1.Platform, dl string, rec bool) *adminv1.PlatformApp {
		return &adminv1.PlatformApp{Platform: p, Kind: adminv1.App_APP_HAPP, Name: "Happ", DownloadUrl: dl, AddLinkTemplate: "happ://add/{url}", Recommended: rec}
	}
	klick := func(p adminv1.Platform) *adminv1.PlatformApp {
		return &adminv1.PlatformApp{Platform: p, Kind: adminv1.App_APP_HAPP, Name: "kl!ck", DownloadUrl: klickRelease, AddLinkTemplate: "klick://add?url={url_enc}&name={name_enc}", Recommended: true}
	}
	amnezia := func(p adminv1.Platform) *adminv1.PlatformApp {
		dl := map[adminv1.Platform]string{adminv1.Platform_PLATFORM_IOS: amneziaIOS, adminv1.Platform_PLATFORM_ANDROID: amneziaAndroid}[p]
		if dl == "" {
			dl = amneziaSite
		}
		return &adminv1.PlatformApp{Platform: p, Kind: adminv1.App_APP_AMNEZIA, Name: "AmneziaVPN", DownloadUrl: dl}
	}
	var rules []*adminv1.ServeRule
	for _, ua := range m3Rules {
		rules = append(rules, &adminv1.ServeRule{UaContains: ua, Format: adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML})
	}
	rules = append(rules, &adminv1.ServeRule{UaContains: singboxRule, Format: adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON})
	return &adminv1.SubscriptionSettings{
		Rules:               rules,
		UpdateIntervalHours: DefaultUpdateHours,
		ServerNameTemplate:  DefaultNameTemplate,
		DeviceIdleAfterDays: proto.Uint32(store.DefaultDeviceIdleAfterDays),
		Apps: []*adminv1.PlatformApp{
			happ(adminv1.Platform_PLATFORM_IOS, "https://apps.apple.com/us/app/happ-proxy-utility/id6504287215", true),
			happ(adminv1.Platform_PLATFORM_ANDROID, "https://play.google.com/store/apps/details?id=com.happproxy", true),
			klick(adminv1.Platform_PLATFORM_WINDOWS),
			happ(adminv1.Platform_PLATFORM_WINDOWS, "https://github.com/Happ-proxy/happ-desktop/releases/latest/download/setup-Happ.x64.exe", false),
			klick(adminv1.Platform_PLATFORM_MACOS),
			happ(adminv1.Platform_PLATFORM_MACOS, "https://github.com/Happ-proxy/happ-desktop/releases/latest/download/Happ.macOS.universal.dmg", false),
			amnezia(adminv1.Platform_PLATFORM_IOS), amnezia(adminv1.Platform_PLATFORM_ANDROID), amnezia(adminv1.Platform_PLATFORM_WINDOWS),
			amnezia(adminv1.Platform_PLATFORM_MACOS), amnezia(adminv1.Platform_PLATFORM_LINUX),
		},
		UserPage: &adminv1.UserPageOptions{ShowAnnouncement: true, ShowSupport: true, ShowQr: true, AllowDeviceSelfService: proto.Bool(true), RequirePagePassword: proto.Bool(true)},
	}
}

// SelfService reports whether users may add, rotate and revoke their own AmneziaWG devices on the public page.
// Settings stored before the key existed have none: absent means on.
func SelfService(s *adminv1.SubscriptionSettings) bool {
	o := s.GetUserPage()
	return o == nil || o.AllowDeviceSelfService == nil || *o.AllowDeviceSelfService
}

// PagePassword reports whether the user's page asks for its password (see package pagepass). Settings stored before
// the key existed have none: absent means on, so an upgrade protects every page.
func PagePassword(s *adminv1.SubscriptionSettings) bool {
	o := s.GetUserPage()
	return o == nil || o.RequirePagePassword == nil || *o.RequirePagePassword
}

// LinkAWG reports whether Mihomo profiles carry AmneziaWG servers. Settings stored before the switch existed have no key:
// absent means on, so an upgrade keeps today's behaviour.
func LinkAWG(s *adminv1.SubscriptionSettings) bool {
	return s == nil || s.LinkAwg == nil || *s.LinkAwg
}

// LinkAutoSelect reports whether Mihomo and sing-box profiles include an automatic server group. Settings stored before
// the switch existed have no key: absent means on, so an upgrade keeps the current server list usable by default.
func LinkAutoSelect(s *adminv1.SubscriptionSettings) bool {
	return s == nil || s.LinkAutoSelect == nil || *s.LinkAutoSelect
}

// DefaultAutoInterval is the seconds between the server checks of the Auto group when the owner has not chosen (what the documents always had).
const DefaultAutoInterval = 300

// AutoIntervals are the checks the owner may choose, in seconds.
var AutoIntervals = []uint32{60, 120, 300, 600}

// LinkAutoInterval is the seconds between the server checks of the Auto group: absent (settings stored before the choice existed) is 300.
func LinkAutoInterval(s *adminv1.SubscriptionSettings) int {
	if s == nil || s.LinkAutoInterval == nil {
		return DefaultAutoInterval
	}
	return int(*s.LinkAutoInterval)
}

// AutoEvery writes secs (0 = the default) as the duration the sing-box and Xray documents take: "1m", "2m", "5m", "10m".
func AutoEvery(secs int) string {
	if secs <= 0 {
		secs = DefaultAutoInterval
	}
	return strconv.Itoa(secs/60) + "m"
}

// DNSChoice reports whether people may pick the DNS of each server on the public page (DnsService.SetNodeDnsOptions says what
// is offered). Settings stored before the key existed have none: absent means off, a new feature does not switch itself on.
func DNSChoice(s *adminv1.SubscriptionSettings) bool {
	return s.GetUserPage().GetAllowDnsChoice()
}

// RUDirect reports whether people may take the AmneziaWG key "Russian services direct" on the public page (UserPageOptions
// allow_ru_direct_key). Settings stored before the key existed have none: absent means off, a new feature does not switch itself on.
func RUDirect(s *adminv1.SubscriptionSettings) bool {
	return s.GetUserPage().GetAllowRuDirectKey()
}

// ShowNodeNames reports whether the public page shows the node name and address of each server (UserPageOptions
// show_node_names). Absent means off, as above.
func ShowNodeNames(s *adminv1.SubscriptionSettings) bool {
	return s.GetUserPage().GetShowNodeNames()
}

// m3RulesKey marks an installation whose stored settings were given the Mihomo format rules (see MigrateM3).
const m3RulesKey = "sub_rules_m3"

// MigrateM3 gives an installation whose saved settings predate them the two Mihomo format rules (mihomo, clash ->
// Mihomo YAML), once: the marker setting sub_rules_m3 = 1 is written in the same transaction, so a rule the admin
// deletes later is not added back. An installation that never saved settings needs nothing (Defaults() has the
// rules); it only gets the marker. Idempotent and safe to call at every start.
func MigrateM3(ctx context.Context, st *store.Store) error {
	if _, err := st.Setting(ctx, m3RulesKey); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	kv := map[string]string{m3RulesKey: "1"}
	switch v, err := st.Setting(ctx, Key); {
	case errors.Is(err, store.ErrNotFound): // never saved
	case err != nil:
		return err
	default:
		s := &adminv1.SubscriptionSettings{}
		if err := unmarshal.Unmarshal([]byte(v), s); err != nil {
			return fmt.Errorf("stored subscription settings: %w", err)
		}
		if addM3Rules(s) {
			b, err := marshal.Marshal(s)
			if err != nil {
				return err
			}
			kv[Key] = string(b)
		}
	}
	return st.SetSettings(ctx, kv)
}

// addM3Rules appends the Mihomo format rules the document does not have yet (same User-Agent text, any case); it reports
// whether it changed the document. The list stays within MaxRules.
func addM3Rules(s *adminv1.SubscriptionSettings) bool {
	changed := false
	for _, ua := range m3Rules {
		has := false
		for _, e := range s.Rules {
			if strings.EqualFold(strings.TrimSpace(e.GetUaContains()), ua) {
				has = true
				break
			}
		}
		if !has && len(s.Rules) < MaxRules {
			s.Rules = append(s.Rules, &adminv1.ServeRule{UaContains: ua, Format: adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML})
			changed = true
		}
	}
	return changed
}

// singboxRulesKey marks an installation whose stored settings were given the sing-box format rule (see MigrateSingbox).
const singboxRulesKey = "sub_rules_singbox"

// MigrateSingbox gives an installation whose saved settings predate the sing-box profile the rule `sing-box` -> sing-box JSON,
// once, at the end of the list: the marker setting sub_rules_singbox = 1 is written in the same transaction, so a rule the
// admin deletes later is not added back. The apps this rule catches (SFA, SFI) got a link list they cannot read before, so
// there is nothing to lose. A rule of the same User-Agent text (any case), whatever its format, is the admin's and is left
// alone. An installation that never saved settings needs nothing (Defaults() has the rule); it only gets the marker.
// Idempotent and safe to call at every start.
func MigrateSingbox(ctx context.Context, st *store.Store) error {
	if _, err := st.Setting(ctx, singboxRulesKey); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	kv := map[string]string{singboxRulesKey: "1"}
	switch v, err := st.Setting(ctx, Key); {
	case errors.Is(err, store.ErrNotFound): // never saved
	case err != nil:
		return err
	default:
		s := &adminv1.SubscriptionSettings{}
		if err := unmarshal.Unmarshal([]byte(v), s); err != nil {
			return fmt.Errorf("stored subscription settings: %w", err)
		}
		if addSingboxRule(s) {
			b, err := marshal.Marshal(s)
			if err != nil {
				return err
			}
			kv[Key] = string(b)
		}
	}
	return st.SetSettings(ctx, kv)
}

// addSingboxRule appends the sing-box format rule unless the document has a rule of that User-Agent text; it reports whether it
// changed the document. The list stays within MaxRules.
func addSingboxRule(s *adminv1.SubscriptionSettings) bool {
	for _, e := range s.Rules {
		if strings.EqualFold(strings.TrimSpace(e.GetUaContains()), singboxRule) {
			return false
		}
	}
	if len(s.Rules) >= MaxRules {
		return false
	}
	s.Rules = append(s.Rules, &adminv1.ServeRule{UaContains: singboxRule, Format: adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON})
	return true
}

// The mode of the device limit (SubscriptionSettings.link_device_limit) is stored under its own setting, not in the
// document: the store reads it inside the batch that decides on a device (a fetch and the switch to STRICT are ordered by it),
// and an installation that never saved the document keeps the live Defaults(). Its presence is also the marker of
// MigrateLinkDeviceLimit.

// linkModeProto maps a stored mode to the enum; nothing and anything unknown is TRACK (store.LinkModeOf).
func linkModeProto(stored string) adminv1.LinkDeviceLimit {
	switch store.LinkModeOf(stored) {
	case store.LinkModeEnforce:
		return adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_ENFORCE
	case store.LinkModeStrict:
		return adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_STRICT
	}
	return adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_TRACK
}

// linkModeStored maps the enum to the stored word; "" for UNSPECIFIED (leave the stored mode alone).
func linkModeStored(m adminv1.LinkDeviceLimit) string {
	switch m {
	case adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_TRACK:
		return store.LinkModeTrack
	case adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_ENFORCE:
		return store.LinkModeEnforce
	case adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_STRICT:
		return store.LinkModeStrict
	}
	return ""
}

// MigrateLinkDeviceLimit gives an installation the mode of its device limit, once: a panel that has users counts only
// (TRACK, so that nobody over the limit is cut off by an upgrade: the owner raises limits and switches to ENFORCE himself),
// a panel with none refuses from the start (ENFORCE). The setting is its own marker, written only when absent, so a mode the
// owner chose is never overwritten and isolates that start together agree on the first value. Idempotent.
func MigrateLinkDeviceLimit(ctx context.Context, st *store.Store) error {
	if _, err := st.Setting(ctx, store.SettingLinkDeviceLimit); err == nil {
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	has, err := st.HasUsers(ctx)
	if err != nil {
		return err
	}
	mode := store.LinkModeEnforce
	if has {
		mode = store.LinkModeTrack
	}
	_, err = st.SetSettingsIfAbsent(ctx, map[string]string{store.SettingLinkDeviceLimit: mode})
	return err
}

var (
	nameKnown = map[string]bool{"{flag}": true, "{country}": true, "{node}": true, "{profile}": true}
	addKnown  = map[string]bool{"{url}": true, "{url_enc}": true, "{name_enc}": true}
	braceRe   = regexp.MustCompile(`\{[^{}]*\}`)
	schemeRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]{1,31}:`)
)

// checkPlaceholders rejects a {placeholder} that is not in known and stray braces.
func checkPlaceholders(what, s string, known map[string]bool) error {
	for _, m := range braceRe.FindAllString(s, -1) {
		if !known[m] {
			return invalid("%s: unknown placeholder %s", what, m)
		}
	}
	if strings.Count(s, "{") != strings.Count(s, "}") || strings.Count(s, "{") != len(braceRe.FindAllString(s, -1)) {
		return invalid("%s: unbalanced braces", what)
	}
	return nil
}

func noControl(s string) bool {
	return !strings.ContainsFunc(s, unicode.IsControl)
}

// httpsURL checks an optional link: empty, or an absolute https URL without spaces or control characters (the user
// page and the apps open it; plain http is refused, as the admin's form says). With tg a tg:// link (a Telegram chat,
// the usual support link: tg://resolve?domain=...) passes too.
func httpsURL(what, s string, tg bool) error {
	if s == "" {
		return nil
	}
	if len(s) > maxURL || !noControl(s) || strings.ContainsAny(s, " \t") {
		return invalid("%s: not a valid link", what)
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && (!tg || u.Scheme != "tg")) { // url.Parse lowercases the scheme
		if tg {
			return invalid("%s: must be an https:// or tg:// link", what)
		}
		return invalid("%s: must be an https:// link", what)
	}
	return nil
}

func text(what, s string, max int) error {
	if utf8.RuneCountInString(s) > max || !utf8.ValidString(s) {
		return invalid("%s: too long (at most %d characters)", what, max)
	}
	return nil
}

// Validate checks a whole document; nil = storable.
func Validate(s *adminv1.SubscriptionSettings) error {
	return ValidateContext(context.Background(), s)
}

// ValidateContext checks a whole document, returning the context error if validation is interrupted.
func ValidateContext(ctx context.Context, s *adminv1.SubscriptionSettings) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil {
		return invalid("settings missing")
	}
	if err := text("title", s.Title, maxTitle); err != nil {
		return err
	}
	if !noControl(s.Title) {
		return invalid("title: control characters are not allowed")
	}
	if err := text("announcement", s.Announcement, maxAnnouncement); err != nil {
		return err
	}
	if _, ok := adminv1.LinkDeviceLimit_name[int32(s.GetLinkDeviceLimit())]; !ok {
		return invalid("link_device_limit: unknown mode")
	}
	if s.DeviceIdleAfterDays != nil && s.GetDeviceIdleAfterDays() != 0 &&
		(s.GetDeviceIdleAfterDays() < 7 || s.GetDeviceIdleAfterDays() > 365) {
		return invalid("device_idle_after_days: must be 0 or between 7 and 365")
	}
	if s.LinkAutoInterval != nil && !slices.Contains(AutoIntervals, *s.LinkAutoInterval) {
		return invalid("link_auto_interval: must be 60, 120, 300 or 600 seconds")
	}
	if _, ok := adminv1.HappPing_name[int32(s.HappPing)]; !ok {
		return invalid("happ_ping: unknown value")
	}
	if err := httpsURL("support_url", s.SupportUrl, true); err != nil {
		return err
	}
	if s.UpdateIntervalHours > maxIntervalH {
		return invalid("update_interval_hours: at most %d", maxIntervalH)
	}
	if err := text("server_name_template", s.ServerNameTemplate, maxName); err != nil {
		return err
	}
	if err := checkPlaceholders("server_name_template", s.ServerNameTemplate, nameKnown); err != nil {
		return err
	}
	if !noControl(s.ServerNameTemplate) {
		return invalid("server_name_template: control characters are not allowed")
	}
	if len(s.Apps) > MaxApps {
		return invalid("apps: at most %d", MaxApps)
	}
	for i, a := range s.Apps {
		w := fmt.Sprintf("apps[%d]", i)
		switch {
		case a == nil:
			return invalid("%s: missing", w)
		case a.Platform < adminv1.Platform_PLATFORM_IOS || a.Platform > adminv1.Platform_PLATFORM_LINUX:
			return invalid("%s: unknown platform", w)
		case a.Kind != adminv1.App_APP_HAPP && a.Kind != adminv1.App_APP_AMNEZIA:
			return invalid("%s: unknown kind", w)
		case strings.TrimSpace(a.Name) == "" || !noControl(a.Name):
			return invalid("%s: name is required", w)
		}
		if err := text(w+".name", a.Name, maxName); err != nil {
			return err
		}
		if err := httpsURL(w+".download_url", a.DownloadUrl, false); err != nil {
			return err
		}
		// A card line of plain text (the page shows it as text, never as markup): no control characters, no newline.
		if err := text(w+".description", a.Description, maxDescription); err != nil {
			return err
		}
		if !noControl(a.Description) {
			return invalid("%s.description: control characters are not allowed", w)
		}
		if t := a.AddLinkTemplate; t != "" {
			if len(t) > maxTemplate || !noControl(t) || strings.ContainsFunc(t, unicode.IsSpace) {
				return invalid("%s.add_link_template: not a valid link template", w)
			}
			if err := checkPlaceholders(w+".add_link_template", t, addKnown); err != nil {
				return err
			}
			// The template becomes an <a href> on the public page: a custom app scheme (happ://) is the point,
			// but never a scheme that runs or embeds content.
			if !schemeRe.MatchString(t) {
				return invalid("%s.add_link_template: must start with a scheme such as happ://", w)
			}
			switch strings.ToLower(t[:strings.IndexByte(t, ':')]) {
			case "javascript", "data", "vbscript", "file", "blob", "about":
				return invalid("%s.add_link_template: this scheme is not allowed", w)
			}
		}
	}
	if err := validateResponseHeaders(s.ResponseHeaders); err != nil {
		return err
	}
	if err := validateMihomoTemplates(ctx, s); err != nil {
		return err
	}
	if err := validateRoutingProfiles(s); err != nil {
		return err
	}
	if o := s.UserPage; o == nil {
		return invalid("user_page missing")
	}
	if len(s.Rules) > MaxRules {
		return invalid("rules: at most %d", MaxRules)
	}
	for i, r := range s.Rules {
		w := fmt.Sprintf("rules[%d]", i)
		switch {
		case r == nil || strings.TrimSpace(r.UaContains) == "" || !noControl(r.UaContains):
			return invalid("%s: ua_contains is required", w)
		case utf8.RuneCountInString(r.UaContains) > maxUA:
			return invalid("%s: ua_contains is too long", w)
		case r.Format < adminv1.SubFormat_SUB_FORMAT_BASE64_URIS || r.Format > adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON:
			return invalid("%s: unknown format", w)
		}
	}
	return ctx.Err()
}

// Normalize trims the free-text fields in place (what Update stores).
func Normalize(s *adminv1.SubscriptionSettings) {
	s.Title = strings.TrimSpace(s.Title)
	s.Announcement = strings.TrimSpace(s.Announcement)
	s.SupportUrl = strings.TrimSpace(s.SupportUrl)
	s.ServerNameTemplate = strings.TrimSpace(s.ServerNameTemplate)
	for _, a := range s.Apps {
		if a != nil {
			a.Name, a.DownloadUrl, a.AddLinkTemplate = strings.TrimSpace(a.Name), strings.TrimSpace(a.DownloadUrl), strings.TrimSpace(a.AddLinkTemplate)
			a.Description = strings.TrimSpace(a.Description)
		}
	}
	for _, r := range s.Rules {
		if r != nil {
			r.UaContains = strings.TrimSpace(r.UaContains)
		}
	}
	normalizeResponseHeaders(s.ResponseHeaders)
	normalizeMihomoTemplates(s.MihomoTemplates)
	normalizeRoutingProfiles(s.RoutingProfiles)
}

var (
	marshal   = protojson.MarshalOptions{UseProtoNames: true}
	unmarshal = protojson.UnmarshalOptions{DiscardUnknown: true}
)

// Load reads the stored settings; an install that never saved any gets Defaults(). The mode of the device limit, which has a
// setting of its own (see linkModeKey), is merged in: a panel that was never given one reads as TRACK.
func Load(ctx context.Context, st *store.Store) (*adminv1.SubscriptionSettings, error) {
	set, _, _, err := load(ctx, st)
	return set, err
}

// load is Load that also reads the kl!ck reports and client API discovery switches in the same query: every subscription
// answer needs them for response headers, and separate reads would cost each cold answer one more query.
func load(ctx context.Context, st *store.Store) (*adminv1.SubscriptionSettings, bool, bool, error) {
	kv, err := st.SettingValues(ctx, []string{Key, store.SettingLinkDeviceLimit, store.SettingDeviceIdleAfterDays, store.SettingClientProbe, store.SettingClientAPI})
	if err != nil {
		return nil, false, false, err
	}
	set := Defaults()
	if v, ok := kv[Key]; ok {
		if set, err = Parse(v); err != nil {
			return nil, false, false, err
		}
	}
	days, err := parseDeviceIdleAfterDays(kv[store.SettingDeviceIdleAfterDays])
	if err != nil {
		return nil, false, false, err
	}
	set.DeviceIdleAfterDays = proto.Uint32(days)
	set.LinkDeviceLimit = linkModeProto(kv[store.SettingLinkDeviceLimit]).Enum()
	return set, kv[store.SettingClientProbe] == "1", kv[store.SettingClientAPI] == "1", nil
}

func parseDeviceIdleAfterDays(value string) (uint32, error) {
	if value == "" {
		return store.DefaultDeviceIdleAfterDays, nil
	}
	n, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("stored %s: %w", store.SettingDeviceIdleAfterDays, err)
	}
	days := uint32(n)
	if days != 0 && (days < 7 || days > 365) {
		return 0, fmt.Errorf("stored %s: out of range", store.SettingDeviceIdleAfterDays)
	}
	return days, nil
}

// Parse reads a stored subscription-settings document. Missing documents should use Defaults instead.
func Parse(value string) (*adminv1.SubscriptionSettings, error) {
	s := &adminv1.SubscriptionSettings{}
	if err := unmarshal.Unmarshal([]byte(value), s); err != nil {
		return nil, fmt.Errorf("stored subscription settings: %w", err)
	}
	if s.UserPage == nil {
		s.UserPage = &adminv1.UserPageOptions{}
	}
	s.DefaultDnsPresetId, s.LinkDns = "", nil
	s.ResponseHeaders = keepValidHeaders(s.ResponseHeaders)
	keepValidRoutingProfiles(s)
	return s, nil
}

// Cache serves the settings to the subscription handler: one database read per TTL, dropped by Update.
type Cache struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time
	ttl time.Duration

	mu        sync.Mutex
	cur       *adminv1.SubscriptionSettings
	probe     bool // the kl!ck reports are on, read with cur
	clientAPI bool // client API discovery is on, read with cur
	at        time.Time
	retryAt   time.Time // no read before it: the last one failed
}

// NewCache makes the cache. log may be nil. It also runs MigrateM3, MigrateSingbox and MigrateLinkDeviceLimit (the panel builds the cache
// once at start, in both editions); a failure is logged and the next start tries again.
func NewCache(st *store.Store, log *slog.Logger) *Cache {
	if log == nil {
		log = slog.Default()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := MigrateM3(ctx, st); err != nil {
		log.Warn("subscription settings: the Mihomo format rules were not added", "code", "m3_rules_migration_failed", "err", err)
	}
	if err := MigrateSingbox(ctx, st); err != nil {
		log.Warn("subscription settings: the sing-box format rule was not added", "code", "singbox_rule_migration_failed", "err", err)
	}
	if err := MigrateLinkDeviceLimit(ctx, st); err != nil {
		log.Warn("subscription settings: the device limit mode was not set", "code", "link_device_limit_migration_failed", "err", err)
	}
	return NewCacheWithoutMigrations(st, log)
}

// NewCacheWithoutMigrations is NewCache that leaves the data migrations to the Worker that owns them: the edge's public
// Worker only reads, and spends no database reads on them when it starts. log may be nil.
func NewCacheWithoutMigrations(st *store.Store, log *slog.Logger) *Cache {
	if log == nil {
		log = slog.Default()
	}
	return &Cache{st: st, log: log, now: time.Now, ttl: time.Minute}
}

// Get returns the settings; the result is shared and must not be modified. A subscription fetch must not fail over
// settings: when the document cannot be read, the last good copy is kept (and read again after loadRetry), and the defaults
// are returned without being cached. The read does not end with the caller's context: one app that gave up on a slow
// panel must not decide what everyone else is served for the next minute.
func (c *Cache) Get(ctx context.Context) *adminv1.SubscriptionSettings {
	s, _, _ := c.get(ctx)
	return s
}

// ProbeReports says whether the panel takes the reports of the kl!ck probe (store.SettingClientProbe), as cached with the
// settings: a switch reaches the subscription answers within the TTL. Off while nothing could be read yet.
func (c *Cache) ProbeReports(ctx context.Context) bool {
	_, on, _ := c.get(ctx)
	return on
}

// ClientAPIEnabled reports whether the owner enabled client API discovery; it shares the subscription settings cache.
func (c *Cache) ClientAPIEnabled(ctx context.Context) bool {
	_, _, on := c.get(ctx)
	return on
}

func (c *Cache) get(ctx context.Context) (*adminv1.SubscriptionSettings, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur != nil && c.now().Sub(c.at) < c.ttl {
		return c.cur, c.probe, c.clientAPI
	}
	if c.cur == nil || !c.now().Before(c.retryAt) { // without a good copy the defaults are served no longer than needed
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		s, probe, clientAPI, err := load(rctx, c.st)
		if err == nil {
			c.cur, c.probe, c.clientAPI, c.at = s, probe, clientAPI, c.now()
			return s, probe, clientAPI
		}
		c.retryAt = c.now().Add(loadRetry)
		c.log.Warn("subscription settings unreadable, keeping the last good copy", "code", "subscription_settings_read_failed", "err", err)
	}
	if c.cur != nil {
		return c.cur, c.probe, c.clientAPI
	}
	return Defaults(), false, false
}

// loadTimeout bounds one read of the document, which runs under the cache lock.
const loadTimeout = 10 * time.Second

// loadRetry is the pause after a read that failed: whoever waited for it goes on with the last good copy instead of trying,
// and waiting, in turn.
const loadRetry = 2 * time.Second

// Invalidate drops the cached copy.
func (c *Cache) Invalidate() {
	c.mu.Lock()
	c.cur = nil
	c.mu.Unlock()
}

// Update validates, stores and caches s (a copy is stored; s itself is not kept). See UpdateRevoking.
func (c *Cache) Update(ctx context.Context, s *adminv1.SubscriptionSettings) (*adminv1.SubscriptionSettings, error) {
	out, _, err := c.UpdateRevoking(ctx, s)
	return out, err
}

// UpdateRevoking is Update that also says how many people lost their shared device to a switch to STRICT, which revokes
// them in the same batch that stores the mode (the caller tells the nodes). s.link_device_limit unset leaves the stored mode
// as it is; the returned settings always carry the mode in force.
func (c *Cache) UpdateRevoking(ctx context.Context, s *adminv1.SubscriptionSettings) (*adminv1.SubscriptionSettings, int, error) {
	s = proto.Clone(s).(*adminv1.SubscriptionSettings)
	s.DefaultDnsPresetId, s.LinkDns = "", nil // live in the DNS module
	if s.DeviceIdleAfterDays == nil {
		stored, err := c.st.Setting(ctx, store.SettingDeviceIdleAfterDays)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, 0, err
		}
		days, err := parseDeviceIdleAfterDays(stored)
		if err != nil {
			return nil, 0, err
		}
		s.DeviceIdleAfterDays = proto.Uint32(days)
	}
	Normalize(s)
	if err := ValidateContext(ctx, s); err != nil {
		return nil, 0, err
	}
	mode := linkModeStored(s.GetLinkDeviceLimit())
	s.LinkDeviceLimit = nil // not part of the document
	idleAfterDays := s.GetDeviceIdleAfterDays()
	s.DeviceIdleAfterDays = nil // stored separately so access limits can read it in their transaction
	b, err := marshal.Marshal(s)
	if err != nil {
		return nil, 0, err
	}
	revoked, err := c.st.SaveSubscriptionSettings(ctx, map[string]string{
		Key: string(b), store.SettingDeviceIdleAfterDays: strconv.FormatUint(uint64(idleAfterDays), 10),
	}, mode, c.now())
	if err != nil {
		return nil, 0, err
	}
	if mode == "" { // unset: the mode in force is the stored one
		stored, err := c.st.Setting(ctx, store.SettingLinkDeviceLimit)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, 0, err
		}
		mode = stored
	}
	s.LinkDeviceLimit = linkModeProto(mode).Enum()
	s.DeviceIdleAfterDays = proto.Uint32(idleAfterDays)
	c.mu.Lock()
	if c.cur != nil { // else the switch of the kl!ck reports was never read: the next Get reads both
		c.cur, c.at = s, c.now()
	}
	c.mu.Unlock()
	return s, revoked, nil
}
