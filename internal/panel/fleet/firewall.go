package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/tcpcheck"
)

// The server firewall of a node (issue #82; admin firewall.proto, agent.proto "FIREWALL MANAGEMENT").
//
// The panel keeps nothing between calls: the node holds the state of an enable (managed, armed_until, rolled_back) and a
// plan reports it, so the waiting screen's CheckFirewall reads the truth every time, on the edge edition (no process that
// outlives a request) as on a VPS, and after a panel restart. Confirming needs someone to ask: with nobody watching the
// node rolls back, which is the safe side.

const (
	// firewallWait bounds one ManageFirewall: an enable runs a dozen ufw commands on the node.
	firewallWait       = 150 * time.Second
	maxFirewallNote    = 60
	maxFirewallExcepts = 32
)

// firewallNode is a live node whose agent can manage its firewall.
func (f *Fleet) firewallNode(ctx context.Context, nodeID string) (store.NodeRow, store.NodeLiveRow, error) {
	n, err := f.st.Node(ctx, nodeID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.State == "retired") {
		return n, store.NodeLiveRow{}, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return n, store.NodeLiveRow{}, internalErr(f.log.Error, "firewall", err)
	}
	live, err := f.liveRowsForNode(ctx, n.ID, true)
	if err != nil {
		return n, live, internalErr(f.log.Error, "read node live projection", err)
	}
	if !live.Connected {
		return n, live, errNodeOffline
	}
	if !slices.Contains(live.AgentCaps, agentcap.Firewall) {
		return n, live, connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
	}
	return n, live, nil
}

func (f *Fleet) manageFirewall(ctx context.Context, n store.NodeRow, live store.NodeLiveRow, m *agentv1.ManageFirewall) (*agentv1.CommandResult, error) {
	return f.commandWithLive(ctx, n.ID, firewallWait, func(reqID string) *agentv1.ConnectResponse {
		m.RequestId = reqID
		return &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_ManageFirewall{ManageFirewall: m}}
	}, &live)
}

// firewallFailure turns a node's refusal into the RPC error the SPA reads (the words of agent.proto).
func firewallFailure(r *agentv1.CommandResult) error {
	e := r.GetError()
	switch {
	case strings.HasPrefix(e, "refused: "), e == "not_managed", e == "rolled_back", e == "unsupported":
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(clip(e, 64)))
	case e == "bad_params":
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the node did not accept the request: "+clip(r.GetDetail(), 200)))
	}
	return connect.NewError(connect.CodeInternal, errors.New("the node could not change its firewall: "+clip(r.GetDetail(), 200)))
}

// firewallExceptions checks the owner's exceptions before anything goes to the node (the node checks them again).
func firewallExceptions(in []*adminv1.FirewallException) ([]*agentv1.FirewallException, error) {
	if len(in) > maxFirewallExcepts {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("at most 32 exceptions"))
	}
	out := make([]*agentv1.FirewallException, 0, len(in))
	for _, e := range in {
		to := e.To
		if to == 0 {
			to = e.From
		}
		switch {
		case e.Protocol != "tcp" && e.Protocol != "udp":
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("exception protocol must be tcp or udp"))
		case e.From == 0 || e.From > 65535 || to < e.From || to > 65535:
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("exception ports must be 1-65535, from <= to"))
		case len(e.Note) > maxFirewallNote || strings.ContainsFunc(e.Note, func(r rune) bool { return r < 0x20 || r == 0x7f }):
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("exception note: at most 60 bytes, one line"))
		}
		out = append(out, &agentv1.FirewallException{Protocol: e.Protocol, From: e.From, To: to, Note: e.Note})
	}
	return out, nil
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// firewallPlanMsg reads the plan params of agent.proto.
func firewallPlanMsg(p map[string]string) *adminv1.FirewallPlan {
	out := &adminv1.FirewallPlan{
		Refusal: clip(p["refusal"], 32), UfwEnabled: p["enabled"] == "1", Policy: clip(p["policy"], 8), Web80: p["web80"] == "1",
		Tcp: splitList(p["tcp"]), Udp: splitList(p["udp"]), Foreign: splitList(p["foreign"]), Conflicts: splitList(p["conflicts"]),
		Exceptions: exceptionsOf(p["exceptions_json"]),
	}
	for _, s := range splitList(p["ssh"]) {
		if n, err := strconv.ParseUint(s, 10, 16); err == nil && n > 0 {
			out.Ssh = append(out.Ssh, uint32(n))
		}
	}
	return out
}

func exceptionsOf(js string) []*adminv1.FirewallException {
	if js == "" {
		return nil
	}
	var in []struct {
		Protocol string `json:"protocol"`
		From     uint32 `json:"from"`
		To       uint32 `json:"to"`
		Note     string `json:"note"`
	}
	if json.Unmarshal([]byte(js), &in) != nil {
		return nil
	}
	out := make([]*adminv1.FirewallException, 0, len(in))
	for _, e := range in {
		out = append(out, &adminv1.FirewallException{Protocol: e.Protocol, From: e.From, To: e.To, Note: clip(e.Note, maxFirewallNote)})
	}
	return out
}

// firewallStatusOf is where an enable stands, from the params of a plan.
func firewallStatusOf(p map[string]string, now time.Time) *adminv1.FirewallStatus {
	armed, _ := strconv.ParseInt(p["armed_until"], 10, 64)
	rolled, _ := strconv.ParseInt(p["rolled_back"], 10, 64)
	st := &adminv1.FirewallStatus{State: adminv1.FirewallState_FIREWALL_STATE_OFF}
	switch {
	case p["managed"] == "1" && armed > 0 && now.Unix() > armed:
		st.State, st.ArmedUntilUnix = adminv1.FirewallState_FIREWALL_STATE_ROLLING_BACK, armed
	case p["managed"] == "1" && armed > 0:
		st.State, st.ArmedUntilUnix = adminv1.FirewallState_FIREWALL_STATE_WAITING, armed
	case p["managed"] == "1":
		st.State = adminv1.FirewallState_FIREWALL_STATE_MANAGED
		st.Exceptions = exceptionsOf(p["exceptions_json"])
	case rolled > 0:
		st.State, st.RolledBackUnix = adminv1.FirewallState_FIREWALL_STATE_ROLLED_BACK, rolled
	}
	return st
}

// sshKeep is the SSH port the panel itself uses for the node (its saved server access), which the node keeps open besides
// the ones sshd reports; 0 = none saved.
func (f *Fleet) sshKeep(ctx context.Context, n store.NodeRow) (host string, port uint16) {
	a, err := f.st.NodeServerAccess(ctx, n.ID)
	if err != nil || a.SSHPort == 0 {
		return "", 0
	}
	return a.SSHHost, a.SSHPort
}

// sshProbeAddr is what the panel checks: the saved server access, else the node's address and the first SSH port of the plan.
func (f *Fleet) sshProbeAddr(ctx context.Context, n store.NodeRow, ssh []uint32) (host string, port uint16) {
	if h, p := f.sshKeep(ctx, n); p != 0 {
		if h == "" {
			h = n.Address
		}
		return h, p
	}
	if len(ssh) == 0 || n.Address == "" {
		return "", 0
	}
	return n.Address, uint16(ssh[0])
}

// sshReachable checks host:port from outside the node: another node with "tcpcheck/1" (a plain connect), else a VPS panel
// itself. code is "" when it was checked, else no_checker or the checker's error.
func (f *Fleet) sshReachable(ctx context.Context, target store.NodeRow, host string, port uint16) (ok bool, code string) {
	if host == "" || port == 0 {
		return false, "no_address"
	}
	liveRows, err := f.Live(ctx)
	if err != nil {
		return false, "failed"
	}
	nodes, err := f.st.Nodes(ctx, false)
	if err != nil {
		return false, "failed"
	}
	senders := f.portSenders(target, nodes, liveRowsByID(liveRows), agentcap.TCPCheck)
	if len(senders) > 2 {
		senders = senders[:2]
	}
	if panelSendsUDP {
		senders = append(senders, portSender{panel: true})
	}
	if len(senders) == 0 {
		return false, "no_checker"
	}
	code = "failed"
	for _, s := range senders {
		verdicts, c := f.probeTCPTargets(ctx, host, s, []tcpTarget{{Port: port, Kind: tcpcheck.KindConnect}}, nil, nil)
		if c != "" {
			code = c
			continue
		}
		if verdicts[port] == tcpcheck.VerdictOurs {
			return true, ""
		}
		code = "" // checked, and it did not answer
	}
	return false, code
}

func (s nodeService) PlanFirewall(ctx context.Context, req *connect.Request[adminv1.PlanFirewallRequest]) (*connect.Response[adminv1.PlanFirewallResponse], error) {
	f := s.f
	exceptions, err := firewallExceptions(req.Msg.Exceptions)
	if err != nil {
		return nil, err
	}
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	m := &agentv1.ManageFirewall{Action: "plan", Exceptions: exceptions}
	if _, p := f.sshKeep(ctx, n); p != 0 {
		m.KeepTcp = []uint32{uint32(p)}
	}
	r, err := f.manageFirewall(ctx, n, live, m)
	if err != nil {
		return nil, err
	}
	if !r.Ok && !strings.HasPrefix(r.Error, "refused: ") { // a refusal still has the facts
		return nil, firewallFailure(r)
	}
	plan := firewallPlanMsg(r.Params)
	if plan.Refusal == "" {
		host, port := f.sshProbeAddr(ctx, n, plan.Ssh)
		if port != 0 {
			plan.SshProbe = net.JoinHostPort(host, strconv.Itoa(int(port)))
			plan.SshReachable, _ = f.sshReachable(ctx, n, host, port)
		}
	}
	return connect.NewResponse(&adminv1.PlanFirewallResponse{Plan: plan}), nil
}

func (s nodeService) EnableFirewall(ctx context.Context, req *connect.Request[adminv1.EnableFirewallRequest]) (*connect.Response[adminv1.EnableFirewallResponse], error) {
	f := s.f
	exceptions, err := firewallExceptions(req.Msg.Exceptions)
	if err != nil {
		return nil, err
	}
	if rs := req.Msg.RollbackS; rs != 0 && (rs < 60 || rs > 600) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("rollback_s must be 60-600"))
	}
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	m := &agentv1.ManageFirewall{Action: "enable", Exceptions: exceptions, RollbackS: req.Msg.RollbackS}
	if _, p := f.sshKeep(ctx, n); p != 0 {
		m.KeepTcp = []uint32{uint32(p)}
	}
	r, err := f.manageFirewall(ctx, n, live, m)
	if err != nil {
		return nil, err
	}
	audit := map[string]string{"node_id": n.ID, "node": n.Name, "exceptions": strconv.Itoa(len(exceptions)),
		"rollback_s": strconv.Itoa(int(req.Msg.RollbackS)), "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)}
	f.audit(ctx, "node.firewall_enable", audit)
	if !r.Ok {
		return nil, firewallFailure(r)
	}
	plan := firewallPlanMsg(r.Params)
	status := firewallStatusOf(map[string]string{"managed": "1", "armed_until": r.Params["armed_until"]}, f.now())
	host, port := f.sshProbeAddr(ctx, n, plan.Ssh)
	if port != 0 {
		plan.SshProbe = net.JoinHostPort(host, strconv.Itoa(int(port)))
		status.SshProbe = plan.SshProbe
	}
	return connect.NewResponse(&adminv1.EnableFirewallResponse{Plan: plan, Status: status}), nil
}

// firewallStatus asks the node where an enable stands (a plan: it changes nothing).
func (f *Fleet) firewallStatus(ctx context.Context, n store.NodeRow, live store.NodeLiveRow) (*adminv1.FirewallStatus, []uint32, error) {
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "plan"})
	if err != nil {
		return nil, nil, err
	}
	if !r.Ok && !strings.HasPrefix(r.Error, "refused: ") {
		return nil, nil, firewallFailure(r)
	}
	return firewallStatusOf(r.Params, f.now()), firewallPlanMsg(r.Params).Ssh, nil
}

func (s nodeService) CheckFirewall(ctx context.Context, req *connect.Request[adminv1.CheckFirewallRequest]) (*connect.Response[adminv1.CheckFirewallResponse], error) {
	f := s.f
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	st, ssh, err := f.firewallStatus(ctx, n, live)
	if err != nil {
		return nil, err
	}
	if !req.Msg.ConfirmIfReachable || st.State != adminv1.FirewallState_FIREWALL_STATE_WAITING {
		return connect.NewResponse(&adminv1.CheckFirewallResponse{Status: st}), nil
	}
	host, port := f.sshProbeAddr(ctx, n, ssh)
	if port != 0 {
		st.SshProbe = net.JoinHostPort(host, strconv.Itoa(int(port)))
	}
	st.SshReachable, st.SshError = f.sshReachable(ctx, n, host, port)
	if !st.SshReachable {
		return connect.NewResponse(&adminv1.CheckFirewallResponse{Status: st}), nil
	}
	next, err := f.confirmFirewall(ctx, n, live, "ssh_reached")
	if err != nil {
		return nil, err
	}
	next.SshProbe, next.SshReachable = st.SshProbe, true
	return connect.NewResponse(&adminv1.CheckFirewallResponse{Status: next}), nil
}

// confirmFirewall stops the rollback and returns the status after it: MANAGED, or ROLLED_BACK when it had already run.
func (f *Fleet) confirmFirewall(ctx context.Context, n store.NodeRow, live store.NodeLiveRow, by string) (*adminv1.FirewallStatus, error) {
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "confirm"})
	if err != nil {
		return nil, err
	}
	f.audit(ctx, "node.firewall_confirm", map[string]string{"node_id": n.ID, "node": n.Name, "by": by, "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)})
	if !r.Ok && r.Error != "rolled_back" {
		return nil, firewallFailure(r)
	}
	st, _, err := f.firewallStatus(ctx, n, live)
	if err != nil {
		return nil, err
	}
	st.Confirmed = r.Ok
	return st, nil
}

func (s nodeService) ConfirmFirewall(ctx context.Context, req *connect.Request[adminv1.ConfirmFirewallRequest]) (*connect.Response[adminv1.ConfirmFirewallResponse], error) {
	f := s.f
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	st, err := f.confirmFirewall(ctx, n, live, "owner")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ConfirmFirewallResponse{Status: st}), nil
}

func (s nodeService) SetFirewallExceptions(ctx context.Context, req *connect.Request[adminv1.SetFirewallExceptionsRequest]) (*connect.Response[adminv1.SetFirewallExceptionsResponse], error) {
	f := s.f
	exceptions, err := firewallExceptions(req.Msg.Exceptions)
	if err != nil {
		return nil, err
	}
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "exceptions", Exceptions: exceptions})
	if err != nil {
		return nil, err
	}
	f.audit(ctx, "node.firewall_exceptions", map[string]string{"node_id": n.ID, "node": n.Name, "exceptions": strconv.Itoa(len(exceptions)), "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)})
	if !r.Ok {
		return nil, firewallFailure(r)
	}
	return connect.NewResponse(&adminv1.SetFirewallExceptionsResponse{}), nil
}

func (s nodeService) DisableFirewall(ctx context.Context, req *connect.Request[adminv1.DisableFirewallRequest]) (*connect.Response[adminv1.DisableFirewallResponse], error) {
	f := s.f
	n, live, err := f.firewallNode(ctx, req.Msg.NodeId)
	if err != nil {
		return nil, err
	}
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "disable"})
	if err != nil {
		return nil, err
	}
	f.audit(ctx, "node.firewall_disable", map[string]string{"node_id": n.ID, "node": n.Name, "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)})
	if !r.Ok {
		return nil, firewallFailure(r)
	}
	return connect.NewResponse(&adminv1.DisableFirewallResponse{}), nil
}
