package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/logring"
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// A node's address, its IPv6 address, its certificate pin and the addresses in its events and in the audit log reach an API token only
// when the owner has allowed it for that token. On the real auth and the real services: a token without the permission (any profile)
// gets them empty and address_hidden, a token with it and the owner's session get them, the MCP tools work as before, and the owner
// changes the permission only from a signed-in session with a step-up.
func TestTokenNodeAddresses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	key, err := vault.LoadKey(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	vlt, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	in := instance{
		PublicURL: "https://example.com", AdminPrefix: "/", AdminListen: "127.0.0.1:8081", RPID: "localhost",
		RPOrigins: []string{"http://localhost:8081"}, AgentSNI: newAgentSNI("example.com"), SubPrefix: newSecretPrefix(),
	}
	authSvc, err := auth.New(st, auth.Config{RPID: in.RPID, Origins: in.RPOrigins, Vault: vlt}, log)
	if err != nil {
		t.Fatal(err)
	}
	ringLog, ring, level := logring.New(io.Discard, "text", slog.LevelInfo, 100)
	p, err := newPanel(st, vlt, authSvc, panelOpts{in: in, title: "Test", dataDir: dir, masterKey: key,
		ops: &app.OpsConfig{Ring: ring, Level: level, DefaultLevel: slog.LevelInfo, Format: "text"}}, log)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	cookies := map[string]string{}
	for role, age := range map[string]time.Duration{"owner": 0, "staleowner": time.Hour} {
		id, cookie := "adm_"+role, "session-token-"+role+"-0123456789abcdef"
		if _, err := st.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES (?, ?, 'owner', ?, ?)`, id, role, []byte(id), now.Unix()); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(cookie))
		if err := st.CreateSession(ctx, store.Session{TokenHash: sum[:], AdminID: id, CreatedAt: now.Add(-age), LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		cookies[role] = cookie
	}
	admin := httptest.NewServer(p.srv.AdminListener())
	defer admin.Close()

	mkToken := func(name, profile string, allow bool) (id, secret string) {
		t.Helper()
		secret = auth.NewTokenSecret()
		sum := sha256.Sum256([]byte(secret))
		id = store.NewID("tok_")
		if err := st.CreateAPIToken(ctx, store.APIToken{
			ID: id, Name: name, Profile: profile, Hint: secret[len(secret)-4:], RatePerMin: 600, CreatedBy: "adm_owner",
			CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour), AllowNodeAddresses: allow,
		}, sum[:]); err != nil {
			t.Fatal(err)
		}
		return id, secret
	}
	adID, adSecret := mkToken("boss", store.ProfileAdmin, false)
	_, opSecret := mkToken("ops", store.ProfileOperator, false)
	_, roSecret := mkToken("looker", store.ProfileReadonly, false)
	_, allowedSecret := mkToken("trusted", store.ProfileAdmin, true)

	rpc := func(cookie, secret, service, method, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", admin.URL+"/api/mistgate.admin.v1."+service+"/"+method, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: cookies[cookie]})
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	call := func(cookie, secret, service, method, body string) string {
		t.Helper()
		code, out := rpc(cookie, secret, service, method, body)
		if code != 200 {
			t.Fatalf("%s.%s: %d %s", service, method, code, out)
		}
		return out
	}

	// the fixture: a node with an address that is a host name, an IPv6 entry, an inbound with a certificate pin, an event and an
	// audit row that name addresses
	const (
		host      = "de1.vpn.example.org" // the address of node a, written as a name
		v6        = "2001:db8::77"
		v6b       = "2001:db8::78"
		v4b       = "203.0.113.40" // the address of node b, written as an IP
		pin       = "PINCANARYPINCANARYPINCANARY"
		inner     = "192.0.2.99"
		factsHost = "vps-4711.provider.example" // what the server calls itself
		sshHost   = "198.51.100.55"
		v6c       = "2001:db8:5::5" // the uplink of node c, which the IPv6 plan needs
		v4d       = "203.0.113.50"  // node d: a bare IPv4 address, no name
	)
	for _, n := range [][]any{{"nod_a", "de1", host, v6}, {"nod_b", "nl1", v4b, ""}, {"nod_c", "fi1", "203.0.113.41", ""}, {"nod_d", "zur1", v4d, ""}} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at, ipv6_entry) VALUES (?, ?, ?, 'active', 1, ?)`, n...); err != nil {
			t.Fatal(err)
		}
	}
	// free text a person or a node wrote: the node's note, a journal line, the shared ports with a name a stranger sent
	if _, err := st.W.ExecContext(ctx, `UPDATE node SET notes = ? WHERE id = 'nod_a'`, "moved from "+host+", old ip "+v4b+" on node ubuntu"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node_journal (node_id, hour_start, key, level, source, message, inbound_id, attrs_json, count, first_at, last_at)
		VALUES ('nod_a', ?, 'k1', 3, 'engine', ?, '', '{}', 1, ?, ?)`, now.Unix()/3600*3600, "dial "+host+":443: connection refused, then "+v4b+" too", now.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	ports, err := protojson.Marshal(&adminv1.GetNodeResponse{SharedPorts: []*adminv1.SharedPort{{Port: 443, BindError: "listen " + inner + ":443 failed",
		UnknownNames: []*adminv1.SharedUnknownName{{Name: host, Count: 3}}}}, SharedPortsUnix: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSharedPorts(ctx, "nod_a", string(ports), now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node_facts (node_id, hostname, os, kernel, arch, cpu_count, ram_total_bytes, disk_total_bytes, virt, has_ipv6, engines_json, updated_at)
		VALUES ('nod_a', ?, 'debian', '6.1', 'amd64', 2, 1, 1, 'kvm', 1, '[]', 1)`, factsHost); err != nil {
		t.Fatal(err)
	}
	// a server that calls itself "node": a word of every answer, not an address
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node_facts (node_id, hostname, os, kernel, arch, cpu_count, ram_total_bytes, disk_total_bytes, virt, has_ipv6, engines_json, updated_at)
		VALUES ('nod_b', 'node', 'debian', '6.1', 'amd64', 2, 1, 1, 'kvm', 1, '[]', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertNodeServerAccess(ctx, store.NodeServerAccess{NodeID: "nod_a", NodeName: "de1", SSHHost: sshHost, SSHPort: 22, SSHUser: "root", HostFingerprint: "SHA256:x",
		Password: []byte("sealed"), ConfiguredAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDoctor(ctx, "nod_a", []store.DoctorRow{
		{NodeID: "nod_a", CheckID: "ipv6", Status: 1, TitleKey: "doctor.ipv6", Detail: "outbound IPv6 works from " + v6, Params: map[string]string{"ipv6": "yes", "connect": "ok", "src": v6, "addrs": v6 + "/64," + v6b + "/64", "iface": "eth0"}},
		{NodeID: "nod_a", CheckID: "dns", Status: 2, TitleKey: "doctor.dns", Detail: "could not resolve " + host + " from " + inner, Params: map[string]string{"name": host, "resolver": inner}},
	}, true, now); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDoctor(ctx, "nod_c", []store.DoctorRow{
		{NodeID: "nod_c", CheckID: "ipv6", Status: 1, TitleKey: "doctor.ipv6", Params: map[string]string{"ipv6": "yes", "connect": "ok", "src": v6c, "addrs": v6c + "/64"}},
	}, true, now); err != nil {
		t.Fatal(err)
	}
	prf := struct{ Profile struct{ ID string } }{}
	if err := json.Unmarshal([]byte(call("owner", "", "ProfileService", "CreateProfile", `{"protocol":"hysteria2","name":"Edge"}`)), &prf); err != nil || prf.Profile.ID == "" {
		t.Fatalf("CreateProfile: %v %+v", err, prf)
	}
	inb := struct{ Inbound struct{ ID string } }{}
	if err := json.Unmarshal([]byte(call("owner", "", "ProfileService", "CreateInbound", `{"profileId":"`+prf.Profile.ID+`","nodeId":"nod_a"}`)), &inb); err != nil || inb.Inbound.ID == "" {
		t.Fatalf("CreateInbound: %v %+v", err, inb)
	}
	// the inbound failed, and its error names the node by the name and by the address; its certificate has a pin
	if _, err := st.W.ExecContext(ctx, `UPDATE inbound SET cert_pin_sha256 = ?, state = 'failed', last_error = ? WHERE node_id = 'nod_a'`, pin, "listen "+inner+":443: bind failed; dial "+host+":443 refused"); err != nil {
		t.Fatal(err)
	}
	// a DNS tunnel server on node b, whose address is an IPv4 one: it is the value of the A record
	dns := struct{ Profile struct{ ID string } }{}
	if err := json.Unmarshal([]byte(call("owner", "", "ProfileService", "CreateProfile", `{"protocol":"dnstunnel","name":"Tunnel","settingsJson":"{\"base_domain\":\"t.example.com\"}"}`)), &dns); err != nil || dns.Profile.ID == "" {
		t.Fatalf("CreateProfile dnstunnel: %v %+v", err, dns)
	}
	dnsIn := struct{ Inbound struct{ ID string } }{}
	if err := json.Unmarshal([]byte(call("owner", "", "ProfileService", "CreateInbound", `{"profileId":"`+dns.Profile.ID+`","nodeId":"nod_b"}`)), &dnsIn); err != nil || dnsIn.Inbound.ID == "" {
		t.Fatalf("CreateInbound dnstunnel: %v %+v", err, dnsIn)
	}
	if err := st.InsertEvent(ctx, store.EventRow{Time: now, Severity: 2, Code: "engine_failed", Source: "agent", NodeID: "nod_a", Params: map[string]string{"error": "dial " + inner + ":443 refused", "server": host}}); err != nil {
		t.Fatal(err)
	}
	// a certificate that expires: the alert names the server name, which is the node's address when the inbound has no other
	if _, _, err := st.OpenAlert(ctx, store.HealthAlert{Kind: "cert_expiry", Severity: 2, NodeID: "nod_a", Subject: inb.Inbound.ID, TitleKey: "health.alert.cert_expiry.title", WhyKey: "health.alert.cert_expiry.why",
		Params: map[string]string{"inbound": inb.Inbound.ID, "profile": "Edge", "server_name": host, "days_left": "3"}}, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	if err := st.Audit(ctx, now, store.AuditEntry{Actor: "adm_owner", Action: "node.ipv6_entry", Params: `{"node":"de1","action":"on","address":"` + v6 + `"}`, Result: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Audit(ctx, now, store.AuditEntry{Actor: "adm_owner", Action: "node.update", Params: `{"node":"de1","error":"dial ` + host + `:22 refused"}`, Result: "failed: " + host}); err != nil {
		t.Fatal(err)
	}

	type call3 struct{ service, method, body string }
	reads := []call3{
		{"NodeService", "ListNodes", `{}`},
		{"NodeService", "GetNode", `{"nodeId":"nod_a"}`},
		{"ProfileService", "GetProfile", `{"profileId":"` + prf.Profile.ID + `"}`},
		{"ProfileService", "PreviewProfile", `{"protocol":"hysteria2","settingsJson":"{}","nodeId":"nod_a"}`},
		{"FleetService", "ListEvents", `{}`},
		{"FleetService", "Overview", `{}`},
		{"UpdateService", "GetUpdates", `{}`},
		{"AuthService", "ListAudit", `{}`},
		{"HealthService", "ListAlerts", `{}`},
		{"HealthService", "GetDoctor", `{"nodeId":"nod_a"}`},
		{"ProfileService", "ListProfiles", `{}`},
		{"ProfileService", "GetDnsTunnelRecords", `{"inboundId":"` + dnsIn.Inbound.ID + `"}`},
		{"ProvisioningService", "ListNodeServerAccess", `{}`},
	}
	secrets := []string{host, v6, v6b, v4b, v4d, pin, inner, factsHost, sshHost}
	leaks := func(body string) []string {
		var got []string
		for _, s := range secrets {
			if strings.Contains(body, s) {
				got = append(got, s)
			}
		}
		return got
	}

	// the owner's session reads them all, as before
	seenByOwner := map[string]bool{}
	for _, r := range reads {
		body := call("owner", "", r.service, r.method, r.body)
		for _, s := range leaks(body) {
			seenByOwner[s] = true
		}
	}
	for _, s := range secrets {
		if !seenByOwner[s] {
			t.Errorf("the owner's session never sees %q: the fixture does not reach it", s)
		}
	}
	// a token the owner allowed reads them too
	seenByAllowed := map[string]bool{}
	for _, r := range reads {
		for _, s := range leaks(call("", allowedSecret, r.service, r.method, r.body)) {
			seenByAllowed[s] = true
		}
	}
	for _, s := range secrets {
		if !seenByAllowed[s] {
			t.Errorf("a token the owner allowed never sees %q", s)
		}
	}
	// a token without the permission reads none of them, whatever its profile
	for name, secret := range map[string]string{"admin": adSecret, "operator": opSecret, "readonly": roSecret} {
		for _, r := range reads {
			code, body := rpc("", secret, r.service, r.method, r.body)
			if code == 403 && name != "admin" {
				continue // the audit log and the SSH access are the admin profile's
			}
			if code != 200 {
				t.Errorf("%s token: %s.%s: %d %s", name, r.service, r.method, code, body)
				continue
			}
			if l := leaks(body); len(l) > 0 {
				t.Errorf("%s token without the permission: %s.%s returned %v: %s", name, r.service, r.method, l, body)
			}
		}
	}
	// a search tells a token without the permission nothing about what its answer cuts out: a panel log record, a node's
	// journal and the log a person's app sent, all naming node a
	ringLog.Warn("dial " + host + ":443 refused")
	// (a person's app sends its log as it is, so it keeps the name; a node's debug capture is cleaned before it is stored)
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_log', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_log', 'alice', 'grp_log', 1, randomblob(32), x'02', 1)`,
		`INSERT INTO device (id, user_id, platform, model, first_seen_at, last_seen_at, created_at, key_hash) VALUES ('dev_log', 'usr_log', 'windows', 'PC', 1, 1, 1, randomblob(32))`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	bundle, _, err := st.ReceiveClientDebug(ctx, store.ClientDebugIntake{NewID: store.NewClientDebugID(), UserID: "usr_log", DeviceID: "dev_log", App: "Mistgate/0.3.1", Bytes: 100,
		Lines: []store.ClientDebugLine{{AtMs: now.UnixMilli(), Level: 2, Source: "tunnel", Message: "dial " + host + ":443 refused"}}, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	search := func(secret, path, query string, extra string) string {
		t.Helper()
		req, _ := http.NewRequest("POST", admin.URL+"/api/"+path, strings.NewReader(`{"query":"`+query+`"`+extra+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}
	for _, s := range []struct{ path, found, extra string }{
		{"mistgate.admin.v1.NodeService/GetNodeJournal", `"entries":[`, `,"limit":1`},
		{"mistgate.ops.v1.OpsService/GetPanelLogs", `"entries":[`, ``},
		{"mistgate.ops.v1.OpsService/GetClientDebug", `"records":[`, `,"id":"` + bundle.ID + `"`},
	} {
		// part of the name, which only the stored text holds
		if out := search(adSecret, s.path, "vpn.example", s.extra); strings.Contains(out, s.found) || strings.Contains(out, "truncated") || strings.Contains(out, "nextCursor") {
			t.Errorf("%s: a search by part of a hidden name answered %s", s.path, out)
		}
		if out := search(adSecret, s.path, "refused", s.extra); !strings.Contains(out, s.found) || len(leaks(out)) > 0 {
			t.Errorf("%s: a search by the words of the record: %s", s.path, out)
		}
		if out := search(allowedSecret, s.path, "vpn.example", s.extra); !strings.Contains(out, s.found) {
			t.Errorf("%s: a token with the permission does not find the name: %s", s.path, out)
		}
	}
	// the neighbour scan is the node's subnet: closed without the permission, over the API and over MCP
	if err := st.PutNodeSniScan(ctx, "nod_a", now, `{"range":"203.0.113.0/24","addresses":253,"candidates":[{"ip":"203.0.113.17","name":"shop.example","dns":"here"}]}`); err != nil {
		t.Fatal(err)
	}
	scan := func(secret string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", admin.URL+"/api/mistgate.probe.v1.ProbeService/NodeSniScan", strings.NewReader(`{"nodeId":"nod_a"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, out := scan(adSecret); code != 403 || strings.Contains(out, "203.0.113.") {
		t.Errorf("NodeSniScan without the permission: %d %s", code, out)
	}
	if code, out := scan(allowedSecret); code != 200 || !strings.Contains(out, "203.0.113.0/24") {
		t.Errorf("NodeSniScan with the permission: %d %s", code, out)
	}

	// the answer says it left them out
	var nodes struct {
		Nodes []struct {
			Address       string
			AddressHidden bool
		}
	}
	if err := json.Unmarshal([]byte(call("", roSecret, "NodeService", "ListNodes", `{}`)), &nodes); err != nil || len(nodes.Nodes) != 4 || nodes.Nodes[0].Address != "" || !nodes.Nodes[0].AddressHidden {
		t.Errorf("ListNodes for a token without the permission: %+v %v", nodes, err)
	}
	// the keys and the words of the answer stay whole, whatever the servers call themselves
	if body := call("", roSecret, "NodeService", "GetNode", `{"nodeId":"nod_a"}`); !strings.Contains(body, `"node":{`) || !strings.Contains(body, "on node ubuntu") {
		t.Errorf("GetNode for a token without the permission lost its words: %s", body)
	}
	nodes.Nodes = nil
	if err := json.Unmarshal([]byte(call("", allowedSecret, "NodeService", "ListNodes", `{}`)), &nodes); err != nil || nodes.Nodes[0].Address != host || nodes.Nodes[0].AddressHidden {
		t.Errorf("ListNodes for a token with the permission: %+v %v", nodes, err)
	}
	// what the owner's other work reads is untouched: the audit row is whole
	if st2, err := st.ListAuditQuery(ctx, store.AuditQuery{Contains: "node.ipv6_entry", Limit: 5}); err != nil || len(st2) != 1 || !strings.Contains(st2[0].Params, v6) {
		t.Errorf("the stored audit row: %+v %v", st2, err)
	}

	// MCP: every tool that reads, through the external /mcp endpoint, with a token without the permission, shows none of it
	conn := func(secret string) *sdk.ClientSession {
		t.Helper()
		c := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "1"}, nil)
		s, err := c.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint: admin.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerClient{secret}}, DisableStandaloneSSE: true, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	text := func(r *sdk.CallToolResult) string {
		var sb strings.Builder
		for _, c := range r.Content {
			if tc, ok := c.(*sdk.TextContent); ok {
				sb.WriteString(tc.Text)
			}
		}
		return sb.String()
	}
	// the plans that need an address read it themselves and show the agent none: the IPv6 entry of node c, the subscription host on node
	// a (its site name is its address), the password rotation of node a (its SSH host). The owner's card, which is what the plan
	// stored, has the real thing in it.
	if _, err := st.W.ExecContext(ctx, `UPDATE node SET agent_caps = ? WHERE id = 'nod_b'`, agentcap.SubMirror+" "+agentcap.SubMirrorServe); err != nil { // so that it can be a mirror
		t.Fatal(err)
	}
	if err := st.SetSubMirror(ctx, "nod_a", "m1."+host, now); err != nil { // a mirror named under its node's own host name
		t.Fatal(err)
	}
	_, planSecret := mkToken("planner", store.ProfileAdmin, false)
	ps := conn(planSecret)
	plans := []struct {
		tool string
		args map[string]any
		want string // what the stored plan holds that the answer does not
		card bool   // it is in the facts only: the plan's parameters do not hold it
	}{
		{"node_ipv6_plan", map[string]any{"node": "fi1", "action": "enable", "reason": "test"}, v6c, false},
		{"subscription_host_set_plan", map[string]any{"node_id": "nod_a", "domain": "sub.node.invalid", "skip_dns_check": true, "reason": "test"}, host, false},
		{"node_server_password_rotate_plan", map[string]any{"node": "nod_a", "reason": "test"}, sshHost, false},
		// the DNS of the domain does not point at node b: the card of the owner names the address it should
		{"subscription_host_set_plan", map[string]any{"node_id": "nod_b", "domain": "sub2.node.invalid", "skip_dns_check": true, "reason": "test"}, v4b, true},
		{"subscription_mirror_set_plan", map[string]any{"node_id": "nod_b", "name": "mirror.node.invalid", "skip_dns_check": true, "reason": "test"}, v4b, true},
		{"subscription_mirror_remove_plan", map[string]any{"node_id": "nod_a", "reason": "test"}, "m1." + host, false},
	}
	for _, pl := range plans {
		time.Sleep(200 * time.Millisecond)
		r, err := ps.CallTool(ctx, &sdk.CallToolParams{Name: pl.tool, Arguments: pl.args})
		if err != nil || r.IsError {
			t.Errorf("%s: %v %+v", pl.tool, err, text(r))
			continue
		}
		if out := text(r); len(leaks(out)) > 0 || strings.Contains(out, v6c) {
			t.Errorf("%s shows %v %s: %s", pl.tool, leaks(out), v6c, out)
		}
		var params, facts string
		if err := st.R.QueryRowContext(ctx, `SELECT group_concat(params_json), group_concat(facts_json) FROM mcp_plan WHERE tool = ?`, strings.TrimSuffix(pl.tool, "_plan")).Scan(&params, &facts); err != nil || (!pl.card && !strings.Contains(params, pl.want)) {
			t.Errorf("%s did not read the address it needs: stored %q %v", pl.tool, params, err)
		}
		if pl.tool != "node_ipv6_plan" && !strings.Contains(strings.ToLower(facts), pl.want) { // what the owner approves names the server
			t.Errorf("%s: the owner's card does not name %q: %s", pl.tool, pl.want, facts)
		}
	}
	// the same without skipping the check: the panel refuses, and what it says of the DNS names no address
	if r, err := ps.CallTool(ctx, &sdk.CallToolParams{Name: "subscription_host_set_plan", Arguments: map[string]any{"node_id": "nod_b", "domain": "sub3.node.invalid", "reason": "test"}}); err != nil || !r.IsError ||
		!strings.Contains(text(r), "mismatch") || len(leaks(text(r))) > 0 {
		t.Errorf("subscription_host_set_plan with a DNS mismatch: %v %s", err, text(r))
	}
	// a profile that needs a domain on a node with a bare IPv4 address: the panel's refusal names the address; the agent is told none
	r, err := ps.CallTool(ctx, &sdk.CallToolParams{Name: "profile_create_plan", Arguments: map[string]any{"protocol": "hysteria2", "name": "Bare", "node_ids": []string{"nod_d"}, "reason": "test"}})
	if err != nil {
		t.Errorf("profile_create_plan on a bare IP: %v", err)
	} else if out := text(r); len(leaks(out)) > 0 || strings.Contains(out, v4d) {
		t.Errorf("profile_create_plan shows %v: %s", leaks(out), out)
	} else if !strings.Contains(out, "needs_domain") {
		t.Logf("profile_create_plan on a bare IP answered without needs_domain: %s", out)
	}
	// the subscription host is on, and its site name is the node's address
	if err := st.SetSubscriptionHostSettings(ctx, map[string]string{"sub_host_state": "on", "sub_host_domain": "sub.node.invalid", store.SubHostNodeSetting: "nod_a",
		"sub_host_site_name": host, "sub_host_next_site_name": host}); err != nil {
		t.Fatal(err)
	}

	// every procedure a token reaches over the API, called as the owner and as a token without the permission: what the owner's answer
	// holds is the fixture's reach, and the token's answer holds none of it
	alerts, err := st.ActiveAlerts(ctx)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("alerts: %v %v", alerts, err)
	}
	defaultBody := func(extra string) string {
		return `{"nodeId":"nod_a","inboundId":"` + inb.Inbound.ID + `","profileId":"` + prf.Profile.ID + `","id":"` + alerts[0].ID + `","alertId":"` + alerts[0].ID +
			`","protocol":"hysteria2","settingsJson":"{}","userId":"usr_x"` + extra + `}`
	}
	bodies := map[string]string{
		"/mistgate.admin.v1.ProfileService/GetDnsTunnelRecords": `{"inboundId":"` + dnsIn.Inbound.ID + `","check":true}`,
		"/mistgate.admin.v1.ProfileService/PreviewProfile":      `{"protocol":"hysteria2","settingsJson":"{}","nodeId":"nod_a"}`,
		"/mistgate.admin.v1.FleetService/ListEvents":            `{}`,
		"/mistgate.admin.v1.AuthService/ListAudit":              `{"actionContains":"node."}`,
	}
	visibleToOwner := map[string]bool{}
	procs := auth.DirectTokenProcedures()
	if len(procs) < 60 {
		t.Fatalf("only %d procedures are open to tokens: the list is not read", len(procs))
	}
	// a token may send ten requests a second at the most: a sweep takes turns of three of the same kind
	pool := func(name, profile string) []string {
		var out []string
		for i := 0; i < 3; i++ {
			_, secret := mkToken(fmt.Sprintf("%s-%d", name, i), profile, false)
			out = append(out, secret)
		}
		return out
	}
	sweep := func(secrets []string, check func(path, out string)) {
		for i, path := range procs {
			secret := ""
			if secrets != nil {
				secret = secrets[i%len(secrets)]
			}
			time.Sleep(40 * time.Millisecond) // the admin listener lets 30 requests a second through after a burst of 200
			b, ok := bodies[path]
			if !ok {
				b = defaultBody("")
			}
			req, _ := http.NewRequest("POST", admin.URL+"/api"+path, strings.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			if secret == "" {
				req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: cookies["owner"]})
			} else {
				req.Header.Set("Authorization", "Bearer "+secret)
			}
			ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			resp, err := http.DefaultClient.Do(req.WithContext(ctx))
			if err != nil {
				cancel()
				t.Errorf("%s: %v", path, err)
				continue
			}
			out, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			cancel()
			check(path, string(out))
		}
	}
	sweep(nil, func(path, out string) {
		if len(leaks(out)) > 0 {
			visibleToOwner[path] = true
		}
	})
	for _, want := range []string{"NodeService/ListNodes", "NodeService/GetNode", "FleetService/ListEvents", "FleetService/Overview", "HealthService/ListAlerts", "HealthService/GetDoctor",
		"ProfileService/GetProfile", "ProfileService/ListProfiles", "ProfileService/PreviewProfile", "ProfileService/GetDnsTunnelRecords", "ProvisioningService/ListNodeServerAccess",
		"UpdateService/GetUpdates", "AuthService/ListAudit"} {
		if !visibleToOwner["/mistgate.admin.v1."+want] {
			t.Errorf("the owner's %s shows none of the fixture's addresses: the fixture does not reach it", want)
		}
	}
	t.Logf("the owner sees the fixture's addresses in %d of %d procedures", len(visibleToOwner), len(procs))
	for name, secrets := range map[string][]string{"admin": pool("sweep-admin", store.ProfileAdmin), "operator": pool("sweep-operator", store.ProfileOperator), "readonly": pool("sweep-readonly", store.ProfileReadonly)} {
		sweep(secrets, func(path, out string) {
			if l := leaks(out); len(l) > 0 {
				t.Errorf("%s token without the permission: %s returned %v: %s", name, path, l, out)
			}
		})
	}
	// the DNS tunnel's saved check is read again without a new check: the node's address is not in it for a token
	if out := call("", adSecret, "ProfileService", "GetDnsTunnelRecords", `{"inboundId":"`+dnsIn.Inbound.ID+`"}`); strings.Contains(out, v4b) || !strings.Contains(out, `"addressHidden":true`) {
		t.Errorf("GetDnsTunnelRecords from the saved check: %s", out)
	}
	if out := call("", allowedSecret, "ProfileService", "GetDnsTunnelRecords", `{"inboundId":"`+dnsIn.Inbound.ID+`"}`); !strings.Contains(out, v4b) {
		t.Errorf("a token with the permission does not read the A record: %s", out)
	}

	refs := map[string]any{"node": "nod_a", "node_id": "nod_a", "inbound": inb.Inbound.ID, "inbound_id": inb.Inbound.ID, "profile": prf.Profile.ID, "profile_id": prf.Profile.ID,
		"alert": alerts[0].ID, "alert_id": alerts[0].ID, "id": alerts[0].ID}
	var sessions []*sdk.ClientSession
	for i := 0; i < 3; i++ {
		_, secret := mkToken(fmt.Sprintf("agent-%d", i), store.ProfileAdmin, false)
		sessions = append(sessions, conn(secret))
	}
	s := sessions[2] // the sweep takes turns of the first two; a token may send ten requests a second at the most
	tools, err := s.ListTools(ctx, &sdk.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	answered, read := 0, 0
	for _, tool := range tools.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			continue
		}
		read++
		time.Sleep(70 * time.Millisecond)
		s := sessions[read%2]
		args := map[string]any{}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		required := map[string]bool{}
		if rs, ok := schema["required"].([]any); ok {
			for _, r := range rs {
				required[fmt.Sprint(r)] = true
			}
		}
		for name, def := range props {
			if v, ok := refs[name]; ok {
				args[name] = v
				continue
			}
			if !required[name] {
				continue
			}
			d, _ := def.(map[string]any)
			if enum, ok := d["enum"].([]any); ok && len(enum) > 0 {
				args[name] = enum[0]
				continue
			}
			switch d["type"] {
			case "integer", "number":
				args[name] = 1
			case "boolean":
				args[name] = false
			case "array":
				args[name] = []any{}
			default:
				args[name] = "x"
			}
		}
		r, err := s.CallTool(ctx, &sdk.CallToolParams{Name: tool.Name, Arguments: args})
		out := ""
		if err != nil {
			out = err.Error()
		} else {
			out = text(r)
			if !r.IsError {
				answered++
			}
		}
		for _, l := range leaks(out) {
			t.Errorf("MCP %s for a token without the permission returned %v: %s", tool.Name, l, out)
		}
	}
	t.Logf("%d MCP tools read, %d answered", read, answered)
	if answered < 40 {
		t.Errorf("only %d MCP read tools answered: the arguments of the sweep do not reach them", answered)
	}
	if r, err := s.CallTool(ctx, &sdk.CallToolParams{Name: "node_neighbor_sites", Arguments: map[string]any{"node": "de1", "stored_only": true}}); err != nil || !r.IsError ||
		!strings.Contains(text(r), "address_hidden") || strings.Contains(text(r), "203.0.113.") {
		t.Errorf("node_neighbor_sites without the permission: %v %s", err, text(r))
	}
	// the tools that show a node still show it: no address, the rest as before
	for tool, args := range map[string]map[string]any{"node_get": {"node": "de1"}, "nodes_get": {}, "fleet_status": {}, "profile_get": {"profile_id": prf.Profile.ID}, "node_doctor": {"node": "de1"},
		"node_server_access_list": {}, "dnstunnel_records": {"node": "nl1"}} {
		r, err := s.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
		if err != nil || r.IsError {
			t.Errorf("%s: %v %+v", tool, err, r)
			continue
		}
		if out := text(r); tool == "node_get" && (!strings.Contains(out, "de1") || !strings.Contains(out, `"on":true`)) {
			t.Errorf("node_get lost the node or its IPv6 entry: %s", out)
		} else if tool == "node_server_access_list" && !strings.Contains(out, `"address_hidden":true`) {
			t.Errorf("node_server_access_list does not say it left the host out: %s", out)
		}
	}
	// the permission changes only from the owner's session, with a step-up
	body := `{"id":"` + adID + `","allow":true}`
	if code, out := rpc("", adSecret, "ApiTokenService", "SetApiTokenNodeAddresses", body); code != 403 {
		t.Errorf("a token lets itself see node addresses: %d %s", code, out)
	}
	if code, out := rpc("staleowner", "", "ApiTokenService", "SetApiTokenNodeAddresses", body); code != 403 || !strings.Contains(out, "step-up") {
		t.Errorf("without a fresh step-up: %d %s", code, out)
	}
	if tok, _ := st.GetAPIToken(ctx, adID); tok.AllowNodeAddresses {
		t.Fatal("the permission was given without a step-up")
	}
	call("owner", "", "ApiTokenService", "SetApiTokenNodeAddresses", body)
	if tok, _ := st.GetAPIToken(ctx, adID); !tok.AllowNodeAddresses {
		t.Fatal("the owner's call did not give the permission")
	}
	// it takes effect on the very next request
	nodes.Nodes = nil
	if err := json.Unmarshal([]byte(call("", adSecret, "NodeService", "ListNodes", `{}`)), &nodes); err != nil || nodes.Nodes[0].Address != host {
		t.Errorf("ListNodes after the permission: %+v %v", nodes, err)
	}
	if rows, err := st.ListAuditQuery(ctx, store.AuditQuery{Contains: "api_token_node_addresses", Limit: 5}); err != nil || len(rows) != 1 {
		t.Errorf("audit rows of the permission: %+v %v", rows, err)
	}
}
