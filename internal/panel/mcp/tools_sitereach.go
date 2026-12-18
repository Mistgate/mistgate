//go:build !js

package mcp

import (
	"errors"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
)

// node_site_access: what the panel stored of the site access check of a node, in the short form: for each group "N of M" and the
// sites that did not open with the layer that stopped them. It reads the stored result and starts nothing (the owner runs a check from
// the admin UI), and no answer carries the node's address: the panel does not keep it, and the sites are the panel's own list.

const siteAccessNote = "Each site was asked from the node's own address, on IPv4 and on IPv6 apart. answered counts the sites that gave a verdict about the address " +
	"(available, geo_blocked or blocked_network); a site that asked for a person (challenge) or gave no clear answer (unknown) is not counted in answered. " +
	"A redirect or a Cloudflare 403 is not a block: only a phrase of the site's own refusal page, a 451 or a known block page makes geo_blocked, and a page that nothing recognises stays unknown. " +
	"layer is where it stopped: dns_fail, dns_stub, tcp_refused, tcp_timeout, tls_reset, tls_cert (all blocked_network), body_marker, redirect_region or http_status. " +
	"Phrases of pages are the weakest part of the check: a geo_blocked site can be a false reading and an unknown one can be a miss."

type siteAccessArg struct {
	Node   string `json:"node" jsonschema:"the node: id or exact name"`
	Family int    `json:"family,omitempty" jsonschema:"4 or 6; empty = both"`
}

// siteClosedV is a site that did not open.
type siteClosedV struct {
	Site    string `json:"site"`
	Verdict string `json:"verdict"`
	Layer   string `json:"layer,omitempty"`
	HTTP    uint32 `json:"http,omitempty"`
}

type siteGroupV struct {
	ID             string `json:"id"` // geo_restricted | blocked_in_ru
	Available      uint32 `json:"available"`
	Answered       uint32 `json:"answered"`
	Total          uint32 `json:"total"`
	GeoBlocked     uint32 `json:"geo_blocked"`
	BlockedNetwork uint32 `json:"blocked_network"`
	// Closed are the sites that did not open, with the verdict and the layer; the sites that did are the number available.
	Closed []siteClosedV `json:"closed,omitempty"`
	// SwitchedOff are the sites the owner switched off: not asked and not counted, so neither closed nor open.
	SwitchedOff []string `json:"switched_off,omitempty"`
}

type siteFamilyV struct {
	Family    uint32       `json:"family"`
	State     string       `json:"state"`
	Error     string       `json:"error,omitempty"`
	AtUnix    int64        `json:"at_unix,omitempty"`
	Trigger   string       `json:"trigger,omitempty"`
	ControlOK bool         `json:"control_ok"`
	Groups    []siteGroupV `json:"groups,omitempty"`
}

// SiteAccessV is the node_site_access result.
type SiteAccessV struct {
	Node    string        `json:"node"`
	Results []siteFamilyV `json:"results"`
	Note    string        `json:"note"`
}

func siteReachTools() []toolDef {
	return []toolDef{
		readTool("node_site_access", ProfileReadonly, procs(adminv1connect.NodeServiceListNodesProcedure, nodecheckv1connect.NodeCheckServiceGetSiteAccessProcedure),
			"Which sites open from a node's own address, from the last site access check the panel stored, for IPv4 and IPv6 apart. Two groups: geo_restricted (streaming, music, AI services, "+
				"shops of apps, developer services: sites that refuse some countries) and blocked_in_ru (messengers, video, social networks, tools to get round blocks: sites blocked in Russia that "+
				"people of a VPN need). For each group: how many sites opened (available of answered, total), how many are geo_blocked (the site's own refusal page or a 451) and how many are "+
				"blocked_network (DNS, connection or TLS cut), and the sites that did not open with the verdict and the layer that stopped them; the sites that opened are only counted. "+
				"State is done, partial (some site gave no clear answer), stale (older than 36 hours), error (control_failed: the control sites did not open, so the node itself has no network and "+
				"the sites are not judged; the earlier data stay), no_ipv6, never_run, unsupported, node_offline or sources_off (the owner switched off what the check needs, so it does not run). A site the owner switched off is not asked and is in switched_off, not in closed and not in the counts.  control_ok is whether the control sites opened. "+
				"It reads what is stored and starts nothing. The address of the node is never part of the answer.",
			func(c *call, in siteAccessArg) (any, error) { return c.siteAccess(in) }),
	}
}

func (c *call) siteAccess(in siteAccessArg) (any, error) {
	if in.Family != 0 && in.Family != 4 && in.Family != 6 {
		return nil, errors.New("family: 4, 6 or empty")
	}
	id, _, err := c.nodeRef(in.Node)
	if err != nil {
		return nil, err
	}
	r, err := c.cl.NodeCheck.GetSiteAccess(c.ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{NodeId: id}))
	if err != nil {
		return nil, apiError(err)
	}
	v := &SiteAccessV{Node: nm(r.Msg.GetNodeName()), Results: []siteFamilyV{}, Note: siteAccessNote}
	for _, res := range r.Msg.GetResults() {
		h := res.GetHead()
		if in.Family != 0 && h.GetFamily() != uint32(in.Family) {
			continue
		}
		f := siteFamilyV{Family: h.GetFamily(), State: clean(h.GetState(), 20), Error: clean(h.GetError(), 20), AtUnix: h.GetFinishedUnix(),
			Trigger: clean(h.GetTrigger(), 12), ControlOK: res.GetControlOk()}
		if h.GetFinishedUnix() > 0 {
			for _, g := range res.GetGroups() {
				gv := siteGroupV{ID: clean(g.GetId(), 20), Available: g.GetAvailable(), Answered: g.GetAnswered(), Total: g.GetTotal(),
					GeoBlocked: g.GetGeoBlocked(), BlockedNetwork: g.GetBlockedNetwork()}
				for _, s := range g.GetSites() {
					if s.GetVerdict() == "disabled" {
						gv.SwitchedOff = append(gv.SwitchedOff, clean(s.GetId(), 32))
					} else if s.GetVerdict() != "available" {
						gv.Closed = append(gv.Closed, siteClosedV{Site: clean(s.GetId(), 32), Verdict: clean(s.GetVerdict(), 16), Layer: clean(s.GetLayer(), 16), HTTP: s.GetHttp()})
					}
				}
				f.Groups = append(f.Groups, gv)
			}
		}
		v.Results = append(v.Results, f)
	}
	return v, nil
}
