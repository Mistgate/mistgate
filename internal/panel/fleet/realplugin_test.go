package fleet

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The desired state of a node built through the real Hysteria2 plugin: profile secrets split the way the
// access module stores them come back merged, credentials carry the plugin's verifier.
func TestDesiredStateWithHysteria2Plugin(t *testing.T) {
	e := newEnvWith(t, builtin.Registry())
	a := e.enroll("de1")
	hy2, ok := e.f.reg.Get("hysteria2")
	if !ok {
		t.Fatal("hysteria2 is not registered")
	}
	settings, err := hy2.DefaultSettings()
	if err != nil {
		t.Fatal(err)
	}
	ptrs, err := protocols.FlaggedPointers(hy2.SettingsSchema(), "x-secret")
	if err != nil {
		t.Fatal(err)
	}
	pub, secrets, err := protocols.SplitSecrets(settings, ptrs)
	if err != nil || len(secrets) == 0 {
		t.Fatalf("split secrets: %v %v", secrets, err)
	}
	if strings.Contains(string(pub), secrets[ptrs[0]]) {
		t.Fatal("the public settings still hold the secret")
	}
	raw, _ := json.Marshal(secrets)

	now := time.Now().Unix()
	e.exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_1', 'g1', ?)`, now)
	e.exec(`INSERT INTO profile (id, protocol, name, settings_json, secrets_enc, version, created_at, updated_at) VALUES ('prf_h', 'hysteria2', 'hy', ?, ?, 1, ?, ?)`,
		string(pub), e.v.Seal(raw, "prf_h"), now, now)
	e.exec(`INSERT INTO user_group_profile (group_id, profile_id) VALUES ('grp_1', 'prf_h')`)
	e.exec(`INSERT INTO inbound (id, profile_id, node_id, spec_version, created_at, updated_at) VALUES ('inb_h', 'prf_h', ?, 1, ?, ?)`, a.nodeID, now, now)
	e.exec(`INSERT INTO user (id, name, group_id, status, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_u', 'u', 'grp_1', 'active', ?, ?, x'00', ?)`, now, sha("u"), now)
	e.exec(`INSERT INTO device (id, user_id, first_seen_at, last_seen_at, created_at) VALUES ('dev_u', 'usr_u', ?, ?, ?)`, now, now, now)
	issued, err := hy2.IssueCredential(protocols.IssueInput{UserID: "usr_u", DeviceID: "dev_u"})
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at) VALUES ('crd_u', 'dev_u', 'usr_u', 'hysteria2', x'00', ?, ?)`,
		string(issued.NodeData), now)

	c := a.open()
	c.send(0, hello("inst1", 0, ""))
	ds := c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetDesiredState() != nil }).GetDesiredState()
	if len(ds.Inbounds) != 1 {
		t.Fatalf("desired state %v", ds)
	}
	in := ds.Inbounds[0]
	if in.InboundId != "inb_h" || in.Spec.Protocol != "hysteria2" || in.Spec.Listen.Network != "udp" || in.Spec.Listen.Port == 0 || in.Spec.Tls.ServerName != "de1.example.com" {
		t.Errorf("spec %v", in.Spec)
	}
	for _, s := range secrets {
		if !strings.Contains(in.Spec.SettingsJson, s) {
			t.Errorf("secret %q is missing from the node settings %s", s, in.Spec.SettingsJson)
		}
	}
	if len(in.Creds) != 1 || in.Creds[0].CredId != "crd_u" || in.Creds[0].DataJson != string(issued.NodeData) {
		t.Errorf("credentials %v", in.Creds)
	}
	m := newModel()
	m.apply(ds)
	if m.hash() != ds.StateHash {
		t.Error("state hash of the real-plugin state")
	}
}

// The node's address is the endpoint in every issued AmneziaWG config (.conf, vpn://): changing it marks the configs of
// the node's per-device profiles stale, as a port change does. A profile the subscription carries, and an address that
// stays the same, leave them alone.
func TestAddressChangeMarksAWGKeysStale(t *testing.T) {
	e := newEnvWith(t, builtin.Registry())
	id, _, _ := e.createEnrollment("de1", "de1.example.com")
	now := time.Now().Unix()
	for _, p := range []string{"awg", "hysteria2"} {
		e.exec(`INSERT INTO profile (id, protocol, name, settings_json, version, created_at, updated_at) VALUES (?, ?, ?, '{}', 1, ?, ?)`, "prf_"+p, p, p, now, now)
		e.exec(`INSERT INTO inbound (id, profile_id, node_id, spec_version, created_at, updated_at) VALUES (?, ?, ?, 1, ?, ?)`, "inb_"+p, "prf_"+p, id, now, now)
	}
	epoch := func(profile string) (n int) {
		if err := e.st.R.QueryRowContext(e.ctx, `SELECT critical_epoch FROM profile WHERE id = ?`, profile).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	owner := auth.WithAdmin(e.ctx, store.Admin{ID: "adm_1", Role: store.RoleOwner}) // moving a node is the owner's call
	setAddress := func(addr string) {
		if _, err := (nodeService{e.f}).UpdateNode(owner, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: id, Address: &addr})); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(`UPDATE profile SET settings_json = '{"version":"wg"}'`)
	n, err := (nodeService{e.f}).GetNode(owner, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: id}))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range n.Msg.Inbounds { // the node's page tells plain WireGuard from AmneziaWG
		if want := map[string]string{"awg": "wg"}[in.Protocol]; in.AwgVersion != want {
			t.Errorf("%s: awg_version = %q, want %q", in.Protocol, in.AwgVersion, want)
		}
	}
	setAddress("de1.example.com")
	if a, h := epoch("prf_awg"), epoch("prf_hysteria2"); a != 0 || h != 0 {
		t.Errorf("the same address: epochs awg %d hysteria2 %d, want 0 0", a, h)
	}
	setAddress("203.0.113.7")
	if a, h := epoch("prf_awg"), epoch("prf_hysteria2"); a != 1 || h != 0 {
		t.Errorf("a new address: epochs awg %d hysteria2 %d, want 1 0", a, h)
	}
}

// The address is where every subscription sends people and what the panel's health checks dial: only the owner moves
// it. UpdateNode stays open to helpers for the rest, and the same address sent back is not a move.
func TestAddressChangeIsOwnerOnly(t *testing.T) {
	e := newEnvWith(t, builtin.Registry())
	id, _, _ := e.createEnrollment("de1", "de1.example.com")
	service := nodeService{e.f}
	update := func(ctx context.Context, r *adminv1.UpdateNodeRequest) error {
		r.NodeId = id
		_, err := service.UpdateNode(ctx, connect.NewRequest(r))
		return err
	}
	address := func() string {
		t.Helper()
		n, err := e.st.Node(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return n.Address
	}
	as := func(role string) context.Context {
		return auth.WithAdmin(e.ctx, store.Admin{ID: "adm_1", Role: role})
	}
	for _, ctx := range []context.Context{as(store.RoleHelper), as(store.RoleReadonly), as(""), e.ctx} {
		if err := update(ctx, &adminv1.UpdateNodeRequest{Address: ptr("127.0.0.1")}); code(err) != connect.CodePermissionDenied {
			t.Fatalf("a non-owner moved the node: %v", err)
		}
		// a refused move refuses the whole call: the notes sent with it are not saved either
		if err := update(ctx, &adminv1.UpdateNodeRequest{Address: ptr("203.0.113.9"), Notes: ptr("moved")}); code(err) != connect.CodePermissionDenied {
			t.Fatalf("a non-owner moved the node along with notes: %v", err)
		}
	}
	if got := address(); got != "de1.example.com" {
		t.Fatalf("a refused call changed the address to %q", got)
	}
	if n, _ := e.st.Node(e.ctx, id); n.Notes != "" {
		t.Fatalf("a refused call saved notes %q", n.Notes)
	}
	helper := as(store.RoleHelper)
	if err := update(helper, &adminv1.UpdateNodeRequest{Address: ptr("de1.example.com"), Notes: ptr("hoster blocks udp")}); err != nil {
		t.Fatalf("a helper sent the same address back with notes: %v", err)
	}
	if err := update(helper, &adminv1.UpdateNodeRequest{Notes: ptr("hoster blocks udp")}); err != nil {
		t.Fatalf("a helper edits notes: %v", err)
	}
	if err := update(as(store.RoleOwner), &adminv1.UpdateNodeRequest{Address: ptr("203.0.113.7")}); err != nil {
		t.Fatalf("the owner moved the node: %v", err)
	}
	if got := address(); got != "203.0.113.7" {
		t.Fatalf("address after the owner's move: %q", got)
	}
	// A node that does not exist is not found, for anyone.
	if _, err := service.UpdateNode(helper, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: "nod_missing", Address: ptr("203.0.113.8")})); code(err) != connect.CodeNotFound {
		t.Fatalf("a missing node: %v", err)
	}
}
