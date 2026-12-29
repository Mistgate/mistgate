// Package routergaterpc is the RouterGateService (proto/mistgate/routergate/v1): the owner sets up the node that serves as the
// routers' gate and opens remote sign-ins to their pages. The roles that serve the admin API plug the handler in with
// app.Config.RouterGateAPI; the Workers that do not (link, public, jobs, provision) never link it with its generated code.
//
// Who may call what is the table of internal/panel/auth (policy_routergate.go): the owner's session only.
package routergaterpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	routergatev1 "github.com/mistgate/mistgate/gen/mistgate/routergate/v1"
	"github.com/mistgate/mistgate/gen/mistgate/routergate/v1/routergatev1connect"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/routerlink"
)

// routerOnline is how long after its last poll a router counts as reachable.
const routerOnline = 15 * time.Minute

// Handler is app.Config.RouterGateAPI: the RouterGateService over c.
func Handler(c routergate.Admin) (string, http.Handler) {
	return routergatev1connect.NewRouterGateServiceHandler(rpc{c}, connect.WithReadMaxBytes(16<<10))
}

type rpc struct{ c routergate.Admin }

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

func (r rpc) internal(op string, err error) error {
	r.c.Log.Error("router gate: "+op, "code", "router_gate_admin_failed", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (r rpc) stepUp(ctx context.Context) error {
	if r.c.StepUp == nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("step-up unavailable"))
	}
	return r.c.StepUp(ctx)
}

func actor(ctx context.Context) string {
	if a, ok := auth.AdminFrom(ctx); ok {
		return a.ID
	}
	return "unknown"
}

// audit records a change: ids and the gate's domain, never a link, a ticket, a token or a path.
func (r rpc) audit(ctx context.Context, action string, params map[string]string) {
	b, _ := json.Marshal(params)
	e := store.AuditEntry{Actor: actor(ctx), Action: action, Params: string(b), Result: "ok"}
	if err := r.c.Store.Audit(ctx, r.c.Now(), e); err != nil {
		r.c.Log.Warn("router gate audit", "code", "router_gate_audit_failed", "action", action, "err", err)
	}
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// gate returns the gate, or ok false when none is set.
func (r rpc) gate(ctx context.Context) (store.RouterGate, bool, error) {
	g, err := r.c.Store.RouterGate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return g, false, nil
	}
	if err != nil {
		return g, false, r.internal("read the gate", err)
	}
	return g, true, nil
}

func (r rpc) node(ctx context.Context, id string) (store.NodeRow, error) {
	n, err := r.c.Store.Node(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return n, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return n, r.internal("read the node", err)
	}
	return n, nil
}

func (r rpc) online(ctx context.Context, nodeID string) (bool, error) {
	live, err := r.c.Live(ctx)
	if err != nil {
		return false, r.internal("read the nodes", err)
	}
	return slices.ContainsFunc(live, func(n store.NodeLiveRow) bool { return n.NodeID == nodeID && n.Connected }), nil
}

// statusErrors are the codes of agent.v1.RouterGateStatus.error.
var statusErrors = []string{"", "role_invalid", plugin.SubHostNamesInvalid, plugin.SubHostRealityForeign, plugin.SubHostHysteria2Site,
	plugin.SubHostPortUnshareable, plugin.SubHostNameTaken, plugin.SubHostSiteNameRequired, "front_down", "site_certificate_unavailable"}

func (r rpc) fresh(g store.RouterGate) bool {
	return !g.StatusAt.IsZero() && r.c.Now().Sub(g.StatusAt) < store.RouterGateStatusTTL
}

func (r rpc) view(ctx context.Context) (*routergatev1.RouterGate, error) {
	g, ok, err := r.gate(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return &routergatev1.RouterGate{CaaRequired: routergate.CAARequiredDefault}, nil
	}
	n, err := r.node(ctx, g.NodeID)
	if err != nil {
		return nil, err
	}
	out := &routergatev1.RouterGate{NodeId: g.NodeID, NodeName: n.Name, Domain: g.Domain, CaaRequired: g.CAARequired,
		GateName: routergate.GateName(g.Domain), AgentSupported: store.CapabilityPresent(n.AgentCaps, agentcap.RouterGate)}
	if out.NodeOnline, err = r.online(ctx, n.ID); err != nil {
		return nil, err
	}
	if r.fresh(g) {
		code := g.Error
		if !slices.Contains(statusErrors, code) {
			code = "unknown"
		}
		out.Status = &routergatev1.RouterGateState{ReportedUnix: g.StatusAt.Unix(), Error: code, Routers: g.Routers, Browsers: g.Browsers}
	}
	accounts, err := r.c.Store.RouterGateAccounts(ctx)
	if err != nil {
		return nil, r.internal("read the routers", err)
	}
	if len(accounts) > 0 {
		caa := r.c.ReadCAA(ctx, g.Domain)
		for _, a := range accounts {
			out.Caa = append(out.Caa, &routergatev1.RouterGateCaa{DeviceId: a.DeviceID, Record: routergate.CAARecord(g.Domain, a.Account),
				State: caa.State(a.Account), Model: a.Model, UserName: a.UserName})
		}
		out.CaaExtra = caa.Extra(accounts)
	}
	return out, nil
}

func (r rpc) GetRouterGate(ctx context.Context, _ *connect.Request[routergatev1.GetRouterGateRequest]) (*connect.Response[routergatev1.GetRouterGateResponse], error) {
	gate, err := r.view(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&routergatev1.GetRouterGateResponse{Gate: gate}), nil
}

// choice checks what CheckRouterGate and SetRouterGate share: the domain's form, that nobody has it, the node.
func (r rpc) choice(ctx context.Context, nodeID, raw string) (domain string, n store.NodeRow, unfit string, err error) {
	domain, ok := routergate.NormDomain(raw)
	if !ok {
		return "", n, "", coded(connect.CodeInvalidArgument, "router_gate_domain_invalid")
	}
	name, err := r.c.TakenBy(ctx, domain)
	if err != nil {
		return "", n, "", r.internal("read the names in use", err)
	}
	if name != "" {
		return "", n, "", coded(connect.CodeAlreadyExists, "router_gate_domain_taken", "name", name)
	}
	if n, err = r.node(ctx, nodeID); err != nil {
		return "", n, "", err
	}
	if unfit, err = r.c.Unfit(ctx, n, domain); err != nil {
		return "", n, "", r.internal("check the node", err)
	}
	return domain, n, unfit, nil
}

func (r rpc) CheckRouterGate(ctx context.Context, req *connect.Request[routergatev1.CheckRouterGateRequest]) (*connect.Response[routergatev1.CheckRouterGateResponse], error) {
	domain, n, unfit, err := r.choice(ctx, req.Msg.NodeId, req.Msg.Domain)
	if err != nil {
		return nil, err
	}
	out := &routergatev1.CheckRouterGateResponse{Unfit: unfit}
	if out.DnsMatches, out.Found, out.Expected, err = r.c.CheckDNS(ctx, n, domain); err != nil {
		return nil, r.internal("check the name", err)
	}
	return connect.NewResponse(out), nil
}

func (r rpc) SetRouterGate(ctx context.Context, req *connect.Request[routergatev1.SetRouterGateRequest]) (*connect.Response[routergatev1.SetRouterGateResponse], error) {
	if err := r.stepUp(ctx); err != nil {
		return nil, err
	}
	domain, n, unfit, err := r.choice(ctx, req.Msg.NodeId, req.Msg.Domain)
	if err != nil {
		return nil, err
	}
	if unfit != "" {
		return nil, coded(connect.CodeFailedPrecondition, "router_gate_node_unfit", "reason", unfit)
	}
	if !req.Msg.SkipDns {
		ok, found, expected, err := r.c.CheckDNS(ctx, n, domain)
		if err != nil {
			return nil, r.internal("check the name", err)
		}
		if !ok {
			return nil, coded(connect.CodeFailedPrecondition, "router_gate_dns_mismatch",
				"found", strings.Join(found, ","), "expected", strings.Join(expected, ","))
		}
	}
	caa := routergate.CAARequiredDefault
	if g, ok, err := r.gate(ctx); err != nil {
		return nil, err
	} else if ok {
		caa = g.CAARequired
	}
	if req.Msg.CaaRequired != nil {
		caa = *req.Msg.CaaRequired
	}
	switch err := r.c.Store.SetRouterGate(ctx, n.ID, domain, caa, r.c.Now()); {
	case errors.Is(err, store.ErrNotFound): // retired since
		return nil, coded(connect.CodeFailedPrecondition, "router_gate_node_unfit", "reason", "retired")
	case err != nil:
		return nil, r.internal("save", err)
	}
	r.audit(ctx, "router_gate_set", map[string]string{"node_id": n.ID, "domain": domain})
	r.c.Changed()
	gate, _ := r.view(ctx) // saved already: a failed read (logged) must not look like a refusal
	return connect.NewResponse(&routergatev1.SetRouterGateResponse{Gate: gate}), nil
}

func (r rpc) RemoveRouterGate(ctx context.Context, _ *connect.Request[routergatev1.RemoveRouterGateRequest]) (*connect.Response[routergatev1.RemoveRouterGateResponse], error) {
	if err := r.stepUp(ctx); err != nil {
		return nil, err
	}
	was, err := r.c.Store.RemoveRouterGate(ctx, r.c.Now())
	if err != nil {
		return nil, r.internal("remove", err)
	}
	if was {
		r.audit(ctx, "router_gate_removed", map[string]string{})
		r.c.Changed()
	}
	return connect.NewResponse(&routergatev1.RemoveRouterGateResponse{}), nil
}

// readiness is what GetRouterLogin and OpenRouterLogin know of a router and its gate.
type readiness struct {
	blocked    []string
	gate       store.RouterGate
	node       store.NodeRow
	router     store.Router
	record     string
	extra      []string // the records to remove
	caaPresent bool
}

// ready says what stands in the way of a sign-in of the router, in the order the admin names it. The DNS is asked when a CAA
// record is required or a sign-in is to be opened, and not while one is open.
func (r rpc) ready(ctx context.Context, deviceID string, opening bool) (readiness, error) {
	var s readiness
	block := func(code string) { s.blocked = append(s.blocked, code) }
	now := r.c.Now()
	g, set, err := r.gate(ctx)
	if err != nil {
		return s, err
	}
	s.gate = g
	if !set {
		block("not_set_up")
	} else {
		if s.node, err = r.node(ctx, g.NodeID); err != nil {
			return s, err
		}
		if !store.CapabilityPresent(s.node.AgentCaps, agentcap.RouterGate) {
			block("node_old")
		}
		if online, err := r.online(ctx, g.NodeID); err != nil {
			return s, err
		} else if !online {
			block("node_offline")
		}
		if !r.fresh(g) || g.Error != "" || g.Pin == "" {
			block("gate_down")
		}
	}
	router, err := r.c.Store.Router(ctx, deviceID)
	switch {
	case errors.Is(err, store.ErrNotFound) || err == nil && (!router.Live || router.SeenAt.IsZero()):
		block("not_linked")
	case err != nil:
		return s, r.internal("read the router", err)
	default:
		s.router = router
		var state routerlink.State
		if router.State != "" {
			if err := json.Unmarshal([]byte(router.State), &state); err != nil {
				return s, r.internal("read the router's state", err)
			}
		}
		if !router.Trusted {
			block("untrusted")
		}
		// Without a number in its polls somebody could send an old one again. A router that is away may only not have polled since the
		// panel came out of a backup: "offline" says enough. One seen minutes before an update or a restore shows this until its next poll.
		noTurn := router.Turn == "" && now.Sub(router.SeenAt) < routerOnline
		if noTurn || len(state.Acts) > 0 && !slices.Contains(state.Acts, routerlink.ActLoginOpen) {
			block("unsupported")
		}
		if router.Level != "full" && router.Level != "consent" {
			block("level")
		}
		if !router.RemoteLogin {
			block("switch_off")
		}
		if now.Sub(router.SeenAt) >= routerOnline {
			block("offline")
		}
		if router.ACMEAccount == "" {
			block("no_account")
		}
	}
	l, err := r.c.Store.LatestRouterLogin(ctx, deviceID, now)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return s, r.internal("read the sign-in", err)
	}
	open := err == nil && l.ClosedAt.IsZero()
	if set && s.router.ACMEAccount != "" && !open && (g.CAARequired || opening) { // the page asks every few seconds while one is open
		accounts, err := r.c.Store.RouterGateAccounts(ctx)
		if err != nil {
			return s, r.internal("read the routers", err)
		}
		s.record = routergate.CAARecord(g.Domain, s.router.ACMEAccount)
		caa := r.c.ReadCAA(ctx, g.Domain)
		state := caa.State(s.router.ACMEAccount)
		s.extra = caa.Extra(accounts)
		s.caaPresent = state == routergate.CAAPresent && len(s.extra) == 0
		if g.CAARequired && state == routergate.CAAAbsent {
			block("needs_caa")
		}
		if g.CAARequired && len(s.extra) > 0 {
			block("caa_extra")
		}
		if g.CAARequired && state == routergate.CAAUnknown {
			block("caa_unknown")
		}
	}
	if open {
		block("open")
	}
	return s, nil
}

// sweep closes the sign-in of the router that is over, so that what is read next says so.
func (r rpc) sweep(ctx context.Context, deviceID string) error {
	closed, err := r.c.Store.SweepRouterLogins(ctx, deviceID, r.c.Now())
	if err != nil {
		return r.internal("close the sign-in that is over", err)
	}
	if closed {
		r.c.Changed()
	}
	return nil
}

func (r rpc) login(g store.RouterGate, l store.RouterLogin) *routergatev1.RouterLogin {
	out := &routergatev1.RouterLogin{Id: l.ID, State: l.State, Code: l.Code, CreatedUnix: unix(l.CreatedAt),
		ReadyUnix: unix(l.ReadyAt), ClosedUnix: unix(l.ClosedAt), CaaPresent: l.CAAPresent}
	if l.State == "ready" && l.ClosedAt.IsZero() && g.Domain != "" && r.c.Now().Sub(l.ReadyAt) < routergate.URLTTL {
		out.Url = r.c.Keys.URL(g, l)
	}
	return out
}

func (r rpc) GetRouterLogin(ctx context.Context, req *connect.Request[routergatev1.GetRouterLoginRequest]) (*connect.Response[routergatev1.GetRouterLoginResponse], error) {
	id := req.Msg.DeviceId
	if err := r.sweep(ctx, id); err != nil {
		return nil, err
	}
	s, err := r.ready(ctx, id, false)
	if err != nil {
		return nil, err
	}
	out := &routergatev1.GetRouterLoginResponse{Blocked: s.blocked}
	if slices.Contains(s.blocked, "needs_caa") {
		out.CaaRecord = s.record
	}
	if slices.Contains(s.blocked, "caa_extra") {
		out.CaaExtra = s.extra
	}
	l, err := r.c.Store.LatestRouterLogin(ctx, id, r.c.Now())
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, r.internal("read the sign-in", err)
	default:
		out.Login = r.login(s.gate, l)
	}
	return connect.NewResponse(out), nil
}

func refused(code string) error {
	return coded(connect.CodeFailedPrecondition, "router_login_"+code)
}

func (r rpc) OpenRouterLogin(ctx context.Context, req *connect.Request[routergatev1.OpenRouterLoginRequest]) (*connect.Response[routergatev1.OpenRouterLoginResponse], error) {
	if err := r.stepUp(ctx); err != nil {
		return nil, err
	}
	id := req.Msg.DeviceId
	if err := r.sweep(ctx, id); err != nil {
		return nil, err
	}
	s, err := r.ready(ctx, id, true)
	if err != nil {
		return nil, err
	}
	if len(s.blocked) > 0 {
		return nil, refused(s.blocked[0])
	}
	var addrs []string
	for _, a := range r.c.Addresses(ctx, s.node) {
		addrs = append(addrs, a.String())
	}
	if len(addrs) == 0 {
		return nil, refused("gate_down")
	}
	now := r.c.Now()
	l := store.RouterLogin{ID: store.NewID("lgn_"), DeviceID: id, PublicKey: s.router.PublicKey, CommandID: store.NewID("rcm_"),
		Addrs: addrs, Actor: actor(ctx), State: store.RouterLoginPreparing, CAAPresent: s.caaPresent, CreatedAt: now}
	switch err := r.c.Store.OpenRouterLogin(ctx, l, s.gate, now); {
	case errors.Is(err, store.ErrRouterLoginOpen):
		return nil, refused("open")
	case errors.Is(err, store.ErrNotFound): // the router changed since it was read
		return nil, refused("not_linked")
	case err != nil:
		return nil, r.internal("open a sign-in", err)
	}
	r.audit(ctx, "router_login_opened", map[string]string{"device": id, "id": l.ID})
	r.c.Changed()
	return connect.NewResponse(&routergatev1.OpenRouterLoginResponse{Login: r.login(s.gate, l)}), nil
}

func (r rpc) CloseRouterLogin(ctx context.Context, req *connect.Request[routergatev1.CloseRouterLoginRequest]) (*connect.Response[routergatev1.CloseRouterLoginResponse], error) {
	id, err := r.c.Store.CloseRouterLogin(ctx, req.Msg.DeviceId, req.Msg.LoginId, r.c.Now())
	if err != nil {
		return nil, r.internal("close a sign-in", err)
	}
	if id != "" {
		r.audit(ctx, "router_login_closed", map[string]string{"device": req.Msg.DeviceId, "id": id})
		r.c.Changed() // the node cuts the sign-in at once, whether the router hears of it or not
	}
	return connect.NewResponse(&routergatev1.CloseRouterLoginResponse{}), nil
}
