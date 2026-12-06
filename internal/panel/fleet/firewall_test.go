package fleet

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/tcpcheck"
)

// The panel side of firewall management: the gate, the plan and status read from the node, and the confirm that only
// happens when the node's SSH answers from outside.

var fwCaps = []string{"doctor/1", "tcpcheck/1", "firewall/1"}

// fwAgent plays the agent: every ManageFirewall is recorded and answered by reply(action).
type fwAgent struct {
	mu      sync.Mutex
	actions []*agentv1.ManageFirewall
	reply   func(m *agentv1.ManageFirewall) *agentv1.CommandResult
}

// serve answers the next n ManageFirewall commands (a stream that outlives the test fails the wait).
func (g *fwAgent) serve(c *conn, n int) {
	go func() {
		for range n {
			m := c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetManageFirewall() != nil }).GetManageFirewall()
			if m == nil {
				return
			}
			g.mu.Lock()
			g.actions = append(g.actions, m)
			r := g.reply(m)
			g.mu.Unlock()
			r.RequestId = m.RequestId
			c.send(0, &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_CommandResult{CommandResult: r}})
		}
	}()
}

func (g *fwAgent) did() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, len(g.actions))
	for i, m := range g.actions {
		out[i] = m.Action
	}
	return out
}

func newFirewallEnv(t *testing.T, n int, reply func(*agentv1.ManageFirewall) *agentv1.CommandResult) (*l3Env, *agent, *fwAgent, *bool) {
	t.Helper()
	x, a := newL3Env(t)
	x.exec(`UPDATE node SET address = '203.0.113.10' WHERE id = ?`, a.nodeID)
	x.f.cfg.StepUp = func(context.Context) error { return nil }
	sshUp := new(bool)
	var mu sync.Mutex
	x.f.probeTCP = func(_ context.Context, host string, ts []tcpcheck.Target) (string, map[uint16]string, error) {
		mu.Lock()
		defer mu.Unlock()
		v := map[uint16]string{}
		for _, tg := range ts {
			if host != "203.0.113.10" || tg.Kind != tcpcheck.KindConnect {
				t.Errorf("probe %s %+v", host, tg)
			}
			v[tg.Port] = tcpcheck.VerdictTimeout
			if *sshUp && tg.Port == 2222 { // 22 never answers: it is not enough that one SSH port does
				v[tg.Port] = tcpcheck.VerdictOurs
			}
		}
		return "4", v, nil
	}
	g := &fwAgent{reply: reply}
	c, _, _ := connectCaps(a, "new", fwCaps...)
	g.serve(c, n)
	return x, a, g, sshUp
}

func TestFirewallNeedsAConnectedAgentThatListsTheCapability(t *testing.T) {
	x, a := newL3Env(t)
	ns := nodeService{x.f}
	if _, err := ns.PlanFirewall(x.ctx, connect.NewRequest(&adminv1.PlanFirewallRequest{NodeId: a.nodeID})); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: node_offline" {
		t.Errorf("offline: %v", err)
	}
	if _, err := ns.DisableFirewall(x.ctx, connect.NewRequest(&adminv1.DisableFirewallRequest{NodeId: a.nodeID})); code(err) != connect.CodePermissionDenied {
		t.Errorf("no step-up: %v", err)
	}
	x.f.cfg.StepUp = func(context.Context) error { return nil }
	connectCaps(a, "old", "doctor/1")
	if _, err := ns.EnableFirewall(x.ctx, connect.NewRequest(&adminv1.EnableFirewallRequest{NodeId: a.nodeID})); err == nil || err.Error() != "failed_precondition: agent too old" {
		t.Errorf("old agent: %v", err)
	}
	bad := []*adminv1.FirewallException{{Protocol: "icmp", From: 1}}
	if _, err := ns.EnableFirewall(x.ctx, connect.NewRequest(&adminv1.EnableFirewallRequest{NodeId: a.nodeID, Exceptions: bad})); code(err) != connect.CodeInvalidArgument {
		t.Errorf("bad exception: %v", err)
	}
}

func TestFirewallConfirmsOnlyWhenSSHAnswersFromOutside(t *testing.T) {
	var armed int64
	managed, confirmed := false, false
	x, a, g, sshUp := newFirewallEnv(t, 6, func(m *agentv1.ManageFirewall) *agentv1.CommandResult {
		p := map[string]string{"ssh": "2222", "policy": "allow", "enabled": "0", "tcp": "443", "udp": "8443"}
		switch m.Action {
		case "enable":
			managed, armed = true, time.Now().Add(3*time.Minute).Unix()
		case "confirm":
			confirmed = true
			return &agentv1.CommandResult{Ok: true, Affected: 1}
		}
		if managed {
			p["managed"] = "1"
			if !confirmed {
				p["armed_until"] = strconv.FormatInt(armed, 10)
			}
			if m.Action == "plan" {
				p["refusal"] = "managed"
				return &agentv1.CommandResult{Error: "refused: managed", Params: p}
			}
		}
		return &agentv1.CommandResult{Ok: true, Params: p}
	})
	ns := nodeService{x.f}
	plan, err := ns.PlanFirewall(x.ctx, connect.NewRequest(&adminv1.PlanFirewallRequest{NodeId: a.nodeID}))
	if err != nil || plan.Msg.Plan.Refusal != "" || plan.Msg.Plan.SshProbe != "203.0.113.10:2222" || plan.Msg.Plan.SshReachable {
		t.Fatalf("plan %+v %v", plan, err)
	}
	en, err := ns.EnableFirewall(x.ctx, connect.NewRequest(&adminv1.EnableFirewallRequest{NodeId: a.nodeID, RollbackS: 180,
		Exceptions: []*adminv1.FirewallException{{Protocol: "tcp", From: 8080, Note: "grafana"}}}))
	if err != nil || en.Msg.Status.State != adminv1.FirewallState_FIREWALL_STATE_WAITING || en.Msg.Status.ArmedUntilUnix != armed {
		t.Fatalf("enable %+v %v", en, err)
	}

	check := func() *adminv1.FirewallStatus {
		t.Helper()
		r, err := ns.CheckFirewall(x.ctx, connect.NewRequest(&adminv1.CheckFirewallRequest{NodeId: a.nodeID, ConfirmIfReachable: true}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.Status
	}
	if st := check(); st.State != adminv1.FirewallState_FIREWALL_STATE_WAITING || st.SshReachable || st.Confirmed || confirmed {
		t.Fatalf("SSH silent, yet: %+v (confirmed=%v)", st, confirmed)
	}
	*sshUp = true
	if st := check(); st.State != adminv1.FirewallState_FIREWALL_STATE_MANAGED || !st.Confirmed || !st.SshReachable {
		t.Fatalf("SSH answers: %+v", st)
	}
	want := []string{"plan", "enable", "plan", "plan", "confirm", "plan"}
	if got := g.did(); len(got) != len(want) {
		t.Fatalf("actions %v, want %v", got, want)
	}
	g.mu.Lock()
	enable := g.actions[1]
	g.mu.Unlock()
	if enable.RollbackS != 180 || len(enable.Exceptions) != 1 || enable.Exceptions[0].To != 8080 {
		t.Errorf("enable sent %+v", enable)
	}
}

func TestFirewallWaitsForEverySSHPortAndNamesTheEnable(t *testing.T) {
	const armed = int64(4_000_000_000)
	var confirms []int64
	x, a, _, sshUp := newFirewallEnv(t, 2, func(m *agentv1.ManageFirewall) *agentv1.CommandResult {
		if m.Action == "confirm" {
			confirms = append(confirms, m.ArmedUntil)
			return &agentv1.CommandResult{Error: "stale"}
		}
		return &agentv1.CommandResult{Error: "refused: managed", Params: map[string]string{"ssh": "22,2222", "managed": "1", "armed_until": strconv.FormatInt(armed, 10)}}
	})
	*sshUp = true // 2222 answers, 22 does not
	ns := nodeService{x.f}
	r, err := ns.CheckFirewall(x.ctx, connect.NewRequest(&adminv1.CheckFirewallRequest{NodeId: a.nodeID, ConfirmIfReachable: true}))
	if err != nil || r.Msg.Status.SshReachable || r.Msg.Status.SshProbe != "203.0.113.10:22,2222" || len(confirms) != 0 {
		t.Fatalf("one of two SSH ports answered: %+v %v confirms=%v", r, err, confirms)
	}
	// the owner's confirm names the enable it saw; the node says another one waits
	_, err = ns.ConfirmFirewall(x.ctx, connect.NewRequest(&adminv1.ConfirmFirewallRequest{NodeId: a.nodeID, ArmedUntilUnix: armed - 60}))
	if err == nil || err.Error() != "failed_precondition: stale" || len(confirms) != 1 || confirms[0] != armed-60 {
		t.Fatalf("stale confirm: %v %v", err, confirms)
	}
}

func TestFirewallStatusFollowsTheNode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, c := range map[string]struct {
		p    map[string]string
		want adminv1.FirewallState
	}{
		"off":          {map[string]string{}, adminv1.FirewallState_FIREWALL_STATE_OFF},
		"waiting":      {map[string]string{"managed": "1", "armed_until": "1800000100"}, adminv1.FirewallState_FIREWALL_STATE_WAITING},
		"past the end": {map[string]string{"managed": "1", "armed_until": "1799999990"}, adminv1.FirewallState_FIREWALL_STATE_ROLLING_BACK},
		"managed":      {map[string]string{"managed": "1"}, adminv1.FirewallState_FIREWALL_STATE_MANAGED},
		"rolled back":  {map[string]string{"rolled_back": "1799999995"}, adminv1.FirewallState_FIREWALL_STATE_ROLLED_BACK},
	} {
		if got := firewallStatusOf(c.p, now).State; got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
