package certs

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mistgate/mistgate/internal/plugin"
)

// fakeCA is an ACME server without a network (it is the client's RoundTripper) that has already validated every name.
type fakeCA struct {
	mu          sync.Mutex
	key         *ecdsa.PrivateKey
	refuseRSA   bool
	refuseECDSA bool
	rsa, ecdsa  int // certificates asked for, by the kind of key
	chain       []byte
}

func (ca *fakeCA) RoundTrip(r *http.Request) (*http.Response, error) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	const base = "https://ca.test"
	w := httptest.NewRecorder()
	w.Header().Set("Replay-Nonce", "nonce")
	reply := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	switch r.URL.Path {
	case "/directory":
		reply(200, map[string]string{"newNonce": base + "/nonce", "newAccount": base + "/account", "newOrder": base + "/order"})
	case "/account":
		w.Header().Set("Location", base+"/account/1")
		reply(201, map[string]string{"status": "valid"})
	case "/order":
		w.Header().Set("Location", base+"/order/1")
		reply(201, map[string]string{"status": "ready", "finalize": base + "/finalize"})
	case "/finalize":
		csr, err := csrOf(r.Body)
		if err != nil {
			return nil, err
		}
		_, isRSA := csr.PublicKey.(*rsa.PublicKey)
		refuse := ca.refuseECDSA
		if isRSA {
			ca.rsa++
			refuse = ca.refuseRSA
		} else {
			ca.ecdsa++
		}
		if refuse {
			reply(403, map[string]string{"type": "urn:ietf:params:acme:error:unauthorized", "detail": "refused by the test"})
			break
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(int64(ca.rsa + ca.ecdsa)), Subject: pkix.Name{CommonName: csr.DNSNames[0]}, DNSNames: csr.DNSNames,
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, csr.PublicKey, ca.key)
		if err != nil {
			return nil, err
		}
		ca.chain = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		w.Header().Set("Location", base+"/order/1")
		reply(200, map[string]string{"status": "valid", "certificate": base + "/certificate"})
	case "/certificate":
		_, _ = w.Write(ca.chain)
	}
	return w.Result(), nil
}

func (ca *fakeCA) asked() (rsa, ecdsa int) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	return ca.rsa, ca.ecdsa
}

func (ca *fakeCA) refuse(rsa, ecdsa bool) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	ca.refuseRSA, ca.refuseECDSA = rsa, ecdsa
}

func csrOf(body io.Reader) (*x509.CertificateRequest, error) {
	var jws struct{ Payload string }
	if err := json.NewDecoder(body).Decode(&jws); err != nil {
		return nil, err
	}
	payload, err := base64.RawURLEncoding.DecodeString(jws.Payload)
	if err != nil {
		return nil, err
	}
	var req struct{ CSR string }
	if err := json.NewDecoder(bytes.NewReader(payload)).Decode(&req); err != nil {
		return nil, err
	}
	der, err := base64.RawURLEncoding.DecodeString(req.CSR)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificateRequest(der)
}

var (
	only13  = &tls.Config{MinVersion: tls.VersionTLS13} // lists no cipher suite of TLS 1.2, like QUIC
	browser = &tls.Config{MinVersion: tls.VersionTLS12}
	old     = &tls.Config{MaxVersion: tls.VersionTLS12} // takes either key
	onlyRSA = &tls.Config{MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}}
)

// handshake is a real one over a pipe; it returns the certificate the client was shown.
func handshake(get func(*tls.ClientHelloInfo) (*tls.Certificate, error), name string, client *tls.Config) (*x509.Certificate, error) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	srv := tls.Server(b, &tls.Config{GetCertificate: get})
	go func() {
		if srv.Handshake() != nil {
			b.Close()
		}
	}()
	cfg := client.Clone()
	cfg.ServerName, cfg.InsecureSkipVerify = name, true
	c := tls.Client(a, cfg)
	if err := c.Handshake(); err != nil {
		return nil, err
	}
	return c.ConnectionState().PeerCertificates[0], nil
}

func secondKeySource(t *testing.T, ca *fakeCA) (*Source, func(*tls.ClientHelloInfo) (*tls.Certificate, error)) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca.key = key
	s := New(t.TempDir())
	s.HTTPAddr = "127.0.0.1:-1" // no listener: the test runs on a fake clock
	s.DirectoryURL = "https://ca.test/directory"
	was := http.DefaultTransport // what the ACME client goes through; set before the first order can start
	http.DefaultTransport = ca
	t.Cleanup(func() { http.DefaultTransport = was })
	c, err := s.Acquire(context.Background(), "inb", plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: "node.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return s, c.GetCertificate
}

// A client that speaks only TLS 1.3 gets the certificate the node has.
func TestTLS13ClientNeedsNoSecondCertificate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ca := &fakeCA{refuseRSA: true}
		s, get := secondKeySource(t, ca)
		defer s.Release("inb")
		// The first one comes before warmUp's first try.
		for range 100 {
			for _, client := range []*tls.Config{only13, browser} {
				if leaf, err := handshake(get, "node.example.com", client); err != nil || leaf.PublicKeyAlgorithm != x509.ECDSA {
					t.Fatalf("a client from version %#x: %v, %v", client.MinVersion, leaf, err)
				}
			}
			time.Sleep(time.Minute)
		}
		if r, e := ca.asked(); r != 0 || e != 1 {
			t.Errorf("%d RSA and %d ECDSA certificates asked for, want 0 and 1", r, e)
		}
	})
}

// The certificate with an RSA key, for clients without ECDSA: the pauses after a failed order grow.
func TestSecondCertificatePausesGrow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ca := &fakeCA{refuseRSA: true}
		s, get := secondKeySource(t, ca)
		defer s.Release("inb")
		time.Sleep(4 * time.Second) // warmUp's first try
		// A name that is not ours is refused, asks for nothing and starts no pause.
		for _, name := range []string{"stranger.example.com", ""} {
			for _, client := range []*tls.Config{only13, onlyRSA} {
				if _, err := handshake(get, name, client); err == nil {
					t.Fatalf("the name %q got a certificate", name)
				}
			}
		}
		second := &s.entryFor("node.example.com").second
		if r, e := ca.asked(); r != 0 || e != 1 || second.paused() {
			t.Fatalf("after foreign names: %d RSA and %d ECDSA certificates asked for, want 0 and 1; paused %v", r, e, second.paused())
		}

		// Several clients at once share the order and its failure: one pause, not one doubling each.
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() { _, _ = handshake(get, "node.example.com", onlyRSA) })
		}
		wg.Wait()
		if second.delay != 2*firstDelay {
			t.Errorf("the pause after one failed order is %v, want %v", second.delay, 2*firstDelay)
		}

		for range 6 * 60 * 6 { // six hours, a client of each kind every ten seconds
			if _, err := handshake(get, "node.example.com", onlyRSA); err == nil {
				t.Fatal("a client without ECDSA connected while RSA orders are refused")
			}
			for _, client := range []*tls.Config{only13, old} {
				if _, err := handshake(get, "stranger.example.com", client); err == nil {
					t.Fatal("a foreign name got a certificate during the pause")
				}
			}
			if _, err := handshake(get, "node.example.com", only13); err != nil {
				t.Fatalf("a client of TLS 1.3 while RSA orders are refused: %v", err)
			}
			time.Sleep(10 * time.Second)
		}
		r, e := ca.asked()
		if r < 10 || r > 20 || e != 1 {
			t.Errorf("six hours of refusals: %d RSA and %d ECDSA certificates asked for, want 10 to 20 and 1", r, e)
		}

		// The order works again: the next try gets the certificate, and nothing is asked for after that.
		ca.refuse(false, false)
		time.Sleep(time.Hour + time.Second)
		for range 100 {
			if leaf, err := handshake(get, "node.example.com", onlyRSA); err != nil || leaf.PublicKeyAlgorithm != x509.RSA {
				t.Fatalf("after the order works again: %v, %v", leaf, err)
			}
			if leaf, err := handshake(get, "node.example.com", only13); err != nil || leaf.PublicKeyAlgorithm != x509.ECDSA {
				t.Fatalf("a client of TLS 1.3: %v, %v", leaf, err)
			}
			time.Sleep(time.Minute)
		}
		if r2, e2 := ca.asked(); r2 != r+1 || e2 != 1 {
			t.Errorf("after the order works again: %d RSA and %d ECDSA certificates asked for, want %d and 1", r2, e2, r+1)
		}
	})
}

// The first certificate and its renewal keep their own timing, whatever happens to the second one.
func TestSecondCertificateLeavesTheFirstAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ca := &fakeCA{refuseRSA: true, refuseECDSA: true}
		s, get := secondKeySource(t, ca)
		defer s.Release("inb")
		// A client that needs RSA, before warmUp's first try, does not start the first order.
		if _, err := handshake(get, "node.example.com", onlyRSA); err == nil {
			t.Fatal("a certificate from a CA that refuses")
		}
		if r, e := ca.asked(); r != 1 || e != 0 {
			t.Fatalf("before the first try: %d RSA and %d ECDSA certificates asked for, want 1 and 0", r, e)
		}
		time.Sleep(4 * time.Second)
		for _, client := range []*tls.Config{only13, onlyRSA} {
			if _, err := handshake(get, "node.example.com", client); err == nil || s.LastError("inb") == "" {
				t.Fatalf("a handshake without a first certificate: %v, LastError %q", err, s.LastError("inb"))
			}
		}
		if r, e := ca.asked(); r != 1 || e != 1 {
			t.Fatalf("while the first one fails: %d RSA and %d ECDSA certificates asked for, want 1 and 1", r, e)
		}
		ca.refuse(true, false)
		time.Sleep(time.Hour)
		_, _ = handshake(get, "node.example.com", onlyRSA) // starts and loses the RSA order
		first, err := handshake(get, "node.example.com", only13)
		if err != nil || s.LastError("inb") != "" {
			t.Fatalf("after the first certificate: %v, LastError %q", err, s.LastError("inb"))
		}
		time.Sleep(61 * 24 * time.Hour) // of 90; renewed at 60
		renewed, err := handshake(get, "node.example.com", only13)
		if err != nil || !renewed.NotAfter.After(first.NotAfter) {
			t.Fatalf("the first certificate was not renewed: %v", err)
		}
	})
}
