package vless

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/plugin"
)

const cdnTestHost = "cdn.example.org"

// withCDN puts a CDN host into the settings of a TLS spec.
func withCDN(spec plugin.InboundSpec, host string) plugin.InboundSpec {
	spec.Settings = []byte(strings.Replace(string(spec.Settings), `"security":"tls"`, `"security":"tls","cdn":{"host":"`+host+`"}`, 1))
	return spec
}

// issuedSource is the node's real certificate source with a certificate of tlsTestServerName already in its ACME cache. The
// CA is a local server: asked counts what it is asked.
func issuedSource(t *testing.T) (src *certs.Source, asked *atomic.Int32) {
	t.Helper()
	asked = new(atomic.Int32)
	ca := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(ca.Close)
	dir := t.TempDir()
	leaf := selfSignedCert(t, tlsTestServerName)
	key, err := x509.MarshalPKCS8PrivateKey(leaf.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	// autocert's cache entry: the key, then the chain
	entry := append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Certificate[0]})...)
	if err := os.MkdirAll(filepath.Join(dir, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acme", tlsTestServerName), entry, 0o600); err != nil {
		t.Fatal(err)
	}
	src = certs.New(dir)
	src.DirectoryURL, src.HTTPAddr = ca.URL, "127.0.0.1:0"
	return src, asked
}

func dialFront(port uint16, sni string, protos ...string) (*tls.Conn, error) {
	return tls.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), &tls.Config{
		ServerName: sni, InsecureSkipVerify: true, NextProtos: protos,
	})
}

// A CDN asks the origin for the CDN host. The node holds a Let's Encrypt certificate of its own name only, and presents it.
func TestCDNHostGetsTheCertificateOfTheNodesName(t *testing.T) {
	for _, tc := range []struct {
		name, cdn, sni string
		ok, foreign    bool
	}{
		{name: "the node's name", cdn: cdnTestHost, sni: tlsTestServerName, ok: true},
		{name: "the CDN host", cdn: cdnTestHost, sni: cdnTestHost, ok: true},
		{name: "the CDN host in capitals", cdn: cdnTestHost, sni: "CDN.example.ORG", ok: true},
		{name: "a third name", cdn: cdnTestHost, sni: "other.example.org", foreign: true},
		{name: "a name under the CDN host", cdn: cdnTestHost, sni: "a." + cdnTestHost, foreign: true},
		{name: "no name", cdn: cdnTestHost, sni: "", foreign: true},
		{name: "no CDN host is set", cdn: "", sni: cdnTestHost, foreign: true},
		{name: "no CDN host and no name", cdn: "", sni: "", foreign: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newTLSRuntimeFixture(t)
			src, asked := issuedSource(t)
			f.engine.env.Certs = src
			spec := withCDN(f.tlsSpec("inb_de1", "xhttp", "packet-up"), tc.cdn)
			if _, err := f.engine.Apply(context.Background(), spec, nil); err != nil {
				t.Fatal(err)
			}
			conn, err := dialFront(spec.Listen.Port, tc.sni, "h2")
			if (err == nil) != tc.ok {
				t.Fatalf("handshake with SNI %q: %v, want ok=%v", tc.sni, err, tc.ok)
			}
			if err == nil {
				defer conn.Close()
				if err := conn.ConnectionState().PeerCertificates[0].VerifyHostname(tlsTestServerName); err != nil {
					t.Fatalf("not the certificate of the node's name: %v", err)
				}
			}
			c := f.engine.handshakeCounters(spec.ID)
			if hellos, foreign := c.hellos.Load(), c.hellosForeign.Load(); hellos != 1 || (foreign == 1) != tc.foreign {
				t.Fatalf("counted %d hellos, %d foreign; want 1, foreign=%v", hellos, foreign, tc.foreign)
			}
			if n := asked.Load(); n != 0 {
				t.Fatalf("the CA was asked %d times", n)
			}
		})
	}
}

// A TLS-ALPN-01 validation keeps the name it asks for: only a hello of the CDN's own connection is answered for another one.
func TestCDNHostLeavesACMEValidationAlone(t *testing.T) {
	f, source := newTLSRuntimeFixture(t)
	source.setIssued()
	spec := withCDN(f.tlsSpec("inb_de1", "xhttp", "packet-up"), cdnTestHost)
	if _, err := f.engine.Apply(context.Background(), spec, nil); err != nil {
		t.Fatal(err)
	}
	for _, hello := range []struct{ sni, proto, want string }{
		{cdnTestHost, "acme-tls/1", cdnTestHost},
		{tlsTestServerName, "acme-tls/1", tlsTestServerName},
		{cdnTestHost, "h2", tlsTestServerName},
	} {
		conn, err := dialFront(spec.Listen.Port, hello.sni, hello.proto)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		seen := source.acmeHellos()
		if got := seen[len(seen)-1].ServerName; got != hello.want {
			t.Errorf("%s for %s reached the certificate source as %q, want %q", hello.proto, hello.sni, got, hello.want)
		}
	}
}
