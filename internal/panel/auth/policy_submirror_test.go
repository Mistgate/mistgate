package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/submirror/v1/submirrorv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The literals of policy_submirror.go are the generated names; every procedure is the owner's and closed to API tokens and MCP,
// and a change needs a step-up.
func TestSubMirrorServicePolicy(t *testing.T) {
	for _, tc := range []struct {
		path, generated string
		stepUp          bool
	}{
		{SubMirrorListProcedure, submirrorv1connect.SubscriptionMirrorServiceListSubscriptionMirrorsProcedure, false},
		{SubMirrorCheckProcedure, submirrorv1connect.SubscriptionMirrorServiceCheckSubscriptionMirrorProcedure, false},
		{SubMirrorSetProcedure, submirrorv1connect.SubscriptionMirrorServiceSetSubscriptionMirrorProcedure, true},
		{SubMirrorRemoveProcedure, submirrorv1connect.SubscriptionMirrorServiceRemoveSubscriptionMirrorProcedure, true},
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
		if _, allowed := TokenAccess(tc.path); allowed {
			t.Errorf("%s must stay closed to API tokens and MCP", tc.path)
		}
	}
}
