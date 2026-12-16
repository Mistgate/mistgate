package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// ApiTokenService and ApprovalService are owner-only, all of them: a helper or a read-only admin must not see
// who holds a token or what an agent is waiting to do (the handlers add the step-up where it is noted).
func TestIntegrationsServicesAreOwnerOnly(t *testing.T) {
	for name, path := range map[string]string{
		"CreateApiToken":  adminv1connect.ApiTokenServiceCreateApiTokenProcedure,
		"SetApiTokenBulk": adminv1connect.ApiTokenServiceSetApiTokenBulkProcedure,
		"ListApiTokens":   adminv1connect.ApiTokenServiceListApiTokensProcedure,
		"RevokeApiToken":  adminv1connect.ApiTokenServiceRevokeApiTokenProcedure,
		"ListApprovals":   adminv1connect.ApprovalServiceListApprovalsProcedure,
		"Approve":         adminv1connect.ApprovalServiceApproveProcedure,
		"Reject":          adminv1connect.ApprovalServiceRejectProcedure,
	} {
		if _, listed := procedureLevels[path]; !listed {
			t.Errorf("%s has no explicit level (it would silently be owner-only)", name)
		}
		l := levelOf(path)
		for role, want := range map[string]bool{store.RoleOwner: true, store.RoleHelper: false, store.RoleReadonly: false} {
			if got := roleAllows(role, l); got != want {
				t.Errorf("%s as %s: allowed = %v, want %v", name, role, got, want)
			}
		}
	}
}

func TestSetApiTokenBulkIsProtectedAndClosedToTokens(t *testing.T) {
	path := adminv1connect.ApiTokenServiceSetApiTokenBulkProcedure
	if !NeedsStepUp(path) {
		t.Fatal("SetApiTokenBulk must require a fresh step-up")
	}
	if access, allowed := TokenAccess(path); allowed {
		t.Fatalf("SetApiTokenBulk is open to tokens with access %d", access)
	}
}

func TestBackupServicesAreOwnerOnlyAndProtected(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		stepUp bool
	}{
		{"GetBackupSettings", adminv1connect.BackupServiceGetBackupSettingsProcedure, false},
		{"UpdateBackupSettings", adminv1connect.BackupServiceUpdateBackupSettingsProcedure, true},
		{"TestBackupStorage", adminv1connect.BackupServiceTestBackupStorageProcedure, true},
		{"CreateBackup", adminv1connect.BackupServiceCreateBackupProcedure, true},
		{"ListBackups", adminv1connect.BackupServiceListBackupsProcedure, false},
	} {
		if _, listed := procedureLevels[tc.path]; !listed {
			t.Errorf("%s has no explicit level (it would silently be owner-only)", tc.name)
		}
		for role, want := range map[string]bool{store.RoleOwner: true, store.RoleHelper: false, store.RoleReadonly: false} {
			if got := roleAllows(role, levelOf(tc.path)); got != want {
				t.Errorf("%s as %s: allowed = %v, want %v", tc.name, role, got, want)
			}
		}
		if got := NeedsStepUp(tc.path); got != tc.stepUp {
			t.Errorf("%s needs step-up = %v, want %v", tc.name, got, tc.stepUp)
		}
		access, allowed := TokenAccess(tc.path)
		if tc.name == "GetBackupSettings" {
			if !allowed || access != TokenAccessDirect {
				t.Errorf("GetBackupSettings token access = %d, %v; want direct status read", access, allowed)
			}
		} else if allowed {
			t.Errorf("%s must remain closed to API tokens", tc.name)
		}
	}
}

// The status of the integrations is open to every admin role and to every token profile: the handler hides the owner-only rows
// (needs_owner), so the procedure itself must not be owner-only.
func TestIntegrationStatusIsReadableByEveryRoleAndToken(t *testing.T) {
	path := adminv1connect.IntegrationStatusServiceGetIntegrationStatusProcedure
	if _, listed := procedureLevels[path]; !listed {
		t.Fatal("GetIntegrationStatus has no explicit level (it would silently be owner-only)")
	}
	for _, role := range []string{store.RoleOwner, store.RoleHelper, store.RoleReadonly} {
		if !roleAllows(role, levelOf(path)) {
			t.Errorf("GetIntegrationStatus is closed to %s", role)
		}
	}
	if access, allowed := TokenAccess(path); !allowed || access != TokenAccessDirect {
		t.Errorf("token access = %d, %v; want a direct read", access, allowed)
	}
	if NeedsStepUp(path) {
		t.Error("a read of the status needs no step-up")
	}
}
