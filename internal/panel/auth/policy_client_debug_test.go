//go:build !js

package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/ops/v1/opsv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The logs people send for support: asking for them, withdrawing the request, the list, reading the records, the download and the
// delete are the owner's. A helper and a readonly admin are refused. Tokens may only list and read (an admin-profile token: MCP client_logs,
// opened at the owner's word on 2026-12-15); asking, withdrawing, the download and the delete stay closed to every token. Only the
// download asks for a fresh sign-in.
func TestClientDebugProceduresAreOwnerOnlyAndClosedToTokens(t *testing.T) {
	for got, want := range map[string]string{
		OpsRequestClientDebugProcedure: opsv1connect.OpsServiceRequestClientDebugProcedure,
		OpsCancelClientDebugProcedure:  opsv1connect.OpsServiceCancelClientDebugProcedure,
		OpsListClientDebugProcedure:    opsv1connect.OpsServiceListClientDebugProcedure,
		OpsGetClientDebugProcedure:     opsv1connect.OpsServiceGetClientDebugProcedure,
		OpsExportClientDebugProcedure:  opsv1connect.OpsServiceExportClientDebugProcedure,
		OpsDeleteClientDebugProcedure:  opsv1connect.OpsServiceDeleteClientDebugProcedure,
	} {
		if got != want {
			t.Errorf("policy constant %q differs from the generated procedure %q", got, want)
		}
		if role := ProcedureRole(want); role != store.RoleOwner {
			t.Errorf("%s: ProcedureRole = %q, want owner", want, role)
		}
		for _, role := range []string{store.RoleHelper, store.RoleReadonly} {
			if roleAllows(role, levelOf(want)) {
				t.Errorf("%s may call %s", role, want)
			}
		}
		if !roleAllows(store.RoleOwner, levelOf(want)) {
			t.Errorf("the owner may not call %s", want)
		}
		readable := want == opsv1connect.OpsServiceListClientDebugProcedure || want == opsv1connect.OpsServiceGetClientDebugProcedure
		if access, ok := TokenAccess(want); ok != readable || ok && access != TokenAccessDirect {
			t.Errorf("%s: token access %d, %v; want direct only for the list and the read", want, access, ok)
		}
		if got, wantStepUp := stepUpProcedures[want], want == opsv1connect.OpsServiceExportClientDebugProcedure; got != wantStepUp {
			t.Errorf("%s needs a step-up: %v, want %v", want, got, wantStepUp)
		}
	}
}

func TestClientDebugProceduresOverTheWire(t *testing.T) {
	e := newTokenEnv(t)
	_, ro := e.mkToken("ro", store.ProfileReadonly, 600)
	_, op := e.mkToken("op", store.ProfileOperator, 600)
	_, ad := e.mkToken("ad", store.ProfileAdmin, 600)
	for _, path := range []string{OpsRequestClientDebugProcedure, OpsCancelClientDebugProcedure, OpsListClientDebugProcedure,
		OpsGetClientDebugProcedure, OpsExportClientDebugProcedure, OpsDeleteClientDebugProcedure} {
		for _, secret := range []string{ro, op, ad} {
			want := 403
			if secret == ad && (path == OpsListClientDebugProcedure || path == OpsGetClientDebugProcedure) {
				want = 0 // past the policy: the handler answers (200 for the list, 404 for a made-up id)
			}
			if got := e.code(path, secret); want == 403 && got != 403 || want == 0 && (got == 401 || got == 403) {
				t.Errorf("%s over the API: %d", path, got)
			}
		}
	}
}
