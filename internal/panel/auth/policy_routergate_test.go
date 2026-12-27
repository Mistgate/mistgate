package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/routergate/v1/routergatev1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The literals of policy_routergate.go are the generated names; every procedure, reading too, is the owner's and closed to tokens
// (and so to the MCP), and Set, Remove and Open need a step-up.
func TestRouterGateServicePolicy(t *testing.T) {
	for _, tc := range []struct {
		path, generated string
		stepUp          bool
	}{
		{RouterGateGetProcedure, routergatev1connect.RouterGateServiceGetRouterGateProcedure, false},
		{RouterGateCheckProcedure, routergatev1connect.RouterGateServiceCheckRouterGateProcedure, false},
		{RouterGateSetProcedure, routergatev1connect.RouterGateServiceSetRouterGateProcedure, true},
		{RouterGateRemoveProcedure, routergatev1connect.RouterGateServiceRemoveRouterGateProcedure, true},
		{RouterLoginGetProcedure, routergatev1connect.RouterGateServiceGetRouterLoginProcedure, false},
		{RouterLoginOpenProcedure, routergatev1connect.RouterGateServiceOpenRouterLoginProcedure, true},
		{RouterLoginCloseProcedure, routergatev1connect.RouterGateServiceCloseRouterLoginProcedure, false},
	} {
		if tc.path != tc.generated {
			t.Errorf("policy names %q, the generated procedure is %q", tc.path, tc.generated)
		}
		if _, listed := procedureLevels[tc.path]; !listed {
			t.Errorf("%s has no explicit level", tc.path)
		}
		for role, want := range map[string]bool{store.RoleOwner: true, store.RoleHelper: false, store.RoleReadonly: false} {
			if got := roleAllows(role, levelOf(tc.path)); got != want {
				t.Errorf("%s as %s: allowed = %v, want %v", tc.path, role, got, want)
			}
		}
		if got := NeedsStepUp(tc.path); got != tc.stepUp {
			t.Errorf("%s needs step-up = %v, want %v", tc.path, got, tc.stepUp)
		}
		if got, ok := TokenAccess(tc.path); ok {
			t.Errorf("%s is open to tokens: %v", tc.path, got)
		}
	}
}
