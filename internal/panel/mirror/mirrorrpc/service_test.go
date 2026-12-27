//go:build !js

package mirrorrpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	submirrorv1 "github.com/mistgate/mistgate/gen/mistgate/submirror/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

type rig struct {
	t       *testing.T
	ctx     context.Context
	st      *store.Store
	c       mirror.Admin
	specs   []plugin.InboundSpec
	base    string
	dnsOK   bool
	stepErr error
	changed int
	logs    strings.Builder
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &rig{t: t, st: st, base: "https://panel.example.com/s3cret", dnsOK: true,
		ctx: auth.WithAdmin(t.Context(), store.Admin{ID: "adm_1", Role: store.RoleOwner})}
	r.c = mirror.Admin{
		Store: st, StepUp: func(context.Context) error { return r.stepErr }, Base: func() string { return r.base },
		OwnHosts: func(ctx context.Context) ([]string, error) { // as access.Service.OwnHosts, the mirrors included
			own := []string{"203.0.113.1", "panel.example.com"}
			rows, err := st.SubMirrors(ctx)
			for _, m := range rows {
				own = append(own, m.Name)
			}
			return own, err
		},
		Specs: func(context.Context, string) ([]plugin.InboundSpec, error) { return r.specs, nil },
		Live: func(ctx context.Context) ([]store.NodeLiveRow, error) {
			return st.NodeLive(ctx, time.Now(), "", false)
		},
		CheckDNS: func(context.Context, store.NodeRow, string) (bool, []string, []string, error) {
			return r.dnsOK, []string{"198.51.100.9"}, []string{"203.0.113.1"}, nil
		},
		Changed: func() { r.changed++ }, Now: time.Now, Log: slog.New(slog.NewTextHandler(&r.logs, nil)),
	}
	r.node("nod_a", "a", agentcap.SubMirror+" "+agentcap.SubMirrorServe)
	r.node("nod_b", "b", agentcap.SubMirror+" "+agentcap.SubMirrorServe)
	r.node("nod_old", "old", agentcap.SubMirror)
	return r
}

func (r *rig) exec(query string, args ...any) {
	r.t.Helper()
	if _, err := r.st.W.ExecContext(r.ctx, query, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) node(id, name, caps string) {
	r.t.Helper()
	r.exec(`INSERT INTO node (id, name, address, state, agent_caps, created_at) VALUES (?, ?, '203.0.113.1', 'active', ?, 1)`, id, name, caps)
}

func (r *rig) set(node, name string, skipDNS bool) (*submirrorv1.SubscriptionMirror, error) {
	out, err := rpc{r.c}.SetSubscriptionMirror(r.ctx, connect.NewRequest(&submirrorv1.SetSubscriptionMirrorRequest{NodeId: node, Name: name, SkipDns: skipDNS}))
	if err != nil {
		return nil, err
	}
	return out.Msg.Mirror, nil
}

func (r *rig) list(ctx context.Context) []*submirrorv1.SubscriptionMirror {
	r.t.Helper()
	out, err := rpc{r.c}.ListSubscriptionMirrors(ctx, connect.NewRequest(&submirrorv1.ListSubscriptionMirrorsRequest{}))
	if err != nil || out.Msg.Max != store.MaxSubMirrors {
		r.t.Fatalf("list = %v, %v", out, err)
	}
	return out.Msg.Mirrors
}

func refused(t *testing.T, err error, want string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Message() != want {
		t.Fatalf("error %v, want %s", err, want)
	}
}

func TestSetListRemove(t *testing.T) {
	r := newRig(t)
	m, err := r.set("nod_a", " M1.Example.com. ", false)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "m1.example.com" || m.NodeName != "a" || m.Url != "https://m1.example.com/s3cret/" || !m.AgentSupported || m.NodeOnline ||
		m.Status != nil || m.CreatedUnix == 0 || r.changed != 1 {
		t.Fatalf("mirror = %v, nodes told %d times", m, r.changed)
	}
	for i := range 2 { // the name it has already is not taken
		if _, err := r.set("nod_a", "m2.example.com", false); err != nil || r.changed != 2+i {
			t.Fatalf("rename: %v, nodes told %d times", err, r.changed)
		}
	}
	_, err = r.set("nod_b", "m2.example.com", false)
	refused(t, err, "sub_mirror_name_taken")

	// What the node says reaches the screen as codes.
	r.exec(`INSERT INTO sub_mirror_record (mirror_id, device, format, seq, issued_at, expires_at, user_id, token_hash, hwid_hash, content_hash, record)
		VALUES (zeroblob(32), zeroblob(16), 1, 5, 1, 2, 'u', x'01', NULL, x'01', x'01')`)
	r.exec(`UPDATE sub_mirror SET status_at = 1000, status_json = '{"error":"<b>x</b>","certError":"a b","haveSeq":"4","served":"3","later":1}'`)
	if s := r.list(r.ctx)[0].Status; s.GetError() != "unknown" || s.CertError != "failed" || s.Synced || s.Served != 3 || s.ReportedUnix != 1000 {
		t.Fatalf("status = %v", s)
	}
	r.exec(`UPDATE sub_mirror SET status_json = '{"error":"front_down","certError":"rateLimited","haveSeq":"5"}'`)
	if s := r.list(r.ctx)[0].Status; s.GetError() != "front_down" || s.CertError != "rateLimited" || !s.Synced {
		t.Fatalf("status = %v", s)
	}

	remove := func() error {
		_, err := rpc{r.c}.RemoveSubscriptionMirror(r.ctx, connect.NewRequest(&submirrorv1.RemoveSubscriptionMirrorRequest{NodeId: "nod_a"}))
		return err
	}
	if err := remove(); err != nil || r.changed != 4 || len(r.list(r.ctx)) != 0 {
		t.Fatalf("remove: %v, nodes told %d times", err, r.changed)
	}
	if err := remove(); err != nil || r.changed != 4 {
		t.Fatalf("remove again: %v, nodes told %d times", err, r.changed)
	}

	rows, err := r.st.ListAuditQuery(r.ctx, store.AuditQuery{Actions: []string{"mirror.set", "mirror.remove"}, Limit: 10})
	if err != nil || len(rows) != 3 { // the same name once more is no change
		t.Fatalf("audit = %v, %v", rows, err)
	}
	for _, row := range rows {
		if row.Actor != "adm_1" || !strings.Contains(row.Params, "nod_a") || strings.Contains(row.Params, "s3cret") {
			t.Errorf("audit row %+v", row)
		}
	}
	// the journal tells a mirror that was turned on from one that got another name
	was := func(row store.AuditRow) string {
		var p map[string]string
		if err := json.Unmarshal([]byte(row.Params), &p); err != nil {
			t.Fatal(err)
		}
		return p["name"] + " was " + p["was"]
	}
	if first, renamed := was(rows[2]), was(rows[1]); first != "m1.example.com was " || renamed != "m2.example.com was m1.example.com" {
		t.Errorf("audit: %q, then %q", first, renamed)
	}
	if strings.Contains(r.logs.String(), "s3cret") {
		t.Errorf("the secret path is in the log: %s", r.logs.String())
	}
}

// Another owner renames the mirror while the names are checked: the journal has what this save changed, not what it had read before.
func TestAuditNamesWhatTheSaveChanged(t *testing.T) {
	r := newRig(t)
	if _, err := r.set("nod_a", "m1.example.com", false); err != nil {
		t.Fatal(err)
	}
	r.c.CheckDNS = func(ctx context.Context, n store.NodeRow, _ string) (bool, []string, []string, error) {
		return true, nil, nil, r.st.SetSubMirror(ctx, n.ID, "m2.example.com", time.Now())
	}
	if _, err := r.set("nod_a", "m1.example.com", false); err != nil {
		t.Fatal(err)
	}
	rows, err := r.st.ListAuditQuery(r.ctx, store.AuditQuery{Actions: []string{"mirror.set"}, Limit: 10})
	if err != nil || len(rows) != 2 || !strings.Contains(rows[0].Params, `"was":"m2.example.com"`) {
		t.Fatalf("audit = %+v, %v", rows, err)
	}
}

// No token is told the address, whatever the policy lets it call.
func TestURLIsForTheSignedInOwner(t *testing.T) {
	r := newRig(t)
	if _, err := r.set("nod_a", "m1.example.com", false); err != nil {
		t.Fatal(err)
	}
	if got := r.list(auth.WithAdmin(t.Context(), store.Admin{ID: "mcp:tok_1", Role: store.RoleOwner})); got[0].Url != "" || got[0].Name == "" {
		t.Fatalf("a token was told %v", got)
	}
}

func TestSetRefusals(t *testing.T) {
	r := newRig(t)
	tcp := plugin.Listen{Network: "tcp", Port: 443}
	for name, tc := range map[string]struct {
		node, host string
		prepare    func()
		want       string
	}{
		"an address":        {"nod_a", "203.0.113.7", nil, "sub_mirror_name_invalid"},
		"the panel's name":  {"nod_a", "panel.example.com", nil, "sub_mirror_name_taken"},
		"an old agent":      {"nod_old", "m1.example.com", nil, "sub_mirror_node_unfit: reason=agent_too_old"},
		"no public address": {"nod_a", "m1.example.com", func() { r.base = "" }, "sub_mirror_no_public_address"},
		"another way":       {"nod_a", "m1.example.com", func() { r.dnsOK = false }, "sub_mirror_dns_mismatch: expected=203.0.113.1&found=198.51.100.9"},
		"port 443": {"nod_a", "m1.example.com", func() { r.specs = []plugin.InboundSpec{{ID: "inb_1", Protocol: "socks", Listen: tcp}} },
			"sub_mirror_node_unfit: reason=port_443_unshareable"},
	} {
		r.base, r.dnsOK, r.specs = "https://panel.example.com/s3cret", true, nil
		if tc.prepare != nil {
			tc.prepare()
		}
		t.Run(name, func(t *testing.T) {
			_, err := r.set(tc.node, tc.host, false)
			refused(t, err, tc.want)
		})
	}
	r.base, r.dnsOK, r.specs = "https://panel.example.com/s3cret", false, nil
	r.stepErr = connect.NewError(connect.CodePermissionDenied, errors.New("step_up"))
	_, err := r.set("nod_a", "m1.example.com", true)
	refused(t, err, "step_up")
	_, err = rpc{r.c}.RemoveSubscriptionMirror(r.ctx, connect.NewRequest(&submirrorv1.RemoveSubscriptionMirrorRequest{NodeId: "nod_a"}))
	refused(t, err, "step_up")
	if len(r.list(r.ctx)) != 0 || r.changed != 0 {
		t.Fatal("a refusal changed something")
	}
	r.stepErr = nil
	if _, err := r.set("nod_a", "m1.example.com", true); err != nil {
		t.Fatalf("the owner knows better than DNS: %v", err)
	}
	live := r.c.Live
	r.c.Live = func(context.Context) ([]store.NodeLiveRow, error) { return nil, errors.New("database") }
	if m, err := r.set("nod_a", "m3.example.com", true); err != nil || m != nil || r.changed != 2 {
		t.Fatalf("saved, but not read back: %v, %v, nodes told %d times", m, err, r.changed)
	}
	r.c.Live = live
	if m := r.list(r.ctx); len(m) != 1 || m[0].Name != "m3.example.com" {
		t.Fatalf("mirrors = %v", m)
	}
	r.exec(`UPDATE node SET state = 'retired' WHERE id = 'nod_b'`)
	_, err = r.set("nod_b", "m9.example.com", true)
	refused(t, err, "sub_mirror_node_unfit: reason=retired")

	r.node("nod_c", "c", agentcap.SubMirror+" "+agentcap.SubMirrorServe)
	if err := r.st.Access().CreateProfile(r.ctx, store.AccessProfile{ID: "prf_1", Protocol: "trusttunnel", Name: "TCP", SettingsJSON: `{}`, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := r.st.Access().CreateInbound(r.ctx, store.AccessInbound{ID: "inb_1", ProfileID: "prf_1", NodeID: "nod_a", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	r.exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, enabled, created_at, updated_at) VALUES ('rly_1', 'inb_1', 'nod_c', 'tcp', 443, 1, 1, 1)`)
	_, err = r.set("nod_c", "m9.example.com", true)
	refused(t, err, "sub_mirror_node_unfit: reason="+plugin.SubHostRelayConflict)
}

// The routers' gate has its domain to itself: a mirror's name is not it, under it or over it.
func TestSetRefusesTheGateDomain(t *testing.T) {
	r := newRig(t)
	if err := r.st.SetRouterGate(r.ctx, "nod_b", "r.example.net", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"r.example.net", "m.r.example.net", "example.net"} {
		_, err := r.set("nod_a", name, true)
		refused(t, err, "sub_mirror_name_taken")
	}
	if _, err := r.set("nod_a", "xr.example.net", true); err != nil {
		t.Fatal(err)
	}
}

// What the wizard warns of: one service that had TCP 443 alone, and strangers who would see the mirror's site.
func TestCheck(t *testing.T) {
	tcp := plugin.Listen{Network: "tcp", Port: 443}
	vless := plugin.InboundSpec{ID: "inb_v", Protocol: "vless", Listen: tcp, TLS: plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: "de1.example.com"}, Settings: []byte(`{"security":"tls"}`)}
	other := plugin.InboundSpec{ID: "inb_m", Protocol: "mtproto", Listen: tcp, Settings: []byte(`{"domains":["mt.example.com"],"fallback":"site"}`)}
	host := &plugin.SubHostRole{Names: []string{"sub.example.com"}, Path: "/x", SiteName: "site.example.com"}
	for name, tc := range map[string]struct {
		specs []plugin.InboundSpec
		host  *plugin.SubHostRole
		want  fitness
	}{
		"an empty port":            {nil, nil, fitness{}},
		"one service with a site":  {[]plugin.InboundSpec{vless}, nil, fitness{takesOver: true}},
		"two services":             {[]plugin.InboundSpec{vless, other}, nil, fitness{}},
		"someone else's site":      {[]plugin.InboundSpec{other}, nil, fitness{takesOver: true, strangers: true}},
		"a host shares it already": {[]plugin.InboundSpec{other}, host, fitness{}},
	} {
		if got := portFitness("m1.example.com", tc.specs, tc.host); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}

	r := newRig(t)
	r.specs = []plugin.InboundSpec{other}
	check := func(node, name string) *submirrorv1.CheckSubscriptionMirrorResponse {
		t.Helper()
		out, err := rpc{r.c}.CheckSubscriptionMirror(r.ctx, connect.NewRequest(&submirrorv1.CheckSubscriptionMirrorRequest{NodeId: node, Name: name}))
		if err != nil {
			t.Fatal(err)
		}
		return out.Msg
	}
	if got := check("nod_a", "m1.example.com"); got.Unfit != "" || !got.DnsChecked || !got.DnsMatches || !slices.Equal(got.DnsExpected, []string{"203.0.113.1"}) ||
		!got.TakesOverPort || !got.StrangersSeeMirror {
		t.Fatalf("check = %v", got)
	}
	if got := check("nod_a", "panel.example.com"); got.Unfit != "name_taken" || got.TakesOverPort {
		t.Fatalf("the panel's name = %v", got)
	}
	if _, err := r.set("nod_a", "m1.example.com", false); err != nil {
		t.Fatal(err)
	}
	if got := check("nod_a", "m2.example.com"); got.TakesOverPort || got.Unfit != "" {
		t.Fatalf("a mirror's new name = %v", got)
	}
	if got := check("nod_b", "m1.example.com"); got.Unfit != "name_taken" {
		t.Fatalf("another mirror's name = %v", got)
	}
	r.c.CheckDNS = nil
	if got := check("nod_a", "m2.example.com"); got.DnsChecked || got.DnsMatches {
		t.Fatalf("an edition without look-ups = %v", got)
	}
}
