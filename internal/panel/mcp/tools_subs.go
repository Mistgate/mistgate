//go:build !js

package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The subscription page's app list. The settings are what every user's page shows: names, texts, public download links
// and add-link templates, no credential. Reading them is a read; a change waits for the owner, because every user sees it.
// A plan and its apply each read the whole document and change one app in it. The plan pins a hash of the document it
// read and the apply refuses when the document changed since, so an edit the owner saved meanwhile is never overwritten
// by a stale copy.

// dangerPage: it changes what every user sees on their subscription page.
const dangerPage = "user_page"

func subscriptionTools() []toolDef {
	return slices.Concat(
		[]toolDef{readTool("subscription_settings_get", ProfileReadonly, procs(adminv1connect.SubscriptionServiceGetSubscriptionSettingsProcedure),
			"The subscription page every user sees: its apps per platform in display order (name, kind, download link, add-link template, description, "+
				"recommended), ordered User-Agent serving rules, page options and Happ ping settings, instance DNS default and link-app DNS offer, "+
				"link device-limit mode and device_idle_after_days (0 disables idling; otherwise 7 to 365), AmneziaWG-in-link and automatic-server-selection switches, server-name template, title, announcement, support link and refresh interval, "+
				"and the owner's own response headers of a successful subscription answer (name, value, base64, the formats and groups each goes to) with the names that are reserved, "+
				"and the owner's own Mihomo YAML templates without their text (name, group ids, bytes, a short hash and the number and codes of their warnings: read one with subscription_mihomo_template_get), "+
				"and the owner's own routing profiles for Happ and INCY (name, groups or all groups, mode, the counts of the direct, proxied and blocked rules, DNS, size and whether the link goes in the body; the JSON itself when it is at most 4 KiB). "+
				"Also the current shared link-user and link AmneziaWG-key counts. No user's link or key. Links show query strings and long path "+
				"segments as [redacted]; give a field to subscription_app_upsert_plan only when you change an app.",
			func(c *call, _ noArgs) (any, error) {
				r, err := c.cl.Subs.GetSubscriptionSettings(c.ctx, connect.NewRequest(&adminv1.GetSubscriptionSettingsRequest{}))
				if err != nil {
					return nil, apiError(err)
				}
				return subsSettingsView(r.Msg), nil
			})},
		change(subsAppUpsert), change(subsAppRemove),
		change(subsRulesSet), change(subsTextsSet), change(subsLinkLimitsSet), change(subsPageSet),
		[]toolDef{mihomoTemplateGet}, change(mihomoTemplateSet), change(routingSet),
		change(dnsSettingsSet),
	)
}

// ---------------------------------------------------------------------------------------------------------------------
// the view

// SubsSettingsV is what subscription_settings_get returns.
type SubsSettingsV struct {
	Title               string `json:"title"` // "" = the brand
	EffectiveTitle      string `json:"effective_title"`
	Announcement        string `json:"announcement"`
	SupportURL          string `json:"support_url"`
	UpdateIntervalHours uint32 `json:"update_interval_hours"` // 0 = 12
	ServerNameTemplate  string `json:"server_name_template"`
	UserPage            struct {
		ShowAnnouncement  bool `json:"show_announcement"`
		ShowSupport       bool `json:"show_support"`
		ShowQR            bool `json:"show_qr"`
		DeviceSelfService bool `json:"device_self_service"`
		PagePassword      bool `json:"page_password"`
		DNSChoice         bool `json:"dns_choice"`      // people pick the DNS of each server on their page (off when absent)
		RUDirectKey       bool `json:"ru_direct_key"`   // people may take the AmneziaWG key "Russian services direct" (off when absent)
		ShowNodeNames     bool `json:"show_node_names"` // the page shows each server's node name and address (off when absent)
	} `json:"user_page"`
	Apps                map[string][]subsAppV `json:"apps"` // by platform, in display order
	Rules               []serveRuleV          `json:"rules"`
	DefaultDNSPresetID  string                `json:"default_dns_preset_id,omitempty"`
	LinkDNS             linkDNSView           `json:"link_dns"`
	LinkDeviceLimit     string                `json:"link_device_limit"`
	DeviceIdleAfterDays uint32                `json:"device_idle_after_days"` // 0 = off; otherwise 7..365
	LinkAWG             bool                  `json:"link_awg"`
	LinkAutoSelect      bool                  `json:"link_auto_select"`
	LinkAutoInterval    int                   `json:"link_auto_interval"` // seconds: 60, 120, 300 or 600
	SharedLinkUsers     uint32                `json:"shared_link_users"`
	LinkAWGKeys         uint32                `json:"link_awg_keys"`
	HappPing            string                `json:"happ_ping"`
	HappPingOnOpen      bool                  `json:"happ_ping_on_open"`
	ResponseHeaders     []responseHeaderV     `json:"response_headers"`
	ReservedHeaders     []string              `json:"reserved_header_names"` // may not be an own header's name; "X-Hwid-*" is a prefix
	MihomoTemplates     []mihomoTemplateV     `json:"mihomo_templates"`      // the owner's own Mihomo YAML templates, without their text
	RoutingProfiles     []routingProfileV     `json:"routing_profiles"`      // the owner's own routing profiles for Happ and INCY
}

// responseHeaderV is one own response header: the first of two entries of one name that apply wins.
type responseHeaderV struct {
	Name    string   `json:"name"`
	Value   string   `json:"value"`
	Base64  bool     `json:"base64"`
	Formats []string `json:"formats"`     // empty = every format
	Only    bool     `json:"only_groups"` // false = every group
	Groups  []string `json:"group_ids"`   // with only_groups; none listed = nobody
}

type serveRuleV struct {
	UAContains string `json:"ua_contains"`
	Format     string `json:"format"`
}

type linkDNSView struct {
	PresetIDs       []string `json:"preset_ids"`
	DefaultPresetID string   `json:"default_preset_id,omitempty"`
}

type subsAppV struct {
	Name            string `json:"name"`
	Kind            string `json:"kind"` // happ: takes the subscription link; amnezia: takes an AmneziaWG key
	DownloadURL     string `json:"download_url"`
	AddLinkTemplate string `json:"add_link_template"`
	Description     string `json:"description"`
	Recommended     bool   `json:"recommended"`
}

func subsSettingsView(r *adminv1.GetSubscriptionSettingsResponse) *SubsSettingsV {
	s := r.GetSettings()
	v := &SubsSettingsV{
		Title: nm(s.GetTitle()), EffectiveTitle: nm(r.GetEffectiveTitle()), Announcement: clean(s.GetAnnouncement(), 1000),
		SupportURL: clean(s.GetSupportUrl(), 500), UpdateIntervalHours: s.GetUpdateIntervalHours(), ServerNameTemplate: nm(s.GetServerNameTemplate()),
		Apps: map[string][]subsAppV{}, Rules: []serveRuleV{}, DefaultDNSPresetID: clean(s.GetDefaultDnsPresetId(), 60),
		LinkDeviceLimit: linkModeWord(s), DeviceIdleAfterDays: s.GetDeviceIdleAfterDays(), LinkAWG: subsettings.LinkAWG(s), LinkAutoSelect: subsettings.LinkAutoSelect(s), LinkAutoInterval: subsettings.LinkAutoInterval(s), SharedLinkUsers: r.GetSharedLinkUsers(),
		LinkAWGKeys: r.GetLinkAwgKeys(), HappPing: happPingWord(s.GetHappPing()), HappPingOnOpen: s.GetHappPingOnOpen(),
		ResponseHeaders: []responseHeaderV{}, ReservedHeaders: r.GetReservedHeaderNames(), MihomoTemplates: mihomoTemplateViews(s), RoutingProfiles: routingProfileViews(s),
	}
	for _, e := range s.GetResponseHeaders() {
		hv := responseHeaderV{Name: clean(e.GetName(), 64), Value: clean(e.GetValue(), 1000), Base64: e.GetBase64(), Formats: []string{}, Only: e.GetOnlyGroups(), Groups: cleanIDs(e.GetGroupIds())}
		for _, f := range e.GetFormats() {
			hv.Formats = append(hv.Formats, subFormatWord(f))
		}
		v.ResponseHeaders = append(v.ResponseHeaders, hv)
	}
	if link := s.GetLinkDns(); link != nil {
		v.LinkDNS.PresetIDs = cleanIDs(link.GetPresetIds())
		v.LinkDNS.DefaultPresetID = clean(link.GetDefaultPresetId(), 60)
	}
	for _, rule := range s.GetRules() {
		v.Rules = append(v.Rules, serveRuleV{UAContains: clean(rule.GetUaContains(), 200), Format: subFormatWord(rule.GetFormat())})
	}
	o := s.GetUserPage()
	v.UserPage.ShowAnnouncement, v.UserPage.ShowSupport, v.UserPage.ShowQR = o.GetShowAnnouncement(), o.GetShowSupport(), o.GetShowQr()
	v.UserPage.DeviceSelfService, v.UserPage.PagePassword, v.UserPage.DNSChoice = subsettings.SelfService(s), subsettings.PagePassword(s), subsettings.DNSChoice(s)
	v.UserPage.RUDirectKey, v.UserPage.ShowNodeNames = subsettings.RUDirect(s), subsettings.ShowNodeNames(s)
	for _, a := range s.GetApps() {
		p := platformWord(a.GetPlatform())
		v.Apps[p] = append(v.Apps[p], subsAppV{
			Name: nm(a.GetName()), Kind: kindWord(a.GetKind()), DownloadURL: clean(a.GetDownloadUrl(), 500),
			AddLinkTemplate: clean(a.GetAddLinkTemplate(), 500), Description: clean(a.GetDescription(), 200), Recommended: a.GetRecommended(),
		})
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// words

func platformWord(p adminv1.Platform) string { return enumName("PLATFORM_", p.String()) }

func kindWord(k adminv1.App) string { return enumName("APP_", k.String()) }

// platformTitle is how the page names a platform (the same in every language).
func platformTitle(p adminv1.Platform) string {
	return map[adminv1.Platform]string{
		adminv1.Platform_PLATFORM_IOS: "iOS", adminv1.Platform_PLATFORM_ANDROID: "Android", adminv1.Platform_PLATFORM_WINDOWS: "Windows",
		adminv1.Platform_PLATFORM_MACOS: "macOS", adminv1.Platform_PLATFORM_LINUX: "Linux",
	}[p]
}

func kindText(k adminv1.App) string {
	if k == adminv1.App_APP_AMNEZIA {
		return "AmneziaWG key"
	}
	return "by subscription link"
}

func platformOf(s string) (adminv1.Platform, error) {
	if v := adminv1.Platform_value["PLATFORM_"+strings.ToUpper(strings.TrimSpace(s))]; v != 0 {
		return adminv1.Platform(v), nil
	}
	return 0, errors.New("platform: ios, android, windows, macos or linux")
}

func kindOf(s string) (adminv1.App, error) {
	if v := adminv1.App_value["APP_"+strings.ToUpper(strings.TrimSpace(s))]; v != 0 {
		return adminv1.App(v), nil
	}
	return 0, errors.New("kind: happ (the app takes the subscription link) or amnezia (it takes an AmneziaWG key)")
}

// ---------------------------------------------------------------------------------------------------------------------
// reading and changing the document

// subsSettings reads the stored settings and the hash a plan pins.
func (c *call) subsSettings() (*adminv1.SubscriptionSettings, string, error) {
	r, err := c.cl.Subs.GetSubscriptionSettings(c.ctx, connect.NewRequest(&adminv1.GetSubscriptionSettingsRequest{}))
	if err != nil {
		return nil, "", apiError(err)
	}
	s := r.Msg.GetSettings()
	if s == nil {
		return nil, "", errors.New("the panel sent no subscription settings")
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(s)
	if err != nil {
		return nil, "", errors.New("internal error")
	}
	h := sha256.Sum256(b)
	return s, hex.EncodeToString(h[:16]), nil
}

// ponytail: the hash check and the save are two calls, so an admin save landing in the milliseconds between them would be
// overwritten; a compare-and-set in UpdateSubscriptionSettings closes that if it ever matters.
func changedSincePlan() error {
	return failure("changed_since_plan", "the subscription settings changed after the plan (someone saved them in the admin panel): make a new plan")
}

// findApp is the index of the app with this platform and name (ignoring case), -1 for none.
func findApp(apps []*adminv1.PlatformApp, p adminv1.Platform, name string) (int, error) {
	at := -1
	for i, a := range apps {
		if a.GetPlatform() == p && strings.EqualFold(strings.TrimSpace(a.GetName()), name) {
			if at >= 0 {
				return 0, errors.New("several apps on this platform have this name: change them in the admin panel")
			}
			at = i
		}
	}
	return at, nil
}

func appName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("name is required")
	}
	return s, visible("name", s)
}

// visible refuses an invisible formatting character (a bidi override, a zero-width space) in the agent's text: the owner
// approves what the card shows, and such a character could make it read as something else. Stricter than the admin's
// own form, where the owner types the text.
func visible(what, s string) error {
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
		return errors.New(what + ": invisible formatting characters are not allowed")
	}
	return nil
}

// checkSettings normalizes and validates a prospective save. Like the RPC, it excludes deleted
// Mihomo assignments but leaves the authored YAML (including its now-inert conditions) intact.
// Callers only pass inherited assignment IDs or new IDs they already checked against live groups.
func (c *call) checkSettings(s *adminv1.SubscriptionSettings, groups map[string]string) error {
	for _, t := range s.GetMihomoTemplates() {
		if len(t.GetGroupIds()) == 0 {
			continue
		}
		if groups == nil {
			var err error
			groups, err = c.groupNames()
			if err != nil {
				return err
			}
		}
		t.GroupIds = slices.DeleteFunc(t.GroupIds, func(id string) bool {
			_, live := groups[id]
			return !live
		})
	}
	subsettings.Normalize(s)
	if err := subsettings.ValidateContext(c.ctx, s); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return errors.New(strings.TrimPrefix(err.Error(), subsettings.ErrInvalid.Error()+": "))
	}
	return nil
}

type subsAppUpsertArgs struct {
	ReasonField
	Platform        string  `json:"platform" jsonschema:"ios, android, windows, macos or linux"`
	Name            string  `json:"name" jsonschema:"the app's name on the page; with the platform it says which app (ignoring case). An app that is not there yet is added at the end"`
	Kind            *string `json:"kind,omitempty" jsonschema:"happ: the app takes the subscription link; amnezia: it takes a per-device AmneziaWG key. Required for a new app"`
	DownloadURL     *string `json:"download_url,omitempty" jsonschema:"an http(s) link where people get the app; empty = none"`
	AddLinkTemplate *string `json:"add_link_template,omitempty" jsonschema:"the one-tap add link: an app scheme (myapp://...) or http(s), with the placeholders {url}, {url_enc} (URL-encoded) and {name_enc} (the URL-encoded subscription title); empty = the page offers to copy the link"`
	Description     *string `json:"description,omitempty" jsonschema:"one plain-text line on the app's card, at most 80 characters; empty = none"`
	Recommended     *bool   `json:"recommended,omitempty" jsonschema:"a recommended badge on the card"`
	// The hash of the settings the plan read (set by the plan, not the agent).
	SettingsHash string `json:"settings_hash,omitempty" jsonschema:"-"`
}

// upsert is the document with one app added or changed; before is nil for an add.
func (a subsAppUpsertArgs) upsert(c *call, s *adminv1.SubscriptionSettings) (next *adminv1.SubscriptionSettings, before, after *adminv1.PlatformApp, err error) {
	p, err := platformOf(a.Platform)
	if err != nil {
		return nil, nil, nil, err
	}
	name, err := appName(a.Name)
	if err != nil {
		return nil, nil, nil, err
	}
	next = proto.Clone(s).(*adminv1.SubscriptionSettings)
	at, err := findApp(next.Apps, p, name)
	if err != nil {
		return nil, nil, nil, err
	}
	if at < 0 {
		if a.Kind == nil {
			return nil, nil, nil, errors.New("kind is required for a new app: happ or amnezia")
		}
		after = &adminv1.PlatformApp{Platform: p, Name: name}
		next.Apps = append(next.Apps, after)
	} else {
		after = next.Apps[at]
		before = proto.Clone(after).(*adminv1.PlatformApp)
	}
	if a.Kind != nil {
		if after.Kind, err = kindOf(*a.Kind); err != nil {
			return nil, nil, nil, err
		}
	}
	for _, f := range []struct {
		what string
		in   *string
		to   *string
	}{{"download_url", a.DownloadURL, &after.DownloadUrl}, {"add_link_template", a.AddLinkTemplate, &after.AddLinkTemplate}, {"description", a.Description, &after.Description}} {
		if f.in != nil {
			if err := visible(f.what, *f.in); err != nil {
				return nil, nil, nil, err
			}
			*f.to = *f.in
		}
	}
	if a.Recommended != nil {
		after.Recommended = *a.Recommended
	}
	if err := c.checkSettings(next, nil); err != nil {
		return nil, nil, nil, err
	}
	if before != nil && proto.Equal(before, after) {
		return nil, nil, nil, errors.New("nothing to change: the app already looks like this")
	}
	return next, before, after, nil
}

type subsAppRemoveArgs struct {
	ReasonField
	Platform     string `json:"platform" jsonschema:"ios, android, windows, macos or linux"`
	Name         string `json:"name" jsonschema:"the app's name on the page (ignoring case)"`
	SettingsHash string `json:"settings_hash,omitempty" jsonschema:"-"`
}

func (a subsAppRemoveArgs) remove(c *call, s *adminv1.SubscriptionSettings) (next *adminv1.SubscriptionSettings, gone *adminv1.PlatformApp, err error) {
	p, err := platformOf(a.Platform)
	if err != nil {
		return nil, nil, err
	}
	name, err := appName(a.Name)
	if err != nil {
		return nil, nil, err
	}
	next = proto.Clone(s).(*adminv1.SubscriptionSettings)
	at, err := findApp(next.Apps, p, name)
	if err != nil {
		return nil, nil, err
	}
	if at < 0 {
		return nil, nil, errors.New("no app with this name on this platform (subscription_settings_get lists them)")
	}
	gone = next.Apps[at]
	next.Apps = append(next.Apps[:at], next.Apps[at+1:]...)
	if err := c.checkSettings(next, nil); err != nil {
		return nil, nil, err
	}
	return next, gone, nil
}

// ---------------------------------------------------------------------------------------------------------------------
// facts: the owner's card shows every field in full (values from the agent are untrusted and quoted there); an update
// shows only the fields that change, before -> after.

func appIdentity(a *adminv1.PlatformApp) []Fact {
	return []Fact{
		{Key: "platform", Value: platformTitle(a.GetPlatform())},
		{Key: "app", Value: a.GetName(), Untrusted: true},
	}
}

func appFields(a *adminv1.PlatformApp) []Fact {
	return []Fact{
		codedFact("kind", kindText(a.GetKind()), kindWord(a.GetKind())),
		{Key: "download_url", Value: a.GetDownloadUrl(), Untrusted: true},
		{Key: "add_link_template", Value: a.GetAddLinkTemplate(), Untrusted: true},
		{Key: "description", Value: a.GetDescription(), Untrusted: true},
		{Key: "recommended", Value: strconv.FormatBool(a.GetRecommended())},
	}
}

// textChange is "from -> to" of a field whose values came from data: both sides are untrusted params of the coded fact.
func textChange(key, from, to string) Fact {
	f := changeFact(key, strconv.Quote(from)+" -> "+strconv.Quote(to), from, to)
	f.UntrustedParams = []string{"from", "to"}
	return f
}

// safeTextChange keeps user or node text out of stored plan facts if it contains a credential-shaped value.
func safeTextChange(key, from, to string) Fact {
	return textChange(key, clean(from, maxParamValue), clean(to, maxParamValue))
}

// rejectSecretShaped refuses text the scrubber would redact; the raw value would otherwise have to be stored in the plan
// arguments for apply. It also avoids putting bearer-like links and key material into the owner's approval record.
func rejectSecretShaped(field, value string) error {
	if scrub(value) != value {
		return errors.New(field + " looks like a credential or secret link; remove it before planning")
	}
	return nil
}

func appChanges(before, after *adminv1.PlatformApp) []Fact {
	var out []Fact
	if before.GetKind() != after.GetKind() {
		out = append(out, changeFact("kind", kindText(before.GetKind())+" -> "+kindText(after.GetKind()), kindWord(before.GetKind()), kindWord(after.GetKind())))
	}
	for _, f := range []struct{ key, from, to string }{
		{"download_url", before.GetDownloadUrl(), after.GetDownloadUrl()},
		{"add_link_template", before.GetAddLinkTemplate(), after.GetAddLinkTemplate()},
		{"description", before.GetDescription(), after.GetDescription()},
	} {
		if f.from != f.to {
			out = append(out, textChange(f.key, f.from, f.to))
		}
	}
	if before.GetRecommended() != after.GetRecommended() {
		from, to := strconv.FormatBool(before.GetRecommended()), strconv.FormatBool(after.GetRecommended())
		out = append(out, changeFact("recommended", from+" -> "+to, from, to))
	}
	return out
}

var subsAppUpsert = changeSpec[subsAppUpsertArgs]{
	name: "subscription_app_upsert", min: ProfileOperator, danger: true, procs: settingsProcs,
	desc: "Add one app to the subscription page every user sees, or change one, identified by platform and name. For a change give only the fields " +
		"that change; the rest stay. Checked exactly like a save in the admin panel. Always needs the owner's approval in the admin panel.",
	plan: func(c *call, a subsAppUpsertArgs) (*planned, error) {
		cur, hash, err := c.subsSettings()
		if err != nil {
			return nil, err
		}
		_, before, after, err := a.upsert(c, cur)
		if err != nil {
			return nil, err
		}
		where := platformTitle(after.GetPlatform())
		facts := appIdentity(after)
		var summary string
		if before == nil {
			summary = "Add an app for " + where + " to every user's subscription page. The owner has to approve it first."
			facts = append(append(facts, codedFact("effect", "a new app card on every user's subscription page", "app_add")), appFields(after)...)
		} else {
			changes := appChanges(before, after)
			summary = "Change " + plural(len(changes), "field", "fields") + " of an app for " + where + " on every user's subscription page. The owner has to approve it first."
			facts = append(append(facts, codedFact("effect", "the app's card changes on every user's subscription page", "app_update")), changes...)
		}
		a.SettingsHash = hash
		return &planned{Summary: summary, Facts: facts, Danger: []string{dangerPage}, Params: a}, nil
	},
	apply: func(c *call, a subsAppUpsertArgs, _ Plan) (done, error) {
		cur, hash, err := c.subsSettings()
		if err != nil {
			return done{}, err
		}
		if hash != a.SettingsHash {
			return done{}, changedSincePlan()
		}
		next, before, _, err := a.upsert(c, cur)
		if err != nil {
			return done{}, err
		}
		if _, err := c.cl.Subs.UpdateSubscriptionSettings(c.ctx, connect.NewRequest(&adminv1.UpdateSubscriptionSettingsRequest{Settings: next})); err != nil {
			return done{}, apiError(err)
		}
		if before == nil {
			return doneWith("subscription_app_added", "App added to the subscription page."), nil
		}
		return doneWith("subscription_app_updated", "App changed on the subscription page."), nil
	},
}

var subsAppRemove = changeSpec[subsAppRemoveArgs]{
	name: "subscription_app_remove", min: ProfileOperator, danger: true, procs: settingsProcs,
	desc: "Remove one app, identified by platform and name, from the subscription page every user sees. Always needs the owner's approval in the admin panel.",
	plan: func(c *call, a subsAppRemoveArgs) (*planned, error) {
		cur, hash, err := c.subsSettings()
		if err != nil {
			return nil, err
		}
		_, gone, err := a.remove(c, cur)
		if err != nil {
			return nil, err
		}
		facts := append(append(appIdentity(gone), codedFact("effect", "the app's card disappears from every user's subscription page", "app_remove")), appFields(gone)...)
		a.SettingsHash = hash
		return &planned{
			Summary: "Remove an app for " + platformTitle(gone.GetPlatform()) + " from every user's subscription page. The owner has to approve it first.",
			Facts:   facts, Danger: []string{dangerPage}, Params: a,
		}, nil
	},
	apply: func(c *call, a subsAppRemoveArgs, _ Plan) (done, error) {
		cur, hash, err := c.subsSettings()
		if err != nil {
			return done{}, err
		}
		if hash != a.SettingsHash {
			return done{}, changedSincePlan()
		}
		next, _, err := a.remove(c, cur)
		if err != nil {
			return done{}, err
		}
		if _, err := c.cl.Subs.UpdateSubscriptionSettings(c.ctx, connect.NewRequest(&adminv1.UpdateSubscriptionSettingsRequest{Settings: next})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("subscription_app_removed", "App removed from the subscription page."), nil
	},
}
