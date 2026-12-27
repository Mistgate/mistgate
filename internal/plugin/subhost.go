package plugin

import (
	"slices"
	"strings"
)

// A subscription host (design/adr/0018-panel-behind-nat.md): a node whose TCP 443 hands the raw TLS of the subscription
// names to the panel, which calls it over the bridge. The panel and the agent decide its routes, and whether the node can be
// one, with the same function (SubHostRoutes).

// The ids of the host's routes on the front of TCP 443. Inbound ids never hold "~".
const (
	SubHostRouteID     = "~sub-host"      // the subscription names: to the panel, over the bridge
	SubHostSiteRouteID = "~sub-host-site" // the agent's own site, independent of inbounds
	SubMirrorRouteID   = "~sub-mirror"    // a subscription mirror's own site (SubMirrorRoutesOn)
	RouterGateRouteID  = "~router-gate"   // the router gate's site, which routers dial (RouterGateRoutesOn)
	RoutersRouteID     = "~routers"       // the routers' names: to the routers, through the gate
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
	ownSite, inboundOwnsName := false, false
	if why := tcpOnPort(port, specs, func(r TCPRoute) string {
		if slices.ContainsFunc(r.Names, func(n string) bool { return slices.Contains(names, n) }) {
			return SubHostNameTaken
		}
		if slices.Contains(r.Names, site) {
			if !r.Site {
				return SubHostNameTaken
			}
			inboundOwnsName = true
		}
		ownSite = ownSite || r.Site
		return ""
	}); why != "" {
		return nil, why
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

// tcpOnPort shows take what each TCP inbound of port offers a shared port, or says why a service that is no inbound cannot
// join them there. take says why, too, when the inbound's names do not let it.
func tcpOnPort(port uint16, specs []InboundSpec, take func(TCPRoute) string) string {
	held := false
	for _, s := range specs {
		if s.Listen.Network != "tcp" || s.Listen.Port != port {
			continue
		}
		held = true
		if _, _, foreign := RealityTarget(s); foreign {
			return SubHostRealityForeign
		}
		r, ok := tcpRoute(s)
		if !ok {
			return SubHostPortUnshareable
		}
		if why := take(r); why != "" {
			return why
		}
	}
	if !held { // a Hysteria2 site gives its TCP port up to any TCP inbound
		for _, s := range specs {
			if Hy2SitePort(s) == port {
				return SubHostHysteria2Site
			}
		}
	}
	return ""
}

// ValidSubMirrorName says whether n can be a subscription mirror's name: a lower-case DNS name with a dot, no trailing dot,
// no address (the last label starts with a letter). The panel checks the owner's choice with it and the node checks again.
func ValidSubMirrorName(n string) bool {
	labels := strings.Split(n, ".")
	if len(n) > 253 || len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return false
		}
	}
	return labels[len(labels)-1][0] >= 'a'
}

// SubMirrorRoutesOn returns the route of a subscription mirror named name on port (443; another in tests), or why the node
// cannot serve it (the codes of the host's role). specs are the inbounds to run, host the subscription host's routes already
// planned. The mirror takes the port's default only when nothing there serves the node's own site, so that a stranger
// keeps getting what they got before.
func SubMirrorRoutesOn(port uint16, name string, specs []InboundSpec, host []TCPExtraRoute) ([]TCPExtraRoute, string) {
	if name = routeName(name); name == "" {
		return nil, SubHostNamesInvalid
	}
	var others []TCPRoute
	for _, h := range host {
		if h.Port != port {
			continue
		}
		if slices.Contains(h.Route.Names, name) {
			return nil, SubHostNameTaken
		}
		others = append(others, h.Route)
	}
	if why := tcpOnPort(port, specs, func(r TCPRoute) string {
		if slices.Contains(r.Names, name) {
			return SubHostNameTaken
		}
		others = append(others, r)
		return ""
	}); why != "" {
		return nil, why
	}
	return []TCPExtraRoute{{Port: port, Route: TCPRoute{ID: SubMirrorRouteID, Protocol: "sub-mirror", Names: []string{name},
		Site: shareOf(others).Default == ""}}}, ""
}

// NameUnder says whether name is domain or a name under it, label by label: "a.example.com" is under "example.com",
// "xexample.com" is not. Case and a final dot do not count; an empty name is under nothing.
func NameUnder(name, domain string) bool {
	name, domain = routeName(name), routeName(domain)
	return name != "" && domain != "" && (name == domain || strings.HasSuffix(name, "."+domain))
}

// NamesOverlap says whether one of two names is the other or under it.
func NamesOverlap(a, b string) bool { return NameUnder(a, b) || NameUnder(b, a) }

// MaxGateRouters bounds the names of a router gate.
const MaxGateRouters = 64

// RouterGateRoutesOn returns the routes of a router gate (agent.proto "ROUTER GATE") named gate for routers on port (443;
// another in tests), or why the node cannot be one (the codes of the subscription host's role). specs are the inbounds to run,
// others the routes of the node's other roles. The gate never answers strangers: its certificate is self-signed, so something
// else on the port must serve the node's own site (SubHostSiteNameRequired). dropped are the routers left out: a name that is
// not one, is there twice or belongs to another service. Each is dropped alone, for a route that asks for one name another
// holds loses all of them (shareOf), and an inbound that asks for a role's name does not run.
func RouterGateRoutesOn(port uint16, gate string, routers []string, specs []InboundSpec, others []TCPExtraRoute) (routes []TCPExtraRoute, dropped []string, why string) {
	if !ValidSubMirrorName(gate) {
		return nil, nil, SubHostNamesInvalid
	}
	var there []TCPRoute
	taken := map[string]bool{}
	add := func(r TCPRoute) string {
		there = append(there, r)
		for _, n := range r.Names {
			taken[n] = true
		}
		return ""
	}
	for _, o := range others {
		if o.Port == port {
			add(o.Route)
		}
	}
	if why := tcpOnPort(port, specs, add); why != "" {
		return nil, nil, why
	}
	if taken[gate] {
		return nil, nil, SubHostNameTaken
	}
	if shareOf(there).Default == "" {
		return nil, nil, SubHostSiteNameRequired
	}
	taken[gate] = true
	var names []string
	for _, n := range routers {
		if !ValidSubMirrorName(n) || taken[n] || len(names) == MaxGateRouters {
			dropped = append(dropped, n)
			continue
		}
		taken[n] = true
		names = append(names, n)
	}
	return []TCPExtraRoute{
		{Port: port, Route: TCPRoute{ID: RouterGateRouteID, Protocol: "router-gate", Names: []string{gate}}},
		{Port: port, Route: TCPRoute{ID: RoutersRouteID, Protocol: "routers", Names: names}}, // also with no names: it stays while they change
	}, dropped, ""
}
