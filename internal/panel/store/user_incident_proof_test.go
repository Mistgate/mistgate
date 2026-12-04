package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestResolveUserIncidentSettings(t *testing.T) {
	def := ResolveUserIncidentSettings(nil)
	if def.OpenAfter != 10*time.Minute || def.Recover != 5*time.Minute || def.Cooldown != time.Hour || def.Template != 1 || def.Own != "" {
		t.Fatal(def)
	}
	got := ResolveUserIncidentSettings(map[string]string{"incidents": `{"open_after_min":240,"recover_min":0,"cooldown_min":1440,"template":3,"own":"hello"}`})
	if got.OpenAfter != 240*time.Minute || got.Recover != 0 || got.Cooldown != 1440*time.Minute || got.Template != 3 || got.Own != "hello" {
		t.Fatal(got)
	}
	got = ResolveUserIncidentSettings(map[string]string{"incidents": `{"open_after_min":0,"recover_min":61,"cooldown_min":-1,"template":4}`})
	if got != def {
		t.Fatal(got)
	}
	for _, text := range []string{"HTTP://x", "HTTPS://x", "WWW.x", "T.ME/x", "TG://x", strings.Repeat("x", 301)} {
		b, _ := jsonMarshalIncident(text)
		if got := ResolveUserIncidentSettings(map[string]string{"incidents": b}); got.Own != "" {
			t.Fatalf("accepted %q", text)
		}
	}
}

func jsonMarshalIncident(s string) (string, error) {
	b, err := json.Marshal(map[string]string{"own": s})
	return string(b), err
}

func userIncidentProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	n := now.Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if work, err := st.UserIncidentWork(ctx, now); err != nil || work {
		t.Fatalf("empty work: %v %v", work, err)
	}
	if err := st.Access().CreateProfile(ctx, AccessProfile{ID: "prf_inc", Protocol: "awg", Name: "incident", SettingsJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_inc", Name: "incident", ProfileIDs: []string{"prf_inc"}, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES (?, ?, ?, 'active', 1, ?)`, "nod_i"+id, id, id+".example.com", n-1200)
		exec(`INSERT INTO inbound (id,profile_id,node_id,created_at,updated_at) VALUES (?, 'prf_inc', ?, 1, 1)`, "inb_i"+id, "nod_i"+id)
	}
	for _, id := range []string{"a", "off", "old", "disabled"} {
		u := "usr_i" + id
		exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES (?,?,'grp_inc',1,1,?,x'01',1)`, u, u, []byte(u))
		link := n - 2000
		if id == "old" {
			link = n - 100
		}
		exec(`INSERT INTO user_telegram_chat (id,user_id,chat_mac,chat_enc,lang,linked_at) VALUES (?,?,?,x'01','en',?)`, "chat_"+u, u, []byte(u), link)
		exec(`INSERT INTO device (id,user_id,hwid_hash,kind,first_seen_at,last_seen_at,created_at) VALUES (?,?,?,'key',1,1,1)`, "dev_"+u, u, []byte(u))
		exec(`INSERT INTO device_credential (id,device_id,user_id,protocol,profile_id,path,secret_enc,data_json,config_epoch,created_at) VALUES (?,?,?,'awg','prf_inc','',x'01','{}',0,1)`, "cred_"+u, "dev_"+u, u)
	}
	exec(`INSERT INTO user_notify_override (user_id,key,value_json) VALUES ('usr_ioff','notice_off','["incident_all_down"]')`)
	exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alert_a','node_down',3,'nod_ia','t',?,?,1,?)`, n-1200, n-1200, n-1200)
	kind := UserNoticeKindSettings{Mode: "ask", Channels: 1, Loud: true}
	set := ResolveUserIncidentSettings(nil)
	run := func(at time.Time, k UserNoticeKindSettings, s UserIncidentSettings) (int64, int64, int64) {
		t.Helper()
		a, b, c, err := st.ProduceUserIncidents(ctx, at, 100, k, s)
		if err != nil {
			t.Fatal(err)
		}
		return a, b, c
	}
	if a, _, _ := run(now, kind, set); a != 0 {
		t.Fatal("one node alive", a)
	}
	exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alert_b','no_traffic',3,'nod_ib','t',?,?,1,?)`, n-5000, n-300, n-300)
	if a, _, _ := run(now, kind, set); a != 0 {
		t.Fatal("too recent", a)
	}
	exec(`UPDATE health_alert SET opened_at = ? WHERE id = 'alert_b'`, n-900)
	// A node that dropped long ago whose alert opened (again) a moment ago has been down for that moment only.
	exec(`UPDATE health_alert SET opened_at = ? WHERE id = 'alert_a'`, n-300)
	if a, _, _ := run(now, kind, set); a != 0 {
		t.Fatal("node_down episode too recent", a)
	}
	exec(`UPDATE health_alert SET opened_at = ? WHERE id = 'alert_a'`, n-1200)
	off := kind
	off.Mode = "off"
	if a, _, _ := run(now, off, set); a != 0 {
		t.Fatal("off", a)
	}
	if a, _, _ := run(now, kind, set); a != 2 {
		t.Fatal("opened", a)
	}
	if a, b, c := run(now, kind, set); a != 0 || b != 0 || c != 0 {
		t.Fatal("repeat", a, b, c)
	}
	var approval string
	if err := st.R.QueryRowContext(ctx, `SELECT n.approval FROM user_incident i JOIN user_notice n ON n.id=i.notice_id WHERE i.user_id='usr_ia'`).Scan(&approval); err != nil || approval != "pending" {
		t.Fatal(approval, err)
	}
	exec(`UPDATE user_notice SET approval='', done_at=?,result='sent',tg_message_refs='{"chat_usr_ia":42}' WHERE id=(SELECT notice_id FROM user_incident WHERE user_id='usr_ia')`, n)
	exec(`UPDATE user_notice SET approval='', done_at=?,result='sent',tg_message_refs='{"chat_usr_idisabled":43}' WHERE id=(SELECT notice_id FROM user_incident WHERE user_id='usr_idisabled')`, n)
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_b'`, n-299)
	if _, b, _ := run(now, kind, set); b != 0 {
		t.Fatal("recovered too soon", b)
	}
	exec(`UPDATE user SET disabled=1 WHERE id='usr_idisabled'`)
	if _, b, c := run(now, kind, set); b != 1 || c != 0 {
		t.Fatal("disabled", b, c)
	}
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_b'`, n-300)
	if _, b, c := run(now, kind, set); b != 1 || c != 1 {
		t.Fatal("recovered", b, c)
	}
	if a, b, c := run(now, kind, set); a != 0 || b != 0 || c != 0 {
		t.Fatal("repeat resolution", a, b, c)
	}
	exec(`UPDATE health_alert SET resolved_at=0, opened_at=? WHERE id='alert_b'`, n-900)
	if a, _, _ := run(now.Add(time.Minute), kind, set); a != 0 {
		t.Fatal("cooldown", a)
	}
	exec(`UPDATE user SET disabled=0 WHERE id='usr_idisabled'`)
	zero := set
	zero.Recover = 0
	zero.Cooldown = 0
	if a, _, _ := run(now.Add(time.Second), kind, zero); a != 2 {
		t.Fatal("reopen", a)
	}
	exec(`UPDATE user_notice SET tg_message_refs='{"x":1}' WHERE result='' AND kind='incident_all_down'`)
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_b'`, n+2)
	// The two new incidents close (zero recover); their originals are unsent, so no edit row, and the first incident of the person
	// who was switched off and on again closed because they were off ("inactive"), which is never told as "restored".
	if _, b, c := run(now.Add(2*time.Second), kind, zero); b != 2 || c != 0 {
		t.Fatal("zero recover or unsent edit", b, c)
	}
	// The node falls again (the same alert row opens a new episode, first_seen stays old) and ends again, before the originals are
	// sent: the incidents closed by a recovery, but the node was down since, so nobody is told "restored".
	exec(`UPDATE health_alert SET resolved_at=0, resolution='', opened_at=? WHERE id='alert_b'`, n+10)
	exec(`UPDATE health_alert SET resolved_at=?, resolution='cleared' WHERE id='alert_b'`, n+20)
	exec(`UPDATE user_notice SET approval='', done_at=?, result='sent' WHERE result='' AND kind='incident_all_down'`, n+30)
	if _, _, c := run(now.Add(time.Minute), kind, zero); c != 0 {
		t.Fatal("edit after a new episode", c)
	}
	userIncidentServersProof(t, st)
	// Two people who were switched off, whose node works: with a page of one, the first is closed as "inactive" and the second waits
	// for the next call; it is not closed as "recovered" meanwhile (it would be told "restored" when switched on again).
	exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES ('nod_l','l','l.example.com','active',1,?)`, n)
	for _, id := range []string{"ul1", "ul2"} {
		exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at,disabled) VALUES (?,?,'grp_inc',1,1,?,x'01',1,1)`, "usr_"+id, id, []byte(id))
		exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES (?,?,?,'["nod_l"]')`, "ui_"+id, "usr_"+id, n-100)
	}
	closedBy := func() string {
		t.Helper()
		var got string
		if err := st.R.QueryRowContext(ctx, `SELECT coalesce(group_concat(closed_by || '/' || (resolved_at > 0), ' '), '') FROM (SELECT closed_by, resolved_at FROM user_incident WHERE id IN ('ui_ul1','ui_ul2') ORDER BY closed_by DESC)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if _, _, _, err := st.ProduceUserIncidents(ctx, now, 1, kind, set); err != nil {
		t.Fatal(err)
	}
	if got := closedBy(); got != "inactive/1 /0" {
		t.Fatalf("a page of one closed %q, want one inactive and one open", got)
	}
	if _, _, _, err := st.ProduceUserIncidents(ctx, now, 1, kind, set); err != nil {
		t.Fatal(err)
	}
	if got := closedBy(); got != "inactive/1 inactive/1" {
		t.Fatalf("the next page closed %q, want both inactive", got)
	}
	// Open or just closed incidents are worked on without a chat in the system (the chats may all have gone); not for ever.
	exec(`UPDATE user_incident SET resolved_at = 1`)
	exec(`UPDATE user_incident SET resolved_at = 0 WHERE id = (SELECT id FROM user_incident LIMIT 1)`)
	exec(`DELETE FROM user_telegram_chat`)
	if work, err := st.UserIncidentWork(ctx, now); err != nil || !work {
		t.Fatal("open incident without chats", work, err)
	}
	exec(`UPDATE user_incident SET resolved_at = ? WHERE resolved_at = 0`, n)
	if work, err := st.UserIncidentWork(ctx, now.Add(30*time.Minute)); err != nil || !work {
		t.Fatal("closed within the hour without chats", work, err)
	}
	if work, err := st.UserIncidentWork(ctx, now.Add(1000*time.Hour)); err != nil || work {
		t.Fatal("nothing to do without chats", work, err)
	}
}

// userIncidentServersProof: which servers are a person's, one condition of accHasCredentialSQL per person. Every person but s0 has
// the alive server sy taken away by something (a user_node list, a profile-bound key, a group that has sy disabled, a revoked key
// or device) or has only down servers, so each of them must get an incident; sw (retired) and sv (inbound off) never count.
func userIncidentServersProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	n := now.Unix()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, p := range []string{"prf_s1", "prf_s2"} {
		if err := st.Access().CreateProfile(ctx, AccessProfile{ID: p, Protocol: "awg", Name: p, SettingsJSON: "{}", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range []string{"grp_s", "grp_h"} {
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: g, Name: g, ProfileIDs: []string{"prf_s1", "prf_s2"}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, nd := range []struct{ id, state, profile string }{{"sx", "active", "prf_s1"}, {"sx2", "active", "prf_s1"}, {"sy", "active", "prf_s2"}, {"sw", "retired", "prf_s2"}, {"sv", "active", "prf_s2"}} {
		exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES (?, ?, ?, ?, 1, ?)`, "nod_"+nd.id, nd.id, nd.id+".example.com", nd.state, n-1200)
		exec(`INSERT INTO inbound (id,profile_id,node_id,enabled,created_at,updated_at) VALUES (?, ?, ?, ?, 1, 1)`, "inb_"+nd.id, nd.profile, "nod_"+nd.id, map[bool]int{true: 0, false: 1}[nd.id == "sv"])
	}
	exec(`INSERT INTO user_group_disabled_node (group_id,node_id) VALUES ('grp_h','nod_sy')`)
	for _, nd := range []string{"sx", "sx2"} {
		exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES (?,'node_down',3,?,'t',?,?,1,?)`, "alert_"+nd, "nod_"+nd, n-1200, n-1200, n-1200)
	}
	// id, group, all_nodes, user_node list, then the keys: profile ("" = any), revoked key, revoked device
	type key struct {
		profile       string
		revokedKey    bool
		revokedDevice bool
	}
	people := []struct {
		id, group string
		allNodes  int
		nodes     []string
		keys      []key
	}{
		{"s0", "grp_s", 1, nil, []key{{}}},
		{"s1", "grp_s", 0, []string{"sx", "sx2"}, []key{{}}},
		{"s2", "grp_s", 1, nil, []key{{profile: "prf_s1"}}},
		{"s3", "grp_h", 1, nil, []key{{}}},
		{"s4", "grp_s", 1, nil, []key{{profile: "prf_s1"}, {profile: "prf_s2", revokedKey: true}}},
		{"s5", "grp_s", 1, nil, []key{{profile: "prf_s1"}, {profile: "prf_s2", revokedDevice: true}}},
		{"s6", "grp_s", 0, []string{"sx", "sw", "sv"}, []key{{}}},
		{"s7", "grp_s", 0, nil, []key{{}}},
	}
	for _, p := range people {
		u := "usr_" + p.id
		exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES (?,?,?,?,1,?,x'01',1)`, u, u, p.group, p.allNodes, []byte(u))
		exec(`INSERT INTO user_telegram_chat (id,user_id,chat_mac,chat_enc,lang,linked_at) VALUES (?,?,?,x'01','en',?)`, "chat_"+u, u, []byte(u), n-2000)
		for _, nd := range p.nodes {
			exec(`INSERT INTO user_node (user_id,node_id) VALUES (?,?)`, u, "nod_"+nd)
		}
		for i, k := range p.keys {
			dev, cred := fmt.Sprintf("dev_%s_%d", u, i), fmt.Sprintf("cred_%s_%d", u, i)
			exec(`INSERT INTO device (id,user_id,hwid_hash,kind,first_seen_at,last_seen_at,created_at,revoked_at) VALUES (?,?,?,'key',1,1,1,?)`, dev, u, []byte(dev), map[bool]any{true: 1, false: nil}[k.revokedDevice])
			var profile any
			if k.profile != "" {
				profile = k.profile
			}
			exec(`INSERT INTO device_credential (id,device_id,user_id,protocol,profile_id,path,secret_enc,data_json,config_epoch,created_at,revoked_at) VALUES (?,?,?,'awg',?,'',x'01','{}',0,1,?)`, cred, dev, u, profile, map[bool]any{true: 1, false: nil}[k.revokedKey])
		}
	}
	kind := UserNoticeKindSettings{Mode: "auto", Channels: 1}
	set := ResolveUserIncidentSettings(nil)
	open := func(at time.Time, set UserIncidentSettings) string {
		t.Helper()
		if _, _, _, err := st.ProduceUserIncidents(ctx, at, 100, kind, set); err != nil {
			t.Fatal(err)
		}
		rows, err := st.R.QueryContext(ctx, `SELECT user_id FROM user_incident WHERE user_id LIKE 'usr_s%' AND resolved_at = 0 ORDER BY user_id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			got = append(got, strings.TrimPrefix(id, "usr_"))
		}
		return strings.Join(got, " ")
	}
	const want = "s1 s2 s3 s4 s5 s6"
	if got := open(now, set); got != want {
		t.Fatalf("incidents of the people whose servers are down = %q, want %q", got, want)
	}
	edits := func() (c int) {
		t.Helper()
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM user_notice WHERE dedupe LIKE 'incident_all_down:%:resolved' AND user_id LIKE 'usr_s%'`).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	// A retired node is no proof of recovery: sx2 leaves long ago, sx is still down, so nobody's incident closes.
	exec(`UPDATE node SET state = 'retired' WHERE id = 'nod_sx2'`)
	exec(`UPDATE health_alert SET resolved_at = ?, resolution = 'node_retired' WHERE id = 'alert_sx2'`, n-9000)
	if got := open(now, set); got != want {
		t.Fatalf("incidents after a node retired = %q, want %q", got, want)
	}
	// An alert that ended as superseded (the panel is blind) is not the node coming back, however long ago it ended.
	later := now.Add(1000 * time.Second)
	exec(`UPDATE health_alert SET resolved_at = ?, resolution = 'superseded' WHERE id = 'alert_sx'`, n+100)
	if got := open(later, set); got != want {
		t.Fatalf("incidents after a superseded alert = %q, want %q", got, want)
	}
	sent := func(done int64) {
		t.Helper()
		exec(`UPDATE user_notice SET approval='', done_at=?, result='sent', tg_message_refs='{"x":1}' WHERE kind='incident_all_down' AND user_id LIKE 'usr_s%' AND result = ''`, done)
	}
	at := func(sec int64) time.Time { return now.Add(time.Duration(sec) * time.Second) }
	noCooldown := set
	noCooldown.Cooldown = 0
	// Nothing came to end it, for over an hour: the incident does not stay open for ever, and closes without a word.
	sent(n)
	if got := open(at(4000), set); got != "" || edits() != 0 {
		t.Fatalf("incidents forgotten for an hour = %q, edit rows = %d (want none and 0)", got, edits())
	}
	// The next outage; its end is real: everyone's incident closes, and each person gets the edit row.
	exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alert_sx_c','node_down',3,'nod_sx','t',?,?,1,?)`, n+4100, n+4100, n+4100)
	if got := open(at(5000), noCooldown); got != want {
		t.Fatalf("incidents of the second outage = %q, want %q", got, want)
	}
	sent(n + 5000)
	exec(`UPDATE health_alert SET resolved_at = ?, resolution = 'cleared' WHERE id = 'alert_sx_c'`, n+5100)
	if got := open(at(5500), set); got != "" || edits() != 6 {
		t.Fatalf("incidents after the node returned = %q, edit rows = %d", got, edits())
	}
	// Down again, and then the node leaves the fleet: the incidents close without a word.
	exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('alert_sx_d','node_down',3,'nod_sx','t',?,?,1,?)`, n+5600, n+5600, n+5600)
	if got := open(at(7000), noCooldown); got != want {
		t.Fatalf("incidents of the third outage = %q, want %q", got, want)
	}
	sent(n + 7000)
	exec(`UPDATE node SET state = 'retired' WHERE id = 'nod_sx'`)
	exec(`UPDATE health_alert SET resolved_at = ?, resolution = 'node_retired' WHERE id = 'alert_sx_d'`, n+7050)
	if got := open(at(7100), noCooldown); got != "" || edits() != 6 {
		t.Fatalf("incidents of a fleet that left = %q, edit rows = %d (want none open and 6, the second outage's)", got, edits())
	}
}
