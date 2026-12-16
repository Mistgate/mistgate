package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The announcements of the user page: every admin reads them; only the owner writes them, and an API token writes only through an
// approved plan (announcement_upsert, announcement_delete).
func TestAnnouncementPolicy(t *testing.T) {
	if got := ProcedureRole(adminv1connect.SubscriptionServiceListAnnouncementsProcedure); got != store.RoleReadonly {
		t.Errorf("ListAnnouncements role = %q, want readonly", got)
	}
	if a, ok := TokenAccess(adminv1connect.SubscriptionServiceListAnnouncementsProcedure); !ok || a != TokenAccessDirect {
		t.Errorf("ListAnnouncements token access = %v, %v, want direct", a, ok)
	}
	for _, path := range []string{
		adminv1connect.SubscriptionServiceCreateAnnouncementProcedure,
		adminv1connect.SubscriptionServiceUpdateAnnouncementProcedure,
		adminv1connect.SubscriptionServiceDeleteAnnouncementProcedure,
	} {
		if got := ProcedureRole(path); got != store.RoleOwner {
			t.Errorf("%s role = %q, want owner (a helper and a readonly admin may not write the announcements)", path, got)
		}
		if a, ok := TokenAccess(path); !ok || a != TokenAccessApproved {
			t.Errorf("%s token access = %v, %v, want approved", path, a, ok)
		}
	}
	if got := GrantedProcedures("announcement_upsert"); len(got) != 2 || got[0] != adminv1connect.SubscriptionServiceCreateAnnouncementProcedure || got[1] != adminv1connect.SubscriptionServiceUpdateAnnouncementProcedure {
		t.Errorf("announcement_upsert grants %v", got)
	}
	if got := GrantedProcedures("announcement_delete"); len(got) != 1 || got[0] != adminv1connect.SubscriptionServiceDeleteAnnouncementProcedure {
		t.Errorf("announcement_delete grants %v", got)
	}
}
