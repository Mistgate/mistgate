//go:build !js

package subhost

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/crypto/acme/autocert"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/node/bridge"
)

func panelTestCert(t *testing.T, name string, now time.Time) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func (e *env) seePanelCert(domain string) {
	e.t.Helper()
	e.svc.tun.seen(domain, panelTestCert(e.t, domain, e.now))
}

func TestPanelReadinessRejectsUnusableCertificate(t *testing.T) {
	e := newEnv(t)
	const domain = "sub.example.com"
	cache := autocert.DirCache(t.TempDir())
	e.svc.tun.acme.Cache = cache
	put := func(cert *tls.Certificate, key *ecdsa.PrivateKey) {
		t.Helper()
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := pem.Encode(&buf, &pem.Block{Type: "EC PRIVATE KEY", Bytes: der}); err != nil {
			t.Fatal(err)
		}
		if err := pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}); err != nil {
			t.Fatal(err)
		}
		if err := cache.Put(e.ctx, domain, buf.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name, certName string
		issued         time.Time
		wrongKey       bool
		ready          bool
	}{
		{name: "expired", certName: domain, issued: e.now.Add(-2 * time.Hour)},
		{name: "future", certName: domain, issued: e.now.Add(2 * time.Hour)},
		{name: "wrong hostname", certName: "other.example.com", issued: e.now},
		{name: "wrong key", certName: domain, issued: e.now, wrongKey: true},
		{name: "usable", certName: domain, issued: e.now, ready: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cert := panelTestCert(t, tt.certName, tt.issued)
			key := cert.PrivateKey.(*ecdsa.PrivateKey)
			if tt.wrongKey {
				key = panelTestCert(t, domain, e.now).PrivateKey.(*ecdsa.PrivateKey)
			}
			put(cert, key)
			if got := e.svc.panelCert(e.ctx, domain); got != tt.ready {
				t.Fatalf("certificate ready = %v, want %v", got, tt.ready)
			}
		})
	}
	e.svc.tun.acme.Cache = nil
	e.seePanelCert(domain)
	if !e.svc.panelCert(e.ctx, domain) {
		t.Fatal("a valid certificate obtained by the panel did not count")
	}
	e.clock.Add(int64((2 * time.Hour) / time.Second))
	now := e.svc.cfg.Now()
	renewed := panelTestCert(t, domain, now)
	put(renewed, renewed.PrivateKey.(*ecdsa.PrivateKey))
	e.svc.tun.acme.Cache = cache
	if e.svc.panelCert(e.ctx, domain) {
		t.Fatal("a previously seen certificate still counts after expiry")
	}
	e.svc.tun.seen(domain, panelTestCert(t, "wrong.example.com", now))
	if e.svc.panelCert(e.ctx, domain) {
		t.Fatal("a newly obtained certificate for another name counted")
	}
	e.svc.tun.seen(domain, renewed)
	if !e.svc.panelCert(e.ctx, domain) {
		t.Fatal("a renewed certificate did not count")
	}
}

func TestCutoverWaitsForNewlyEnrolledLegacyAgent(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(e.svc.Close)
	const domain = "sub.example.com"
	host := e.node("host", "203.0.113.1", allCaps, true)
	e.fl.target = func(string, string, string) (string, string, string, bool, bool) {
		return "127.0.0.1", "de1.example.com", "", true, true
	}
	e.fl.status = map[string]*agentv1.SubHostStatus{host: {}}
	e.svc.upSeam = func(string) bool { return true }
	publishCAA(e.svc, domain)
	e.seePanelCert(domain)
	if err := e.set(host, domain, true); err != nil {
		t.Fatal(err)
	}
	legacy := e.node("legacy", "203.0.113.2", nil, true)
	e.svc.checkReady(e.ctx)
	g, err := e.rpc.GetSubscriptionHost(e.ctx, connect.NewRequest(&subhostv1.GetSubscriptionHostRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	h := g.Msg.Host
	if h.Ready || e.addr.PublicURL() != "https://old.example" || len(h.LackingLink) != 1 || h.LackingLink[0].GetNodeId() != legacy {
		t.Fatalf("legacy agent must prevent cutover and remain visible, got %v", h)
	}
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE node SET agent_caps = ? WHERE id = ?`, strings.Join(allCaps, " "), legacy); err != nil {
		t.Fatal(err)
	}
	e.svc.checkReady(e.ctx)
	if e.addr.PublicURL() != "https://"+domain {
		t.Fatal("did not switch to the subdomain after the last agent gained support")
	}
}

func TestRestartRedialsSuccessorWithoutSiteStatus(t *testing.T) {
	e := newEnv(t)
	t.Cleanup(e.svc.Close)
	a := e.node("a", "203.0.113.1", allCaps, true)
	b := e.node("b", "203.0.113.2", allCaps, true)
	e.fl.specs[b] = nil // the successor serves its own site
	if err := e.set(a, "sub.example.com", true); err != nil {
		t.Fatal(err)
	}
	e.ready()
	const site = "next.example.com"
	if _, err := e.rpc.StartSubscriptionHostMove(e.ctx, connect.NewRequest(&subhostv1.StartSubscriptionHostMoveRequest{NodeId: b, SiteName: site})); err != nil {
		t.Fatal(err)
	}
	fl := &fakeFleet{target: func(id, siteName, _ string) (string, string, string, bool, bool) {
		if id == b && siteName == site {
			return "127.0.0.1", siteName, "", false, false // explicit site persisted; no agent status or pin yet
		}
		return "", "", "", false, false
	}}
	cfg := e.svc.cfg
	cfg.Fleet, cfg.HostPort = fl, 1
	again := New(cfg)
	t.Cleanup(again.Close)
	if err := again.Load(e.ctx); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []*bridge.Dialer{again.tun.dialer, again.tun.control} {
		states := pool.States()
		if len(states) != 1 || states[0].PeerNodeID != b || states[0].Error == "no_verification" {
			t.Fatalf("did not start dialing the successor with public verification: %+v", states)
		}
	}
}
