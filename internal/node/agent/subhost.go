package agent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodebridge "github.com/mistgate/mistgate/internal/node/bridge"
	"github.com/mistgate/mistgate/internal/node/certs"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/plugin"
	"golang.org/x/crypto/acme"
)

// The subscription host (agent.proto "SUBSCRIPTION HOST"). planShares adds the host's routes to the front of TCP 443
// (plugin.SubHostRoutes); after the fronts are synced, syncHost sets the host's bridge entry (the panel is its only exit),
// the intake of the subscription route and, when no inbound on 443 serves the node's site, the agent's own site. An unfit
// role, or a 443 that cannot be bound, runs none of it, and the inbounds run as they would without it.

// subHostPort is the host's port: 443, another one in tests on loopback.
var subHostPort uint16 = plugin.SubHostPort // a subscription mirror's too (sub_mirror_site.go)

// hostFrontDown is SubHostStatus.error when TCP 443 cannot be bound for the host's front.
const hostFrontDown = "front_down"

type hostState struct {
	unfit string // the role's unfit reason (planShares), "" = fits

	intake      *subhost.Intake
	intakeFront *front.Front
	site        ownSite
	err         string

	later []func() // what stopping left to close (an intake waits for its streams, a site up to 3 s): run without hostMu
}

// hostTeardown runs what stopping the role's parts left to close, after hostMu is released: an intake waits for its
// streams and a site for its connections, and nothing else of the role must wait on that.
func (a *Agent) hostTeardown() {
	a.hostMu.Lock()
	later := a.sh.later
	a.sh.later = nil
	a.hostMu.Unlock()
	for _, f := range later {
		f()
	}
}

const hostSiteCertID = "mistgate-sub-host-site"

// hostExtra is planShares' part: the host's extra routes for the inbounds to run, or none (with the reason) when it does
// not fit.
func (a *Agent) hostExtra(specs []plugin.InboundSpec) []plugin.TCPExtraRoute {
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	role, ok := a.hostRole()
	if !ok {
		a.sh.unfit = ""
		return nil
	}
	extra, unfit := plugin.SubHostRoutesOn(subHostPort, role, specs)
	if unfit != a.sh.unfit && unfit != "" {
		a.log.Warn("subscription host role does not fit the node's inbounds", "code", "sub_host_unfit", "reason", unfit)
	}
	a.sh.unfit = unfit
	return extra
}

// syncHost brings the host's entry, intake and site to the role and the fronts just synced.
func (a *Agent) syncHost(ctx context.Context, fronts map[uint16]plugin.TCPPortShare) {
	defer a.hostTeardown() // after the unlock below
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	role, ok := a.hostRole()
	share, planned := fronts[subHostPort]
	a.frontMu.Lock()
	var f *front.Front
	if sp := a.shared[subHostPort]; sp != nil {
		f = sp.f
	}
	a.frontMu.Unlock()
	routed := planned && slicesHasRoute(share, plugin.SubHostRouteID)
	switch {
	case !ok:
		a.stopHost("")
		return
	case a.sh.unfit != "":
		a.stopHost(a.sh.unfit)
		return
	case !routed || f == nil:
		a.stopHost(hostFrontDown)
		return
	}
	id := a.id.Load()
	if id == nil {
		a.stopHost("identity_unavailable")
		return
	}
	serve := nodebridge.ServeConfig{EntryNodeID: a.meta.NodeID, Path: role.Path, ExitNodeIDs: []string{nodebridge.PanelPeerID},
		Roots: id.ca, Now: a.now, Peer: nodebridge.PeerPanel, PassClient: true}
	if err := a.hostEntry.SetServe(serve); err != nil {
		a.stopHost("bad_config")
		return
	}
	serve.Path, serve.PassClient = subhost.ControlPath(role.Path), false
	if err := a.hostControlEntry.SetServe(serve); err != nil {
		a.stopHost("bad_config")
		return
	}
	if a.sh.intake == nil || a.sh.intakeFront != f {
		if a.sh.intake != nil {
			a.sh.later = append(a.sh.later, a.sh.intake.Close)
		}
		in := subhost.New(a.hostEntry, a.hostControlEntry, f, plugin.SubHostRouteID)
		go in.Serve(f.Listener(plugin.SubHostRouteID))
		a.sh.intake, a.sh.intakeFront = in, f
	}
	a.sh.intake.SetControlCapacity(int(role.ControlCapacity))
	if err := a.hostAgentEntry.SetServe(nodebridge.ServeConfig{EntryNodeID: a.meta.NodeID, Path: subhost.AgentPath(role.Path),
		Roots: id.ca, Now: a.now, Peer: nodebridge.PeerFleetControl, PanelDial: a.dialHostControl,
		AuthorizeAgent: a.authorizeSubHostAgent}); err != nil {
		a.stopHost("bad_config")
		return
	}
	a.sh.err = ""
	if slicesHasRoute(share, plugin.SubHostSiteRouteID) {
		if err := a.syncOwnSite(ctx, &a.sh.site, f, plugin.SubHostSiteRouteID, role.SiteName, hostSiteCertID,
			a.subHostHandler(a.bridgeEntry.Handler(a.decoySite.Handler())), sitehttp.ConfigureSiteHTTP2); err != nil {
			a.sh.err = "site_certificate_unavailable"
		}
	} else {
		a.stopOwnSite(&a.sh.site)
	}
}

func (a *Agent) subHostHandler(site http.Handler) http.Handler {
	return a.hostEntry.Handler(a.hostControlEntry.Handler(a.hostAgentEntry.Handler(site)))
}

func (a *Agent) dialHostControl(ctx context.Context) (net.Conn, error) {
	a.hostMu.Lock()
	in := a.sh.intake
	a.hostMu.Unlock()
	if in == nil {
		return nil, nodebridge.ErrEntryBusy
	}
	return in.DialLink(ctx)
}

func slicesHasRoute(p plugin.TCPPortShare, id string) bool {
	for _, r := range p.Routes {
		if r.ID == id {
			return true
		}
	}
	return false
}

// ownSite is one of the agent's own HTTPS sites on a "~" route of the front, with its certificates: the subscription host's
// or a subscription mirror's. hostMu guards it.
type ownSite struct {
	server *hostSite // nil = not running
	front  *front.Front
	name   string
	certID string // the claim of the ACME certificate; the self-signed one is certID + "-self"
	acme   engine.Cert
}

// certPublic: the ACME certificate is issued.
func (s *ownSite) certPublic() bool {
	return s.server != nil && s.acme.Info != nil && !s.acme.Info().NotAfter.IsZero()
}

// syncOwnSite serves handler on route of f: ACME for name, a self-signed certificate of the same name until it is issued.
// A site that runs on the same front for the same name is left alone. hostMu is held.
func (a *Agent) syncOwnSite(ctx context.Context, s *ownSite, f *front.Front, route, name, certID string, handler http.Handler,
	configure func(*http.Server) error) error {
	if a.cfg.Certs == nil {
		return errors.New("certificate_source_unavailable")
	}
	if s.server != nil && s.front == f && s.name == name && s.server.running() {
		return nil
	}
	a.stopOwnSite(s)
	acmeCert, err := a.cfg.Certs.Acquire(ctx, certID, plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: name})
	if err != nil {
		return err
	}
	selfCert, err := a.cfg.Certs.Acquire(ctx, certID+"-self", plugin.TLS{Mode: plugin.TLSSelfSigned, ServerName: name})
	if err != nil {
		a.cfg.Certs.Release(certID)
		return err
	}
	server := newHostSite(f.Listener(route), certs.SiteCertificate(acmeCert, selfCert), handler, configure)
	if selfCert.Info != nil {
		server.setPin(selfCert.Info().PinSHA256)
	}
	*s = ownSite{server: server, front: f, name: name, certID: certID, acme: acmeCert}
	return nil
}

// stopOwnSite lets go of the certificates and leaves the closing to hostTeardown. hostMu is held.
func (a *Agent) stopOwnSite(s *ownSite) {
	if s.server != nil {
		a.sh.later = append(a.sh.later, s.server.close)
	}
	if a.cfg.Certs != nil && s.certID != "" {
		a.cfg.Certs.Release(s.certID)
		a.cfg.Certs.Release(s.certID + "-self")
	}
	*s = ownSite{}
}

// stopHost stops everything of the role; reason is what SubHostStatus.error says ("" = no role). hostMu is held; the closing
// itself runs in hostTeardown, after it is released.
func (a *Agent) stopHost(reason string) {
	if a.sh.intake != nil {
		a.sh.later = append(a.sh.later, a.sh.intake.Close)
		a.sh.intake, a.sh.intakeFront = nil, nil
	}
	a.stopOwnSite(&a.sh.site)
	if a.hostEntry != nil {
		_ = a.hostEntry.SetServe(nodebridge.ServeConfig{})
		_ = a.hostControlEntry.SetServe(nodebridge.ServeConfig{})
		_ = a.hostAgentEntry.SetServe(nodebridge.ServeConfig{})
	}
	a.sh.err = reason
}

// subHostStatus is StatsBatch.sub_host: nil when the node has no role.
func (a *Agent) subHostStatus() *pb.SubHostStatus {
	if _, ok := a.hostRole(); !ok {
		return nil
	}
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	st := &pb.SubHostStatus{Error: a.sh.err}
	if a.sh.intake != nil {
		s := a.sh.intake.Stats()
		st.ClientsSub, st.ClientsLink, st.Diverted, st.RefusedPerSource = s.ClientsSub, s.ClientsLink, s.Diverted, s.RefusedPerSource
	}
	for _, entry := range []*nodebridge.Entry{a.hostEntry, a.hostControlEntry} {
		for _, p := range entry.States() {
			if p.PeerNodeID == nodebridge.PanelPeerID {
				st.PanelConns += p.Conns
			}
		}
	}
	if a.sh.site.server != nil {
		st.SitePinSha256 = a.sh.site.server.pin()
		st.SiteCertPublic = a.sh.site.certPublic()
	}
	return st
}

// dialHostLink is the host's own link to the panel through its bridge (DialContext of the link's HTTP client); ok false when
// the node is no running host or addr is no subscription name, and the link dials as any agent's does.
func (a *Agent) dialHostLink(addr string) (func(ctx context.Context, network, address string) (net.Conn, error), bool) {
	role, ok := a.hostRole()
	if !ok {
		return nil, false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	match := false
	for _, n := range role.Names {
		if n == host {
			match = true
		}
	}
	a.hostMu.Lock()
	in := a.sh.intake
	a.hostMu.Unlock()
	if !match || in == nil {
		return nil, false
	}
	return func(ctx context.Context, _, _ string) (net.Conn, error) { return in.DialLink(ctx) }, true
}

// hostSite is the agent's own HTTPS site on a route of the front (the bridge site's settings: sitehttp, short timeouts).
type hostSite struct {
	server *http.Server
	mu     sync.Mutex
	leaf   string
	done   chan struct{}
}

func newHostSite(ln net.Listener, getCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error), handler http.Handler,
	configure func(*http.Server) error) *hostSite {
	s := &hostSite{done: make(chan struct{})}
	s.server = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	_ = configure(s.server)
	// acme-tls/1 lets the site answer TLS-ALPN-01: its name may reach the port through this route only, and without it the
	// handshake ends before the certificate is asked for.
	tlsLn := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := getCertificate(hello)
			challenge := len(hello.SupportedProtos) == 1 && hello.SupportedProtos[0] == acme.ALPNProto // its certificate is thrown away
			if err == nil && !challenge && cert != nil && len(cert.Certificate) != 0 && !certs.Second(cert) {
				sum := sha256.Sum256(cert.Certificate[0])
				s.setPin(hex.EncodeToString(sum[:]))
			}
			return cert, err
		}})
	go func() {
		defer close(s.done)
		_ = s.server.Serve(tlsLn)
	}()
	return s
}

func (s *hostSite) setPin(pin string) {
	s.mu.Lock()
	s.leaf = pin
	s.mu.Unlock()
}

func (s *hostSite) pin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.leaf
}

func (s *hostSite) running() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *hostSite) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = s.server.Shutdown(ctx)
	cancel()
	_ = s.server.Close()
	<-s.done
}
