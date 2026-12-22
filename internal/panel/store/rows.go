package store

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// rowsPieceBytes keeps one piece of rowStmts well under the 2,000,000 bytes D1 takes in one value.
const rowsPieceBytes = 1 << 20

// rowStmts stores rows of a size that grows with the fleet. D1 binds at most 100 values in a statement, so a VALUES list
// with a value per column stops at a dozen rows: the rows travel as a JSON array of arrays instead, read back by
// json_each, in as many statements as D1's limit of one value asks for. head is "INSERT ... INTO table (columns)", tail an
// upsert clause or "". A value must be a string or an integer: a blob would not survive JSON.
func rowStmts(head, tail string, rows [][]any) ([]Stmt, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	columns := make([]string, len(rows[0]))
	for i := range columns {
		columns[i] = "json_extract(value, '$[" + strconv.Itoa(i) + "]')"
	}
	// WHERE true: without it SQLite reads the ON of a following ON CONFLICT as the condition of a join.
	query := head + " SELECT " + strings.Join(columns, ", ") + " FROM json_each(?) WHERE true " + tail
	var stmts []Stmt
	var piece []byte
	flush := func() {
		stmts = append(stmts, Stmt{Query: query, Args: []any{"[" + string(piece) + "]"}})
		piece = piece[:0]
	}
	for _, row := range rows {
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		if len(piece) > 0 && len(piece)+len(encoded) > rowsPieceBytes {
			flush()
		}
		if len(piece) > 0 {
			piece = append(piece, ',')
		}
		piece = append(piece, encoded...)
	}
	flush()
	return stmts, nil
}

// insertRows stores rows with rowStmts.
func (s *Store) insertRows(ctx context.Context, head string, rows [][]any) error {
	stmts, err := rowStmts(head, "", rows)
	if err != nil {
		return err
	}
	return s.execRows(ctx, stmts)
}

// execRows runs the statements of rowStmts: one as it is, several in one batch.
func (s *Store) execRows(ctx context.Context, stmts []Stmt) error {
	switch len(stmts) {
	case 0:
		return nil
	case 1:
		_, err := s.W.ExecContext(ctx, stmts[0].Query, stmts[0].Args...)
		return err
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// deleteCounted runs a DELETE ... RETURNING and says how many rows of its own table went. RowsAffected cannot: D1 counts
// the rows that went with them (cascades) as changed too.
func (s *Store) deleteCounted(ctx context.Context, query string, args ...any) (int64, error) {
	rows, err := s.W.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		n++
	}
	return n, rows.Err()
}
