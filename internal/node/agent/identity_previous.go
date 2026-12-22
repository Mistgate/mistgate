package agent

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
)

// The certificate a renewal replaces is kept until it expires. A panel restored from a backup taken before the renewal
// knows only that one: after refusalsBeforeOtherIdentity refusals of the certificate in a row the agent connects with
// the other stored one, and renews it at once. A current panel has revoked the replaced certificate, so nothing changes
// there: it is refused too, and after as many refusals the agent is back on the current one.
const (
	filePrevIdentity            = "identity.prev.pem" // like identity.pem
	refusalsBeforeOtherIdentity = 3
)

// certRefused reports whether the panel itself turned the node certificate down at the mTLS endpoint; a network
// failure says nothing about the certificate. (The link's refusal is its close status: handshakeLink.)
func certRefused(err error) bool {
	return err != nil && (connect.CodeOf(err) == connect.CodeUnauthenticated ||
		strings.Contains(err.Error(), "remote error: tls: bad certificate"))
}

// savePreviousIdentity keeps id beside the certificate that is about to replace it. A failure does not stop the renewal:
// the panel has issued the new certificate already and revokes this one within hours.
func (a *Agent) savePreviousIdentity(id *identity) {
	key, ok := id.cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || len(id.cert.Certificate) == 0 {
		return
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: id.cert.Certificate[0]})
	if err := writeFileAtomic(filepath.Join(a.cfg.StateDir, filePrevIdentity), identityPEM(key, string(certPEM)), 0o600); err != nil {
		a.log.Warn("previous certificate not saved", "code", "previous_certificate_not_saved", "err", err)
	}
}

// tryOtherIdentity runs before a connection attempt and switches to the other stored certificate when the panel keeps
// refusing the one in use. Only the memory changes: the files change when a renewal succeeds.
func (a *Agent) tryOtherIdentity() {
	if a.certRefusals.Load() < refusalsBeforeOtherIdentity {
		return
	}
	a.certRefusals.Store(0)
	cur := a.id.Load()
	for _, name := range []string{filePrevIdentity, fileIdentity} {
		raw, err := os.ReadFile(filepath.Join(a.cfg.StateDir, name))
		if err != nil {
			continue
		}
		next := a.usableIdentity(cur, raw)
		if next == nil {
			continue
		}
		next.previous = name == filePrevIdentity
		if a.id.CompareAndSwap(cur, next) {
			a.log.Warn("the panel does not accept the node certificate; trying the other stored one", "code", "certificate_fallback",
				"previous", next.previous, "not_after", next.notAfter().UTC())
		}
		return
	}
}

// usableIdentity is cur with the key and certificate in raw, or nil when they are the ones in use already, expired,
// from another panel or another node's (a state directory that was enrolled again).
func (a *Agent) usableIdentity(cur *identity, raw []byte) *identity {
	cert, err := tls.X509KeyPair(raw, raw)
	if err != nil || bytes.Equal(cert.Certificate[0], cur.cert.Certificate[0]) {
		return nil
	}
	if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
		return nil
	}
	if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: cur.ca, CurrentTime: a.now(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return nil
	}
	if len(cert.Leaf.URIs) != 1 || len(cur.cert.Leaf.URIs) != 1 || cert.Leaf.URIs[0].Path != cur.cert.Leaf.URIs[0].Path {
		return nil
	}
	next := *cur
	next.cert = cert
	return &next
}
