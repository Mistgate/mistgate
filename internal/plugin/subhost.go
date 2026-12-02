package plugin

import (
	"slices"
)

// A subscription host (design/adr/0018-panel-behind-nat.md): a node whose TCP 443 hands the raw TLS of the subscription
// names to the panel, which calls it over the bridge. The panel and the agent decide its routes, and whether the node can be
// one, with the same function (SubHostRoutes).

// The ids of the host's routes on the front of TCP 443. Inbound ids never hold "~".
const (
	SubHostRouteID     = "~sub-host"      // the subscription names: to the panel, over the bridge
	SubHostSiteRouteID = "~sub-host-site" // the agent's own site, independent of inbounds
)

// SubHostPort is the port the host serves the subscription names on.
const SubHostPort = 443

// SubHostRole is a node's subscription host role (agent.v1.SubHostRole).
type SubHostRole struct {
	Names []string // the subscription names, lower case
	Path  string   // the bridge path the panel calls
	// SiteName pins the agent's own site on 443 (ACME). When empty, an inbound must provide the site.
	SiteName        string
	ControlCapacity uint32 // the slots reserved for authenticated agent sessions
}

// Why a node cannot be the subscription host (SubHostRoutes): stable codes the panel and the agent report.
const (
	SubHostNamesInvalid     = "names_invalid"          // no subscription name a ClientHello can carry
	SubHostRealityForeign   = "reality_foreign_target" // a REALITY inbound on 443 shows someone else's site
	SubHostHysteria2Site    = "hysteria2_site_443"     // a Hysteria2 site holds TCP 443 (no TCP inbound does)
	SubHostPortUnshareable  = "port_443_unshareable"   // an inbound on 443 cannot share the port by name
	SubHostNameTaken        = "name_taken"             // an inbound on 443 asks for a subscription name or the site name
	SubHostSiteNameRequired = "site_name_required"     // nothing on 443 serves the node's site and no site name is given
	SubHostSiteNameConflict = "site_name_conflict"     // the site name is a subscription name
)

// A relay or its standalone reverse bridge can take TCP 443 before the subscription front.
const (
	SubHostRelayConflict       = "relay_tcp_443"
	SubHostRelayBridgeConflict = "relay_bridge_tcp_443"
)

// SubHostRoutes returns the extra routes of TCP 443 for role (TCPSharePlan's extra), or why the node cannot be the host with
// these inbounds (the ones to run; the panel checks a change with the inbounds it would leave). An unfit role gets no route:
// the agent installs nothing and its inbounds run as before.
func SubHostRoutes(role SubHostRole, specs []InboundSpec) ([]TCPExtraRoute, string) {
	return SubHostRoutesOn(SubHostPort, role, specs)
}

// SubHostRoutesOn is SubHostRoutes for another port than 443 (tests on loopback).
func SubHostRoutesOn(port uint16, role SubHostRole, specs []InboundSpec) ([]TCPExtraRoute, string) {
	var names []string
	for _, n := range role.Names {
		if n = routeName(n); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, SubHostNamesInvalid
	}
	site := routeName(role.SiteName)
	tcpOn443, ownSite, inboundOwnsName := false, false, false
	for _, s := range specs {
		if s.Listen.Network != "tcp" || s.Listen.Port != port {
			continue
		}
		tcpOn443 = true
		if _, _, foreign := RealityTarget(s); foreign {
			return nil, SubHostRealityForeign
		}
		r, ok := tcpRoute(s)
		if !ok {
			return nil, SubHostPortUnshareable
		}
		if slices.ContainsFunc(r.Names, func(n string) bool { return slices.Contains(names, n) }) {
			return nil, SubHostNameTaken
		}
		if slices.Contains(r.Names, site) {
			if !r.Site {
				return nil, SubHostNameTaken
			}
			inboundOwnsName = true
		}
		ownSite = ownSite || r.Site
	}
	if !tcpOn443 {
		for _, s := range specs {
			if Hy2SitePort(s) == port {
				return nil, SubHostHysteria2Site
			}
		}
	}
	routes := []TCPExtraRoute{{Port: port, Route: TCPRoute{ID: SubHostRouteID, Protocol: "sub-host", Names: names}}}
	if site == "" {
		if ownSite {
			return routes, ""
		}
		return nil, SubHostSiteNameRequired
	}
	if slices.Contains(names, site) {
		return nil, SubHostSiteNameConflict
	}
	// A matching inbound keeps its exact SNI while healthy. Keep the agent's site as the default
	// even then: an inbound that fails to start must not take down the way back to the panel.
	siteRoute := TCPRoute{ID: SubHostSiteRouteID, Protocol: "sub-host-site", Site: true}
	if !inboundOwnsName {
		siteRoute.Names = []string{site}
	}
	return append(routes, TCPExtraRoute{Port: port, Route: siteRoute}), ""
}
