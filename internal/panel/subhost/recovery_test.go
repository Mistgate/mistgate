//go:build !js

package subhost

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/coder/websocket"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/agentlink"
	"github.com/mistgate/mistgate/internal/node/bridge"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/provision"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
	"google.golang.org/protobuf/proto"
)

func (e *env) recoveryCerts(nodes ...string) {
	e.t.Helper()
	const ca = "cas_recovery"
	if err := e.st.InsertCA(e.ctx, store.CARow{ID: ca, CertPEM: "test", Fingerprint: "test", KeyEnc: []byte{1}, NotBefore: e.now.Add(-time.Hour), NotAfter: e.now.Add(time.Hour)}, e.now); err != nil {
		e.t.Fatal(err)
	}
	for _, id := range nodes {
		if _, err := e.st.W.ExecContext(e.ctx, `INSERT INTO node_cert (serial, node_id, ca_id, pem, not_before, not_after, issued_at) VALUES (?, ?, ?, 'test', ?, ?, ?)`,
			id, id, ca, e.now.Add(-time.Hour).Unix(), e.now.Add(time.Hour).Unix(), e.now.Unix()); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) recoverHost(node, expected string, useSSH bool) error {
	_, err := e.rpc.StartSubscriptionHostMove(e.ctx, connect.NewRequest(&subhostv1.StartSubscriptionHostMoveRequest{NodeId: node, ExpectedChangeId: expected, RecoverViaSsh: useSSH}))
	return err
}

func TestSubHostRecoveryResumesAndRequiresAllOtherReceipts(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(e.svc.Close)
	a := e.node("a", "203.0.113.1", allCaps, true)
	b := e.node("b", "203.0.113.2", allCaps, false)
	c := e.node("c", "203.0.113.3", allCaps, false)
	e.recoveryCerts(a, b, c)
	const domain = "sub.example.com"
	oldUp, nextUp := true, false
	e.svc.upSeam = func(id string) bool { return id == a && oldUp || id == b && nextUp }
	e.fl.target = func(id, _, _ string) (string, string, string, bool, bool) {
		if id == b {
			return "203.0.113.2", "b.example.com", "", true, true
		}
		return "203.0.113.1", "a.example.com", "", true, true
	}
	// Offline preparation is not useful until the subdomain has served the fleet once.
	if err := e.set(a, domain, true); err != nil {
		t.Fatal(err)
	}
	e.fl.online[a] = false
	oldUp = false
	wantCode(t, e.recoverHost(b, e.state().changeID(), true), "sub_host_recovery_failed: reason=host_never_ready")
	e.fl.online[a], oldUp = true, true
	e.ready()
	// The previous panel admitted these nodes before authenticated control was required.
	// Offline upgrades leave this cached advertisement unchanged until a new session.
	for _, id := range []string{b, c} {
		if _, err := e.st.W.ExecContext(e.ctx, `UPDATE node SET agent_caps = ? WHERE id = ?`, agentcap.SubHost, id); err != nil {
			t.Fatal(err)
		}
	}
	base := e.state()
	const sensitive = "unexpected output containing private material"
	attempts := 0
	var persisted state
	prepare := func(_ context.Context, node, opID string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) (func(context.Context) error, func(), error) {
		attempts++
		switch attempts {
		case 1:
			if got := e.state(); got != base {
				t.Fatal("preflight changed panel state")
			}
			return nil, nil, errors.New("ssh_host_key_changed")
		case 2, 3:
			if node != b || action != "host" || role.GetPath() == base.Path || len(role.GetControlAgents()) != 3 || access.GetMoveReceipt() == "" {
				t.Fatal("incomplete or wrong SSH handoff")
			}
			return func(context.Context) error {
				got := e.state()
				if !got.recovery() || got.NextPath != role.Path || got.ChangeID != opID || !proto.Equal(e.fl.roles[b], role) || !proto.Equal(e.fl.access, access) {
					t.Fatal("SSH write did not follow durable routing publication")
				}
				if attempts == 2 {
					persisted = got
					return errors.New(sensitive)
				}
				if got != persisted {
					t.Fatal("retry created a different move")
				}
				return nil
			}, func() {}, nil
		case 4:
			if node != c || action != "agent" || role != nil || opID != persisted.ChangeID || !proto.Equal(e.fl.access, access) {
				t.Fatal("pending node repair received anything other than current agent access")
			}
			return func(context.Context) error { return nil }, func() {}, nil
		default:
			t.Fatal("unexpected SSH invocation")
			return nil, nil, nil
		}
	}
	e.svc.SetRecoveryPreparer(prepare)
	e.fl.online[b] = true
	wantCode(t, e.recoverHost(b, base.changeID(), false), "sub_host_node_unfit: reason=agent_too_old")
	e.fl.online[b] = false
	wantCode(t, e.recoverHost(b, base.changeID(), false), "sub_host_node_unfit: reason=offline")
	wantCode(t, e.recoverHost(b, base.changeID(), true), "sub_host_recovery_failed: reason=old_bridge_up")
	wantCode(t, e.recoverHost(b, "", true), "sub_host_recovery_failed: reason=change_id_required")
	oldUp, e.fl.online[a] = false, false
	wantCode(t, e.recoverHost(a, base.changeID(), true), "sub_host_same_node")
	wantCode(t, e.recoverHost(b, base.changeID(), true), "sub_host_recovery_failed: reason=ssh_host_key_changed")
	if got := e.state(); got != base {
		t.Fatal("failed preflight left a move behind")
	}
	err := e.recoverHost(b, base.changeID(), true)
	wantCode(t, err, "sub_host_recovery_failed: reason=node_recovery_failed")
	if strings.Contains(err.Error(), sensitive) || e.state() != persisted || !persisted.recovery() {
		t.Fatal("an interrupted write lost the move or disclosed output")
	}
	cfg := e.svc.cfg
	again := New(cfg)
	t.Cleanup(again.Close)
	again.upSeam = e.svc.upSeam
	again.account = testAccount
	again.cfg.CAA = func(context.Context, string) ([]string, bool, error) {
		return nil, false, errors.New("CAA resolver unavailable")
	}
	if err := again.Load(e.ctx); err != nil {
		t.Fatal(err)
	}
	e.svc, e.rpc = again, rpc{again}
	wantCode(t, e.recoverHost(b, base.changeID(), true), "sub_host_changed_since_plan")
	wantCode(t, e.recoverHost(c, persisted.changeID(), true), "sub_host_wrong_state")
	if err := e.recoverHost(b, persisted.changeID(), true); err != nil {
		t.Fatal(err)
	}
	finish := func(force, skip bool) error {
		_, err := e.rpc.FinishSubscriptionHostChange(e.ctx, connect.NewRequest(&subhostv1.FinishSubscriptionHostChangeRequest{Force: force, SkipPreviousHost: skip, ExpectedChangeId: persisted.ChangeID}))
		return err
	}
	repair := func(id string) error {
		_, err := e.rpc.RecoverSubscriptionHostNode(e.ctx, connect.NewRequest(&subhostv1.RecoverSubscriptionHostNodeRequest{NodeId: id, ExpectedChangeId: persisted.ChangeID}))
		return err
	}
	wantCode(t, finish(true, true), "sub_host_recovery_failed: reason=force_not_allowed")
	e.res[domain] = []netip.Addr{netip.MustParseAddr("203.0.113.1")}
	wantCode(t, finish(false, true), "sub_host_dns_mismatch")
	wantCode(t, repair(c), "sub_host_dns_mismatch")
	e.res[domain] = []netip.Addr{netip.MustParseAddr("203.0.113.2")}
	wantCode(t, finish(false, true), "sub_host_next_not_ready")
	view, viewErr := again.view(e.ctx)
	if viewErr != nil || !view.GetPreviousHostLost() {
		t.Fatal("a previous host without a bridge or agent session was not marked lost", viewErr)
	}
	e.seePanelCert(domain)
	nextUp = true
	e.fl.online[b] = true
	e.fl.status = map[string]*agentv1.SubHostStatus{b: {}}
	e.fl.receipts = map[string]string{b: e.fl.access.GetMoveReceipt()}
	wantCode(t, finish(false, true), "sub_host_nodes_pending: nodes="+c)
	wantCode(t, repair(a), "sub_host_recovery_failed: reason=node_not_pending")
	if err := repair(c); err != nil {
		t.Fatal(err)
	}
	wantCode(t, finish(false, true), "sub_host_nodes_pending: nodes="+c) // SSH does not count as a receipt
	e.fl.online[c], e.fl.receipts[c] = true, e.fl.access.GetMoveReceipt()
	wantCode(t, finish(false, false), "sub_host_nodes_pending: nodes="+a)
	e.fl.online[a] = true
	view, viewErr = again.view(e.ctx)
	if viewErr != nil || view.GetPreviousHostLost() {
		t.Fatal("a previous host with an authenticated session was marked lost", viewErr)
	}
	wantCode(t, finish(false, true), "sub_host_recovery_failed: reason=previous_host_not_lost")
	e.fl.online[a] = false
	// A CAA outage on an already active subdomain is not another activation gate.
	if _, status := again.caa(e.ctx, domain); status != "unknown" {
		t.Fatalf("CAA status = %q during resolver outage", status)
	}
	if err := finish(false, true); err != nil {
		t.Fatal(err)
	}
	if got := e.state(); got.Node != b || got.Path != persisted.NextPath || got.PublicURL != base.PublicURL || got.RecoveryID != "" || got.RecoveryCleanup != "" {
		t.Fatal("cutover failed to preserve the address or clear recovery authorization")
	}
	if _, err := e.st.Node(e.ctx, a); err != nil {
		t.Fatal("previous node was removed", err)
	}
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT params FROM audit WHERE action LIKE 'sub_host_recovery_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var params string
		if err := rows.Scan(&params); err != nil {
			t.Fatal(err)
		}
		count++
		for _, secret := range []string{persisted.Path, persisted.NextPath, sensitive, "lnk0123456789abcdef"} {
			if strings.Contains(params, secret) {
				t.Fatal("recovery audit disclosed a secret")
			}
		}
	}
	if err := rows.Err(); err != nil || count != 8 {
		t.Fatalf("expected an audit start and result per SSH operation, got %d (%v)", count, err)
	}
}

func TestSubHostRecoveryCancelRetriesCleanup(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(e.svc.Close)
	a := e.node("a", "203.0.113.1", allCaps, true)
	b := e.node("b", "203.0.113.2", allCaps, false)
	e.recoveryCerts(a, b)
	e.fl.target = func(id, _, _ string) (string, string, string, bool, bool) {
		return "127.0.0.1", id + ".example.com", "", true, true
	}
	e.svc.cfg.HostPort = 1
	if err := e.set(a, "sub.example.com", true); err != nil {
		t.Fatal(err)
	}
	e.ready()
	base := e.state()
	cleanups := 0
	e.svc.SetRecoveryPreparer(func(_ context.Context, node, change string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) (func(context.Context) error, func(), error) {
		if action == "host" {
			return func(context.Context) error { return errors.New("ssh_connection_timeout") }, func() {}, nil
		}
		if st := e.state(); action != "cancel" || !st.recoveryCleanupPending() || st.ChangeID != change || node != b || role.GetPath() != st.NextPath ||
			e.fl.roles[b] != nil || len(access.GetHosts()) != 1 || access.Hosts[0].EntryNodeId != a {
			t.Fatal("cleanup did not withdraw only the successor and restore the current route")
		}
		cleanups++
		if cleanups == 1 {
			return nil, nil, errors.New("ssh_connection_timeout")
		}
		return func(context.Context) error { return nil }, func() {}, nil
	})
	wantCode(t, e.recoverHost(b, base.changeID(), true), "sub_host_recovery_failed: reason=ssh_connection_timeout")
	move := e.state()
	cancel := func() error {
		_, err := e.rpc.CancelSubscriptionHostChange(e.ctx, connect.NewRequest(&subhostv1.CancelSubscriptionHostChangeRequest{ExpectedChangeId: move.ChangeID}))
		return err
	}
	wantCode(t, cancel(), "sub_host_recovery_failed: reason=ssh_connection_timeout")
	if err := e.st.RetireNode(e.ctx, b, e.now); !errors.Is(err, store.ErrSubHostInUse) {
		t.Fatalf("retire successor during cleanup: %v", err)
	}
	wantCode(t, e.recoverHost(b, move.changeID(), true), "sub_host_recovery_failed: reason=cleanup_pending")
	if err := cancel(); err != nil {
		t.Fatal(err)
	}
	if got := e.state(); got.State != stateOn || got.Node != a || got.Path != base.Path || got.PublicURL != base.PublicURL || got.RecoveryID != "" || got.RecoveryCleanup != "" {
		t.Fatal("cleanup did not leave the previous host configured")
	}
	if err := e.st.RetireNode(e.ctx, b, e.now); err != nil {
		t.Fatalf("retire successor after cleanup: %v", err)
	}
	if err := saveState(e.ctx, e.st, move); !errors.Is(err, store.ErrNodeRetired) {
		t.Fatalf("stale move reassigns a retired successor: %v", err)
	}
	if got := e.state(); got.Next != "" || got.Node != a {
		t.Fatal("rejected move changed the assignment")
	}
}

func TestSubHostRecoveryCancelWithoutSSH(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(e.svc.Close)
	a := e.node("a", "203.0.113.1", allCaps, true)
	b := e.node("b", "203.0.113.2", allCaps, false)
	e.recoveryCerts(a, b)
	e.fl.target = func(id, _, _ string) (string, string, string, bool, bool) {
		return "127.0.0.1", id + ".example.com", "", true, true
	}
	e.svc.cfg.HostPort = 1
	if err := e.set(a, "sub.example.com", true); err != nil {
		t.Fatal(err)
	}
	e.ready()
	base := e.state()
	calls := 0
	e.svc.SetRecoveryPreparer(func(_ context.Context, _, _ string, _ *agentv1.SubHostRole, _ *agentv1.SubHostAccess, action string) (func(context.Context) error, func(), error) {
		calls++
		if action == "host" {
			return func(context.Context) error { return nil }, func() {}, nil
		}
		return nil, nil, errors.New("ssh_access_missing")
	})
	cancel := func(id string, skip bool) error {
		_, err := e.rpc.CancelSubscriptionHostChange(e.ctx, connect.NewRequest(&subhostv1.CancelSubscriptionHostChangeRequest{
			ExpectedChangeId: id, SkipSshCleanup: skip,
		}))
		return err
	}
	wantCode(t, cancel(base.ChangeID, true), "sub_host_wrong_state")
	if err := e.recoverHost(b, base.ChangeID, true); err != nil {
		t.Fatal(err)
	}
	move := e.state()
	wantCode(t, cancel(move.ChangeID, true), "sub_host_wrong_state")
	if st := e.state(); st != move || e.fl.roles[b] == nil {
		t.Fatal("skip before cleanup withdrew the successor")
	}
	wantCode(t, cancel(move.ChangeID, false), "sub_host_recovery_failed: reason=ssh_access_missing")
	cleanup := e.state()
	if !cleanup.recoveryCleanupPending() || e.fl.roles[b] != nil || calls != 2 {
		t.Fatal("failed cleanup did not withdraw the role")
	}
	wantCode(t, cancel("", true), "sub_host_recovery_failed: reason=change_id_required")
	wantCode(t, cancel(base.ChangeID, true), "sub_host_changed_since_plan")
	if st := e.state(); st != cleanup {
		t.Fatal("refused request changed cleanup")
	}
	if err := cancel(move.ChangeID, true); err != nil {
		t.Fatal(err)
	}
	if got := e.state(); got.State != stateOn || got.Node != a || got.Path != base.Path || got.PublicURL != base.PublicURL ||
		got.Next != "" || got.RecoveryID != "" || got.RecoveryCleanup != "" || got.ChangeID == move.ChangeID || e.fl.roles[b] != nil || calls != 2 {
		t.Fatal("skip did not release the successor without SSH")
	}
	wantCode(t, cancel(move.ChangeID, true), "sub_host_changed_since_plan")
	if err := e.st.RetireNode(e.ctx, b, e.now); err != nil {
		t.Fatalf("retire successor after skipping cleanup: %v", err)
	}
	rows, err := e.st.ListAudit(e.ctx, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Action == "sub_host_cancel" {
			if !strings.Contains(row.Params, `"ssh_cleanup_skipped":"true"`) || !strings.Contains(row.Params, `"change_id":"`+move.ChangeID+`"`) ||
				!strings.Contains(row.Params, `"next_node_id":"`+b+`"`) {
				t.Fatalf("skip audit missing decision or target: %s", row.Params)
			}
			return
		}
	}
	t.Fatal("missing skip audit")
}

type recoverySubscription struct{}

const recoverySubToken = "existing-test-subscription-token"
const recoverySubLine = "vless://test@node.example.test:443#Existing"

func (recoverySubscription) Subscription(_ context.Context, token string) (access.SubView, error) {
	if token != recoverySubToken {
		return access.SubView{}, access.ErrUnknownToken
	}
	return access.SubView{UserID: "usr_test", UserName: "Existing", Status: "active", Lines: []string{recoverySubLine}}, nil
}

func TestSubHostRecoveryReconnectsAndServesExistingSubscription(t *testing.T) {
	e := newEnv(t)
	e.svc.Close()
	old, next := e.node("old", "203.0.113.1", allCaps, false), store.NewID("nod_")
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := protocols.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	f, err := fleet.New(e.st, v, reg, fleet.Config{AgentSNI: "agent.example.test", LinkServed: true,
		Desired: func(context.Context, string) ([]statehash.Inbound, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	token, _, err := f.CreateProvisionEnrollment(e.ctx, provision.NodeSpec{ID: next, Name: "next", Address: "203.0.113.2"}, "test", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	nodeKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, nodeKey)
	if err != nil {
		t.Fatal(err)
	}
	id, certPEM, caPEM, err := f.EnrollInSession(e.ctx, token, csr)
	if err != nil || id != next {
		t.Fatalf("initial enrollment: %v", err)
	}
	identity, _ := pem.Decode(certPEM)
	nodeCert, err := x509.ParseCertificate(identity.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	caBlock, _ := pem.Decode(caPEM)
	fleetCA, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	fleetRoots := x509.NewCertPool()
	fleetRoots.AddCert(fleetCA)
	ca := newE2ECA(t)
	site, panelCert := ca.leaf(t, e2eSite, ""), ca.leaf(t, e2eDomain, "")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	sum := sha256.Sum256(site.Certificate[0])
	pin := hex.EncodeToString(sum[:])
	// Only the successor has a reachable address, and it serves nothing until SSH supplies the role.
	fl := &recoveryTunnelFleet{Fleet: f, next: next, pin: pin}
	cfg := e.svc.cfg
	cfg.Fleet, cfg.HostPort, cfg.Certificate = fl, port, func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &panelCert, nil }
	cfg.Now = time.Now
	e.svc = New(cfg)
	e.rpc = rpc{e.svc}
	t.Cleanup(e.svc.Close)
	const prefix = "/subscriptions"
	const path = prefix + "/" + recoverySubToken
	linkPrefix := strings.TrimSuffix(cfg.LinkPrefix, "/")
	mux := http.NewServeMux()
	mux.Handle(prefix+"/", subs.Handler(recoverySubscription{}, http.NotFoundHandler(), subs.Config{Prefix: prefix, BaseURLFunc: func() string { return e.addr.PublicURL() + prefix }}))
	type controlLane struct{}
	linkHandler := http.StripPrefix(linkPrefix, f.LinkHandler())
	mux.HandleFunc(linkPrefix+"/link/", func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(controlLane{}) != e2eDomain {
			http.NotFound(w, r)
			return
		}
		linkHandler.ServeHTTP(w, r)
	})
	server := &http.Server{Handler: mux, ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
		if marked, ok := conn.(*tls.Conn).NetConn().(interface{ TunnelAgentHost() string }); ok {
			return context.WithValue(ctx, controlLane{}, marked.TunnelAgentHost())
		}
		return ctx
	}}
	go func() { _ = server.Serve(tls.NewListener(e.svc.PublicListener(), e.svc.PublicTLS())) }()
	t.Cleanup(func() { _ = server.Close() })
	// Load a previously active installation after the permanent loss of its old host.
	base := state{State: stateOn, Node: old, Domain: e2eDomain, Path: newPath(), ChangeID: newChangeID(),
		ReadyAt: "1796156970", PublicURL: "https://" + e2eDomain}
	if err := saveState(e.ctx, e.st, base); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Load(e.ctx); err != nil {
		t.Fatal(err)
	}
	var host *e2eHost
	var dial *agentv1.BridgeDial
	var receipt string
	e.svc.SetRecoveryPreparer(func(_ context.Context, node, _ string, role *agentv1.SubHostRole, access *agentv1.SubHostAccess, action string) (func(context.Context) error, func(), error) {
		if node != next || action != "host" || role.GetPath() == base.Path || len(access.GetHosts()) != 1 {
			t.Fatal("wrong recovery bootstrap")
		}
		dial = access.Hosts[0]
		receipt = access.GetMoveReceipt()
		return func(context.Context) error {
			host = newE2EHost(t, ln, e2eCA{pool: fleetRoots}, site, node, role.Path, node, nodeCert.SerialNumber.Text(16))
			return nil
		}, func() {}, nil
	})
	wantCode(t, e.recoverHost(next, base.changeID(), false), "sub_host_node_unfit: reason=offline")
	if err := e.recoverHost(next, base.changeID(), true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "successor bridge", func() bool { return e.svc.bridgeUp(next) })
	if e.svc.bridgeUp(old) || f.HasSession(next) {
		t.Fatal("old node responded or SSH was counted as a session")
	}
	// Exercise the successor's actual authenticated control bridge with the enrolled node identity.
	dialer := bridge.NewDialer(func() bridge.DialIdentity {
		return bridge.DialIdentity{NodeID: next, CertificateDER: nodeCert.Raw, PrivateKey: nodeKey}
	})
	t.Cleanup(dialer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	controlTransport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.pool},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialFleetPanel(ctx, t.Context(), plugin.BridgeDial{
				EntryNodeID: dial.EntryNodeId, Host: dial.Host, Port: uint16(dial.Port), SNI: dial.Sni, Path: dial.Path, PinSHA256: pin,
			})
		}}
	t.Cleanup(controlTransport.CloseIdleConnections)
	ws, _, err := websocket.Dial(ctx, "wss://"+e2eDomain+linkPrefix+"/link/"+next,
		&websocket.DialOptions{HTTPClient: &http.Client{Transport: controlTransport}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	link := authenticateRecoveryLink(t, ctx, ws, next, nodeKey, fleetCA.PublicKey.(*ecdsa.PublicKey))
	if err := link.Write(ctx, &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_Hello{Hello: &agentv1.Hello{
		NodeId: next, AgentVersion: "test-recovery", ApiVersion: fleet.APIVersion, InstanceId: "recovered-instance", NextSeq: 1, Capabilities: allCaps,
	}}}); err != nil {
		t.Fatal(err)
	}
	frame := new(agentv1.ConnectResponse)
	readRecoveryFrame(t, link.Read, ctx, frame)
	ack := frame.GetHelloAck()
	if ack == nil || !ack.LinkSupported || ack.Settings.GetSubHostAccess().GetMoveReceipt() != receipt || receipt == "" {
		t.Fatal("recovered session did not receive HelloAck with the ordinary move receipt")
	}
	at := time.Now()
	if err := link.Write(ctx, &agentv1.ConnectRequest{Seq: 1, Message: &agentv1.ConnectRequest_Stats{Stats: &agentv1.StatsBatch{
		IntervalStartUnix: at.Add(-time.Second).Unix(), IntervalEndUnix: at.Unix(), SubHostMoveReceipt: receipt,
	}}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "live ordinary move receipt", func() bool { return f.HasSubHostMoveReceipt(next, receipt) })
	if e.svc.bridgeUp(old) || f.HasSession(old) {
		t.Fatal("the previous host unexpectedly came back")
	}

	// Simulate the DNS update by resolving the preserved public URL to the successor's loopback front.
	u := e.addr.PublicURL() + path
	if u != base.PublicURL+path {
		t.Fatal("recovery changed the installed subscription URL")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.pool}, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, host.addr)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	waitUntil(t, "existing subscription over successor", func() bool {
		res, err := client.Get(u)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		decoded, decodeErr := base64.StdEncoding.DecodeString(string(body))
		return err == nil && decodeErr == nil && res.StatusCode == http.StatusOK && strings.TrimSpace(string(decoded)) == recoverySubLine
	})
}

type recoveryTunnelFleet struct {
	*fleet.Fleet
	next, pin string
}

func (*recoveryTunnelFleet) InboundSpecs(context.Context, string) ([]plugin.InboundSpec, error) {
	return ownSite, nil
}

func (f *recoveryTunnelFleet) SubHostTarget(_ context.Context, id, _, _ string) (string, string, string, bool, bool) {
	if id != f.next {
		return "", "", "", false, false
	}
	return "127.0.0.1", e2eSite, f.pin, false, true
}

func readRecoveryFrame(t *testing.T, read func(context.Context) (websocket.MessageType, []byte, error), ctx context.Context, msg proto.Message) {
	t.Helper()
	typ, b, err := read(ctx)
	if err != nil || typ != websocket.MessageBinary {
		t.Fatalf("read control frame: %v (type %v)", err, typ)
	}
	if err := proto.Unmarshal(b, msg); err != nil {
		t.Fatal(err)
	}
}

func authenticateRecoveryLink(t *testing.T, ctx context.Context, ws *websocket.Conn, id string, key *ecdsa.PrivateKey, caKey *ecdsa.PublicKey) *agentlink.Link {
	t.Helper()
	read := func(ctx context.Context) (websocket.MessageType, []byte, error) { return agentlink.ReadFrame(ctx, ws) }
	var challenge agentv1.LinkChallenge
	readRecoveryFrame(t, read, ctx, &challenge)
	if challenge.Audience != e2eDomain {
		t.Fatal("challenge is not for the preserved subscription domain")
	}
	nonce, err := agentlink.SealNonce()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := agentlink.Sign(key, agentlink.AgentDigestV2(id, challenge.Audience, challenge.Nonce, nonce))
	if err != nil {
		t.Fatal(err)
	}
	if err := agentlink.WriteFrame(ctx, ws, &agentv1.LinkAuth{NodeId: id, Nonce: nonce, Signature: sig}); err != nil {
		t.Fatal(err)
	}
	var accepted agentv1.LinkAccept
	readRecoveryFrame(t, read, ctx, &accepted)
	if !agentlink.Verify(caKey, agentlink.SealedPanelDigest(id, challenge.Audience, challenge.Nonce, nonce), accepted.Signature) {
		t.Fatal("control session did not authenticate the enrolled panel CA")
	}
	keys, err := agentlink.SealKeys(key, caKey, id, challenge.Audience, challenge.Nonce, nonce)
	if err != nil {
		t.Fatal(err)
	}
	return agentlink.NewLink(ws, keys, true)
}
