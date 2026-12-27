package auth

// The RouterGateService (proto/mistgate/routergate/v1) is a package of its own, plugged in by the roles that serve the admin API
// (app.Config.RouterGateAPI). Its procedures are named here by path for the reason policy_firewall.go gives; a test compares the
// literals with the generated names (policy_routergate_test.go).
//
// The policy: a sign-in is the owner's hand on a router in somebody's home, and its answer can hold the link that signs in. Every
// procedure, reading too, is the owner's and closed to API tokens and so to the MCP (no tokenProcedures line). Set, Remove and Open
// need a step-up; Close does not, ending access must not wait.
const (
	RouterGateGetProcedure    = "/mistgate.routergate.v1.RouterGateService/GetRouterGate"
	RouterGateCheckProcedure  = "/mistgate.routergate.v1.RouterGateService/CheckRouterGate"
	RouterGateSetProcedure    = "/mistgate.routergate.v1.RouterGateService/SetRouterGate"
	RouterGateRemoveProcedure = "/mistgate.routergate.v1.RouterGateService/RemoveRouterGate"
	RouterLoginGetProcedure   = "/mistgate.routergate.v1.RouterGateService/GetRouterLogin"
	RouterLoginOpenProcedure  = "/mistgate.routergate.v1.RouterGateService/OpenRouterLogin"
	RouterLoginCloseProcedure = "/mistgate.routergate.v1.RouterGateService/CloseRouterLogin"
)
