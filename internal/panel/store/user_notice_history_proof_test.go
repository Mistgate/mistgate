package store

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// userNoticeHistoryProof runs a person's history on a store (SQLite and the D1 stand-in): the columns the text is made from and the
// incident of a row, the pages, the person's count of what was never delivered, the names of the nodes, and the plain journal that
// reads none of the text.
func userNoticeHistoryProof(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('hg', 'hg', 1)`)
	for _, id := range []string{"hu", "hv"} {
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES (?, ?, 'hg', 1, ?, x'02', 1)`, id, id, []byte(id))
	}
	exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_h1', 'de1', 'de1.example.com', 'active', 1)`)
	exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_h2', 'nl1', 'nl1.example.com', 'retired', 1)`)
	exec(`INSERT INTO user_incident (id, user_id, opened_at, resolved_at, closed_by, nodes_json) VALUES ('inc_h', 'hu', 100, 900, 'recovered', '["nod_h1","nod_h2","nod_gone"]')`)
	notice := func(id, user string, created int64, result, params, text string, attempts int, incident any) {
		t.Helper()
		done := int64(0)
		if result != "" {
			done = created + 5
		}
		exec(`INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval_text, attempts, done_at, result, incident_id)
			VALUES (?, ?, 'expired', ?, ?, 0, 1, ?, 1, ?, ?, ?, ?, ?)`, id, user, id, params, created, text, attempts, done, result, incident)
	}
	notice("h1", "hu", 1000, "sent", `{"expires":5}`, "", 1, nil)
	notice("h2", "hu", 2000, "dropped", `{"want":3}`, "the owner's own words", 5, nil)
	notice("h3", "hu", 3000, "unlinked", `{}`, "", 1, "inc_h") // one of the same second as h4: the id breaks the tie
	notice("h4", "hu", 3000, "", `{}`, "", 0, nil)
	notice("h5", "hu", 4000, "dropped", `{}`, "", 3, nil)
	notice("h6", "hv", 1500, "dropped", `{}`, "", 3, nil)

	ids := func(rows []UserNoticeHistoryEntry) string {
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return strings.Join(out, " ")
	}
	rows, err := s.UserNoticeHistoryLog(ctx, "hu", false, 0, "", 50)
	if err != nil || ids(rows) != "h5 h4 h3 h2 h1" {
		t.Fatalf("history: %s %v", ids(rows), err)
	}
	by := map[string]UserNoticeHistoryEntry{}
	for _, r := range rows {
		by[r.ID] = r
	}
	if r := by["h1"]; r.ParamsJSON != `{"expires":5}` || r.ApprovalText != "" || r.NodesJSON != "[]" || r.ClosedBy != "" || r.ResolvedAt != 0 || r.Attempts != 1 || r.Result != "sent" {
		t.Errorf("h1: %+v", r)
	}
	if r := by["h2"]; r.ApprovalText != "the owner's own words" || r.ParamsJSON != `{"want":3}` || r.Attempts != 5 {
		t.Errorf("h2: %+v", r)
	}
	if r := by["h3"]; r.NodesJSON != `["nod_h1","nod_h2","nod_gone"]` || r.ClosedBy != "recovered" || r.ResolvedAt != 900 {
		t.Errorf("h3: %+v", r)
	}
	// pages end where the next begins, also inside one second
	first, _ := s.UserNoticeHistoryLog(ctx, "hu", false, 0, "", 3)
	last := first[len(first)-1]
	second, _ := s.UserNoticeHistoryLog(ctx, "hu", false, last.CreatedAt.Unix(), last.ID, 3)
	if ids(first) != "h5 h4 h3" || ids(second) != "h2 h1" {
		t.Errorf("pages: %s | %s", ids(first), ids(second))
	}
	if rows, _ := s.UserNoticeHistoryLog(ctx, "hu", true, 0, "", 50); ids(rows) != "h5 h3 h2" {
		t.Errorf("not delivered: %s", ids(rows))
	}
	// the count is the person's own, whatever the page
	for user, want := range map[string]int{"hu": 3, "hv": 1, "nobody": 0} {
		if got, err := s.UserNoticeNotDeliveredCount(ctx, user); err != nil || got != want {
			t.Errorf("not delivered of %s: %d %v, want %d", user, got, err, want)
		}
	}
	// names: the nodes that exist (a retired one too), none for the gone and none for nothing
	names, err := s.NodeNames(ctx, []string{"nod_h1", "nod_h2", "nod_gone"})
	if err != nil || len(names) != 2 || names["nod_h1"] != "de1" || names["nod_h2"] != "nl1" {
		t.Errorf("names: %v %v", names, err)
	}
	if names, err := s.NodeNames(ctx, nil); err != nil || len(names) != 0 {
		t.Errorf("no ids: %v %v", names, err)
	}
	// the plain journal has the attempts and the same order, and nothing of the text in what it hands out
	plain, err := s.UserNoticeLog(ctx, "hu", false, 0, "", 50)
	if err != nil || len(plain) != 5 || plain[0].ID != "h5" || plain[0].Attempts != 3 || plain[3].Attempts != 5 {
		t.Fatalf("journal: %+v %v", plain, err)
	}
	for _, f := range reflect.VisibleFields(reflect.TypeOf(UserNoticeLogEntry{})) {
		if strings.Contains(f.Name, "Param") || strings.Contains(f.Name, "Text") || strings.Contains(f.Name, "Node") || strings.Contains(f.Name, "Ref") {
			t.Errorf("the journal entry has a field %s", f.Name)
		}
	}
	// what the sender used is merged into the parameters by the write that gives the result, and nothing else changes
	exec(`UPDATE user_notice SET lease_id = 'lease', lease_until = 99 WHERE id = 'h4'`)
	if ok, err := s.FinishUserNoticeWith(ctx, "h4", "lease", time.Unix(5000, 0), "sent", 1, "{}", map[string]any{"incident_template": 2, "incident_own": ""}); err != nil || !ok {
		t.Fatalf("finish: %v %v", ok, err)
	}
	if rows, _ := s.UserNoticeHistoryLog(ctx, "hu", false, 0, "", 50); rows[1].ID != "h4" || rows[1].Result != "sent" || !jsonEqual(rows[1].ParamsJSON, `{"incident_template":2,"incident_own":""}`) {
		t.Errorf("h4: %+v", rows[1])
	}
	exec(`UPDATE user_notice SET lease_id = 'lease', lease_until = 99 WHERE id = 'h5'`) // h5 is finished already: the lease does not count
	if ok, err := s.FinishUserNoticeWith(ctx, "h5", "lease", time.Unix(5000, 0), "sent", 1, "{}", map[string]any{"x": 1}); err != nil || ok {
		t.Errorf("a finished notice was finished again: %v %v", ok, err)
	}
}

func jsonEqual(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}
