package auth

// The SubscriptionMirrorService (proto/mistgate/submirror/v1, ADR 0020) is a package of its own, plugged in by the roles that
// serve the admin API (app.Config.SubMirrorAPI). Its procedures are named here by path for the reason policy_firewall.go gives; a
// test compares the literals with the generated names (policy_submirror_test.go).
//
// The policy: a mirror's node reads the subscriptions that pass it, so every procedure is the owner's, and Set and Remove also need a
// step-up. A token of the owner's level reads the list without the address, which holds the secret path; over MCP it checks a node
// while planning and changes a mirror only through a plan the owner approved.
const (
	SubMirrorListProcedure   = "/mistgate.submirror.v1.SubscriptionMirrorService/ListSubscriptionMirrors"
	SubMirrorCheckProcedure  = "/mistgate.submirror.v1.SubscriptionMirrorService/CheckSubscriptionMirror"
	SubMirrorSetProcedure    = "/mistgate.submirror.v1.SubscriptionMirrorService/SetSubscriptionMirror"
	SubMirrorRemoveProcedure = "/mistgate.submirror.v1.SubscriptionMirrorService/RemoveSubscriptionMirror"
)

func init() {
	tokenProcedures[SubMirrorListProcedure] = TokenAccessDirect
	tokenProcedures[SubMirrorCheckProcedure] = TokenAccessPlanning
	tokenProcedures[SubMirrorSetProcedure] = TokenAccessApproved
	tokenProcedures[SubMirrorRemoveProcedure] = TokenAccessApproved
	grantProcedures["subscription_mirror_set"] = []string{SubMirrorSetProcedure}
	grantProcedures["subscription_mirror_remove"] = []string{SubMirrorRemoveProcedure}
}
