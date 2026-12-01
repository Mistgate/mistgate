package auth

import (
	"testing"

	"github.com/mistgate/mistgate/gen/mistgate/proposal/v1/proposalv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// policy_proposal.go names the procedures by literal paths so that auth does not import the generated package; the literals must
// be the generated names.
func TestProposalPolicyLiteralsAreTheGeneratedNames(t *testing.T) {
	for literal, generated := range map[string]string{
		ProposalListProcedure:          proposalv1connect.ProposalServiceListProposalsProcedure,
		ProposalAcceptProcedure:        proposalv1connect.ProposalServiceAcceptProposalProcedure,
		ProposalRejectProcedure:        proposalv1connect.ProposalServiceRejectProposalProcedure,
		ProposalRevertProcedure:        proposalv1connect.ProposalServiceRevertProposalProcedure,
		ProposalGetAutomationProcedure: proposalv1connect.ProposalServiceGetAutomationProcedure,
		ProposalSetAutomationProcedure: proposalv1connect.ProposalServiceSetAutomationModeProcedure,
	} {
		if literal != generated {
			t.Errorf("policy names %q, the generated procedure is %q", literal, generated)
		}
	}
}

// The reads are open to every admin and to tokens directly; the four decisions are the owner's, closed to tokens, and only the
// choice of AUTO asks for a step-up.
func TestProposalPolicyLevelsAccessAndStepUp(t *testing.T) {
	for _, p := range []string{ProposalListProcedure, ProposalGetAutomationProcedure} {
		if levelOf(p) != levelRead || ProcedureRole(p) != store.RoleReadonly {
			t.Errorf("%s: level %v, role %s, want read / readonly", p, levelOf(p), ProcedureRole(p))
		}
		if got, ok := TokenAccess(p); !ok || got != TokenAccessDirect {
			t.Errorf("%s: token access %d %v, want direct", p, got, ok)
		}
		if NeedsStepUp(p) {
			t.Errorf("%s needs a step-up", p)
		}
	}
	for _, p := range []string{ProposalAcceptProcedure, ProposalRejectProcedure, ProposalRevertProcedure, ProposalSetAutomationProcedure} {
		if levelOf(p) != levelOwner || ProcedureRole(p) != store.RoleOwner {
			t.Errorf("%s: level %v, role %s, want owner", p, levelOf(p), ProcedureRole(p))
		}
		if _, ok := TokenAccess(p); ok {
			t.Errorf("%s is open to tokens", p)
		}
		if _, ok := grantedByAnyTool(p); ok {
			t.Errorf("%s is in the grant of an MCP tool", p)
		}
		if want := p == ProposalSetAutomationProcedure; NeedsStepUp(p) != want {
			t.Errorf("%s: step-up %v, want %v", p, NeedsStepUp(p), want)
		}
	}
}

func grantedByAnyTool(path string) (string, bool) {
	for tool, procs := range grantProcedures {
		for _, p := range procs {
			if p == path {
				return tool, true
			}
		}
	}
	return "", false
}
