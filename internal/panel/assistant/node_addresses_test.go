//go:build !js

package assistant

import (
	"context"
	"crypto/sha256"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	adminv1connect "github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The assistant's panel-wide node-address permission is set only by the signed-in owner with a fresh step-up (never by a
// token), is audited, and GetAssistantSettings reports the current value.
func TestSetAssistantNodeAddresses(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := context.Background()
	authService, err := auth.New(f.st, auth.Config{RPID: "example.com", Origins: []string{"https://example.com"}, Vault: f.vault}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.service.auth = authService
	_, handler := f.service.Handler()
	server := httptest.NewServer(authService.RequireSession(handler))
	defer server.Close()
	client := adminv1connect.NewAssistantServiceClient(server.Client(), server.URL)

	now := time.Now()
	newSession := func(created time.Time) string {
		t.Helper()
		cookie := auth.NewTokenSecret()
		sum := sha256.Sum256([]byte(cookie))
		if err := f.st.CreateSession(ctx, store.Session{TokenHash: sum[:], AdminID: f.admin.ID,
			CreatedAt: created, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
		return cookie
	}
	freshCookie := newSession(now)
	staleCookie := newSession(now.Add(-time.Hour))
	settings := func(cookie string) (*adminv1.AssistantSettings, error) {
		t.Helper()
		req := connect.NewRequest(&adminv1.GetAssistantSettingsRequest{})
		req.Header().Set("Cookie", auth.CookieName+"="+cookie)
		resp, err := client.GetAssistantSettings(ctx, req)
		if err != nil {
			return nil, err
		}
		return resp.Msg.Settings, nil
	}
	set := func(allow bool, header, value string) (*adminv1.SetAssistantNodeAddressesResponse, error) {
		t.Helper()
		req := connect.NewRequest(&adminv1.SetAssistantNodeAddressesRequest{Allow: allow})
		req.Header().Set(header, value)
		resp, err := client.SetAssistantNodeAddresses(ctx, req)
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	if s, err := settings(freshCookie); err != nil || s.NodeAddresses {
		t.Fatalf("settings default: %+v %v", s, err)
	}

	// a token cannot set it
	secret := auth.NewTokenSecret()
	sum := sha256.Sum256([]byte(secret))
	if err := f.st.CreateAPIToken(ctx, store.APIToken{ID: store.NewID("tok_"), Name: "agent", Profile: store.ProfileAdmin,
		Hint: secret[len(secret)-4:], RatePerMin: 120, CreatedBy: f.admin.ID, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, sum[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := set(true, "Authorization", "Bearer "+secret); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("a token sets assistant node addresses: %v", err)
	}
	if v, err := f.st.Setting(ctx, store.SettingAssistantNodeAddresses); err == nil && v == "1" {
		t.Fatalf("a token changed the setting: %q", v)
	}

	// the stale owner session cannot set it either
	if _, err := set(true, "Cookie", auth.CookieName+"="+staleCookie); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("without a fresh step-up: %v", err)
	}

	updated, err := set(true, "Cookie", auth.CookieName+"="+freshCookie)
	if err != nil || !updated.NodeAddresses {
		t.Fatalf("allow node addresses: %+v %v", updated, err)
	}
	if s, err := settings(freshCookie); err != nil || !s.NodeAddresses {
		t.Fatalf("settings after allowing: %+v %v", s, err)
	}
	if v, err := f.st.Setting(ctx, store.SettingAssistantNodeAddresses); err != nil || v != "1" {
		t.Fatalf("stored setting: %q %v", v, err)
	}
	audit, err := f.st.ListAuditQuery(ctx, store.AuditQuery{Actions: []string{"assistant_node_addresses"}, Limit: 5})
	if err != nil || len(audit) != 1 || audit[0].Actor != f.admin.ID || audit[0].Result != "ok" || !strings.Contains(audit[0].Params, `"allow":true`) {
		t.Fatalf("audit: %+v %v", audit, err)
	}

	updated, err = set(false, "Cookie", auth.CookieName+"="+freshCookie)
	if err != nil || updated.NodeAddresses {
		t.Fatalf("hide node addresses: %+v %v", updated, err)
	}
	if s, err := settings(freshCookie); err != nil || s.NodeAddresses {
		t.Fatalf("settings after hiding: %+v %v", s, err)
	}
	audit, err = f.st.ListAuditQuery(ctx, store.AuditQuery{Actions: []string{"assistant_node_addresses"}, Limit: 5})
	if err != nil || len(audit) != 2 || !strings.Contains(audit[0].Params, `"allow":false`) {
		t.Fatalf("audit after hiding: %+v %v", audit, err)
	}
}
