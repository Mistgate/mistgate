package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/plugin"
)

// firewallHost is the fake host plus a FirewallManager that records what it was asked and answers what the test set.
type firewallHost struct {
	*fakeHost
	mu       sync.Mutex
	calls    []string
	req      hostctl.FirewallRequest
	plan     hostctl.FirewallPlan
	enable   error
	confirm  error
	disabled bool
	managed  bool // DisableFirewall finds a firewall that Mistgate manages (else not_managed)
	disableE error
	// disabledAtCleanup: DisableFirewall had already run when the host's Cleanup did
	disabledAtCleanup bool
	cleanups          int
}

func (f *firewallHost) note(call string, req hostctl.FirewallRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.req = append(f.calls, call), req
}

func (f *firewallHost) PlanFirewall(_ context.Context, req hostctl.FirewallRequest) (hostctl.FirewallPlan, error) {
	f.note("plan", req)
	return f.plan, nil
}

func (f *firewallHost) EnableFirewall(_ context.Context, req hostctl.FirewallRequest) (hostctl.FirewallPlan, error) {
	f.note("enable", req)
	return f.plan, f.enable
}

func (f *firewallHost) ConfirmFirewall(_ context.Context, _ int64) error {
	f.note("confirm", hostctl.FirewallRequest{})
	return f.confirm
}

func (f *firewallHost) SetFirewallExceptions(_ context.Context, e []hostctl.FirewallException) error {
	f.note("exceptions", hostctl.FirewallRequest{Exceptions: e})
	return nil
}

func (f *firewallHost) DisableFirewall(context.Context) error {
	f.note("disable", hostctl.FirewallRequest{})
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.managed {
		return hostctl.ErrFirewallNotManaged
	}
	f.disabled = true
	return f.disableE
}

func (f *firewallHost) Cleanup(ctx context.Context) error {
	f.mu.Lock()
	f.disabledAtCleanup, f.cleanups = f.disabled, f.cleanups+1
	f.mu.Unlock()
	return f.fakeHost.Cleanup(ctx)
}

func (f *firewallHost) SyncFirewallGuard(context.Context, bool) error { return nil }
func (f *firewallHost) FirewallState() hostctl.FirewallState          { return hostctl.FirewallState{} }

func askFirewall(h *harness, m *pb.ManageFirewall) *pb.CommandResult {
	h.t.Helper()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_ManageFirewall{ManageFirewall: m}})
	r := h.panel.nextCmd()
	if r.RequestId != m.RequestId {
		h.t.Fatalf("firewall answer to %q, asked %q", r.RequestId, m.RequestId)
	}
	return r
}

func TestManageFirewallPassesTheRequestOnAndMapsTheAnswers(t *testing.T) {
	fw := &firewallHost{}
	h := newHarness(t, harnessOpts{
		wrapHost: func(f *fakeHost) hostctl.Host { fw.fakeHost = f; return fw },
		cfg:      func(c *Config) { c.Certs = &markCerts{state: "serving"} },
	})
	if got := (<-h.panel.hellos).Capabilities; !contains(got, agentcap.Firewall) {
		t.Fatalf("capabilities = %v, want firewall/1", got)
	}
	h.waitConnected()

	fw.plan = hostctl.FirewallPlan{Policy: "allow", SSH: []uint16{22, 2222}, TCP: []string{"443"}, UDP: []string{"8443", "20000:30000"},
		Web80: true, Foreign: []string{"deny 25/tcp"}, ArmedUntil: 1700000180,
		Exceptions: []hostctl.FirewallException{{Protocol: "udp", From: 5000, To: 5010}}}
	r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_1", Action: "enable", RollbackS: 120, KeepTcp: []uint32{2222},
		Exceptions: []*pb.FirewallException{{Protocol: "udp", From: 5000, To: 5010}, {Protocol: "tcp", From: 8080, Note: "grafana"}}})
	want := map[string]string{"enabled": "0", "policy": "allow", "ssh": "22,2222", "tcp": "443", "udp": "8443,20000:30000",
		"web80": "1", "foreign": "deny 25/tcp", "armed_until": "1700000180", "exceptions_json": `[{"protocol":"udp","from":5000,"to":5010}]`}
	if !r.Ok {
		t.Fatalf("enable: %+v", r)
	}
	for k, v := range want {
		if r.Params[k] != v {
			t.Errorf("params[%s] = %q, want %q", k, r.Params[k], v)
		}
	}
	fw.mu.Lock()
	req := fw.req
	fw.mu.Unlock()
	if !req.Web80 || req.Rollback != 2*time.Minute || len(req.KeepTCP) != 1 || req.KeepTCP[0] != 2222 ||
		len(req.Exceptions) != 2 || req.Exceptions[1] != (hostctl.FirewallException{Protocol: "tcp", From: 8080, To: 8080, Note: "grafana"}) {
		t.Fatalf("host was asked %+v", req)
	}

	fw.plan = hostctl.FirewallPlan{Refusal: "managed", Managed: true, ArmedUntil: 1700000180}
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_s", Action: "plan"}); r.Error != "refused: managed" || r.Params["managed"] != "1" || r.Params["armed_until"] != "1700000180" {
		t.Fatalf("state of a waiting enable: %+v", r)
	}
	fw.plan = hostctl.FirewallPlan{RolledBack: 1700000190}
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_r", Action: "plan"}); r.Params["rolled_back"] != "1700000190" || r.Params["managed"] != "" {
		t.Fatalf("state after a rollback: %+v", r)
	}
	fw.plan, fw.enable = hostctl.FirewallPlan{Refusal: "firewalld"}, hostctl.ErrFirewallRefused
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_2", Action: "enable"}); r.Ok || r.Error != "refused: firewalld" || r.Params["refusal"] != "firewalld" {
		t.Fatalf("refused enable: %+v", r)
	}
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_3", Action: "plan"}); r.Ok || r.Error != "refused: firewalld" {
		t.Fatalf("refused plan: %+v", r)
	}
	fw.confirm = hostctl.ErrFirewallRolledBack
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_4", Action: "confirm"}); r.Error != "rolled_back" {
		t.Fatalf("confirm after the rollback: %+v", r)
	}
	if r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_5", Action: "disable"}); r.Error != "not_managed" {
		t.Fatalf("disable: %+v", r)
	}

	// a bad request never reaches the host
	fw.mu.Lock()
	n := len(fw.calls)
	fw.mu.Unlock()
	for _, m := range []*pb.ManageFirewall{
		{RequestId: "bad_1", Action: "enable", Exceptions: []*pb.FirewallException{{Protocol: "icmp", From: 1}}},
		{RequestId: "bad_2", Action: "enable", KeepTcp: []uint32{70000}},
		{RequestId: "bad_3", Action: "exceptions", Exceptions: []*pb.FirewallException{{Protocol: "tcp", From: 9000, To: 8000}}},
		{RequestId: "bad_4", Action: "reboot"},
	} {
		if r := askFirewall(h, m); r.Ok || r.Error != "bad_params" {
			t.Errorf("%s: %+v", m.RequestId, r)
		}
	}
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.calls) != n {
		t.Fatalf("bad requests reached the host: %v", fw.calls[n:])
	}
}

func retireWith(t *testing.T, fw *firewallHost) (*harness, *pb.CommandResult) {
	t.Helper()
	h := newHarness(t, harnessOpts{wrapHost: func(f *fakeHost) hostctl.Host { fw.fakeHost = f; return fw }})
	h.waitConnected()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_Retire{Retire: &pb.Retire{RequestId: "req_r"}}})
	r := h.panel.nextCmd()
	select {
	case <-h.done:
		h.cancel = nil
	case <-time.After(8 * time.Second):
		t.Fatal("Run did not return after Retire")
	}
	return h, r
}

func TestRetireGivesBackAFirewallMistgateManages(t *testing.T) {
	fw := &firewallHost{managed: true}
	_, r := retireWith(t, fw)
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if !r.Ok || !fw.disabled || !fw.disabledAtCleanup || fw.cleanups != 1 {
		t.Fatalf("retire result %+v: disabled=%v before the cleanup=%v cleanups=%d", r, fw.disabled, fw.disabledAtCleanup, fw.cleanups)
	}
}

func TestRetireLeavesAFirewallItDoesNotManageAlone(t *testing.T) {
	fw := &firewallHost{} // DisableFirewall answers ErrFirewallNotManaged
	_, r := retireWith(t, fw)
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if !r.Ok || fw.disabled || fw.cleanups != 1 || !slices.Contains(fw.calls, "disable") {
		t.Fatalf("retire result %+v: disabled=%v cleanups=%d calls=%v", r, fw.disabled, fw.cleanups, fw.calls)
	}
}

func TestRetireReportsAFirewallItCouldNotGiveBackAndStillCleansUp(t *testing.T) {
	fw := &firewallHost{managed: true, disableE: errors.New("ufw default allow incoming: exit status 1")}
	_, r := retireWith(t, fw)
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if r.Ok || !strings.Contains(r.Error, "firewall restore") || fw.cleanups != 1 {
		t.Fatalf("retire result %+v: cleanups=%d", r, fw.cleanups)
	}
}

func TestForwardedTrafficNamesWhatTheNodeForwards(t *testing.T) {
	awgIn := &inbound{spec: plugin.InboundSpec{ID: "awg1", Protocol: awg.Protocol, Enabled: true}}
	hyIn := &inbound{spec: plugin.InboundSpec{ID: "hy1", Protocol: "hysteria2", Enabled: true}}
	offAwg := &inbound{spec: plugin.InboundSpec{ID: "awg2", Protocol: awg.Protocol}}
	dnat := plugin.RelayForward{ID: "rly_1", Network: "tcp", Port: 8443}
	reverse := plugin.RelayForward{ID: "rly_2", Mode: "reverse", Network: "tcp", Port: 8444}
	warpOn := newFakeWarp(nil)
	warpOn.spec = &plugin.WarpSpec{}
	for _, c := range []struct {
		name string
		m    *model
		warp *fakeWarp
		want []string
	}{
		{"nothing forwarded", &model{inbounds: map[string]*inbound{"hy1": hyIn, "awg2": offAwg}, relays: []plugin.RelayForward{reverse}}, nil, nil},
		{"no model yet", nil, nil, nil},
		{"awg", &model{inbounds: map[string]*inbound{"hy1": hyIn, "awg1": awgIn}}, nil, []string{"awg"}},
		{"relay", &model{relays: []plugin.RelayForward{reverse, dnat}}, nil, []string{"relay"}},
		{"warp", &model{}, warpOn, []string{"warp"}},
		{"all", &model{inbounds: map[string]*inbound{"awg1": awgIn}, relays: []plugin.RelayForward{dnat}}, warpOn, []string{"awg", "relay", "warp"}},
	} {
		a := &Agent{model: c.m}
		if c.warp != nil {
			a.cfg.Warp = c.warp
		}
		if got := a.forwardedTraffic(); !slices.Equal(got, c.want) {
			t.Errorf("%s: forwardedTraffic = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestManageFirewallTellsTheHostWhatTheNodeForwards(t *testing.T) {
	fw := &firewallHost{}
	h := newHarness(t, harnessOpts{wrapHost: func(f *fakeHost) hostctl.Host { fw.fakeHost = f; return fw }})
	h.waitConnected()
	fw.plan = hostctl.FirewallPlan{Forward: []string{"awg", "relay"}}
	r := askFirewall(h, &pb.ManageFirewall{RequestId: "fw_f", Action: "plan"})
	if r.Params["forward"] != "awg,relay" {
		t.Fatalf("params %v", r.Params)
	}
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if len(fw.req.Forward) != 0 { // this node has no AWG, relay or WARP: the host is told nothing is forwarded
		t.Fatalf("host was asked %+v", fw.req)
	}
}
