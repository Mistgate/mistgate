//go:build !js

package access

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// dnsCheckTimeout bounds all the lookups of one check: a resolver that does not answer must not hold the admin's request.
const dnsCheckTimeout = 15 * time.Second

// GetDnsTunnelRecords says which DNS records the owner adds for the zone of a DNS tunnel inbound and, with check, what the public
// DNS holds. Nothing in it is secret except for a token the owner has not allowed to see node addresses: the A record's value is the
// node's address, which it does not get (address_hidden).
func (s *Service) GetDnsTunnelRecords(ctx context.Context, req *connect.Request[adminv1.GetDnsTunnelRecordsRequest]) (*connect.Response[adminv1.GetDnsTunnelRecordsResponse], error) {
	f, merged, err := s.loadFull(ctx, req.Msg.InboundId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("inbound")
	} else if err != nil {
		return nil, s.internal("load inbound", err)
	}
	if f.Profile.Protocol != protocols.DNSTunnelID {
		return nil, coded(connect.CodeInvalidArgument, "not_dnstunnel")
	}
	var settings dnstunnel.Settings
	if err := json.Unmarshal(merged, &settings); err != nil {
		return nil, s.internal("read DNS tunnel settings", err)
	}
	pub, err := dnstunnel.ParsePublic(json.RawMessage(f.Inbound.PluginPublicJSON))
	if err != nil {
		return nil, s.internal("read DNS tunnel inbound", err)
	}
	zone, nsName := dnstunnel.Zone(settings.BaseDomain, pub.Label), dnstunnel.NSName(settings.BaseDomain, pub.Label)

	resp := &adminv1.GetDnsTunnelRecordsResponse{
		InboundId: f.Inbound.ID, NodeId: f.Node.ID, NodeName: f.Node.Name, ProfileId: f.Profile.ID, ProfileName: f.Profile.Name,
		Zone: zone, NsName: nsName, Verdict: "unchecked", Reached: dnstunnel.ReachedUnchecked,
		PublicReported: protocols.ValidDNSTunnelKey(pub.ServerPublicKey),
	}
	var resolver dnstunnel.Resolver
	saveCtx := ctx
	if req.Msg.Check {
		resolver = s.lookupResolver()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, dnsCheckTimeout)
		defer cancel()
	}
	nodeIP := dnstunnel.NodeIPv4(ctx, resolver, f.Node.Address) // without a check, only an address written as one

	records := dnstunnel.Expected(zone, nsName, nodeIP)
	if req.Msg.Check {
		others, err := s.otherDNSTunnelServers(ctx, f.Inbound.ID)
		if err != nil {
			return nil, err
		}
		in := dnstunnel.CheckInput{Zone: zone, NSName: nsName, NodeIPv4: nodeIP, Others: others}
		if len(f.Inbound.PluginStateEnc) > 0 {
			if in.CheckKey, err = s.vault.Open(f.Inbound.PluginStateEnc, f.Inbound.ID); err != nil {
				return nil, s.internal("open the delegation check key", err)
			}
		}
		res := dnstunnel.Check(ctx, resolver, in)
		records, resp.Verdict, resp.Reached, resp.CheckedUnix = res.Records, res.Verdict, res.Reached, s.now().Unix()
	}
	for _, r := range records {
		resp.Records = append(resp.Records, &adminv1.DnsTunnelRecord{Type: r.Type, Name: r.Name, Value: r.Value, State: r.State, Seen: r.Seen, TakenBy: r.TakenBy})
	}
	if req.Msg.Check {
		var nodeIPv4 string
		if nodeIP.IsValid() {
			nodeIPv4 = nodeIP.String()
		}
		s.saveDNSCheck(saveCtx, resp, nodeIPv4)
	} else {
		loadDNSCheck(f.Inbound.DNSCheckJSON, resp, records)
	}
	if auth.HidesNodeAddresses(ctx) {
		hideDNSTunnelAddress(ctx, resp)
	}
	return connect.NewResponse(resp), nil
}

// hideDNSTunnelAddress leaves the node's address out of the answer, for a token the owner has not allowed to see it: the A record's
// value is that address, and what a lookup returned instead may be it. The check itself ran with the whole address.
func hideDNSTunnelAddress(ctx context.Context, resp *adminv1.GetDnsTunnelRecordsResponse) {
	resp.AddressHidden = true
	for _, r := range resp.Records {
		if r.Type == "A" {
			r.Value = ""
		}
		for i, seen := range r.Seen {
			r.Seen[i] = auth.CutText(ctx, seen)
		}
	}
}

// savedDNSCheck is the last check of an inbound's records (inbound.dns_check_json): a read without check answers it while the
// zone, the name server and the A record's address are still the ones that were checked.
type savedDNSCheck struct {
	Zone        string                     `json:"zone"`
	NSName      string                     `json:"ns_name"`
	NodeIPv4    string                     `json:"node_ipv4"`
	Records     []*adminv1.DnsTunnelRecord `json:"records"`
	Verdict     string                     `json:"verdict"`
	Reached     string                     `json:"reached"`
	CheckedUnix int64                      `json:"checked_unix"`
}

func (s *Service) saveDNSCheck(ctx context.Context, resp *adminv1.GetDnsTunnelRecordsResponse, nodeIP string) {
	b, err := json.Marshal(savedDNSCheck{resp.Zone, resp.NsName, nodeIP, resp.Records, resp.Verdict, resp.Reached, resp.CheckedUnix})
	if err == nil {
		err = s.st.Access().SetInboundDNSCheck(ctx, resp.InboundId, string(b))
	}
	if err != nil {
		s.log.Warn("access: cannot save DNS check", "code", "dnstunnel_check_save_failed", "inbound", resp.InboundId, "err", err)
	}
}

func loadDNSCheck(raw string, resp *adminv1.GetDnsTunnelRecordsResponse, expected []dnstunnel.Record) {
	var saved savedDNSCheck
	if raw == "" || json.Unmarshal([]byte(raw), &saved) != nil || saved.Zone != resp.Zone || saved.NSName != resp.NsName {
		return
	}
	// the node's address, when it is written as one, must still be what the A record was checked against
	for _, r := range expected {
		if r.Type == "A" && r.Value != "" && r.Value != saved.NodeIPv4 {
			return
		}
	}
	resp.Records, resp.Verdict, resp.Reached, resp.CheckedUnix = saved.Records, saved.Verdict, saved.Reached, saved.CheckedUnix
}

// otherDNSTunnelServers lists the zones and name servers of the DNS tunnel inbounds of the panel but the one being checked.
func (s *Service) otherDNSTunnelServers(ctx context.Context, skip string) ([]dnstunnel.Other, error) {
	a := s.st.Access()
	profiles, err := a.Profiles(ctx)
	if err != nil {
		return nil, s.internal("list profiles", err)
	}
	var out []dnstunnel.Other
	nodes := map[string]string{}
	for _, p := range profiles {
		if p.Protocol != protocols.DNSTunnelID {
			continue
		}
		merged, err := s.mergedSettings(p)
		if err != nil {
			return nil, s.internal("open profile secrets", err)
		}
		var settings dnstunnel.Settings
		if json.Unmarshal(merged, &settings) != nil {
			continue
		}
		inbounds, err := a.InboundsOfProfile(ctx, p.ID)
		if err != nil {
			return nil, s.internal("list inbounds", err)
		}
		for _, in := range inbounds {
			pub, err := dnstunnel.ParsePublic(json.RawMessage(in.PluginPublicJSON))
			if in.ID == skip || err != nil {
				continue
			}
			name, ok := nodes[in.NodeID]
			if !ok {
				if n, err := a.Node(ctx, in.NodeID); err == nil {
					name = n.Name
				}
				nodes[in.NodeID] = name
			}
			out = append(out, dnstunnel.Other{Zone: dnstunnel.Zone(settings.BaseDomain, pub.Label), NSName: dnstunnel.NSName(settings.BaseDomain, pub.Label), Node: name})
		}
	}
	return out, nil
}
