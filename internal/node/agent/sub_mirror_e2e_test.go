package agent

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/provision"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The assembled panel behind TLS and a mirror node's site in front of it: the panel up, down, and back.
func TestSubMirrorPassToTheAssembledPanel(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	// The panel, on a public address that is this server's, with a person of mirrorTokA and one chosen mirror.
	var down atomic.Bool
	var handler http.Handler
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			panic(http.ErrAbortHandler)
		}
		handler.ServeHTTP(w, r)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	address := "https://" + srv.Listener.Addr().String()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := make([]byte, vault.KeySize)
	vlt, err := vault.New(key)
	if err != nil {
		t.Fatal(err)
	}
	authSvc, err := auth.New(st, auth.Config{RPID: "example.com", Origins: []string{"https://example.com"}, Vault: vlt}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	panel, err := app.Build(app.Config{
		Store: st, Vault: vlt, Auth: authSvc, Clock: time.Now, Logger: quiet, DataDir: t.TempDir(), MasterKey: key,
		Instance: app.InstanceConfig{PublicURL: address, AdminPrefix: "/admin-4f2a/", RPID: "example.com",
			RPOrigins: []string{"https://example.com"}, AgentSNI: "agent.example.com", SubPrefix: mirrorPrefix + "/",
			LinkPrefix: "/link-7b3e5a9d1c2f4e6a/"},
		AfterResponse: func(work func()) { work() },
		SSHClient:     provision.NewClient(), ProposalAPI: proposalrpc.Handler, UserNotifyAPI: usernotifyrpc.Handler, FirewallAPI: firewallrpc.Handler, SubMirrorAPI: mirrorrpc.Handler, RouterGateAPI: routergaterpc.Handler,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler = panel.Handler
	srv.StartTLS()
	t.Cleanup(srv.Close)

	nodeID := store.NewID("nod_")
	if _, err := st.CreateEnrollment(ctx, &store.NodeRow{ID: nodeID, Name: "node-a", Address: "203.0.113.10"}, "",
		[]byte("enrolment-hash"), "adm_test", now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 7)`, nodeID); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(mirrorTokA))
	if err := st.Access().CreateGroup(ctx, store.AccessGroup{ID: "grp_m", Name: "m", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.Access().CreateUser(ctx, store.AccessUser{
		ID: "usr_m", Name: "bob", GroupID: "grp_m", Status: "active", AppHapp: true, AllNodes: true, QuotaReset: "none",
		PeriodStart: now, DeviceLimit: 5, SubTokenHash: hash[:], SubTokenEnc: []byte("sealed"), CreatedAt: now,
	}, store.AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}

	// The node: its role names the panel, and it holds one snapshot of the person.
	n := newMirrorNode(t)
	n.a.meta.NodeID = nodeID
	n.a.mirrorRoots = x509.NewCertPool()
	n.a.mirrorRoots.AddCert(srv.Certificate())
	n.role(&pb.SubMirrorRole{Name: mirrorName, BaseUrl: address + mirrorPrefix,
		PassSecret: mirror.PassSecret(vlt.Derive(mirror.PassKeyLabel), nodeID, 7)})
	n.apply()
	n.a.sm.handler.Load().pass.patient()
	link := mirrorPrefix + "/" + mirrorTokA
	fromPanel := func(what string) {
		t.Helper()
		if code, body := n.ask(mirrorName, link, true); code != 200 || body == "snapshot" {
			t.Fatalf("%s: %d %q, want the panel's answer", what, code, body)
		}
	}

	fromPanel("the panel up")
	if code, _ := n.ask(mirrorName, mirrorPrefix+"/"+mirrorTokB, true); code != 404 {
		t.Fatalf("an unknown link: %d", code)
	}
	down.Store(true)
	if code, body := n.ask(mirrorName, link, true); code != 200 || body != "snapshot" {
		t.Fatalf("the panel down: %d %q", code, body)
	}
	down.Store(false)
	fromPanel("the panel back")
	if st := n.status(); st.PassFailed != 1 || st.LastPassUnix == 0 || st.Served != 1 {
		t.Fatalf("status %+v", st)
	}
}
