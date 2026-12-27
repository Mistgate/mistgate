package agent

// The site of a subscription mirror (agent.proto "SUBSCRIPTION MIRROR", SERVE). planShares adds its route to the front of
// TCP 443 (plugin.SubMirrorRoutesOn); after the fronts are synced, syncMirror serves the role's name there with its own
// certificate, answering from the records (sub_mirror_serve.go). An unfit role, or a 443 that cannot be bound, runs none of
// it, and the inbounds run as they would without it.

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/front"
	"github.com/mistgate/mistgate/internal/node/sitehttp"
	"github.com/mistgate/mistgate/internal/plugin"
	"google.golang.org/protobuf/proto"
)

const mirrorSiteCertID = "mistgate-sub-mirror"

// mirrorSendLimit bounds the sending of an answer, which holds one of the handler's places until it is written. Tests
// shorten it.
var mirrorSendLimit = 30 * time.Second

// mirrorHost is the running part of the role; hostMu guards it.
type mirrorHost struct {
	unfit string // the role's unfit reason (planShares), "" = fits
	err   string
	site  ownSite
	role  *mirrorRole // what handler was made from
	// handler is what the site answers with; a change of the role swaps it and leaves the site alone.
	handler atomic.Pointer[subMirrorHandler]
}

// configureMirrorSite: people arrive from carriers' shared addresses, so the site holds as many anonymous connections as a
// listener of tunnels. WriteTimeout bounds the sending on HTTP/1.1 and, per stream, on HTTP/2; an HTTP/2 peer that takes no
// bytes at all is closed by WriteByteTimeout (the stream's reset would wait behind the blocked write for ever).
func configureMirrorSite(s *http.Server) error {
	s.WriteTimeout = mirrorSendLimit
	s.HTTP2 = &http.HTTP2Config{WriteByteTimeout: mirrorSendLimit}
	return sitehttp.ConfigureTunnelHTTP2(s)
}

// ownFront says the node has something of its own to run on a front, with or without a desired state: a role, or what a
// role that is gone left open.
func (a *Agent) ownFront() bool {
	_, host := a.hostRole()
	mirror := a.mirror.servingRole() != nil
	a.frontMu.Lock()
	defer a.frontMu.Unlock()
	return host || mirror || a.gateRole() != nil || len(a.shared) != 0
}

// mirrorExtra is planShares' part: the mirror's route beside the inbounds to run and the host's routes, or none (with the
// reason) when it does not fit.
func (a *Agent) mirrorExtra(specs []plugin.InboundSpec, host []plugin.TCPExtraRoute) []plugin.TCPExtraRoute {
	role := a.mirror.servingRole()
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	if role == nil {
		a.sm.unfit = ""
		return nil
	}
	extra, unfit := plugin.SubMirrorRoutesOn(subHostPort, role.Name, specs, host)
	if unfit != a.sm.unfit && unfit != "" {
		a.log.Warn("subscription mirror does not fit the node's inbounds", "code", "sub_mirror_unfit", "reason", unfit)
	}
	a.sm.unfit = unfit
	return extra
}

// syncMirror brings the mirror's site to the role and the fronts just synced.
func (a *Agent) syncMirror(ctx context.Context, fronts map[uint16]plugin.TCPPortShare) {
	defer a.hostTeardown() // after the unlock below
	role := a.mirror.servingRole()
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
		a.stopMirror("")
		return
	case a.sm.unfit != "":
		a.stopMirror(a.sm.unfit)
		return
	case f == nil || !slicesHasRoute(fronts[subHostPort], plugin.SubMirrorRouteID):
		a.stopMirror(hostFrontDown)
		return
	}
	if old := a.sm.handler.Load(); old == nil || a.sm.role != role {
		next := newSubMirrorHandler(a.mirror, role.prefix(), role.Rules, a.decoySite.Handler(), a.now)
		next.name = role.Name
		if old != nil { // the places and the sources' buckets outlive a change of the role
			next.open, next.bodies, next.sending = old.open, old.bodies, old.sending
			next.limit, next.netLimit = old.limit, old.netLimit
		}
		if old != nil && a.sm.role.BaseURL == role.BaseURL && a.sm.role.PassSecret == role.PassSecret {
			next.pass = old.pass // and what it knows of the panel, while the way there is the same
		} else if next.pass = newMirrorPass(a.meta.NodeID, role, a.now); next.pass != nil {
			next.pass.roots, next.pass.dialAt = a.mirrorRoots, a.ownHostAddr
		}
		a.sm.handler.Store(next)
		a.sm.role = role
	}
	a.sm.err = ""
	site := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.sm.handler.Load().ServeHTTP(w, r) })
	if err := a.syncOwnSite(ctx, &a.sm.site, f, plugin.SubMirrorRouteID, role.Name, mirrorSiteCertID, site, configureMirrorSite); err != nil {
		a.sm.err = "site_certificate_unavailable"
	}
}

// stopMirror stops the site; reason is what SubMirrorStatus.error says ("" = no role). hostMu is held; the closing itself
// runs in hostTeardown.
func (a *Agent) stopMirror(reason string) {
	a.stopOwnSite(&a.sm.site)
	a.sm.err = reason
}

// mirrorPort is the port the mirror's site runs on, 0 when it does not: the host firewall lets it in (syncInboundPorts).
func (a *Agent) mirrorPort() uint16 {
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	if a.sm.site.server == nil {
		return 0
	}
	return subHostPort
}

// status is the part of SubMirrorStatus the records know; nil while the settings carry no role. While apply writes it is the
// one before: the stats do not wait.
func (m *subMirror) status() *pb.SubMirrorStatus {
	if m == nil {
		return nil
	}
	if m.mu.TryLock() {
		m.reported.Store(m.statusNow())
		m.mu.Unlock()
	}
	return proto.CloneOf(m.reported.Load())
}

// statusNow is status under mu.
func (m *subMirror) statusNow() *pb.SubMirrorStatus {
	unsaved := m.pending != nil && m.pending.role != nil
	if m.closed || m.role == nil && !m.invalid && !unsaved {
		return nil
	}
	name := m.named
	if m.role != nil && !m.invalid && !unsaved { // after a start it serves before the settings come
		name = m.role.Name
	}
	st := &pb.SubMirrorStatus{Name: name, HaveSeq: m.seq, Snapshots: uint32(m.count), Bytes: uint64(m.size),
		Served: m.snapshotsServed.Load(), RefusedDevices: m.devicesRefused.Load(),
		LastPassUnix: m.lastPass.Load(), PassFailed: m.passFailed.Load()}
	if !m.synced.IsZero() {
		st.LastSyncUnix = m.synced.Unix()
	}
	switch {
	case m.invalid:
		st.Error = "role_invalid"
	case unsaved:
		st.Error = "role_not_saved"
	}
	return st
}

// servingRole is the role to serve, nil when the node has none.
func (m *subMirror) servingRole() *mirrorRole {
	if m == nil {
		return nil
	}
	return m.serving.Load()
}

// subMirrorStatus is StatsBatch.sub_mirror: nil when the node has no role.
func (a *Agent) subMirrorStatus() *pb.SubMirrorStatus {
	st := a.mirror.status()
	if st == nil {
		return nil
	}
	a.hostMu.Lock()
	defer a.hostMu.Unlock()
	if st.Error == "" {
		st.Error = a.sm.err
	}
	st.CertPublic = a.sm.site.certPublic()
	if source, ok := a.cfg.Certs.(interface{ LastError(string) string }); ok && a.sm.site.server != nil && !st.CertPublic {
		st.CertError = certErrorCode(source.LastError(a.sm.site.certID))
	}
	return st
}

var acmeProblem = regexp.MustCompile(`urn:ietf:params:acme:error:([A-Za-z]+)`)

// certErrorCode turns why a certificate was not issued into a code: the text holds names and addresses and stays on the node.
func certErrorCode(err string) string {
	if err == "" {
		return ""
	}
	if m := acmeProblem.FindStringSubmatch(err); m != nil {
		return m[1]
	}
	if strings.Contains(err, "no viable challenge type") {
		return "validation_failed"
	}
	return "failed"
}
