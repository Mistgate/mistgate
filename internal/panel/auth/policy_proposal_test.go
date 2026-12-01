package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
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

// Through the real middleware: an API token of any profile, the assistant and a scheduled task decide nothing (no accept, no
// reject, no revert, no mode), however much the profile may do elsewhere; they may read, and the owner in a session may do all.
func TestTokenCannotDecideProposals(t *testing.T) {
	e := newTokenEnv(t)
	ctx := context.Background()
	decisions := []string{ProposalAcceptProcedure, ProposalRejectProcedure, ProposalRevertProcedure, ProposalSetAutomationProcedure}
	reads := []string{ProposalListProcedure, ProposalGetAutomationProcedure}
	owner := map[string]string{"Cookie": CookieName + "=" + e.cookie}

	for _, profile := range []string{store.ProfileReadonly, store.ProfileOperator, store.ProfileAdmin} {
		_, secret := e.mkToken("proposals-"+profile, profile, 600)
		for _, p := range decisions {
			if got := e.code(p, secret); got != http.StatusForbidden {
				t.Errorf("a %s token calling %s = %d, want 403", profile, p, got)
			}
		}
		for _, p := range reads {
			if got := e.code(p, secret); got != http.StatusOK {
				t.Errorf("a %s token reading %s = %d, want 200", profile, p, got)
			}
		}
	}
	for _, p := range append(decisions, reads...) {
		if got := e.code(p, "", callOpts{headers: owner}); got != http.StatusOK {
			t.Errorf("the owner's session calling %s = %d, want 200", p, got)
		}
	}

	// the assistant (at the admin profile) and a scheduled task (operator): the hidden identities of the owner
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO assistant_settings(id,enabled,audience) VALUES(1,1,3)`); err != nil {
		t.Fatal(err)
	}
	asst, err := e.st.EnsureAssistantToken(ctx, e.owner.ID, store.ProfileAdmin, *e.clock)
	if err != nil {
		t.Fatal(err)
	}
	sched, err := e.st.EnsureScheduledToken(ctx, e.owner.ID, *e.clock)
	if err != nil {
		t.Fatal(err)
	}
	identities := map[string]func(context.Context) context.Context{
		"assistant": func(c context.Context) context.Context {
			return WithAssistant(c, asst.ID, store.ProfileAdmin, e.owner.ID, "Owner")
		},
		"scheduled task": func(c context.Context) context.Context { return WithScheduledTask(c, sched.ID, e.owner.ID, "Owner") },
	}
	for name, with := range identities {
		call := func(path string) int {
			r := httptest.NewRequest(http.MethodPost, "http://panel.invalid"+path, nil)
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, r.WithContext(with(r.Context())))
			return rec.Code
		}
		before := e.seen.calls
		for _, p := range decisions {
			if got := call(p); got != http.StatusForbidden {
				t.Errorf("the %s calling %s = %d, want 403", name, p, got)
			}
		}
		if e.seen.calls != before {
			t.Errorf("a decision of the %s reached the handler", name)
		}
		for _, p := range reads {
			if got := call(p); got != http.StatusOK {
				t.Errorf("the %s reading %s = %d, want 200", name, p, got)
			}
		}
	}
}
