package subs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Service implements SubscriptionService: the settings document, the list of client apps the registered
// protocol plugins support, and the "which format does this User-Agent get" probe. The session and the role
// (readonly reads, owner and helper write) are enforced by the HTTP server for every procedure.
type Service struct {
	st       *store.Store
	settings *subsettings.Cache
	reg      *protocols.Registry
	brand    func(ctx context.Context) (instance.Settings, error)
	dns      DefaultPresets // nil = no DNS module: default_dns_preset_id stays empty
	log      *slog.Logger
	notify   StateNotifier    // told when a switch to STRICT revoked devices; nil = nobody to tell
	preview  ProfilePreviewer // the views of the Mihomo template preview; nil = the preview is not available
	routing  Routing          // the Happ routing of the DNS module, for the preview of what an app gets; nil = none
}

// StateNotifier is told that credentials left the database and the nodes must hear about it; the fleet implements it.
type StateNotifier interface{ StateChanged() }

// NotifyWith sets who hears about devices that a switch of the device limit to STRICT revoked.
func (s *Service) NotifyWith(n StateNotifier) { s.notify = n }

// PreviewWith sets where the views of the Mihomo template preview come from (the access module).
func (s *Service) PreviewWith(p ProfilePreviewer) { s.preview = p }

// RoutingWith sets the DNS module's routing (the same one the handler is given), which the preview of what the apps receive uses.
func (s *Service) RoutingWith(r Routing) { s.routing = r }

// NewService builds the service; settings is the cache the public handler reads too, brand the loader of the
// instance brand (for effective_title).
func NewService(st *store.Store, settings *subsettings.Cache, reg *protocols.Registry, brand func(ctx context.Context) (instance.Settings, error), dns DefaultPresets, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, settings: settings, reg: reg, brand: brand, dns: dns, log: log}
}

// Handler returns the Connect path and handler of SubscriptionService.
func (s *Service) Handler() (string, http.Handler) {
	return adminv1connect.NewSubscriptionServiceHandler(s, connect.WithReadMaxBytes(1<<20))
}

func (s *Service) internal(what string, err error) error {
	s.log.Error("subscription settings: "+what, "code", "subscription_settings_operation_failed", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (s *Service) settingsSaveError(what string, err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	case errors.Is(err, subsettings.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err)
	default:
		return s.internal(what, err)
	}
}

// fillDNS puts the instance default DNS preset id and the offer for the link apps (kept by the DNS module) into the settings
// shown to the admin.
func (s *Service) fillDNS(ctx context.Context, set *adminv1.SubscriptionSettings) error {
	if s.dns == nil {
		return nil
	}
	id, err := s.dns.DefaultPresetID(ctx)
	if err != nil {
		return err
	}
	set.DefaultDnsPresetId = id
	set.LinkDns, err = s.dns.LinkOptions(ctx)
	return err
}

func (s *Service) effectiveTitle(ctx context.Context, set *adminv1.SubscriptionSettings) string {
	if set.GetTitle() != "" {
		return set.Title
	}
	b, err := s.brand(ctx)
	if err != nil {
		s.log.Warn("read brand", "code", "subscription_brand_read_failed", "err", err)
	}
	return b.BrandName()
}

func (s *Service) GetSubscriptionSettings(ctx context.Context, _ *connect.Request[adminv1.GetSubscriptionSettingsRequest]) (*connect.Response[adminv1.GetSubscriptionSettingsResponse], error) {
	set, err := subsettings.Load(ctx, s.st) // not the cache: the editor must see what is stored
	if err != nil {
		return nil, s.internal("load", err)
	}
	if err := s.fillDNS(ctx, set); err != nil {
		return nil, s.internal("default dns preset", err)
	}
	subsettings.FillRoutingInfo(set)
	resp := &adminv1.GetSubscriptionSettingsResponse{Settings: set, EffectiveTitle: s.effectiveTitle(ctx, set), ReservedHeaderNames: subhdr.ReservedNames()}
	shared, err := s.st.Access().SharedLinkUsers(ctx)
	if err != nil {
		return nil, s.internal("shared link users", err)
	}
	resp.SharedLinkUsers = uint32(shared)
	linkAWGKeys, err := s.st.Access().CountLinkAWGKeys(ctx)
	if err != nil {
		return nil, s.internal("link AWG keys", err)
	}
	resp.LinkAwgKeys = uint32(linkAWGKeys)
	if resp.SampleGroup, resp.ServerSamples, err = s.nameSamples(ctx); err != nil {
		return nil, s.internal("server name samples", err)
	}
	if b, err := s.brand(ctx); err == nil {
		resp.NamesLanguage = b.Language
	}
	return connect.NewResponse(resp), nil
}

// nameSamples is what a person of the group most people are in gets in Happ, in subscription order (access/sub.go):
// the servers of the group's profiles that run (the inbound on, pending or active, on an active node) and that Happ
// takes. The subscription's rule without a user's own node choice and apps, enough for a preview of names.
func (s *Service) nameSamples(ctx context.Context) (string, []*adminv1.ServerSample, error) {
	a := s.st.Access()
	groups, err := a.Groups(ctx)
	if err != nil || len(groups) == 0 {
		return "", nil, err
	}
	g := groups[0]
	for _, x := range groups[1:] {
		if x.UserCount > g.UserCount {
			g = x
		}
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return "", nil, err
	}
	type sample struct {
		nodeID, node, countryCode, profile string
		bandwidthMbps                      int
	}
	var candidates []sample
	for _, f := range full {
		p, ok := s.reg.Get(f.Profile.Protocol)
		if !ok || !slices.Contains(g.ProfileIDs, f.Profile.ID) || !g.GetsNode(f.Node.ID) || !f.Inbound.Enabled || f.Node.State != "active" ||
			(f.Inbound.State != "pending" && f.Inbound.State != "active") || !protocols.AllowedForApps(p, plugin.ClientHapp) {
			continue
		}
		candidates = append(candidates, sample{
			nodeID: f.Node.ID, node: f.Node.Name, countryCode: f.Node.CountryCode, profile: f.Profile.Name,
			bandwidthMbps: f.Node.BandwidthMbps,
		})
	}
	nodeIDs := make([]string, 0, len(candidates))
	capacityMbps := make(map[string]int, len(candidates))
	for _, candidate := range candidates {
		nodeIDs = append(nodeIDs, candidate.nodeID)
		capacityMbps[candidate.nodeID] = candidate.bandwidthMbps
	}
	now := time.Now().UTC()
	liveRows, err := s.st.NodeLive(ctx, now, "", false)
	if err != nil {
		return "", nil, err
	}
	live := make(map[string]store.NodeLiveRow, len(liveRows))
	for _, row := range liveRows {
		live[row.NodeID] = row
	}
	usage := access.CurrentNetworkUtilization(nodeIDs, capacityMbps, live, now)
	var out []*adminv1.ServerSample
	for _, candidate := range candidates {
		server := &adminv1.ServerSample{Node: candidate.node, CountryCode: candidate.countryCode, Profile: candidate.profile}
		if sample, ok := usage[candidate.nodeID]; ok && sample.LoadPercent != nil {
			percent := uint32(*sample.LoadPercent)
			server.LoadPercent = &percent
		}
		out = append(out, server)
	}
	if len(out) == 0 {
		return "", nil, nil
	}
	return g.Name, out, nil
}

func (s *Service) UpdateSubscriptionSettings(ctx context.Context, req *connect.Request[adminv1.UpdateSubscriptionSettingsRequest]) (*connect.Response[adminv1.UpdateSubscriptionSettingsResponse], error) {
	admin, ok := auth.AdminFrom(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("not signed in"))
	}
	// Before anything is written, so a refused request changes nothing (the DNS offer below is saved first).
	if err := s.ownerOnly(ctx, admin, req.Msg.GetSettings()); err != nil {
		return nil, err
	}
	// Reconcile deleted assignments before validating variants: a stale group must not make a now-inert block fail validation.
	// Both checks precede DNS writes. DNS is still written before settings so an invalid offer or a deleted DNS preset does
	// not leave the settings saved (and shared devices revoked) after a refused request.
	next, _ := proto.Clone(req.Msg.GetSettings()).(*adminv1.SubscriptionSettings)
	if err := s.settingGroups(ctx, next); err != nil {
		return nil, s.settingsSaveError("groups of the settings", err)
	}
	if next != nil {
		next.DefaultDnsPresetId, next.LinkDns = "", nil
		subsettings.Normalize(next)
	}
	if err := subsettings.ValidateContext(ctx, next); err != nil {
		return nil, s.settingsSaveError("validate", err)
	}
	if s.dns != nil {
		if o := req.Msg.Settings.GetLinkDns(); o != nil { // absent: the offer stays as it is
			switch err := s.dns.SetLinkOptions(ctx, o); {
			case errors.Is(err, dns.ErrLinkOptions):
				return nil, connect.NewError(connect.CodeInvalidArgument, err)
			case err != nil:
				return nil, s.settingsSaveError("set link dns options", err)
			}
		}
		switch err := s.dns.SetDefaultPresetID(ctx, req.Msg.Settings.GetDefaultDnsPresetId()); {
		case errors.Is(err, dns.ErrUnknownPreset):
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("default_dns_preset_id: no such preset"))
		case err != nil:
			return nil, s.settingsSaveError("set default dns preset", err)
		}
	}
	// A mirror node answers by the format rules and is told of a change. Stored settings that cannot be read count as one.
	before, beforeErr := subsettings.Load(ctx, s.st)
	set, revoked, err := s.settings.UpdateRevoking(ctx, next)
	if err != nil {
		return nil, s.settingsSaveError("save", err)
	}
	set = proto.Clone(set).(*adminv1.SubscriptionSettings) // the cache keeps its own copy: the info is for this answer only
	if err := s.fillDNS(ctx, set); err != nil {
		return nil, s.settingsSaveError("default dns preset", err)
	}
	subsettings.FillRoutingInfo(set)
	sameRules := beforeErr == nil && slices.EqualFunc(before.Rules, set.Rules, func(a, b *adminv1.ServeRule) bool { return proto.Equal(a, b) })
	sameLimit := beforeErr == nil && limitRefuses(before) == limitRefuses(set) && before.GetDeviceIdleAfterDays() == set.GetDeviceIdleAfterDays()
	if (revoked > 0 || !sameRules || !sameLimit) && s.notify != nil {
		// revoked: the shared places are gone from the database, the nodes drop their credentials. The limit and the idle term
		// decide which idle devices the nodes serve.
		s.notify.StateChanged()
	}
	// The audit row says that the settings changed and how big they are, never their texts.
	params, _ := json.Marshal(map[string]any{
		"apps": len(set.Apps), "rules": len(set.Rules), "response_headers": len(set.ResponseHeaders), "mihomo_templates": len(set.MihomoTemplates), "routing_profiles": len(set.RoutingProfiles), "link_device_limit": store.LinkModeOf(linkModeWord(set)),
		"link_awg": subsettings.LinkAWG(set), "link_auto_select": subsettings.LinkAutoSelect(set), "shared_revoked": revoked,
	})
	entry := store.AuditEntry{Actor: admin.ID, Action: "subscription_settings_update", Result: "ok", Params: string(params)}
	if ip := auth.ClientIPFrom(ctx); ip.IsValid() {
		entry.IP = ip.String()
	}
	if err := s.st.Audit(ctx, time.Now(), entry); err != nil {
		s.log.Warn("audit", "code", "subscription_audit_write_failed", "action", entry.Action, "err", err)
	}
	return connect.NewResponse(&adminv1.UpdateSubscriptionSettingsResponse{Settings: set}), nil
}

// errMihomoOwnerOnly is the refusal of a change of the Mihomo templates by anybody but the owner (an admin token acts as the owner;
// so does the apply of an operator's plan of subscription_mihomo_template_set that the owner approved).
// A template is the whole config its people get, with the providers and rules it names: more than the rest of the settings.
var errMihomoOwnerOnly = connect.NewError(connect.CodePermissionDenied, errors.New("mihomo_templates_owner_only: only the owner can change the Mihomo templates"))

// errRoutingOwnerOnly is the same refusal for the routing profiles of Happ and INCY (the apply of an approved plan of
// subscription_routing_set passes): a profile decides where the traffic of its people goes.
var errRoutingOwnerOnly = connect.NewError(connect.CodePermissionDenied, errors.New("routing_profiles_owner_only: only the owner can change the routing profiles"))

// ownerOnly refuses a save that changes the Mihomo templates or the routing profiles when the caller is not the owner. The rest of
// the settings stay open to a helper, which is how the form sends them: the whole document, those lists as it read them.
func (s *Service) ownerOnly(ctx context.Context, admin store.Admin, set *adminv1.SubscriptionSettings) error {
	if admin.Role == store.RoleOwner {
		return nil
	}
	tool := auth.ApprovedPlanTool(ctx) // an approved plan frees the one list its tool is for
	checkTemplates, checkRouting := tool != auth.MihomoTemplateTool, tool != auth.RoutingProfileTool
	if !checkTemplates && !checkRouting {
		return nil
	}
	stored, err := subsettings.Load(ctx, s.st)
	if err != nil {
		return s.settingsSaveError("settings for the owner check", err)
	}
	differs := func(skip func(id string) bool) (templates, routing bool) {
		templates = checkTemplates && templatesDiffer(set.GetMihomoTemplates(), stored.GetMihomoTemplates(), skip)
		routing = checkRouting && subsettings.RoutingProfilesDiffer(set.GetRoutingProfiles(), stored.GetRoutingProfiles(), skip)
		return
	}
	if t, r := differs(nil); !t && !r {
		return nil
	}
	// A group that was deleted since may still stand in the stored list: a save drops it (settingGroups), so it is not a change.
	groups, err := s.st.Access().Groups(ctx)
	if err != nil {
		return s.settingsSaveError("groups for the owner check", err)
	}
	live := make(map[string]bool, len(groups))
	for _, g := range groups {
		live[g.ID] = true
	}
	t, r := differs(func(id string) bool { return !live[id] })
	switch {
	case t:
		return errMihomoOwnerOnly
	case r:
		return errRoutingOwnerOnly
	}
	return nil
}

// templatesDiffer says whether two lists give people different profiles: a template by name (as saved: trimmed, any case), its text
// and its groups as a set (those that skip says to leave out). The order of the list is not compared: a group has one template at
// most, so no order decides which one a person gets.
func templatesDiffer(a, b []*adminv1.MihomoTemplate, skip func(id string) bool) bool {
	if len(a) != len(b) {
		return true
	}
	byName := make(map[string]*adminv1.MihomoTemplate, len(b))
	for _, t := range b {
		byName[strings.ToLower(strings.TrimSpace(t.GetName()))] = t
	}
	groups := func(t *adminv1.MihomoTemplate) []string {
		ids := slices.DeleteFunc(slices.Clone(t.GetGroupIds()), func(id string) bool { return skip != nil && skip(id) })
		slices.Sort(ids)
		return slices.Compact(ids)
	}
	for _, t := range a {
		o, ok := byName[strings.ToLower(strings.TrimSpace(t.GetName()))]
		if !ok || o.GetYaml() != t.GetYaml() || !slices.Equal(groups(o), groups(t)) {
			return true
		}
	}
	return false
}

// settingGroups reconciles the response header, Mihomo template and routing profile assignments in a private copy of the request.
// A nonexistent group is refused unless the stored settings already name it in the same list: it was deleted since and drops
// out of the assignment list so a save from another tab does not fail over it.
func (s *Service) settingGroups(ctx context.Context, set *adminv1.SubscriptionSettings) error {
	used := false
	for _, e := range set.GetResponseHeaders() {
		used = used || len(e.GetGroupIds()) > 0
	}
	for _, t := range set.GetMihomoTemplates() {
		used = used || len(t.GetGroupIds()) > 0
	}
	for _, e := range set.GetRoutingProfiles() {
		used = used || len(e.GetGroupIds()) > 0
	}
	if !used {
		return nil
	}
	groups, err := s.st.Access().Groups(ctx)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(groups))
	for _, g := range groups {
		live[g.ID] = true
	}
	stored, err := subsettings.Load(ctx, s.st)
	if err != nil {
		return err
	}
	hadHeader, hadTemplate, hadRouting := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range stored.GetRoutingProfiles() {
		for _, id := range e.GetGroupIds() {
			hadRouting[id] = true
		}
	}
	for _, e := range stored.GetResponseHeaders() {
		for _, id := range e.GetGroupIds() {
			hadHeader[id] = true
		}
	}
	for _, t := range stored.GetMihomoTemplates() {
		for _, id := range t.GetGroupIds() {
			hadTemplate[id] = true
		}
	}
	for i, e := range set.ResponseHeaders {
		if len(e.GetGroupIds()) == 0 {
			continue
		}
		e.GroupIds = slices.DeleteFunc(e.GroupIds, func(id string) bool { return !live[id] && hadHeader[id] })
		for _, id := range e.GroupIds {
			if !live[id] {
				return fmt.Errorf("%w: response_headers[%d].group_ids: no such group", subsettings.ErrInvalid, i)
			}
		}
	}
	for i, t := range set.MihomoTemplates {
		if len(t.GetGroupIds()) == 0 {
			continue
		}
		t.GroupIds = slices.DeleteFunc(t.GroupIds, func(id string) bool { return !live[id] && hadTemplate[id] })
		for _, id := range t.GroupIds {
			if !live[id] {
				return fmt.Errorf("%w: mihomo_templates[%d].group_ids: no such group", subsettings.ErrInvalid, i)
			}
		}
	}
	for i, e := range set.RoutingProfiles {
		if len(e.GetGroupIds()) == 0 {
			continue
		}
		e.GroupIds = slices.DeleteFunc(e.GroupIds, func(id string) bool { return !live[id] && hadRouting[id] })
		for _, id := range e.GroupIds {
			if !live[id] {
				return fmt.Errorf("%w: routing_profiles[%d].group_ids: no such group", subsettings.ErrInvalid, i)
			}
		}
	}
	return nil
}

// PreviewRoutingProfile reads what the owner pasted as a save does, and returns the entry that would be stored with what it holds.
func (s *Service) PreviewRoutingProfile(_ context.Context, req *connect.Request[adminv1.PreviewRoutingProfileRequest]) (*connect.Response[adminv1.PreviewRoutingProfileResponse], error) {
	e, err := subsettings.RoutingProfileOf(req.Msg.GetInput())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return connect.NewResponse(&adminv1.PreviewRoutingProfileResponse{Profile: e}), nil
}

// PreviewResponseHeaders says which of the own headers of the list one person's answer carries for a User-Agent: the answer
// format that User-Agent is served by the saved rules, the person's group and whether their subscription serves them at all.
func (s *Service) PreviewResponseHeaders(ctx context.Context, req *connect.Request[adminv1.PreviewResponseHeadersRequest]) (*connect.Response[adminv1.PreviewResponseHeadersResponse], error) {
	m := req.Msg
	if len(m.UserAgent) > 1024 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("user agent is too long"))
	}
	list, err := subsettings.CheckResponseHeaders(m.Headers)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	u, err := s.st.Access().User(ctx, m.UserId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such person"))
	} else if err != nil {
		return nil, s.internal("preview user", err)
	}
	_, format, _ := Choose(s.settings.Get(ctx), m.UserAgent)
	resp := &adminv1.PreviewResponseHeadersResponse{Format: format}
	if g, err := s.st.Access().Group(ctx, u.GroupID); err == nil {
		resp.GroupName = g.Name
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, s.internal("preview group", err)
	}
	switch {
	case format == adminv1.SubFormat_SUB_FORMAT_USER_PAGE:
		resp.NotServed = "page"
	case format == adminv1.SubFormat_SUB_FORMAT_DECOY:
		resp.NotServed = "decoy"
	case access.SubscriptionStatus(u, time.Now()) != access.StatusActive:
		resp.NotServed = "no_access"
	default:
		for _, h := range subsettings.ResponseHeadersFor(&adminv1.SubscriptionSettings{ResponseHeaders: list}, u.GroupID, format) {
			resp.Headers = append(resp.Headers, &adminv1.SentHeader{Name: h.Name, Value: h.Value, Base64: h.Base64})
		}
		// The saved routing profile goes with the link list to Happ and INCY, as the handler does it.
		if app := routingApp(m.UserAgent); app != "" && format == adminv1.SubFormat_SUB_FORMAT_BASE64_URIS {
			on := s.previewOnNodes(u.ID)
			rt := routingFor(ctx, s.settings.Get(ctx), u.GroupID, u.ID, app, routingOn(s.routing, on), s.previewPreset(ctx, u.ID, on), s.log, dns.NoAdList) // no X-Device-OS here: like an unknown OS, no ad list (adListOpts)
			if rt.Header != "" {
				resp.Headers = append(resp.Headers, &adminv1.SentHeader{Name: "routing", Value: rt.Header})
			}
			resp.RoutingInBody = rt.Body != ""
		}
	}
	return connect.NewResponse(resp), nil
}

// previewOnNodes is access.SubView.OnNodes of the person for the routing preview: the address their answer would carry, and no
// mark is stored. Their view is read only for the preset with the node's resolver.
func (s *Service) previewOnNodes(userID string) func(context.Context, dns.Preset) dns.Preset {
	return func(ctx context.Context, p dns.Preset) dns.Preset {
		if p.ID != dns.NodeResolverPresetID || s.preview == nil {
			return p
		}
		v, err := s.preview.PreviewSubscriptionWith(ctx, userID, access.SubOptions{Format: plugin.FormatURIList})
		if err != nil || v.OnNodes == nil {
			return p
		}
		return v.OnNodes(ctx, p)
	}
}

// previewPreset is the person's DNS preset for the routing preview (nil when the DNS module is not wired or has none).
func (s *Service) previewPreset(ctx context.Context, userID string, on func(context.Context, dns.Preset) dns.Preset) func() *dns.Preset {
	return func() *dns.Preset {
		e, _ := s.routing.(Effective)
		if e == nil {
			return nil
		}
		p, err := e.LinkEffective(ctx, userID)
		if err != nil {
			return nil
		}
		p = on(ctx, p)
		return &p
	}
}

// clientNames are the display names of the client ids the plugins refer to.
var clientNames = map[plugin.ClientID]string{
	plugin.ClientHapp: "Happ", plugin.ClientAmnezia: "AmneziaVPN", plugin.ClientTelegram: "Telegram",
	plugin.ClientMihomo: "Mihomo / Clash Meta", plugin.ClientSingbox: "sing-box",
	plugin.ClientTrustTunnel: "TrustTunnel", plugin.ClientMistgate: "Mistgate",
}

// formatOf maps a plugin wire format to the serving format of the settings; 0 = not a serving format (yet).
func formatOf(f plugin.ClientFormat) adminv1.SubFormat {
	switch f {
	case plugin.FormatURIList:
		return adminv1.SubFormat_SUB_FORMAT_BASE64_URIS
	case plugin.FormatMihomo:
		return adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML
	case plugin.FormatXrayJSON:
		return adminv1.SubFormat_SUB_FORMAT_XRAY_JSON
	case plugin.FormatSingbox:
		return adminv1.SubFormat_SUB_FORMAT_SINGBOX_JSON
	}
	return adminv1.SubFormat_SUB_FORMAT_UNSPECIFIED
}

func (s *Service) ListClients(context.Context, *connect.Request[adminv1.ListClientsRequest]) (*connect.Response[adminv1.ListClientsResponse], error) {
	byID := map[plugin.ClientID]*adminv1.ClientInfo{}
	var order []plugin.ClientID
	for _, p := range s.reg.List() {
		for _, c := range p.Clients() {
			ci := byID[c.Client]
			if ci == nil {
				name := clientNames[c.Client]
				if name == "" {
					name = string(c.Client)
				}
				ci = &adminv1.ClientInfo{Id: string(c.Client), Name: name}
				byID[c.Client] = ci
				order = append(order, c.Client)
			}
			if !slices.Contains(ci.Protocols, p.ID()) {
				ci.Protocols = append(ci.Protocols, p.ID())
			}
			for _, f := range c.Formats {
				if sf := formatOf(f); sf != 0 && !slices.Contains(ci.Formats, sf) {
					ci.Formats = append(ci.Formats, sf)
				}
			}
		}
	}
	resp := &adminv1.ListClientsResponse{}
	for _, id := range order {
		resp.Clients = append(resp.Clients, byID[id])
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) TestUserAgent(ctx context.Context, req *connect.Request[adminv1.TestUserAgentRequest]) (*connect.Response[adminv1.TestUserAgentResponse], error) {
	if len(req.Msg.UserAgent) > 1024 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("user agent is too long"))
	}
	rule, format, browser := Choose(s.settings.Get(ctx), req.Msg.UserAgent)
	return connect.NewResponse(&adminv1.TestUserAgentResponse{RuleIndex: int32(rule), Format: format, Browser: browser}), nil
}

// limitRefuses: the device limit turns devices away, in either of the two modes that do.
func limitRefuses(set *adminv1.SubscriptionSettings) bool {
	return store.LinkModeOf(linkModeWord(set)) != store.LinkModeTrack
}

// linkModeWord is the stored word of the mode in force in settings (for the audit row).
func linkModeWord(set *adminv1.SubscriptionSettings) string {
	switch set.GetLinkDeviceLimit() {
	case adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_ENFORCE:
		return store.LinkModeEnforce
	case adminv1.LinkDeviceLimit_LINK_DEVICE_LIMIT_STRICT:
		return store.LinkModeStrict
	}
	return store.LinkModeTrack
}
