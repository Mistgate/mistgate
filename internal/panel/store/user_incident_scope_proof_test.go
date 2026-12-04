package store

import (
	"context"
	"testing"
	"time"
)

func userIncidentScopeProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, id := range []string{"g", "other"} {
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "scope_" + id, Name: id, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "a2", "b", "c", "d", "off", "nochat", "disabled", "late"} {
		group := "scope_g"
		if id == "c" || id == "d" {
			group = "scope_other"
		}
		u := "scope_" + id
		exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES (?,?,?,1,1,?,x'01',1)`, u, u, group, []byte(u))
		if id != "nochat" {
			linked := now.Unix() - 100
			if id == "late" {
				linked = now.Unix() + 1000
			}
			exec(`INSERT INTO user_telegram_chat (id,user_id,chat_mac,chat_enc,lang,linked_at) VALUES (?,?,?,x'01','en',?)`, "chat_"+u, u, []byte(u), linked)
		}
	}
	exec(`INSERT INTO user_extra_group (user_id,group_id) VALUES ('scope_c','scope_g')`)
	exec(`INSERT INTO user_notify_override (user_id,key,value_json) VALUES ('scope_off','notice_off','["incident_all_down"]')`)
	exec(`UPDATE user SET disabled=1 WHERE id='scope_disabled'`)
	exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES ('scope_node','node','node.example.com','active',1,1)`)
	exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES ('scope_alert','no_traffic',3,'scope_node','t',1,1,1,1)`)
	exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('scope_hard','scope_a',?,'["scope_node"]')`, now.Unix())
	kind := UserNoticeKindSettings{Mode: "auto", Channels: 1, Loud: true}
	set := ResolveUserIncidentSettings(nil)
	run := func(at time.Time) (int64, int64, int64) {
		t.Helper()
		a, b, c, err := st.ProduceUserIncidents(ctx, at, 100, kind, set)
		if err != nil {
			t.Fatal(err)
		}
		return a, b, c
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if a, _, _ := run(now); a != 0 {
		t.Fatal("affected scope", a)
	}
	set.Scope = "group"
	if a, _, _ := run(now); a != 3 {
		t.Fatal("group opened", a)
	}
	for _, id := range []string{"b", "c", "a2"} {
		if n := count(`SELECT count(*) FROM user_incident i JOIN user_notice n ON n.id=i.notice_id WHERE i.user_id=? AND i.soft=1 AND n.params_json=? AND n.loud=0`, "scope_"+id, UserIncidentSoftParams); n != 1 {
			t.Fatal(id, n)
		}
	}
	for _, id := range []string{"a", "d", "off", "nochat", "disabled", "late"} {
		if n := count(`SELECT count(*) FROM user_incident WHERE user_id=? AND soft=1`, "scope_"+id); n != 0 {
			t.Fatal(id, n)
		}
	}
	if a, b, c := run(now); a != 0 || b != 0 || c != 0 {
		t.Fatal("repeat", a, b, c)
	}
	// An open soft incident and an open hard incident can coexist, but two soft incidents cannot.
	exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('scope_upgrade','scope_b',?,'["scope_node"]')`, now.Unix())
	if _, err := st.W.ExecContext(ctx, `INSERT INTO user_incident (id,user_id,opened_at,nodes_json,soft) VALUES ('scope_duplicate','scope_b',?,'[]',1)`, now.Unix()); err == nil {
		t.Fatal("duplicate soft incident accepted")
	}
	if _, b, c := run(now); b != 1 || c != 0 {
		t.Fatal("upgrade", b, c)
	}
	if n := count(`SELECT count(*) FROM user_incident WHERE user_id='scope_b' AND soft=1 AND closed_by='silent'`); n != 1 {
		t.Fatal("upgrade closure", n)
	}
	set.Scope = "all"
	if a, _, _ := run(now); a != 1 {
		t.Fatal("all opened", a)
	}
	if n := count(`SELECT count(*) FROM user_incident WHERE user_id='scope_d' AND soft=1 AND resolved_at=0`); n != 1 {
		t.Fatal("all audience", n)
	}
	// Sent warnings receive an edit only after the last covering incident recovers.
	exec(`UPDATE user_notice SET result='sent',done_at=?,tg_message_refs='{"chat":42}' WHERE incident_id IN (SELECT id FROM user_incident WHERE soft=1 AND resolved_at=0)`, now.Unix())
	exec(`UPDATE user_incident SET resolved_at=?,closed_by='recovered' WHERE id='scope_hard'`, now.Unix()+1)
	if _, _, c := run(now.Add(time.Second)); c != 0 {
		t.Fatal("premature edits", c)
	}
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='scope_alert'`, now.Unix()+2)
	set.Recover = 0
	if _, b, c := run(now.Add(2 * time.Second)); b < 1 || c < 1 {
		t.Fatal("recovery", b, c)
	}
	if n := count(`SELECT count(*) FROM user_incident WHERE user_id='scope_c' AND soft=1 AND closed_by='recovered'`); n != 1 {
		t.Fatal("soft recovery", n)
	}
	// A new covering incident during the cooldown does not open another warning.
	exec(`UPDATE health_alert SET resolved_at=0 WHERE id='scope_alert'`)
	exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('scope_new','scope_a',?,'["scope_node"]')`, now.Unix()+3)
	if a, _, _ := run(now.Add(3 * time.Second)); a != 0 {
		t.Fatal("soft cooldown", a)
	}
	if n := count(`SELECT count(*) FROM user_incident WHERE user_id='scope_c' AND soft=1`); n != 1 {
		t.Fatal("duplicate episode", n)
	}
	// After the cooldown, an inactive covering person closes the episode silently.
	exec(`UPDATE user_incident SET resolved_at=?,closed_by='inactive' WHERE id='scope_new'`, now.Unix()+4)
	exec(`INSERT INTO user_incident (id,user_id,opened_at,nodes_json) VALUES ('scope_inactive','scope_a',?,'["scope_node"]')`, now.Unix()+4000)
	if a, _, _ := run(now.Add(4000 * time.Second)); a == 0 {
		t.Fatal("new episode did not open")
	}
	exec(`UPDATE user SET disabled=1 WHERE id='scope_a'`)
	if _, _, c := run(now.Add(4001 * time.Second)); c != 0 {
		t.Fatal("inactive edits", c)
	}
	if n := count(`SELECT count(*) FROM user_incident WHERE user_id='scope_c' AND soft=1 AND closed_by='silent'`); n != 1 {
		t.Fatal("inactive closure", n)
	}
}

// userIncidentScopeFleetProof runs the detector on a real fleet: b keeps a server (node h) of its own and is warned by the incidents
// of a (group g), a3 (group g3) and a2 (group g2), whose servers differ.
func userIncidentScopeFleetProof(t *testing.T, st *Store) {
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
	count := func(q string, args ...any) int {
		t.Helper()
		var c int
		if err := st.R.QueryRowContext(ctx, q, args...).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, s := range []string{"g", "g2", "g3", "h"} {
		if err := st.Access().CreateProfile(ctx, AccessProfile{ID: "prf_f" + s, Protocol: "awg", Name: "f" + s, SettingsJSON: "{}", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.Access().CreateGroup(ctx, AccessGroup{ID: "grp_f" + s, Name: "f" + s, ProfileIDs: []string{"prf_f" + s}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO node (id,name,address,state,created_at,last_seen_at) VALUES (?, ?, ?, 'active', 1, ?)`, "nod_f"+s, s, s+".example.com", n-1200)
		exec(`INSERT INTO inbound (id,profile_id,node_id,created_at,updated_at) VALUES (?, ?, ?, 1, 1)`, "inb_f"+s, "prf_f"+s, "nod_f"+s)
	}
	for id, group := range map[string]string{"a": "grp_fg", "a2": "grp_fg2", "a3": "grp_fg3", "b": "grp_fh"} {
		u := "usr_f" + id
		exec(`INSERT INTO user (id,name,group_id,all_nodes,period_start,sub_token_hash,sub_token_enc,created_at) VALUES (?,?,?,1,1,?,x'01',1)`, u, u, group, []byte(u))
		exec(`INSERT INTO user_telegram_chat (id,user_id,chat_mac,chat_enc,lang,linked_at) VALUES (?,?,?,x'01','en',?)`, "chat_"+u, u, []byte(u), n-2000)
		exec(`INSERT INTO device (id,user_id,hwid_hash,kind,first_seen_at,last_seen_at,created_at) VALUES (?,?,?,'key',1,1,1)`, "dev_"+u, u, []byte(u))
		exec(`INSERT INTO device_credential (id,device_id,user_id,protocol,profile_id,path,secret_enc,data_json,config_epoch,created_at) VALUES (?,?,?,'awg',NULL,'',x'01','{}',0,1)`, "cred_"+u, "dev_"+u, u)
	}
	exec(`INSERT INTO user_extra_group (user_id,group_id) VALUES ('usr_fb','grp_fg'), ('usr_fb','grp_fg2'), ('usr_fb','grp_fg3')`)
	alert := func(id, node string) {
		t.Helper()
		exec(`INSERT INTO health_alert (id,kind,severity,node_id,title_key,first_seen,last_seen,created_at,opened_at) VALUES (?,'node_down',3,?,'t',?,?,1,?)`, id, node, n-1200, n-1200, n-1200)
	}
	kind := UserNoticeKindSettings{Mode: "auto", Channels: 1, Loud: true}
	set := ResolveUserIncidentSettings(nil)
	set.Scope = "group"
	set.Recover = 0
	run := func(sec int64) (int64, int64, int64) {
		t.Helper()
		a, b, c, err := st.ProduceUserIncidents(ctx, now.Add(time.Duration(sec)*time.Second), 100, kind, set)
		if err != nil {
			t.Fatal(err)
		}
		return a, b, c
	}
	soft := func(where string) int {
		return count(`SELECT count(*) FROM user_incident WHERE user_id='usr_fb' AND soft=1 ` + where)
	}
	restored := func() int {
		return count(`SELECT count(*) FROM user_notice WHERE dedupe LIKE 'incident_all_down:%:resolved' AND user_id='usr_fb'`)
	}

	// a falls: a gets the incident, b a soft one, a2 and a3 nothing (their servers are up).
	alert("alert_fg", "nod_fg")
	if a, _, _ := run(0); a != 2 {
		t.Fatal("first tick", a)
	}
	if soft("") != 1 || count(`SELECT count(*) FROM user_incident WHERE user_id IN ('usr_fa2','usr_fa3') OR (user_id='usr_fa' AND soft=1)`) != 0 {
		t.Fatal("soft rows")
	}
	// a recovers in the very tick a3 falls: b is still covered, so it is not told "restored" (the soft close runs after the hard
	// opening).
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_fg'`, n+30)
	alert("alert_fg3", "nod_fg3")
	if a, b, _ := run(60); a != 1 || b != 1 || soft("AND resolved_at=0") != 1 || soft("") != 1 {
		t.Fatal("a recovered as a3 fell", a, b)
	}
	// a2 falls a tick later: b is warned already and gets no second message.
	alert("alert_fg2", "nod_fg2")
	if a, _, _ := run(120); a != 1 {
		t.Fatal("second affected person", a)
	}
	if soft("") != 1 || count(`SELECT count(*) FROM user_notice WHERE user_id='usr_fb'`) != 1 {
		t.Fatal("second message for b")
	}
	exec(`UPDATE user_notice SET result='sent',done_at=?,tg_message_refs='{"chat":42}' WHERE result=''`, n)
	// a3 recovers while a2 is still down: b stays warned. a2 recovers: b hears "restored".
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_fg3'`, n+150)
	if _, b, _ := run(200); b != 1 || soft("AND resolved_at=0") != 1 || restored() != 0 {
		t.Fatal("a3 recovered", b)
	}
	exec(`UPDATE health_alert SET resolved_at=? WHERE id='alert_fg2'`, n+250)
	if _, b, _ := run(300); b != 2 || soft("AND closed_by='recovered'") != 1 || restored() != 1 {
		t.Fatal("a2 recovered", b)
	}
	// Within the soft cooldown every server of b falls: the hard incident of b opens all the same.
	for _, node := range []string{"fh", "fg", "fg2", "fg3"} {
		alert("alert_again_"+node, "nod_"+node)
	}
	if a, _, _ := run(400); a != 1 {
		t.Fatal("hard in the soft cooldown", a)
	}
	if count(`SELECT count(*) FROM user_incident WHERE user_id='usr_fb' AND soft=0 AND resolved_at=0`) != 1 || soft("") != 1 {
		t.Fatal("hard of b")
	}
}
