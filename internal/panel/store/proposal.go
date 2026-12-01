package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Queries of the proposals of the panel (tables: migration 00163). A proposal is a change the panel wants to make, kept with the
// evidence and what happens to people. Every state change is a write that compares the status (a write guarded by
// "WHERE id = ? AND status = <from>", its outcome from RowsAffected, a SELECT of the row in the same batch), so two windows,
// the owner and the panel, or two processes cannot both win; the loser gets *ProposalStateError with the status found.
//
//	awaiting -> applying   AcceptProposal: the owner, or the panel itself in mode auto (decided_by "")
//	awaiting -> rejected   RejectProposal (retry_after = now + ProposalRetryAfter; never also writes the server's mode off)
//	awaiting -> stale      StaleProposal: the problem went away, the mode was turned off, another change replaced it
//	applying -> applied | failed | stale   FinishProposal: only the executor
//
// A new proposal is InsertProposal; one revert of an applied one is RevertProposal. The partial unique index proposal_open lets
// one proposal per kind and subject be open (awaiting or applying).

// Proposal statuses, the values of proposal.status.
const (
	ProposalAwaiting = "awaiting"
	ProposalApplying = "applying"
	ProposalApplied  = "applied"
	ProposalRejected = "rejected"
	ProposalStale    = "stale"
	ProposalFailed   = "failed"
)

// ProposalRetryAfter is how long "not now" keeps the panel from proposing the same thing again.
const ProposalRetryAfter = 24 * time.Hour

var (
	// ErrProposalState: the proposal is not in a state the call needs. The error is a *ProposalStateError that carries the
	// status found (errors.As); errors.Is(err, ErrProposalState) is true for it.
	ErrProposalState = errors.New("store: proposal is in another state")
	// ErrProposalOpen: a proposal of this kind and subject is already open (awaiting or applying), and the call may not replace
	// it. InsertProposal returns the open one with it.
	ErrProposalOpen = errors.New("store: an open proposal of this kind and subject exists")
	// ErrProposalSnoozed: the owner said "not now" and retry_after has not passed.
	ErrProposalSnoozed = errors.New("store: the owner postponed this proposal")
	// ErrProposalAddress: a value of the proposal parses as an IP address, a prefix or an address with a port. No address of a
	// server may reach this table, and so none reaches an API, an event, a message or a log.
	ErrProposalAddress = errors.New("store: a proposal must not carry an IP address")
)

// ProposalStateError is ErrProposalState with the status that was found.
type ProposalStateError struct{ Status string }

func (e *ProposalStateError) Error() string        { return "store: proposal is " + e.Status }
func (e *ProposalStateError) Is(target error) bool { return target == ErrProposalState }

// ProposalChange is what the proposal does. Immutable after it is made. From and To are strings ("8443"); Args carries what
// the applying needs besides them (for a port: the hours the old port is kept).
type ProposalChange struct {
	Field string            `json:"field"`
	From  string            `json:"from"`
	To    string            `json:"to"`
	Args  map[string]string `json:"args,omitempty"`
}

// Fact is one line of "what happens to people", in the shape of the API's ApprovalFact: a code the screen words itself with its
// params. Frozen when the proposal is made.
type Fact struct {
	Key             string            `json:"key"`
	Value           string            `json:"value,omitempty"`
	Untrusted       bool              `json:"untrusted,omitempty"`
	Code            string            `json:"code,omitempty"`
	Params          map[string]string `json:"params,omitempty"`
	UntrustedParams []string          `json:"untrusted_params,omitempty"`
}

// Evidence is one piece of the proof, as it was when the proposal was made.
type Evidence struct {
	Source  string            `json:"source"`
	Verdict string            `json:"verdict"`
	By      string            `json:"by,omitempty"`
	At      int64             `json:"at,omitempty"` // Unix seconds
	Count   uint32            `json:"count,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// Proposal is one proposal row with the name of whoever decided it.
type Proposal struct {
	ID, Kind, NodeID, Subject, Reason, Status string
	Change                                    ProposalChange
	Facts                                     []Fact
	Why                                       []Evidence
	CreatedAt                                 time.Time
	DecidedBy, DecidedByName                  string    // "" = the panel decided (mode auto), or nobody yet
	DecidedAt                                 time.Time // accepted or rejected; for applying also the start of the apply
	RetryAfter                                time.Time // rejected: no new proposal of this kind and subject before
	AppliedAt                                 time.Time // when it ended (applied, failed or stale from the executor or the automaton)
	OutcomeCode                               string
	OutcomeParams                             map[string]string
	Reverts                                   string // the proposal this one undoes
}

// Open reports whether the proposal is awaiting or applying.
func (p Proposal) Open() bool { return p.Status == ProposalAwaiting || p.Status == ProposalApplying }

// NewProposal is what InsertProposal needs. Status is ProposalAwaiting (mode suggest) or ProposalApplying (mode auto, or the
// owner's revert); DecidedBy is then the admin, or "" for the panel.
type NewProposal struct {
	Kind, NodeID, Subject, Reason string
	Status                        string
	DecidedBy                     string
	Change                        ProposalChange
	Facts                         []Fact
	Why                           []Evidence
}

const proposalColumns = `p.id, p.kind, p.node_id, p.subject, p.reason, p.status, p.change_json, p.facts_json, p.why_json, p.created_at,
	p.decided_by, COALESCE(a.display_name, '') AS decided_by_name, p.decided_at, p.retry_after, p.applied_at,
	p.outcome_code, p.outcome_params, p.reverts`

const proposalFrom = ` FROM proposal p LEFT JOIN admin a ON a.id = p.decided_by `

func scanProposal(r rowScanner) (Proposal, error) {
	var p Proposal
	var change, facts, why, outcome string
	var created, decided, retry, applied int64
	err := r.Scan(&p.ID, &p.Kind, &p.NodeID, &p.Subject, &p.Reason, &p.Status, &change, &facts, &why, &created,
		&p.DecidedBy, &p.DecidedByName, &decided, &retry, &applied, &p.OutcomeCode, &outcome, &p.Reverts)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	for _, f := range []struct {
		name, text string
		into       any
	}{{"change", change, &p.Change}, {"facts", facts, &p.Facts}, {"why", why, &p.Why}, {"outcome", outcome, &p.OutcomeParams}} {
		if err := json.Unmarshal([]byte(f.text), f.into); err != nil {
			return p, fmt.Errorf("store: proposal %s: %s: %w", p.ID, f.name, err)
		}
	}
	p.CreatedAt = fromUnix(created)
	p.DecidedAt, p.RetryAfter, p.AppliedAt = unixTime(decided), unixTime(retry), unixTime(applied)
	return p, nil
}

// unixTime is fromUnix with 0 as the zero time.
func unixTime(s int64) time.Time {
	if s == 0 {
		return time.Time{}
	}
	return fromUnix(s)
}

func scanProposalRow(values []any, p *Proposal) error {
	got, err := scanProposal(batchRow(values))
	if err == nil {
		*p = got
	}
	return err
}

// addressLike reports whether v parses as an IP address, a prefix, or an address with a port (also in brackets).
func addressLike(v string) bool {
	v = strings.TrimSpace(v)
	if _, err := netip.ParseAddr(v); err == nil {
		return true
	}
	if _, err := netip.ParsePrefix(v); err == nil {
		return true
	}
	if _, err := netip.ParseAddrPort(v); err == nil {
		return true
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		return addressLike(v[1 : len(v)-1])
	}
	return false
}

// checkNoAddress is ErrProposalAddress, naming the field, for the first value of the text fields that looks like an address.
func checkNoAddress(c ProposalChange, facts []Fact, why []Evidence, outcome map[string]string) error {
	bad := func(where, v string) error {
		if addressLike(v) {
			return fmt.Errorf("%w (%s)", ErrProposalAddress, where)
		}
		return nil
	}
	values := func(where string, m map[string]string) error {
		for k, v := range m {
			if err := bad(where+"."+k, v); err != nil {
				return err
			}
		}
		return nil
	}
	for _, f := range []struct{ where, v string }{{"change.field", c.Field}, {"change.from", c.From}, {"change.to", c.To}} {
		if err := bad(f.where, f.v); err != nil {
			return err
		}
	}
	if err := values("change.args", c.Args); err != nil {
		return err
	}
	for i, f := range facts {
		for _, v := range []struct{ where, v string }{{"key", f.Key}, {"value", f.Value}, {"code", f.Code}} {
			if err := bad(fmt.Sprintf("facts[%d].%s", i, v.where), v.v); err != nil {
				return err
			}
		}
		if err := values(fmt.Sprintf("facts[%d].params", i), f.Params); err != nil {
			return err
		}
	}
	for i, e := range why {
		for _, v := range []struct{ where, v string }{{"source", e.Source}, {"verdict", e.Verdict}, {"by", e.By}} {
			if err := bad(fmt.Sprintf("why[%d].%s", i, v.where), v.v); err != nil {
				return err
			}
		}
		if err := values(fmt.Sprintf("why[%d].params", i), e.Params); err != nil {
			return err
		}
	}
	return values("outcome", outcome)
}

// sameChange reports whether two changes are the same change (the same JSON, maps are written in key order).
func sameChange(a, b ProposalChange) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func jsonOrEmpty[T any](v T, empty string) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if s := string(b); s != "null" {
		return s, nil
	}
	return empty, nil
}

// InsertProposal makes a proposal, once per kind and subject:
//   - nothing is open: it is inserted (unless the owner said "not now" and retry_after is ahead: ErrProposalSnoozed), created is true;
//   - the open one is awaiting with the same change and np is awaiting too: nothing is written, the open one is returned
//     (created false): what was shown to the owner stays as it was;
//   - the open one is awaiting with another change: it becomes stale (replaced), the new one is inserted, in one batch;
//   - the open one is applying, or awaiting with the same change while np is applying: ErrProposalOpen with the open one.
//
// Any value of the change, the facts or the evidence that parses as an IP address, a prefix or an address with a port is
// ErrProposalAddress.
func (s *Store) InsertProposal(ctx context.Context, np NewProposal, now time.Time) (p Proposal, created bool, err error) {
	if np.Kind == "" || np.NodeID == "" || np.Subject == "" || np.Reason == "" {
		return Proposal{}, false, errors.New("store: a proposal needs a kind, a node, a subject and a reason")
	}
	if np.Status != ProposalAwaiting && np.Status != ProposalApplying {
		return Proposal{}, false, fmt.Errorf("store: a new proposal is awaiting or applying, not %q", np.Status)
	}
	if np.Change.Field == "" {
		return Proposal{}, false, errors.New("store: a proposal changes a field")
	}
	if err := checkNoAddress(np.Change, np.Facts, np.Why, nil); err != nil {
		return Proposal{}, false, err
	}
	return s.insertProposal(ctx, np, "", now)
}

func (s *Store) insertProposal(ctx context.Context, np NewProposal, reverts string, now time.Time) (Proposal, bool, error) {
	changeJSON, err := json.Marshal(np.Change)
	if err != nil {
		return Proposal{}, false, err
	}
	factsJSON, err := jsonOrEmpty(np.Facts, "[]")
	if err != nil {
		return Proposal{}, false, err
	}
	whyJSON, err := jsonOrEmpty(np.Why, "[]")
	if err != nil {
		return Proposal{}, false, err
	}
	var decidedAt int64
	if np.Status == ProposalApplying {
		decidedAt = unix(now)
	}
	id := NewID("prp_")
	var (
		out    Proposal
		outErr error
	)
	results, err := s.retryGuarded(ctx, func() ([]Stmt, error) {
		out, outErr = Proposal{}, nil
		if reverts != "" {
			orig, err := s.GetProposal(ctx, reverts)
			if err != nil {
				return nil, err
			}
			if orig.Status != ProposalApplied {
				return nil, &ProposalStateError{Status: orig.Status}
			}
			var undone int
			if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM proposal WHERE reverts = ? AND status IN ('applying', 'applied')`, reverts).Scan(&undone); err != nil {
				return nil, err
			}
			if undone > 0 {
				return nil, &ProposalStateError{Status: "reverted"}
			}
		}
		open, err := s.openProposal(ctx, np.Kind, np.Subject)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		var stmts []Stmt
		switch {
		case err == nil && (reverts != "" || open.Status == ProposalApplying):
			out, outErr = open, ErrProposalOpen
			return nil, nil
		case err == nil && sameChange(open.Change, np.Change):
			out = open
			if np.Status == ProposalApplying {
				outErr = ErrProposalOpen
			}
			return nil, nil
		case err == nil: // awaiting with another change: replaced in the same batch
			stmts = append(stmts, guard(`EXISTS (SELECT 1 FROM proposal WHERE id = ? AND status = 'awaiting')`, open.ID),
				Stmt{Query: `UPDATE proposal SET status = 'stale', outcome_code = 'replaced', applied_at = CAST(? AS INTEGER) WHERE id = ?`,
					Args: []any{unix(now), open.ID}})
		default: // nothing open
			if reverts == "" {
				var retry int64
				if err := s.R.QueryRowContext(ctx, `SELECT CAST(COALESCE(MAX(retry_after), 0) AS INTEGER) FROM proposal
					WHERE kind = ? AND subject = ? AND status = 'rejected'`, np.Kind, np.Subject).Scan(&retry); err != nil {
					return nil, err
				}
				if retry > unix(now) {
					outErr = ErrProposalSnoozed
					return nil, nil
				}
			}
			cond := `NOT EXISTS (SELECT 1 FROM proposal WHERE kind = ? AND subject = ? AND status IN ('awaiting', 'applying'))`
			args := []any{np.Kind, np.Subject}
			if reverts == "" {
				cond += ` AND NOT EXISTS (SELECT 1 FROM proposal WHERE kind = ? AND subject = ? AND status = 'rejected' AND retry_after > CAST(? AS INTEGER))`
				args = append(args, np.Kind, np.Subject, unix(now))
			} else {
				cond += ` AND EXISTS (SELECT 1 FROM proposal WHERE id = ? AND status = 'applied')
					AND NOT EXISTS (SELECT 1 FROM proposal WHERE reverts = ? AND status IN ('applying', 'applied'))`
				args = append(args, reverts, reverts)
			}
			stmts = append(stmts, guard(cond, args...))
		}
		return append(stmts,
			Stmt{Query: `INSERT INTO proposal (id, kind, node_id, subject, reason, status, change_json, facts_json, why_json, created_at,
				decided_by, decided_at, reverts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, CAST(? AS INTEGER), ?, CAST(? AS INTEGER), ?)`,
				Args: []any{id, np.Kind, np.NodeID, np.Subject, np.Reason, np.Status, string(changeJSON), factsJSON, whyJSON, unix(now),
					np.DecidedBy, decidedAt, reverts}},
			Stmt{Query: `SELECT ` + proposalColumns + proposalFrom + `WHERE p.id = ?`, Args: []any{id}, Returning: true}), nil
	})
	if err != nil {
		return Proposal{}, false, err
	}
	if outErr != nil || results == nil {
		return out, false, outErr
	}
	rows := results[len(results)-1].Rows
	if len(rows) != 1 {
		return Proposal{}, false, errors.New("store: the new proposal is not there")
	}
	if err := scanProposalRow(rows[0], &out); err != nil {
		return Proposal{}, false, err
	}
	return out, true, nil
}

// openProposal is the open (awaiting or applying) proposal of kind and subject, or ErrNotFound.
func (s *Store) openProposal(ctx context.Context, kind, subject string) (Proposal, error) {
	return scanProposal(s.R.QueryRowContext(ctx, `SELECT `+proposalColumns+proposalFrom+`
		WHERE p.kind = ? AND p.subject = ? AND p.status IN ('awaiting', 'applying')`, kind, subject))
}

// GetProposal returns one proposal, or ErrNotFound.
func (s *Store) GetProposal(ctx context.Context, id string) (Proposal, error) {
	return scanProposal(s.R.QueryRowContext(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE p.id = ?`, id))
}

// transitionProposal runs one guarded write on the proposal id (the query ends with "WHERE id = ? AND status = ..." and args end
// with the id and what it needs) followed by a SELECT of the row: the new state if this call won, the state found if it lost
// (*ProposalStateError), ErrNotFound for an unknown id.
func (s *Store) transitionProposal(ctx context.Context, id, update string, args ...any) (Proposal, error) {
	results, err := s.batch(ctx,
		Stmt{Query: update, Args: args},
		Stmt{Query: `SELECT ` + proposalColumns + proposalFrom + `WHERE p.id = ?`, Args: []any{id}, Returning: true})
	if err != nil {
		return Proposal{}, err
	}
	if len(results[1].Rows) == 0 {
		return Proposal{}, ErrNotFound
	}
	var p Proposal
	if err := scanProposalRow(results[1].Rows[0], &p); err != nil {
		return Proposal{}, err
	}
	if results[0].RowsAffected == 0 {
		return Proposal{}, &ProposalStateError{Status: p.Status}
	}
	return p, nil
}

// AcceptProposal is awaiting -> applying: the owner's answer (decidedBy is the admin) or the panel's in mode auto (""). Exactly one
// of any number of callers wins; the others get *ProposalStateError.
func (s *Store) AcceptProposal(ctx context.Context, id, decidedBy string, now time.Time) (Proposal, error) {
	return s.transitionProposal(ctx, id, `UPDATE proposal SET status = 'applying', decided_by = ?, decided_at = CAST(? AS INTEGER)
		WHERE id = ? AND status = 'awaiting'`, decidedBy, unix(now), id)
}

// RejectProposal is awaiting -> rejected ("not now"): retry_after is now + ProposalRetryAfter. With never, the same batch writes
// the mode off of this kind for this server (scope server, the proposal's subject), so the panel stops proposing it; on a
// proposal that is already rejected, never writes only that mode and leaves the status as it is.
func (s *Store) RejectProposal(ctx context.Context, id, adminID string, never bool, now time.Time) (Proposal, error) {
	reject := `UPDATE proposal SET status = 'rejected', decided_by = ?, decided_at = CAST(? AS INTEGER), retry_after = CAST(? AS INTEGER)
		WHERE id = ? AND status = 'awaiting'`
	rejectArgs := []any{adminID, unix(now), unix(now.Add(ProposalRetryAfter)), id}
	if !never {
		return s.transitionProposal(ctx, id, reject, rejectArgs...)
	}
	cur, err := s.GetProposal(ctx, id)
	if err != nil {
		return Proposal{}, err
	}
	switch cur.Status {
	case ProposalRejected:
		return cur, s.SetAutomationMode(ctx, cur.Kind, AutomationScopeServer, cur.Subject, AutomationOff, adminID, now)
	case ProposalAwaiting:
	default:
		return Proposal{}, &ProposalStateError{Status: cur.Status}
	}
	results, err := s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM proposal WHERE id = ? AND status = 'awaiting')`, id),
		Stmt{Query: reject, Args: rejectArgs},
		modeUpsert(cur.Kind, AutomationScopeServer, cur.Subject, AutomationOff, adminID, now),
		Stmt{Query: `SELECT ` + proposalColumns + proposalFrom + `WHERE p.id = ?`, Args: []any{id}, Returning: true})
	if errors.Is(err, errGuard) {
		found, err := s.GetProposal(ctx, id)
		if err != nil {
			return Proposal{}, err
		}
		return Proposal{}, &ProposalStateError{Status: found.Status}
	}
	if err != nil {
		return Proposal{}, err
	}
	var p Proposal
	if err := scanProposalRow(results[3].Rows[0], &p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

// StaleProposal is awaiting -> stale, for the automaton: the proposal no longer applies (code: resolved, mode_off, replaced,
// subject_gone, exhausted). The owner's decision and this one cannot both win.
func (s *Store) StaleProposal(ctx context.Context, id, code string, params map[string]string, now time.Time) (Proposal, error) {
	return s.endProposal(ctx, id, ProposalAwaiting, ProposalStale, code, params, now)
}

// FinishProposal is applying -> applied, failed or stale, for the executor only. Of two executors one wins; the other gets
// *ProposalStateError and must send no event and no message.
func (s *Store) FinishProposal(ctx context.Context, id, status, code string, params map[string]string, now time.Time) (Proposal, error) {
	switch status {
	case ProposalApplied, ProposalFailed, ProposalStale:
	default:
		return Proposal{}, fmt.Errorf("store: an applying proposal ends as applied, failed or stale, not %q", status)
	}
	return s.endProposal(ctx, id, ProposalApplying, status, code, params, now)
}

func (s *Store) endProposal(ctx context.Context, id, from, to, code string, params map[string]string, now time.Time) (Proposal, error) {
	if err := checkNoAddress(ProposalChange{}, nil, nil, params); err != nil {
		return Proposal{}, err
	}
	pj, err := jsonOrEmpty(params, "{}")
	if err != nil {
		return Proposal{}, err
	}
	return s.transitionProposal(ctx, id, `UPDATE proposal SET status = ?, outcome_code = ?, outcome_params = ?, applied_at = CAST(? AS INTEGER)
		WHERE id = ? AND status = ?`, to, code, pj, unix(now), id, from)
}

// RevertProposal makes the proposal that undoes an applied one ("Вернуть как было"): the same field with from and to swapped,
// reverts set, status applying at once, decided by the admin. ErrProposalOpen (with the open one) when something of this kind
// and subject is open, *ProposalStateError when the proposal is not applied or is already undone by an applying or applied one.
// Whether the kind can be reverted at all is the caller's to know.
func (s *Store) RevertProposal(ctx context.Context, id, adminID string, now time.Time) (Proposal, error) {
	orig, err := s.GetProposal(ctx, id)
	if err != nil {
		return Proposal{}, err
	}
	if orig.Status != ProposalApplied {
		return Proposal{}, &ProposalStateError{Status: orig.Status}
	}
	change := ProposalChange{Field: orig.Change.Field, From: orig.Change.To, To: orig.Change.From, Args: orig.Change.Args}
	p, _, err := s.insertProposal(ctx, NewProposal{Kind: orig.Kind, NodeID: orig.NodeID, Subject: orig.Subject, Reason: orig.Reason,
		Status: ProposalApplying, DecidedBy: adminID, Change: change}, id, now)
	return p, err
}

// ProposalFilter selects proposals for ListProposals. Zero fields select everything.
type ProposalFilter struct {
	NodeID, Kind string
	OpenOnly     bool     // awaiting and applying
	IDs          []string // only these
	Limit        int      // 0 = 50, at most 200
}

// ListProposals returns proposals, newest first.
func (s *Store) ListProposals(ctx context.Context, f ProposalFilter) ([]Proposal, error) {
	where, args := []string{"1 = 1"}, []any{}
	if f.NodeID != "" {
		where, args = append(where, "p.node_id = ?"), append(args, f.NodeID)
	}
	if f.Kind != "" {
		where, args = append(where, "p.kind = ?"), append(args, f.Kind)
	}
	if f.OpenOnly {
		where = append(where, "p.status IN ('awaiting', 'applying')")
	}
	if len(f.IDs) > 0 {
		where = append(where, "p.id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.IDs)), ",")+")")
		for _, id := range f.IDs {
			args = append(args, id)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	return s.queryProposals(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE `+strings.Join(where, " AND ")+
		` ORDER BY p.created_at DESC, p.id DESC LIMIT `+fmt.Sprint(limit), args...)
}

// OpenProposals are the awaiting and applying proposals of a kind ("" = every kind).
func (s *Store) OpenProposals(ctx context.Context, kind string) ([]Proposal, error) {
	return s.queryProposals(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE p.status IN ('awaiting', 'applying') AND (? = '' OR p.kind = ?)
		ORDER BY p.created_at, p.id`, kind, kind)
}

// ApplyingProposals are the proposals the executor has to carry on, oldest first.
func (s *Store) ApplyingProposals(ctx context.Context) ([]Proposal, error) {
	return s.queryProposals(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE p.status = 'applying' ORDER BY p.created_at, p.id`)
}

// AppliedProposalsSince are the proposals of a kind that ended applied at or after since: the history the limits of a kind
// count.
func (s *Store) AppliedProposalsSince(ctx context.Context, kind string, since time.Time) ([]Proposal, error) {
	return s.queryProposals(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE p.kind = ? AND p.status = 'applied' AND p.applied_at >= CAST(? AS INTEGER)
		ORDER BY p.applied_at, p.id`, kind, unix(since))
}

// AttemptedProposalsSince are the proposals of a kind that ended applied or failed at or after since: the attempts the pause
// and the limit of a kind count. A change that failed counts like one that was made, or an automaton whose change the node
// refuses would try it again at every pass.
func (s *Store) AttemptedProposalsSince(ctx context.Context, kind string, since time.Time) ([]Proposal, error) {
	return s.queryProposals(ctx, `SELECT `+proposalColumns+proposalFrom+`WHERE p.kind = ? AND p.status IN ('applied', 'failed') AND p.applied_at >= CAST(? AS INTEGER)
		ORDER BY p.applied_at, p.id`, kind, unix(since))
}

// SnoozedProposals are the subjects of kind whose owner said "not now" and whose retry_after is still ahead, with that time: the
// panel does not propose them again before it.
func (s *Store) SnoozedProposals(ctx context.Context, kind string, now time.Time) (map[string]time.Time, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT subject, CAST(MAX(retry_after) AS INTEGER) FROM proposal
		WHERE kind = ? AND status = 'rejected' AND retry_after > CAST(? AS INTEGER) GROUP BY subject`, kind, unix(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var subject string
		var until int64
		if err := rows.Scan(&subject, &until); err != nil {
			return nil, err
		}
		out[subject] = fromUnix(until)
	}
	return out, rows.Err()
}

// PruneProposals deletes the proposals that ended (applied, rejected, stale or failed) and whose last moment (made, decided,
// ended, or the end of "not now") is before the cutoff. Open ones stay whatever their age.
func (s *Store) PruneProposals(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.W.ExecContext(ctx, `DELETE FROM proposal WHERE status IN ('applied', 'rejected', 'stale', 'failed')
		AND max(created_at, decided_at, applied_at, retry_after) < CAST(? AS INTEGER)`, unix(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RevertedProposals are the ids among ids that a revert (applying or applied) undoes.
func (s *Store) RevertedProposals(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.R.QueryContext(ctx, `SELECT DISTINCT reverts FROM proposal WHERE status IN ('applying', 'applied')
		AND reverts IN (SELECT value FROM json_each(?))`, accJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// InboundBrief is what an inbound is called on a screen or in a message: the name and protocol of its profile.
type InboundBrief struct{ ID, NodeID, ProfileID, ProfileName, Protocol string }

// InboundBriefs reads the briefs of the inbounds ids name, in one query; an inbound that is gone is missing from the map.
func (s *Store) InboundBriefs(ctx context.Context, ids []string) (map[string]InboundBrief, error) {
	out := map[string]InboundBrief{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.R.QueryContext(ctx, `SELECT i.id, i.node_id, p.id, p.name, p.protocol FROM inbound i JOIN profile p ON p.id = i.profile_id
		WHERE i.id IN (SELECT value FROM json_each(?))`, accJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b InboundBrief
		if err := rows.Scan(&b.ID, &b.NodeID, &b.ProfileID, &b.ProfileName, &b.Protocol); err != nil {
			return nil, err
		}
		out[b.ID] = b
	}
	return out, rows.Err()
}

// CountAwaitingProposals is how many proposals wait for the owner (the badge).
func (s *Store) CountAwaitingProposals(ctx context.Context) (int, error) {
	var n int
	err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM proposal WHERE status = 'awaiting'`).Scan(&n)
	return n, err
}

func (s *Store) queryProposals(ctx context.Context, query string, args ...any) ([]Proposal, error) {
	rows, err := s.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Proposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
