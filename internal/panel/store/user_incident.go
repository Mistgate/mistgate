package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const UserIncidentsSettingKey = "incidents"

// UserIncidentSoftParams is the params_json of the notice of a soft incident: the warning to a person who is not hit but whose
// group or fleet is. The sender reads it for the soft text, and the owner's card counts these people as informed.
const UserIncidentSoftParams = `{"soft":1}`

type UserIncidentSettings struct {
	OpenAfter, Recover, Cooldown time.Duration
	Template                     int
	Own                          string
	Scope                        string // Stored here; the detector still notifies only affected people.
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
	lower := strings.ToLower(own)
	for _, link := range []string{"http://", "https://", "www.", "t.me/", "tg://"} {
		if strings.Contains(lower, link) {
			return false
		}
	}
	return true
}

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

// UserIncidentWork is the early exit of the tick, one read: a person with a chat and a node that is down may get an incident, and
// an incident that is open or closed within the hour has to be closed or edited, chats or not.
func (s *Store) UserIncidentWork(ctx context.Context, now time.Time) (bool, error) {
	var work bool
	err := s.R.QueryRowContext(ctx, intArgs(`SELECT (EXISTS(SELECT 1 FROM user_telegram_chat) AND EXISTS(SELECT 1 FROM health_alert WHERE node_id <> '' AND kind IN `+incidentDownKinds+` AND resolved_at = 0)) OR EXISTS(SELECT 1 FROM user_incident WHERE resolved_at = 0) OR EXISTS(SELECT 1 FROM user_incident WHERE resolved_at > 0 AND resolved_at > ?1)`, "?1"), unix(now.Add(-time.Hour))).Scan(&work)
	return work, err
}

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

// The statements of ProduceUserIncidents, with their parameters (?1 now, ?2 the kind, ?3 loud, ?4 approval, ?5 the page, ?6 open
// before, ?7 recovery cutoff, ?8 cooldown cutoff, ?9 enabled, ?10 an hour ago, ?11 the silence cutoff) and the number of them each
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
		closeBy("retired", `NOT (`+inactive+`) AND NOT EXISTS (SELECT 1 `+incidentActiveNode+`)`),
		closeBy("recovered", `NOT (`+inactive+`) AND `+incidentNodeUp),
		closeBy("silent", `NOT (`+inactive+`) AND EXISTS (SELECT 1 `+incidentActiveNode+`) AND NOT `+incidentNodeUp+` AND `+incidentForgotten),
		// The start of the fall of a person is the latest of their servers' (the start of the current episode of its alert, and for a
		// node that dropped, the time the node was last heard of when that is later). A tick costs what the outage touches, not the
		// whole audience: gs is the groups that get a node whose alert is old enough, cands the people of them who can have an incident
		// (a chat, not off for the kind, none open, out of the cooldown), fleet the servers the groups get (small, made once), and
		// only the keys of cands are looked at. The CROSS JOINs keep that order.
		`INSERT INTO user_incident (id, user_id, opened_at, nodes_json)
 WITH gs AS (SELECT DISTINCT gp.group_id FROM health_alert a CROSS JOIN inbound i ON i.node_id = a.node_id AND i.enabled = 1
 CROSS JOIN user_group_profile gp ON gp.profile_id = i.profile_id
 WHERE a.kind IN ` + incidentDownKinds + ` AND a.resolved_at = 0 AND a.node_id <> '' AND a.opened_at <= ?6 AND ?9 = 1 AND ` + accGroupGetsNode + `),
 ids AS (SELECT u.id FROM gs CROSS JOIN user u ON u.group_id = gs.group_id UNION SELECT x.user_id FROM gs CROSS JOIN user_extra_group x ON x.group_id = gs.group_id),
 cands AS (SELECT u.id AS user_id FROM ids CROSS JOIN user u ON u.id = ids.id
 WHERE u.status = 'active' AND u.disabled = 0 AND EXISTS (SELECT 1 FROM user_telegram_chat t WHERE t.user_id = u.id) AND ` + userStatusNotOff("u.id") + `
 AND NOT EXISTS (SELECT 1 FROM user_incident x WHERE x.user_id = u.id AND (x.resolved_at = 0 OR x.opened_at > ?8))),
 fleet AS MATERIALIZED (SELECT i.node_id, i.profile_id, p.protocol, gp.group_id, n.last_seen_at, n.last_disconnected_at, n.last_connected_at
 FROM inbound i JOIN node n ON n.id = i.node_id AND n.state = 'active' JOIN profile p ON p.id = i.profile_id JOIN user_group_profile gp ON gp.profile_id = p.id
 WHERE i.enabled = 1 AND ` + accGroupGetsNode + `),
 servers AS (SELECT DISTINCT u.id AS user_id, gp.node_id, gp.last_seen_at, gp.last_disconnected_at, gp.last_connected_at,
 (SELECT min(t.linked_at) FROM user_telegram_chat t WHERE t.user_id = u.id) AS first
 FROM cands CROSS JOIN user u ON u.id = cands.user_id CROSS JOIN fleet gp ON ` + accUserInGroup + `
 AND (u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = gp.node_id))
 CROSS JOIN device_credential c ON c.user_id = u.id AND c.protocol = gp.protocol AND c.revoked_at IS NULL AND (c.profile_id IS NULL OR c.profile_id = gp.profile_id)
 CROSS JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL WHERE ` + accMistgateAppOn + `),
 down AS (SELECT s.*, (SELECT max(CASE WHEN a.kind = 'node_down' THEN max(s.last_seen_at, s.last_disconnected_at, s.last_connected_at, a.opened_at) ELSE a.opened_at END) FROM health_alert a WHERE a.node_id = s.node_id AND a.kind IN ` + incidentDownKinds + ` AND a.resolved_at = 0) AS since FROM servers s)
 SELECT 'ui_' || lower(hex(randomblob(16))), d.user_id, ?1, json_group_array(d.node_id) FROM down d
 WHERE 1 GROUP BY d.user_id HAVING count(*) = count(d.since) AND max(d.since) <= ?6 AND max(d.since) >= max(d.first) LIMIT ?5 ON CONFLICT DO NOTHING`,
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id, '{}', ?3, 1, ?1, ?1, ?4, i.id FROM user_incident i WHERE i.resolved_at = 0 AND i.notice_id IS NULL AND NOT EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || i.id) LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
		`UPDATE user_incident SET notice_id = (SELECT n.id FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id) WHERE resolved_at = 0 AND notice_id IS NULL AND EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id)`,
		// The edit row: only for an incident that closed by a recovery, whose original was sent, and whose nodes have not fallen
		// again (a new episode of an alert of them began after it closed).
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id || ':resolved', json_object('edit',json(n.tg_message_refs),'resolved',i.resolved_at,'tz',coalesce(CAST((SELECT v FROM setting WHERE k = '` + SettingPanelTimezone + `') AS INTEGER), 0)), ?3, 1, ?1, ?1, '', i.id FROM user_incident i CROSS JOIN user u ON u.id = i.user_id CROSS JOIN user_notice n ON n.id = i.notice_id WHERE i.resolved_at > 0 AND i.resolved_at > ?10 AND i.resolved_at <= ?1 AND i.closed_by = 'recovered' AND u.status = 'active' AND u.disabled = 0 AND ` + incidentNodeUp + ` AND NOT EXISTS (SELECT 1 FROM json_each(i.nodes_json) j JOIN health_alert a ON a.node_id = j.value AND a.kind IN ` + incidentDownKinds + ` AND a.opened_at >= i.resolved_at) AND n.result = 'sent' AND EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(n.tg_message_refs) THEN n.tg_message_refs ELSE '{}' END)) AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'incident_all_down:' || i.id || ':resolved') LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
	}
	for i, q := range qs {
		for n := 11; n >= 0; n-- {
			if n == 0 || strings.Contains(q, "?"+strconv.Itoa(n)) {
				counts = append(counts, n)
				break
			}
		}
		qs[i] = intArgs(q, "?10", "?11", "?1", "?3", "?5", "?6", "?7", "?8", "?9")
	}
	return
}()

const userIncidentFirstOpen = 4 // the statements before it close incidents; then open, notice, link, edit row

// Each statement is independently repeatable; the batch also repairs a missing notice or link.
func (s *Store) ProduceUserIncidents(ctx context.Context, now time.Time, limit int, kind UserNoticeKindSettings, set UserIncidentSettings) (opened, resolved, edits int64, err error) {
	if limit <= 0 {
		return
	}
	enabled := 0
	if kind.Mode != "off" && kind.Channels&UserNoticeTelegram != 0 {
		enabled = 1
	}
	loud := 0
	if kind.Loud {
		loud = 1
	}
	approval := ""
	if kind.Mode == "ask" {
		approval = "pending"
	}
	args := []any{unix(now), "incident_all_down", loud, approval, limit, unix(now.Add(-set.OpenAfter)), unix(now.Add(-set.Recover)), unix(now.Add(-set.Cooldown)), enabled, unix(now.Add(-time.Hour)), unix(now.Add(-max(set.Recover, time.Hour)))}
	stmts := make([]Stmt, len(userIncidentSQL))
	for i, q := range userIncidentSQL {
		stmts[i] = Stmt{Query: q, Args: args[:userIncidentArgs[i]]}
	}
	results, e := s.batch(ctx, stmts...)
	if e != nil {
		err = e
		return
	}
	for _, r := range results[:userIncidentFirstOpen] {
		resolved += r.RowsAffected
	}
	return results[userIncidentFirstOpen].RowsAffected, resolved, results[len(results)-1].RowsAffected, nil
}

// UserIncidentOpen says whether the incident id of a person is still open: the alert about it is true only then.
func (s *Store) UserIncidentOpen(ctx context.Context, id, userID string) (bool, error) {
	var resolved int64
	err := s.R.QueryRowContext(ctx, `SELECT resolved_at FROM user_incident WHERE id = ? AND user_id = ?`, id, userID).Scan(&resolved)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return resolved == 0, err
}
