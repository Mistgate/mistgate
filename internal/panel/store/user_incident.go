package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const UserIncidentsSettingKey = "incidents"

// userIncidentEditWindow is how long after an incident closed its message may still be edited to "restored": the detector looks at
// the incidents closed within it, and the retention of the journal keeps their messages.
const userIncidentEditWindow = time.Hour

// UserIncidentSoftParams is the params_json of the notice of a soft incident: the warning to a person who is not hit but whose
// group or fleet is. The sender reads it for the soft text, and the owner's card counts these people as informed.
const UserIncidentSoftParams = `{"soft":1}`

type UserIncidentSettings struct {
	OpenAfter, Recover, Cooldown time.Duration
	Template                     int
	Own                          string
	Scope                        string
}

func ResolveUserIncidentSettings(global map[string]string) UserIncidentSettings {
	out := UserIncidentSettings{OpenAfter: DefaultUserIncidentThreshold, Recover: DefaultUserIncidentMinimumDuration, Cooldown: DefaultUserIncidentCooldown, Template: 1, Scope: "affected"}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(global[UserIncidentsSettingKey]), &fields) != nil {
		return out
	}
	var v struct {
		Open, Recover, Cooldown, Template *int
		Own, Scope                        *string
	}
	_ = json.Unmarshal(fields["open_after_min"], &v.Open)
	_ = json.Unmarshal(fields["recover_min"], &v.Recover)
	_ = json.Unmarshal(fields["cooldown_min"], &v.Cooldown)
	_ = json.Unmarshal(fields["template"], &v.Template)
	_ = json.Unmarshal(fields["own"], &v.Own)
	_ = json.Unmarshal(fields["scope"], &v.Scope)
	if v.Open != nil && *v.Open >= 1 && *v.Open <= 240 {
		out.OpenAfter = time.Duration(*v.Open) * time.Minute
	}
	if v.Recover != nil && *v.Recover >= 0 && *v.Recover <= 60 {
		out.Recover = time.Duration(*v.Recover) * time.Minute
	}
	if v.Cooldown != nil && *v.Cooldown >= 0 && *v.Cooldown <= 1440 {
		out.Cooldown = time.Duration(*v.Cooldown) * time.Minute
	}
	if v.Template != nil && *v.Template >= 1 && *v.Template <= 3 {
		out.Template = *v.Template
	}
	if v.Own != nil && validIncidentOwn(*v.Own) {
		out.Own = *v.Own
	}
	if v.Scope != nil && validIncidentScope(*v.Scope) {
		out.Scope = *v.Scope
	}
	return out
}

func validIncidentOwn(own string) bool {
	if utf8.RuneCountInString(own) > 300 {
		return false
	}
	return !UserTextHasLink(own)
}

// UserTextHasLink: the text holds a link, or something Telegram turns into one. The bot of the people never sends one (the incident's
// own words and, to Telegram, a broadcast). Besides the schemes and www., a bare domain counts: an ASCII label, a dot and a top-level
// domain of two or more ASCII letters, all lower case or all upper case, with a word boundary on both sides ("example.com",
// "a.example.com/x", "mail me@example.org"). What looks like a domain and is not stays free: "v2.0", "5.5", "т.е.", "e.g.", "Mr.Smith",
// and the names of files and of tools that no top-level domain bears (userTextNotTLD: "Node.js", "app.json"). Scanned by hand: no regexp
// in the edge Workers.
func UserTextHasLink(text string) bool {
	lower := strings.ToLower(text)
	for _, link := range []string{"http://", "https://", "www.", "t.me/", "tg://"} {
		if strings.Contains(lower, link) {
			return true
		}
	}
	rs := []rune(text)
	word := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	ascii := func(r rune) bool { return r < 0x80 && (r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r)) }
	for i, r := range rs {
		if r != '.' {
			continue
		}
		j := i // the label before the dot
		for j > 0 && ascii(rs[j-1]) {
			j--
		}
		if j == i || (j > 0 && word(rs[j-1])) || rs[j] == '-' { // none, glued to a letter of another script or to "_", or starts with a hyphen
			continue
		}
		k := i + 1 // the top-level domain after it
		for k < len(rs) && rs[k] < 0x80 && unicode.IsLetter(rs[k]) {
			k++
		}
		tld := string(rs[i+1 : k])
		if k-i-1 < 2 || (k < len(rs) && (word(rs[k]) || rs[k] == '-')) || (tld != strings.ToLower(tld) && tld != strings.ToUpper(tld)) {
			continue
		}
		if !strings.Contains(userTextNotTLD, " "+strings.ToLower(tld)+" ") {
			return true
		}
	}
	return false
}

// userTextNotTLD are the endings of names that are not top-level domains, so that "Node.js" and "app.json" are not read as addresses.
const userTextNotTLD = " js ts jsx tsx mjs cjs json txt yml yaml xml css html htm php exe dll log cfg conf ini png jpg jpeg gif svg pdf doc docx xls xlsx tar gz bat cpp "

func validIncidentScope(scope string) bool {
	return scope == "affected" || scope == "group" || scope == "all"
}

// ValidUserIncidentSettings checks the values before writing and names the invalid field.
func ValidUserIncidentSettings(v UserIncidentSettings) error {
	for _, f := range []struct {
		name            string
		value, min, max time.Duration
	}{
		{"open_after_min", v.OpenAfter, time.Minute, 240 * time.Minute},
		{"recover_min", v.Recover, 0, 60 * time.Minute},
		{"cooldown_min", v.Cooldown, 0, 1440 * time.Minute},
	} {
		if f.value < f.min || f.value > f.max || f.value%time.Minute != 0 {
			return UserNoticeValueError{f.name + "_invalid"}
		}
	}
	if v.Template < 1 || v.Template > 3 {
		return UserNoticeValueError{"template_invalid"}
	}
	if !validIncidentOwn(v.Own) {
		return UserNoticeValueError{"own_invalid"}
	}
	if !validIncidentScope(v.Scope) {
		return UserNoticeValueError{"scope_invalid"}
	}
	return nil
}

// UserIncidentWork is the early exit of the tick, one read: a reachable person and a node that is down may get an incident, and
// an incident that is open or closed within the hour has to be closed or edited, chats or not.
func (s *Store) UserIncidentWork(ctx context.Context, now time.Time) (bool, error) {
	var work bool
	err := s.R.QueryRowContext(ctx, intArgs(`SELECT `+userIncidentWorkSQL, "?1"), unix(now.Add(-userIncidentEditWindow))).Scan(&work)
	return work, err
}

// userIncidentWorkSQL is the condition of UserIncidentWork; ?1 is the start of the edit window.
const userIncidentWorkSQL = `(EXISTS(SELECT 1 FROM health_alert WHERE node_id <> '' AND kind IN ` + incidentDownKinds + ` AND resolved_at = 0) AND (EXISTS(SELECT 1 FROM user_telegram_chat) OR EXISTS(SELECT 1 FROM device INDEXED BY device_app_notify WHERE key_hash IS NOT NULL AND revoked_at IS NULL AND app_notify = 'on'))) OR EXISTS(SELECT 1 FROM user_incident WHERE resolved_at = 0) OR EXISTS(SELECT 1 FROM user_incident WHERE resolved_at > 0 AND resolved_at > ?1)`

// incidentActiveNode is the nodes of the incident i that are still in the fleet; incidentDownKinds the alerts that mean a node is down.
const (
	incidentActiveNode = `FROM json_each(i.nodes_json) j JOIN node nd ON nd.id = j.value AND nd.state = 'active'`
	incidentDownKinds  = `('node_down', 'no_traffic')`
	// incidentNodeUp: a node of the incident i is in the fleet, has no down alert, none that ended within recover (?7), and its last
	// alert did not end as superseded (the panel was blind: that says nothing of the node) unless a later one ended for real.
	incidentNodeUp = `EXISTS (SELECT 1 ` + incidentActiveNode + ` WHERE NOT EXISTS (SELECT 1 FROM health_alert a WHERE a.node_id = nd.id AND a.kind IN ` + incidentDownKinds + ` AND (a.resolved_at = 0 OR a.resolved_at > ?7))
 AND NOT EXISTS (SELECT 1 FROM health_alert a WHERE a.node_id = nd.id AND a.kind IN ` + incidentDownKinds + ` AND a.resolution = 'superseded' AND a.resolved_at >= i.opened_at AND NOT EXISTS (SELECT 1 FROM health_alert b WHERE b.node_id = nd.id AND b.kind IN ` + incidentDownKinds + ` AND b.resolution <> 'superseded' AND b.resolved_at > a.resolved_at)))`
	// incidentForgotten: no node of the incident has had a down alert, open or ended, for ?11 (at least an hour): what kept an
	// incident open after a superseded end. The incident closes without a word; the person is not told "restored".
	incidentForgotten = `i.opened_at <= ?11 AND NOT EXISTS (SELECT 1 FROM json_each(i.nodes_json) j JOIN health_alert a ON a.node_id = j.value AND a.kind IN ` + incidentDownKinds + ` AND (a.resolved_at = 0 OR a.resolved_at > ?11))`
)

// incidentHot is the groups, main or extra, of people with an open incident of their own.
// CROSS JOIN keeps the open incidents as the outer loop: left to itself the planner walks every user by the group index.
const incidentHot = `SELECT a.group_id FROM user_incident h CROSS JOIN user a ON a.id = h.user_id WHERE h.soft = 0 AND h.resolved_at = 0
 UNION SELECT x.group_id FROM user_incident h CROSS JOIN user_extra_group x ON x.user_id = h.user_id WHERE h.soft = 0 AND h.resolved_at = 0`

// incidentCovered checks whether an open incident covers u, by fleet or by group.
const incidentCovered = `(CASE WHEN ?12 = 2 THEN EXISTS (SELECT 1 FROM user_incident h WHERE h.soft = 0 AND h.resolved_at = 0)
 ELSE u.group_id IN (` + incidentHot + `) OR EXISTS (SELECT 1 FROM user_extra_group y WHERE y.user_id = u.id AND y.group_id IN (` + incidentHot + `)) END)`

// incidentShares checks whether the people a and b share a main or extra group.
func incidentShares(a, b string) string {
	g := `(SELECT group_id FROM user WHERE id = ` + b + ` UNION ALL SELECT group_id FROM user_extra_group WHERE user_id = ` + b + `)`
	return `(EXISTS (SELECT 1 FROM user ga WHERE ga.id = ` + a + ` AND ga.group_id IN ` + g + `) OR EXISTS (SELECT 1 FROM user_extra_group gx WHERE gx.user_id = ` + a + ` AND gx.group_id IN ` + g + `))`
}

// incidentFirst is the earliest time an enabled channel could tell the person: the link of a chat, or the moment a device switched the
// notifications of the app on (device.app_notify_at). device_app_notify is the partial index of the devices an incident can be told to.
const incidentFirst = `(SELECT min(reachable_at) FROM (SELECT t.linked_at AS reachable_at FROM user_telegram_chat t WHERE t.user_id = u.id AND ?14 <> 0
 UNION ALL SELECT d.app_notify_at FROM device d INDEXED BY device_app_notify WHERE d.user_id = u.id AND ?13 <> 0 AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify = 'on'))`

// incidentSoftAudience checks whether u can receive a soft incident opened at at.
func incidentSoftAudience(at string) string {
	return `u.status = 'active' AND u.disabled = 0 AND ` + userStatusNotOff("u.id") + `
 AND ` + incidentFirst + ` <= ` + at + `
 AND NOT EXISTS (SELECT 1 FROM user_incident x WHERE x.user_id = u.id AND (x.resolved_at = 0 OR x.opened_at > ?8))`
}

// The statements of ProduceUserIncidents, with their parameters (?1 now, ?2 the kind, ?3 loud, ?4 approval, ?5 the page, ?6 open
// before, ?7 recovery cutoff, ?8 cooldown cutoff, ?9 enabled, ?10 an hour ago, ?11 the silence cutoff, ?12 the scope, ?13 the app channel is on for the kind, ?14 the Telegram channel is on: the alert also has the app bit for a person with a device of the app that reports notify=on) and the number of them each
// takes. The first four close an incident, each for one reason, in this order; a repeat of any statement changes nothing.
var userIncidentSQL, userIncidentArgs = func() (qs []string, counts []int) {
	closeBy := func(reason, cond string) string {
		return `UPDATE user_incident SET resolved_at = ?1, closed_by = '` + reason + `' WHERE resolved_at = 0 AND id IN (SELECT i.id FROM user_incident i JOIN user u ON u.id = i.user_id WHERE i.resolved_at = 0 AND (` + cond + `) LIMIT ?5)`
	}
	inactive := `u.status <> 'active' OR u.disabled <> 0`
	qs = []string{
		// Each reason has its own page (LIMIT), so each one leaves out what a stronger reason takes: whatever the page sizes, an
		// incident is closed for the first reason that holds, never for a later one while the first waits for its turn.
		closeBy("inactive", inactive),
		closeBy("retired", `i.soft = 0 AND NOT (`+inactive+`) AND NOT EXISTS (SELECT 1 `+incidentActiveNode+`)`),
		closeBy("recovered", `i.soft = 0 AND NOT (`+inactive+`) AND `+incidentNodeUp),
		closeBy("silent", `i.soft = 0 AND NOT (`+inactive+`) AND EXISTS (SELECT 1 `+incidentActiveNode+`) AND NOT `+incidentNodeUp+` AND `+incidentForgotten),
		// The start of the fall of a person is the latest of their servers' (the start of the current episode of its alert, and for a
		// node that dropped, the time the node was last heard of when that is later). A tick costs what the outage touches, not the
		// whole audience: gs is the groups that get a node whose alert is old enough, cands the people of them who can have an incident
		// (reachable, not off for the kind, none open, out of the cooldown), fleet the servers the groups get (small, made once), and
		// only the keys of cands are looked at. A plain WireGuard key is no server of the person here, as on their page. The CROSS JOINs keep that order.
		`INSERT INTO user_incident (id, user_id, opened_at, nodes_json)
 WITH gs AS (SELECT DISTINCT gp.group_id FROM health_alert a CROSS JOIN inbound i ON i.node_id = a.node_id AND i.enabled = 1
 CROSS JOIN user_group_profile gp ON gp.profile_id = i.profile_id
 WHERE a.kind IN ` + incidentDownKinds + ` AND a.resolved_at = 0 AND a.node_id <> '' AND a.opened_at <= ?6 AND ?9 = 1 AND ` + accGroupGetsNode + `),
 ids AS (SELECT u.id FROM gs CROSS JOIN user u ON u.group_id = gs.group_id UNION SELECT x.user_id FROM gs CROSS JOIN user_extra_group x ON x.group_id = gs.group_id),
 cands AS (SELECT u.id AS user_id FROM ids CROSS JOIN user u ON u.id = ids.id
 WHERE u.status = 'active' AND u.disabled = 0 AND ` + incidentFirst + ` IS NOT NULL AND ` + userStatusNotOff("u.id") + `
 AND NOT EXISTS (SELECT 1 FROM user_incident x WHERE x.user_id = u.id AND x.soft = 0 AND (x.resolved_at = 0 OR x.opened_at > ?8))),
 fleet AS MATERIALIZED (SELECT i.node_id, i.profile_id, p.protocol, gp.group_id, n.last_seen_at, n.last_disconnected_at, n.last_connected_at
 FROM inbound i JOIN node n ON n.id = i.node_id AND n.state = 'active' JOIN profile p ON p.id = i.profile_id JOIN user_group_profile gp ON gp.profile_id = p.id
 WHERE i.enabled = 1 AND ` + userStatusNotWireGuard + ` AND ` + accGroupGetsNode + `),
 servers AS (SELECT DISTINCT u.id AS user_id, gp.node_id, gp.last_seen_at, gp.last_disconnected_at, gp.last_connected_at,
 ` + incidentFirst + ` AS first
 FROM cands CROSS JOIN user u ON u.id = cands.user_id CROSS JOIN fleet gp ON ` + accUserInGroup + `
 AND (u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = gp.node_id))
 CROSS JOIN device_credential c ON c.user_id = u.id AND c.protocol = gp.protocol AND c.revoked_at IS NULL AND (c.profile_id IS NULL OR c.profile_id = gp.profile_id)
 CROSS JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL WHERE ` + accMistgateAppOn + `),
 down AS (SELECT s.*, (SELECT max(CASE WHEN a.kind = 'node_down' THEN max(s.last_seen_at, s.last_disconnected_at, s.last_connected_at, a.opened_at) ELSE a.opened_at END) FROM health_alert a WHERE a.node_id = s.node_id AND a.kind IN ` + incidentDownKinds + ` AND a.resolved_at = 0) AS since FROM servers s)
 SELECT 'ui_' || lower(hex(randomblob(16))), d.user_id, ?1, json_group_array(d.node_id) FROM down d
 WHERE 1 GROUP BY d.user_id HAVING count(*) = count(d.since) AND max(d.since) <= ?6 AND max(d.since) >= max(d.first) LIMIT ?5 ON CONFLICT DO NOTHING`,
		closeBy("silent", `i.soft = 1 AND EXISTS (SELECT 1 FROM user_incident h WHERE h.user_id = i.user_id AND h.soft = 0 AND h.resolved_at = 0)`),
		`UPDATE user_incident SET resolved_at = ?1, closed_by = CASE WHEN EXISTS (SELECT 1 FROM user_incident h WHERE h.soft = 0
 AND h.closed_by = 'recovered' AND h.resolved_at > 0 AND h.resolved_at >= user_incident.opened_at
 AND (?12 = 2 OR ` + incidentShares("h.user_id", "user_incident.user_id") + `)) THEN 'recovered' ELSE 'silent' END
 WHERE resolved_at = 0 AND soft = 1 AND (SELECT count(*) FROM user_incident n WHERE n.soft = 0 AND n.resolved_at = 0 AND n.opened_at = ?1) < ?5
 AND id IN (SELECT i.id FROM user_incident i JOIN user u ON u.id = i.user_id
 WHERE i.soft = 1 AND i.resolved_at = 0 AND NOT (` + inactive + `) AND NOT ` + incidentCovered + ` LIMIT ?5)`,
		`INSERT INTO user_incident (id, user_id, opened_at, nodes_json, soft)
 WITH hot AS (SELECT g.group_id, max(g.at) AS at FROM (
 SELECT a.group_id, h.opened_at AS at FROM user_incident h CROSS JOIN user a ON a.id = h.user_id WHERE h.soft = 0 AND h.resolved_at = 0
 UNION ALL SELECT x.group_id, h.opened_at FROM user_incident h CROSS JOIN user_extra_group x ON x.user_id = h.user_id WHERE h.soft = 0 AND h.resolved_at = 0) g
 WHERE ?12 = 1 AND ?9 = 1 GROUP BY g.group_id),
 ids AS (SELECT u.id, hot.at FROM hot CROSS JOIN user u ON u.group_id = hot.group_id
 UNION ALL SELECT x.user_id, hot.at FROM hot CROSS JOIN user_extra_group x ON x.group_id = hot.group_id),
 c AS (SELECT id, max(at) AS at FROM ids GROUP BY id)
 SELECT 'ui_' || lower(hex(randomblob(16))), u.id, ?1, '[]', 1 FROM c CROSS JOIN user u ON u.id = c.id
 WHERE ` + incidentSoftAudience("c.at") + ` LIMIT ?5 ON CONFLICT DO NOTHING`,
		// ponytail: scope all scans O(chats and devices) per tick while an incident is open.
		`INSERT INTO user_incident (id, user_id, opened_at, nodes_json, soft)
 SELECT 'ui_' || lower(hex(randomblob(16))), u.id, ?1, '[]', 1
 FROM (SELECT user_id FROM user_telegram_chat UNION SELECT user_id FROM device INDEXED BY device_app_notify WHERE key_hash IS NOT NULL AND revoked_at IS NULL AND app_notify = 'on') c CROSS JOIN user u ON u.id = c.user_id
 WHERE ?12 = 2 AND ?9 = 1 AND EXISTS (SELECT 1 FROM user_incident h WHERE h.soft = 0 AND h.resolved_at = 0)
 AND ` + incidentSoftAudience("(SELECT max(h.opened_at) FROM user_incident h WHERE h.soft = 0 AND h.resolved_at = 0)") + `
 LIMIT ?5 ON CONFLICT DO NOTHING`,
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id, CASE i.soft WHEN 1 THEN '{"soft":1}' ELSE '{}' END, CASE i.soft WHEN 1 THEN 0 ELSE ?3 END, CASE WHEN ?14 <> 0 AND EXISTS (SELECT 1 FROM user_telegram_chat t WHERE t.user_id = i.user_id) THEN 1 ELSE 0 END | CASE WHEN ?13 <> 0 AND EXISTS (SELECT 1 FROM device d INDEXED BY device_app_notify WHERE d.user_id = i.user_id AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify = 'on') THEN 2 ELSE 0 END, ?1, ?1, ?4, i.id FROM user_incident i WHERE i.resolved_at = 0 AND i.notice_id IS NULL AND ((?14 <> 0 AND EXISTS (SELECT 1 FROM user_telegram_chat t WHERE t.user_id = i.user_id)) OR (?13 <> 0 AND EXISTS (SELECT 1 FROM device d INDEXED BY device_app_notify WHERE d.user_id = i.user_id AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify = 'on'))) AND NOT EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || i.id) LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
		`UPDATE user_incident SET notice_id = (SELECT n.id FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id) WHERE resolved_at = 0 AND notice_id IS NULL AND EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id)`,
		// The edit row: only for an incident that closed by a recovery, whose original was sent, and whose nodes have not fallen
		// again (a new episode of an alert of them began after it closed).
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id || ':resolved', json_object('edit',json(n.tg_message_refs),'resolved',i.resolved_at,'tz',coalesce(CAST((SELECT v FROM setting WHERE k = '` + SettingPanelTimezone + `') AS INTEGER), 0)), ?3, 1, ?1, ?1, '', i.id FROM user_incident i CROSS JOIN user u ON u.id = i.user_id CROSS JOIN user_notice n ON n.id = i.notice_id WHERE i.resolved_at > 0 AND i.resolved_at > ?10 AND i.resolved_at <= ?1 AND i.closed_by = 'recovered' AND u.status = 'active' AND u.disabled = 0 AND (i.soft = 1 OR (` + incidentNodeUp + ` AND NOT EXISTS (SELECT 1 FROM json_each(i.nodes_json) j JOIN health_alert a ON a.node_id = j.value AND a.kind IN ` + incidentDownKinds + ` AND a.opened_at >= i.resolved_at))) AND n.result = 'sent' AND EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(n.tg_message_refs) THEN n.tg_message_refs ELSE '{}' END)) AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'incident_all_down:' || i.id || ':resolved') LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
	}
	for i, q := range qs {
		for n := 14; n >= 0; n-- {
			if n == 0 || strings.Contains(q, "?"+strconv.Itoa(n)) {
				counts = append(counts, n)
				break
			}
		}
		qs[i] = intArgs(q, "?14", "?13", "?12", "?10", "?11", "?1", "?3", "?5", "?6", "?7", "?8", "?9")
	}
	return
}()

// Each statement is independently repeatable; the batch also repairs a missing notice or link.
func (s *Store) ProduceUserIncidents(ctx context.Context, now time.Time, limit int, kind UserNoticeKindSettings, set UserIncidentSettings) (opened, resolved, edits int64, err error) {
	if limit <= 0 {
		return
	}
	enabled := 0
	if kind.Mode != "off" && kind.Channels&(UserNoticeTelegram|UserNoticeApp) != 0 {
		enabled = 1
	}
	loud := 0
	if kind.Loud {
		loud = 1
	}
	app := 0
	if kind.Channels&UserNoticeApp != 0 {
		app = 1
	}
	telegram := 0
	if kind.Channels&UserNoticeTelegram != 0 {
		telegram = 1
	}
	approval := ""
	if kind.Mode == "ask" {
		approval = "pending"
	}
	args := []any{unix(now), "incident_all_down", loud, approval, limit, unix(now.Add(-set.OpenAfter)), unix(now.Add(-set.Recover)), unix(now.Add(-set.Cooldown)), enabled, unix(now.Add(-userIncidentEditWindow)), unix(now.Add(-max(set.Recover, time.Hour))), map[string]int{"group": 1, "all": 2}[set.Scope], app, telegram}
	stmts := make([]Stmt, len(userIncidentSQL))
	for i, q := range userIncidentSQL {
		stmts[i] = Stmt{Query: q, Args: args[:userIncidentArgs[i]]}
	}
	results, e := s.batch(ctx, stmts...)
	if e != nil {
		err = e
		return
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6} {
		resolved += results[i].RowsAffected
	}
	return results[4].RowsAffected + results[7].RowsAffected + results[8].RowsAffected, resolved, results[11].RowsAffected, nil
}

// UserIncidentOpen says whether the incident id of a person is still open: the alert about it is true only then. A soft incident
// stops being true when the person has an incident of their own open: the upgrade closes it, but only a page of them per pass.
func (s *Store) UserIncidentOpen(ctx context.Context, id, userID string) (bool, error) {
	var open int64
	err := s.R.QueryRowContext(ctx, `SELECT i.resolved_at = 0 AND (i.soft = 0 OR NOT EXISTS (SELECT 1 FROM user_incident h WHERE h.user_id = i.user_id AND h.soft = 0 AND h.resolved_at = 0))
 FROM user_incident i WHERE i.id = ? AND i.user_id = ?`, id, userID).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return open == 1, err
}
