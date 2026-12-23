package plugin

import (
	"strings"
	"testing"
)

// The mirror's route beside what is on TCP 443: who gets a stranger, and every reason it does not fit.
func TestSubMirrorRoutes(t *testing.T) {
	vlessTLS, realitySelf, realityOther, trust, mtDecoy, mtOther, hy2, socks := subHostSpecs()
	const name = "mirror.example.net"
	host := func(role SubHostRole, specs ...InboundSpec) []TCPExtraRoute {
		t.Helper()
		routes, unfit := SubHostRoutes(role, specs)
		if unfit != "" {
			t.Fatal(unfit)
		}
		return routes
	}
	role := SubHostRole{Names: []string{"sub.example.com"}, SiteName: "de1-site.example.com"}
	inboundSite := SubHostRole{Names: []string{"sub.example.com"}}
	for _, tc := range []struct {
		what  string
		name  string
		specs []InboundSpec
		host  []TCPExtraRoute
		unfit string
		def   string // who answers a stranger on the planned port
	}{
		{"alone on 443", name, nil, nil, "", SubMirrorRouteID},
		{"beside VLESS TLS", name, []InboundSpec{vlessTLS}, nil, "", "inb_b"},
		{"beside REALITY self", name, []InboundSpec{realitySelf}, nil, "", "inb_c"},
		{"beside TrustTunnel", name, []InboundSpec{trust}, nil, "", "inb_e"},
		{"beside the MTProto decoy", name, []InboundSpec{mtDecoy}, nil, "", "inb_f"},
		{"beside MTProto with another site", name, []InboundSpec{mtOther}, nil, "", SubMirrorRouteID},
		{"a Hysteria2 site that gave 443 up", name, []InboundSpec{hy2, trust}, nil, "", "inb_e"},
		{"beside the host and its site", name, nil, host(role), "", SubHostSiteRouteID},
		{"beside the host's site and an inbound", name, []InboundSpec{trust}, host(role, trust), "", SubHostSiteRouteID},
		{"beside the host that uses the inbound's site", name, []InboundSpec{trust}, host(inboundSite, trust), "", "inb_e"},

		{"REALITY with someone else's site", name, []InboundSpec{trust, realityOther}, nil, SubHostRealityForeign, ""},
		{"a Hysteria2 site holds TCP 443", name, []InboundSpec{hy2}, nil, SubHostHysteria2Site, ""},
		{"an inbound that cannot share", name, []InboundSpec{socks}, nil, SubHostPortUnshareable, ""},
		{"an inbound asks for the name", "de1.example.com", []InboundSpec{vlessTLS}, nil, SubHostNameTaken, ""},
		{"the host's name", "sub.example.com", nil, host(role), SubHostNameTaken, ""},
		{"the host's site name", "de1-site.example.com", nil, host(role), SubHostNameTaken, ""},
		{"no name a hello can carry", "203.0.113.7", nil, nil, SubHostNamesInvalid, ""},
	} {
		routes, unfit := SubMirrorRoutesOn(443, tc.name, tc.specs, tc.host)
		if unfit != tc.unfit || (unfit != "") != (len(routes) == 0) {
			t.Errorf("%s: routes %+v, unfit %q, want %q", tc.what, routes, unfit, tc.unfit)
		}
		if unfit != "" {
			continue
		}
		r := routes[0]
		if len(routes) != 1 || r.Port != 443 || r.Route.ID != SubMirrorRouteID || len(r.Route.Names) != 1 || r.Route.Names[0] != tc.name ||
			r.Route.Site != (tc.def == SubMirrorRouteID) {
			t.Errorf("%s: routes %+v", tc.what, routes)
		}
		p := TCPSharePlan(tc.specs, append(append([]TCPExtraRoute(nil), tc.host...), routes...)...)[443]
		if !p.Front() || p.Default != tc.def || len(p.Shadowed) != 0 {
			t.Errorf("%s: plan %+v, want the default %s", tc.what, p, tc.def)
		}
	}
	if !strings.HasPrefix(SubMirrorRouteID, "~") {
		t.Errorf("route id %q could be an inbound's", SubMirrorRouteID)
	}
}

// Only the agent's own route makes a front of one service: an engine listens for itself.
func TestFrontOfOneRoute(t *testing.T) {
	for id, want := range map[string]bool{SubMirrorRouteID: true, "inb_a": false} {
		if got := (TCPPortShare{Routes: []TCPRoute{{ID: id, Site: true}}, Default: id}).Front(); got != want {
			t.Errorf("%s alone: front %v", id, got)
		}
	}
}

func TestValidSubMirrorName(t *testing.T) {
	for _, n := range []string{"mirror.example.net", "a-1.b.io", "xn--e1afmkfd.xn--p1ai"} {
		if !ValidSubMirrorName(n) {
			t.Errorf("%s refused", n)
		}
	}
	for _, n := range []string{"", "localhost", "Mirror.example.net", "mirror.example.net.", "*.example.net", "203.0.113.7", "a_b.example.net",
		"-a.example.net", "a.example.net:443", "https://a.example.net", "пример.рф", strings.Repeat("a.", 130) + "com"} {
		if ValidSubMirrorName(n) {
			t.Errorf("%s accepted", n)
		}
	}
}
