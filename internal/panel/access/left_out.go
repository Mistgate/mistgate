package access

import (
	"context"
	"encoding/json"
	"slices"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Which of a person's servers the format of their app does not carry (Device.left_out). The answer comes from the render the
// subscription itself calls, so there is no second list of rules. A server here is a profile on a node: its copies through relays
// and at the IPv6 entry are the same server.

// linkServer is a server the person's link offers in at least one format, ready to be rendered.
type linkServer struct {
	proto  protocols.Protocol
	f      store.AccessInboundFull
	merged json.RawMessage
	spec   plugin.InboundSpec
}

// linkServers lists what subView would put on the link of an active person, before the format has its say.
func (s *Service) linkServers(ctx context.Context, u store.AccessUser, gs store.AccessGroups, full []store.AccessInboundFull) ([]linkServer, error) {
	full = slices.DeleteFunc(slices.Clone(full), func(f store.AccessInboundFull) bool {
		return wireGuardProfile(f.Profile) || !s.usable(f, gs, u)
	})
	var relays map[string][]store.RelayLink
	if slices.ContainsFunc(full, func(f store.AccessInboundFull) bool { return !f.Inbound.DirectInSubscriptions }) {
		links, err := s.st.RelayLinks(ctx, store.RelayFilter{EnabledOnly: true})
		if err != nil {
			return nil, err
		}
		relays = s.subRelays(links, full, gs, u, plugin.FormatURIList)
	}
	linkAWG := true
	if slices.ContainsFunc(full, func(f store.AccessInboundFull) bool {
		p, _ := s.reg.Get(f.Profile.Protocol)
		return protocols.IsPerDevice(p)
	}) {
		set, err := subsettings.Load(ctx, s.st)
		if err != nil {
			return nil, err
		}
		linkAWG = subsettings.LinkAWG(set)
	}
	var out []linkServer
	for _, f := range full {
		proto, _ := s.reg.Get(f.Profile.Protocol)
		if _, _, telegram, _, _ := clientApps(proto); telegram || protocols.IsPerDevice(proto) && !linkAWG {
			continue // Telegram has links of its own; the owner took AmneziaWG off the link, which is no loss to report
		}
		merged, err := s.mergedSettings(f.Profile)
		if err != nil {
			continue // broken in every format: the profile says so itself
		}
		spec, err := s.buildSpec(f, merged)
		if err != nil {
			continue
		}
		if _, pinOK := protocols.NormalizePin(f.Inbound.CertPinSHA256); spec.TLS.Mode == plugin.TLSSelfSigned && !pinOK {
			continue // no format has it until the node reports its certificate
		}
		if !slices.ContainsFunc(serverPaths(f.Node, spec, relays[f.Inbound.ID]), func(p serverPath) bool {
			return p.Kind != pathDirect || f.Inbound.DirectInSubscriptions
		}) {
			continue
		}
		out = append(out, linkServer{proto: proto, f: f, merged: merged, spec: spec})
	}
	return out, nil
}

// leftOut says which of the servers the format does not carry and why; all: it carries none of them.
func leftOut(servers []linkServer, format plugin.ClientFormat) (out []*adminv1.LeftOutServer, all bool) {
	for _, srv := range servers {
		in := protocols.InboundInput{PluginPublic: json.RawMessage(srv.f.Inbound.PluginPublicJSON)}
		frag, ok := trialRender(srv.proto, srv.merged, srv.f.Node, in, srv.spec, format, srv.f.Inbound.CertPinSHA256)
		if ok {
			continue
		}
		out = append(out, &adminv1.LeftOutServer{NodeId: srv.f.Node.ID, NodeName: srv.f.Node.Name, ProfileName: srv.f.Profile.Name, Note: dropNote(frag)})
	}
	return out, len(out) > 0 && len(out) == len(servers)
}

// markLeftOut fills sub_format and left_out of the link devices whose format is known. devs are the stored rows of the devices. The
// list is a hint: when it cannot be made the card opens without it.
func (s *Service) markLeftOut(ctx context.Context, u store.AccessUser, gs store.AccessGroups, full []store.AccessInboundFull, devs []store.AccessDevice, out []*adminv1.Device) {
	u, status := currentSubscriptionUser(u, s.now())
	if status != StatusActive {
		return // there are no servers for another reason
	}
	formats := map[string]plugin.ClientFormat{}
	for _, d := range devs {
		if d.Kind == store.DeviceKindLink && !d.Implicit && len(d.KeyHash) == 0 && d.SubFormat != "" {
			formats[d.ID] = plugin.ClientFormat(d.SubFormat)
		}
	}
	if len(formats) == 0 {
		return
	}
	servers, err := s.linkServers(ctx, u, gs, full)
	if err != nil {
		s.log.Warn("access: cannot tell which servers the apps do not get", "code", "left_out_servers_failed", "user", u.ID, "err", err)
	}
	for _, f := range profileFormatOrder {
		var left []*adminv1.LeftOutServer
		var all, done bool
		for _, d := range out {
			if formats[d.Id] != f.render {
				continue
			}
			if !done { // one render of the servers per format, however many devices have it
				left, all = leftOut(servers, f.render)
				done = true
			}
			d.SubFormat, d.LeftOut, d.LeftOutAll = f.api, left, all
		}
	}
}
