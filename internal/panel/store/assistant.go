package store

import (
	"context"
	"errors"
	"time"
)

var (
	ErrAssistantLimit            = errors.New("store: assistant limit reached")
	ErrAssistantConversationGone = errors.New("store: assistant conversation no longer exists")
)

type AssistantProviderChoice struct {
	Provider int32
	Model    string
	Budget   float64
}

// SaveAssistantSettings applies the provider choices and shared settings as one database batch on both store backends. A zero
// memoryAudience keeps the value.
func (s *Store) SaveAssistantSettings(ctx context.Context, choices []AssistantProviderChoice, enabled bool, provider, effort, audience, fallback, memoryAudience int32, notesEnc []byte, retention uint32, now time.Time) error {
	statements := make([]Stmt, 0, len(choices)+1)
	for _, choice := range choices {
		statements = append(statements, Stmt{Query: `UPDATE assistant_provider SET model=?,budget_usd=? WHERE provider=?`, Args: []any{choice.Model, choice.Budget, choice.Provider}})
	}
	value := 0
	if enabled {
		value = 1
	}
	statements = append(statements, Stmt{Query: `UPDATE assistant_settings SET enabled=?,provider=?,effort=?,audience=?,fallback_provider=?,panel_notes='',panel_notes_enc=?,retention_days=?,memory_audience=CASE WHEN ?=0 THEN memory_audience ELSE ? END,updated_at=? WHERE id=1`, Args: []any{value, provider, effort, audience, fallback, notesEnc, retention, memoryAudience, memoryAudience, unix(now)}})
	_, err := s.batch(ctx, statements...)
	return err
}

// ReserveAssistantBudget performs the budget check and reservation as one guarded statement. Pending reservations and
// settled usage for the same provider/month are both included, so concurrent calls cannot spend the same headroom.
func (s *Store) ReserveAssistantBudget(ctx context.Context, id, month, adminID string, provider int32, model string, estimate, budget float64, now, reservationCutoff time.Time) (bool, error) {
	if _, err := s.DeleteStaleAssistantBudgetReservations(ctx, reservationCutoff, now); err != nil {
		return false, err
	}
	r, err := s.W.ExecContext(ctx, `INSERT INTO assistant_budget_reservation(id,month,admin_id,provider,model,estimate_usd,state,created_at)
		SELECT ?,?,?,?,?,?,'reserved',?
		WHERE ? <= MIN(?,COALESCE((SELECT budget_usd FROM assistant_provider WHERE provider=?),0))
			- COALESCE((SELECT SUM(usd) FROM assistant_usage WHERE month=? AND provider=?),0)
			- COALESCE((SELECT SUM(estimate_usd) FROM assistant_budget_reservation WHERE month=? AND provider=? AND state='reserved'),0)`,
		id, month, adminID, provider, model, estimate, unix(now), estimate, budget, provider, month, provider, month, provider)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// ReconcileAssistantBudget records one call's usage even when cleanup removed its reservation while the provider was still running.
// The settled row is the idempotency marker that prevents a repeated reconciliation from adding usage twice.
func (s *Store) ReconcileAssistantBudget(ctx context.Context, id, month, adminID string, provider int32, input, output int64, amount float64, turn bool, now time.Time) error {
	turns := 0
	if turn {
		turns = 1
	}
	_, err := s.batch(ctx,
		Stmt{Query: `INSERT INTO assistant_budget_reservation(id,month,admin_id,provider,model,estimate_usd,state,created_at,settled_at)
			VALUES(?,?,?,?,?,?,'reserved',?,0) ON CONFLICT(id) DO NOTHING`,
			Args: []any{id, month, adminID, provider, "", amount, unix(now)}},
		Stmt{Query: `UPDATE assistant_budget_reservation SET state='settled',settled_at=0 WHERE id=? AND state='reserved'`, Args: []any{id}},
		Stmt{Query: `INSERT INTO assistant_usage(month,admin_id,provider,input_tokens,output_tokens,usd,turns)
			SELECT ?,?,?,?,?,?,? WHERE EXISTS (SELECT 1 FROM assistant_budget_reservation WHERE id=? AND state='settled' AND settled_at=0)
			ON CONFLICT(month,admin_id,provider) DO UPDATE SET input_tokens=input_tokens+excluded.input_tokens,output_tokens=output_tokens+excluded.output_tokens,usd=usd+excluded.usd,turns=turns+excluded.turns
			WHERE EXISTS (SELECT 1 FROM assistant_budget_reservation WHERE id=? AND state='settled' AND settled_at=0)`,
			Args: []any{month, adminID, provider, input, output, amount, turns, id, id}},
		Stmt{Query: `UPDATE assistant_budget_reservation SET settled_at=? WHERE id=? AND state='settled' AND settled_at=0`, Args: []any{unix(now), id}},
	)
	return err
}

// DeleteStaleAssistantBudgetReservations removes stale calls and settled markers from earlier months.
func (s *Store) DeleteStaleAssistantBudgetReservations(ctx context.Context, before, now time.Time) (int64, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM assistant_budget_reservation
		WHERE (state = 'reserved' AND created_at < ?) OR (state = 'settled' AND month < ?)`, unix(before), now.UTC().Format("2006-01"))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// TakeAssistantRate admits one turn in the current minute, with the counter shared by D1 isolates.
func (s *Store) TakeAssistantRate(ctx context.Context, adminID string, minute int64, limit int) (bool, error) {
	r, err := s.W.ExecContext(ctx, `INSERT INTO assistant_rate(admin_id,minute,turns) VALUES(?,?,1)
		ON CONFLICT(admin_id,minute) DO UPDATE SET turns=assistant_rate.turns+1 WHERE assistant_rate.turns < ?`, adminID, minute, limit)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

func (s *Store) AcquireAssistantTurn(ctx context.Context, conversationID, adminID, leaseID string, now, expires time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `INSERT INTO assistant_lock(conversation_id,admin_id,lease_id,expires_at,stop_requested) VALUES(?,?,?,?,0)
		ON CONFLICT(conversation_id) DO UPDATE SET admin_id=excluded.admin_id,lease_id=excluded.lease_id,expires_at=excluded.expires_at,stop_requested=0
		WHERE assistant_lock.expires_at <= ?`, conversationID, adminID, leaseID, unix(expires), unix(now))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

func (s *Store) RequestAssistantStop(ctx context.Context, conversationID, adminID string, now time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE assistant_lock SET stop_requested=1 WHERE conversation_id=? AND admin_id=? AND expires_at>?`, conversationID, adminID, unix(now))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// InsertAssistantMemory writes a note of the old memory. It is moved to the new one even if that forgot the same words before: whoever
// writes it now wants it.
func (s *Store) InsertAssistantMemory(ctx context.Context, id, adminID string, sealed []byte, byAssistant bool, conversationID string, now time.Time) error {
	by := 0
	if byAssistant {
		by = 1
	}
	r, err := s.W.ExecContext(ctx, `INSERT INTO assistant_memory(id,admin_id,text_enc,by_assistant,conversation_id,created_at,updated_at,moved_id)
		SELECT ?,?,?,?,?,?,?,? WHERE (SELECT count(*) FROM assistant_memory WHERE admin_id=?) < 100`, id, adminID, sealed, by, conversationID, unix(now), unix(now), AssistantNoteAgain, adminID)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrAssistantLimit
	}
	return nil
}

func (s *Store) UpdateAssistantMemory(ctx context.Context, id, adminID string, sealed []byte, now time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE assistant_memory SET text_enc=?,moved_id=?,by_assistant=0,conversation_id='',updated_at=? WHERE id=? AND admin_id=?`, sealed, AssistantNoteAgain, unix(now), id, adminID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteAssistantMemory(ctx context.Context, id, adminID string) (bool, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM assistant_memory WHERE id=? AND admin_id=?`, id, adminID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteAssistantMemoryAll(ctx context.Context, adminID string) (int64, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM assistant_memory WHERE admin_id=?`, adminID)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (s *Store) AssistantStopRequested(ctx context.Context, conversationID, leaseID string) (bool, error) {
	var stop int
	err := s.R.QueryRowContext(ctx, `SELECT stop_requested FROM assistant_lock WHERE conversation_id=? AND lease_id=?`, conversationID, leaseID).Scan(&stop)
	if err != nil {
		return false, err
	}
	return stop != 0, nil
}

func (s *Store) ReleaseAssistantTurn(ctx context.Context, conversationID, leaseID string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM assistant_lock WHERE conversation_id=? AND lease_id=?`, conversationID, leaseID)
	return err
}

func (s *Store) CancelAssistantMCPPlan(ctx context.Context, id, tokenID string, now time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE mcp_plan SET status='cancelled',error='dismissed in assistant' WHERE id=? AND token_id=? AND status IN ('planned','awaiting') AND expires_at>?`, id, tokenID, unix(now))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

func (s *Store) DeleteAssistantConversation(ctx context.Context, adminID, id string) (bool, error) {
	results, err := s.batch(ctx,
		Stmt{Query: `UPDATE mcp_plan SET status='cancelled',error='conversation deleted in assistant' WHERE id IN (SELECT id FROM assistant_plan WHERE conversation_id=? AND admin_id=?) AND status IN ('planned','awaiting','approved')`, Args: []any{id, adminID}},
		Stmt{Query: `DELETE FROM assistant_plan WHERE conversation_id=? AND admin_id=?`, Args: []any{id, adminID}},
		Stmt{Query: `DELETE FROM assistant_message WHERE conversation_id=? AND admin_id=?`, Args: []any{id, adminID}},
		Stmt{Query: `DELETE FROM assistant_follow_up WHERE conversation_id=? AND admin_id=?`, Args: []any{id, adminID}},
		Stmt{Query: `DELETE FROM assistant_conversation WHERE id=? AND admin_id=?`, Args: []any{id, adminID}},
	)
	if err != nil {
		return false, err
	}
	return results[4].RowsAffected > 0, nil
}

func (s *Store) DeleteAssistantConversations(ctx context.Context, adminID string, all bool) (int64, error) {
	// planWhere names the conversation's column: the plan table has an admin_id too, and an unqualified one in the join was
	// "ambiguous column name", so deleting one's own conversations failed while "all admins" (1=1) worked
	where, planWhere := "admin_id=?", "c.admin_id=?"
	args := []any{adminID}
	if all {
		where, planWhere = "1=1", "1=1"
		args = nil
	}
	results, err := s.batch(ctx,
		Stmt{Query: `UPDATE mcp_plan SET status='cancelled',error='conversation deleted in assistant' WHERE id IN (SELECT p.id FROM assistant_plan p JOIN assistant_conversation c ON c.id=p.conversation_id WHERE ` + planWhere + `) AND status IN ('planned','awaiting','approved')`, Args: args},
		Stmt{Query: `DELETE FROM assistant_plan WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE ` + where + `)`, Args: args},
		Stmt{Query: `DELETE FROM assistant_message WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE ` + where + `)`, Args: args},
		Stmt{Query: `DELETE FROM assistant_follow_up WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE ` + where + `)`, Args: args},
		Stmt{Query: `DELETE FROM assistant_conversation WHERE ` + where, Args: args},
	)
	if err != nil {
		return 0, err
	}
	return results[4].RowsAffected, nil
}

func (s *Store) RetainAssistantConversations(ctx context.Context, cutoff time.Time) (int64, error) {
	results, err := s.batch(ctx,
		Stmt{Query: `UPDATE mcp_plan SET status='cancelled',error='conversation expired from assistant' WHERE id IN (SELECT p.id FROM assistant_plan p JOIN assistant_conversation c ON c.id=p.conversation_id WHERE c.updated_at < ?) AND status IN ('planned','awaiting','approved')`, Args: []any{unix(cutoff)}},
		Stmt{Query: `DELETE FROM assistant_plan WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE updated_at < ?)`, Args: []any{unix(cutoff)}},
		Stmt{Query: `DELETE FROM assistant_message WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE updated_at < ?)`, Args: []any{unix(cutoff)}},
		Stmt{Query: `DELETE FROM assistant_follow_up WHERE conversation_id IN (SELECT id FROM assistant_conversation WHERE updated_at < ?)`, Args: []any{unix(cutoff)}},
		Stmt{Query: `DELETE FROM assistant_conversation WHERE updated_at < ?`, Args: []any{unix(cutoff)}},
	)
	if err != nil {
		return 0, err
	}
	return results[4].RowsAffected, nil
}

func (s *Store) AssistantRetention(ctx context.Context, now time.Time) error {
	if _, err := s.W.ExecContext(ctx, `INSERT INTO assistant_settings (id) VALUES (1) ON CONFLICT(id) DO NOTHING`); err != nil {
		return err
	}
	var days uint32
	if err := s.R.QueryRowContext(ctx, `SELECT retention_days FROM assistant_settings WHERE id=1`).Scan(&days); err != nil {
		return err
	}
	if days == 0 {
		return nil
	}
	// Retention applies to conversations and their messages; administrator-owned memory notes remain until deleted.
	_, err := s.RetainAssistantConversations(ctx, now.Add(-time.Duration(days)*24*time.Hour))
	return err
}

// AssistantAccess reads whether the assistant is on and who may use it (the numeric AssistantAudience). A panel that never saved
// the settings has no row: an error, which every caller reads as "off".
func (s *Store) AssistantAccess(ctx context.Context) (enabled bool, audience int64, err error) {
	var on int
	if err = s.R.QueryRowContext(ctx, `SELECT enabled,audience FROM assistant_settings WHERE id=1`).Scan(&on, &audience); err != nil {
		return false, 0, err
	}
	return on != 0, audience, nil
}

// AssistantProviderKeys counts the providers (the five of the list and the custom ones) that have a key stored.
func (s *Store) AssistantProviderKeys(ctx context.Context) (n int, err error) {
	err = s.R.QueryRowContext(ctx, `SELECT count(*) FROM assistant_provider WHERE length(key_enc) > 0`).Scan(&n)
	return n, err
}
