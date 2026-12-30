//go:build !js

// Package subhost is the panel's side of the subscription host (design/adr/0018-panel-behind-nat.md): one node serves a
// subdomain on its 443 and hands its TLS to the panel, which dials the node over the bridge. People's subscriptions and the
// agents' link then reach a panel that has no public address of its own.
package subhost

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/crypto/acme"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	subhostv1 "github.com/mistgate/mistgate/gen/mistgate/subhost/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	nodesubhost "github.com/mistgate/mistgate/internal/node/subhost"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/pubaddr"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
	"google.golang.org/protobuf/proto"
)

// Fleet is what the service needs of the fleet (*fleet.Fleet).
type Fleet interface {
	HasSession(nodeID string) bool
	SessionOnReturn(nodeID, authority string) bool
	HasSubHostMoveReceipt(nodeID, receipt string) bool
	InboundSpecs(ctx context.Context, nodeID string) ([]plugin.InboundSpec, error)
	SetSubHostSettings(roles map[string]*agentv1.SubHostRole, access *agentv1.SubHostAccess)
	SetPanelLink(linkURL string)
	SetLinkEnrollment(on bool)
	SetReturnEnrollment(on bool)
	StateChanged()
	PanelIdentity(now time.Time) ([]byte, *ecdsa.PrivateKey, error)
	SubHostTarget(ctx context.Context, nodeID, siteName, bootstrapPin string) (host, sni, pin string, public, ok bool)
	SubHostStatus(nodeID string) *agentv1.SubHostStatus
}

// Resolver looks up the addresses of a host (net.DefaultResolver).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type Config struct {
	Store           *store.Store
	Fleet           Fleet
	Addr            *pubaddr.Holder
	StepUp          func(context.Context) error // auth.Service.RequireStepUp; nil denies every change
	PrepareRecovery RecoveryPreparer            // saved pinned SSH access; attached before serving owner RPCs
	// LinkPrefix is the secret path prefix of the agent link ("/<secret>/").
	LinkPrefix string
	// ACMEDir is the autocert cache directory (the account key for the CAA record); "" = no account yet.
	ACMEDir string
	// Test seams.
	HostPort    uint16                                               // the hosts' port; 0 = 443
	ACMEClient  *acme.Client                                         // nil = Let's Encrypt
	Certificate func(*tls.ClientHelloInfo) (*tls.Certificate, error) // the subdomain's certificate instead of ACME's
	Resolver    Resolver
	CAA         func(ctx context.Context, name string) (issue []string, found bool, err error)
	Now         func() time.Time
	Log         *slog.Logger
}

// Service is the subscription host: the owner's RPCs and the routing the panel follows.
type Service struct {
	cfg Config
	mu  sync.Mutex // serialises routing transitions
	op  sync.Mutex // serialises start, recovery, finish and cancellation, including SSH outside mu

	cmu sync.Mutex
	cur state // the state of the last applyRouting

	tun *tunnel // tunnel.go

	// readiness.go; mu
	downSince time.Time
	downTold  bool
	caaWarned bool
	hmu       sync.Mutex // health (Health): read by the status of the integrations from any goroutine
	health    Health
	upSeam    func(nodeID string) bool // tests: whether the panel holds a connection to the host

	caaMu    sync.Mutex
	caaCache map[string]caaEntry
	account  string // the ACME account URI, once known

	// What the fleet was last told (applyRouting; mu): a push only when it changes, so a panel without a host, and a host
	// whose roles did not change, cause no settings round to the agents.
	sentRoles       map[string]*agentv1.SubHostRole
	sentAccess      *agentv1.SubHostAccess
	loadPending     bool // preserve the agents' last roles if start-up storage is temporarily unavailable
	sentLink        string
	sentEnrol       bool
	sentReturn      bool
	controlAgents   []*agentv1.SubHostAgentIdentity
	controlCapacity int // most recent estimate, for both admission and the reverse connection pool

	wake      chan struct{} // a host was set: Run starts ticking
	ready     chan struct{} // closed once a host was set: the tunnel's server starts (PublicTunnelReady)
	readyOnce sync.Once
}

// New builds the service; Load applies the stored state.
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if cfg.CAA == nil {
		cfg.CAA = lookupCAA
	}
	s := &Service{cfg: cfg, caaCache: map[string]caaEntry{}, wake: make(chan struct{}, 1), ready: make(chan struct{})}
	s.newTunnel()
	return s
}

// Load reads the stored state and applies it (the public address, the fleet's settings). The app calls it at start, so the
// first request already sees the right address. While the host is off the panel keeps the address it started with.
func (s *Service) Load(ctx context.Context) error {
	return s.load(ctx, false)
}

func (s *Service) load(ctx context.Context, onlyInitial bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if onlyInitial && s.sentRoles != nil {
		return nil
	}
	st, err := loadState(ctx, s.cfg.Store)
	if err != nil {
		if s.sentRoles == nil && !s.loadPending {
			s.cfg.Fleet.SetSubHostSettings(nil, nil)
			s.loadPending = true
		}
		return err
	}
	if st.State == stateOff && s.cfg.Addr != nil {
		st.PublicURL = s.cfg.Addr.PublicURL()
	}
	s.applyRouting(ctx, st)
	return nil
}

// Run retries loading the initial state, keeps the bridge dialers current, and rechecks readiness until ctx ends.
// Once an off state is known it only waits for a host to be set.
func (s *Service) Run(ctx context.Context) {
	defer s.Close()
	for {
		if err := s.load(ctx, true); err == nil {
			break
		} else if ctx.Err() == nil {
			s.cfg.Log.Warn("subscription host: read state", "code", "sub_host_state_read_failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
	var tick *time.Ticker
	defer func() {
		if tick != nil {
			tick.Stop()
		}
	}()
	for n := 1; ; n++ {
		if s.current().State == stateOff {
			if tick != nil {
				tick.Stop()
				tick = nil
			}
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			}
			continue
		}
		if tick == nil {
			tick = time.NewTicker(10 * time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if n%6 == 0 {
			s.refresh(ctx)
		} else {
			s.mu.Lock()
			s.syncDials(s.current())
			s.mu.Unlock()
		}
		s.checkReady(ctx)
	}
}

// refresh reapplies storage and refreshes the agents' control destinations, whose site names can change.
func (s *Service) refresh(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := loadState(ctx, s.cfg.Store)
	if err != nil {
		s.cfg.Log.Warn("subscription host: read state", "code", "sub_host_state_read_failed", "err", err)
		return
	}
	if st.State == stateOff {
		return
	}
	s.applyRouting(ctx, st)
}

// current is the state of the last applyRouting.
func (s *Service) current() state {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	return s.cur
}

// coded is a refusal the admin UI words itself ("err.<code>"): the code, then its values as a query string.
func coded(c connect.Code, code string, kv ...string) error {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	if len(q) > 0 {
		code += ": " + q.Encode()
	}
	return connect.NewError(c, errors.New(code))
}

func wrongState() error { return coded(connect.CodeFailedPrecondition, "sub_host_wrong_state") }

func (s *Service) internal(op string, err error) error {
	s.cfg.Log.Error("subscription host: "+op, "code", "sub_host_internal", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (s *Service) stepUp(ctx context.Context) error {
	if s.cfg.StepUp == nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("step-up unavailable"))
	}
	return s.cfg.StepUp(ctx)
}

// audit records a change: domains, names and node ids only, never the bridge path or the link prefix.
func (s *Service) audit(ctx context.Context, action string, params map[string]string) {
	actor := "unknown"
	if a, ok := auth.AdminFrom(ctx); ok {
		actor = a.ID
	}
	s.auditAs(ctx, actor, action, params)
}

// auditAs writes an audit row for actor (the SSH install acts for the admin who started it, not for a request).
func (s *Service) auditAs(ctx context.Context, actor, action string, params map[string]string) {
	raw, _ := json.Marshal(params)
	if err := s.cfg.Store.Audit(ctx, s.cfg.Now(), store.AuditEntry{Actor: actor, Action: action, Params: string(raw), Result: "ok"}); err != nil {
		s.cfg.Log.Warn("subscription host audit", "code", "sub_host_audit_failed", "action", action, "err", err)
	}
}

// normName checks a host name: lower case, DNS-name syntax, at least two labels, not an address. code is the refusal.
func normName(d, code string) (string, error) {
	d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
	bad := coded(connect.CodeInvalidArgument, code)
	if d == "" || len(d) > 253 || net.ParseIP(d) != nil {
		return "", bad
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", bad
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", bad
		}
		for _, c := range l {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", bad
			}
		}
	}
	return d, nil
}

func normDomain(d string) (string, error) { return normName(d, "sub_host_domain_invalid") }

// normSiteName is an optional site name: "" stays "".
func normSiteName(d string) (string, error) {
	if strings.TrimSpace(d) == "" {
		return "", nil
	}
	return normName(d, "sub_host_site_name_invalid")
}

func unfit(reason string) error {
	return coded(connect.CodeFailedPrecondition, "sub_host_node_unfit", "reason", reason)
}

// fitNode refuses a node that cannot be the host for domain with the site name siteName.
func (s *Service) fitNode(ctx context.Context, id, domain, siteName string, viaSSH bool) (store.NodeRow, error) {
	n, err := s.cfg.Store.Node(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return n, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return n, s.internal("read node", err)
	}
	switch {
	case n.State == "retired":
		return n, unfit("retired")
	case !viaSSH && !s.cfg.Fleet.HasSession(n.ID):
		return n, unfit("offline")
	// An offline upgrade cannot refresh its advertised capabilities until it reconnects.
	// The recovery provisioner instead checks the pinned server's actual executable.
	case !viaSSH && (!store.CapabilityPresent(n.AgentCaps, agentcap.SubHost) || !store.CapabilityPresent(n.AgentCaps, agentcap.SubHostControl)):
		return n, unfit("agent_too_old")
	}
	if reason, err := s.unfitReason(ctx, n, domain, siteName); err != nil {
		return n, s.internal("check node fit", err)
	} else if reason != "" {
		return n, unfit(reason)
	}
	return n, nil
}

// unfitReason checks the listeners and relays that would use the host's port.
func (s *Service) unfitReason(ctx context.Context, node store.NodeRow, domain, siteName string) (string, error) {
	why, err := s.cfg.Store.RelayOn443(ctx, node)
	if err != nil || why != "" {
		return why, err
	}
	specs, err := s.cfg.Fleet.InboundSpecs(ctx, node.ID)
	if err != nil {
		return "", err
	}
	routes, reason := plugin.SubHostRoutes(plugin.SubHostRole{Names: []string{domain}, Path: "/x", SiteName: siteName}, specs)
	if reason == "" && slices.ContainsFunc(routes, func(r plugin.TCPExtraRoute) bool { return slices.Contains(r.Route.Names, node.SubMirrorName) }) {
		reason = plugin.SubHostNameTaken // the node serves its subscription mirror under this name
	}
	if reason == "" {
		g, err := s.cfg.Store.RouterGate(ctx)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", err
		}
		// The routers' names are under the gate's domain, and the gate's own.
		if err == nil && (plugin.NameUnder(domain, g.Domain) || plugin.NameUnder(siteName, g.Domain) || plugin.NameUnder(g.Domain, domain)) {
			reason = plugin.SubHostNameTaken
		}
	}
	return reason, nil
}

// lackingLink is every enrolled, non-retired node whose agent cannot use authenticated control via the host.
func (s *Service) lackingLink(ctx context.Context) ([]*subhostv1.SubscriptionHostNodeRef, error) {
	nodes, err := s.cfg.Store.Nodes(ctx, false)
	if err != nil {
		return nil, err
	}
	var out []*subhostv1.SubscriptionHostNodeRef
	for _, n := range nodes {
		if n.State == "retired" || n.State == "pending" {
			continue
		}
		if !store.CapabilityPresent(n.AgentCaps, agentcap.SubHostControl) {
			out = append(out, &subhostv1.SubscriptionHostNodeRef{NodeId: n.ID, Name: n.Name})
		}
	}
	return out, nil
}

func refIDs(refs []*subhostv1.SubscriptionHostNodeRef) string {
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.NodeId
	}
	return strings.Join(ids, ",")
}

// pendingLeave lists every enrolled node that has not established a session on the return route.
func (s *Service) pendingLeave(ctx context.Context, st state) ([]*subhostv1.SubscriptionHostPendingNode, error) {
	if st.PublicURL == "" {
		return nil, nil // taking the panel offline was explicitly confirmed
	}
	u, err := url.Parse(st.PublicURL)
	if err != nil {
		return nil, err
	}
	return s.pending(ctx, func(id string) bool { return s.cfg.Fleet.SessionOnReturn(id, u.Host) })
}

func (s *Service) pendingMove(ctx context.Context, st state, receipt string) ([]*subhostv1.SubscriptionHostPendingNode, error) {
	if st.ReadyAt == "" && !st.recovery() {
		return nil, nil // no agent had been directed to the original host
	}
	return s.pending(ctx, func(id string) bool { return s.cfg.Fleet.HasSubHostMoveReceipt(id, receipt) })
}

func (s *Service) pending(ctx context.Context, ready func(string) bool) ([]*subhostv1.SubscriptionHostPendingNode, error) {
	nodes, err := s.cfg.Store.Nodes(ctx, false)
	if err != nil {
		return nil, err
	}
	var out []*subhostv1.SubscriptionHostPendingNode
	for _, n := range nodes {
		if n.State != "pending" && !ready(n.ID) {
			out = append(out, &subhostv1.SubscriptionHostPendingNode{NodeId: n.ID, Name: n.Name})
		}
	}
	slices.SortFunc(out, func(a, b *subhostv1.SubscriptionHostPendingNode) int { return strings.Compare(a.NodeId, b.NodeId) })
	return out, nil
}

// returnURL checks the address the panel goes back to: "" or http(s)://host[:port], like `mistgate setup --public-url`.
func returnURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return "", coded(connect.CodeInvalidArgument, "sub_host_return_url_required")
	}
	return u.Scheme + "://" + u.Host, nil
}

// linkURL is the agents' link address for a public URL: wss://host + the link prefix; "" without either.
func linkURL(publicURL, prefix string) string {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || prefix == "" {
		return ""
	}
	return "wss://" + u.Host + prefix
}

func (s *Service) controlAccess(ctx context.Context, st state) *agentv1.SubHostAccess {
	if st.State == stateOff || st.ReadyAt == "" {
		return nil
	}
	access := &agentv1.SubHostAccess{Domain: st.Domain, ReturnDirect: st.State == stateLeaving}
	add := func(id, site, path string) {
		agentPath := nodesubhost.AgentPath(path)
		host, name, _, _, _ := s.cfg.Fleet.SubHostTarget(ctx, id, site, "")
		if host != "" && name != "" {
			access.Hosts = append(access.Hosts, &agentv1.BridgeDial{EntryNodeId: id, Host: host, Sni: name,
				Port: uint32(s.hostPort()), Path: agentPath})
		} else if old := s.sentAccess; old.GetDomain() == st.Domain {
			for _, h := range old.GetHosts() {
				if h.EntryNodeId == id && h.Path == agentPath {
					access.Hosts = append(access.Hosts, h)
					break
				}
			}
		}
	}
	add(st.Node, st.SiteName, st.Path)
	if st.routingToNext() {
		add(st.Next, st.NextSiteName, st.NextPath)
		for _, route := range access.Hosts {
			if route.EntryNodeId == st.Next {
				// Bind the acknowledgement to the actual dial target as well as this operation.
				wire, _ := proto.Marshal(route)
				sum := sha256.Sum256(append([]byte(st.changeID()+"\x00"), wire...))
				access.MoveReceipt = hex.EncodeToString(sum[:])
				break
			}
		}
	}
	return access
}

// applyRouting makes the panel follow st: the hosts' roles, and, once the host is ready, the public address, the agents'
// link address and link-only enrolments. Call with mu held.
func (s *Service) applyRouting(ctx context.Context, st state) {
	s.resetCAAWarning(s.current(), st)
	s.cmu.Lock()
	s.cur = st
	s.cmu.Unlock()
	roles := map[string]*agentv1.SubHostRole{}
	if st.State != stateOff && st.Domain != "" && st.Path != "" {
		if capacity, err := s.fleetControlCapacity(ctx); err == nil {
			s.controlCapacity = capacity
		} else {
			s.cfg.Log.Warn("subscription host: read fleet size", "code", "sub_host_internal", "err", err)
		}
		if agents, err := s.controlIdentities(ctx); err == nil {
			s.controlAgents = agents
		} else {
			s.cfg.Log.Warn("subscription host: read fleet certificate identities", "code", "sub_host_internal", "err", err)
		}
		roles[st.Node] = hostRole(st.Domain, st.SiteName, st.Path, s.controlCapacity, s.controlAgents)
		if st.routingToNext() && st.Next != "" && st.NextPath != "" {
			roles[st.Next] = hostRole(st.Domain, st.NextSiteName, st.NextPath, s.controlCapacity, s.controlAgents)
		}
	} else {
		s.controlAgents = nil
	}
	hosted := (st.State == stateOn || st.State == stateMoving) && st.ReadyAt != ""
	if s.cfg.Addr != nil {
		prev := "" // not while leaving: the subdomain is about to go, and a device bound to it would go with it
		if hosted && st.PrevURL != st.PublicURL && strings.HasPrefix(st.PrevURL, "https://") {
			prev = st.PrevURL
		}
		s.cfg.Addr.SetPrevious(prev)
		s.cfg.Addr.Set(st.PublicURL)
	}
	link := ""
	returning := st.State == stateLeaving
	if hosted || returning {
		link = linkURL(st.PublicURL, s.cfg.LinkPrefix)
	}
	access := s.controlAccess(ctx, st)
	changed := s.loadPending || !sameRoles(roles, s.sentRoles) || !proto.Equal(access, s.sentAccess) || link != s.sentLink || hosted != s.sentEnrol || returning != s.sentReturn
	if s.sentRoles == nil || changed {
		s.cfg.Fleet.SetSubHostSettings(roles, access)
		s.cfg.Fleet.SetPanelLink(link)
		s.cfg.Fleet.SetLinkEnrollment(hosted)
		s.cfg.Fleet.SetReturnEnrollment(returning)
		if changed {
			s.cfg.Fleet.StateChanged()
		}
		s.sentRoles, s.sentAccess, s.sentLink, s.sentEnrol, s.sentReturn = roles, access, link, hosted, returning
		s.loadPending = false
	}
	if st.State != stateOff {
		s.readyOnce.Do(func() { close(s.ready) })
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	s.syncDials(st)
}

// transition loads the state, lets change edit it, saves and applies it. change returns the refusal, if any.
func (s *Service) transition(ctx context.Context, change func(st *state) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := loadState(ctx, s.cfg.Store)
	if err != nil {
		return s.internal("read state", err)
	}
	if err := change(&st); err != nil {
		return err
	}
	if err := saveState(ctx, s.cfg.Store, st); err != nil {
		if errors.Is(err, store.ErrNodeRetired) {
			return unfit("retired")
		}
		return s.internal("save state", err)
	}
	s.applyRouting(ctx, st)
	return nil
}

func stateOf(v string) subhostv1.SubscriptionHostState {
	switch v {
	case stateOn:
		return subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_ON
	case stateMoving:
		return subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_MOVING
	case stateLeaving:
		return subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_LEAVING
	}
	return subhostv1.SubscriptionHostState_SUBSCRIPTION_HOST_STATE_OFF
}

// view is the SubscriptionHost message of the current state. It holds no secret: no bridge path, no link prefix.
func (s *Service) view(ctx context.Context) (*subhostv1.SubscriptionHost, error) {
	st, err := loadState(ctx, s.cfg.Store)
	if err != nil {
		return nil, s.internal("read state", err)
	}
	h := &subhostv1.SubscriptionHost{State: stateOf(st.State), Domain: st.Domain, NodeId: st.Node, NextNodeId: st.Next,
		PublicUrl: st.PublicURL, SiteName: st.SiteName, Ready: st.ReadyAt != "", ChangeId: st.changeID(),
		NextSiteName: st.NextSiteName, Recovery: st.recovery(), RecoveryCleanupPending: st.recoveryCleanupPending()}
	if h.LackingLink, err = s.lackingLink(ctx); err != nil {
		return nil, s.internal("read nodes", err)
	}
	if st.State == stateOff {
		return h, nil
	}
	switch st.State {
	case stateLeaving:
		h.Pending, err = s.pendingLeave(ctx, st)
	case stateMoving:
		s.mu.Lock()
		var receipt string
		if s.cur.changeID() == st.changeID() {
			receipt = s.sentAccess.GetMoveReceipt()
		}
		s.mu.Unlock()
		h.Pending, err = s.pendingMove(ctx, st, receipt)
		h.PreviousHostLost = s.previousHostLost(st)
	}
	if err != nil {
		return nil, s.internal("read nodes", err)
	}
	s.addLive(ctx, st, h)
	if !h.Ready {
		h.NotReady = s.notReady(ctx, st)
	}
	h.CaaRecord, h.CaaStatus = s.caa(ctx, st.Domain)
	h.CaaWaived = s.caaWaived(ctx, st)
	return h, nil
}

// RoleOf is the subscription host role of a node now (the host, and the next one while moving): what its inbounds must fit.
func (s *Service) RoleOf(nodeID string) (plugin.SubHostRole, bool) {
	st := s.current()
	if st.State == stateOff || nodeID == "" {
		return plugin.SubHostRole{}, false
	}
	switch nodeID {
	case st.Node:
		return plugin.SubHostRole{Names: []string{st.Domain}, Path: st.Path, SiteName: st.SiteName}, true
	case st.Next:
		if st.routingToNext() {
			return plugin.SubHostRole{Names: []string{st.Domain}, Path: st.NextPath, SiteName: st.NextSiteName}, true
		}
	}
	return plugin.SubHostRole{}, false
}

// PublicTunnelReady closes once a host was set: the public server starts serving the tunnel's connections then.
func (s *Service) PublicTunnelReady() <-chan struct{} { return s.ready }

// sameRoles says two role sets are the same (the fleet then needs no push).
func sameRoles(a, b map[string]*agentv1.SubHostRole) bool {
	if len(a) != len(b) {
		return false
	}
	for id, r := range a {
		if !proto.Equal(r, b[id]) {
			return false
		}
	}
	return true
}
