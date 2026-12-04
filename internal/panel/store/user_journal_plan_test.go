//go:build !js

package store

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// The retention reads by index only: no statement of it scans a table of the journal, however big it is, so a page costs the rows it
// deletes and not the rows it does not. A scan that is meant is a CTE or a table of a few rows; there is none here.
func TestUserJournalPlans(t *testing.T) {
	st := openUserNotify(t)
	ctx := context.Background()
	exists := "SELECT "
	var queries []string
	for i, p := range userJournalPurges {
		if i > 0 {
			exists += ", "
		}
		exists += "EXISTS (SELECT 1 FROM " + p.table + " t WHERE " + p.where + ")"
		queries = append(queries, "DELETE FROM "+p.table+" WHERE id IN (SELECT t.id FROM "+p.table+" t WHERE "+p.where+" LIMIT "+strconv.Itoa(userJournalPage)+")")
	}
	for i, q := range append([]string{exists}, queries...) {
		n := 2
		if i > 0 {
			n = userJournalPurges[i-1].args
		}
		rows, err := st.R.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, []any{1, 2}[:n]...)
		if err != nil {
			t.Fatal(i, err)
		}
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SCAN") && detail != "SCAN CONSTANT ROW" {
				t.Errorf("statement %d scans: %s", i, detail)
			}
		}
		rows.Close()
	}
}
