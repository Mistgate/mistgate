//go:build !js

package subhost

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/node/bridge"
	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The subscription host end to end on loopback (design/adr/0018-panel-behind-nat.md): the panel's service as it runs (state,
// its dialer with a short certificate of a real CA, its listener served with the subdomain's certificate) and a host made of the
// node's pieces (the front on "443" with the node's site and the subscription route, the host's bridge entries, the intake).

const (
	e2eDomain = "sub.example.test"
	e2eSite   = "de1.example.test"
)

type e2eCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
}

func newE2ECA(t *testing.T) e2eCA {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "7c1e5a90b2d4"}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return e2eCA{cert: cert, key: key, pool: pool}
}

// leaf signs a certificate for a DNS name (a site) or, with uri, a client certificate.
func (c e2eCA) leaf(t *testing.T, name, uri string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "a91c"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	if uri != "" {
		u, _ := url.Parse(uri)
		tpl.URIs, tpl.ExtKeyUsage = []*url.URL{u}, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	} else {
		tpl.DNSNames, tpl.ExtKeyUsage = []string{name}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

// e2eFleet is the panel's fleet as the service sees it: the host online, its site verified by a pin, the panel's identity of
// the CA.
type e2eFleet struct {
	*fakeFleet
	panel  tls.Certificate
	pin    string
	public bool
}

func (f *e2eFleet) PanelIdentity(time.Time) ([]byte, *ecdsa.PrivateKey, error) {
	return f.panel.Certificate[0], f.panel.PrivateKey.(*ecdsa.PrivateKey), nil
}

func (f *e2eFleet) SubHostTarget(context.Context, string, string, string) (string, string, string, bool, bool) {
	if f.public {
		return "127.0.0.1", e2eSite, "", true, true
	}
	return "127.0.0.1", e2eSite, f.pin, false, true
}

// e2eHost is the node: its front, its site, the host entries and the intake, on loopback.
type e2eHost struct {
	front   *front.Front
	addr    string
	public  *bridge.Entry
	control *bridge.Entry
	intake  *nodesubhost.Intake
}

func newE2EHost(t *testing.T, ln net.Listener, ca e2eCA, site tls.Certificate, nodeID, path, agentID, serial string) *e2eHost {
	t.Helper()
	h := &e2eHost{addr: ln.Addr().String(), front: front.New(ln, nil), public: bridge.NewEntry(), control: bridge.NewEntry()}
	agent := bridge.NewEntry()
	h.intake = nodesubhost.New(h.public, h.control, h.front, plugin.SubHostRouteID)
	t.Cleanup(func() {
		h.intake.Close()
		_ = h.front.Close()
		h.public.Close()
		h.control.Close()
		agent.Close()
	})
	h.front.SetRoutes([]front.Route{{ID: plugin.SubHostSiteRouteID, Names: []string{e2eSite}}, {ID: plugin.SubHostRouteID, Names: []string{e2eDomain}}}, plugin.SubHostSiteRouteID)
	if err := h.public.SetServe(bridge.ServeConfig{EntryNodeID: nodeID, Path: path, ExitNodeIDs: []string{bridge.PanelPeerID}, Roots: ca.pool,
		Peer: bridge.PeerPanel, PassClient: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.control.SetServe(bridge.ServeConfig{EntryNodeID: nodeID, Path: nodesubhost.ControlPath(path),
		ExitNodeIDs: []string{bridge.PanelPeerID}, Roots: ca.pool, Peer: bridge.PeerPanel}); err != nil {
		t.Fatal(err)
	}
	if err := agent.SetServe(bridge.ServeConfig{EntryNodeID: nodeID, Path: nodesubhost.AgentPath(path),
		Roots: ca.pool, Peer: bridge.PeerFleetControl, PanelDial: h.intake.DialLink,
		AuthorizeAgent: func(id, certSerial string) bool { return id == agentID && certSerial == serial }}); err != nil {
		t.Fatal(err)
	}
	siteHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "node site") })
	srv := &http.Server{Handler: h.public.Handler(h.control.Handler(agent.Handler(siteHandler))),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{site}, NextProtos: []string{"h2", "http/1.1"}}}
	if err := sitehttp.ConfigureSiteHTTP2(srv); err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(tls.NewListener(h.front.Listener(plugin.SubHostSiteRouteID), srv.TLSConfig)) }()
	t.Cleanup(func() { _ = srv.Close() })
	go h.intake.Serve(h.front.Listener(plugin.SubHostRouteID))
	return h
}

// get asks the host's 443 for name as a person would; it returns the name of the certificate it was shown and the body.
func (h *e2eHost) get(t *testing.T, name string) (shown, body string) {
	t.Helper()
	raw, err := net.DialTimeout("tcp", h.addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn := tls.Client(raw, &tls.Config{ServerName: name, InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	if err := conn.Handshake(); err != nil {
		t.Fatalf("TLS for %s: %v (never a reset)", name, err)
	}
	shown = conn.ConnectionState().PeerCertificates[0].DNSNames[0]
	if shown != name {
		return shown, ""
	}
	return shown, e2eGet(t, conn, name)
}

func e2eGet(t *testing.T, conn net.Conn, name string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://"+name+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Close = true
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s, %q, %v", name, res.Status, body, err)
	}
	return string(body)
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func TestSubscriptionHostEndToEnd(t *testing.T) {
	ca := newE2ECA(t)
	site := ca.leaf(t, e2eSite, "")
	sub := ca.leaf(t, e2eDomain, "")
	sum := sha256.Sum256(site.Certificate[0])

	e := newEnv(t)
	a := e.node("a", "203.0.113.1", allCaps, true)
	agentID := e.node("b", "203.0.113.2", allCaps, true)
	agentCert := ca.leaf(t, "", "spiffe://agent/"+agentID)
	fl := &e2eFleet{fakeFleet: e.fl, panel: ca.leaf(t, "", "spiffe://panel/ca_1"), pin: hex.EncodeToString(sum[:])}
	fl.status = map[string]*agentv1.SubHostStatus{a: {}}

	hostListener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hostListener.Close() })
	port := uint16(hostListener.Addr().(*net.TCPAddr).Port)

	// The panel: its service and its public server on the listener of the subdomain.
	type tunnelHostKey struct{}
	startPanel := func() *Service {
		svc := New(Config{Store: e.st, Fleet: fl, Addr: e.addr, StepUp: func(context.Context) error { return nil }, LinkPrefix: "/lnk0123456789abcdef/",
			Resolver: e.res, Now: time.Now, CAA: func(context.Context, string) ([]string, bool, error) { return nil, false, nil },
			Certificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &sub, nil }, HostPort: port})
		srv := &http.Server{
			ConnContext: func(ctx context.Context, c net.Conn) context.Context {
				var host string
				if marked, ok := c.(*tls.Conn).NetConn().(interface{ TunnelAgentHost() string }); ok {
					host = marked.TunnelAgentHost()
				}
				return context.WithValue(ctx, tunnelHostKey{}, host)
			},
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				host, _ := r.Context().Value(tunnelHostKey{}).(string)
				_, _ = io.WriteString(w, "panel saw "+r.RemoteAddr+"; agent host="+host)
			}),
		}
		go func() { _ = srv.Serve(tls.NewListener(svc.PublicListener(), svc.PublicTLS())) }()
		t.Cleanup(func() { svc.Close(); _ = srv.Close() })
		return svc
	}
	svc := startPanel()
	if _, err := (rpc{svc}).SetSubscriptionHost(e.ctx, connect.NewRequest(&subhostv1.SetSubscriptionHostRequest{NodeId: a, Domain: e2eDomain, SkipDnsCheck: true})); err != nil {
		t.Fatal(err)
	}
	path := e.state().Path
	wrong := e.state()
	wrong.Path = newPath()
	svc.mu.Lock()
	svc.syncDials(wrong)
	svc.mu.Unlock()
	host := newE2EHost(t, hostListener, ca, site, a, path, agentID, agentCert.Leaf.SerialNumber.Text(16))
	// Normal site responses over working TLS and HTTP/2 are not admitted pairs.
	waitUntil(t, "both pools receive normal site responses", func() bool {
		for _, pool := range []*bridge.Dialer{svc.tun.dialer, svc.tun.control} {
			states := pool.States()
			if len(states) != 1 || states[0].Error != "stream" {
				return false
			}
			if states[0].Conns != 0 {
				t.Fatalf("pool with the wrong path became usable: %+v", states)
			}
		}
		return true
	})
	svc.mu.Lock()
	svc.syncDials(e.state())
	svc.mu.Unlock()
	connected := func() bool {
		return svc.bridgeUp(a) && host.public.Connected(bridge.PanelPeerID) && host.control.Connected(bridge.PanelPeerID)
	}
	waitUntil(t, "the public and control pools connect to the host", connected)

	// A person's subscription goes to the panel; the node's own name is its site. (The intake
	// looks at the panel's connection once a second: until then the subdomain was the site.)
	var shown, body string
	waitUntil(t, "the route comes up", func() bool {
		shown, body = host.get(t, e2eDomain)
		return shown == e2eDomain
	})
	// (a loopback visitor's address is not passed on: only a global unicast one is, internal/node/bridge passableClient)
	const publicReply = "panel saw 0.0.0.0:0; agent host="
	if shown != e2eDomain || body != publicReply {
		t.Fatalf("subscription: shown %q, body %q", shown, body)
	}
	if shown, body := host.get(t, e2eSite); shown != e2eSite || body != "node site" {
		t.Fatalf("site: %q %q", shown, body)
	}
	if s := host.intake.Stats(); s.Diverted != 0 {
		t.Fatalf("nothing should have been diverted: %+v", s)
	}

	// Both the host's own link and a different fleet node's authenticated link arrive on the
	// marked lane. The fleet node and the public visitor both connect from loopback.
	checkControl := func(c net.Conn, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		tc := tls.Client(c, &tls.Config{ServerName: e2eDomain, RootCAs: ca.pool, NextProtos: []string{"http/1.1"}})
		_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
		if reply := e2eGet(t, tc, e2eDomain); reply != publicReply+e2eDomain {
			t.Fatalf("control link reached %q", reply)
		}
	}
	checkControl(host.intake.DialLink(t.Context()))
	dialer := bridge.NewDialer(func() bridge.DialIdentity {
		return bridge.DialIdentity{NodeID: agentID, CertificateDER: agentCert.Certificate[0], PrivateKey: agentCert.PrivateKey.(*ecdsa.PrivateKey)}
	})
	t.Cleanup(dialer.Close)
	dialFleet := func() (net.Conn, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return dialer.DialFleetPanel(ctx, t.Context(), plugin.BridgeDial{
			EntryNodeID: a, Host: "127.0.0.1", Port: port, SNI: e2eSite, Path: nodesubhost.AgentPath(path), PinSHA256: fl.pin,
		})
	}
	checkControl(dialFleet())

	// Readiness: everything holds but the site's public certificate (a pin here), so the panel keeps its address (the CAA
	// record is published).
	publishCAA(svc, e2eDomain)
	g, err := (rpc{svc}).GetSubscriptionHost(e.ctx, connect.NewRequest(&subhostv1.GetSubscriptionHostRequest{}))
	if err != nil || g.Msg.Host.Ready || strings.Join(g.Msg.Host.NotReady, ",") != notReadySiteCert || len(g.Msg.Host.Bridges) != 1 || !g.Msg.Host.Bridges[0].Up {
		t.Fatalf("view: %v %v", g.Msg.GetHost(), err)
	}

	// Hearing that the host has a public certificate does not make the already connected,
	// pinned pools suitable for cutover. Wait for the publicly verified pools to connect.
	fl.public = true
	g, err = (rpc{svc}).GetSubscriptionHost(e.ctx, connect.NewRequest(&subhostv1.GetSubscriptionHostRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if g.Msg.Host.Ready || strings.Join(g.Msg.Host.NotReady, ",") != notReadyBridge {
		t.Fatalf("view while awaiting publicly verified pairs: %v", g.Msg.Host)
	}
	fl.public = false

	// The panel goes away: the subdomain is the node's site at once, never a reset.
	svc.Close()
	waitUntil(t, "the host notices", func() bool {
		return !host.public.Connected(bridge.PanelPeerID) && !host.control.Connected(bridge.PanelPeerID)
	})
	waitUntil(t, "the route goes down", func() bool {
		shown, _ := host.get(t, e2eDomain)
		return shown == e2eSite
	})

	// The panel restarts and the subscriptions come back, with nothing done by hand.
	svc = startPanel()
	if err := svc.Load(e.ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "both panel pools reconnect", connected)
	waitUntil(t, "subscriptions come back", func() bool {
		shown, body := host.get(t, e2eDomain)
		return shown == e2eDomain && body == publicReply
	})
	checkControl(dialFleet())
}
