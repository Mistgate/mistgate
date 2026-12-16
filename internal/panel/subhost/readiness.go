//go:build !js

package subhost

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// Readiness: the panel moves its subscriptions and agents to the subdomain only once the host can carry them. Until then the
// host has its role and the panel dials it, but the address stays what it was (design/adr/0018-panel-behind-nat.md). A host
// that later stops being ready does not move them back: the agents keep their fallback to the previous address.

// The conditions readiness waits for (SubscriptionHost.not_ready).
const (
	notReadyOffline   = "host_offline" // the host's agent is not connected
	notReadyHostError = "host_error"   // the host reports no role yet, or a role that does not run
	notReadySiteCert  = "site_cert"    // the host's site on 443 has no publicly trusted certificate yet
	notReadyBridge    = "bridge"       // the panel holds no connection to the host
	notReadyPanelCert = "panel_cert"   // the panel has no certificate for the subdomain yet
	notReadyCAA       = "caa"          // DNS has no CAA record naming this panel's ACME account, and the owner did not waive it
)

// tunnelDownAfter is how long the panel's connection to the host may stay down before the owner hears of it.
const tunnelDownAfter = 30 * time.Second

// notReadyHost lists what keeps the node st.Node from carrying the subdomain (all of readiness but the panel's certificate).
func (s *Service) notReadyHost(ctx context.Context, st state) []string {
	var out []string
	if !s.cfg.Fleet.HasSession(st.Node) {
		out = append(out, notReadyOffline)
	}
	if hs := s.cfg.Fleet.SubHostStatus(st.Node); hs == nil || hs.Error != "" {
		out = append(out, notReadyHostError)
	}
	host, name, pin, public, ok := s.cfg.Fleet.SubHostTarget(ctx, st.Node, st.SiteName, st.BootstrapPin)
	public = public && ok && pin == ""
	if !public {
		out = append(out, notReadySiteCert)
	}
	var up bool
	if public {
		up = s.publicBridgeUp(st.Node, host, name)
	} else {
		up = s.bridgeUp(st.Node)
	}
	if !up {
		out = append(out, notReadyBridge)
	}
	return out
}

// notReady lists what keeps the host of st from being ready; empty = ready.
func (s *Service) notReady(ctx context.Context, st state) []string {
	if st.State == stateOff || st.Node == "" {
		return nil
	}
	out := s.notReadyHost(ctx, st)
	if !s.panelCert(ctx, st.Domain) {
		out = append(out, notReadyPanelCert)
	}
	// Only a CAA record naming this panel's ACME account keeps whoever holds the host from getting a certificate of their own
	// for the subdomain (design/adr/0018-panel-behind-nat.md); the owner may proceed without it (WaiveSubscriptionHostCAA).
	// Once the domain is active, loss of CAA is a warning (checkCAAWarning), not a reason to block a move.
	if st.ReadyAt == "" {
		if _, status := s.caa(ctx, st.Domain); status != "present" && !s.caaWaived(ctx, st) {
			out = append(out, notReadyCAA)
		}
	}
	return out
}

// caaWaived says the owner proceeds without the CAA record for this domain and the panel's current ACME account: a waiver is
// gone with a new domain (a new state) or a new account.
func (s *Service) caaWaived(ctx context.Context, st state) bool {
	return st.CAAWaived != "" && st.CAAWaived == s.accountURI(ctx)
}

func (s *Service) bridgeUp(nodeID string) bool {
	if s.upSeam != nil {
		return s.upSeam(nodeID)
	}
	return s.tun.dialer.Connected(nodeID) && s.tun.control.Connected(nodeID)
}

// panelCert checks that the panel holds a currently valid leaf for domain, either served or obtained in this
// process, or available in autocert's normal (non-challenge) cache with its matching private key.
func (s *Service) panelCert(ctx context.Context, domain string) bool {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	if domain == "" {
		return false
	}
	t := s.tun
	now := s.cfg.Now()
	t.mu.Lock()
	leaf, seen := t.certSeen[domain]
	t.mu.Unlock()
	if seen {
		// Once autocert loads a certificate its in-memory copy takes precedence over disk.
		return leaf != nil && !now.Before(leaf.NotBefore) && !now.After(leaf.NotAfter)
	}
	if t.acme.Cache == nil || s.cfg.Certificate != nil {
		return false
	}
	data, err := t.acme.Cache.Get(ctx, domain)
	if err != nil {
		return false
	}
	cert, err := tls.X509KeyPair(data, data)
	if err != nil {
		return false
	}
	// The bare domain cache key is autocert's ECDSA slot. It cannot serve a key of any
	// other type from that slot.
	if _, ok := cert.PrivateKey.(*ecdsa.PrivateKey); !ok {
		return false
	}
	leaf = certificateForName(&cert, domain)
	return leaf != nil && !now.Before(leaf.NotBefore) && !now.After(leaf.NotAfter)
}

// checkReady moves the panel to the subdomain once the host is ready, and tells the owner if the bridge goes down
// or comes back or if the CAA protection is lost.
func (s *Service) checkReady(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.current()
	defer s.recordHealth(ctx, st) // before mu is released: it reads what this pass just saw
	if st.State == stateOff {
		s.downSince, s.downTold = time.Time{}, false
		return
	}
	now := s.cfg.Now()
	switch up := s.bridgeUp(st.Node); {
	case up && s.downTold:
		s.downSince, s.downTold = time.Time{}, false
		s.event(ctx, 1, "sub_host_tunnel_up", st.Node, nil)
	case up:
		s.downSince = time.Time{}
	case s.downSince.IsZero():
		s.downSince = now
	case !s.downTold && now.Sub(s.downSince) >= tunnelDownAfter:
		s.downTold = true
		s.event(ctx, 2, "sub_host_tunnel_down", st.Node, nil)
	}
	if st.ReadyAt != "" {
		s.checkCAAWarning(ctx, st)
		return
	}
	if st.State != stateOn && st.State != stateMoving {
		return
	}
	missing := s.notReady(ctx, st)
	if slices.Contains(missing, notReadyPanelCert) && s.bridgeUp(st.Node) {
		s.obtainCert(st.Domain)
	}
	if len(missing) > 0 {
		return
	}
	stored, err := loadState(ctx, s.cfg.Store)
	if err != nil || stored != st {
		return
	}
	lacking, err := s.lackingLink(ctx)
	if err != nil {
		s.cfg.Log.Error("subscription host: check agent link capabilities", "code", "sub_host_internal", "err", err)
		return
	}
	if len(lacking) > 0 {
		return
	}
	stored.ReadyAt, stored.PublicURL = strconv.FormatInt(now.Unix(), 10), "https://"+stored.Domain
	if err := saveState(ctx, s.cfg.Store, stored); err != nil {
		s.cfg.Log.Error("subscription host: save state", "code", "sub_host_internal", "err", err)
		return
	}
	s.applyRouting(ctx, stored)
	s.cfg.Log.Info("subscription host ready: subscriptions and agents move to the subdomain", "domain", stored.Domain, "node", stored.Node)
	s.event(ctx, 1, "sub_host_ready", stored.Node, map[string]string{"domain": stored.Domain})
}

// Health is what the status of the integrations and its alerts read of the host: nothing is looked up for it, it is what the last
// readiness pass saw.
type Health struct {
	State           string    // "off", "on", "moving" or "leaving"
	Ready           bool      // the panel moved to the subdomain: the host carries the subscriptions
	BridgeDownSince time.Time // when the panel lost its connection to the host's node; zero while it is up
	CAALost         bool      // the CAA record that names this panel's ACME account is gone and the owner did not waive it
	CertMissing     bool      // the host is ready, but the panel holds no valid certificate for the subdomain
}

// Health is the last Health the readiness pass (every 10 seconds while a host is set) recorded; the zero value before the first.
func (s *Service) Health() Health {
	s.hmu.Lock()
	defer s.hmu.Unlock()
	return s.health
}

// recordHealth is called under mu at the end of a readiness pass.
func (s *Service) recordHealth(ctx context.Context, st state) {
	h := Health{State: st.State}
	if st.State != stateOff {
		h.Ready = st.ReadyAt != ""
		h.BridgeDownSince = s.downSince
		h.CAALost = h.Ready && s.caaWarned
		h.CertMissing = h.Ready && s.cfg.Certificate == nil && !s.panelCert(ctx, st.Domain)
	}
	s.hmu.Lock()
	s.health = h
	s.hmu.Unlock()
}

// resetCAAWarning is called when applying routing under mu. The current host keeps its warning state while a
// move is pending; promoting a new host or assigning the role again starts with a clean slate.
func (s *Service) resetCAAWarning(prev, next state) {
	if next.ReadyAt == "" || prev.Domain != next.Domain || prev.Node != next.Node || prev.Path != next.Path {
		s.caaWarned = false
	}
}

func (s *Service) checkCAAWarning(ctx context.Context, st state) {
	switch _, status := s.caa(ctx, st.Domain); status {
	case "present":
		s.caaWarned = false
	case "absent":
		if !s.caaWarned && !s.caaWaived(ctx, st) {
			s.caaWarned = s.event(ctx, 2, "sub_host_caa_lost", st.Node, map[string]string{"domain": st.Domain})
		}
		// An unknown result neither confirms a loss nor ends an already warned episode.
	}
}

func (s *Service) event(ctx context.Context, sev int, code, nodeID string, params map[string]string) bool {
	if err := s.cfg.Store.InsertEvent(ctx, store.EventRow{Time: s.cfg.Now(), Severity: sev, Code: code, Source: "panel", NodeID: nodeID, Params: params}); err != nil {
		s.cfg.Log.Warn("subscription host: write event", "code", "sub_host_event_failed", "event", code, "err", err)
		return false
	}
	return true
}
