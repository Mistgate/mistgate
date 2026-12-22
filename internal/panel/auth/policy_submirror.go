package auth

// The SubscriptionMirrorService (proto/mistgate/submirror/v1, ADR 0020) is a package of its own, plugged in by the roles that
// serve the admin API (app.Config.SubMirrorAPI). Its procedures are named here by path for the reason policy_firewall.go gives; a
// test compares the literals with the generated names (policy_submirror_test.go).
//
// The policy: a mirror's node reads the subscriptions that pass it, and its address holds the secret path, so every procedure is
// the owner's and closed to API tokens and MCP; Set and Remove also need a step-up.
const (
	SubMirrorListProcedure   = "/mistgate.submirror.v1.SubscriptionMirrorService/ListSubscriptionMirrors"
	SubMirrorCheckProcedure  = "/mistgate.submirror.v1.SubscriptionMirrorService/CheckSubscriptionMirror"
	SubMirrorSetProcedure    = "/mistgate.submirror.v1.SubscriptionMirrorService/SetSubscriptionMirror"
	SubMirrorRemoveProcedure = "/mistgate.submirror.v1.SubscriptionMirrorService/RemoveSubscriptionMirror"
)
