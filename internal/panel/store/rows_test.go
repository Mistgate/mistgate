package store

import (
	"strings"
	"testing"
)

// D1 takes at most 2,000,000 bytes in one value, and the local workerd does not check that: the split of many rows into
// statements is checked here.
func TestRowStmtsStayUnderTheSizeOfOneValue(t *testing.T) {
	detail := strings.Repeat("x", 30_000)
	rows := make([][]any, 100)
	for i := range rows {
		rows[i] = []any{i, detail}
	}
	stmts, err := rowStmts(`INSERT INTO t (a, b)`, "", rows)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, stmt := range stmts {
		value := stmt.Args[0].(string)
		if len(value) > 2_000_000 {
			t.Errorf("one value of %d bytes", len(value))
		}
		total += strings.Count(value, detail)
	}
	if len(stmts) < 2 || total != len(rows) {
		t.Fatalf("%d statements with %d of %d rows", len(stmts), total, len(rows))
	}
}
