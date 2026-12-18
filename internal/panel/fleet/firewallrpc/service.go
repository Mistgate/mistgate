// Package firewallrpc is the FirewallService (proto/mistgate/firewall/v1): the server firewall of a node, for the owner. It only maps
// the messages to the proto-free calls of fleet.Fleet (firewall.go), which does the work, asks for the step-up and keeps the
// error codes. The roles that serve the admin API plug the handler in with app.Config.FirewallAPI; the Workers that do not (link,
// public, jobs, provision) never link it with its generated code and descriptors (scripts/check-edge-sizes.sh).
//
// Who may call what is the table of internal/panel/auth (policy_firewall.go): the owner only, closed to API tokens and MCP.
package firewallrpc

import (
	"context"
	"net/http"

	"connectrpc.com/connect"

	firewallv1 "github.com/mistgate/mistgate/gen/mistgate/firewall/v1"
	"github.com/mistgate/mistgate/gen/mistgate/firewall/v1/firewallv1connect"
	"github.com/mistgate/mistgate/internal/panel/fleet"
)

// Handler is app.Config.FirewallAPI: the FirewallService over f.
func Handler(f *fleet.Fleet) (string, http.Handler) {
	return firewallv1connect.NewFirewallServiceHandler(rpc{f}, connect.WithReadMaxBytes(64<<10))
}

type rpc struct{ f *fleet.Fleet }

func exceptionsIn(in []*firewallv1.FirewallException) []fleet.FirewallException {
	out := make([]fleet.FirewallException, len(in))
	for i, e := range in {
		out[i] = fleet.FirewallException{Protocol: e.Protocol, From: e.From, To: e.To, Note: e.Note}
	}
	return out
}

func exceptionsOut(in []fleet.FirewallException) []*firewallv1.FirewallException {
	if in == nil {
		return nil
	}
	out := make([]*firewallv1.FirewallException, len(in))
	for i, e := range in {
		out[i] = &firewallv1.FirewallException{Protocol: e.Protocol, From: e.From, To: e.To, Note: e.Note}
	}
	return out
}

func planOut(p *fleet.FirewallPlan) *firewallv1.FirewallPlan {
	return &firewallv1.FirewallPlan{
		Refusal: p.Refusal, UfwEnabled: p.UfwEnabled, Policy: p.Policy, Ssh: p.Ssh, Tcp: p.Tcp, Udp: p.Udp, Web80: p.Web80,
		Foreign: p.Foreign, Conflicts: p.Conflicts, Forward: p.Forward, Exceptions: exceptionsOut(p.Exceptions), SshProbe: p.SshProbe, SshReachable: p.SshReachable,
	}
}

func statusOut(s *fleet.FirewallStatus) *firewallv1.FirewallStatus {
	return &firewallv1.FirewallStatus{
		State: firewallv1.FirewallState(s.State), ArmedUntilUnix: s.ArmedUntil, RolledBackUnix: s.RolledBack, SshProbe: s.SshProbe,
		SshReachable: s.SshReachable, Confirmed: s.Confirmed, SshError: s.SshError, Exceptions: exceptionsOut(s.Exceptions),
	}
}

func (r rpc) PlanFirewall(ctx context.Context, req *connect.Request[firewallv1.PlanFirewallRequest]) (*connect.Response[firewallv1.PlanFirewallResponse], error) {
	plan, err := r.f.PlanFirewall(ctx, req.Msg.NodeId, exceptionsIn(req.Msg.Exceptions))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.PlanFirewallResponse{Plan: planOut(plan)}), nil
}

func (r rpc) EnableFirewall(ctx context.Context, req *connect.Request[firewallv1.EnableFirewallRequest]) (*connect.Response[firewallv1.EnableFirewallResponse], error) {
	plan, status, err := r.f.EnableFirewall(ctx, req.Msg.NodeId, exceptionsIn(req.Msg.Exceptions), req.Msg.RollbackS)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.EnableFirewallResponse{Plan: planOut(plan), Status: statusOut(status)}), nil
}

func (r rpc) ConfirmFirewall(ctx context.Context, req *connect.Request[firewallv1.ConfirmFirewallRequest]) (*connect.Response[firewallv1.ConfirmFirewallResponse], error) {
	status, err := r.f.ConfirmFirewall(ctx, req.Msg.NodeId, req.Msg.ArmedUntilUnix)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.ConfirmFirewallResponse{Status: statusOut(status)}), nil
}

func (r rpc) SetFirewallExceptions(ctx context.Context, req *connect.Request[firewallv1.SetFirewallExceptionsRequest]) (*connect.Response[firewallv1.SetFirewallExceptionsResponse], error) {
	if err := r.f.SetFirewallExceptions(ctx, req.Msg.NodeId, exceptionsIn(req.Msg.Exceptions)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.SetFirewallExceptionsResponse{}), nil
}

func (r rpc) DisableFirewall(ctx context.Context, req *connect.Request[firewallv1.DisableFirewallRequest]) (*connect.Response[firewallv1.DisableFirewallResponse], error) {
	if err := r.f.DisableFirewall(ctx, req.Msg.NodeId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.DisableFirewallResponse{}), nil
}

func (r rpc) CheckFirewall(ctx context.Context, req *connect.Request[firewallv1.CheckFirewallRequest]) (*connect.Response[firewallv1.CheckFirewallResponse], error) {
	status, err := r.f.CheckFirewall(ctx, req.Msg.NodeId, req.Msg.ConfirmIfReachable)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&firewallv1.CheckFirewallResponse{Status: statusOut(status)}), nil
}
