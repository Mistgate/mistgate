// Package mirrorrpc is the SubscriptionMirrorService (proto/mistgate/submirror/v1): the owner chooses the nodes that serve
// people's subscriptions while the panel cannot be reached (ADR 0020). The roles that serve the admin API plug the handler in
// with app.Config.SubMirrorAPI; the Workers that do not (link, public, jobs, provision) never link it with its generated code.
//
// Who may call what is the table of internal/panel/auth (policy_submirror.go): the owner, and a token of the owner's level through
// an approved plan; the list tells a token no address.
package mirrorrpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	submirrorv1 "github.com/mistgate/mistgate/gen/mistgate/submirror/v1"
	"github.com/mistgate/mistgate/gen/mistgate/submirror/v1/submirrorv1connect"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Handler is app.Config.SubMirrorAPI: the SubscriptionMirrorService over c.
func Handler(c mirror.Admin) (string, http.Handler) {
	return submirrorv1connect.NewSubscriptionMirrorServiceHandler(rpc{c}, connect.WithReadMaxBytes(16<<10))
}

type rpc struct{ c mirror.Admin }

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
	r.c.Log.Error("subscription mirrors: "+op, "code", "sub_mirror_admin_failed", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func nameTaken() error { return coded(connect.CodeAlreadyExists, "sub_mirror_name_taken") }

func (r rpc) stepUp(ctx context.Context) error {
	if r.c.StepUp == nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("step-up unavailable"))
	}
	return r.c.StepUp(ctx)
}

// audit records a change: the node and the mirror's name, never the secret path or the pass.
// was is the name the mirror had before, "" when the node was none.
func (r rpc) audit(ctx context.Context, action, nodeID, name, was string) {
	actor := "unknown"
	if a, ok := auth.AdminFrom(ctx); ok {
		actor = a.ID
	}
	p := map[string]string{"node_id": nodeID, "name": name}
	if was != "" {
		p["was"] = was
	}
	params, _ := json.Marshal(p)
	e := store.AuditEntry{Actor: actor, Action: action, Params: string(params), Result: "ok"}
	if err := r.c.Store.Audit(ctx, r.c.Now(), e); err != nil {
		r.c.Log.Warn("subscription mirrors audit", "code", "sub_mirror_audit_failed", "action", action, "err", err)
	}
}

func (r rpc) ListSubscriptionMirrors(ctx context.Context, _ *connect.Request[submirrorv1.ListSubscriptionMirrorsRequest]) (*connect.Response[submirrorv1.ListSubscriptionMirrorsResponse], error) {
	mirrors, err := r.list(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&submirrorv1.ListSubscriptionMirrorsResponse{Mirrors: mirrors, Max: store.MaxSubMirrors}), nil
}

func (r rpc) list(ctx context.Context) ([]*submirrorv1.SubscriptionMirror, error) {
	rows, err := r.c.Store.SubMirrors(ctx)
	if err != nil {
		return nil, r.internal("read", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	nodes, err := r.c.Live(ctx)
	if err != nil {
		return nil, r.internal("read the nodes", err)
	}
	live := make(map[string]store.NodeLiveRow, len(nodes))
	for _, n := range nodes {
		live[n.NodeID] = n
	}
	base := ""
	if _, err := auth.OwnerSession(ctx); err == nil { // the address holds the secret path: no token is ever told it
		base = r.c.Base()
	}
	out := make([]*submirrorv1.SubscriptionMirror, len(rows))
	for i, m := range rows {
		n := live[m.NodeID]
		out[i] = &submirrorv1.SubscriptionMirror{NodeId: m.NodeID, NodeName: m.NodeName, Name: m.Name, Url: mirror.URL(base, m.Name),
			CreatedUnix: m.CreatedAt.Unix(), NodeOnline: n.Connected, AgentSupported: canServe(n.AgentCaps), Status: statusOf(m)}
	}
	return out, nil
}

// canServe: the agent keeps the records and serves them.
func canServe(caps []string) bool {
	return store.CapabilityPresent(caps, agentcap.SubMirror) && store.CapabilityPresent(caps, agentcap.SubMirrorServe)
}

// siteErrors are the codes of agent.v1.SubMirrorStatus.error.
var siteErrors = []string{"", "role_invalid", "role_not_saved", plugin.SubHostNamesInvalid, plugin.SubHostRealityForeign,
	plugin.SubHostHysteria2Site, plugin.SubHostPortUnshareable, plugin.SubHostNameTaken, "front_down", "site_certificate_unavailable"}

// statusOf is what the node said of its mirror, nil when it said nothing. A node's words reach the screen as codes only.
func statusOf(m store.SubMirror) *submirrorv1.SubscriptionMirrorStatus {
	if m.Status == "" {
		return nil
	}
	var s agentv1.SubMirrorStatus
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(m.Status), &s); err != nil {
		return nil
	}
	if !slices.Contains(siteErrors, s.Error) {
		s.Error = "unknown"
	}
	if strings.Trim(s.CertError, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_") != "" {
		s.CertError = "failed"
	}
	return &submirrorv1.SubscriptionMirrorStatus{ReportedUnix: m.StatusAt.Unix(), Error: s.Error, CertPublic: s.CertPublic,
		CertError: s.CertError, LastSyncUnix: s.LastSyncUnix, Synced: s.HaveSeq >= m.DueSeq, Snapshots: s.Snapshots, Bytes: s.Bytes,
		Served: s.Served, RefusedDevices: s.RefusedDevices, LastPassUnix: s.LastPassUnix, PassFailed: s.PassFailed}
}

// normName is the name as the certificate and the ClientHello have it.
func normName(name string) (string, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if !plugin.ValidSubMirrorName(name) {
		return "", coded(connect.CodeInvalidArgument, "sub_mirror_name_invalid")
	}
	return name, nil
}

// fitness is what the panel knows of a node that is to serve a mirror.
type fitness struct {
	unfit                string
	takesOver, strangers bool
}

// portFitness decides it for TCP 443: specs are the node's enabled inbounds, host its subscription host role, if any.
func portFitness(name string, specs []plugin.InboundSpec, host *plugin.SubHostRole) fitness {
	var hostRoutes []plugin.TCPExtraRoute
	if host != nil {
		hostRoutes, _ = plugin.SubHostRoutes(*host, specs) // one that is unfit has no routes, as on the node
	}
	routes, why := plugin.SubMirrorRoutesOn(plugin.SubHostPort, name, specs, hostRoutes)
	if why != "" {
		return fitness{unfit: why}
	}
	inbounds := 0
	for _, s := range specs {
		if s.Listen.Network == "tcp" && s.Listen.Port == plugin.SubHostPort {
			inbounds++
		}
	}
	return fitness{takesOver: inbounds == 1 && len(hostRoutes) == 0,
		strangers: routes[0].Route.Site && inbounds+len(hostRoutes) > 0}
}

// fit looks at the node and its TCP 443.
func (r rpc) fit(ctx context.Context, n store.NodeRow, name string) (fitness, error) {
	switch {
	case n.State == "retired":
		return fitness{unfit: "retired"}, nil
	case !canServe(n.AgentCaps):
		return fitness{unfit: "agent_too_old"}, nil
	}
	why, err := r.c.Store.RelayOn443(ctx, n)
	if err != nil || why != "" {
		return fitness{unfit: why}, err
	}
	specs, err := r.c.Specs(ctx, n.ID)
	if err != nil {
		return fitness{}, err
	}
	var host *plugin.SubHostRole
	if r.c.HostRole != nil {
		if role, ok := r.c.HostRole(n.ID); ok {
			host = &role
		}
	}
	f := portFitness(name, specs, host)
	f.takesOver = f.takesOver && n.SubMirrorName == "" // a mirror shares the port already
	return f, nil
}

// taken says whether the panel, a node, a service or another mirror has the name, or the routers' gate has it under its domain or
// holds its domain in it. The one n has already is its own.
func (r rpc) taken(ctx context.Context, n store.NodeRow, name string) (bool, error) {
	if name == n.SubMirrorName {
		return false, nil
	}
	switch g, err := r.c.Store.RouterGate(ctx); {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return false, err
	case plugin.NamesOverlap(name, g.Domain):
		return true, nil
	}
	own, err := r.c.OwnHosts(ctx)
	return slices.Contains(own, name), err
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

func (r rpc) CheckSubscriptionMirror(ctx context.Context, req *connect.Request[submirrorv1.CheckSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.CheckSubscriptionMirrorResponse], error) {
	name, err := normName(req.Msg.Name)
	if err != nil {
		return nil, err
	}
	n, err := r.node(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	f, err := r.fit(ctx, n, name)
	if err != nil {
		return nil, r.internal("check the node", err)
	}
	if f.unfit == "" {
		taken, err := r.taken(ctx, n, name)
		if err != nil {
			return nil, r.internal("read the names in use", err)
		}
		if taken {
			f = fitness{unfit: plugin.SubHostNameTaken}
		}
	}
	out := &submirrorv1.CheckSubscriptionMirrorResponse{Unfit: f.unfit, TakesOverPort: f.takesOver, StrangersSeeMirror: f.strangers}
	if r.c.CheckDNS != nil {
		out.DnsChecked = true
		if out.DnsMatches, out.DnsFound, out.DnsExpected, err = r.c.CheckDNS(ctx, n, name); err != nil {
			return nil, r.internal("check the name", err)
		}
	}
	return connect.NewResponse(out), nil
}

func (r rpc) SetSubscriptionMirror(ctx context.Context, req *connect.Request[submirrorv1.SetSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.SetSubscriptionMirrorResponse], error) {
	if err := r.stepUp(ctx); err != nil {
		return nil, err
	}
	name, err := normName(req.Msg.Name)
	if err != nil {
		return nil, err
	}
	if !mirror.UsableBase(r.c.Base()) {
		return nil, coded(connect.CodeFailedPrecondition, "sub_mirror_no_public_address")
	}
	n, err := r.node(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	f, err := r.fit(ctx, n, name)
	if err != nil {
		return nil, r.internal("check the node", err)
	}
	if f.unfit != "" {
		return nil, coded(connect.CodeFailedPrecondition, "sub_mirror_node_unfit", "reason", f.unfit)
	}
	if taken, err := r.taken(ctx, n, name); err != nil {
		return nil, r.internal("read the names in use", err)
	} else if taken {
		return nil, nameTaken()
	}
	if !req.Msg.SkipDns && r.c.CheckDNS != nil {
		ok, found, expected, err := r.c.CheckDNS(ctx, n, name)
		if err != nil {
			return nil, r.internal("check the name", err)
		}
		if !ok {
			return nil, coded(connect.CodeFailedPrecondition, "sub_mirror_dns_mismatch",
				"found", strings.Join(found, ","), "expected", strings.Join(expected, ","))
		}
	}
	if n, err = r.node(ctx, n.ID); err != nil { // the checks take seconds, and the journal names what this save changes
		return nil, err
	}
	switch err := r.c.Store.SetSubMirror(ctx, n.ID, name, r.c.Now()); {
	case errors.Is(err, store.ErrConflict):
		return nil, nameTaken()
	case errors.Is(err, store.ErrSubMirrorLimit):
		return nil, coded(connect.CodeFailedPrecondition, "sub_mirror_limit", "max", strconv.Itoa(store.MaxSubMirrors))
	case errors.Is(err, store.ErrNotFound): // retired since
		return nil, coded(connect.CodeFailedPrecondition, "sub_mirror_node_unfit", "reason", "retired")
	case err != nil:
		return nil, r.internal("save", err)
	}
	if name != n.SubMirrorName { // saved once more, nothing to tell
		r.audit(ctx, "mirror.set", n.ID, name, n.SubMirrorName)
	}
	r.c.Changed()
	mirrors, _ := r.list(ctx) // saved already: a failed read (logged) must not look like a refusal
	out := &submirrorv1.SetSubscriptionMirrorResponse{}
	if i := slices.IndexFunc(mirrors, func(m *submirrorv1.SubscriptionMirror) bool { return m.NodeId == n.ID }); i >= 0 {
		out.Mirror = mirrors[i]
	}
	return connect.NewResponse(out), nil
}

func (r rpc) RemoveSubscriptionMirror(ctx context.Context, req *connect.Request[submirrorv1.RemoveSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.RemoveSubscriptionMirrorResponse], error) {
	if err := r.stepUp(ctx); err != nil {
		return nil, err
	}
	name, was, err := r.c.Store.DeleteSubMirror(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, r.internal("remove", err)
	}
	if was {
		r.audit(ctx, "mirror.remove", req.Msg.NodeId, name, "")
		r.c.Changed()
	}
	return connect.NewResponse(&submirrorv1.RemoveSubscriptionMirrorResponse{}), nil
}
