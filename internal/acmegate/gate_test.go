package acmegate

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

const name = "panel.example.com"

// refusingCA is an ACME server without a network that refuses every order.
type refusingCA struct{ orders atomic.Int32 }

func (ca *refusingCA) RoundTrip(r *http.Request) (*http.Response, error) {
	const base = "https://ca.test"
	w := httptest.NewRecorder()
	w.Header().Set("Replay-Nonce", "nonce")
	switch r.URL.Path {
	case "/directory":
		_, _ = io.WriteString(w, `{"newNonce":"`+base+`/nonce","newAccount":"`+base+`/account","newOrder":"`+base+`/order"}`)
	case "/account":
		w.Header().Set("Location", base+"/account/1")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"status":"valid"}`)
	case "/order":
		ca.orders.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"type":"urn:ietf:params:acme:error:unauthorized","detail":"refused by the test"}`)
	}
	return w.Result(), nil
}

func manager(ca *refusingCA, dir string) *autocert.Manager {
	return &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(name), Cache: autocert.DirCache(dir),
		Client: &acme.Client{DirectoryURL: "https://ca.test/directory", HTTPClient: &http.Client{Transport: ca}}}
}

// seed puts a certificate for name into the cache, as an earlier order would have.
func seed(t *testing.T, dir string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	entry := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	if err := os.WriteFile(filepath.Join(dir, name), entry, 0o600); err != nil {
		t.Fatal(err)
	}
}

var (
	only13  = &tls.Config{MinVersion: tls.VersionTLS13} // lists no cipher suite of TLS 1.2, like QUIC
	browser = &tls.Config{MinVersion: tls.VersionTLS12}
	old     = &tls.Config{MaxVersion: tls.VersionTLS12} // takes either key
	onlyRSA = &tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}}
)

func handshake(get getCertificate, name string, client *tls.Config) error {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		if tls.Server(b, &tls.Config{GetCertificate: get}).Handshake() != nil {
			b.Close()
		}
	}()
	cfg := client.Clone()
	cfg.ServerName, cfg.InsecureSkipVerify = name, true
	return tls.Client(a, cfg).Handshake()
}

// The pauses between the orders for a name that gets no certificate grow, as on a node.
func TestFailedOrderIsNotRepeatedByHandshakes(t *testing.T) {
	for kind, client := range map[string]*tls.Config{"ecdsa": browser, "rsa": onlyRSA} {
		synctest.Test(t, func(t *testing.T) {
			ca := &refusingCA{}
			var logged strings.Builder
			m := manager(ca, t.TempDir())
			only := m.HostPolicy // with or without the final dot, as the subscription host's policy
			m.HostPolicy = func(ctx context.Context, host string) error { return only(ctx, strings.TrimSuffix(host, ".")) }
			g := &gate{get: m.GetCertificate, policy: m.HostPolicy, log: slog.New(slog.NewTextHandler(&logged, nil)), failed: map[string]*failure{}}
			get := g.certificate
			for _, foreign := range []string{"stranger.example.com", ""} {
				if handshake(get, foreign, client) == nil {
					t.Fatalf("the name %q got a certificate", foreign)
				}
			}
			if n := ca.orders.Load(); n != 0 || len(g.failed) != 0 {
				t.Fatalf("%d orders and %d pauses for foreign names", n, len(g.failed))
			}
			hours := func(n int) int32 {
				before := ca.orders.Load()
				for i := range n * 60 * 6 {
					spelled := []byte(name) // every spelling is the same name
					for bit := range 5 {
						if i>>bit&1 == 1 {
							spelled[bit] -= 'a' - 'A'
						}
					}
					spelled = append(spelled, strings.Repeat("\u3002", i>>5%3)...)
					if handshake(get, string(spelled), client) == nil {
						t.Fatal("a certificate from a CA that refuses")
					}
					time.Sleep(10 * time.Second)
				}
				return ca.orders.Load() - before
			}
			if n := hours(1); n < 5 || n > 10 {
				t.Errorf("%s: %d orders in the first hour, want 5 to 10", kind, n)
			}
			if n := hours(24); n < 23 || n > 27 {
				t.Errorf("%s: %d orders in the next day, want about 24", kind, n)
			}
			if n := hours(48); n < 7 || n > 10 {
				t.Errorf("%s: %d orders in two days after the first, want about 8", kind, n)
			}
			// every pause is told with its reason, and no handshake adds a line of its own
			if lines := int32(strings.Count(logged.String(), "code=acme_order_failed")); lines < ca.orders.Load() || lines > ca.orders.Load()+3 ||
				!strings.Contains(logged.String(), "refused by the test") || !strings.Contains(logged.String(), "retry_in=6h0m0s") {
				t.Errorf("%s: %d lines in the log for %d orders", kind, lines, ca.orders.Load())
			}
		})
	}
}

// The error of the pause is the CA's, a validation gets through it, and the end of the trouble ends it.
func TestPauseEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ca := &refusingCA{}
		dir := t.TempDir()
		m := manager(ca, dir)
		get := Wrap(m.GetCertificate, m.HostPolicy, slog.New(slog.DiscardHandler))
		hello := &tls.ClientHelloInfo{ServerName: name, SupportedVersions: []uint16{tls.VersionTLS13}}
		for range 3 {
			if _, err := get(hello); err == nil || !strings.Contains(err.Error(), "refused by the test") {
				t.Fatalf("during the pause: %v", err)
			}
		}
		if _, err := get(hello); !strings.Contains(err.Error(), "waits until "+time.Now().Add(time.Minute).UTC().Format(time.RFC3339)) {
			t.Fatalf("the error of the pause does not say when it ends: %v", err)
		}
		if _, err := get(&tls.ClientHelloInfo{ServerName: name, SupportedProtos: []string{acme.ALPNProto}}); err == nil || !strings.Contains(err.Error(), "no token cert") {
			t.Fatalf("a validation during the pause: %v", err)
		}
		seed(t, dir)
		time.Sleep(time.Minute + time.Second)
		if _, err := get(hello); err != nil {
			t.Fatalf("after the pause: %v", err)
		}
	})
}

// Clients of TLS 1.3 and of TLS 1.2 with ECDSA are served with one certificate, whatever happens to the one with an RSA key.
func TestOneCertificateServesTLS13(t *testing.T) {
	ca := &refusingCA{}
	dir := t.TempDir()
	seed(t, dir)
	m := manager(ca, dir)
	get := Wrap(m.GetCertificate, m.HostPolicy, slog.New(slog.DiscardHandler))
	for range 2 {
		for _, client := range []*tls.Config{only13, browser, old} {
			if err := handshake(get, name, client); err != nil {
				t.Fatalf("a client from version %#x to %#x: %v", client.MinVersion, client.MaxVersion, err)
			}
		}
		if n := ca.orders.Load(); n > 1 {
			t.Fatalf("%d orders", n)
		}
		if handshake(get, name, onlyRSA) == nil { // its order is refused, and the others are served as before
			t.Fatal("a client without ECDSA got a certificate")
		}
	}
	if n := ca.orders.Load(); n != 1 {
		t.Fatalf("%d orders, want the one for the client without ECDSA", n)
	}
}
