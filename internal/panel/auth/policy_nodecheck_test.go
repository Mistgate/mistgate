//go:build !js

package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The strings of policy_nodecheck.go are the generated names; the six reads are open to a read-only role and to a token directly,
// and starting a check is the owner's: no helper, no read-only admin and no token profile reaches it.
func TestNodeCheckProcedurePolicy(t *testing.T) {
	for got, want := range map[string]string{
		NodeCheckGetIPRegionProcedure:    nodecheckv1connect.NodeCheckServiceGetIpRegionProcedure,
		NodeCheckGetSiteAccessProcedure:  nodecheckv1connect.NodeCheckServiceGetSiteAccessProcedure,
		NodeCheckGetTSPUMatrixProcedure:  nodecheckv1connect.NodeCheckServiceGetTspuMatrixProcedure,
		NodeCheckGetLatencyMapProcedure:  nodecheckv1connect.NodeCheckServiceGetLatencyMapProcedure,
		NodeCheckGetFleetChecksProcedure: nodecheckv1connect.NodeCheckServiceGetFleetChecksProcedure,
		NodeCheckGetNodeSpeedProcedure:   nodecheckv1connect.NodeCheckServiceGetNodeSpeedProcedure,
		NodeCheckRunProcedure:            nodecheckv1connect.NodeCheckServiceRunNodeCheckProcedure,
	} {
		if got != want {
			t.Errorf("policy constant %q differs from the generated procedure %q", got, want)
		}
	}
	for _, path := range []string{
		nodecheckv1connect.NodeCheckServiceGetIpRegionProcedure,
		nodecheckv1connect.NodeCheckServiceGetSiteAccessProcedure,
		nodecheckv1connect.NodeCheckServiceGetTspuMatrixProcedure,
		nodecheckv1connect.NodeCheckServiceGetLatencyMapProcedure,
		nodecheckv1connect.NodeCheckServiceGetFleetChecksProcedure,
		nodecheckv1connect.NodeCheckServiceGetNodeSpeedProcedure,
	} {
		if got := ProcedureRole(path); got != store.RoleReadonly {
			t.Errorf("%s: ProcedureRole = %q, want readonly", path, got)
		}
		if got, ok := TokenAccess(path); !ok || got != TokenAccessDirect {
			t.Errorf("%s: TokenAccess = %v, %v; want direct", path, got, ok)
		}
		if NeedsStepUp(path) {
			t.Errorf("%s needs a step-up", path)
		}
	}
	run := nodecheckv1connect.NodeCheckServiceRunNodeCheckProcedure
	if got := ProcedureRole(run); got != store.RoleOwner {
		t.Errorf("RunNodeCheck: ProcedureRole = %q, want owner", got)
	}
	for _, role := range []string{store.RoleHelper, store.RoleReadonly} {
		if roleAllows(role, levelOf(run)) {
			t.Errorf("%s may start a node check", role)
		}
	}
	if _, ok := TokenAccess(run); ok {
		t.Error("RunNodeCheck is open to tokens")
	}
}

// Over the wire: no token profile starts a check.
func TestRunNodeCheckIsClosedToEveryToken(t *testing.T) {
	e := newTokenEnv(t)
	_, ro := e.mkToken("ro", store.ProfileReadonly, 600)
	_, op := e.mkToken("op", store.ProfileOperator, 600)
	_, ad := e.mkToken("ad", store.ProfileAdmin, 600)
	for _, secret := range []string{ro, op, ad} {
		if got := e.code(NodeCheckRunProcedure, secret); got != 403 {
			t.Errorf("%s over the API: %d, want 403", NodeCheckRunProcedure, got)
		}
	}
}
