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

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/tcpcheck"
	"github.com/mistgate/mistgate/internal/udpcheck"
)

// The server firewall of a node (issue #82; firewall/v1 firewall.proto, agent.proto "FIREWALL MANAGEMENT").
//
// The panel keeps nothing between calls: the node holds the state of an enable (managed, armed_until, rolled_back) and a
// plan reports it, so the waiting screen's CheckFirewall reads the truth every time, on the edge edition (no process that
// outlives a request) as on a VPS, and after a panel restart. Confirming needs someone to ask: with nobody watching the
// node rolls back, which is the safe side.
//
// The messages of the API are not imported here: the Fleet methods below take and return the plain types of this file, and
// internal/panel/fleet/firewallrpc turns them into the generated ones. That package alone links the firewall messages, so the
// Workers that do not serve the firewall do not carry them (scripts/check-edge-sizes.sh).

// FirewallException is one port or range the owner keeps open by hand (FirewallException of firewall.proto).
type FirewallException struct {
	Protocol string // tcp | udp
	From, To uint32
	Note     string
}

// FirewallPlan is what enabling would keep open and close, as the node sees it now (FirewallPlan of firewall.proto).
type FirewallPlan struct {
	Refusal      string
	UfwEnabled   bool
	Policy       string
	Ssh          []uint32
	Tcp, Udp     []string
	Web80        bool
	Foreign      []string
	Conflicts    []string
	Forward      []string // what the node forwards (awg, relay, warp): enabling adds narrow FORWARD exceptions for it
	Exceptions   []FirewallException
	SshProbe     string
	SshReachable bool
}

// FirewallState is where an enable stands. The values are those of FirewallState in firewall.proto.
type FirewallState int32

const (
	FirewallStateOff         FirewallState = 1
	FirewallStateWaiting     FirewallState = 2
	FirewallStateRollingBack FirewallState = 3
	FirewallStateManaged     FirewallState = 4
	FirewallStateRolledBack  FirewallState = 5
)

// FirewallStatus is FirewallStatus of firewall.proto.
type FirewallStatus struct {
	State        FirewallState
	ArmedUntil   int64 // unix seconds
	RolledBack   int64 // unix seconds
	SshProbe     string
	SshReachable bool
	Confirmed    bool
	SshError     string
	Exceptions   []FirewallException
}

const (
	// firewallWait bounds one ManageFirewall: an enable runs a dozen ufw commands on the node.
	firewallWait       = 150 * time.Second
	maxFirewallNote    = 60
	maxFirewallExcepts = 32
)

// stepUp asks for the fresh sign-in factor of a change that closes or opens the server (Config.StepUp; nil denies).
func (f *Fleet) stepUp(ctx context.Context) error {
	if f.cfg.StepUp == nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("step-up is not available here"))
	}
	return f.cfg.StepUp(ctx)
}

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
	case strings.HasPrefix(e, "refused: "), e == "not_managed", e == "rolled_back", e == "stale", e == "unsupported":
		return connect.NewError(connect.CodeFailedPrecondition, errors.New(clip(e, 64)))
	case e == "bad_params":
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the node did not accept the request: "+clip(r.GetDetail(), 200)))
	}
	return connect.NewError(connect.CodeInternal, errors.New("the node could not change its firewall: "+clip(r.GetDetail(), 200)))
}

// firewallExceptions checks the owner's exceptions before anything goes to the node (the node checks them again).
func firewallExceptions(in []FirewallException) ([]*agentv1.FirewallException, error) {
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
func firewallPlanOf(p map[string]string) *FirewallPlan {
	out := &FirewallPlan{
		Refusal: clip(p["refusal"], 32), UfwEnabled: p["enabled"] == "1", Policy: clip(p["policy"], 8), Web80: p["web80"] == "1",
		Tcp: splitList(p["tcp"]), Udp: splitList(p["udp"]), Foreign: splitList(p["foreign"]), Conflicts: splitList(p["conflicts"]), Forward: splitList(p["forward"]),
		Exceptions: exceptionsOf(p["exceptions_json"]),
	}
	for _, s := range splitList(p["ssh"]) {
		if n, err := strconv.ParseUint(s, 10, 16); err == nil && n > 0 {
			out.Ssh = append(out.Ssh, uint32(n))
		}
	}
	return out
}

func exceptionsOf(js string) []FirewallException {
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
	out := make([]FirewallException, 0, len(in))
	for _, e := range in {
		out = append(out, FirewallException{Protocol: e.Protocol, From: e.From, To: e.To, Note: clip(e.Note, maxFirewallNote)})
	}
	return out
}

// firewallStatusOf is where an enable stands, from the params of a plan.
func firewallStatusOf(p map[string]string, now time.Time) *FirewallStatus {
	armed, _ := strconv.ParseInt(p["armed_until"], 10, 64)
	rolled, _ := strconv.ParseInt(p["rolled_back"], 10, 64)
	st := &FirewallStatus{State: FirewallStateOff}
	switch {
	case p["managed"] == "1" && armed > 0 && now.Unix() > armed:
		st.State, st.ArmedUntil = FirewallStateRollingBack, armed
	case p["managed"] == "1" && armed > 0:
		st.State, st.ArmedUntil = FirewallStateWaiting, armed
	case p["managed"] == "1":
		st.State = FirewallStateManaged
		st.Exceptions = exceptionsOf(p["exceptions_json"])
	case rolled > 0:
		st.State, st.RolledBack = FirewallStateRolledBack, rolled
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

// sshTarget is one host and the SSH ports that must answer there.
type sshTarget struct {
	host  string
	ports []uint16
}

// sshTargets is what the panel checks before confirming: every SSH port of the plan at the node's address, and the saved
// server access when it names another host. All of it has to answer: one open port or one address is not the owner's way in.
func (f *Fleet) sshTargets(ctx context.Context, n store.NodeRow, ssh []uint32) []sshTarget {
	var out []sshTarget
	if n.Address != "" && len(ssh) > 0 {
		t := sshTarget{host: n.Address}
		for _, p := range ssh {
			if len(t.ports) < tcpcheck.MaxTargets {
				t.ports = append(t.ports, uint16(p))
			}
		}
		out = append(out, t)
	}
	if h, p := f.sshKeep(ctx, n); p != 0 && h != "" && h != n.Address {
		out = append(out, sshTarget{host: h, ports: []uint16{p}})
	}
	return out
}

func sshProbeText(ts []sshTarget) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		ports := make([]string, len(t.ports))
		for j, p := range t.ports {
			ports[j] = strconv.Itoa(int(p))
		}
		parts[i] = net.JoinHostPort(t.host, strings.Join(ports, ","))
	}
	return strings.Join(parts, " ")
}

// sshReachable says every target answers a plain TCP connect from outside the node: other nodes with "tcpcheck/1", and a
// VPS panel itself unless it runs on the node's own host (that connect would not cross the node's firewall from outside).
// code is "" when it was checked, else no_address, no_checker or the checker's error.
func (f *Fleet) sshReachable(ctx context.Context, target store.NodeRow, ts []sshTarget) (ok bool, code string) {
	if len(ts) == 0 {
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
	if panelSendsUDP && !f.panelOnHost(ctx, ts) {
		senders = append(senders, portSender{panel: true})
	}
	if len(senders) == 0 {
		return false, "no_checker"
	}
	for _, t := range ts {
		answered, c := f.sshAnswers(ctx, t, senders)
		if c != "" {
			return false, c
		}
		if !answered {
			return false, ""
		}
	}
	return true, ""
}

// panelOnHost: the panel holds one of the targets' addresses itself.
func (f *Fleet) panelOnHost(ctx context.Context, ts []sshTarget) bool {
	for _, t := range ts {
		if a, err := udpcheck.Resolve(ctx, t.host); err != nil || panelHasAddress(a) {
			return true // unresolved: do not count the panel as outside either
		}
	}
	return false
}

// sshAnswers: one sender reached every port of the target.
func (f *Fleet) sshAnswers(ctx context.Context, t sshTarget, senders []portSender) (bool, string) {
	probes := make([]tcpTarget, len(t.ports))
	for i, p := range t.ports {
		probes[i] = tcpTarget{Port: p, Kind: tcpcheck.KindConnect}
	}
	code := "failed"
	for _, s := range senders {
		verdicts, c := f.probeTCPTargets(ctx, t.host, s, probes, nil, nil)
		if c != "" {
			code = c
			continue
		}
		code = ""
		all := true
		for _, p := range t.ports {
			all = all && verdicts[p] == tcpcheck.VerdictOurs
		}
		if all {
			return true, ""
		}
	}
	return false, code
}

// PlanFirewall is what enabling would keep open and close. It changes nothing.
func (f *Fleet) PlanFirewall(ctx context.Context, nodeID string, owned []FirewallException) (*FirewallPlan, error) {
	exceptions, err := firewallExceptions(owned)
	if err != nil {
		return nil, err
	}
	n, live, err := f.firewallNode(ctx, nodeID)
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
	plan := firewallPlanOf(r.Params)
	if plan.Refusal == "" {
		ts := f.sshTargets(ctx, n, plan.Ssh)
		plan.SshProbe = sshProbeText(ts)
		plan.SshReachable, _ = f.sshReachable(ctx, n, ts)
	}
	return plan, nil
}

// EnableFirewall closes incoming connections with UFW (step-up). rollbackS is 60-600, 0 = the node's default (180).
func (f *Fleet) EnableFirewall(ctx context.Context, nodeID string, owned []FirewallException, rollbackS uint32) (*FirewallPlan, *FirewallStatus, error) {
	exceptions, err := firewallExceptions(owned)
	if err != nil {
		return nil, nil, err
	}
	if rs := rollbackS; rs != 0 && (rs < 60 || rs > 600) {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, errors.New("rollback_s must be 60-600"))
	}
	if err := f.stepUp(ctx); err != nil {
		return nil, nil, err
	}
	n, live, err := f.firewallNode(ctx, nodeID)
	if err != nil {
		return nil, nil, err
	}
	m := &agentv1.ManageFirewall{Action: "enable", Exceptions: exceptions, RollbackS: rollbackS}
	if _, p := f.sshKeep(ctx, n); p != 0 {
		m.KeepTcp = []uint32{uint32(p)}
	}
	r, err := f.manageFirewall(ctx, n, live, m)
	if err != nil {
		return nil, nil, err
	}
	audit := map[string]string{"node_id": n.ID, "node": n.Name, "exceptions": strconv.Itoa(len(exceptions)),
		"rollback_s": strconv.Itoa(int(rollbackS)), "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)}
	f.audit(ctx, "node.firewall_enable", audit)
	if !r.Ok {
		return nil, nil, firewallFailure(r)
	}
	plan := firewallPlanOf(r.Params)
	status := firewallStatusOf(map[string]string{"managed": "1", "armed_until": r.Params["armed_until"]}, f.now())
	plan.SshProbe = sshProbeText(f.sshTargets(ctx, n, plan.Ssh))
	status.SshProbe = plan.SshProbe
	return plan, status, nil
}

// firewallStatus asks the node where an enable stands (a plan: it changes nothing).
func (f *Fleet) firewallStatus(ctx context.Context, n store.NodeRow, live store.NodeLiveRow) (*FirewallStatus, []uint32, error) {
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "plan"})
	if err != nil {
		return nil, nil, err
	}
	if !r.Ok && !strings.HasPrefix(r.Error, "refused: ") {
		return nil, nil, firewallFailure(r)
	}
	return firewallStatusOf(r.Params, f.now()), firewallPlanOf(r.Params).Ssh, nil
}

// CheckFirewall is where the node's firewall stands; with confirmIfReachable, while an enable waits, it checks SSH from outside
// and confirms when it answers.
func (f *Fleet) CheckFirewall(ctx context.Context, nodeID string, confirmIfReachable bool) (*FirewallStatus, error) {
	n, live, err := f.firewallNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	st, ssh, err := f.firewallStatus(ctx, n, live)
	if err != nil {
		return nil, err
	}
	// ROLLING_BACK too: the deadline is the node's clock, the panel's may run ahead; the node says whether it is too late
	waiting := st.State == FirewallStateWaiting || st.State == FirewallStateRollingBack
	if !confirmIfReachable || !waiting {
		return st, nil
	}
	ts := f.sshTargets(ctx, n, ssh)
	st.SshProbe = sshProbeText(ts)
	st.SshReachable, st.SshError = f.sshReachable(ctx, n, ts)
	if !st.SshReachable {
		return st, nil
	}
	// the confirm names the enable that was waiting when the check began: a newer one is not kept on this check's result
	next, err := f.confirmFirewall(ctx, n, live, "ssh_reached", st.ArmedUntil)
	if err != nil {
		return nil, err
	}
	next.SshProbe, next.SshReachable = st.SshProbe, true
	return next, nil
}

// confirmFirewall stops the rollback and returns the status after it: MANAGED, or ROLLED_BACK when it had already run.
func (f *Fleet) confirmFirewall(ctx context.Context, n store.NodeRow, live store.NodeLiveRow, by string, armedUntil int64) (*FirewallStatus, error) {
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "confirm", ArmedUntil: armedUntil})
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

// ConfirmFirewall is "I can reach SSH, keep it": it stops the rollback of the last enable. armedUntil names the enable the owner saw
// (0 = whichever waits); another one waiting now is FAILED_PRECONDITION "stale".
func (f *Fleet) ConfirmFirewall(ctx context.Context, nodeID string, armedUntil int64) (*FirewallStatus, error) {
	n, live, err := f.firewallNode(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return f.confirmFirewall(ctx, n, live, "owner", armedUntil)
}

// SetFirewallExceptions replaces the owner's exceptions of a managed firewall (step-up: removing one closes a port at once).
func (f *Fleet) SetFirewallExceptions(ctx context.Context, nodeID string, owned []FirewallException) error {
	exceptions, err := firewallExceptions(owned)
	if err != nil {
		return err
	}
	if err := f.stepUp(ctx); err != nil {
		return err
	}
	n, live, err := f.firewallNode(ctx, nodeID)
	if err != nil {
		return err
	}
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "exceptions", Exceptions: exceptions})
	if err != nil {
		return err
	}
	f.audit(ctx, "node.firewall_exceptions", map[string]string{"node_id": n.ID, "node": n.Name, "exceptions": strconv.Itoa(len(exceptions)), "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)})
	if !r.Ok {
		return firewallFailure(r)
	}
	return nil
}

// DisableFirewall stops managing the firewall (step-up): UFW gets back the policy and on/off it had before.
func (f *Fleet) DisableFirewall(ctx context.Context, nodeID string) error {
	if err := f.stepUp(ctx); err != nil {
		return err
	}
	n, live, err := f.firewallNode(ctx, nodeID)
	if err != nil {
		return err
	}
	r, err := f.manageFirewall(ctx, n, live, &agentv1.ManageFirewall{Action: "disable"})
	if err != nil {
		return err
	}
	f.audit(ctx, "node.firewall_disable", map[string]string{"node_id": n.ID, "node": n.Name, "ok": strconv.FormatBool(r.Ok), "error": clip(r.Error, 64)})
	if !r.Ok {
		return firewallFailure(r)
	}
	return nil
}
