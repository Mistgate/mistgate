package auth

// The ProposalService (proto/mistgate/proposal/v1) is a package of its own, plugged in by the roles that serve the admin API
// (app.Config.ProposalAPI). Its procedures are named here by path, not by the generated constants: auth is linked into every
// Cloudflare Worker, and importing the generated package from here would pull the whole service into the agent link Worker,
// which has the least room. A test compares these literals with the generated names (policy_proposal_test.go).
//
// The entries are lines of the literal maps in policy.go (procedureLevels) and policy_tokens.go (tokenProcedures,
// stepUpProcedures), not an init() like the VPS-only policy files: an init() that writes into those maps keeps them, and every
// generated name they hold, in the Workers that never look at them (link and public), which cost 26 KiB each when tried.
//
// The policy:
//   - the two reads (ListProposals, GetAutomation) are any signed-in admin's and open to API tokens directly: names in them are
//     data, and no address of a server is in a value of this API;
//   - accepting, rejecting and reverting a proposal and setting a mode are the owner's, signed in. No grantProcedures line and no
//     other tokenProcedures line: an API token, the MCP, the assistant and a scheduled task decide nothing, whatever the profile
//     of the token. The owner accepts or declines in the admin panel;
//   - choosing AUTO also needs a fresh step-up: it lets the panel act on its own. The handler asks for it only for AUTO, every
//     other mode (and clearing a level) goes through with the session alone.
const (
	ProposalListProcedure          = "/mistgate.proposal.v1.ProposalService/ListProposals"
	ProposalAcceptProcedure        = "/mistgate.proposal.v1.ProposalService/AcceptProposal"
	ProposalRejectProcedure        = "/mistgate.proposal.v1.ProposalService/RejectProposal"
	ProposalRevertProcedure        = "/mistgate.proposal.v1.ProposalService/RevertProposal"
	ProposalGetAutomationProcedure = "/mistgate.proposal.v1.ProposalService/GetAutomation"
	ProposalSetAutomationProcedure = "/mistgate.proposal.v1.ProposalService/SetAutomationMode"
)
