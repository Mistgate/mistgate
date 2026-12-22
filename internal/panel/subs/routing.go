package subs

import (
	"context"
	"log/slog"
	"net/http"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// Effective resolves the DNS preset of a user's link apps (dns.LinkDNS: the person's pick for them, the user's, the group's,
// the offer's default, the instance's); *dns.Service implements it.
type Effective interface {
	LinkEffective(ctx context.Context, userID string) (dns.Preset, error)
}

// onView is e for one view: the preset with the node's resolver as that view's servers allow (access.SubView.OnNodes).
type onView struct {
	e  Effective
	on func(context.Context, dns.Preset) dns.Preset
}

func (o onView) LinkEffective(ctx context.Context, userID string) (dns.Preset, error) {
	p, err := o.e.LinkEffective(ctx, userID)
	if err != nil || o.on == nil {
		return p, err
	}
	return o.on(ctx, p), nil
}

// routingOn is rt with on put over the preset it reads itself (HappRouting reads it past linkPreset).
func routingOn(rt Routing, on func(context.Context, dns.Preset) dns.Preset) Routing {
	if h, ok := rt.(happRouting); ok && on != nil {
		return happRouting{onView{h.e, on}}
	}
	return rt
}

// HappRouting makes the Routing of the handler from the DNS module: the `routing` header value is the preset of the user's
// link apps as a Happ routing profile. An error (Happ cannot express any main server of the preset) leaves the header out.
func HappRouting(e Effective) Routing { return happRouting{e} }

type happRouting struct{ e Effective }

// LinkEffective lets the handler take the DNS preset of a user for the Mihomo, Xray JSON and sing-box profiles from the same
// module (Config.DNS defaults to the Routing when it has this method), so wiring HappRouting wires both.
func (h happRouting) LinkEffective(ctx context.Context, userID string) (dns.Preset, error) {
	return h.e.LinkEffective(ctx, userID)
}

func (h happRouting) HappRouting(ctx context.Context, userID string, opts ...dns.RoutingOption) (string, error) {
	p, err := h.e.LinkEffective(ctx, userID)
	if err != nil {
		return "", err
	}
	return dns.HappRouting(p, opts...)
}

// DefaultPresets reads and writes the instance default DNS preset and the offer for the link apps (owned by the DNS module,
// shown in the subscription settings as default_dns_preset_id and link_dns); *dns.Service implements it.
type DefaultPresets interface {
	DefaultPresetID(ctx context.Context) (string, error)
	SetDefaultPresetID(ctx context.Context, id string) error
	LinkOptions(ctx context.Context) (*adminv1.LinkDnsOptions, error)
	SetLinkOptions(ctx context.Context, o *adminv1.LinkDnsOptions) error
}

// routingAnswer is the routing an app gets in one answer: Header is the value of the `routing` header, Body the link as a line of the
// subscription body when it is too long for the header (subsettings.MaxRoutingHeaderValue); at most one of them is set.
type routingAnswer struct{ Header, Body string }

// routingFor is the routing profile of an app (app is "happ" or "incy") for a person of a main group:
//
//   - the owner's profile of that group (subsettings.RoutingProfileFor), with the DNS fields of the person's DNS preset in place of
//     its own (a preset with no server the app can take leaves the profile's own), in the mode the owner chose, under the scheme of
//     the app; never the node's resolver when that profile would send it outside the tunnel (dns.Preset.ForRoutingProfile);
//   - no profile of the owner: Happ gets the DNS profile of the person's preset, exactly as it did before the owner could have a profile
//     (rt.HappRouting); INCY gets the same profile under its own scheme, which reads the same fields (docs.incy.cc/en/routing).
//
// presetOf is the person's DNS preset (nil when there is none); it is asked only when an answer needs it. opts reach the generated DNS
// profile only (dns.NoAdList for a memory-limited device); the owner's profile takes just the DNS fields of the preset, never its
// ad rules, so it is the same for every device.
func routingFor(ctx context.Context, set *adminv1.SubscriptionSettings, groupID, userID, app string, rt Routing, presetOf func() *dns.Preset, log *slog.Logger, opts ...dns.RoutingOption) routingAnswer {
	if e := subsettings.RoutingProfileFor(set, groupID); e != nil {
		doc, ok := subsettings.RoutingDocOf(e)
		if !ok {
			return routingAnswer{}
		}
		if pre := presetOf(); pre != nil {
			if f, err := dns.ProfileDNSOf(pre.ForRoutingProfile(doc.GlobalProxy, doc.DirectIp, doc.BlockIp)); err != nil {
				log.Warn("routing profile: the person's DNS preset is not put in", "code", "subscription_routing_dns_unavailable", "err", err)
			} else {
				doc = doc.WithDNS(subsettings.RoutingDNS{
					RemoteType: f.RemoteType, RemoteDomain: f.RemoteDomain, RemoteIP: f.RemoteIP,
					DomesticType: f.DomesticType, DomesticDomain: f.DomesticDomain, DomesticIP: f.DomesticIP, Hosts: f.Hosts,
				})
			}
		}
		link := doc.Link(app, e.GetOnlyAdd())
		if len(link) > subsettings.MaxRoutingHeaderValue {
			return routingAnswer{Body: link}
		}
		return routingAnswer{Header: link}
	}
	if rt == nil {
		return routingAnswer{}
	}
	switch app {
	case "happ":
		val, err := rt.HappRouting(ctx, userID, opts...)
		if err != nil {
			log.Warn("happ routing header skipped", "code", "subscription_happ_routing_unavailable", "err", err) // no user id, no token in the log
		}
		return routingAnswer{Header: val}
	case "incy":
		if pre := presetOf(); pre != nil {
			val, err := dns.AppRouting(*pre, app, opts...)
			if err != nil {
				log.Warn("incy routing header skipped", "code", "subscription_incy_routing_unavailable", "err", err)
			}
			return routingAnswer{Header: val}
		}
	}
	return routingAnswer{}
}

// routing is routingFor for the answer to a request: the link list of an active person to Happ or INCY; nothing for any other client.
func (h *handler) routing(r *http.Request, v access.SubView, set *adminv1.SubscriptionSettings) routingAnswer {
	app := routingApp(r.UserAgent())
	if app == "" || v.Status != access.StatusActive || v.UserID == "" {
		return routingAnswer{}
	}
	if v.Refusal != "" && subsettings.RoutingProfileFor(set, v.GroupID) != nil {
		return routingAnswer{} // a refused device is not handed the owner's rules (the DNS profile of its preset it always got)
	}
	ctx := r.Context()
	return routingFor(ctx, set, v.GroupID, v.UserID, app, routingOn(h.cfg.Routing, v.OnNodes), func() *dns.Preset { return h.linkPreset(ctx, v) }, h.cfg.Log, adListOpts(deviceHint(r))...)
}

// adListOpts is dns.NoAdList for a device whose app runs under the iOS memory limit of a VPN extension (about 50 MB): iOS, iPadOS
// and tvOS, and a request that does not say its OS (or says one we do not know), because a tunnel that dies on the geosite:category-ads-all
// list is worse than a missing ad block. Android, Windows, macOS and Linux keep the list. It is used for the routing profile of Happ and
// INCY and for the Xray JSON answer (Happ, v2RayTun, Streisand and others read it on iOS too).
func adListOpts(d access.DeviceHint) []dns.RoutingOption {
	switch d.Platform() {
	case "android", "windows", "macos", "linux":
		return nil
	}
	return []dns.RoutingOption{dns.NoAdList}
}
