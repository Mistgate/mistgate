//go:build !js

package proposalrpc

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	proposalv1 "github.com/mistgate/mistgate/gen/mistgate/proposal/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposaltest"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	nodeV4 = "203.0.113.7"
	nodeV6 = "2001:db8::7"
)

type env struct {
	t     *testing.T
	st    *store.Store
	s     *Service
	r     rpc
	now   time.Time
	steps int
	kicks int
	stepE error
	owner context.Context
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e := &env{t: t, st: st, now: time.Unix(1_800_000_000, 0).UTC()}
	e.s = New(Config{Store: st, Now: func() time.Time { return e.now },
		StepUp: func(context.Context) error { e.steps++; return e.stepE }, Kick: func() { e.kicks++ }})
	e.r = rpc{e.s}
	for _, a := range []struct{ id, name, role string }{{"adm_o", "Owen", store.RoleOwner}, {"adm_h", "Helen", store.RoleHelper}, {"adm_r", "Rita", store.RoleReadonly}} {
		if _, err := st.W.Exec(`INSERT INTO admin (id, display_name, role, user_handle, created_at) VALUES (?, ?, ?, ?, 1)`, a.id, a.name, a.role, []byte(a.id)); err != nil {
			t.Fatal(err)
		}
	}
	e.owner = auth.WithAdmin(ctx, store.Admin{ID: "adm_o", DisplayName: "Owen", Role: store.RoleOwner})
	// a node whose address is the thing that must never come out, an IPv6 entry for it, a VLESS and an AWG server on it
	if _, err := st.W.Exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_1', 'de1', ?, 'active', 1)`, nodeV4); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSettings(ctx, map[string]string{"node.nod_1.ipv6_entry": nodeV6}); err != nil {
		t.Fatal(err)
	}
	acc := st.Access()
	for _, p := range []struct{ id, protocol, name string }{{"prf_v", "vless", "VLESS"}, {"prf_a", "awg", "AWG"}} {
		if err := acc.CreateProfile(ctx, store.AccessProfile{ID: p.id, Protocol: p.protocol, Name: p.name, SettingsJSON: "{}", CreatedAt: e.now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []struct{ id, profile string }{{"inb_v", "prf_v"}, {"inb_a", "prf_a"}} {
		if err := acc.CreateInbound(ctx, store.AccessInbound{ID: in.id, ProfileID: in.profile, NodeID: "nod_1", Enabled: true, CreatedAt: e.now}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *env) as(id, role string) context.Context {
	return auth.WithAdmin(context.Background(), store.Admin{ID: id, Role: role})
}

func (e *env) propose(subject, to string) store.Proposal {
	e.t.Helper()
	p, _, err := e.st.InsertProposal(context.Background(), store.NewProposal{
		Kind: proposal.KindPortMove, NodeID: "nod_1", Subject: subject, Reason: "silent_port", Status: store.ProposalAwaiting,
		Change: store.ProposalChange{Field: "port", From: "8443", To: to, Args: map[string]string{"old_port_hours": "72"}},
		Facts:  []store.Fact{{Key: "people", Code: "people_on_refresh", Params: map[string]string{"devices": "3", "hours": "6"}}},
		Why:    []store.Evidence{{Source: "probe", Verdict: "nothing_arrives", By: "de1", At: e.now.Unix(), Count: 4}},
	}, e.now)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func code(err error) connect.Code { return connect.CodeOf(err) }

func (e *env) accept(ctx context.Context, id string) (*proposalv1.Proposal, error) {
	resp, err := e.r.AcceptProposal(ctx, connect.NewRequest(&proposalv1.AcceptProposalRequest{Id: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Proposal, nil
}

func (e *env) list(ctx context.Context, req *proposalv1.ListProposalsRequest) *proposalv1.ListProposalsResponse {
	e.t.Helper()
	resp, err := e.r.ListProposals(ctx, connect.NewRequest(req))
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.Msg
}

func (e *env) auditActions() []string {
	e.t.Helper()
	rows, err := e.st.R.Query(`SELECT action, params FROM audit ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, p string
		if err := rows.Scan(&a, &p); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, a+" "+p)
	}
	return out
}

// The list is what the screen needs: names, the change, the facts and the evidence; the owner's accept moves it to applying,
// once, wakes the executor and leaves an audit row with ids and codes only.
func TestListAndAccept(t *testing.T) {
	e := newEnv(t)
	p := e.propose("inb_v", "2087")
	got := e.list(e.as("adm_r", store.RoleReadonly), &proposalv1.ListProposalsRequest{})
	if got.Awaiting != 1 || len(got.Proposals) != 1 {
		t.Fatalf("list = %+v", got)
	}
	v := got.Proposals[0]
	if v.Id != p.ID || v.State != proposalv1.ProposalState_PROPOSAL_STATE_AWAITING || v.NodeName != "de1" || v.SubjectName != "VLESS" || v.Protocol != "vless" ||
		v.ChangeField != "port" || v.FromValue != "8443" || v.ToValue != "2087" || v.Reason != "silent_port" || len(v.Facts) != 1 || v.Facts[0].Code != "people_on_refresh" ||
		v.Facts[0].Params["hours"] != "6" || len(v.Why) != 1 || v.Why[0].Count != 4 || v.ByPanel || v.Revertible || v.CreatedUnix != e.now.Unix() {
		t.Fatalf("proposal = %+v", v)
	}

	e.now = e.now.Add(time.Minute)
	acc, err := e.accept(e.owner, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acc.State != proposalv1.ProposalState_PROPOSAL_STATE_APPLYING || acc.DecidedByName != "Owen" || acc.ByPanel || acc.DecidedUnix != e.now.Unix() || e.kicks != 1 {
		t.Fatalf("accepted = %+v, kicks %d", acc, e.kicks)
	}
	if _, err := e.accept(e.owner, p.ID); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second accept = %v, want FAILED_PRECONDITION", err)
	}
	if _, err := e.accept(e.owner, "prp_nothing"); code(err) != connect.CodeNotFound {
		t.Fatalf("unknown id = %v, want NOT_FOUND", err)
	}
	if _, err := e.accept(e.owner, ""); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty id = %v, want INVALID_ARGUMENT", err)
	}
	if e.kicks != 1 {
		t.Fatalf("a refused accept woke the executor: %d", e.kicks)
	}
	if a := e.auditActions(); len(a) != 1 || a[0] != `proposal.accept {"id":"`+p.ID+`","kind":"port_move"}` {
		t.Fatalf("audit = %v", a)
	}
	// the filters: open only, ids, node, kind
	e.propose("inb_a", "2088")
	if l := e.list(e.owner, &proposalv1.ListProposalsRequest{OpenOnly: true, NodeId: "nod_1", Kind: proposal.KindPortMove}); len(l.Proposals) != 2 || l.Awaiting != 1 {
		t.Fatalf("open list = %+v", l)
	}
	if l := e.list(e.owner, &proposalv1.ListProposalsRequest{Ids: []string{p.ID}}); len(l.Proposals) != 1 || l.Proposals[0].Id != p.ID {
		t.Fatalf("list by id = %+v", l)
	}
	if l := e.list(e.owner, &proposalv1.ListProposalsRequest{Kind: proposal.KindRelayLeg}); len(l.Proposals) != 0 {
		t.Fatalf("list of another kind = %+v", l)
	}
}

// Reject is "not now" for 24 hours; never also turns the kind off for this server; a decided proposal is FAILED_PRECONDITION.
func TestRejectAndNever(t *testing.T) {
	e := newEnv(t)
	a := e.propose("inb_v", "2087")
	resp, err := e.r.RejectProposal(e.owner, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: a.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if v := resp.Msg.Proposal; v.State != proposalv1.ProposalState_PROPOSAL_STATE_REJECTED || v.RetryAfterUnix != e.now.Add(store.ProposalRetryAfter).Unix() || v.DecidedByName != "Owen" {
		t.Fatalf("rejected = %+v", v)
	}
	if modes, _ := e.st.ListAutomationModes(context.Background(), ""); len(modes) != 0 {
		t.Fatalf("a plain \"not now\" wrote a mode: %+v", modes)
	}
	if _, err := e.r.RejectProposal(e.owner, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: a.ID})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("reject of a rejected one = %v", err)
	}
	// "never" on the rejected one writes the mode only; on an awaiting one it does both
	if _, err := e.r.RejectProposal(e.owner, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: a.ID, Never: true})); err != nil {
		t.Fatal(err)
	}
	b := e.propose("inb_a", "2088")
	if _, err := e.r.RejectProposal(e.owner, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: b.ID, Never: true})); err != nil {
		t.Fatal(err)
	}
	modes, _ := e.st.ListAutomationModes(context.Background(), proposal.KindPortMove)
	if len(modes) != 2 || modes[0].Scope != store.AutomationScopeServer || modes[0].Mode != store.AutomationOff || modes[0].SetBy != "adm_o" {
		t.Fatalf("modes = %+v", modes)
	}
	got := e.auditActions()
	if len(got) != 3 || !strings.Contains(got[2], `"never":true`) || !strings.Contains(got[0], `"never":false`) {
		t.Fatalf("audit = %v", got)
	}
}

// An applied proposal of a kind that can be undone is revertible; the revert is a new proposal that applies at once, once.
func TestRevert(t *testing.T) {
	e := newEnv(t)
	p := e.propose("inb_v", "2087")
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: p.ID})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("revert of an awaiting one = %v", err)
	}
	if _, err := e.st.AcceptProposal(context.Background(), p.ID, "", e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.FinishProposal(context.Background(), p.ID, store.ProposalApplied, "", nil, e.now); err != nil {
		t.Fatal(err)
	}
	if v := e.list(e.owner, &proposalv1.ListProposalsRequest{Ids: []string{p.ID}}).Proposals[0]; !v.Revertible || !v.ByPanel {
		t.Fatalf("applied = %+v, want revertible and done by the panel", v)
	}
	resp, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: p.ID}))
	if err != nil {
		t.Fatal(err)
	}
	rev := resp.Msg.Proposal
	if rev.State != proposalv1.ProposalState_PROPOSAL_STATE_APPLYING || rev.RevertsId != p.ID || rev.FromValue != "2087" || rev.ToValue != "8443" || e.kicks != 1 {
		t.Fatalf("revert = %+v, kicks %d", rev, e.kicks)
	}
	if v := e.list(e.owner, &proposalv1.ListProposalsRequest{Ids: []string{p.ID}}).Proposals[0]; v.Revertible {
		t.Fatal("an applied proposal that is already being undone is still revertible")
	}
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: p.ID})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second revert = %v", err)
	}
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: rev.Id})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("revert of a revert = %v", err)
	}
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: "prp_none"})); code(err) != connect.CodeNotFound {
		t.Fatalf("unknown = %v", err)
	}
	// a kind that cannot be undone
	r, _, err := e.st.InsertProposal(context.Background(), store.NewProposal{Kind: proposal.KindRealityTarget, NodeID: "nod_1", Subject: "inb_a", Reason: "target_failed",
		Status: store.ProposalApplying, Change: store.ProposalChange{Field: "target", From: "a", To: "b"}}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.st.FinishProposal(context.Background(), r.ID, store.ProposalApplied, "", nil, e.now)
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: r.ID})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("revert of a kind that cannot be undone = %v", err)
	}
	if a := e.auditActions(); len(a) != 1 || !strings.HasPrefix(a[0], "proposal.revert ") {
		t.Fatalf("audit = %v", a)
	}
}

// Whatever the role of the admin or the form of the token, the four decisions are the owner's in a session.
func TestOnlyTheOwnerInASessionDecides(t *testing.T) {
	e := newEnv(t)
	p := e.propose("inb_v", "2087")
	for name, ctx := range map[string]context.Context{
		"helper":   e.as("adm_h", store.RoleHelper),
		"readonly": e.as("adm_r", store.RoleReadonly),
		"token":    e.as("token:tok_1", store.RoleOwner),
		"mcp":      e.as("mcp:tok_1", store.RoleOwner),
		"nobody":   context.Background(),
	} {
		if _, err := e.accept(ctx, p.ID); code(err) != connect.CodePermissionDenied {
			t.Errorf("accept by %s = %v", name, err)
		}
		if _, err := e.r.RejectProposal(ctx, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: p.ID, Never: true})); code(err) != connect.CodePermissionDenied {
			t.Errorf("reject by %s = %v", name, err)
		}
		if _, err := e.r.RevertProposal(ctx, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: p.ID})); code(err) != connect.CodePermissionDenied {
			t.Errorf("revert by %s = %v", name, err)
		}
		if _, err := e.r.SetAutomationMode(ctx, connect.NewRequest(&proposalv1.SetAutomationModeRequest{Kind: proposal.KindPortMove, Scope: "panel", Mode: proposalv1.AutomationMode_AUTOMATION_MODE_OFF})); code(err) != connect.CodePermissionDenied {
			t.Errorf("set mode by %s = %v", name, err)
		}
	}
	if got, _ := e.st.GetProposal(context.Background(), p.ID); got.Status != store.ProposalAwaiting {
		t.Fatalf("a refused call changed the proposal: %+v", got)
	}
	if modes, _ := e.st.ListAutomationModes(context.Background(), ""); len(modes) != 0 || e.kicks != 0 || e.steps != 0 || len(e.auditActions()) != 0 {
		t.Fatalf("a refused call left modes %v, kicks %d, step-ups %d, audit %v", modes, e.kicks, e.steps, e.auditActions())
	}
	// the reads are open to every admin (and to a token: the policy of internal/panel/auth)
	for _, ctx := range []context.Context{e.as("adm_r", store.RoleReadonly), e.as("adm_h", store.RoleHelper), e.owner} {
		if l := e.list(ctx, &proposalv1.ListProposalsRequest{}); len(l.Proposals) != 1 {
			t.Fatalf("a read was refused: %+v", l)
		}
		if _, err := e.r.GetAutomation(ctx, connect.NewRequest(&proposalv1.GetAutomationRequest{})); err != nil {
			t.Fatal(err)
		}
	}
}

// Two windows accepting at once: exactly one wins, the other is FAILED_PRECONDITION, and the executor is woken once.
func TestTwoAcceptsOneWins(t *testing.T) {
	for range 10 {
		e := newEnv(t)
		p := e.propose("inb_v", "2087")
		const n = 6
		var wg sync.WaitGroup
		errs := make([]error, n)
		var mu sync.Mutex
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = e.accept(e.owner, p.ID)
			}()
		}
		wg.Wait()
		mu.Lock()
		wins := 0
		for _, err := range errs {
			switch {
			case err == nil:
				wins++
			case code(err) != connect.CodeFailedPrecondition:
				t.Errorf("loser: %v", err)
			}
		}
		mu.Unlock()
		if got, _ := e.st.GetProposal(context.Background(), p.ID); wins != 1 || got.Status != store.ProposalApplying || got.DecidedBy != "adm_o" {
			t.Fatalf("%d winners, row %+v", wins, got)
		}
	}
}

// The owner against the automaton (the problem went away in the same moment): one wins, the loser sees FAILED_PRECONDITION or
// the stale write is refused, and the row is in the state of the winner.
func TestAcceptAgainstStale(t *testing.T) {
	for range 20 {
		e := newEnv(t)
		p := e.propose("inb_v", "2087")
		var wg sync.WaitGroup
		var acceptErr, staleErr error
		wg.Add(2)
		go func() { defer wg.Done(); _, acceptErr = e.accept(e.owner, p.ID) }()
		go func() {
			defer wg.Done()
			_, staleErr = e.st.StaleProposal(context.Background(), p.ID, "resolved", nil, e.now)
		}()
		wg.Wait()
		got, _ := e.st.GetProposal(context.Background(), p.ID)
		switch {
		case acceptErr == nil && staleErr != nil && errors.Is(staleErr, store.ErrProposalState) && got.Status == store.ProposalApplying:
		case acceptErr != nil && code(acceptErr) == connect.CodeFailedPrecondition && staleErr == nil && got.Status == store.ProposalStale:
		default:
			t.Fatalf("accept %v, stale %v, row %s: not exactly one winner", acceptErr, staleErr, got.Status)
		}
	}
}

func (e *env) set(ctx context.Context, kind, scope, id string, mode proposalv1.AutomationMode) (*proposalv1.SetAutomationModeResponse, error) {
	resp, err := e.r.SetAutomationMode(ctx, connect.NewRequest(&proposalv1.SetAutomationModeRequest{Kind: kind, Scope: scope, ScopeId: id, Mode: mode}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// AUTO asks for a fresh step-up and writes nothing without it; every other change and a clear need the session only. AUTO is
// closed for a profile or a server whose protocol cannot have it (FAILED_PRECONDITION), but a node or the panel may be on AUTO
// (the closed servers there stay at suggest).
func TestSetAutomationMode(t *testing.T) {
	e := newEnv(t)
	const (
		off     = proposalv1.AutomationMode_AUTOMATION_MODE_OFF
		suggest = proposalv1.AutomationMode_AUTOMATION_MODE_SUGGEST
		auto    = proposalv1.AutomationMode_AUTOMATION_MODE_AUTO
		clear   = proposalv1.AutomationMode_AUTOMATION_MODE_UNSPECIFIED
	)
	kind := proposal.KindPortMove
	for _, m := range []proposalv1.AutomationMode{off, suggest, clear} {
		if _, err := e.set(e.owner, kind, "node", "nod_1", m); err != nil {
			t.Fatalf("mode %v: %v", m, err)
		}
	}
	if e.steps != 0 {
		t.Fatalf("a mode other than AUTO asked for a step-up %d times", e.steps)
	}
	e.stepE = connect.NewError(connect.CodePermissionDenied, errors.New("step-up required"))
	if _, err := e.set(e.owner, kind, "node", "nod_1", auto); code(err) != connect.CodePermissionDenied {
		t.Fatalf("AUTO without a step-up = %v", err)
	}
	if modes, _ := e.st.ListAutomationModes(context.Background(), ""); len(modes) != 0 {
		t.Fatalf("AUTO without a step-up wrote %+v", modes)
	}
	e.stepE = nil
	resp, err := e.set(e.owner, kind, "server", "inb_v", auto)
	if err != nil || len(resp.Settings) != 1 || resp.Settings[0].Mode != proposalv1.AutomationMode_AUTOMATION_MODE_AUTO || resp.Settings[0].SetByName != "Owen" ||
		resp.Settings[0].ScopeId != "inb_v" || e.steps != 2 {
		t.Fatalf("AUTO = %+v, %v, step-ups %d", resp, err, e.steps)
	}
	// closed protocols
	for _, tc := range [][2]string{{"server", "inb_a"}, {"profile", "prf_a"}} {
		if _, err := e.set(e.owner, kind, tc[0], tc[1], auto); code(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "amnezia_keys") {
			t.Errorf("AUTO on %s %s = %v, want FAILED_PRECONDITION naming the reason", tc[0], tc[1], err)
		}
		if _, err := e.set(e.owner, kind, tc[0], tc[1], suggest); err != nil {
			t.Errorf("suggest on %s %s = %v", tc[0], tc[1], err)
		}
	}
	for _, tc := range [][2]string{{"node", "nod_1"}, {"panel", ""}} {
		if _, err := e.set(e.owner, kind, tc[0], tc[1], auto); err != nil {
			t.Errorf("AUTO on %s = %v", tc[0], err)
		}
	}
	// refusals
	for name, tc := range map[string]struct{ kind, scope, id string }{
		"unknown kind":       {"nothing", "panel", ""},
		"unknown level":      {kind, "world", "x"},
		"panel with an id":   {kind, "panel", "x"},
		"node without an id": {kind, "node", ""},
		"an id too long":     {kind, "node", strings.Repeat("n", 100)},
	} {
		if _, err := e.set(e.owner, tc.kind, tc.scope, tc.id, suggest); code(err) != connect.CodeInvalidArgument {
			t.Errorf("%s = %v, want INVALID_ARGUMENT", name, err)
		}
	}
	for _, tc := range [][2]string{{"node", "nod_gone"}, {"profile", "prf_gone"}, {"server", "inb_gone"}} {
		if _, err := e.set(e.owner, kind, tc[0], tc[1], suggest); code(err) != connect.CodeNotFound {
			t.Errorf("%s %s = %v, want NOT_FOUND", tc[0], tc[1], err)
		}
	}
	// a level whose object is gone can still be cleared
	if err := e.st.SetAutomationMode(context.Background(), kind, "server", "inb_gone", "off", "adm_o", e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.set(e.owner, kind, "server", "inb_gone", clear); err != nil {
		t.Errorf("clearing a level of a gone server = %v", err)
	}
	got := e.auditActions()
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "automation.mode_set ") || !strings.Contains(got[len(got)-1], `"mode":""`) {
		t.Fatalf("audit = %v", got)
	}
}

// GetAutomation for a node: its servers with the mode in force and where it comes from, where AUTO is closed, and why the panel
// holds back; the lines set that reach the node.
func TestGetAutomationOfANode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	kind := proposal.KindPortMove
	for _, m := range []struct{ scope, id, mode string }{{"panel", "", "auto"}, {"server", "inb_v", "off"}, {"node", "nod_other", "off"}, {"profile", "prf_other", "off"}} {
		if err := e.st.SetAutomationMode(ctx, kind, m.scope, m.id, m.mode, "adm_o", e.now); err != nil {
			t.Fatal(err)
		}
	}
	// what the executor and the automaton have written: a hold for the AWG server
	if err := e.st.SetSettings(ctx, map[string]string{proposal.StatusKey(kind): `{"inb_a":{"node":"nod_1","hold":"not_eligible","since":1799999000,"proposal_id":"prp_x"}}`}); err != nil {
		t.Fatal(err)
	}
	resp, err := e.r.GetAutomation(e.as("adm_r", store.RoleReadonly), connect.NewRequest(&proposalv1.GetAutomationRequest{NodeId: "nod_1", Kind: kind}))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*proposalv1.AutomationSubject{}
	for _, s := range resp.Msg.Subjects {
		by[s.SubjectId] = s
	}
	v, a := by["inb_v"], by["inb_a"]
	if len(by) != 2 || v == nil || a == nil {
		t.Fatalf("subjects = %+v", resp.Msg.Subjects)
	}
	if v.Mode != proposalv1.AutomationMode_AUTOMATION_MODE_OFF || v.Source != "server" || v.AutoClosed != "" || v.Hold != "" {
		t.Errorf("vless server = %+v", v)
	}
	if a.Mode != proposalv1.AutomationMode_AUTOMATION_MODE_AUTO || a.Source != "panel" || a.AutoClosed != "amnezia_keys" || a.Hold != "not_eligible" ||
		a.HoldSinceUnix != 1799999000 || a.ProposalId != "prp_x" || a.NodeId != "nod_1" {
		t.Errorf("awg server = %+v", a)
	}
	var lines []string
	for _, s := range resp.Msg.Settings {
		lines = append(lines, s.Scope+":"+s.ScopeId)
	}
	if strings.Join(lines, " ") != "panel: server:inb_v" {
		t.Errorf("settings = %v, want the panel's and the server's, not the lines of other nodes", lines)
	}
	// without a status the closed server is still not eligible while the mode is auto
	if err := e.st.SetSettings(ctx, map[string]string{proposal.StatusKey(kind): `{}`}); err != nil {
		t.Fatal(err)
	}
	resp, _ = e.r.GetAutomation(e.owner, connect.NewRequest(&proposalv1.GetAutomationRequest{NodeId: "nod_1", Kind: kind}))
	for _, s := range resp.Msg.Subjects {
		if s.SubjectId == "inb_a" && s.Hold != "not_eligible" {
			t.Errorf("a closed server in mode auto has hold %q", s.Hold)
		}
	}
	// every line for the panel view, and the three kinds when none is asked for
	resp, err = e.r.GetAutomation(e.owner, connect.NewRequest(&proposalv1.GetAutomationRequest{}))
	if err != nil || len(resp.Msg.Settings) != 4 {
		t.Fatalf("panel view = %+v, %v", resp, err)
	}
	if _, err := e.r.GetAutomation(e.owner, connect.NewRequest(&proposalv1.GetAutomationRequest{Kind: "nothing"})); code(err) != connect.CodeInvalidArgument {
		t.Errorf("unknown kind = %v", err)
	}
}

// Nothing the API says, writes to the audit or sends to the feed carries the address of a node (IPv4 or IPv6): the list, the
// automation view, the audit rows of every decision, and the events of a whole life of a proposal, through Run and Execute.
func TestNoAddressInTheAPIOrTheEventsOrTheAudit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	mo := protojson.MarshalOptions{EmitUnpopulated: true}
	var seen []string
	check := func(what string, text string) {
		t.Helper()
		seen = append(seen, text)
		for _, bad := range []string{nodeV4, nodeV6, "ipv6_entry", "203.0.113", "2001:db8"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s carries %q: %s", what, bad, text)
			}
		}
	}

	// a proposal of a real kind through its whole life: Run makes it, the owner accepts, Execute ends it
	world := proposaltest.NewWorld("8443")
	world.AlwaysConfirm()
	appliers := map[string]proposal.Applier{proposal.KindPortMove: world.Applier()}
	subject := proposal.Subject{NodeID: "nod_1", ProfileID: "prf_v", InboundID: "inb_v", Protocol: "vless", Subject: "inb_v", Reason: "silent_port", Problem: true,
		Change: &store.ProposalChange{Field: "port", From: "8443", To: "2087"}, Facts: []store.Fact{{Key: "people", Code: "people_on_refresh", Params: map[string]string{"devices": "3"}}},
		Why: []store.Evidence{{Source: "probe", Verdict: "nothing_arrives", By: "de1"}}}
	if err := proposal.Run(ctx, e.st, proposal.KindPortMove, []proposal.Subject{subject}, nil, e.now); err != nil {
		t.Fatal(err)
	}
	open, _ := e.st.OpenProposals(ctx, proposal.KindPortMove)
	if len(open) != 1 {
		t.Fatalf("open = %+v", open)
	}
	if _, err := e.accept(e.owner, open[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := proposal.Execute(ctx, e.st, appliers, nil, e.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.RevertProposal(e.owner, connect.NewRequest(&proposalv1.RevertProposalRequest{Id: open[0].ID})); err != nil {
		t.Fatal(err)
	}
	if err := proposal.Execute(ctx, e.st, appliers, nil, e.now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.RejectProposal(e.owner, connect.NewRequest(&proposalv1.RejectProposalRequest{Id: e.propose("inb_a", "2088").ID, Never: true})); err != nil {
		t.Fatal(err)
	}

	list, err := e.r.ListProposals(e.owner, connect.NewRequest(&proposalv1.ListProposalsRequest{}))
	if err != nil || len(list.Msg.Proposals) != 3 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	check("ListProposals", mo.Format(list.Msg))
	for _, nodeID := range []string{"", "nod_1"} {
		auto, err := e.r.GetAutomation(e.owner, connect.NewRequest(&proposalv1.GetAutomationRequest{NodeId: nodeID}))
		if err != nil {
			t.Fatal(err)
		}
		check("GetAutomation", mo.Format(auto.Msg))
	}
	check("audit", strings.Join(e.auditActions(), "\n"))
	rows, err := e.st.R.Query(`SELECT code, coalesce(node_id, ''), coalesce(inbound_id, ''), params_json FROM event WHERE source = 'panel'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	events := 0
	for rows.Next() {
		var c, n, i, p string
		if err := rows.Scan(&c, &n, &i, &p); err != nil {
			t.Fatal(err)
		}
		events++
		check("event "+c, c+" "+n+" "+i+" "+p)
	}
	if events < 3 { // created, applied, applied (the revert)
		t.Fatalf("%d events, want at least the created and two applied ones", events)
	}
	if len(seen) < 5 {
		t.Fatal("the leak test looked at too little")
	}
	// the message that carries the value of a port is the only way a value gets out, and only for a kind whose values are public
	for _, p := range list.Msg.Proposals {
		if p.Kind == proposal.KindRealityTarget && (p.FromValue != "" || p.ToValue != "") {
			t.Errorf("a REALITY target is in the API: %+v", p)
		}
	}
	// protobuf round trip: nothing the response holds survives as an unknown field either
	b, _ := proto.Marshal(list.Msg)
	if strings.Contains(string(b), nodeV4) {
		t.Error("the wire form carries the address")
	}
}

// The values of a kind whose values are not public (the REALITY target) are not in the API, however the row holds them.
func TestNonPublicValuesStayOutOfTheAPI(t *testing.T) {
	e := newEnv(t)
	p, _, err := e.st.InsertProposal(context.Background(), store.NewProposal{Kind: proposal.KindRealityTarget, NodeID: "nod_1", Subject: "inb_v", Reason: "target_failed",
		Status: store.ProposalAwaiting, Change: store.ProposalChange{Field: "reality_target", From: "old.example.com:443", To: "new.example.com:443"}}, e.now)
	if err != nil {
		t.Fatal(err)
	}
	v := e.list(e.owner, &proposalv1.ListProposalsRequest{Ids: []string{p.ID}}).Proposals[0]
	if v.FromValue != "" || v.ToValue != "" || v.ChangeField != "reality_target" || v.Kind != proposal.KindRealityTarget {
		t.Fatalf("proposal = %+v", v)
	}
}
