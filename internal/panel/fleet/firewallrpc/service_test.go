package firewallrpc

import (
	"testing"

	firewallv1 "github.com/mistgate/mistgate/gen/mistgate/firewall/v1"
	"github.com/mistgate/mistgate/internal/panel/fleet"
)

// fleet.FirewallState carries the numbers of the proto enum, so that statusOut converts it with a cast.
func TestStateNumbersAreTheProtoEnum(t *testing.T) {
	for state, want := range map[fleet.FirewallState]firewallv1.FirewallState{
		fleet.FirewallStateOff:         firewallv1.FirewallState_FIREWALL_STATE_OFF,
		fleet.FirewallStateWaiting:     firewallv1.FirewallState_FIREWALL_STATE_WAITING,
		fleet.FirewallStateRollingBack: firewallv1.FirewallState_FIREWALL_STATE_ROLLING_BACK,
		fleet.FirewallStateManaged:     firewallv1.FirewallState_FIREWALL_STATE_MANAGED,
		fleet.FirewallStateRolledBack:  firewallv1.FirewallState_FIREWALL_STATE_ROLLED_BACK,
	} {
		if got := firewallv1.FirewallState(state); got != want {
			t.Errorf("%d is %v, want %v", state, got, want)
		}
	}
}

func TestMessagesCarryEveryField(t *testing.T) {
	ex := []*firewallv1.FirewallException{{Protocol: "udp", From: 1000, To: 2000, Note: "game"}}
	in := exceptionsIn(ex)
	if len(in) != 1 || in[0] != (fleet.FirewallException{Protocol: "udp", From: 1000, To: 2000, Note: "game"}) {
		t.Fatalf("exceptions in: %+v", in)
	}
	plan := planOut(&fleet.FirewallPlan{Refusal: "managed", UfwEnabled: true, Policy: "deny", Ssh: []uint32{22, 2222}, Tcp: []string{"443"}, Udp: []string{"8443"},
		Web80: true, Foreign: []string{"deny 8443/udp"}, Conflicts: []string{"deny 8443/udp"}, Forward: []string{"awg", "relay"}, Exceptions: in, SshProbe: "203.0.113.10:22,2222", SshReachable: true})
	if plan.Refusal != "managed" || !plan.UfwEnabled || plan.Policy != "deny" || len(plan.Ssh) != 2 || plan.Tcp[0] != "443" || plan.Udp[0] != "8443" || !plan.Web80 ||
		plan.Foreign[0] != "deny 8443/udp" || plan.Conflicts[0] != "deny 8443/udp" || len(plan.Forward) != 2 || plan.Forward[1] != "relay" || plan.Exceptions[0].Note != "game" || plan.SshProbe != "203.0.113.10:22,2222" || !plan.SshReachable {
		t.Errorf("plan out: %+v", plan)
	}
	st := statusOut(&fleet.FirewallStatus{State: fleet.FirewallStateWaiting, ArmedUntil: 11, RolledBack: 12, SshProbe: "p", SshReachable: true, Confirmed: true, SshError: "no_checker", Exceptions: in})
	if st.State != firewallv1.FirewallState_FIREWALL_STATE_WAITING || st.ArmedUntilUnix != 11 || st.RolledBackUnix != 12 || st.SshProbe != "p" || !st.SshReachable ||
		!st.Confirmed || st.SshError != "no_checker" || st.Exceptions[0].To != 2000 {
		t.Errorf("status out: %+v", st)
	}
}

func TestHandlerIsMountedUnderTheServicePath(t *testing.T) {
	if path, h := Handler(nil); path != "/mistgate.firewall.v1.FirewallService/" || h == nil {
		t.Fatalf("mounted at %q", path)
	}
}
