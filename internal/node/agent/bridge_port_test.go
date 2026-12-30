package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	nodebridge "github.com/mistgate/mistgate/internal/node/bridge"
	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// bridgePort is an entry with a bridge site on a port of its own, and an exit that calls it the way the panel tells it to:
// with the site's pin and no name.
type bridgePort struct {
	t      *testing.T
	h      *harness
	dir    string
	m      *model
	dialer *nodebridge.Dialer
}

func newBridgePort(t *testing.T, inbounds map[string]plugin.TLS) *bridgePort {
	t.Helper()
	h := newHarness(t, harnessOpts{noStart: true})
	b := &bridgePort{t: t, h: h, dir: t.TempDir(), m: newModel()}
	for id, spec := range inbounds {
		b.m.inbounds[id] = &inbound{spec: plugin.InboundSpec{ID: id, Protocol: "hysteria2", Enabled: true, Listen: plugin.Listen{Network: "udp", Port: 443}, TLS: spec}}
	}
	b.source()
	for try := 0; ; try++ { // another package's test may take the free port first
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		b.m.bridgeServe = &plugin.BridgeServe{Port: uint16(ln.Addr().(*net.TCPAddr).Port), Path: "/private-bridge-path", ExitNodeIDs: []string{"nod_de1"}}
		_ = ln.Close()
		if h.a.syncBridgeServe(context.Background(), b.m); h.a.bridgeServeError == "" {
			break
		} else if try == 9 {
			t.Fatalf("no port for the bridge's site: %s", h.a.bridgeServeError)
		}
	}
	identity := issueBridgePeerIdentity(t, h.panel, "nod_de1")
	b.dialer = nodebridge.NewDialer(func() nodebridge.DialIdentity { return identity })
	t.Cleanup(func() {
		b.dialer.Close()
		h.a.clearBridgeServe()
	})
	return b
}

// source is the certificate source of an agent that has just started. The CA cannot be reached, as nothing needs it here.
func (b *bridgePort) source() *certs.Source {
	s := certs.New(b.dir)
	s.HTTPAddr, s.DirectoryURL = "127.0.0.1:0", "http://127.0.0.1:1/directory"
	b.h.a.cfg.Certs = s
	return s
}

// apply is the bridge's part of an apply; it returns the pin the entry reports.
func (b *bridgePort) apply() string {
	b.t.Helper()
	b.h.a.syncBridgeServe(context.Background(), b.m)
	if b.h.a.bridgeServeError != "" {
		b.t.Fatalf("the bridge's site: %s", b.h.a.bridgeServeError)
	}
	return b.h.a.bridgeSite.CertificatePin()
}

// applyAsBefore is what an entry did before: the certificate of the first server with TLS, whatever gives it.
func (b *bridgePort) applyAsBefore(cert engine.Cert) string {
	b.t.Helper()
	b.apply()
	if err := b.h.a.bridgeSite.Sync(b.m.bridgeServe.Port, cert.GetCertificate, certificatePin(cert), b.h.a.bridgeEntry.Handler(b.h.a.decoySite.Handler())); err != nil {
		b.t.Fatal(err)
	}
	return b.h.a.bridgeSite.CertificatePin()
}

// restart is the entry's agent stopped and started again: every connection of the exit is gone.
func (b *bridgePort) restart() string {
	b.t.Helper()
	b.h.a.clearBridgeServe()
	b.waitState("the entry's restart", func(s nodebridge.DialState) bool { return s.Conns == 0 })
	b.source()
	return b.apply()
}

func (b *bridgePort) dial(pin string) {
	b.dialer.Sync(context.Background(), []nodebridge.DialSpec{{Dial: plugin.BridgeDial{EntryNodeID: "nod_msk1", Host: "127.0.0.1", Port: b.m.bridgeServe.Port,
		PinSHA256: pin, Path: b.m.bridgeServe.Path, Pool: 2, Targets: []plugin.BridgeTarget{{RelayID: "rly_a", Network: "tcp", Port: 4443}}}}})
}

func (b *bridgePort) state() nodebridge.DialState {
	for _, s := range b.dialer.States() {
		return s
	}
	return nodebridge.DialState{}
}

func (b *bridgePort) waitState(what string, ok func(nodebridge.DialState) bool) {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok(b.state()) {
			return
		}
	}
	b.t.Fatalf("%s: the exit's state is %+v", what, b.state())
}

func (b *bridgePort) connected(when string) {
	b.t.Helper()
	b.waitState(when, func(s nodebridge.DialState) bool { return s.Conns == 2 })
}

// cachedACME puts a certificate of the name into the ACME cache, as on a node that has had one for long.
func (b *bridgePort) cachedACME(name string) {
	b.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		b.t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		b.t.Fatal(err)
	}
	file := filepath.Join(b.dir, "acme", name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(file, append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

// A bridge site on its own port works on an entry whose server has a Let's Encrypt certificate: updating the entry is enough,
// and the port tells a stranger neither the node's name nor the names of its servers.
func TestBridgePortOnAnEntryWithACMECertificate(t *testing.T) {
	const name, other = "msk1.example.com", "front.example.net"
	acme := plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: name}
	b := newBridgePort(t, map[string]plugin.TLS{"inb_a": acme, "inb_b": {Mode: plugin.TLSSelfSigned, ServerName: other}})
	b.cachedACME(name)
	cert, err := b.source().Acquire(context.Background(), "inb_a", acme)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.GetCertificate(&tls.ClientHelloInfo{ServerName: name, SupportedVersions: []uint16{tls.VersionTLS13}, CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}}); err != nil {
		t.Fatal(err)
	}

	// Any exit with an entry not updated yet: the site refuses a call without a name.
	before := b.applyAsBefore(cert)
	b.dial(before)
	b.waitState("the entry before the update", func(s nodebridge.DialState) bool { return s.Conns == 0 && s.Error == "connect" })

	// The entry is updated, the exit is not. The pin is another one: the exit refuses the site until it is told.
	after := b.restart()
	if after == before || len(after) != 64 {
		t.Fatalf("the pin after the update is %q, before it %q", after, before)
	}
	b.waitState("the updated entry with the old pin", func(s nodebridge.DialState) bool { return s.Conns == 0 && s.Error == "pin_mismatch" })
	b.dial(after)
	b.connected("after the new pin")

	for _, sni := range []string{"", name, other, bridgeSiteCertName} {
		c, err := tls.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(b.m.bridgeServe.Port))), &tls.Config{ServerName: sni, InsecureSkipVerify: true, NextProtos: []string{"h2"}})
		if err != nil {
			t.Fatalf("a stranger with the name %q: %v", sni, err)
		}
		leaf := c.ConnectionState().PeerCertificates[0]
		_ = c.Close()
		if text := leaf.Subject.String() + strings.Join(leaf.DNSNames, " "); strings.Contains(text, name) || strings.Contains(text, other) || !strings.Contains(text, bridgeSiteCertName) {
			t.Errorf("a stranger with the name %q is shown %q", sni, text)
		}
	}

	if again := b.restart(); again != after {
		t.Fatalf("the pin after a restart is %s, want %s", again, after)
	}
	b.connected("after a restart, with nothing told to the exit")
}

// A bridge that works keeps its pin through the entry's update, and a change of the certificate reaches the exit while its
// connections still stand.
func TestBridgePortKeepsAWorkingBridge(t *testing.T) {
	own := plugin.TLS{Mode: plugin.TLSSelfSigned, ServerName: "front.example.net"}
	b := newBridgePort(t, map[string]plugin.TLS{"inb_b": own})
	cert, err := b.source().Acquire(context.Background(), "inb_b", own)
	if err != nil {
		t.Fatal(err)
	}
	before := b.applyAsBefore(cert)
	b.dial(before)
	b.connected("the entry before the update")
	if after := b.restart(); after != before {
		t.Fatalf("the update changed the pin of a working bridge from %s to %s", before, after)
	}
	b.connected("the updated entry, with nothing told to the exit")

	// The owner gives the server a Let's Encrypt certificate: the site takes its own one.
	b.m.inbounds["inb_b"].spec.TLS = plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: "msk1.example.com"}
	changed := b.apply()
	if changed == before {
		t.Fatal("the site kept the certificate of a server that has another one now")
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s := b.state(); s.Conns != 2 {
			t.Fatalf("the change of the certificate broke the exit's connections: %+v", s)
		}
	}
	b.dial(changed)
	b.connected("after the new pin")
}
