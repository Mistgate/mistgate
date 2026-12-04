//go:build !js

package store

import (
	"context"
	"strings"
	"testing"
)

// A person's history reads by index only, whatever the journal's size: the page by (user_id, created_at), the incident of a row by
// its primary key, the names of the nodes by theirs, the count by the person. No table is scanned.
func TestUserNoticeHistoryPlans(t *testing.T) {
	st := openUserNotify(t)
	ctx := context.Background()
	page := func(history, notDelivered bool, before int64) (string, []any) {
		return userNoticeRowsSQL(history, "usr_a", notDelivered, before, "n", 51)
	}
	var queries = map[string]struct {
		q    string
		args []any
	}{}
	for name, c := range map[string]struct {
		history, notDelivered bool
		before                int64
	}{"history": {true, false, 0}, "history after": {true, false, 5}, "history not delivered": {true, true, 5}, "history not delivered first": {true, true, 0}, "journal not delivered": {false, true, 0}, "journal": {false, false, 0}} {
		q, args := page(c.history, c.notDelivered, c.before)
		queries[name] = struct {
			q    string
			args []any
		}{q, args}
	}
	queries["count"] = struct {
		q    string
		args []any
	}{userNoticeNotDeliveredSQL, []any{"usr_a"}}
	queries["names"] = struct {
		q    string
		args []any
	}{`SELECT id, name FROM node WHERE id IN (SELECT value FROM json_each(?))`, []any{`["a","b"]`}}
	for name, c := range queries {
		rows, err := st.R.QueryContext(ctx, "EXPLAIN QUERY PLAN "+c.q, c.args...)
		if err != nil {
			t.Fatal(name, err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
			if strings.HasPrefix(detail, "SCAN") && !strings.Contains(detail, "json_each") {
				t.Errorf("%s scans: %s", name, detail)
			}
		}
		rows.Close()
		index := "user_notice_user"
		if strings.Contains(name, "not delivered") || name == "count" {
			index = "user_notice_undelivered" // the partial index of the never delivered: not the person's whole journal
		}
		if name != "names" && !strings.Contains(strings.Join(plan, "\n"), index) {
			t.Errorf("%s does not use %s: %v", name, index, plan)
		}
		if strings.Contains(name, "not delivered") && strings.Contains(strings.Join(plan, "\n"), "TEMP B-TREE") {
			t.Errorf("%s sorts: %v", name, plan)
		}
	}
}
