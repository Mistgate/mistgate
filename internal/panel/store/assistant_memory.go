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

// ReplaceAssistantMemoryState writes the record over whatever is there, in one step: a save that began before it finds a revision it
// does not know.
func (s *Store) ReplaceAssistantMemoryState(ctx context.Context, adminID string, sealed []byte, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO assistant_memory_state(admin_id,state_enc,rev,purge_at,updated_at) VALUES(?,?,?,0,?)
		ON CONFLICT(admin_id) DO UPDATE SET state_enc=excluded.state_enc,rev=excluded.rev,purge_at=0,updated_at=excluded.updated_at`,
		adminID, sealed, rand.Int64N(1<<53-1)+1, unix(now))
	return err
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

// What moved_id says of an old note besides the number it has in the new memory.
const (
	AssistantNoteToMove  = 0
	AssistantNoteRefused = -1 // the new memory did not take it
	// AssistantNoteAgain is one to be moved even if the new memory forgot the same words: the panel took its copy away because the old
	// notes were changed, or it was written on the old memory after that.
	AssistantNoteAgain = -2
	// AssistantNoteForgotten is one the person deleted or corrected in the new memory. Nobody is shown it any more.
	AssistantNoteForgotten = -3
)

// AssistantOldNote is a note of the old memory. Moved is its number in the new one, or one of the marks above.
type AssistantOldNote struct {
	ID      string
	Sealed  []byte
	Created int64 // Unix seconds
	Moved   int64
}

// AssistantNotesNotMoved gives the admin's old notes that have no number in the new memory, the refused ones too, the oldest first.
func (s *Store) AssistantNotesNotMoved(ctx context.Context, adminID string) ([]AssistantOldNote, error) {
	notes, err := s.AssistantOldNotes(ctx, adminID)
	return slices.DeleteFunc(notes, func(n AssistantOldNote) bool { return n.Moved > 0 }), err
}

// AssistantOldNotes gives all the admin's old notes, the oldest first.
func (s *Store) AssistantOldNotes(ctx context.Context, adminID string) ([]AssistantOldNote, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT id,text_enc,created_at,moved_id FROM assistant_memory WHERE admin_id=? ORDER BY created_at,id`, adminID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AssistantOldNote
	for rows.Next() {
		var n AssistantOldNote
		if err := rows.Scan(&n.ID, &n.Sealed, &n.Created, &n.Moved); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkAssistantNotesMoved writes what became of the notes, all of them or none. A text must still be the one that was carried over: a
// note edited meanwhile stays to be moved.
func (s *Store) MarkAssistantNotesMoved(ctx context.Context, adminID string, notes []AssistantOldNote) error {
	if len(notes) == 0 {
		return nil
	}
	stmts := make([]Stmt, 0, len(notes))
	for _, n := range notes {
		stmts = append(stmts, Stmt{Query: `UPDATE assistant_memory SET moved_id=? WHERE id=? AND admin_id=? AND text_enc=?`, Args: []any{n.Moved, n.ID, adminID, n.Sealed}})
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// AssistantNoteMoved gives one old note; ErrNotFound when there is no such note.
func (s *Store) AssistantNoteMoved(ctx context.Context, id, adminID string) (AssistantOldNote, error) {
	note := AssistantOldNote{ID: id}
	err := s.R.QueryRowContext(ctx, `SELECT text_enc,created_at,moved_id FROM assistant_memory WHERE id=? AND admin_id=?`, id, adminID).Scan(&note.Sealed, &note.Created, &note.Moved)
	if errors.Is(err, sql.ErrNoRows) {
		return note, ErrNotFound
	}
	return note, err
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
	_, err := s.W.ExecContext(ctx, `UPDATE assistant_memory SET moved_id=? WHERE admin_id=? AND moved_id=? AND moved_id>0`, AssistantNoteAgain, adminID, movedID)
	return err
}
