package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/plugin"
)

// firewallTimeout bounds one ManageFirewall action. It runs detached from the session: an enable cut in half by a lost
// link would leave the undo without a context, and the rollback timer is the safety net for everything after it.
const firewallTimeout = 2 * time.Minute

// firewallManager is the host's UFW management, when this host has it (Linux).
func (a *Agent) firewallManager() (hostctl.FirewallManager, bool) {
	fm, ok := a.host.(hostctl.FirewallManager)
	return fm, ok
}

// web80 says ACME answers HTTP-01 on this node, so a managed UFW keeps 80/tcp open.
func (a *Agent) web80() bool {
	m, ok := a.cfg.Certs.(httpMarker)
	return ok && m.HTTP01State() == "serving"
}

// forwardedTraffic names what this node forwards for others: AmneziaWG client traffic (L3), kernel relay forwards (DNAT) and
// WARP. A closed UFW drops all of it by default, so the host adds narrow FORWARD exceptions when the list is not empty.
func (a *Agent) forwardedTraffic() []string {
	var kinds []string
	if m := a.snapshotModel(); m != nil {
		for _, id := range m.ids() {
			if s := m.inbounds[id].spec; s.Enabled && s.Protocol == awg.Protocol {
				kinds = append(kinds, "awg")
				break
			}
		}
		if slices.ContainsFunc(m.relays, func(r plugin.RelayForward) bool { return r.Mode != "reverse" && !r.Userspace() }) {
			kinds = append(kinds, "relay")
		}
	}
	if a.warpConfigured() {
		kinds = append(kinds, "warp")
	}
	return kinds
}

// manageFirewall answers one ManageFirewall with one CommandResult (agent.proto "FIREWALL MANAGEMENT").
func (a *Agent) manageFirewall(s *session, r *pb.ManageFirewall) {
	res := a.firewallAction(r)
	res.RequestId = r.RequestId
	a.log.Info("firewall", "action", r.Action, "ok", res.Ok, "error", res.Error)
	s.send(cmdResult(res))
}

func (a *Agent) firewallAction(r *pb.ManageFirewall) *pb.CommandResult {
	fm, ok := a.firewallManager()
	if !ok {
		return &pb.CommandResult{Error: "unsupported"}
	}
	req, err := firewallRequest(r)
	if err != nil {
		return &pb.CommandResult{Error: "bad_params", Detail: err.Error()}
	}
	req.Web80 = a.web80()
	req.Forward = a.forwardedTraffic()
	ctx, cancel := context.WithTimeout(context.Background(), firewallTimeout)
	defer cancel()
	switch r.Action {
	case "plan":
		plan, err := fm.PlanFirewall(ctx, req)
		if err != nil {
			return firewallError(err)
		}
		res := &pb.CommandResult{Ok: plan.Refusal == "", Params: firewallPlanParams(plan)}
		if plan.Refusal != "" {
			res.Error = "refused: " + plan.Refusal
		}
		return res
	case "enable":
		plan, err := fm.EnableFirewall(ctx, req)
		if errors.Is(err, hostctl.ErrFirewallRefused) {
			return &pb.CommandResult{Error: "refused: " + plan.Refusal, Params: firewallPlanParams(plan)}
		}
		if err != nil {
			return firewallError(err)
		}
		return &pb.CommandResult{Ok: true, Affected: 1, Params: firewallPlanParams(plan)}
	case "confirm":
		err = fm.ConfirmFirewall(ctx, r.ArmedUntil)
	case "exceptions":
		err = fm.SetFirewallExceptions(ctx, req.Exceptions)
	case "disable":
		err = fm.DisableFirewall(ctx)
	default:
		return &pb.CommandResult{Error: "bad_params", Detail: "action " + strconv.Quote(r.Action)}
	}
	if err != nil {
		return firewallError(err)
	}
	return &pb.CommandResult{Ok: true, Affected: 1}
}

// firewallRequest checks the panel's request before anything runs on the host.
func firewallRequest(r *pb.ManageFirewall) (hostctl.FirewallRequest, error) {
	var req hostctl.FirewallRequest
	if r.RollbackS > 0 {
		req.Rollback = hostctl.FirewallRollbackOf(time.Duration(r.RollbackS) * time.Second)
	}
	for _, p := range r.KeepTcp {
		if p == 0 || p > 65535 {
			return req, errors.New("keep_tcp port " + strconv.FormatUint(uint64(p), 10))
		}
		req.KeepTCP = append(req.KeepTCP, uint16(p))
	}
	if len(r.Exceptions) > hostctl.MaxFirewallExceptions {
		return req, errors.New("too many exceptions")
	}
	for _, e := range r.Exceptions {
		to := e.To
		if to == 0 {
			to = e.From
		}
		if e.From == 0 || e.From > 65535 || to > 65535 {
			return req, errors.New("exception ports " + strconv.FormatUint(uint64(e.From), 10) + "-" + strconv.FormatUint(uint64(to), 10))
		}
		req.Exceptions = append(req.Exceptions, hostctl.FirewallException{Protocol: e.Protocol, From: uint16(e.From), To: uint16(to), Note: e.Note})
	}
	return req, hostctl.ValidateFirewallExceptions(req.Exceptions)
}

func firewallError(err error) *pb.CommandResult {
	switch {
	case errors.Is(err, hostctl.ErrFirewallNotManaged):
		return &pb.CommandResult{Error: "not_managed"}
	case errors.Is(err, hostctl.ErrFirewallRolledBack):
		return &pb.CommandResult{Error: "rolled_back"}
	case errors.Is(err, hostctl.ErrFirewallStale):
		return &pb.CommandResult{Error: "stale"}
	}
	return &pb.CommandResult{Error: "failed", Detail: clipDetail(err.Error())}
}

func clipDetail(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

func firewallPlanParams(p hostctl.FirewallPlan) map[string]string {
	ssh := make([]string, len(p.SSH))
	for i, n := range p.SSH {
		ssh[i] = strconv.Itoa(int(n))
	}
	m := map[string]string{
		"enabled":   boolParam(p.UFWEnabled),
		"policy":    p.Policy,
		"ssh":       strings.Join(ssh, ","),
		"tcp":       strings.Join(p.TCP, ","),
		"udp":       strings.Join(p.UDP, ","),
		"web80":     boolParam(p.Web80),
		"forward":   strings.Join(p.Forward, ","),
		"foreign":   strings.Join(p.Foreign, ","),
		"conflicts": strings.Join(p.Conflicts, ","),
	}
	if p.Refusal != "" {
		m["refusal"] = p.Refusal
	}
	if len(p.Exceptions) > 0 {
		if b, err := json.Marshal(p.Exceptions); err == nil {
			m["exceptions_json"] = string(b)
		}
	}
	if p.ArmedUntil > 0 {
		m["armed_until"] = strconv.FormatInt(p.ArmedUntil, 10)
	}
	if p.Managed {
		m["managed"] = "1"
	}
	if p.RolledBack > 0 && !p.Managed {
		m["rolled_back"] = strconv.FormatInt(p.RolledBack, 10)
	}
	return m
}

func boolParam(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
