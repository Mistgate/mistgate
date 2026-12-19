package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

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
	p, err := newPanel(st, vlt, authSvc, panelOpts{in: in, title: "Test", dataDir: dir, masterKey: key}, log)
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
		host  = "de1.vpn.example.org"
		v6    = "2001:db8::77"
		pin   = "PINCANARYPINCANARYPINCANARY"
		inner = "192.0.2.99"
	)
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at, ipv6_entry) VALUES ('nod_a', 'de1', ?, 'active', 1, ?)`, host, v6); err != nil {
		t.Fatal(err)
	}
	prf := struct{ Profile struct{ ID string } }{}
	if err := json.Unmarshal([]byte(call("owner", "", "ProfileService", "CreateProfile", `{"protocol":"hysteria2","name":"Edge"}`)), &prf); err != nil || prf.Profile.ID == "" {
		t.Fatalf("CreateProfile: %v %+v", err, prf)
	}
	call("owner", "", "ProfileService", "CreateInbound", `{"profileId":"`+prf.Profile.ID+`","nodeId":"nod_a"}`)
	if _, err := st.W.ExecContext(ctx, `UPDATE inbound SET cert_pin_sha256 = ?, last_error = ? WHERE node_id = 'nod_a'`, pin, "listen "+inner+":443: bind failed"); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertEvent(ctx, store.EventRow{Time: now, Severity: 2, Code: "engine_failed", Source: "agent", NodeID: "nod_a", Params: map[string]string{"error": "dial " + inner + ":443 refused"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Audit(ctx, now, store.AuditEntry{Actor: "adm_owner", Action: "node.ipv6_entry", Params: `{"node":"de1","action":"on","address":"` + v6 + `"}`, Result: "ok"}); err != nil {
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
	}
	secrets := []string{host, v6, pin, inner}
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
			if code == 403 && name != "admin" && r.method == "ListAudit" {
				continue // the audit log is the admin profile's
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
	// the answer says it left them out
	var nodes struct {
		Nodes []struct {
			Address       string
			AddressHidden bool
		}
	}
	if err := json.Unmarshal([]byte(call("", roSecret, "NodeService", "ListNodes", `{}`)), &nodes); err != nil || len(nodes.Nodes) != 1 || nodes.Nodes[0].Address != "" || !nodes.Nodes[0].AddressHidden {
		t.Errorf("ListNodes for a token without the permission: %+v %v", nodes, err)
	}
	nodes.Nodes = nil
	if err := json.Unmarshal([]byte(call("", allowedSecret, "NodeService", "ListNodes", `{}`)), &nodes); err != nil || nodes.Nodes[0].Address != host || nodes.Nodes[0].AddressHidden {
		t.Errorf("ListNodes for a token with the permission: %+v %v", nodes, err)
	}
	// what the owner's other work reads is untouched: the audit row is whole
	if st2, err := st.ListAuditQuery(ctx, store.AuditQuery{Contains: "node.ipv6_entry", Limit: 5}); err != nil || len(st2) != 1 || !strings.Contains(st2[0].Params, v6) {
		t.Errorf("the stored audit row: %+v %v", st2, err)
	}

	// MCP works as before for a token without the permission: its views never carried an address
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
	for _, secret := range []string{adSecret, allowedSecret} {
		s := conn(secret)
		for tool, args := range map[string]map[string]any{"node_get": {"node": "de1"}, "nodes_get": {}, "fleet_status": {}, "profile_get": {"profile_id": prf.Profile.ID}} {
			r, err := s.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
			if err != nil || r.IsError {
				t.Errorf("%s: %v %+v", tool, err, r)
				continue
			}
			var sb strings.Builder
			for _, c := range r.Content {
				if tc, ok := c.(*sdk.TextContent); ok {
					sb.WriteString(tc.Text)
				}
			}
			if !strings.Contains(sb.String(), "de1") && tool != "fleet_status" && tool != "profile_get" {
				t.Errorf("%s returned no node: %s", tool, sb.String())
			}
			for _, s := range []string{host, v6, pin} {
				if secret == adSecret && strings.Contains(sb.String(), s) { // the allowed token may see the server name that is the node's address
					t.Errorf("%s returned %q", tool, s)
				}
			}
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
