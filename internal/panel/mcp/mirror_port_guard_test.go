//go:build !js

package mcp

import (
	"cmp"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The MCP tools that can take TCP 443 from a subscription mirror, against the panel's own profile service: the plan is refused, and so
// is the apply of a plan made before the node became a mirror.
func TestMirrorKeepsPort443FromTools(t *testing.T) {
	ctx := context.Background()
	const foreign = `{"reality":{"target":"www.example.org:443"}}`
	site := map[string]any{"target_kind": "site", "target": "www.example.org:443"}
	for name, tc := range map[string]struct {
		tool, settings string // of the profile that is on the node at port
		port           uint16
		hy2Behind      bool // the site of a Hysteria2 server waits behind the TCP server on 443
		reason         string
		args           func(inbound, onNode, elsewhere string) map[string]any
	}{
		"port": {tool: "node_update", settings: foreign, port: 8443,
			args: func(inbound, _, _ string) map[string]any { return portArgs(inbound, 443) }},
		"target": {tool: "node_update", settings: `{}`, port: 443, args: func(inbound, _, _ string) map[string]any {
			return map[string]any{"node": nodeA, "reality_target": []any{map[string]any{"inbound_id": inbound, "target": "www.example.org:443"}}}
		}},
		"settings": {tool: "profile_update", settings: `{}`, port: 443, args: func(_, onNode, _ string) map[string]any {
			return map[string]any{"profile_id": onNode, "settings_patch": map[string]any{"reality": site}}
		}},
		"deploy": {tool: "profile_deploy", settings: `{}`, port: 8443, args: func(_, _, elsewhere string) map[string]any {
			return map[string]any{"profile_id": elsewhere, "add_node_ids": []any{nodeA}}
		}},
		"create": {tool: "profile_create", settings: `{}`, port: 8443, args: func(string, string, string) map[string]any {
			return map[string]any{"protocol": "vless", "name": "new", "node_ids": []any{nodeA}, "settings": map[string]any{"reality": site}}
		}},
		"removal": {tool: "profile_deploy", settings: `{}`, port: 443, hy2Behind: true, reason: plugin.SubHostHysteria2Site, args: func(_, onNode, _ string) map[string]any {
			return map[string]any{"profile_id": onNode, "remove_node_ids": []any{nodeA}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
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
			now := time.Unix(1790841600, 0)
			if _, err := st.CreateEnrollment(ctx, &store.NodeRow{ID: nodeA, Name: "de1", Address: "de1.example.com"}, "", []byte("de1"), "test", now, now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, err := st.W.ExecContext(ctx, `UPDATE node SET state = 'active' WHERE id = ?`, nodeA); err != nil {
				t.Fatal(err)
			}
			profile := func(protocol, name, settings string) string {
				t.Helper()
				r, err := acc.CreateProfile(ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: protocol, Name: name, SettingsJson: settings}))
				if err != nil {
					t.Fatal(err)
				}
				return r.Msg.Profile.Id
			}
			onNode, elsewhere := profile("vless", "on the node", tc.settings), profile("vless", "elsewhere", foreign)
			on := func(profileID string, port uint16) string {
				t.Helper()
				r, err := acc.CreateInbound(ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: profileID, NodeId: nodeA, PortOverride: uint32(port)}))
				if err != nil {
					t.Fatal(err)
				}
				return r.Msg.Inbound.Id
			}
			inbound := on(onNode, tc.port)
			if tc.hy2Behind {
				on(profile("hysteria2", "hy2", ""), 0)
			}
			e := newTestEnv(t, func(w *world) {
				w.realProfiles, w.reality, w.realityInbound, w.inboundPorts[inbound] = acc, true, inbound, uint32(tc.port)
			})
			_, secret := e.token(ProfileAdmin)
			s := e.session(secret)
			state := func() (rows string) {
				t.Helper()
				if err := st.R.QueryRowContext(ctx, `SELECT (SELECT count(*) || ':' || sum(port_override) || ':' || group_concat(reality_target_override) FROM inbound) || (SELECT count(*) || ':' || sum(version) FROM profile)`).Scan(&rows); err != nil {
					t.Fatal(err)
				}
				return rows
			}

			before := state()
			p := planOf(t, s, tc.tool, tc.args(inbound, onNode, elsewhere))
			approvePlan(t, e, p)
			if err := st.SetSubMirror(ctx, nodeA, "m1.example.com", now); err != nil {
				t.Fatal(err)
			}
			if got := applyError(t, s, tc.tool, p.ConfirmToken); !strings.Contains(got, "sub_mirror_inbound_unfit") {
				t.Errorf("apply: %s", got)
			}
			// what the owner's words are made of
			reason := cmp.Or(tc.reason, plugin.SubHostRealityForeign)
			if out := storedPlan(t, e, p.PlanID); out.OutcomeCode != "sub_mirror_inbound_unfit" || !strings.Contains(out.OutcomeParams, `"node":"de1"`) || !strings.Contains(out.OutcomeParams, `"reason":"`+reason+`"`) {
				t.Errorf("outcome: %s %s", out.OutcomeCode, out.OutcomeParams)
			}
			want := "sub_mirror_inbound_unfit: node=de1&reason=" + reason
			if got := mustFail(t, s, tc.tool+"_plan", tc.args(inbound, onNode, elsewhere)); !strings.Contains(got, want) {
				t.Errorf("plan: %s", got)
			}
			if after := state(); after != before {
				t.Errorf("a refused change was written: %s, was %s", after, before)
			}
		})
	}
}
