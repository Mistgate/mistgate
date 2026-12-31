package agent

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
)

func leafFor(t *testing.T, name string, key crypto.Signer) *tls.Certificate {
	t.Helper()
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: serial, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func pinOf(cert *tls.Certificate) string {
	sum := sha256.Sum256(cert.Certificate[0])
	return hex.EncodeToString(sum[:])
}

// An exit is always shown the certificate with the ECDSA key and compares it with the reported pin, so a client that needs RSA
// must not change the pin, on the bridge's site, on a host's own site and in what the certificate source tells. A renewed
// certificate does change it.
func TestSitePinIsTheLeafAnExitIsShown(t *testing.T) {
	const name = "msk1.example.com"
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	first, second, renewed := leafFor(t, name, ecKey), leafFor(t, name, rsaKey), leafFor(t, name, ecKey)

	// Both certificates of the name wait in the ACME cache, as after a restart.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	for file, cert := range map[string]*tls.Certificate{name: first, name + "+rsa": second} {
		key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		entry := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})...)
		if err := os.WriteFile(filepath.Join(dir, "acme", file), entry, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	source := certs.New(dir)
	source.HTTPAddr, source.DirectoryURL = "127.0.0.1:0", "http://127.0.0.1:1/directory"
	cert, err := source.Acquire(context.Background(), "inb", plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: name})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Release("inb")
	var next atomic.Pointer[tls.Certificate] // set: the renewed certificate
	get := func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if c := next.Load(); c != nil {
			return c, nil
		}
		return cert.GetCertificate(h)
	}

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	_ = free.Close()
	bridgeSite := &bridgeSiteServer{}
	if err := bridgeSite.Sync(uint16(port), get, "", http.NotFoundHandler()); err != nil {
		t.Fatal(err)
	}
	defer bridgeSite.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ownSite := newHostSite(ln, get, http.NotFoundHandler(), sitehttp.ConfigureSiteHTTP2)
	defer ownSite.close()

	exit := &tls.Config{NextProtos: []string{"h2"}}
	needsRSA := &tls.Config{NextProtos: []string{"h2"}, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}}
	for site, s := range map[string]struct {
		addr string
		pin  func() string
	}{
		"bridge": {bridgeSite.ln.Addr().String(), bridgeSite.CertificatePin},
		"host":   {ln.Addr().String(), ownSite.pin},
	} {
		next.Store(nil)
		shown := func(client *tls.Config) string {
			t.Helper()
			cfg := client.Clone()
			cfg.ServerName, cfg.InsecureSkipVerify = name, true
			c, err := tls.Dial("tcp", s.addr, cfg)
			if err != nil {
				t.Fatalf("%s: %v", site, err)
			}
			defer c.Close()
			return pinOf(&tls.Certificate{Certificate: [][]byte{c.ConnectionState().PeerCertificates[0].Raw}})
		}
		if got := shown(exit); got != pinOf(first) || s.pin() != got {
			t.Fatalf("%s: an exit was shown %s, the pin is %s, want %s", site, got, s.pin(), pinOf(first))
		}
		if got := shown(needsRSA); got != pinOf(second) {
			t.Fatalf("%s: a client that needs RSA was shown %s, want %s", site, got, pinOf(second))
		}
		if s.pin() != pinOf(first) {
			t.Errorf("%s: a client that needs RSA changed the pin", site)
		}
		if got := cert.Info().PinSHA256; got != pinOf(first) {
			t.Errorf("%s: a client that needs RSA changed the pin of the certificate source to %s", site, got)
		}
		next.Store(renewed)
		if got := shown(exit); got != pinOf(renewed) || s.pin() != got {
			t.Errorf("%s: after a renewal an exit was shown %s, the pin is %s, want %s", site, got, s.pin(), pinOf(renewed))
		}
	}
}

// The bridge's port beside a Let's Encrypt server that has both certificates: the port shows its own one to everybody, and that
// is the pin the node reports, whoever called last.
func TestBridgePortPinBesideBothACMECertificates(t *testing.T) {
	const name = "msk1.example.com"
	acme := plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: name}
	b := newBridgePort(t, map[string]plugin.TLS{"inb_a": acme})
	b.cachedACME(name)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	entry := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafFor(t, name, rsaKey).Certificate[0]})...)
	if err := os.WriteFile(filepath.Join(b.dir, "acme", name+"+rsa"), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	b.source()
	pin := b.apply()
	if len(pin) != 64 {
		t.Fatalf("the site reports the pin %q", pin)
	}
	b.dial(pin)
	b.connected("the exit with the reported pin")
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(b.m.bridgeServe.Port)))
	needsRSA := &tls.Config{ServerName: name, InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}}
	if c, err := tls.Dial("tcp", addr, needsRSA); err == nil {
		_ = c.Close()
		t.Error("a client that needs RSA was given a certificate of the server")
	}
	c, err := tls.Dial("tcp", addr, &tls.Config{ServerName: name, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := pinOf(&tls.Certificate{Certificate: [][]byte{c.ConnectionState().PeerCertificates[0].Raw}}); got != pin || b.h.a.bridgeSite.CertificatePin() != pin {
		t.Errorf("the port shows %s and the node reports %s, want %s", got, b.h.a.bridgeSite.CertificatePin(), pin)
	}
	if s := b.state(); s.Conns != 2 {
		t.Errorf("the exit's connections: %+v", s)
	}
}
