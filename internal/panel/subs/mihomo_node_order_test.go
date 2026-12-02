package subs_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/subs"
)

func TestMihomoNodeOrderWithWarmViewsAndTemplatePreview(t *testing.T) {
	const (
		d   = "nod_1"
		ttl = time.Minute
	)
	clock := time.Now()
	r := newTemplateRig(t, func(c *subs.Config) {
		c.MinInterval = ttl
		c.Now = func() time.Time { return clock }
		c.AfterResponse = func(f func()) { f() }
	})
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
	// Both nodes use the same Hysteria2 profile, so preserving names also requires preserving collision suffixes.
	nameByProfile := func(s *adminv1.SubscriptionSettings) { s.ServerNameTemplate = "{profile}" }
	r.save(t, nameByProfile)
	user, token := r.newUser("alice", func(c *adminv1.CreateUserRequest) {
		c.Nodes = &adminv1.NodeSelection{NodeIds: []string{d, "nod_c"}}
	})

	type endpoint struct {
		name, kind, server string
		port               int
	}
	endpoints := func(a tplAnswer) []endpoint {
		out := make([]endpoint, 0, len(a.Proxies))
		for _, p := range a.Proxies {
			out = append(out, endpoint{p["name"].(string), p["type"].(string), p["server"].(string), p["port"].(int)})
		}
		return out
	}
	assertEndpoints := func(a tplAnswer, want []endpoint) {
		t.Helper()
		if got := endpoints(a); !slices.Equal(got, want) {
			t.Fatalf("Mihomo proxies = %v, want %v", got, want)
		}
	}
	proxyNames := func(proxies []endpoint) []string {
		names := make([]string, 0, len(proxies))
		for _, p := range proxies {
			names = append(names, p.name)
		}
		return names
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
		if p.server != wantHosts[i] || p.kind != kind {
			t.Fatalf("geographic proxy %d = %+v, want %s at %s", i, p, kind, wantHosts[i])
		}
	}
	if geo[3].port != 8443 || geo[0].name == geo[1].name ||
		!strings.HasPrefix(geo[0].name, "p") || !strings.HasPrefix(geo[1].name, "p") {
		t.Fatalf("expected relay port and disambiguated direct names: %v", geo)
	}
	geoNames := proxyNames(geo)
	selectMembers := append(append([]string{"Auto"}, geoNames...), "DIRECT")
	if len(geoAnswer.Groups) != 2 || !slices.Equal(geoAnswer.Groups[0].Proxies, selectMembers) ||
		geoAnswer.Groups[1].Name != "Auto" || !slices.Equal(geoAnswer.Groups[1].Proxies, geoNames) {
		t.Fatalf("built-in groups = %+v, want select %v and Auto %v", geoAnswer.Groups, selectMembers, geoNames)
	}

	// Compare ordered labels, not credentials. Read again after cache expiry, so an unchanged stale view cannot hide a bug.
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
				for _, line := range decodeList(t, rec.Body.String()) {
					uri, err := url.Parse(line)
					if err != nil || uri.Scheme != "hysteria2" {
						t.Fatalf("invalid Happ URI %q: %v", line, err)
					}
					orders[i] = append(orders[i], uri.Fragment)
				}
			case 1:
				for _, p := range parseSingbox(t, rec.Body.Bytes()).Outbounds {
					if p["type"] == "hysteria2" {
						orders[i] = append(orders[i], p["tag"].(string))
					}
				}
			case 2:
				profiles := parseXray(t, rec.Body.Bytes())
				if len(profiles) == 0 || profiles[0].Remarks != "Auto" {
					t.Fatal("the Xray Auto profile must stay first")
				}
				for _, p := range profiles[1:] {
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
	for i, order := range original[:3] {
		if len(order) != 4 || order[0] == order[1] {
			t.Fatalf("format %d did not show both nodes and the extra paths: %v", i, order)
		}
	}
	if !slices.Equal(original[3], []string{"nod_c", d}) {
		t.Fatalf("geographic page order = %v", original[3])
	}
	assertManualOtherFormats := func() {
		t.Helper()
		names := [...]string{"Happ link", "sing-box", "Xray", "user page"}
		for i, got := range otherOrders() {
			want := append(slices.Clone(original[i][1:]), original[i][0])
			if !slices.Equal(got, want) {
				t.Errorf("%s order = %v, want %v", names[i], got, want)
			}
		}
	}
	const draft = `proxies:
  - {name: authored-z, type: socks5, server: z.example.com, port: 1080}
  - {name: authored-y, type: socks5, server: y.example.com, port: 1080}
  - {name: authored-a, type: socks5, server: a.example.com, port: 1080}
proxy-groups:
  - name: Work
    type: select
    include-all-proxies: true
    proxies: [authored-z, DIRECT]
rules:
  - MATCH,Work
`

	authored := []endpoint{
		{"authored-z", "socks5", "z.example.com", 1080},
		{"authored-y", "socks5", "y.example.com", 1080},
		{"authored-a", "socks5", "a.example.com", 1080},
	}
	assertTemplate := func(a tplAnswer, generated []endpoint) {
		t.Helper()
		assertEndpoints(a, slices.Concat(generated, authored))
		names := proxyNames(generated)
		workMembers := append(append([]string{"authored-z", "DIRECT"}, names...), "authored-y", "authored-a")
		if len(a.Groups) != 2 ||
			a.Groups[0].Name != "Work" || !slices.Equal(a.Groups[0].Proxies, workMembers) ||
			a.Groups[1].Name != "Auto" || !slices.Equal(a.Groups[1].Proxies, names) {
			t.Fatalf("template groups = %+v, want Work %v and Auto %v", a.Groups, workMembers, names)
		}
	}
	previewAnswer := func(user string) tplAnswer {
		t.Helper()
		resp, err := r.preview(t, preview, user, draft, r.group2)
		if err != nil {
			t.Fatal(err)
		}
		return answerOf(t, resp.Yaml)
	}
	// Save the old include-all-proxies form once; neither order change should require editing it.
	r.save(t, nameByProfile, &adminv1.MihomoTemplate{Name: "work", Yaml: draft, GroupIds: []string{r.group2}})
	assertTemplate(answerOf(t, r.body(t, token)), geo)
	assertTemplate(previewAnswer(user), geo)
	order := []string{"nod_b", d, "nod_a", "nod_c"}
	if err := r.st.SetNodeOrder(r.ctx, nil, order); err != nil {
		t.Fatal(err)
	}
	// Only D and C are usable; the relay through C still travels with D.
	manual := append(slices.Clone(geo[1:]), geo[0])
	assertTemplate(previewAnswer(user), manual)
	clock = clock.Add(ttl - time.Nanosecond)
	assertTemplate(answerOf(t, r.body(t, token)), geo)
	clock = clock.Add(time.Nanosecond)
	assertTemplate(answerOf(t, r.body(t, token)), manual)
	assertManualOtherFormats()

	// Unlisted nodes follow the saved IDs in geographic order (F before E, opposite their IDs).
	addNode("nod_f", "node-f", "AU")
	addNode("nod_e", "node-e", "FR")
	bob, bobToken := r.newUser("bob", func(c *adminv1.CreateUserRequest) {
		c.Nodes = &adminv1.NodeSelection{NodeIds: []string{d, "nod_c", "nod_e", "nod_f"}}
	})
	bobManual := answerOf(t, r.body(t, bobToken))
	bobEndpoints := endpoints(bobManual)
	if len(bobEndpoints) != len(manual)+2+len(authored) {
		t.Fatalf("Bob's proxies = %v, want two more nodes than Alice", bobEndpoints)
	}
	f, e := bobEndpoints[len(manual)], bobEndpoints[len(manual)+1]
	if f.server != "node-f.example.com" || e.server != "node-e.example.com" ||
		f.kind != "hysteria2" || e.kind != "hysteria2" {
		t.Fatalf("Bob's extra proxies = %v, %v; want Hysteria2 on F then E", f, e)
	}
	withAdditions := append(slices.Clone(manual), f, e)
	assertTemplate(bobManual, withAdditions)
	assertTemplate(previewAnswer(bob), withAdditions)
	bobGeo := append([]endpoint{f, geo[0], e}, geo[1:]...)
	if err := r.st.SetNodeOrder(r.ctx, order, nil); err != nil {
		t.Fatal(err)
	}
	// Preview builds a fresh view, even while repeated HTTP requests still use the previous order.
	assertTemplate(previewAnswer(user), geo)
	assertTemplate(previewAnswer(bob), bobGeo)
	clock = clock.Add(ttl - time.Nanosecond)
	assertTemplate(answerOf(t, r.body(t, token)), manual)
	assertTemplate(answerOf(t, r.body(t, bobToken)), withAdditions)
	clock = clock.Add(time.Nanosecond)
	assertTemplate(answerOf(t, r.body(t, token)), geo)
	assertTemplate(answerOf(t, r.body(t, bobToken)), bobGeo)
	for i, got := range otherOrders() {
		if !slices.Equal(got, original[i]) {
			t.Errorf("format %d order after reset = %v, want %v", i, got, original[i])
		}
	}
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
	h, _ := r.handler(func(c *subs.Config) { c.MinInterval = -1 })
	ports := func() []int {
		t.Helper()
		rec := fetch(h, "/"+token, mihomoUA)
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
