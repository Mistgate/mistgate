//go:build !js

package app

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/gen/mistgate/subhost/v1/subhostv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	nodeprovision "github.com/mistgate/mistgate/internal/panel/provision"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

const (
	roleAdminPrefix = "/admin-4f2a/"
	roleSubPrefix   = "/sub-9c1d/"
	roleLinkPrefix  = "/link-7b3e5a9d1c2f4e6a/"
)

// roleConfig is the configuration every role of one edge installation gets: the same database and keys, the same instance.
func roleConfig(t *testing.T, remote *edgeTickRemote) Config {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := make([]byte, vault.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	vlt, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc, err := auth.New(st, auth.Config{RPID: "example.com", Origins: []string{"https://example.com"}, Vault: vlt}, log)
	if err != nil {
		t.Fatal(err)
	}
	return Config{
		Store: st, Vault: vlt, Auth: authSvc, Clock: time.Now, Logger: log,
		Instance: InstanceConfig{
			PublicURL: "https://example.com", AdminPrefix: roleAdminPrefix, RPID: "example.com",
			RPOrigins: []string{"https://example.com"}, AgentSNI: "agent.example.com", SubPrefix: roleSubPrefix, LinkPrefix: roleLinkPrefix,
		},
		DataDir: t.TempDir(), MasterKey: key, Remote: remote,
		AfterResponse: func(work func()) { work() },
		SSHClient:     nodeprovision.NewClient(),
		ProposalAPI:   proposalrpc.Handler,
		UserNotifyAPI: usernotifyrpc.Handler,
		FirewallAPI:   firewallrpc.Handler,
		SubMirrorAPI:  mirrorrpc.Handler,
		RouterGateAPI: routergaterpc.Handler,
	}
}

type edgeRoles struct {
	whole, public, link, jobs, admin, provision *Panel
}

func buildEdgeRoles(t *testing.T) (edgeRoles, *edgeTickRemote) {
	t.Helper()
	remote := &edgeTickRemote{}
	c := roleConfig(t, remote)
	publicConfig := c
	publicConfig.Auth = nil // the public Worker builds no auth service
	var r edgeRoles
	for _, step := range []struct {
		name  string
		build func(Config) (*Panel, error)
		cfg   Config
		into  **Panel
	}{
		{"Build", Build, c, &r.whole},
		{"BuildPublic", BuildPublic, publicConfig, &r.public},
		{"BuildLink", BuildLink, c, &r.link},
		{"BuildJobs", BuildJobs, c, &r.jobs},
		{"BuildAdmin", BuildAdmin, c, &r.admin},
		{"BuildProvision", BuildProvision, c, &r.provision},
	} {
		p, err := step.build(step.cfg)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		*step.into = p
	}
	return r, remote
}

// The edge runs the panel as several Workers, each built by its own function. Build is the whole panel, and it is what the
// VPS runs: every service and every handler of Build must belong to some role, so a service wired into Build and forgotten in
// a role (or the other way round) fails here and not in production.
func TestEdgeRolesCoverBuild(t *testing.T) {
	r, remote := buildEdgeRoles(t)
	roles := map[string]*Panel{"public": r.public, "link": r.link, "jobs": r.jobs, "admin": r.admin, "provision": r.provision}

	// Services: every service Build wires is held by some role.
	whole := reflect.ValueOf(*r.whole)
	for i := 0; i < whole.NumField(); i++ {
		field := whole.Type().Field(i)
		if !field.IsExported() || field.Type.Kind() != reflect.Pointer || whole.Field(i).IsNil() || field.Name == "Server" {
			continue
		}
		held := false
		for _, p := range roles {
			held = held || !reflect.ValueOf(*p).Field(i).IsNil()
		}
		if !held {
			t.Errorf("Panel.%s is wired by Build and by no role", field.Name)
		}
	}

	// Admin handlers: the admin and the Provisioner together serve what Build does, and the Provisioner only installs.
	union := func(pick func(Surface) []string, ps ...*Panel) []string {
		var out []string
		for _, p := range ps {
			for _, s := range pick(p.Surface) {
				if !slices.Contains(out, s) {
					out = append(out, s)
				}
			}
		}
		slices.Sort(out)
		return out
	}
	api := func(s Surface) []string { return s.AdminAPI }
	pages := func(s Surface) []string { return s.AdminPages }
	mounts := func(s Surface) []string { return s.PublicMounts }
	if got, want := union(api, r.admin, r.provision), union(api, r.whole); !slices.Equal(got, want) {
		t.Errorf("admin API of the admin and the Provisioner = %v, Build = %v", got, want)
	}
	if got, want := union(pages, r.admin, r.provision), union(pages, r.whole); !slices.Equal(got, want) {
		t.Errorf("admin pages of the admin and the Provisioner = %v, Build = %v", got, want)
	}
	// The ProposalService is plugged in through Config.ProposalAPI: the roles that serve the admin API have it, the others never.
	for name, p := range map[string]*Panel{"Build": r.whole, "admin": r.admin} {
		if !slices.Contains(p.Surface.AdminAPI, "/mistgate.proposal.v1.ProposalService/") {
			t.Errorf("%s does not serve the ProposalService: %v", name, p.Surface.AdminAPI)
		}
	}
	for name, p := range roles {
		if name != "admin" && slices.Contains(p.Surface.AdminAPI, "/mistgate.proposal.v1.ProposalService/") {
			t.Errorf("role %s serves the ProposalService", name)
		}
	}
	// The UserNotifyService is plugged in the same way (Config.UserNotifyAPI).
	for name, p := range map[string]*Panel{"Build": r.whole, "admin": r.admin} {
		if !slices.Contains(p.Surface.AdminAPI, "/mistgate.usernotify.v1.UserNotifyService/") {
			t.Errorf("%s does not serve the UserNotifyService: %v", name, p.Surface.AdminAPI)
		}
	}
	for name, p := range roles {
		if name != "admin" && slices.Contains(p.Surface.AdminAPI, "/mistgate.usernotify.v1.UserNotifyService/") {
			t.Errorf("role %s serves the UserNotifyService", name)
		}
	}
	// The FirewallService too (Config.FirewallAPI): the admin API alone, so the public Worker does not link its messages.
	for name, p := range map[string]*Panel{"Build": r.whole, "admin": r.admin} {
		if !slices.Contains(p.Surface.AdminAPI, "/mistgate.firewall.v1.FirewallService/") {
			t.Errorf("%s does not serve the FirewallService: %v", name, p.Surface.AdminAPI)
		}
	}
	for name, p := range roles {
		if name != "admin" && slices.Contains(p.Surface.AdminAPI, "/mistgate.firewall.v1.FirewallService/") {
			t.Errorf("role %s serves the FirewallService", name)
		}
	}
	// And the SubscriptionMirrorService (Config.SubMirrorAPI).
	for name, p := range map[string]*Panel{"Build": r.whole, "admin": r.admin} {
		if !slices.Contains(p.Surface.AdminAPI, "/mistgate.submirror.v1.SubscriptionMirrorService/") {
			t.Errorf("%s does not serve the SubscriptionMirrorService: %v", name, p.Surface.AdminAPI)
		}
	}
	for name, p := range roles {
		if name != "admin" && slices.Contains(p.Surface.AdminAPI, "/mistgate.submirror.v1.SubscriptionMirrorService/") {
			t.Errorf("role %s serves the SubscriptionMirrorService", name)
		}
	}
	// And the RouterGateService (Config.RouterGateAPI).
	for name, p := range roles {
		if got := slices.Contains(p.Surface.AdminAPI, "/mistgate.routergate.v1.RouterGateService/"); got != (name == "admin") {
			t.Errorf("role %s serves the RouterGateService: %v", name, got)
		}
	}
	if !slices.Contains(r.whole.Surface.AdminAPI, "/mistgate.routergate.v1.RouterGateService/") {
		t.Errorf("Build does not serve the RouterGateService: %v", r.whole.Surface.AdminAPI)
	}
	if got := union(api, r.provision); len(got) != 1 || got[0] != "/mistgate.admin.v1.ProvisioningService/" {
		t.Errorf("the Provisioner serves %v, want the ProvisioningService alone", got)
	}
	if r.admin.Surface.MCP != r.whole.Surface.MCP || r.admin.Surface.Preview != r.whole.Surface.Preview || !r.admin.Surface.Preview {
		t.Errorf("admin MCP/preview = %v/%v, Build = %v/%v", r.admin.Surface.MCP, r.admin.Surface.Preview, r.whole.Surface.MCP, r.whole.Surface.Preview)
	}

	// The public mount is the public Worker's alone, and the link is the link Worker's alone.
	if got, want := union(mounts, r.public), union(mounts, r.whole); len(want) != 1 || !slices.Equal(got, want) {
		t.Errorf("public mounts of the public role = %v, Build = %v", got, want)
	}
	for name, p := range roles {
		if name != "public" && len(p.Surface.PublicMounts) != 0 {
			t.Errorf("role %s mounts %v: only the public role serves subscriptions", name, p.Surface.PublicMounts)
		}
		if name != "link" && p.Surface.Link != "" {
			t.Errorf("role %s serves the agent link %q: only the link role does", name, p.Surface.Link)
		}
		if name != "admin" && name != "provision" && (len(p.Surface.AdminAPI) != 0 || len(p.Surface.AdminPages) != 0) {
			t.Errorf("role %s serves admin handlers %v %v", name, p.Surface.AdminAPI, p.Surface.AdminPages)
		}
	}
	if r.link.Surface.Link != r.whole.Surface.Link || r.link.Surface.Link == "" {
		t.Errorf("link prefix of the link role = %q, Build = %q", r.link.Surface.Link, r.whole.Surface.Link)
	}

	// The scheduled work: the jobs role runs the whole tick (sweeps, node-down events, the safety-net fan-out).
	now := time.Date(2026, 10, 9, 12, 10, 0, 0, time.UTC)
	addExpiredAlice(t, r.jobs, now)
	nodeID := addSilentNodeA(t, r.jobs, now)
	if err := r.jobs.EdgeTick(context.Background(), now); err != nil {
		t.Fatalf("EdgeTick of the jobs role: %v", err)
	}
	var status string
	if err := r.jobs.Store.R.QueryRowContext(context.Background(), `SELECT status FROM user WHERE name = 'alice'`).Scan(&status); err != nil || status != "expired" {
		t.Errorf("user status after the jobs tick = %q (%v), want expired", status, err)
	}
	assertNodeDownCount(t, r.jobs.Store, nodeID, 1)
	if remote.pokeCount() == 0 {
		t.Error("the jobs tick poked no node")
	}
}

// Every role answers the decoy, the same page as for any unknown path, on the secret paths of the surfaces other Workers
// serve: a request that reaches the wrong Worker learns nothing.
func TestEdgeRolesAnswerTheDecoyOnForeignSurfaces(t *testing.T) {
	r, _ := buildEdgeRoles(t)
	get := func(p *Panel, path string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, "https://example.com"+path, nil)
		rec := httptest.NewRecorder()
		p.Handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	foreign := map[string][]string{
		"admin":     {roleSubPrefix + "any-token", roleSubPrefix + "any-token/json", roleLinkPrefix + "link/nod_x"},
		"public":    {roleAdminPrefix, roleAdminPrefix + "api/mistgate.admin.v1.NodeService/ListNodes", roleLinkPrefix + "link/nod_x"},
		"link":      {roleAdminPrefix, roleSubPrefix + "any-token", roleSubPrefix + "any-token/json"},
		"provision": {roleSubPrefix + "any-token", roleLinkPrefix + "link/nod_x"},
	}
	panels := map[string]*Panel{"admin": r.admin, "public": r.public, "link": r.link, "provision": r.provision}
	for name, paths := range foreign {
		p := panels[name]
		wantCode, wantBody := get(p, "/nothing-here/")
		if wantCode != http.StatusNotFound {
			t.Fatalf("%s: unknown path = %d, want the decoy 404", name, wantCode)
		}
		for _, path := range paths {
			if code, body := get(p, path); code != wantCode || body != wantBody {
				t.Errorf("%s answers %s with %d (%d bytes), want the decoy (%d, %d bytes)", name, path, code, len(body), wantCode, len(wantBody))
			}
		}
	}
}

// A person created through the admin Worker is served by the public Worker, which builds its own access service over the
// same database; no other Worker answers the link.
func TestEdgeSubscriptionIsServedByThePublicRoleAlone(t *testing.T) {
	r, _ := buildEdgeRoles(t)
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: store.RoleOwner, DisplayName: "alice"})
	group, err := r.admin.Access.CreateGroup(ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "family"}))
	if err != nil {
		t.Fatal(err)
	}
	user, err := r.admin.Access.CreateUser(ctx, connect.NewRequest(&adminv1.CreateUserRequest{Name: "bob", GroupId: group.Msg.Group.Id}))
	if err != nil {
		t.Fatal(err)
	}
	link := user.Msg.SubscriptionUrl
	if !strings.HasPrefix(link, "https://example.com"+roleSubPrefix) {
		t.Fatalf("subscription link %q does not start with the subscription prefix", link)
	}
	get := func(p *Panel) (int, string) {
		req := httptest.NewRequest(http.MethodGet, link, nil)
		req.Header.Set("User-Agent", "Happ/2.0")
		rec := httptest.NewRecorder()
		p.Handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, body := get(r.public); code != http.StatusOK {
		t.Fatalf("public role answers the person's link with %d (%d bytes)", code, len(body))
	}
	for name, p := range map[string]*Panel{"admin": r.admin, "link": r.link, "provision": r.provision} {
		if c, _ := get(p); c != http.StatusNotFound {
			t.Errorf("%s role answers the person's link with %d", name, c)
		}
	}
}

// Build and BuildAdmin refuse a Config without the ProposalService (Config.ProposalAPI) the UserNotifyService
// (Config.UserNotifyAPI), the FirewallService (Config.FirewallAPI) or the SubscriptionMirrorService (Config.SubMirrorAPI), so that no role can be built that lacks one; the roles that serve no admin API do not need it.
func TestAdminAPIsAreRequired(t *testing.T) {
	c := roleConfig(t, &edgeTickRemote{})
	c.ProposalAPI = nil
	for name, build := range map[string]func(Config) (*Panel, error){"Build": Build, "BuildAdmin": BuildAdmin} {
		if _, err := build(c); err == nil || !strings.Contains(err.Error(), "ProposalAPI") {
			t.Errorf("%s without ProposalAPI: %v", name, err)
		}
	}
	for name, build := range map[string]func(Config) (*Panel, error){"BuildJobs": BuildJobs, "BuildLink": BuildLink, "BuildProvision": BuildProvision} {
		if _, err := build(c); err != nil {
			t.Errorf("%s needs no ProposalAPI: %v", name, err)
		}
	}
	c = roleConfig(t, &edgeTickRemote{})
	c.UserNotifyAPI = nil
	for name, build := range map[string]func(Config) (*Panel, error){"Build": Build, "BuildAdmin": BuildAdmin} {
		if _, err := build(c); err == nil || !strings.Contains(err.Error(), "UserNotifyAPI") {
			t.Errorf("%s without UserNotifyAPI: %v", name, err)
		}
	}
	c = roleConfig(t, &edgeTickRemote{})
	c.FirewallAPI = nil
	for name, build := range map[string]func(Config) (*Panel, error){"Build": Build, "BuildAdmin": BuildAdmin} {
		if _, err := build(c); err == nil || !strings.Contains(err.Error(), "FirewallAPI") {
			t.Errorf("%s without FirewallAPI: %v", name, err)
		}
	}
	c = roleConfig(t, &edgeTickRemote{})
	c.SubMirrorAPI = nil
	for name, build := range map[string]func(Config) (*Panel, error){"Build": Build, "BuildAdmin": BuildAdmin} {
		if _, err := build(c); err == nil || !strings.Contains(err.Error(), "SubMirrorAPI") {
			t.Errorf("%s without SubMirrorAPI: %v", name, err)
		}
	}
	c = roleConfig(t, &edgeTickRemote{})
	c.RouterGateAPI = nil
	for name, build := range map[string]func(Config) (*Panel, error){"Build": Build, "BuildAdmin": BuildAdmin} {
		if _, err := build(c); err == nil || !strings.Contains(err.Error(), "RouterGateAPI") {
			t.Errorf("%s without RouterGateAPI: %v", name, err)
		}
	}
	c = roleConfig(t, &edgeTickRemote{})
	public := c
	public.Auth = nil
	if _, err := BuildPublic(public); err != nil {
		t.Errorf("BuildPublic needs no ProposalAPI: %v", err)
	}
}

func TestVPSEnrollmentWhileReturningFromSubscriptionHost(t *testing.T) {
	const home = "https://home.example.com:8443"
	for _, tc := range []struct{ name, override, leaving, finished string }{
		{"return link", "", "--link-url wss://home.example.com:8443" + roleLinkPrefix, "--panel home.example.com:8443 --sni agent.example.com"},
		{"direct override", "agent-entry.example.com:9443", "--panel agent-entry.example.com:9443 --sni agent.example.com",
			"--panel agent-entry.example.com:9443 --sni agent.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c := roleConfig(t, &edgeTickRemote{})
			c.Remote, c.PanelAddr = nil, tc.override
			c.Instance.PublicURL, c.Instance.AdminPrefix, c.Instance.AdminListen = "", "/", "127.0.0.1:8081"
			// A home panel restarts mid-return with no original public address.
			if err := c.Store.SetSettings(ctx, map[string]string{
				"sub_host_state": "leaving", "sub_host_domain": "subscriptions.example.com",
				"sub_host_node": "nod_host", "sub_host_path": "host-bridge-path", "sub_host_ready_at": "1790812800",
				"sub_host_public_url": home,
			}); err != nil {
				t.Fatal(err)
			}
			const session = "test-return-enrollment-owner-session"
			now := time.Now()
			if _, err := c.Store.W.ExecContext(ctx, `INSERT INTO admin (id, display_name, role, user_handle, created_at)
				VALUES ('adm_return', 'owner', 'owner', x'0102030405', ?)`, now.Unix()); err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(session))
			if err := c.Store.CreateSession(ctx, store.Session{TokenHash: hash[:], AdminID: "adm_return",
				CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			p, err := Build(c)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(p.Server.AdminListener())
			t.Cleanup(srv.Close)
			nodes := adminv1connect.NewNodeServiceClient(srv.Client(), srv.URL+"/api")
			ssh := adminv1connect.NewProvisioningServiceClient(srv.Client(), srv.URL+"/api")
			host := subhostv1connect.NewSubscriptionHostServiceClient(srv.Client(), srv.URL+"/api")
			signIn := func(h http.Header) { h.Set("Cookie", auth.CookieName+"="+session) }
			assertEnroll := func(stage, want string) {
				t.Helper()
				manual := connect.NewRequest(&adminv1.CreateEnrollmentRequest{Name: "manual-" + stage, Address: "node.example.com"})
				signIn(manual.Header())
				resp, err := nodes.CreateEnrollment(ctx, manual)
				if err != nil {
					t.Fatalf("%s manual enrolment: %v", stage, err)
				}
				cmd := strings.TrimPrefix(resp.Msg.InstallCommand, "chmod +x /root/mistgate-node && /root/mistgate-node enroll ")
				if !strings.HasPrefix(cmd, want+" --ca-sha256 ") {
					t.Fatalf("%s manual transport = %q, want %q", stage, strings.SplitN(cmd, " --ca-sha256 ", 2)[0], want)
				}
				install := connect.NewRequest(&adminv1.StartNodeProvisionRequest{
					Name: "ssh-" + stage, Address: "ssh-node.example.com", ConfirmInstall: true,
					SshHost: "ssh-node.example.com", SshPort: 22, SshUsername: "root", Password: "test-ssh-password",
					Fingerprint: "SHA256:" + strings.Repeat("A", 43),
				})
				signIn(install.Header())
				if _, err := ssh.StartNodeProvision(ctx, install); err != nil {
					t.Fatalf("%s SSH enrolment did not queue: %v", stage, err)
				}
			}
			assertEnroll("leaving", tc.leaving)
			finish := connect.NewRequest(&subhostv1.FinishSubscriptionHostChangeRequest{})
			signIn(finish.Header())
			if _, err := host.FinishSubscriptionHostChange(ctx, finish); err != nil {
				t.Fatal(err)
			}
			assertEnroll("finished", tc.finished)
		})
	}
}

// The relay_leg automaton is code of the roles that run the evaluator: the whole panel and the jobs Worker. The admin, the link, the
// public and the provisioning Workers never evaluate and must not link it.
func TestRelayLegAutomatonIsOnlyInTheRolesThatEvaluate(t *testing.T) {
	r, _ := buildEdgeRoles(t)
	for name, tc := range map[string]struct {
		p    *Panel
		want bool
	}{"Build": {r.whole, true}, "BuildJobs": {r.jobs, true}, "BuildAdmin": {r.admin, false}, "BuildLink": {r.link, false},
		"BuildPublic": {r.public, false}, "BuildProvision": {r.provision, false}} {
		if tc.p.Health == nil {
			if tc.want {
				t.Errorf("%s has no health service", name)
			}
			continue
		}
		if got := tc.p.Health.RelayLegProposals(); got != tc.want {
			t.Errorf("%s: relay leg automaton on = %v, want %v", name, got, tc.want)
		}
	}
}
