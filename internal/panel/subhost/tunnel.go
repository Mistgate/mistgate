//go:build !js

package subhost

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/acmegate"
	"github.com/mistgate/mistgate/internal/node/bridge"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The panel is the exit of each host's bridge: it calls the host's site on 443 with its short fleet certificate
// (Fleet.PanelIdentity) and keeps request pairs open there; the host hands each subscription connection to a pair, and the
// pair's bytes come out here, on an in-process listener (PublicListener) that the public server serves with the subdomain's
// certificate (PublicTLS), issued by Let's Encrypt through the host (TLS-ALPN-01).

// The public and control pools use different entries and never compete for a bridge pair.
const (
	relaySub  = "sub"
	relayLink = "link"
)

// dialPool is how many TLS connections the panel keeps to a host: the most the bridge allows.
const dialPool = bridge.MaxPoolSize

// tunnel is the panel's side of the bridges to its hosts.
type tunnel struct {
	dialer  *bridge.Dialer
	control *bridge.Dialer
	pub     *chanListener
	acme    *autocert.Manager
	tlsCfg  *tls.Config

	ctx    context.Context
	cancel context.CancelFunc

	get func(*tls.ClientHelloInfo) (*tls.Certificate, error) // the subdomain's certificate: autocert, or Config.Certificate

	mu          sync.Mutex
	publicSites [2]siteEndpoint              // the unpinned endpoints currently configured in both dialers
	certSeen    map[string]*x509.Certificate // non-challenge leaves the panel has served or obtained
	obtaining   bool                         // obtainCert runs
	lastTry     time.Time                    // when obtainCert last started
}

type siteEndpoint struct{ nodeID, host, name string }

func (s *Service) newTunnel() {
	ctx, cancel := context.WithCancel(context.Background())
	t := &tunnel{pub: newChanListener(), ctx: ctx, cancel: cancel, certSeen: map[string]*x509.Certificate{}}
	identity := func() bridge.DialIdentity {
		der, key, err := s.cfg.Fleet.PanelIdentity(s.cfg.Now())
		if err != nil {
			return bridge.DialIdentity{}
		}
		return bridge.DialIdentity{NodeID: bridge.PanelPeerID, CertificateDER: der, PrivateKey: key, Panel: true}
	}
	t.dialer, t.control = bridge.NewDialer(identity), bridge.NewDialer(identity)
	t.dialer.SetLocalDial(s.localDial)
	t.control.SetLocalDial(s.localDial)
	t.acme = &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: s.acmeHostPolicy}
	if s.cfg.ACMEDir != "" {
		t.acme.Cache = autocert.DirCache(s.cfg.ACMEDir)
	}
	if s.cfg.ACMEClient != nil {
		t.acme.Client = s.cfg.ACMEClient
	}
	t.get = acmegate.Wrap(t.acme.GetCertificate, t.acme.HostPolicy, s.cfg.Log)
	if s.cfg.Certificate != nil {
		t.get = s.cfg.Certificate
	}
	t.tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := t.get(hello)
			if err == nil && !(len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto) {
				t.seen(hello.ServerName, cert)
			}
			return cert, err
		}}
	s.tun = t
}

// acmeHostPolicy lets autocert ask for the subdomain only while a host serves it.
func (s *Service) acmeHostPolicy(_ context.Context, host string) error {
	st := s.current()
	if st.State == stateOff || !strings.EqualFold(strings.TrimSuffix(host, "."), st.Domain) {
		return errors.New("not the subscription host's domain")
	}
	return nil
}

// PublicListener yields the connections of the subdomain the hosts carry: the public server serves them with PublicTLS.
func (s *Service) PublicListener() net.Listener { return s.tun.pub }

// PublicTLS is the TLS of the subdomain: its Let's Encrypt certificate, and the TLS-ALPN-01 answers for it.
func (s *Service) PublicTLS() *tls.Config { return s.tun.tlsCfg }

// Close stops dialling the hosts and closes the listener.
func (s *Service) Close() {
	s.tun.cancel()
	s.tun.dialer.Close()
	s.tun.control.Close()
	_ = s.tun.pub.Close()
}

// localDial is the exit's target: a pipe whose other end the public server accepts, as from the person's address.
func (s *Service) localDial(ctx context.Context, target plugin.BridgeTarget, client netip.AddrPort) (net.Conn, error) {
	mine, theirs := duplexPipe()
	var from net.Addr = hostAddr{}
	if client.IsValid() {
		from = net.TCPAddrFromAddrPort(client)
	}
	var agentHost string
	if target.RelayID == relayLink {
		agentHost = s.current().Domain
	}
	if !s.tun.pub.push(fromConn{Conn: theirs, from: from, agentHost: agentHost}, ctx) {
		_ = mine.Close()
		_ = theirs.Close()
		return nil, net.ErrClosed
	}
	return mine, nil
}

func (s *Service) hostPort() uint16 {
	if s.cfg.HostPort != 0 {
		return s.cfg.HostPort
	}
	return plugin.SubHostPort
}

// syncDials makes the dialer call exactly the hosts of st. Call with mu held (from applyRouting) or from Run.
func (s *Service) syncDials(st state) {
	var specs, control []bridge.DialSpec
	var publicSites [2]siteEndpoint // current host and optional successor
	add := func(nodeID, siteName, path, bootstrapPin string, ready bool) {
		if nodeID == "" {
			return
		}
		host, sni, pin, _, ok := s.cfg.Fleet.SubHostTarget(s.tun.ctx, nodeID, siteName, bootstrapPin)
		// An explicit site name survives a panel restart, including for a successor whose
		// agent can only check in through the bridge. Without a pin the dial verifies its public chain.
		if host == "" || sni == "" || (!ok && siteName == "" && !ready) {
			return
		}
		if pin == "" {
			publicSites[len(specs)] = siteEndpoint{nodeID, host, sni}
		}
		d := plugin.BridgeDial{EntryNodeID: nodeID, Host: host, Port: s.hostPort(), SNI: sni, PinSHA256: pin,
			Path: path, Pool: dialPool, Targets: []plugin.BridgeTarget{{RelayID: relaySub, Network: bridge.LocalTargetNetwork}}}
		specs = append(specs, bridge.DialSpec{Dial: d})
		const controlPerConn = 96 // two streams per pair out of 250, leaving room for waiting pairs and contention
		d.Path = nodesubhost.ControlPath(path)
		d.Pool = uint32(max(bridge.MinPoolSize, (s.controlCapacity+controlPerConn-1)/controlPerConn))
		d.Targets = []plugin.BridgeTarget{{RelayID: relayLink, Network: bridge.LocalTargetNetwork}}
		control = append(control, bridge.DialSpec{Dial: d})
	}
	if st.State != stateOff && st.Path != "" {
		add(st.Node, st.SiteName, st.Path, st.BootstrapPin, st.ReadyAt != "")
		if st.routingToNext() && st.NextPath != "" {
			add(st.Next, st.NextSiteName, st.NextPath, "", false) // the bootstrap pin is for the current host only
		}
	}
	t := s.tun
	t.mu.Lock()
	t.dialer.Sync(t.ctx, specs)
	t.control.Sync(t.ctx, control)
	t.publicSites = publicSites
	t.mu.Unlock()
}

// publicBridgeUp requires both pools to be up without a pin. A change in the node's reported cert must
// not make the old pinned connections sufficient for cutover before the public TLS dials succeed.
func (s *Service) publicBridgeUp(nodeID, host, name string) bool {
	if s.upSeam != nil {
		return s.upSeam(nodeID)
	}
	t := s.tun
	t.mu.Lock()
	defer t.mu.Unlock()
	want := siteEndpoint{nodeID, host, name}
	for _, site := range t.publicSites {
		if site == want {
			return s.bridgeUp(nodeID)
		}
	}
	return false
}

// addLive adds what the panel sees of its hosts now to h: its connections to them.
func (s *Service) addLive(_ context.Context, st state, h *subhostv1.SubscriptionHost) {
	byNode := map[string]bridge.DialState{}
	for _, d := range s.tun.dialer.States() {
		byNode[d.PeerNodeID] = d
	}
	for _, id := range []string{st.Node, st.Next} {
		if id == "" {
			continue
		}
		d := byNode[id]
		b := &subhostv1.SubscriptionHostBridge{NodeId: id, Up: d.Conns > 0 && s.tun.control.Connected(id), RttMs: uint32(d.RTT / time.Millisecond), DownReason: d.Error}
		if !d.Since.IsZero() {
			b.SinceUnix = d.Since.Unix()
		}
		if b.Up {
			b.DownReason = ""
		}
		if b.DownReason == "" && !b.Up {
			b.DownReason = "unreachable"
		}
		h.Bridges = append(h.Bridges, b)
	}
	sort.Slice(h.Bridges, func(i, j int) bool { return h.Bridges[i].NodeId < h.Bridges[j].NodeId })
}

// chanListener is a net.Listener fed by the bridge.
type chanListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newChanListener() *chanListener {
	return &chanListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

// push hands c to Accept; false once the listener is closed or ctx ends first.
func (l *chanListener) push(c net.Conn, ctx context.Context) bool {
	select {
	case <-l.done:
		return false
	case <-ctx.Done():
		return false
	case l.ch <- c:
		return true
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.ch:
		return c, nil
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return hostAddr{} }

// hostAddr is the address of a connection whose person the host did not name (the host's own link).
type hostAddr struct{}

func (hostAddr) Network() string { return "tcp" }
func (hostAddr) String() string  { return "0.0.0.0:0" }

// fromConn is a connection whose RemoteAddr is the person's, as the host told the panel.
type fromConn struct {
	net.Conn
	from      net.Addr
	agentHost string
}

func (c fromConn) RemoteAddr() net.Addr    { return c.from }
func (c fromConn) TunnelAgentHost() string { return c.agentHost }

func certificateForName(cert *tls.Certificate, domain string) *x509.Certificate {
	if cert == nil || len(cert.Certificate) == 0 || cert.PrivateKey == nil {
		return nil
	}
	leaf := cert.Leaf
	if leaf == nil {
		var err error
		leaf, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return nil
		}
	}
	if leaf.VerifyHostname(domain) != nil {
		return nil
	}
	return leaf
}

func (t *tunnel) seen(domain string, cert *tls.Certificate) {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	leaf := certificateForName(cert, domain)
	t.mu.Lock()
	t.certSeen[domain] = leaf
	t.mu.Unlock()
}

// certRetry is how long the panel waits before it asks for the subdomain's certificate again after a try.
const certRetry = time.Minute

// obtainCert asks for the subdomain's certificate in the background, at most once a minute: Let's Encrypt validates it through
// the host (TLS-ALPN-01), so the panel asks once its bridge is up instead of waiting for a visitor.
func (s *Service) obtainCert(domain string) {
	t := s.tun
	now := s.cfg.Now()
	t.mu.Lock()
	if t.obtaining || (!t.lastTry.IsZero() && now.Sub(t.lastTry) < certRetry) {
		t.mu.Unlock()
		return
	}
	t.obtaining, t.lastTry = true, now
	t.mu.Unlock()
	go func() {
		defer func() {
			t.mu.Lock()
			t.obtaining = false
			t.mu.Unlock()
		}()
		if t.ctx.Err() != nil {
			return
		}
		// an ECDSA-capable hello, so that autocert issues a P-256 certificate
		hello := &tls.ClientHelloInfo{ServerName: domain, SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
			SupportedCurves: []tls.CurveID{tls.CurveP256}, CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
			SupportedVersions: []uint16{tls.VersionTLS13, tls.VersionTLS12}}
		cert, err := t.get(hello)
		if err != nil {
			s.cfg.Log.Warn("subscription host: no certificate for the subdomain yet", "code", "sub_host_cert_pending", "domain", domain, "err", err)
			return
		}
		t.seen(domain, cert)
		if !s.panelCert(t.ctx, domain) {
			s.cfg.Log.Warn("subscription host: no usable certificate for the subdomain yet", "code", "sub_host_cert_pending", "domain", domain)
			return
		}
		s.cfg.Log.Info("subscription host: the panel has the subdomain's certificate", "domain", domain)
	}()
}

// duplexPipe is net.Pipe with a half-close: two pipes, one a direction, so that a person who ends what they send (FIN, which
// the bridge passes on as CloseWrite) still gets the reply. Deadlines go to the pipe of their direction.
func duplexPipe() (a, b net.Conn) {
	aToB, bFromA := net.Pipe()
	bToA, aFromB := net.Pipe()
	return &duplexConn{r: aFromB, w: aToB}, &duplexConn{r: bFromA, w: bToA}
}

type duplexConn struct {
	r, w net.Conn // r: the pipe this side reads; w: the pipe it writes
}

func (c *duplexConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *duplexConn) Write(p []byte) (int, error) { return c.w.Write(p) }

// CloseWrite ends this side's writing: the other side reads EOF and can still answer.
func (c *duplexConn) CloseWrite() error { return c.w.Close() }

func (c *duplexConn) Close() error {
	err := c.w.Close()
	if rerr := c.r.Close(); err == nil {
		err = rerr
	}
	return err
}

func (c *duplexConn) LocalAddr() net.Addr  { return c.r.LocalAddr() }
func (c *duplexConn) RemoteAddr() net.Addr { return c.r.RemoteAddr() }
func (c *duplexConn) SetDeadline(t time.Time) error {
	err := c.r.SetReadDeadline(t)
	if werr := c.w.SetWriteDeadline(t); err == nil {
		err = werr
	}
	return err
}
func (c *duplexConn) SetReadDeadline(t time.Time) error  { return c.r.SetReadDeadline(t) }
func (c *duplexConn) SetWriteDeadline(t time.Time) error { return c.w.SetWriteDeadline(t) }
