package subs_test

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

func TestProfileOrderAcrossSubscriptions(t *testing.T) {
	const (
		de, fi             = "nod_1", "nod_2"
		deHost, fiHost, v6 = "de1.example.com", "fi.example.com", "2001:db8::5"
		hy, a, b, x, relay = 443, 24443, 24444, 24445, 8443
		newPort            = 24446
		ttl                = time.Minute
	)
	clock := time.Now()
	e := newSyncEnv(t, func(c *subs.Config) {
		c.MinInterval = ttl
		c.Now = func() time.Time { return clock }
	})
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.st.W.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, v6, de)
	exec(`INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at)
		VALUES (?, 'helsinki', ?, 'FI', 'active', 'relay-forward/1', 2)`, fi, fiHost)
	addProfile := func(protocol, name, settings string, nodes ...string) string {
		t.Helper()
		id := must(e.svc.CreateProfile(e.ctx, connect.NewRequest(&adminv1.CreateProfileRequest{
			Protocol: protocol, Name: name, SettingsJson: settings,
		}))).Msg.Profile.Id
		for _, node := range nodes {
			must(e.svc.CreateInbound(e.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: id, NodeId: node})))
		}
		return id
	}
	tcp := func(port int) string {
		return fmt.Sprintf(`{"port":%d,"transport":"tcp","reality":{"target":"www.example.org:443"}}`, port)
	}
	// Create B after A so that a display sort cannot also decide which direct connection gets the collision suffix.
	tcpA := addProfile("vless", "TCP-A", tcp(a), de, fi)
	tcpB := addProfile("vless", "TCP-B", tcp(b), de, fi)
	xhttp := addProfile("vless", "XHTTP", `{"port":24445,"transport":"xhttp"}`, de)
	denied := addProfile("vless", "Denied", tcp(24447), de)
	must(e.svc.CreateInbound(e.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: e.profile, NodeId: fi})))
	var inbound string
	if err := e.st.R.QueryRow(`SELECT id FROM inbound WHERE profile_id = ? AND node_id = ?`, e.profile, de).Scan(&inbound); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, state, check_json, created_at, updated_at)
		VALUES ('rly_1', ?, ?, 'udp', ?, 1, 'active', ?, 1, 1)`, inbound, fi, relay, successfulRelayCheck(t, e.st, inbound, "udp", relay))
	allowed := []string{e.profile, tcpA, tcpB, xhttp}
	group := must(e.svc.CreateGroup(e.ctx, connect.NewRequest(&adminv1.CreateGroupRequest{
		Name: "profile order audience", ProfileIds: allowed,
	}))).Msg.Group.Id
	user, token := e.user("alice", func(m *adminv1.CreateUserRequest) { m.GroupId = group })
	device := e.enrolDevice(token, hwidA)
	settings := subsettings.Defaults()
	settings.ServerNameTemplate = "{profile}"
	if _, err := e.cache.Update(e.ctx, settings); err != nil {
		t.Fatal(err)
	}
	preview := e.previewService(t, plainPreset)

	type endpoint struct {
		host string
		port int
	}
	paths := func(host string, ports ...int) []endpoint {
		var out []endpoint
		for _, port := range ports {
			out = append(out, endpoint{host, port})
			if host == deHost {
				out = append(out, endpoint{v6, port})
				if port == hy {
					out = append(out, endpoint{fiHost, relay})
				}
			}
		}
		return out
	}
	ordered := func(dePorts, fiPorts []int, fiFirst bool) []endpoint {
		german, finnish := paths(deHost, dePorts...), paths(fiHost, fiPorts...)
		if fiFirst {
			return append(finnish, german...)
		}
		return append(german, finnish...)
	}
	assertPaths := func(format string, got, want []endpoint) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s paths = %v, want %v", format, got, want)
		}
	}
	onFI := func(target endpoint) bool { return target.host == fiHost && target.port != relay }
	// Compare remarks (and sync path IDs) by endpoint, not position, so suffix changes cannot pass as a reorder.
	known := map[string]map[endpoint]string{}
	assertNames := func(format string, endpoints []endpoint, names []string) {
		t.Helper()
		values := known[format]
		if values == nil {
			values = map[endpoint]string{}
			known[format] = values
		}
		seen := map[string]bool{}
		for i, target := range endpoints {
			name := names[i]
			if name == "" || seen[name] {
				t.Fatalf("%s names must be distinct and nonempty: %v", format, names)
			}
			if previous, ok := values[target]; ok && name != previous {
				t.Fatalf("%s name for %v changed from %q to %q", format, target, previous, name)
			}
			values[target], seen[name] = name, true
		}
	}
	body := func(ua, query string) []byte {
		t.Helper()
		// The app link and page share a format; keep their cached views separate by device.
		rec := fetch(e.h, "/"+token+query, ua, "X-HWID", hwidB)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: status %d: %s", ua, query, rec.Code, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	mihomoPaths := func(proxies []map[string]any) ([]endpoint, []string) {
		var got []endpoint
		var names []string
		for _, p := range proxies {
			got = append(got, endpoint{p["server"].(string), p["port"].(int)})
			names = append(names, p["name"].(string))
		}
		return got, names
	}
	xrayEndpoint := func(p map[string]any) endpoint {
		s := p["settings"].(map[string]any)
		if p["protocol"] == "vless" {
			s = s["vnext"].([]any)[0].(map[string]any)
		}
		return endpoint{s["address"].(string), int(s["port"].(float64))}
	}
	checkHTTP := func(want []endpoint, firstNode string) {
		t.Helper()
		mihomo := parseYAML(t, body(mihomoUA, ""))
		proxies, proxyNames := mihomoPaths(mihomo.Proxies)
		assertPaths("Mihomo", proxies, want)
		assertNames("Mihomo", proxies, proxyNames)
		if len(mihomo.Groups) != 2 || mihomo.Groups[1].Type != "url-test" ||
			!slices.Equal(mihomo.Groups[1].Proxies, proxyNames) {
			t.Fatalf("Mihomo Auto membership = %+v, want %v", mihomo.Groups, proxyNames)
		}

		var links []endpoint
		var linkNames []string
		for _, line := range decodeList(t, string(body(happUA, ""))) {
			u, err := url.Parse(line)
			if err != nil {
				t.Fatalf("invalid Happ URI %q: %v", line, err)
			}
			port, err := strconv.Atoi(u.Port())
			if err != nil {
				t.Fatalf("invalid Happ port in %q: %v", line, err)
			}
			links = append(links, endpoint{u.Hostname(), port})
			linkNames = append(linkNames, u.Fragment)
		}
		assertPaths("Happ", links, want)
		assertNames("Happ", links, linkNames)

		var sb []endpoint
		var sbNames, sbAuto []string
		for _, p := range parseSingbox(t, body(sfaUA, "")).Outbounds {
			switch p["type"] {
			case "hysteria2", "vless":
				sb = append(sb, endpoint{p["server"].(string), int(p["server_port"].(float64))})
				sbNames = append(sbNames, p["tag"].(string))
			case "urltest":
				for _, tag := range p["outbounds"].([]any) {
					sbAuto = append(sbAuto, tag.(string))
				}
			}
		}
		withoutXHTTP := slices.DeleteFunc(slices.Clone(want), func(p endpoint) bool { return p.port == x })
		assertPaths("sing-box", sb, withoutXHTTP)
		assertNames("sing-box", sb, sbNames)
		if !slices.Equal(sbAuto, sbNames) {
			t.Fatalf("sing-box Auto membership = %v, want %v", sbAuto, sbNames)
		}

		xray := parseXray(t, body(happUA, "?format=xray-json"))
		if len(xray) != len(want)+1 || xray[0].Remarks != "Auto" || len(xray[0].Routing.Balancers) != 1 {
			t.Fatalf("Xray: expected Auto and %d individual profiles", len(want))
		}
		var xr, xrAuto []endpoint
		var xrNames []string
		balancer := xray[0].Routing.Balancers[0]
		if balancer.Strategy.Type != "leastPing" || !slices.Equal(balancer.Selector, []string{"proxy-"}) {
			t.Fatalf("Xray Auto balancer = %+v", balancer)
		}
		var fallback endpoint
		for _, p := range xray[0].Outbounds {
			tag := p["tag"].(string)
			if strings.HasPrefix(tag, balancer.Selector[0]) {
				target := xrayEndpoint(p)
				xrAuto = append(xrAuto, target)
				if tag == balancer.FallbackTag {
					fallback = target
				}
			}
		}
		for _, p := range xray[1:] {
			xr = append(xr, xrayEndpoint(p.Outbounds[0]))
			xrNames = append(xrNames, p.Remarks)
		}
		assertPaths("Xray", xr, want)
		assertPaths("Xray Auto", xrAuto, want)
		assertNames("Xray", xr, xrNames)
		if fallback != want[0] {
			t.Fatalf("Xray Auto fallback = %v, want %v", fallback, want[0])
		}

		page, _ := pageData(t, string(body(chrome, "")))
		servers := page["servers"].([]any)
		if len(servers) != 2 || servers[0].(map[string]any)["id"] != firstNode ||
			servers[0].(map[string]any)["id"] == servers[1].(map[string]any)["id"] {
			t.Fatalf("page servers = %+v, want DE and FI starting with %s", servers, firstNode)
		}
		at := 0
		for _, raw := range servers {
			server := raw.(map[string]any)
			host := server["host"].(string)
			for _, raw := range server["connections"].([]any) {
				p := raw.(map[string]any)
				if at >= len(want) {
					t.Fatalf("unexpected page connection on %s: %+v", host, p)
				}
				target := want[at]
				if p["way"] != "link" || p["app_name"] != linkNames[at] ||
					(p["ipv6"] == true) != (target.host == v6) || (p["relay"] == true) != (target.port == relay) ||
					(host == fiHost) != onFI(target) {
					t.Fatalf("page connection %d on %s = %+v, want %q at %v", at, host, p, linkNames[at], target)
				}
				at++
			}
		}
		if at != len(want) {
			t.Fatalf("page has %d connections, want %d", at, len(want))
		}
	}
	checkSync := func(want []endpoint, firstCountry string) {
		t.Helper()
		answer := e.mustSync(device.Key)
		if len(answer.Servers) != 2 || answer.Servers[0].Country != firstCountry || answer.Servers[0].Country == answer.Servers[1].Country {
			t.Fatalf("sync servers = %+v, want DE and FI starting with %s", answer.Servers, firstCountry)
		}
		var got []endpoint
		var ids []string
		for _, server := range answer.Servers {
			for _, path := range server.Paths {
				target := endpoint{path.Settings["server"].(string), int(path.Settings["port"].(float64))}
				country := "DE"
				if onFI(target) {
					country = "FI"
				}
				if server.Country != country || path.IPv6 != (target.host == v6) || (path.Via == "relay") != (target.port == relay) {
					t.Fatalf("sync path %v is misclassified on %s: %+v", target, server.Country, path)
				}
				got = append(got, target)
				ids = append(ids, path.ID)
			}
		}
		assertPaths("client sync", got, want)
		assertNames("client sync path ID", got, ids)
	}
	authored := []endpoint{{"z.example.com", 1080}, {"a.example.com", 1080}}
	const draft = `proxies:
  - {name: authored-z, type: socks5, server: z.example.com, port: 1080}
  - {name: authored-a, type: socks5, server: a.example.com, port: 1080}
proxy-groups:
  - name: Work
    type: select
    include-all-proxies: true
    proxies: [authored-z, DIRECT, authored-a]
rules:
  - MATCH,Work
`
	checkPreview := func(want []endpoint) {
		t.Helper()
		response, err := e.preview(t, preview, user, draft, group)
		if err != nil {
			t.Fatal(err)
		}
		answer := answerOf(t, response.Yaml)
		got, names := mihomoPaths(answer.Proxies)
		assertPaths("Mihomo preview", got, append(slices.Clone(want), authored...))
		assertNames("Mihomo preview", got, names)
		if len(answer.Groups) != 2 || !slices.Equal(answer.Groups[0].Proxies, []string{"authored-z", "DIRECT", "authored-a"}) ||
			!slices.Equal(answer.Groups[1].Proxies, names[:len(want)]) {
			t.Fatalf("template groups changed: %+v", answer.Groups)
		}
	}
	setProfiles := func(previous, order []string) {
		t.Helper()
		if err := e.st.SetProfileOrder(e.ctx, previous, order); err != nil {
			t.Fatal(err)
		}
	}
	setNodes := func(previous, order []string) {
		t.Helper()
		if err := e.st.SetNodeOrder(e.ctx, previous, order); err != nil {
			t.Fatal(err)
		}
	}

	automatic := ordered([]int{hy, a, b, x}, []int{hy, a, b}, false)
	checkHTTP(automatic, de)
	checkPreview(automatic)
	checkSync(automatic, "DE")
	order := []string{denied, e.awg, tcpB, xhttp, tcpA, e.profile}
	setProfiles(nil, order)
	manual := ordered([]int{b, x, a, hy}, []int{b, a, hy}, false)
	checkPreview(manual)
	checkSync(manual, "DE")
	clock = clock.Add(ttl - time.Nanosecond)
	checkHTTP(automatic, de)
	clock = clock.Add(time.Nanosecond)
	checkHTTP(manual, de)

	nodes := []string{fi, de}
	setNodes(nil, nodes)
	both := ordered([]int{b, x, a, hy}, []int{b, a, hy}, true)
	clock = clock.Add(ttl)
	checkHTTP(both, fi)
	checkPreview(both)
	checkSync(both, "FI")

	setProfiles(order, nil)
	setNodes(nodes, nil)
	clock = clock.Add(ttl)
	checkHTTP(automatic, de)
	checkPreview(automatic)
	checkSync(automatic, "DE")

	setProfiles(nil, order)
	newProfile := addProfile("hysteria2", "00-new", `{"port":24446}`, de, fi)
	must(e.svc.UpdateGroup(e.ctx, connect.NewRequest(&adminv1.UpdateGroupRequest{
		GroupId: group, ProfileIds: &adminv1.ProfileIds{Values: append(allowed, newProfile)},
	})))
	must(e.svc.RemoveProfileFromNodes(e.ctx, connect.NewRequest(&adminv1.RemoveProfileFromNodesRequest{
		ProfileId: xhttp, NodeIds: []string{de}, DeleteProfile: true, ConfirmName: "XHTTP",
	})))
	updated := ordered([]int{b, a, hy, newPort}, []int{b, a, hy, newPort}, false)
	clock = clock.Add(ttl)
	checkHTTP(updated, de)
	checkPreview(updated)
	checkSync(updated, "DE")
}
