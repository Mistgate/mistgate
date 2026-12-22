package agent

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/provision"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/statehash"
)

// The panel database is put back to a copy taken before the node renewed its certificate: the node reconnects by itself
// with the certificate it replaced and gets a current one. Over mTLS and over the link.
func TestAgentReconnectsAfterThePanelForgotItsRenewedCertificate(t *testing.T) {
	for _, overLink := range []bool{false, true} {
		name := "mtls"
		if overLink {
			name = "link"
		}
		t.Run(name, func(t *testing.T) { restoredPanel(t, overLink) })
	}
}

func restoredPanel(t *testing.T, overLink bool) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v, err := vault.New(make([]byte, vault.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	nodeID, now := store.NewID("nod_"), time.Now().UTC()
	f, err := fleet.New(st, v, nil, fleet.Config{AgentSNI: testSNI, PanelAddr: "127.0.0.1:443", LinkServed: true,
		Desired: func(context.Context, string) ([]statehash.Inbound, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := f.CreateProvisionEnrollment(ctx, provision.NodeSpec{ID: nodeID, Name: "de1", Address: "example.com"}, "test", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	prefix := "/" + strings.Repeat("r", 24) + "/"
	root := http.NewServeMux()
	root.Handle("/", f.AgentHandler())
	root.Handle(prefix, http.StripPrefix(strings.TrimSuffix(prefix, "/"), f.LinkHandler()))
	publicCert, pool := testLinkTLSCert(t)
	ts := httptest.NewUnstartedServer(root)
	ts.EnableHTTP2 = true
	var onAgentHello atomic.Pointer[func()]
	ts.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName == testSNI {
			if fn := onAgentHello.Swap(nil); fn != nil {
				(*fn)()
			}
			return f.AgentTLSConfig(hello)
		}
		return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{publicCert}, NextProtos: []string{"h2", "http/1.1"}}, nil
	}}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	host := strings.TrimPrefix(ts.URL, "https://")
	public := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", NextProtos: []string{"http/1.1"}}}}

	dir := filepath.Join(t.TempDir(), "state")
	enroll := EnrollConfig{StateDir: dir, Panel: host, SNI: testSNI, CASHA256: f.CAFingerprint(), Token: token}
	if overLink {
		enroll.Panel, enroll.SNI, enroll.LinkURL, enroll.httpClient = "", "", "wss://"+host+prefix, public
	}
	// a spare left by an earlier enrolment of this state directory does not survive the new one
	spare := filepath.Join(dir, filePrevIdentity)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spare, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Enroll(ctx, enroll); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spare); !os.IsNotExist(err) {
		t.Fatalf("the spare of an earlier enrolment is still there: %v", err)
	}
	a, err := New(Config{StateDir: dir, DoctorEnv: testDoctorEnv(t)}, nil, &fakeHost{})
	if err != nil {
		t.Fatal(err)
	}
	if overLink {
		a.linkHTTPClient = public
		a.certRefusals.Store(refusalsBeforeOtherIdentity - 1)
		stream, _, err := a.dialLink(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.conn.CloseNow()
		if n := a.certRefusals.Load(); n != 0 {
			t.Errorf("%d refusals still counted after the panel took the certificate", n)
		}
	}
	a.backoffMin, a.backoffMax, a.statsEvery, a.sweepEvery = 10*time.Millisecond, 40*time.Millisecond, time.Hour, time.Hour
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- a.Run(runCtx) }()
	t.Cleanup(func() { stop(); <-done })
	eventually(t, func() bool { return a.cur.Load() != nil }, "first session")

	serial := func() string { return a.id.Load().cert.Leaf.SerialNumber.Text(16) }
	current := func() (s string) {
		if err := st.R.QueryRow(`SELECT cert_serial FROM node WHERE id = ?`, nodeID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	old := serial()
	if !overLink { // the agent turns to another certificate while the renewal is on its way
		strange := *a.id.Load()
		strange.cert = publicCert
		swap := func() { a.id.Store(&strange) }
		onAgentHello.Store(&swap)
	}
	if err := a.renew(ctx); err != nil {
		t.Fatal(err)
	}
	renewed := serial()
	if renewed == old || current() != renewed {
		t.Fatalf("renewal: %s, panel says %s", renewed, current())
	}
	info, err := os.Stat(spare)
	if err != nil {
		t.Fatal(err)
	}
	if kept, err := tls.LoadX509KeyPair(spare, spare); err != nil || kept.Leaf.SerialNumber.Text(16) != old {
		t.Errorf("the spare is not the certificate that asked for the renewal: %v", err)
	}
	if info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("spare mode %v", info.Mode())
	}

	// the restore: the panel knows the node as it was before the renewal
	for _, q := range []string{
		`UPDATE node SET cert_serial = '` + old + `' WHERE id = ?`,
		`DELETE FROM node_cert WHERE node_id = ? AND serial <> '` + old + `'`,
		`UPDATE node_cert SET revoked_at = NULL, revoke_reason = '' WHERE node_id = ?`,
	} {
		if _, err := st.W.ExecContext(ctx, q, nodeID); err != nil {
			t.Fatal(err)
		}
	}
	a.cur.Load().cancel()

	eventually(t, func() bool {
		s := serial()
		return s != old && s != renewed && current() == s && a.cur.Load() != nil
	}, "a session and a new certificate after the restore")
}

func TestOnlyAUsableStoredCertificateIsTried(t *testing.T) {
	panel := newFakePanel(t)
	pool := x509.NewCertPool()
	pool.AddCert(panel.caCert)
	pair := func(p *fakePanel, node string, until time.Duration) []byte {
		key, _, err := newKeyAndCSR()
		if err != nil {
			t.Fatal(err)
		}
		uri, _ := url.Parse("spiffe://agent/" + node)
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), URIs: []*url.URL{uri},
			NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(until), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
			p.caCert, &key.PublicKey, p.caKey)
		if err != nil {
			t.Fatal(err)
		}
		return identityPEM(key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	}
	inUse := pair(panel, "nod_a", time.Hour)
	cert, err := tls.X509KeyPair(inUse, inUse)
	if err != nil {
		t.Fatal(err)
	}
	cert.Leaf, _ = x509.ParseCertificate(cert.Certificate[0])
	cur, a := &identity{cert: cert, ca: pool}, &Agent{}
	if a.usableIdentity(cur, pair(panel, "nod_a", time.Hour)) == nil {
		t.Error("another certificate of this node is refused")
	}
	for name, raw := range map[string][]byte{
		"the one in use": inUse,
		"expired":        pair(panel, "nod_a", -time.Hour),
		"another node":   pair(panel, "nod_b", time.Hour),
		"another panel":  pair(newFakePanel(t), "nod_a", time.Hour),
		"damaged":        []byte("-----BEGIN"),
	} {
		if a.usableIdentity(cur, raw) != nil {
			t.Errorf("%s: would be tried", name)
		}
	}
}

func TestANetworkFailureIsNotACertificateRefusal(t *testing.T) {
	for _, err := range []error{nil, io.EOF, errors.New("hello ack: unavailable: read tcp: connection reset by peer"),
		connect.NewError(connect.CodeUnavailable, errors.New("bad gateway"))} {
		if certRefused(err) {
			t.Errorf("%v counts as a refusal", err)
		}
	}
}
