package auth

// The FirewallService (proto/mistgate/firewall/v1: the server firewall of a node, managed through UFW) is a package of its own,
// plugged in by the roles that serve the admin API (app.Config.FirewallAPI). Its procedures are named here by path, not by the
// generated constants, for the reason policy_proposal.go gives: auth is linked into every Worker, and the generated package must be
// linked only where the service is served. A test compares these literals with the generated names (policy_firewall_test.go). The
// levels and step-ups are lines of the literal maps in policy.go and policy_tokens.go.
//
// The policy: the firewall changes who reaches the server, so every procedure is the owner's and closed to API tokens and MCP;
// Enable, Disable and SetFirewallExceptions also need a step-up.
const (
	FirewallPlanProcedure          = "/mistgate.firewall.v1.FirewallService/PlanFirewall"
	FirewallEnableProcedure        = "/mistgate.firewall.v1.FirewallService/EnableFirewall"
	FirewallConfirmProcedure       = "/mistgate.firewall.v1.FirewallService/ConfirmFirewall"
	FirewallSetExceptionsProcedure = "/mistgate.firewall.v1.FirewallService/SetFirewallExceptions"
	FirewallDisableProcedure       = "/mistgate.firewall.v1.FirewallService/DisableFirewall"
	FirewallCheckProcedure         = "/mistgate.firewall.v1.FirewallService/CheckFirewall"
)
