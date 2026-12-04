package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const UserIncidentsSettingKey = "incidents"

type UserIncidentSettings struct {
	OpenAfter, Recover, Cooldown time.Duration
	Template                     int
	Own                          string
}

func ResolveUserIncidentSettings(global map[string]string) UserIncidentSettings {
	out := UserIncidentSettings{OpenAfter: DefaultUserIncidentThreshold, Recover: DefaultUserIncidentMinimumDuration, Cooldown: DefaultUserIncidentCooldown, Template: 1}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(global[UserIncidentsSettingKey]), &fields) != nil {
		return out
	}
	var v struct {
		Open, Recover, Cooldown, Template *int
		Own                               *string
	}
	_ = json.Unmarshal(fields["open_after_min"], &v.Open)
	_ = json.Unmarshal(fields["recover_min"], &v.Recover)
	_ = json.Unmarshal(fields["cooldown_min"], &v.Cooldown)
	_ = json.Unmarshal(fields["template"], &v.Template)
	_ = json.Unmarshal(fields["own"], &v.Own)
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
	if v.Own != nil && utf8.RuneCountInString(*v.Own) <= 300 {
		lower := strings.ToLower(*v.Own)
		valid := true
		for _, link := range []string{"http://", "https://", "www.", "t.me/", "tg://"} {
			if strings.Contains(lower, link) {
				valid = false
				break
			}
		}
		if valid {
			out.Own = *v.Own
		}
	}
	return out
}

func (s *Store) UserIncidentWork(ctx context.Context, now time.Time) (bool, error) {
	var work bool
	err := s.R.QueryRowContext(ctx, intArgs(`SELECT EXISTS(SELECT 1 FROM user_telegram_chat) AND (EXISTS(SELECT 1 FROM health_alert WHERE node_id <> '' AND kind IN ('node_down','no_traffic') AND resolved_at = 0) OR EXISTS(SELECT 1 FROM user_incident WHERE resolved_at = 0 OR resolved_at > ?1))`, "?1"), unix(now.Add(-time.Hour))).Scan(&work)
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
	queries := []string{
		`UPDATE user_incident SET resolved_at = ?1 WHERE resolved_at = 0 AND id IN (SELECT i.id FROM user_incident i JOIN user u ON u.id = i.user_id WHERE i.resolved_at = 0 AND (u.status <> 'active' OR u.disabled <> 0 OR NOT EXISTS (SELECT 1 ` + incidentActiveNode + `) OR ` + incidentNodeUp + ` OR ` + incidentForgotten + `) LIMIT ?5)`,
		`INSERT INTO user_incident (id, user_id, opened_at, nodes_json)
 WITH servers AS (SELECT DISTINCT u.id AS user_id, n.id AS node_id, n.last_seen_at, n.last_disconnected_at, n.last_connected_at
 FROM user u JOIN inbound i ON i.enabled = 1 JOIN node n ON n.id = i.node_id AND n.state = 'active'
 JOIN profile p ON p.id = i.profile_id JOIN user_group_profile gp ON gp.profile_id = p.id AND ` + accUserInGroup + `
 JOIN device_credential c ON c.user_id = u.id AND c.protocol = p.protocol AND c.revoked_at IS NULL AND (c.profile_id IS NULL OR c.profile_id = i.profile_id)
 JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL
 WHERE u.status = 'active' AND u.disabled = 0 AND EXISTS (SELECT 1 FROM user_telegram_chat t WHERE t.user_id = u.id) AND (u.all_nodes = 1 OR EXISTS (SELECT 1 FROM user_node un WHERE un.user_id = u.id AND un.node_id = i.node_id)) AND ` + accGroupGetsNode + ` AND ` + accMistgateAppOn + `),
 down AS (SELECT s.*, (SELECT max(CASE WHEN a.kind = 'node_down' THEN max(s.last_seen_at, s.last_disconnected_at, s.last_connected_at) ELSE a.first_seen END) FROM health_alert a WHERE a.node_id = s.node_id AND a.kind IN ('node_down','no_traffic') AND a.resolved_at = 0) AS since FROM servers s)
 SELECT 'ui_' || lower(hex(randomblob(16))), u.id, ?1, json_group_array(d.node_id) FROM user u ` + userStatusAudience + `u.id JOIN down d ON d.user_id = u.id
 WHERE ?9 = 1 AND ` + userStatusNotOff("u.id") + ` AND NOT EXISTS (SELECT 1 FROM user_incident x WHERE x.user_id = u.id AND (x.resolved_at = 0 OR x.opened_at > ?8))
 GROUP BY u.id HAVING count(*) = count(d.since) AND max(d.since) <= ?6 AND max(d.since) >= c.first LIMIT ?5 ON CONFLICT DO NOTHING`,
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id, '{}', ?3, 1, ?1, ?1, ?4, i.id FROM user_incident i WHERE i.resolved_at = 0 AND i.notice_id IS NULL AND NOT EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || i.id) LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
		`UPDATE user_incident SET notice_id = (SELECT n.id FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id) WHERE resolved_at = 0 AND notice_id IS NULL AND EXISTS (SELECT 1 FROM user_notice n WHERE n.dedupe = 'incident_all_down:' || user_incident.id)`,
		`INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval,incident_id)
 SELECT 'unn_' || lower(hex(randomblob(16))), i.user_id, ?2, 'incident_all_down:' || i.id || ':resolved', json_object('edit',json(n.tg_message_refs),'resolved',i.resolved_at,'tz',coalesce(CAST((SELECT v FROM setting WHERE k = '` + SettingPanelTimezone + `') AS INTEGER), 0)), ?3, 1, ?1, ?1, '', i.id FROM user_incident i JOIN user u ON u.id = i.user_id JOIN user_notice n ON n.id = i.notice_id WHERE i.resolved_at > ?10 AND i.resolved_at <= ?1 AND u.status = 'active' AND u.disabled = 0 AND ` + incidentNodeUp + ` AND NOT EXISTS (SELECT 1 FROM json_each(i.nodes_json) j JOIN health_alert a ON a.node_id = j.value AND a.kind IN ` + incidentDownKinds + ` AND a.first_seen >= i.resolved_at) AND n.result = 'sent' AND EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(n.tg_message_refs) THEN n.tg_message_refs ELSE '{}' END)) AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'incident_all_down:' || i.id || ':resolved') LIMIT ?5 ON CONFLICT(dedupe) DO NOTHING`,
	}
	counts := []int{11, 9, 5, 0, 10}
	stmts := make([]Stmt, len(queries))
	for i, q := range queries {
		stmts[i] = Stmt{Query: intArgs(q, "?10", "?11", "?1", "?3", "?5", "?6", "?7", "?8", "?9"), Args: args[:counts[i]]}
	}
	results, e := s.batch(ctx, stmts...)
	if e != nil {
		err = e
		return
	}
	resolved, opened, edits = results[0].RowsAffected, results[1].RowsAffected, results[4].RowsAffected
	return
}
