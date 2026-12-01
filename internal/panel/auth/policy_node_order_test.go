package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func TestNodeOrderMutationRequiresOwnerSession(t *testing.T) {
	path := adminv1connect.NodeServiceSetNodeOrderProcedure
	if _, listed := procedureLevels[path]; !listed {
		t.Fatal("SetNodeOrder has no explicit level")
	}
	for role, want := range map[string]bool{store.RoleOwner: true, store.RoleHelper: false, store.RoleReadonly: false} {
		if got := roleAllows(role, levelOf(path)); got != want {
			t.Errorf("as %s: allowed = %v, want %v", role, got, want)
		}
	}
	if access, ok := TokenAccess(path); ok {
		t.Errorf("open to API tokens (access %d)", access)
	}
}
