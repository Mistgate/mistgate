package plugin

import (
	"slices"
	"testing"
)

func TestRouterGateRoutes(t *testing.T) {
	site := []TCPExtraRoute{{Port: 443, Route: TCPRoute{ID: SubMirrorRouteID, Names: []string{"mirror.example.test"}, Site: true}}}
	names := []string{"a.example.test", "mirror.example.test", "a.example.test", "gate.example.test", "Bad.example.test", "192.0.2.1", "b.example.test"}
	routes, dropped, why := RouterGateRoutesOn(443, "gate.example.test", names, nil, site)
	if why != "" || len(routes) != 2 {
		t.Fatalf("%v %q", routes, why)
	}
	if got := routes[1].Route.Names; !slices.Equal(got, []string{"a.example.test", "b.example.test"}) {
		t.Errorf("routers %v", got)
	}
	if len(dropped) != 5 {
		t.Errorf("dropped %v", dropped)
	}
	p := TCPSharePlan(nil, append(site, routes...)...)[443]
	if p.Default != SubMirrorRouteID || len(p.Routes) != 3 || len(p.Shadowed) != 0 {
		t.Errorf("plan %+v", p)
	}
	if _, _, why := RouterGateRoutesOn(443, "mirror.example.test", nil, nil, site); why != SubHostNameTaken {
		t.Errorf("a taken gate name: %q", why)
	}
	if _, _, why := RouterGateRoutesOn(443, "gate.example.test", nil, nil, nil); why != SubHostSiteNameRequired {
		t.Errorf("no site on the port: %q", why)
	}
	var many []string
	for i := range MaxGateRouters + 1 {
		many = append(many, "r"+string(rune('a'+i%26))+string(rune('a'+i/26))+".example.test")
	}
	if r, d, _ := RouterGateRoutesOn(443, "gate.example.test", many, nil, site); len(r[1].Route.Names) != MaxGateRouters || len(d) != 1 {
		t.Errorf("%d names, %d dropped", len(r[1].Route.Names), len(d))
	}
}
