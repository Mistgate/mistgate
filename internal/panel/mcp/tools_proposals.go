//go:build !js

package mcp

import (
	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	proposalv1 "github.com/mistgate/mistgate/gen/mistgate/proposal/v1"
	"github.com/mistgate/mistgate/gen/mistgate/proposal/v1/proposalv1connect"
)

// The panel's proposals (proto/mistgate/proposal/v1) as two reads. The owner accepts or declines in the admin panel and the panel's
// background job makes the change: no tool, plan or apply decides a proposal or sets a mode (TestNoToolDecidesAProposal).

type proposalsArg struct {
	Node     string `json:"node,omitempty" jsonschema:"only proposals about this node: id or exact name"`
	Kind     string `json:"kind,omitempty" jsonschema:"only this kind: port_move, reality_target or relay_leg"`
	OpenOnly bool   `json:"open_only,omitempty" jsonschema:"only the ones that wait for the owner or are being made"`
	Limit    int    `json:"limit,omitempty" jsonschema:"how many, newest first (default 50, at most 100)"`
}

type automationArg struct {
	Node string `json:"node,omitempty" jsonschema:"one node: id or exact name; empty = the panel's defaults, every override and what is held back anywhere"`
	Kind string `json:"kind,omitempty" jsonschema:"only this kind: port_move, reality_target or relay_leg"`
}

func proposalTools() []toolDef {
	return []toolDef{
		readTool("proposals_list", ProfileReadonly, procs(proposalv1connect.ProposalServiceListProposalsProcedure, adminv1connect.NodeServiceListNodesProcedure),
			"What the panel proposes to change on its own and how those proposals ended, newest first: a silent port moved to another one, another REALITY target, another relay leg. "+
				"Per proposal: kind, state (awaiting, applying, applied, rejected, stale, failed), the node and the server it is about, why (reason and the evidence), "+
				"what changes (from and to for ports, and for a relay leg the words ipv4 and ipv6; empty for the others), what happens to people (facts), who made it (by_panel: the panel did, in automatic mode), "+
				"times, how it ended (outcome code and params), when it may be proposed again after a rejection, and whether it can still be undone. "+
				"open_only lists what still waits or is being made; awaiting is how many wait for the owner. "+
				"The owner accepts or declines in the admin panel; no tool decides a proposal.",
			func(c *call, in proposalsArg) (any, error) {
				req := &proposalv1.ListProposalsRequest{Kind: clean(in.Kind, 40), OpenOnly: in.OpenOnly, Limit: uint32(listLimit(in.Limit))}
				if in.Node != "" {
					id, _, err := c.nodeRef(in.Node)
					if err != nil {
						return nil, err
					}
					req.NodeId = id
				}
				r, err := c.cl.Proposal.ListProposals(c.ctx, connect.NewRequest(req))
				if err != nil {
					return nil, apiError(err)
				}
				return proposalsView(r.Msg), nil
			}),
		readTool("automation_get", ProfileReadonly, procs(proposalv1connect.ProposalServiceGetAutomationProcedure, adminv1connect.NodeServiceListNodesProcedure),
			"The automation modes in force for the panel's proposals (off, suggest, auto) and why the panel holds back where it does. "+
				"settings are the lines the owner set (kind, level: panel, node, profile or server, mode); subjects are the servers with the mode that applies, "+
				"where it comes from (default or a level), why AUTO is closed for the protocol if it is, and the hold (awaiting_confirm, cooldown, exhausted, not_eligible, no_target, snoozed, off) with its times and the proposal it waits for. "+
				"Only the owner changes a mode, in the admin panel; no tool does.",
			func(c *call, in automationArg) (any, error) {
				req := &proposalv1.GetAutomationRequest{Kind: clean(in.Kind, 40)}
				nodes, err := c.listNodes()
				if err != nil {
					return nil, err
				}
				names := make(map[string]string, len(nodes))
				for _, n := range nodes {
					names[n.GetId()] = n.GetName()
				}
				if in.Node != "" {
					n, err := resolveNode(nodes, in.Node)
					if err != nil {
						return nil, err
					}
					req.NodeId = n.GetId()
				}
				r, err := c.cl.Proposal.GetAutomation(c.ctx, connect.NewRequest(req))
				if err != nil {
					return nil, apiError(err)
				}
				return automationView(r.Msg, names), nil
			}),
	}
}

type proposalFactV struct {
	Key    string            `json:"key"`
	Value  string            `json:"value,omitempty"`
	Code   string            `json:"code,omitempty"`
	Params map[string]string `json:"params,omitempty"`
}

type proposalEvidenceV struct {
	Source  string            `json:"source"`
	Verdict string            `json:"verdict,omitempty"`
	By      string            `json:"by,omitempty"`
	AtUnix  int64             `json:"at_unix,omitempty"`
	Count   uint32            `json:"count,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// proposalV has no decided_by_name (who decided is the owner's own business) and no address: the API has none to give.
type proposalV struct {
	ID            string              `json:"id"`
	Kind          string              `json:"kind"`
	State         string              `json:"state"`
	NodeID        string              `json:"node_id"`
	NodeName      string              `json:"node_name,omitempty"`
	SubjectID     string              `json:"subject_id,omitempty"`
	SubjectName   string              `json:"subject_name,omitempty"`
	Protocol      string              `json:"protocol,omitempty"`
	Reason        string              `json:"reason"`
	ChangeField   string              `json:"change_field,omitempty"`
	From          string              `json:"from,omitempty"`
	To            string              `json:"to,omitempty"`
	Facts         []proposalFactV     `json:"facts,omitempty"`
	Why           []proposalEvidenceV `json:"why,omitempty"`
	ByPanel       bool                `json:"by_panel,omitempty"`
	CreatedUnix   int64               `json:"created_unix"`
	DecidedUnix   int64               `json:"decided_unix,omitempty"`
	AppliedUnix   int64               `json:"applied_unix,omitempty"`
	Outcome       string              `json:"outcome_code,omitempty"`
	OutcomeParams map[string]string   `json:"outcome_params,omitempty"`
	RetryAfter    int64               `json:"retry_after_unix,omitempty"`
	RevertsID     string              `json:"reverts_id,omitempty"`
	Revertible    bool                `json:"revertible,omitempty"`
}

// ProposalsV is the proposals_list result.
type ProposalsV struct {
	NowUnix   int64       `json:"now_unix"`
	Awaiting  uint32      `json:"awaiting"`
	Proposals []proposalV `json:"proposals"`
	Truncated bool        `json:"truncated,omitempty"`
}

func (v *ProposalsV) shrink() bool {
	v.Truncated = true
	return cut(&v.Proposals)
}

func proposalsView(r *proposalv1.ListProposalsResponse) *ProposalsV {
	v := &ProposalsV{NowUnix: r.GetNowUnix(), Awaiting: r.GetAwaiting(), Proposals: []proposalV{}}
	for i, p := range r.GetProposals() {
		if i == maxListLimit {
			v.Truncated = true
			break
		}
		v.Proposals = append(v.Proposals, proposalView(p))
	}
	return v
}

func proposalView(p *proposalv1.Proposal) proposalV {
	v := proposalV{
		ID: clean(p.GetId(), 64), Kind: clean(p.GetKind(), 40), State: enumName("PROPOSAL_STATE_", p.GetState().String()),
		NodeID: clean(p.GetNodeId(), 64), NodeName: nm(p.GetNodeName()), SubjectID: clean(p.GetSubjectId(), 64), SubjectName: nm(p.GetSubjectName()),
		Protocol: clean(p.GetProtocol(), 40), Reason: clean(p.GetReason(), 60), ChangeField: clean(p.GetChangeField(), 40),
		From: noAddr(clean(p.GetFromValue(), maxParamValue)), To: noAddr(clean(p.GetToValue(), maxParamValue)),
		ByPanel: p.GetByPanel(), CreatedUnix: p.GetCreatedUnix(), DecidedUnix: p.GetDecidedUnix(), AppliedUnix: p.GetAppliedUnix(),
		Outcome: clean(p.GetOutcomeCode(), 60), OutcomeParams: insMap(p.GetOutcomeParams(), maxParamValue),
		RetryAfter: p.GetRetryAfterUnix(), RevertsID: clean(p.GetRevertsId(), 64), Revertible: p.GetRevertible(),
	}
	for i, f := range p.GetFacts() {
		if i == maxParams {
			break
		}
		v.Facts = append(v.Facts, proposalFactV{Key: clean(f.GetKey(), 40), Value: noAddr(clean(f.GetValue(), maxReason)), Code: clean(f.GetCode(), 60), Params: insMap(f.GetParams(), maxParamValue)})
	}
	for i, e := range p.GetWhy() {
		if i == maxParams {
			break
		}
		v.Why = append(v.Why, proposalEvidenceV{Source: clean(e.GetSource(), 40), Verdict: clean(e.GetVerdict(), 60), By: nm(e.GetBy()),
			AtUnix: e.GetAtUnix(), Count: e.GetCount(), Params: insMap(e.GetParams(), maxParamValue)})
	}
	return v
}

type automationSettingV struct {
	Kind    string `json:"kind"`
	Scope   string `json:"scope"`
	ScopeID string `json:"scope_id,omitempty"`
	Mode    string `json:"mode,omitempty"`
	SetUnix int64  `json:"set_unix,omitempty"`
}

type automationSubjectV struct {
	Kind       string            `json:"kind"`
	NodeID     string            `json:"node_id,omitempty"`
	NodeName   string            `json:"node_name,omitempty"`
	SubjectID  string            `json:"subject_id,omitempty"`
	Mode       string            `json:"mode,omitempty"`
	Source     string            `json:"source,omitempty"`
	AutoClosed string            `json:"auto_closed,omitempty"`
	Hold       string            `json:"hold,omitempty"`
	HoldSince  int64             `json:"hold_since_unix,omitempty"`
	HoldUntil  int64             `json:"hold_until_unix,omitempty"`
	ProposalID string            `json:"proposal_id,omitempty"`
	HoldParams map[string]string `json:"hold_params,omitempty"`
}

// AutomationV is the automation_get result. A setting has no set_by_name: the owner's name is not for an agent.
type AutomationV struct {
	NowUnix   int64                `json:"now_unix"`
	Settings  []automationSettingV `json:"settings"`
	Subjects  []automationSubjectV `json:"subjects"`
	Truncated bool                 `json:"truncated,omitempty"`
}

func (v *AutomationV) shrink() bool {
	v.Truncated = true
	return cut(&v.Subjects) || cut(&v.Settings)
}

func automationView(r *proposalv1.GetAutomationResponse, nodeNames map[string]string) *AutomationV {
	v := &AutomationV{NowUnix: r.GetNowUnix(), Settings: []automationSettingV{}, Subjects: []automationSubjectV{}}
	mode := func(m proposalv1.AutomationMode) string { return enumName("AUTOMATION_MODE_", m.String()) }
	for i, s := range r.GetSettings() {
		if i == maxListLimit*2 {
			v.Truncated = true
			break
		}
		v.Settings = append(v.Settings, automationSettingV{Kind: clean(s.GetKind(), 40), Scope: clean(s.GetScope(), 40), ScopeID: clean(s.GetScopeId(), 64),
			Mode: mode(s.GetMode()), SetUnix: s.GetSetUnix()})
	}
	for i, s := range r.GetSubjects() {
		if i == maxListLimit*2 {
			v.Truncated = true
			break
		}
		v.Subjects = append(v.Subjects, automationSubjectV{Kind: clean(s.GetKind(), 40), NodeID: clean(s.GetNodeId(), 64), NodeName: nm(nodeNames[s.GetNodeId()]),
			SubjectID: clean(s.GetSubjectId(), 64), Mode: mode(s.GetMode()), Source: clean(s.GetSource(), 40), AutoClosed: clean(s.GetAutoClosed(), 60),
			Hold: clean(s.GetHold(), 40), HoldSince: s.GetHoldSinceUnix(), HoldUntil: s.GetHoldUntilUnix(), ProposalID: clean(s.GetProposalId(), 64),
			HoldParams: insMap(s.GetHoldParams(), maxParamValue)})
	}
	return v
}
