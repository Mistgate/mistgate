package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// DNS per server: what a node offers on the user page is the owner's call (like the presets); a person's picks are read by
// everyone and removed by a helper too (a user edit). A token reaches none of it, except the read of a person's picks
// (subscription_preview needs the pick of the link apps).
func TestNodeDNSProcedureRoles(t *testing.T) {
	if got := ProcedureRole(adminv1connect.DnsServiceGetUserDnsChoicesProcedure); got != store.RoleReadonly {
		t.Errorf("GetUserDnsChoices needs %s", got)
	}
	if a, ok := TokenAccess(adminv1connect.DnsServiceGetUserDnsChoicesProcedure); !ok || a != TokenAccessDirect {
		t.Errorf("GetUserDnsChoices for tokens: %v %v", a, ok)
	}
	for path, want := range map[string]string{
		adminv1connect.DnsServiceListNodeDnsOptionsProcedure:  store.RoleReadonly,
		adminv1connect.DnsServiceSetNodeDnsOptionsProcedure:   store.RoleOwner,
		adminv1connect.DnsServiceResetUserDnsChoicesProcedure: store.RoleHelper,
	} {
		if got := ProcedureRole(path); got != want {
			t.Errorf("%s needs %s, want %s", path, got, want)
		}
		if _, ok := TokenAccess(path); ok {
			t.Errorf("%s is open to tokens", path)
		}
	}
}

// The resolver's own rules: every admin reads them, only the owner writes them, and a token writes them only with the
// owner's approval of the plan.
func TestResolverRulesProcedurePolicy(t *testing.T) {
	for path, want := range map[string]struct {
		role   string
		access int
	}{
		adminv1connect.DnsServiceGetResolverRulesProcedure: {store.RoleReadonly, TokenAccessDirect},
		adminv1connect.DnsServiceSetResolverRulesProcedure: {store.RoleOwner, TokenAccessApproved},
	} {
		if got := ProcedureRole(path); got != want.role {
			t.Errorf("%s needs %s, want %s", path, got, want.role)
		}
		if a, ok := TokenAccess(path); !ok || a != want.access {
			t.Errorf("%s for tokens: %v %v, want %v", path, a, ok, want.access)
		}
	}
}

// The ad block lists: every admin reads them and checks a name, only the owner has them downloaded again, no token does
// either.
func TestAdblockProcedurePolicy(t *testing.T) {
	for path, want := range map[string]string{
		adminv1connect.DnsServiceGetAdblockListsProcedure:    store.RoleReadonly,
		adminv1connect.DnsServiceCheckAdblockDomainProcedure: store.RoleReadonly,
		adminv1connect.DnsServiceRetryAdblockListsProcedure:  store.RoleOwner,
	} {
		if got := ProcedureRole(path); got != want {
			t.Errorf("%s needs %s, want %s", path, got, want)
		}
		if _, ok := TokenAccess(path); ok {
			t.Errorf("%s is open to tokens", path)
		}
	}
}
