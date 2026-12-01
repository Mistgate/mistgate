//go:build !js

package mcp

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	proposalv1 "github.com/mistgate/mistgate/gen/mistgate/proposal/v1"
	"github.com/mistgate/mistgate/gen/mistgate/proposal/v1/proposalv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
)

// A stand-in for the ProposalService behind the fake admin API: it answers with what the test put in and remembers what it was
// asked. The real service runs under the real auth in internal/panel/proposal/proposalrpc.
type fakeProposals struct {
	proposalv1connect.UnimplementedProposalServiceHandler
	mu         sync.Mutex
	list       *proposalv1.ListProposalsResponse
	automation *proposalv1.GetAutomationResponse
	listReq    *proposalv1.ListProposalsRequest
	autoReq    *proposalv1.GetAutomationRequest
}

func (f *fakeProposals) ListProposals(_ context.Context, r *connect.Request[proposalv1.ListProposalsRequest]) (*connect.Response[proposalv1.ListProposalsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listReq = r.Msg
	if f.list == nil {
		return connect.NewResponse(&proposalv1.ListProposalsResponse{NowUnix: 1790900000}), nil
	}
	return connect.NewResponse(f.list), nil
}

func (f *fakeProposals) GetAutomation(_ context.Context, r *connect.Request[proposalv1.GetAutomationRequest]) (*connect.Response[proposalv1.GetAutomationResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autoReq = r.Msg
	if f.automation == nil {
		return connect.NewResponse(&proposalv1.GetAutomationResponse{NowUnix: 1790900000}), nil
	}
	return connect.NewResponse(f.automation), nil
}

const ownerNameCanary = "Owner Canary Name"

// fixtureProposals: one proposal that waits (a port, with its values) and one the panel made itself (a REALITY target: no values).
// decided_by_name is filled in the API's answer, and an address hides in a parameter, to see that neither reaches the agent.
func fixtureProposals() *proposalv1.ListProposalsResponse {
	return &proposalv1.ListProposalsResponse{NowUnix: 1790900000, Awaiting: 1, Proposals: []*proposalv1.Proposal{
		{Id: "prp_1", Kind: "port_move", State: proposalv1.ProposalState_PROPOSAL_STATE_AWAITING, NodeId: nodeA, NodeName: "de1", SubjectId: "inb_1", SubjectName: "Main",
			Protocol: "vless", Reason: "silent_port", ChangeField: "port", FromValue: "443", ToValue: "8443", CreatedUnix: 1790899000,
			Facts: []*adminv1.ApprovalFact{{Key: "people_on_refresh", Value: "4 devices reconnect", Code: "people_on_refresh", Params: map[string]string{"devices": "4", "hours": "24"}}},
			Why:   []*proposalv1.Evidence{{Source: "probe", Verdict: "closed", By: "nl1", AtUnix: 1790898000, Count: 3, Params: map[string]string{"seen_from": canaryAddr}}}},
		{Id: "prp_2", Kind: "reality_target", State: proposalv1.ProposalState_PROPOSAL_STATE_APPLIED, NodeId: nodeB, NodeName: "nl1", SubjectId: "inb_2", Protocol: "vless", Reason: "target_failed",
			ByPanel: true, DecidedByName: ownerNameCanary, CreatedUnix: 1790800000, DecidedUnix: 1790800100, AppliedUnix: 1790800200, Revertible: true,
			OutcomeCode: "resolved", OutcomeParams: map[string]string{"since": "1790800200", "entry": canaryAddr6}},
	}}
}

func fixtureAutomation() *proposalv1.GetAutomationResponse {
	return &proposalv1.GetAutomationResponse{NowUnix: 1790900000,
		Settings: []*proposalv1.AutomationSetting{
			{Kind: "port_move", Scope: "panel", Mode: proposalv1.AutomationMode_AUTOMATION_MODE_SUGGEST, SetByName: ownerNameCanary, SetUnix: 1790000000},
			{Kind: "port_move", Scope: "node", ScopeId: nodeA, Mode: proposalv1.AutomationMode_AUTOMATION_MODE_AUTO, SetByName: ownerNameCanary, SetUnix: 1790000100},
		},
		Subjects: []*proposalv1.AutomationSubject{
			{Kind: "port_move", NodeId: nodeA, SubjectId: "inb_1", Mode: proposalv1.AutomationMode_AUTOMATION_MODE_AUTO, Source: "node", AutoClosed: "amnezia_keys",
				Hold: "cooldown", HoldSinceUnix: 1790890000, HoldUntilUnix: 1790990000, ProposalId: "prp_1", HoldParams: map[string]string{"left": "3"}},
		}}
}

func TestProposalsListTool(t *testing.T) {
	e := newTestEnv(t)
	e.w.props.list = fixtureProposals()
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "proposals_list", map[string]any{})
	noCanary(t, "proposals_list", out)
	if strings.Contains(out, ownerNameCanary) || strings.Contains(out, "decided_by") {
		t.Errorf("who decided is in the result: %s", out)
	}
	v := decode[ProposalsV](t, out)
	if v.Awaiting != 1 || len(v.Proposals) != 2 || v.NowUnix != 1790900000 {
		t.Fatalf("result = %+v", v)
	}
	a := v.Proposals[0]
	if a.ID != "prp_1" || a.Kind != "port_move" || a.State != "awaiting" || a.NodeName != "de1" || a.SubjectName != "Main" || a.Protocol != "vless" || a.Reason != "silent_port" ||
		a.ChangeField != "port" || a.From != "443" || a.To != "8443" || a.ByPanel || len(a.Facts) != 1 || a.Facts[0].Code != "people_on_refresh" || a.Facts[0].Params["devices"] != "4" ||
		len(a.Why) != 1 || a.Why[0].By != "nl1" || a.Why[0].Count != 3 || a.Why[0].Params["seen_from"] != "[addr]" {
		t.Errorf("awaiting proposal = %+v", a)
	}
	b := v.Proposals[1]
	if b.State != "applied" || !b.ByPanel || !b.Revertible || b.From != "" || b.To != "" || b.Outcome != "resolved" || b.AppliedUnix != 1790800200 || !strings.Contains(b.OutcomeParams["entry"], "[addr]") {
		t.Errorf("applied proposal = %+v", b)
	}

	// the filters reach the service: the node by name becomes its id, the limit is capped
	mustOK(t, s, "proposals_list", map[string]any{"node": "de1", "kind": "port_move", "open_only": true, "limit": 500})
	e.w.props.mu.Lock()
	req := e.w.props.listReq
	e.w.props.mu.Unlock()
	if req.GetNodeId() != nodeA || req.GetKind() != "port_move" || !req.GetOpenOnly() || req.GetLimit() != maxListLimit {
		t.Errorf("request = %+v", req)
	}
	if out := mustFail(t, s, "proposals_list", map[string]any{"node": "no-such-node"}); !strings.Contains(out, "node") {
		t.Errorf("unknown node: %s", out)
	}
}

func TestAutomationGetTool(t *testing.T) {
	e := newTestEnv(t)
	e.w.props.automation = fixtureAutomation()
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "automation_get", map[string]any{})
	noCanary(t, "automation_get", out)
	if strings.Contains(out, ownerNameCanary) || strings.Contains(out, "set_by") {
		t.Errorf("the owner's name is in the result: %s", out)
	}
	v := decode[AutomationV](t, out)
	if len(v.Settings) != 2 || v.Settings[0].Mode != "suggest" || v.Settings[1].Scope != "node" || v.Settings[1].ScopeID != nodeA || v.Settings[1].Mode != "auto" {
		t.Errorf("settings = %+v", v.Settings)
	}
	if len(v.Subjects) != 1 {
		t.Fatalf("subjects = %+v", v.Subjects)
	}
	if x := v.Subjects[0]; x.NodeName != "de1" || x.Mode != "auto" || x.Source != "node" || x.AutoClosed != "amnezia_keys" || x.Hold != "cooldown" ||
		x.HoldSince != 1790890000 || x.HoldUntil != 1790990000 || x.ProposalID != "prp_1" || x.HoldParams["left"] != "3" {
		t.Errorf("subject = %+v", x)
	}

	mustOK(t, s, "automation_get", map[string]any{"node": "de1", "kind": "port_move"})
	e.w.props.mu.Lock()
	req := e.w.props.autoReq
	e.w.props.mu.Unlock()
	if req.GetNodeId() != nodeA || req.GetKind() != "port_move" {
		t.Errorf("request = %+v", req)
	}
}

// Both are plain reads for a readonly token, and the description of proposals_list says who decides.
func TestProposalToolsAreReadOnly(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	seen := map[string]bool{}
	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name != "proposals_list" && tool.Name != "automation_get" {
			continue
		}
		seen[tool.Name] = true
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
		if tool.Name == "proposals_list" && !strings.Contains(tool.Description, "The owner accepts or declines in the admin panel; no tool decides a proposal.") {
			t.Errorf("proposals_list does not say who decides: %s", tool.Description)
		}
	}
	if len(seen) != 2 {
		t.Errorf("a readonly token sees %v", seen)
	}
	for _, in := range Tools() {
		if (in.Name == "proposals_list" || in.Name == "automation_get") && (in.Kind != KindRead || in.Min != ProfileReadonly || in.Danger) {
			t.Errorf("%+v", in)
		}
	}
}

// No tool decides a proposal or sets a mode: none lists a decision procedure, no grant of a tool opens one, and a token may not call
// one at all (auth/policy_proposal.go). This keeps the tool table from ever asking.
func TestNoToolDecidesAProposal(t *testing.T) {
	decisions := []string{
		proposalv1connect.ProposalServiceAcceptProposalProcedure,
		proposalv1connect.ProposalServiceRejectProposalProcedure,
		proposalv1connect.ProposalServiceRevertProposalProcedure,
		proposalv1connect.ProposalServiceSetAutomationModeProcedure,
	}
	for _, td := range registry {
		for _, d := range decisions {
			if slices.Contains(td.procs, d) {
				t.Errorf("%s calls %s", td.name, d)
			}
			if slices.Contains(auth.GrantedProcedures(strings.TrimSuffix(td.name, "_apply")), d) {
				t.Errorf("the grant of %s opens %s", td.name, d)
			}
		}
		for _, p := range td.procs {
			if strings.Contains(p, "ProposalService") && td.name != "proposals_list" && td.name != "automation_get" {
				t.Errorf("%s calls %s: only the two reads may", td.name, p)
			}
		}
	}
	for _, d := range decisions {
		if _, ok := auth.TokenAccess(d); ok {
			t.Errorf("an API token may call %s", d)
		}
	}
}
