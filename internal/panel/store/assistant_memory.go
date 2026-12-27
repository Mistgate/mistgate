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
