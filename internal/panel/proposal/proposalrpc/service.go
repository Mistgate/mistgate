// Package proposalrpc is the ProposalService (proto/mistgate/proposal/v1): what the owner sees and decides about the panel's
// proposals, and the modes of automation. It carries nothing out: Accept only moves a proposal from awaiting to applying and
// wakes the executor (internal/panel/app), which is the one that makes the change. The roles that serve the admin API plug the
// handler in with app.Config.ProposalAPI; the Workers that do not (link, public) never link it.
//
// Who may call what is the table of internal/panel/auth (policy_proposal.go): the two reads are any admin's and open to API
// tokens; accepting, rejecting, reverting and setting a mode are the owner's, signed in, and every handler refuses a token,
// the assistant and a scheduled task again (auth.OwnerSession). Choosing AUTO also needs a fresh step-up. No address of a
// server is in a value of this API, in an audit row or in a log line: a proposal has none (store.ErrProposalAddress).
package proposalrpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	proposalv1 "github.com/mistgate/mistgate/gen/mistgate/proposal/v1"
	"github.com/mistgate/mistgate/gen/mistgate/proposal/v1/proposalv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Config configures Service. Store and StepUp are required; the rest has defaults.
type Config struct {
	Store  *store.Store
	StepUp func(context.Context) error // a fresh step-up, asked for to choose AUTO
	Kick   func()                      // wakes the executor after an accept or a revert (the VPS loop); nil = nothing waits
	Log    *slog.Logger
	Now    func() time.Time
}

// Service implements ProposalService.
type Service struct{ cfg Config }

// New is a Service; it fills the defaults of cfg.
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Kick == nil {
		cfg.Kick = func() {}
	}
	return &Service{cfg: cfg}
}

// Handler is app.Config.ProposalAPI: the ProposalService over st, asking a.RequireStepUp for AUTO and calling kick after an
// accept or a revert.
func Handler(st *store.Store, a *auth.Service, kick func()) (string, http.Handler) {
	return New(Config{Store: st, StepUp: a.RequireStepUp, Kick: kick}).Handler()
}

// Handler is the Connect path and handler of the service.
func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return proposalv1connect.NewProposalServiceHandler(rpc{s}, append([]connect.HandlerOption{connect.WithReadMaxBytes(16 << 10)}, opts...)...)
}

type rpc struct{ s *Service }

const maxIDLen = 64

func fail(code connect.Code, msg string) error { return connect.NewError(code, errors.New(msg)) }

var errInternal = fail(connect.CodeInternal, "internal error")

func (s *Service) internal(op string, code string, err error) error {
	s.cfg.Log.Error("proposals: "+op, "code", code, "err", err)
	return errInternal
}

// decision maps what the store says about a decision that did not happen: an unknown proposal, one that is no longer in the
// state the decision needs (another window or the panel decided first), or an open proposal of the same object.
func (s *Service) decision(op, code string, err error) error {
	var state *store.ProposalStateError
	switch {
	case errors.Is(err, store.ErrNotFound):
		return fail(connect.CodeNotFound, "no such proposal")
	case errors.As(err, &state):
		return fail(connect.CodeFailedPrecondition, "the proposal is not in a state that allows this: it is "+state.Status)
	case errors.Is(err, store.ErrProposalOpen):
		return fail(connect.CodeFailedPrecondition, "another proposal of this object is open")
	}
	return s.internal(op, code, err)
}

func checkID(id string) error {
	if id == "" || len(id) > maxIDLen {
		return fail(connect.CodeInvalidArgument, "a proposal id is required")
	}
	return nil
}

// audit writes one row; the params are ids and codes, never a value that could hold an address.
func (s *Service) audit(ctx context.Context, admin store.Admin, action string, params map[string]any) {
	b, _ := json.Marshal(params)
	if err := s.cfg.Store.Audit(ctx, s.cfg.Now(), store.AuditEntry{Actor: admin.ID, Action: action, Params: string(b), Result: "ok"}); err != nil {
		s.cfg.Log.Warn("proposals: audit", "code", "proposal_audit_failed", "action", action, "err", err)
	}
}

func (r rpc) ListProposals(ctx context.Context, req *connect.Request[proposalv1.ListProposalsRequest]) (*connect.Response[proposalv1.ListProposalsResponse], error) {
	s, m := r.s, req.Msg
	if len(m.Ids) > 200 || len(m.NodeId) > maxIDLen || len(m.Kind) > maxIDLen {
		return nil, fail(connect.CodeInvalidArgument, "too many ids or a name that is too long")
	}
	list, err := s.cfg.Store.ListProposals(ctx, store.ProposalFilter{NodeID: m.NodeId, Kind: m.Kind, OpenOnly: m.OpenOnly, IDs: m.Ids, Limit: int(m.Limit)})
	if err != nil {
		return nil, s.internal("list", "proposal_list_failed", err)
	}
	awaiting, err := s.cfg.Store.CountAwaitingProposals(ctx)
	if err != nil {
		return nil, s.internal("count awaiting", "proposal_count_failed", err)
	}
	out, err := s.view(ctx, list)
	if err != nil {
		return nil, s.internal("list", "proposal_list_failed", err)
	}
	return connect.NewResponse(&proposalv1.ListProposalsResponse{Proposals: out, Awaiting: uint32(awaiting), NowUnix: s.cfg.Now().Unix()}), nil
}

func (r rpc) AcceptProposal(ctx context.Context, req *connect.Request[proposalv1.AcceptProposalRequest]) (*connect.Response[proposalv1.AcceptProposalResponse], error) {
	admin, err := auth.OwnerSession(ctx)
	if err != nil {
		return nil, err
	}
	s, id := r.s, req.Msg.Id
	if err := checkID(id); err != nil {
		return nil, err
	}
	p, err := s.cfg.Store.AcceptProposal(ctx, id, admin.ID, s.cfg.Now())
	if err != nil {
		return nil, s.decision("accept", "proposal_accept_failed", err)
	}
	s.cfg.Kick()
	s.audit(ctx, admin, "proposal.accept", map[string]any{"id": p.ID, "kind": p.Kind})
	one, err := s.viewOne(ctx, p)
	if err != nil {
		return nil, s.internal("accept", "proposal_view_failed", err)
	}
	return connect.NewResponse(&proposalv1.AcceptProposalResponse{Proposal: one}), nil
}

func (r rpc) RejectProposal(ctx context.Context, req *connect.Request[proposalv1.RejectProposalRequest]) (*connect.Response[proposalv1.RejectProposalResponse], error) {
	admin, err := auth.OwnerSession(ctx)
	if err != nil {
		return nil, err
	}
	s, id, never := r.s, req.Msg.Id, req.Msg.Never
	if err := checkID(id); err != nil {
		return nil, err
	}
	p, err := s.cfg.Store.RejectProposal(ctx, id, admin.ID, never, s.cfg.Now())
	if err != nil {
		return nil, s.decision("reject", "proposal_reject_failed", err)
	}
	s.audit(ctx, admin, "proposal.reject", map[string]any{"id": p.ID, "kind": p.Kind, "never": never})
	one, err := s.viewOne(ctx, p)
	if err != nil {
		return nil, s.internal("reject", "proposal_view_failed", err)
	}
	return connect.NewResponse(&proposalv1.RejectProposalResponse{Proposal: one}), nil
}

func (r rpc) RevertProposal(ctx context.Context, req *connect.Request[proposalv1.RevertProposalRequest]) (*connect.Response[proposalv1.RevertProposalResponse], error) {
	admin, err := auth.OwnerSession(ctx)
	if err != nil {
		return nil, err
	}
	s, id := r.s, req.Msg.Id
	if err := checkID(id); err != nil {
		return nil, err
	}
	orig, err := s.cfg.Store.GetProposal(ctx, id)
	if err != nil {
		return nil, s.decision("revert", "proposal_revert_failed", err)
	}
	if !proposal.Kinds[orig.Kind].Revertible || orig.Reverts != "" {
		return nil, fail(connect.CodeFailedPrecondition, "this proposal cannot be reverted")
	}
	p, err := s.cfg.Store.RevertProposal(ctx, id, admin.ID, s.cfg.Now())
	if err != nil {
		return nil, s.decision("revert", "proposal_revert_failed", err)
	}
	s.cfg.Kick()
	s.audit(ctx, admin, "proposal.revert", map[string]any{"id": orig.ID, "kind": orig.Kind, "revert_id": p.ID})
	one, err := s.viewOne(ctx, p)
	if err != nil {
		return nil, s.internal("revert", "proposal_view_failed", err)
	}
	return connect.NewResponse(&proposalv1.RevertProposalResponse{Proposal: one}), nil
}

// view is the API shape of proposals, with the names the screen needs, read in a few queries for the whole list.
func (s *Service) view(ctx context.Context, list []store.Proposal) ([]*proposalv1.Proposal, error) {
	if len(list) == 0 {
		return nil, nil
	}
	st := s.cfg.Store
	nodes, err := st.Nodes(ctx, true)
	if err != nil {
		return nil, err
	}
	nodeName := make(map[string]string, len(nodes))
	for _, n := range nodes {
		nodeName[n.ID] = n.Name
	}
	var inbounds, ids []string
	for _, p := range list {
		if p.Kind != proposal.KindRelayLeg {
			inbounds = append(inbounds, p.Subject)
		}
		if p.Status == store.ProposalApplied {
			ids = append(ids, p.ID)
		}
	}
	briefs, err := st.InboundBriefs(ctx, inbounds)
	if err != nil {
		return nil, err
	}
	reverted, err := st.RevertedProposals(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*proposalv1.Proposal, len(list))
	for i, p := range list {
		out[i] = toProto(p, nodeName[p.NodeID], briefs[p.Subject], reverted[p.ID])
	}
	return out, nil
}

func (s *Service) viewOne(ctx context.Context, p store.Proposal) (*proposalv1.Proposal, error) {
	l, err := s.view(ctx, []store.Proposal{p})
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

func unixOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

var states = map[string]proposalv1.ProposalState{
	store.ProposalAwaiting: proposalv1.ProposalState_PROPOSAL_STATE_AWAITING,
	store.ProposalApplying: proposalv1.ProposalState_PROPOSAL_STATE_APPLYING,
	store.ProposalApplied:  proposalv1.ProposalState_PROPOSAL_STATE_APPLIED,
	store.ProposalRejected: proposalv1.ProposalState_PROPOSAL_STATE_REJECTED,
	store.ProposalStale:    proposalv1.ProposalState_PROPOSAL_STATE_STALE,
	store.ProposalFailed:   proposalv1.ProposalState_PROPOSAL_STATE_FAILED,
}

// toProto is the API shape of one proposal. The values of the change are given only for a kind whose values are public (a
// port); the name of a REALITY target stays in the row.
func toProto(p store.Proposal, nodeName string, brief store.InboundBrief, reverted bool) *proposalv1.Proposal {
	info := proposal.Kinds[p.Kind]
	out := &proposalv1.Proposal{
		Id: p.ID, Kind: p.Kind, State: states[p.Status], NodeId: p.NodeID, NodeName: nodeName,
		SubjectId: p.Subject, SubjectName: brief.ProfileName, Protocol: brief.Protocol, Reason: p.Reason,
		ChangeField: p.Change.Field,
		ByPanel:     p.DecidedBy == "" && !p.DecidedAt.IsZero(), DecidedByName: p.DecidedByName,
		CreatedUnix: p.CreatedAt.Unix(), DecidedUnix: unixOf(p.DecidedAt), AppliedUnix: unixOf(p.AppliedAt),
		OutcomeCode: p.OutcomeCode, OutcomeParams: p.OutcomeParams, RetryAfterUnix: unixOf(p.RetryAfter), RevertsId: p.Reverts,
		Revertible: info.Revertible && p.Status == store.ProposalApplied && p.Reverts == "" && !reverted,
	}
	if info.PublicValues {
		out.FromValue, out.ToValue = p.Change.From, p.Change.To
	}
	for _, f := range p.Facts {
		out.Facts = append(out.Facts, &adminv1.ApprovalFact{Key: f.Key, Value: f.Value, Untrusted: f.Untrusted, Code: f.Code, Params: f.Params, UntrustedParams: f.UntrustedParams})
	}
	for _, e := range p.Why {
		out.Why = append(out.Why, &proposalv1.Evidence{Source: e.Source, Verdict: e.Verdict, By: e.By, AtUnix: e.At, Count: e.Count, Params: e.Params})
	}
	return out
}
