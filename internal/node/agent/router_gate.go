package agent

// The gate of the owner's routers (agent.proto "ROUTER GATE"; the work is internal/node/routergate). planShares adds its
// routes to the front of TCP 443 (plugin.RouterGateRoutesOn); after the fronts are synced, syncGate serves the gate's site and
// the routers' names there. An unfit role, or a 443 that cannot be bound, runs none of it, and the inbounds run as they would
// without it. The gate is never alone on the port (it needs a site of the node there), so the firewall lets the port in and
// relays keep off it for that site's sake. The role is read from the settings, which the node keeps on disk with its state.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/node/routergate"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
)

const gateSiteCertID = "mistgate-router-gate"

// gateHost is the running part of the role; hostMu guards it.
type gateHost struct {
	unfit   string // the role's unfit reason (planShares), "" = fits
	err     string
	dropped []string // the routers' names left out, to log a change once

	gate  *routergate.Gate // made with the first role, kept until the agent ends
	front *front.Front
	name  string
	site  *hostSite
	names net.Listener // the routers' names: what browsers open
	pin   string       // of the site's public key

	latest *pb.NodeSettings // the newest that arrived, nil = none since the start: a.settings are
}

// gateRole is the role of the settings, nil when the node has none.
func (a *Agent) gateRole() *pb.RouterGateRole {
	return a.settings.Load().GetRouterGate()
}

// gateLogins are the usable logins of role. An unknown name is harmless: no route leads to it.
func gateLogins(role *pb.RouterGateRole) []routergate.Login {
	var out []routergate.Login
	for _, l := range role.GetLogins() {
		if len(l.TokenSha256) == sha256.Size && slices.Contains(role.Routers, l.Name) {
			out = append(out, routergate.Login{Name: l.Name, Token: [sha256.Size]byte(l.TokenSha256), Expires: time.Unix(l.ExpiresUnix, 0)})
		}
	}
	return out
}

// cutGateLogins ends the logins that settings which just arrived do not hold any more. The rest of them waits for the worker,
// which may be busy with an engine.
func (a *Agent) cutGateLogins(s *pb.NodeSettings) {
	if s == nil {
		return
	}
	logins := gateLogins(s.GetRouterGate())
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	a.rg.latest = s
	if a.rg.gate != nil {
		a.rg.gate.Keep(logins)
	}
}

// forgetGateLogins takes back s, settings the worker threw away as old, unless newer ones came since.
func (a *Agent) forgetGateLogins(s *pb.NodeSettings) {
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	if s != nil && a.rg.latest == s {
		a.rg.latest = nil
	}
}

// openLogins are the logins of role that the newest settings hold too, with the end those give them: the worker may still be
// at older settings, and must not open again what cutGateLogins just cut. hostMu is held.
func (a *Agent) openLogins(role *pb.RouterGateRole) []routergate.Login {
	logins := gateLogins(role)
	if a.rg.latest == nil {
		return logins
	}
	return slices.DeleteFunc(gateLogins(a.rg.latest.GetRouterGate()), func(l routergate.Login) bool {
		return !slices.ContainsFunc(logins, func(o routergate.Login) bool { return o.Name == l.Name && o.Token == l.Token })
	})
}

// gateExtra is planShares' part: the gate's routes beside the inbounds to run and the routes of the other roles, or none (with
// the reason) when it does not fit.
func (a *Agent) gateExtra(specs []plugin.InboundSpec, others []plugin.TCPExtraRoute) []plugin.TCPExtraRoute {
	role := a.gateRole()
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	if role == nil {
		a.rg.unfit, a.rg.dropped = "", nil
		return nil
	}
	var routes []plugin.TCPExtraRoute
	var dropped []string
	unfit := "role_invalid"
	if len(role.Path) > 1 && strings.HasPrefix(role.Path, "/") {
		routes, dropped, unfit = plugin.RouterGateRoutesOn(subHostPort, role.Name, role.Routers, specs, others)
	}
	if unfit != a.rg.unfit && unfit != "" {
		a.log.Warn("router gate does not fit the node", "code", "router_gate_unfit", "reason", unfit)
	}
	if len(dropped) != 0 && !slices.Equal(dropped, a.rg.dropped) {
		a.log.Warn("routers left out of the gate: the name is taken or not usable", "code", "router_gate_name_dropped", "count", len(dropped))
	}
	a.rg.unfit, a.rg.dropped = unfit, dropped
	return routes
}

// syncGate brings the gate to the role and the fronts just synced.
func (a *Agent) syncGate(ctx context.Context, fronts map[uint16]plugin.TCPPortShare) {
	defer a.hostTeardown() // after the unlock below
	role := a.gateRole()
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	var f *front.Front
	a.frontMu.Lock()
	if sp := a.shared[subHostPort]; sp != nil {
		f = sp.f
	}
	a.frontMu.Unlock()
	switch {
	case role == nil:
		a.stopGate("")
		return
	case a.rg.unfit != "":
		a.stopGate(a.rg.unfit)
		return
	case f == nil || !slicesHasRoute(fronts[subHostPort], plugin.RouterGateRouteID):
		a.stopGate(hostFrontDown)
		return
	}
	if a.rg.site == nil || a.rg.front != f || a.rg.name != role.Name || !a.rg.site.running() {
		if err := a.startGateSite(ctx, f, role.Name); err != nil {
			a.stopGate("site_certificate_unavailable")
			return
		}
	}
	// Every sweep comes here, so a clock corrected at the next Hello moves the ends of the logins too.
	a.rg.gate.Set(role.Path, a.openLogins(role))
	a.rg.err = ""
}

// startGateSite serves the gate's own name on f with a self-signed certificate only: the router knows it by its pin, which a
// certificate of an authority would change every few weeks. hostMu is held.
func (a *Agent) startGateSite(ctx context.Context, f *front.Front, name string) error {
	a.stopGate("")
	if a.cfg.Certs == nil {
		return errors.New("certificate_source_unavailable")
	}
	cert, err := a.cfg.Certs.Acquire(ctx, gateSiteCertID, plugin.TLS{Mode: plugin.TLSSelfSigned, ServerName: name})
	if err != nil {
		return err
	}
	pin, err := publicKeyPin(cert.GetCertificate)
	if err != nil {
		a.cfg.Certs.Release(gateSiteCertID)
		return err
	}
	if a.rg.gate == nil {
		a.rg.gate = routergate.New(a.now)
	}
	a.rg.site = newHostSite(f.Listener(plugin.RouterGateRouteID), cert.GetCertificate, a.rg.gate.Handler(a.decoySite.Handler()), sitehttp.ConfigureSiteHTTP2)
	a.rg.front, a.rg.name, a.rg.pin, a.rg.names = f, name, pin, f.Listener(plugin.RoutersRouteID)
	go a.rg.gate.Serve(a.rg.names, f.Divert)
	return nil
}

// publicKeyPin is the SHA-256 of the public key of the certificate get hands out.
func publicKeyPin(get func(*tls.ClientHelloInfo) (*tls.Certificate, error)) (string, error) {
	cert, err := get(&tls.ClientHelloInfo{})
	if err != nil {
		return "", err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:]), nil
}

// stopGate cuts the routers and stops the site; reason is what RouterGateStatus.error says ("" = no role). hostMu is held; the
// closing of the site itself runs in hostTeardown.
func (a *Agent) stopGate(reason string) {
	if a.rg.site != nil {
		_ = a.rg.names.Close()
		a.rg.gate.Keep(nil)
		a.sh.later = append(a.sh.later, a.rg.site.close)
		a.cfg.Certs.Release(gateSiteCertID)
	}
	a.rg.site, a.rg.front, a.rg.names, a.rg.name, a.rg.pin = nil, nil, nil, "", ""
	a.rg.err = reason
}

// routerGateStatus is StatsBatch.router_gate: nil when the node has no role.
func (a *Agent) routerGateStatus() *pb.RouterGateStatus {
	role := a.gateRole()
	if role == nil {
		return nil
	}
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	st := &pb.RouterGateStatus{Error: a.rg.err, Name: role.Name}
	if a.rg.site != nil {
		st.Name, st.PinSha256 = a.rg.name, a.rg.pin
	}
	if a.rg.gate != nil {
		s := a.rg.gate.Stats()
		st.Routers, st.Browsers, st.Refused = s.Routers, s.Browsers, s.Refused
	}
	return st
}
