// Package acmegate decides how often a name that gets no certificate is asked for again (Delay), and stands between the TLS
// handshakes and an autocert.Manager for those who let the handshakes start the orders (Wrap).
package acmegate

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/net/idna"
)

// Delay is the pause before the next try: it doubles, up to a cap that grows with how long the name has been failing.
// The cap has to grow: kept at ten minutes, a name that keeps failing goes past what the CA allows, and it then refuses the
// name for a time even after the owner has corrected it.
func Delay(prev, failing time.Duration) time.Duration {
	limit := 10 * time.Minute
	switch {
	case failing >= 24*time.Hour:
		limit = 6 * time.Hour
	case failing >= time.Hour:
		limit = time.Hour
	}
	return min(prev*2, limit)
}

type getCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error)

type gate struct {
	get    getCertificate
	policy autocert.HostPolicy
	log    *slog.Logger

	mu     sync.Mutex
	failed map[string]*failure // by name and kind of key; only names the policy accepts
}

type failure struct {
	err          error
	since, until time.Time
	delay        time.Duration
}

// Wrap is get (an autocert.Manager's GetCertificate, whose HostPolicy is policy) with two changes. After a failed order the next
// one waits for Delay (the log says why and for how long; a restart forgets it), and handshakes get the error until then. And a
// client of TLS 1.3 gets the certificate with the ECDSA key if its signature schemes take one. Do not judge such a client by
// its cipher suites: they do not name the kind of key, and one certificate has to serve everybody who takes ECDSA.
func Wrap(get getCertificate, policy autocert.HostPolicy, log *slog.Logger) getCertificate {
	g := &gate{get: get, policy: policy, log: log, failed: map[string]*failure{}}
	return g.certificate
}

func (g *gate) certificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	// a TLS-ALPN-01 validation is part of an order that is running now
	if len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto {
		return g.get(hello)
	}
	name, err := idna.Lookup.ToASCII(strings.TrimSuffix(hello.ServerName, ".")) // as autocert reads it
	if err != nil {
		return nil, err
	}
	name = strings.TrimRight(name, ".") // ToASCII makes them of the other full stops
	if err := g.policy(context.Background(), name); err != nil {
		return nil, err
	}
	// What autocert is asked with: a hello for the one kind of key or, without cipher suites, for the other.
	ask, key := &tls.ClientHelloInfo{ServerName: name}, name+"+rsa"
	if takesECDSA(hello) {
		ask.CipherSuites, key = []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}, name
	}
	if err := g.pausedBy(key); err != nil {
		return nil, err
	}
	cert, err := g.get(ask)
	g.done(key, err)
	return cert, err
}

func (g *gate) pausedBy(key string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if f := g.failed[key]; f != nil && time.Now().Before(f.until) {
		return fmt.Errorf("the last order failed, the next one waits until %s: %w", f.until.UTC().Format(time.RFC3339), f.err)
	}
	return nil
}

func (g *gate) done(key string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil {
		delete(g.failed, key)
		return
	}
	now := time.Now()
	f := g.failed[key]
	if f == nil {
		f = &failure{since: now, delay: 30 * time.Second} // the first pause is a minute, as long as autocert keeps a failure
		g.failed[key] = f
	}
	if now.Before(f.until) {
		return // another handshake that waited for the same order was here first
	}
	f.err = err
	f.delay = Delay(f.delay, now.Sub(f.since))
	f.until = now.Add(f.delay)
	g.log.Warn("no certificate from the CA", "code", "acme_order_failed", "certificate", key, "err", err, "retry_in", f.delay)
}

// takesECDSA: TLS 1.3 does not tie the key of the certificate to the cipher suite.
func takesECDSA(h *tls.ClientHelloInfo) bool {
	if h.SignatureSchemes != nil && !slices.Contains(h.SignatureSchemes, tls.ECDSAWithP256AndSHA256) {
		return false
	}
	if slices.Contains(h.SupportedVersions, tls.VersionTLS13) {
		return true
	}
	if h.SupportedCurves != nil && !slices.Contains(h.SupportedCurves, tls.CurveP256) {
		return false
	}
	return slices.ContainsFunc(h.CipherSuites, func(id uint16) bool {
		switch id {
		case tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA, tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA:
			return true
		}
		return false
	})
}
