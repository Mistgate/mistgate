package subs_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/subs"
)

func TestMihomoNodeOrderWithWarmViewsAndTemplatePreview(t *testing.T) {
	const d = "nod_1"
	r := newTemplateRig(t, func(c *subs.Config) { c.MinInterval = time.Minute })
	preview := r.previewService(t, plainPreset)
	if _, err := r.st.W.Exec(`UPDATE node SET country_code = 'RU', ipv6_entry = '2001:db8::5' WHERE id = ?`, d); err != nil {
		t.Fatal(err)
	}
	addNode := func(id, name, country string) {
		t.Helper()
		if _, err := r.st.W.Exec(`INSERT INTO node (id, name, address, country_code, state, agent_caps, created_at)
			VALUES (?, ?, ?, ?, 'active', 'relay-forward/1', 2)`, id, name, name+".example.com", country); err != nil {
			t.Fatal(err)
		}
		must(r.svc.CreateInbound(r.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: r.profile, NodeId: id})))
	}
	addNode("nod_b", "node-b", "DE")
	addNode("nod_a", "node-a", "EE")
	addNode("nod_c", "node-c", "FI")
	var inbound string
	if err := r.st.R.QueryRow(`SELECT id FROM inbound WHERE profile_id = ? AND node_id = ?`, r.profile, d).Scan(&inbound); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.W.Exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, state, check_json, created_at, updated_at)
		VALUES ('rly_1', ?, 'nod_c', 'udp', 8443, 1, 'active', ?, 1, 1)`, inbound, successfulRelayCheck(t, r.st, inbound, "udp", 8443)); err != nil {
		t.Fatal(err)
	}
	nameByNode := func(s *adminv1.SubscriptionSettings) { s.ServerNameTemplate = "{node} · {profile}" }
	r.save(t, nameByNode)
	user, token := r.newUser("alice", func(c *adminv1.CreateUserRequest) {
		c.Nodes = &adminv1.NodeSelection{NodeIds: []string{d, "nod_c"}}
	})

	type endpoint struct{ name, kind, server string }
	endpoints := func(a tplAnswer) []endpoint {
		out := make([]endpoint, 0, len(a.Proxies))
		for _, p := range a.Proxies {
			out = append(out, endpoint{p["name"].(string), p["type"].(string), p["server"].(string)})
		}
		return out
	}
	assertEndpoints := func(a tplAnswer, want []endpoint) {
		t.Helper()
		if got := endpoints(a); !slices.Equal(got, want) {
			t.Fatalf("Mihomo proxies (name/type/server) = %v, want %v", got, want)
		}
	}
	geoAnswer := answerOf(t, r.body(t, token))
	geo := endpoints(geoAnswer)
	// C's direct proxy precedes the two protocols and their paths on D in the original geographic order.
	wantHosts := []string{"node-c.example.com", "de1.example.com", "2001:db8::5", "node-c.example.com", "de1.example.com", "2001:db8::5"}
	if len(geo) != len(wantHosts) {
		t.Fatalf("geographic proxies = %v", geo)
	}
	for i, p := range geo {
		kind := "hysteria2"
		if i >= 4 {
			kind = "wireguard"
		}
		node := "de1 · "
		if i == 0 {
			node = "node-c · "
		}
		if p.server != wantHosts[i] || p.kind != kind || !strings.HasPrefix(p.name, node) {
			t.Fatalf("geographic proxy %d = %+v, want %s %s at %s", i, p, node, kind, wantHosts[i])
		}
	}
	if geoAnswer.Proxies[3]["port"] != 8443 {
		t.Fatalf("relay endpoint port = %v", geoAnswer.Proxies[3]["port"])
	}

	// Other clients keep the original sequence. Capture only order, not device- or time-dependent fields.
	otherOrders := func() [4][]string {
		t.Helper()
		var orders [4][]string
		for i, request := range []struct{ ua, query string }{{happUA, ""}, {sfaUA, ""}, {happUA, "?format=xray-json"}, {chrome, ""}} {
			rec := fetch(r.h, "/"+token+request.query, request.ua)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s: status %d", request.ua, request.query, rec.Code)
			}
			switch i {
			case 0:
				orders[i] = decodeList(t, rec.Body.String())
			case 1:
				for _, p := range parseSingbox(t, rec.Body.Bytes()).Outbounds {
					orders[i] = append(orders[i], p["tag"].(string))
				}
			case 2:
				for _, p := range parseXray(t, rec.Body.Bytes()) {
					orders[i] = append(orders[i], p.Remarks)
				}
			case 3:
				_, payload, ok := strings.Cut(rec.Body.String(), `<script type="application/json" id="mg-data">`)
				payload, _, closed := strings.Cut(payload, "</script>")
				var data struct{ Servers []struct{ ID string } }
				if !ok || !closed || json.Unmarshal([]byte(payload), &data) != nil {
					t.Fatal("page server data is missing or invalid")
				}
				for _, p := range data.Servers {
					orders[i] = append(orders[i], p.ID)
				}
			}
		}
		return orders
	}
	original := otherOrders()
	if !slices.Equal(original[3], []string{"nod_c", d}) {
		t.Fatalf("geographic page order = %v", original[3])
	}

	order := []string{"nod_b", d, "nod_a", "nod_c"}
	if err := r.st.SetNodeOrder(r.ctx, nil, order); err != nil {
		t.Fatal(err)
	}
	// Only D and C are usable; the relay through C still travels with D. The first fetch already cached this view.
	manual := append(slices.Clone(geo[1:]), geo[0])
	actual := answerOf(t, r.body(t, token))
	assertEndpoints(actual, manual)
	names := make([]string, 0, len(manual))
	for _, p := range manual {
		names = append(names, p.name)
	}
	selectMembers := append(append([]string{"Auto"}, names...), "DIRECT")
	if len(actual.Groups) != 2 || !slices.Equal(actual.Groups[0].Proxies, selectMembers) ||
		actual.Groups[1].Name != "Auto" || !slices.Equal(actual.Groups[1].Proxies, names) {
		t.Fatalf("built-in groups = %+v, want select %v and Auto %v", actual.Groups, selectMembers, names)
	}
	for i, got := range otherOrders() {
		if !slices.Equal(got, original[i]) {
			t.Errorf("node order changed %s order", []string{"link list", "sing-box", "Xray", "user page"}[i])
		}
	}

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
	r.save(t, nameByNode, &adminv1.MihomoTemplate{Name: "work", Yaml: draft, GroupIds: []string{r.group2}})
	wantTemplate := append(slices.Clone(manual), endpoint{"authored-z", "socks5", "z.example.com"}, endpoint{"authored-a", "socks5", "a.example.com"})
	draftResp, err := r.preview(t, preview, user, draft, r.group2)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []tplAnswer{answerOf(t, r.body(t, token)), answerOf(t, draftResp.Yaml)} {
		assertEndpoints(a, wantTemplate)
		if len(a.Groups) != 2 || !slices.Equal(a.Groups[0].Proxies, []string{"authored-z", "DIRECT", "authored-a"}) ||
			a.Groups[1].Name != "Auto" || !slices.Equal(a.Groups[1].Proxies, names) {
			t.Fatalf("template groups = %+v", a.Groups)
		}
	}

	// New nodes follow the saved IDs in ID order, even when geography would put them earlier.
	r.save(t, nameByNode)
	addNode("nod_f", "node-f", "AU")
	addNode("nod_e", "node-e", "FR")
	_, newToken := r.newUser("bob", func(c *adminv1.CreateUserRequest) {
		c.Nodes = &adminv1.NodeSelection{NodeIds: []string{d, "nod_c", "nod_e", "nod_f"}}
	})
	e := endpoint{"node-e · p", "hysteria2", "node-e.example.com"}
	f := endpoint{"node-f · p", "hysteria2", "node-f.example.com"}
	assertEndpoints(answerOf(t, r.body(t, newToken)), append(slices.Clone(manual), e, f))
	if err := r.st.SetNodeOrder(r.ctx, order, nil); err != nil {
		t.Fatal(err)
	}
	assertEndpoints(answerOf(t, r.body(t, token)), geo)
	assertEndpoints(answerOf(t, r.body(t, newToken)), append([]endpoint{f, geo[0], e}, geo[1:]...))
}

func TestMihomoNodeOrderUsesExitForRelayOnlyProxy(t *testing.T) {
	r := newRelayRig(t)
	inbound, err := r.st.Access().Inbound(r.ctx, r.exit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.W.Exec(`UPDATE inbound SET direct_in_subscriptions = 0 WHERE id = ?`, r.exit); err != nil {
		t.Fatal(err)
	}
	must(r.svc.CreateInbound(r.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: inbound.ProfileID, NodeId: "nod_2"})))
	token := r.token("alice")
	ports := func() []int {
		t.Helper()
		rec := fetch(r.h, "/"+token, mihomoUA)
		if rec.Code != http.StatusOK {
			t.Fatalf("Mihomo status %d", rec.Code)
		}
		var ports []int
		for _, p := range parseYAML(t, rec.Body.Bytes()).Proxies {
			if p["server"] != "fi1.example.com" {
				t.Fatalf("unexpected server: %v", p["server"])
			}
			ports = append(ports, p["port"].(int))
		}
		return ports
	}
	if got := ports(); !slices.Equal(got, []int{8443, 4443}) {
		t.Fatalf("geographic order = %v", got)
	}
	if err := r.st.SetNodeOrder(r.ctx, nil, []string{"nod_2", "nod_1"}); err != nil {
		t.Fatal(err)
	}
	if got := ports(); !slices.Equal(got, []int{4443, 8443}) {
		t.Fatalf("manual order = %v; relay-only proxy must use the exit's rank", got)
	}
}
