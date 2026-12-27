package store

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"slices"
	"time"
)

// AssistantMemoryState is the sealed memory record of one admin.
type AssistantMemoryState struct {
	Sealed []byte
	Rev    int64
}

// AssistantMemoryCount is one counter of one admin's day (YYYY-MM-DD).
type AssistantMemoryCount struct {
	AdminID, Day, Counter string
	Value                 int64
}

// AssistantMemoryState reads the admin's record; ErrNotFound when there is none.
func (s *Store) AssistantMemoryState(ctx context.Context, adminID string) (AssistantMemoryState, error) {
	var out AssistantMemoryState
	err := s.R.QueryRowContext(ctx, `SELECT state_enc,rev FROM assistant_memory_state WHERE admin_id=?`, adminID).Scan(&out.Sealed, &out.Rev)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	return out, err
}

// SaveAssistantMemoryState writes the record that still has the revision rev, 0 for one that does not exist; false when somebody else
// wrote first. A zero purgeAt means nothing to clean.
func (s *Store) SaveAssistantMemoryState(ctx context.Context, adminID string, sealed []byte, rev int64, purgeAt, now time.Time) (bool, error) {
	var purge int64
	if !purgeAt.IsZero() {
		purge = purgeAt.UnixMilli()
	}
	next := rand.Int64N(1<<53-1) + 1 // D1 keeps whole numbers exactly only below 2^53
	for next == rev {
		next = rand.Int64N(1<<53-1) + 1
	}
	var r sql.Result
	var err error
	if rev == 0 {
		r, err = s.W.ExecContext(ctx, `INSERT INTO assistant_memory_state(admin_id,state_enc,rev,purge_at,updated_at) VALUES(?,?,?,?,?)
			ON CONFLICT(admin_id) DO NOTHING`, adminID, sealed, next, purge, unix(now))
	} else {
		r, err = s.W.ExecContext(ctx, `UPDATE assistant_memory_state SET state_enc=?,rev=?,purge_at=?,updated_at=? WHERE admin_id=? AND rev=?`,
			sealed, next, purge, unix(now), adminID, rev)
	}
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// AssistantMemoryDue gives at most limit admins whose record has something to clean, the oldest first.
func (s *Store) AssistantMemoryDue(ctx context.Context, now time.Time, limit int) ([]string, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT admin_id FROM assistant_memory_state WHERE purge_at > 0 AND purge_at <= ? ORDER BY purge_at,admin_id LIMIT ?`, now.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AddAssistantMemoryCounts adds to the counters of the admin's day, all of them or none.
func (s *Store) AddAssistantMemoryCounts(ctx context.Context, adminID, day string, counters map[string]int64) error {
	names := make([]string, 0, len(counters))
	for name := range counters {
		names = append(names, name)
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	stmts := make([]Stmt, 0, len(names))
	for _, name := range names {
		stmts = append(stmts, Stmt{Query: `INSERT INTO assistant_memory_count(admin_id,day,counter,value) VALUES(?,?,?,?)
			ON CONFLICT(admin_id,day,counter) DO UPDATE SET value=assistant_memory_count.value+excluded.value`, Args: []any{adminID, day, name, counters[name]}})
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// AssistantMemoryCounts reads the counters of the days from and to, both included, ordered by day, admin and counter. An empty adminID
// means everybody: for the owner's statistics only.
func (s *Store) AssistantMemoryCounts(ctx context.Context, adminID, from, to string) ([]AssistantMemoryCount, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT admin_id,day,counter,value FROM assistant_memory_count
		WHERE day >= ? AND day <= ? AND (? = '' OR admin_id = ?) ORDER BY day,admin_id,counter`, from, to, adminID, adminID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AssistantMemoryCount
	for rows.Next() {
		var c AssistantMemoryCount
		if err := rows.Scan(&c.AdminID, &c.Day, &c.Counter, &c.Value); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ForgetAssistantMemory removes the admin's record and counters. The notes of the old table are not touched.
func (s *Store) ForgetAssistantMemory(ctx context.Context, adminID string) error {
	_, err := s.batch(ctx,
		Stmt{Query: `DELETE FROM assistant_memory_state WHERE admin_id=?`, Args: []any{adminID}},
		Stmt{Query: `DELETE FROM assistant_memory_count WHERE admin_id=?`, Args: []any{adminID}})
	return err
}

// AssistantMemoryAudience says who uses the new memory: 1 the owner only, 2 everybody the assistant is open to.
func (s *Store) AssistantMemoryAudience(ctx context.Context) (int, error) {
	var audience int
	err := s.R.QueryRowContext(ctx, `SELECT memory_audience FROM assistant_settings WHERE id=1`).Scan(&audience)
	return audience, err
}

// AssistantOldNote is a note of the old memory that was not carried over yet.
type AssistantOldNote struct {
	ID     string
	Sealed []byte
}

// AssistantNotesToMove gives the admin's old notes that were not carried over to the new memory, the oldest first.
func (s *Store) AssistantNotesToMove(ctx context.Context, adminID string) ([]AssistantOldNote, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT id,text_enc FROM assistant_memory WHERE admin_id=? AND moved_id=0 ORDER BY created_at,id`, adminID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AssistantOldNote
	for rows.Next() {
		var n AssistantOldNote
		if err := rows.Scan(&n.ID, &n.Sealed); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkAssistantNoteMoved writes the id a note got in the new memory, -1 when it was refused. The text must still be the one that was
// carried over: a note edited meanwhile stays to be moved.
func (s *Store) MarkAssistantNoteMoved(ctx context.Context, n AssistantOldNote, adminID string, movedID int64) error {
	_, err := s.W.ExecContext(ctx, `UPDATE assistant_memory SET moved_id=? WHERE id=? AND admin_id=? AND text_enc=?`, movedID, n.ID, adminID, n.Sealed)
	return err
}

// AssistantNoteMoved gives an old note's text and the id it has in the new memory (0 none, -1 refused); ErrNotFound when there is no
// such note.
func (s *Store) AssistantNoteMoved(ctx context.Context, id, adminID string) (AssistantOldNote, int64, error) {
	note := AssistantOldNote{ID: id}
	var moved int64
	err := s.R.QueryRowContext(ctx, `SELECT text_enc,moved_id FROM assistant_memory WHERE id=? AND admin_id=?`, id, adminID).Scan(&note.Sealed, &moved)
	if errors.Is(err, sql.ErrNoRows) {
		return note, 0, ErrNotFound
	}
	return note, moved, err
}

// DeleteMovedAssistantNote removes the old note behind a note of the new memory, so that what was forgotten or corrected there does
// not come back with the old memory.
func (s *Store) DeleteMovedAssistantNote(ctx context.Context, adminID string, movedID int64) (bool, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM assistant_memory WHERE admin_id=? AND moved_id=? AND moved_id>0`, adminID, movedID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// UnmarkAssistantNotes makes the old notes behind a removed note of the new memory notes to be moved again.
func (s *Store) UnmarkAssistantNotes(ctx context.Context, adminID string, movedID int64) error {
	_, err := s.W.ExecContext(ctx, `UPDATE assistant_memory SET moved_id=0 WHERE admin_id=? AND moved_id=? AND moved_id>0`, adminID, movedID)
	return err
}
