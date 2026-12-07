package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/firewall/v1/firewallv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// policy_firewall.go names the procedures by literal paths so that auth does not import the generated package; the literals must
// be the generated names.
func TestFirewallPolicyLiteralsAreTheGeneratedNames(t *testing.T) {
	for literal, generated := range map[string]string{
		FirewallPlanProcedure:          firewallv1connect.FirewallServicePlanFirewallProcedure,
		FirewallEnableProcedure:        firewallv1connect.FirewallServiceEnableFirewallProcedure,
		FirewallConfirmProcedure:       firewallv1connect.FirewallServiceConfirmFirewallProcedure,
		FirewallSetExceptionsProcedure: firewallv1connect.FirewallServiceSetFirewallExceptionsProcedure,
		FirewallDisableProcedure:       firewallv1connect.FirewallServiceDisableFirewallProcedure,
		FirewallCheckProcedure:         firewallv1connect.FirewallServiceCheckFirewallProcedure,
	} {
		if literal != generated {
			t.Errorf("policy names %q, the generated procedure is %q", literal, generated)
		}
	}
}

// The firewall changes who reaches the server: owner only, closed to API tokens and MCP; closing or opening a port needs a step-up.
func TestFirewallServicePolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		stepUp bool
	}{
		{"PlanFirewall", FirewallPlanProcedure, false},
		{"EnableFirewall", FirewallEnableProcedure, true},
		{"ConfirmFirewall", FirewallConfirmProcedure, false},
		{"SetFirewallExceptions", FirewallSetExceptionsProcedure, true},
		{"DisableFirewall", FirewallDisableProcedure, true},
		{"CheckFirewall", FirewallCheckProcedure, false},
	} {
		if _, listed := procedureLevels[tc.path]; !listed {
			t.Errorf("%s has no explicit level", tc.name)
		}
		for role, want := range map[string]bool{store.RoleOwner: true, store.RoleHelper: false, store.RoleReadonly: false} {
			if got := roleAllows(role, levelOf(tc.path)); got != want {
				t.Errorf("%s as %s: allowed = %v, want %v", tc.name, role, got, want)
			}
		}
		if got := NeedsStepUp(tc.path); got != tc.stepUp {
			t.Errorf("%s needs step-up = %v, want %v", tc.name, got, tc.stepUp)
		}
		if _, allowed := TokenAccess(tc.path); allowed {
			t.Errorf("%s must stay closed to API tokens and MCP", tc.name)
		}
	}
}
