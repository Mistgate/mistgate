//go:build !js

package mcp

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// Plain WireGuard through the profile tools against the panel's own profile service: the plan of a new profile says it is
// visible to filters, and no plan turns a profile from or into it.
func TestWireGuardProfilePlans(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	acc, err := access.New(st, v, builtin.Registry(), nil, nil, access.Config{})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(w *world) { w.realProfiles = acc })
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)

	p := planOf(t, s, "profile_create", map[string]any{"protocol": "awg", "name": "router", "settings": map[string]any{"version": "wg"}})
	if f := factOf(t, p, "warnings"); f.Value != "wg_visible" {
		t.Errorf("warnings = %+v", f)
	}
	if f := factOf(t, p, "profile_summary"); !strings.Contains(f.Value, "WireGuard") {
		t.Errorf("summary = %+v", f)
	}

	// A refused setting comes back in words that name WireGuard, never an AmneziaWG version.
	refused := mustFail(t, s, "profile_create_plan", map[string]any{"protocol": "awg", "name": "junk", "settings": map[string]any{"version": "wg", "obfuscation": map[string]any{"jc": 4}}})
	if !strings.Contains(refused, "plain WireGuard has no obfuscation: clear this setting") || strings.Contains(refused, "AmneziaWG 2.0") {
		t.Errorf("refused = %s", refused)
	}

	for name, c := range map[string]struct{ settings, to string }{
		"made": {`{"version":"wg"}`, "3.1"},
		"amn":  {"", "wg"},
	} {
		created, err := acc.CreateProfile(ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "awg", Name: name, SettingsJson: c.settings}))
		if err != nil {
			t.Fatal(err)
		}
		out := mustFail(t, s, "profile_update_plan", map[string]any{"profile_id": created.Msg.Profile.Id, "settings_patch": map[string]any{"version": c.to}})
		if !strings.Contains(out, "cannot be turned into each other") {
			t.Errorf("%s to %s: %s", name, c.to, out)
		}
	}
}
