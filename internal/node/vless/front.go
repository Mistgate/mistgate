package vless

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pires/go-proxyproto"
	utls "github.com/refraction-networking/utls"
	xtlsreality "github.com/xtls/reality"
	"golang.org/x/crypto/acme"

	"github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/nets"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
)

// selfTarget is the wire value of reality.target that makes REALITY forward everyone who is not a client to the node's own
// site (design/vless.md section 7.5).
const selfTarget = "self"

// site is the node's own HTTPS site on an internal socket: the REALITY target of a "self" inbound. It serves the same
// handler as the Hysteria2 site (Env.Masquerade), with the certificate of the node's name from the shared certificate
// source, so a visitor of TCP 443 sees one site whichever of the two protocols holds the port. REALITY splices every
// connection that is not a client (a browser, a scanner, Let's Encrypt's TLS-ALPN-01 validation) to this listener raw, so
// the node answers all of them itself.
type site struct {
	network, addr string
	ln            net.Listener
	srv           *http.Server
	cleanup       func()
}

// startSite listens on a fresh internal socket and serves the site. It must be up before the REALITY listener starts: the
// first thing that listener does is to measure the target's post-handshake records, and a target that does not answer
// leaves empty lengths for the life of the process (design/vless.md section 7.5).
//
// REALITY opens every connection it passes on with a PROXY v2 header of the visitor's address (Xver 2 in buildCoreConfig),
// whether its inbound binds the port or accepts from a shared one, and the site reads it: its handler sees the visitor, not
// the internal socket. Only this socket trusts the header, and only REALITY and measureSiteRecords (which sends none) dial
// it; a header a visitor sends itself comes after REALITY's and reaches TLS as garbage.
func startSite(id string, cert func(*tls.ClientHelloInfo) (*tls.Certificate, error), h http.Handler) (*site, error) {
	network, addr, cleanup, err := siteSocketFn(id)
	if err != nil {
		return nil, err
	}
	raw, err := net.Listen(network, addr)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("site listener: %w", err)
	}
	ln := &proxyproto.Listener{Listener: raw, ConnPolicy: func(proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) { return proxyproto.USE, nil }}
	srv := &http.Server{
		Handler: h,
		TLSConfig: &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: cert,
			// acme-tls/1 lets the node answer TLS-ALPN-01 here (the certificate source routes it by name).
			NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
		},
		// Same bounds as the Hysteria2 site: the listener faces whatever REALITY passes on, scanners included.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	if err := sitehttp.ConfigureSiteHTTP2(srv); err != nil {
		cleanup()
		_ = ln.Close()
		return nil, fmt.Errorf("configure HTTPS site: %w", err)
	}
	go srv.ServeTLS(ln, "", "")
	return &site{network: network, addr: addr, ln: ln, srv: srv, cleanup: cleanup}, nil
}

// Close frees the socket at once, even right after start (before the ServeTLS goroutine has run).
func (s *site) Close() {
	_ = s.srv.Close()
	_ = s.ln.Close()
	s.cleanup()
}

// siteSocket picks the internal address of an inbound's site: an abstract unix socket on Linux (nothing on disk, nothing to
// clean up, not reachable from another network namespace), a socket file in a temp directory elsewhere (the tests of
// non-Linux developers).
func siteSocket(id string) (network, addr string, cleanup func(), err error) {
	return internalSocket(id, "site")
}

func tlsSocket(id string) (network, addr string, cleanup func(), err error) {
	return internalSocket(id, "tls")
}

func internalSocket(id, purpose string) (network, addr string, cleanup func(), err error) {
	name := socketName(id)
	if runtime.GOOS == "linux" {
		return "unix", "@mistgate-vless-" + purpose + "-" + name, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "mgv"+purpose[:1])
	if err != nil {
		return "", "", nil, err
	}
	return "unix", filepath.Join(dir, name+".sock"), func() { _ = os.RemoveAll(dir) }, nil
}

// tlsFront terminates the public TLS connection and relays its decrypted bytes to Xray on a private Unix socket.
type tlsFront struct {
	ln          net.Listener
	unixNetwork string
	unixAddr    string
	cert        func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	protos      []string
	links       frontLinks

	mu     sync.Mutex
	conns  map[*tlsFrontConn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// frontLinks is what the front counts of its handshakes (links.go): into counters (nil: nothing), hellos for another name
// than serverName and cdnHost (empty without a CDN), and the TCP stall of a connection that got through when stalls is set. A
// front knows no user key because Xray authenticates it behind the Unix socket, so its connect rows have no person entry and
// fold into ASN 0 for k=3.
type frontLinks struct {
	counters      *inboundCounters
	serverName    string
	cdnHost       string
	stalls        bool
	nets          *nets.Aggregator
	inboundID     string
	countNetworks bool
}

type tlsFrontConn struct {
	client   net.Conn
	upstream net.Conn
	asn      uint32
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

// cdnCertificate answers a hello for the CDN host with the certificate of serverName, the node's own name: a CDN asks its
// origin for the name people ask it for, and an ACME source holds, and may order, only the node's. Every other hello keeps
// its name, and so does a TLS-ALPN-01 validation, which is about the name it asks for.
func cdnCertificate(inner func(*tls.ClientHelloInfo) (*tls.Certificate, error), cdnHost, serverName string) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
		challenge := len(h.SupportedProtos) == 1 && h.SupportedProtos[0] == acme.ALPNProto
		if !challenge && sameName(h.ServerName, cdnHost) {
			own := *h
			own.ServerName = strings.TrimSuffix(serverName, ".")
			h = &own
		}
		return inner(h)
	}
}

func tlsFrontProtos(transport string) []string {
	if transport == "ws" {
		return []string{"http/1.1", acme.ALPNProto}
	}
	return []string{"h2", "http/1.1", acme.ALPNProto}
}

// startTLSFront listens on the inbound port, or accepts from ln when the port is shared (Env.SharedListener). protos is
// the ALPN list: WebSocket speaks HTTP/1.1 only, so h2 is not offered to it (a client that insisted on h2 would reach a
// WebSocket server with h2 frames).
func startTLSFront(id string, port uint16, ln net.Listener, cert func(*tls.ClientHelloInfo) (*tls.Certificate, error), protos []string, unixNetwork, unixAddr string, links frontLinks) (*tlsFront, error) {
	if ln == nil {
		host := ""
		if BindIP != nil {
			host = BindIP.String()
		}
		var err error
		if ln, err = net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(int(port)))); err != nil {
			return nil, fmt.Errorf("TLS front for %q: %w", id, err)
		}
	}
	front := &tlsFront{
		ln: ln, unixNetwork: unixNetwork, unixAddr: unixAddr, cert: cert, protos: protos, links: links,
		conns: make(map[*tlsFrontConn]struct{}),
	}
	front.wg.Add(1)
	go front.accept()
	return front, nil
}

func (f *tlsFront) accept() {
	defer f.wg.Done()
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// A transient failure (out of file descriptors) must not leave a running inbound with a dead listener.
			time.Sleep(50 * time.Millisecond)
			continue
		}
		state := &tlsFrontConn{client: conn}
		if f.links.countNetworks && f.links.nets != nil && f.links.nets.Enabled() {
			state.asn = nets.LookupAddr(f.links.nets, conn.RemoteAddr())
			f.links.nets.Add(f.links.inboundID, state.asn, nets.Attempt, "", "")
		}
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			_ = conn.Close()
			continue
		}
		f.conns[state] = struct{}{}
		f.wg.Add(1)
		f.mu.Unlock()
		go f.serve(state)
	}
}

func (f *tlsFront) serve(state *tlsFrontConn) {
	defer f.wg.Done()
	through := false // the handshake completed and the bytes went on to Xray
	defer func() {
		f.mu.Lock()
		delete(f.conns, state)
		f.mu.Unlock()
		if through && f.links.stalls {
			stalled, first16K := tcpStall(state.client)
			if f.links.counters != nil {
				f.links.counters.stall(stalled, first16K)
			}
			if f.links.countNetworks && stalled && first16K && f.links.nets != nil {
				f.links.nets.Add(f.links.inboundID, state.asn, nets.Broken, "", "")
			}
		}
		_ = state.client.Close()
		if state.upstream != nil {
			_ = state.upstream.Close()
		}
	}()

	hello := false
	client := tls.Server(state.client, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if !hello && f.links.counters != nil {
				hello = true
				f.links.counters.hellos.Add(1)
				if f.links.serverName != "" && !sameName(h.ServerName, f.links.serverName) && !(f.links.cdnHost != "" && sameName(h.ServerName, f.links.cdnHost)) {
					f.links.counters.hellosForeign.Add(1)
				}
			}
			return f.cert(h)
		},
		NextProtos: f.protos,
	})
	_ = state.client.SetDeadline(time.Now().Add(10 * time.Second))
	if err := client.Handshake(); err != nil {
		if c := f.links.counters; c != nil {
			switch sent, recv, certificate := tlsHandshakeFailure(err); {
			case sent:
				c.tlsAlertsSent.Add(1)
			case recv:
				c.tlsAlertsRecv.Add(1)
				if certificate {
					c.tlsCertRefused.Add(1)
				}
			case hello:
				// the node answered the hello; the client never finished (the deadline passed, or it went away)
				c.hsUnfinished.Add(1)
				if f.links.countNetworks && f.links.nets != nil {
					f.links.nets.Add(f.links.inboundID, state.asn, nets.Unfinished, "", "")
				}
			}
		}
		return
	}
	_ = state.client.SetDeadline(time.Time{})
	if client.ConnectionState().NegotiatedProtocol == acme.ALPNProto {
		return
	}
	upstream, err := (&net.Dialer{Timeout: 5 * time.Second}).Dial(f.unixNetwork, f.unixAddr)
	if err != nil {
		return
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		_ = upstream.Close()
		return
	}
	state.upstream = upstream
	through = true
	f.mu.Unlock()
	// The front sees only an established TLS stream; its user credential is behind Xray and cannot be attached here.
	// Take folds this unidentified connect into ASN 0 to preserve k=3.
	if f.links.countNetworks && f.links.nets != nil {
		f.links.nets.Add(f.links.inboundID, state.asn, nets.Connect, "", "")
	}

	finished := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, client)
		finished <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		finished <- struct{}{}
	}()
	<-finished
	_ = state.client.Close()
	_ = upstream.Close()
	<-finished
}

func (f *tlsFront) Close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	// upstream is written under f.mu and never after closed is set, so the snapshot here is complete and race-free.
	var conns []net.Conn
	for conn := range f.conns {
		conns = append(conns, conn.client)
		if conn.upstream != nil {
			conns = append(conns, conn.upstream)
		}
	}
	f.mu.Unlock()
	_ = f.ln.Close()
	for _, conn := range conns {
		_ = conn.Close()
	}
	f.wg.Wait()
}

// socketName is the inbound id when it is short and plain, else a hash of it: an abstract name has 107 bytes at most.
func socketName(id string) string {
	plain := id != "" && len(id) <= 48
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			plain = false
		}
	}
	if plain {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:12])
}

// startSelfSite acquires the certificates of the inbound's name and starts the site. The returned Cert is the ACME one: its
// Info is what Health reports (zero until issued). The self-signed fallback is not reported, or a 10-year certificate
// would read as a healthy one before Let's Encrypt has answered.
func (in *inbound) startSelfSite(ctx context.Context) (*site, engine.Cert, error) {
	src := in.e.env.Certs
	if src == nil {
		return nil, engine.Cert{}, errors.New("a REALITY target of this node's own site needs a certificate source")
	}
	tlsSpec := in.spec.TLS
	acmeCert, err := src.Acquire(ctx, in.spec.ID, tlsSpec)
	if err != nil {
		return nil, engine.Cert{}, err
	}
	in.certHeld = true
	fallback, err := src.Acquire(ctx, in.spec.ID, plugin.TLS{Mode: plugin.TLSSelfSigned, ServerName: tlsSpec.ServerName})
	if err != nil {
		return nil, engine.Cert{}, err
	}
	var h http.Handler
	if in.e.env.Masquerade != nil {
		h = in.e.env.Masquerade(in.spec.ID)
	}
	if h == nil {
		h = decoy.Handler()
	}
	s, err := startSite(in.spec.ID, certs.SiteCertificate(acmeCert, fallback), h)
	if err != nil {
		return nil, engine.Cert{}, err
	}
	return s, acmeCert, nil
}

// siteSocketFn is a seam for the tests (an address that cannot be listened on).
var siteSocketFn = siteSocket

// measureSiteRecords learns the site's post-handshake record lengths and stores them where REALITY looks them up, over
// whatever is stored there.
//
// REALITY measures its target itself when the listener starts, but with a client that verifies the certificate against the
// system roots, so it can never measure the self-signed certificate the site shows before Let's Encrypt has issued one: it
// stores "no records" for the life of the process, and clients then lack the session tickets a real site sends. This
// measurement does not verify (the socket is our own). The lengths do not depend on the certificate, so one measurement at
// start is enough and nothing is measured again after the first issuance (TestSiteRecordLengthsDoNotDependOnTheCertificate).
// It is the same exchange as REALITY's, with the same client fingerprints, run once per ALPN class: none, http/1.1, h2.
// The old keys are overwritten, never deleted: a deleted key would send every authenticated handshake to sleep 5 s.
func measureSiteRecords(ctx context.Context, s *site, serverName string) {
	var wg sync.WaitGroup
	for alpn := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			measureSiteRecordsOnce(ctx, s, serverName, alpn)
		}()
	}
	wg.Wait()
}

func measureSiteRecordsOnce(ctx context.Context, s *site, serverName string, alpn int) {
	key := s.addr + " " + serverName + " " + strconv.Itoa(alpn)
	if v, ok := xtlsreality.GlobalPostHandshakeRecordsLens.Load(key); ok {
		if lens, ok := v.([]int); ok && len(lens) > 0 {
			return // measured already (an inbound restart on the same socket)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, s.network, s.addr)
	if err != nil {
		return
	}
	defer conn.Close()
	go func() { // the handshake and the read below end when the inbound stops
		<-ctx.Done()
		_ = conn.Close()
	}()
	fingerprint, protos := utls.HelloChrome_Auto, []string{"h2", "http/1.1"}
	if alpn != 2 {
		fingerprint = utls.HelloGolang
	}
	switch alpn {
	case 1:
		protos = []string{"http/1.1"}
	case 0:
		protos = nil
	}
	detect := &xtlsreality.PostHandshakeRecordDetectConn{Conn: conn, Key: key} // stores the lengths when it has read them
	client := utls.UClient(detect, &utls.Config{ServerName: serverName, NextProtos: protos, InsecureSkipVerify: true}, fingerprint)
	if client.Handshake() != nil {
		return
	}
	_, _ = io.Copy(io.Discard, client)
}
