package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// KeyDownSettings holds the policy for deciding when a silent device needs a notice.
type KeyDownSettings struct {
	QuietMin, UsualHours, CooldownMin, CauseBeforeMin, CauseAfterMin, QuietMaxHours int
	RequireCause, DeviceName                                                        bool
}

const keyDownKinds = `('node_down','no_traffic','country_blocked','silent_port')`

// keyDownWorkSQL keeps idle ticks cheap: an open cause, a sent notice waiting for its recovery edit (?2, the lookback, capped at
// 24 hours: quiet_max_hours' default), or the owner dropped require_cause, and then every pass has work.
const keyDownWorkSQL = `EXISTS(SELECT 1 FROM health_alert WHERE resolved_at=0 AND kind IN ` + keyDownKinds + `)
 OR EXISTS(SELECT 1 FROM user_notice n WHERE n.kind='incident_key_down' AND n.result='sent' AND n.done_at>=?2 AND n.dedupe NOT LIKE '%:resolved' AND NOT EXISTS(SELECT 1 FROM user_notice x WHERE x.dedupe=n.dedupe||':resolved'))
 OR EXISTS(SELECT 1 FROM user_notify_setting WHERE key='` + UserNoticeSettingPrefix + `incident_key_down' AND json_valid(value_json) AND json_extract(value_json,'$.require_cause')=0)`

// UserNoticeWork is the one read of an idle tick: whether the incidents (all down) and the key-down notices have work.
func (s *Store) UserNoticeWork(ctx context.Context, now time.Time) (incidents, keyDown bool, err error) {
	err = s.R.QueryRowContext(ctx, intArgs(`SELECT `+userIncidentWorkSQL+`, `+keyDownWorkSQL, "?1", "?2"),
		unix(now.Add(-userIncidentEditWindow)), unix(now.Add(-24*time.Hour))).Scan(&incidents, &keyDown)
	return incidents, keyDown, err
}

// userKeyDownSQL reads the quiet AmneziaWG keys (?1 and ?5 bound the silence, ?2 the kind, ?3 the app and ?4 the Telegram
// channel). Its subqueries read link_hour and user_notice by the person of the key: by the key alone each would read the whole
// table once for every candidate. Profile nodes use the same group, node and enabled-inbound restrictions as incidents.
func userKeyDownSQL() string {
	return `WITH candidates AS MATERIALIZED (SELECT DISTINCT d.id,d.user_id,d.model,d.last_seen_at,k.profile_id FROM device d JOIN user u ON u.id=d.user_id JOIN device_credential k ON k.device_id=d.id AND k.protocol='awg' AND k.path='' AND k.revoked_at IS NULL JOIN profile p ON p.id=k.profile_id AND k.config_epoch>=p.critical_epoch AND ` + userStatusNotWireGuard + ` WHERE d.kind='key' AND d.revoked_at IS NULL AND u.status='active' AND u.disabled=0 AND d.last_seen_at>=?1 AND d.last_seen_at<=?5 AND ` + userStatusNotOff("u.id") + `),
 fleet AS MATERIALIZED (SELECT DISTINCT c.id AS device_id,i.node_id FROM candidates c JOIN user u ON u.id=c.user_id JOIN inbound i ON i.profile_id=c.profile_id AND i.enabled=1 JOIN node nd ON nd.id=i.node_id AND nd.state='active' JOIN user_group_profile gp ON gp.profile_id=i.profile_id WHERE ` + accUserInGroup + ` AND ` + accGroupGetsNode + ` AND (u.all_nodes=1 OR EXISTS(SELECT 1 FROM user_node un WHERE un.user_id=u.id AND un.node_id=i.node_id)))
 SELECT c.id,c.user_id,c.model,c.last_seen_at,
 (SELECT count(DISTINCT h.hour_start) FROM link_hour h JOIN device_credential k ON k.id=h.cred_id WHERE h.user_id=c.user_id AND h.user_id<>'' AND k.device_id=c.id AND h.hour_start>=c.last_seen_at-86400 AND h.hour_start<=c.last_seen_at AND (h.online_s>0 OR h.connects>0)),
 coalesce((SELECT json_group_array(node_id) FROM (SELECT DISTINCT h.node_id FROM link_hour h JOIN device_credential k ON k.id=h.cred_id WHERE h.user_id=c.user_id AND h.user_id<>'' AND k.device_id=c.id AND (h.online_s>0 OR h.connects>0) AND h.hour_start=(SELECT max(h2.hour_start) FROM link_hour h2 JOIN device_credential k2 ON k2.id=h2.cred_id WHERE h2.user_id=c.user_id AND h2.user_id<>'' AND k2.device_id=c.id AND h2.hour_start<=c.last_seen_at AND (h2.online_s>0 OR h2.connects>0)))),'[]'),
 coalesce((SELECT json_group_array(node_id) FROM (SELECT DISTINCT node_id FROM fleet f WHERE f.device_id=c.id)),'[]'),
 coalesce((SELECT min(reachable_at) FROM (SELECT t.linked_at AS reachable_at FROM user_telegram_chat t WHERE t.user_id=c.user_id AND ?4<>0 UNION ALL SELECT d.app_notify_at FROM device d INDEXED BY device_app_notify WHERE d.user_id=c.user_id AND ?3<>0 AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify='on')),0),
 coalesce((SELECT max(n.created_at) FROM user_notice n WHERE n.user_id=c.user_id AND n.kind='incident_key_down' AND n.dedupe NOT LIKE '%:resolved' AND json_extract(n.params_json,'$.device')=c.id),0),
 EXISTS(SELECT 1 FROM user_incident x WHERE x.user_id=c.user_id AND x.soft=0 AND x.resolved_at=0),
 EXISTS(SELECT 1 FROM fleet f WHERE f.device_id=c.id AND NOT EXISTS(SELECT 1 FROM health_alert a LEFT JOIN inbound ai ON a.kind='silent_port' AND ai.id=a.subject WHERE a.resolved_at=0 AND a.kind IN ` + keyDownKinds + ` AND (CASE WHEN a.kind='silent_port' AND ai.id IS NOT NULL THEN ai.node_id ELSE a.node_id END)=f.node_id AND (a.kind<>'country_blocked' OR coalesce(json_extract(a.params_json,'$.verdict'),'')<>'tcp_blocked')))
 FROM candidates c GROUP BY c.id`
}

// ProduceUserKeyDown reads the fleet in batches and produces repeatable notices and edits.
func (s *Store) ProduceUserKeyDown(ctx context.Context, now time.Time, kind UserNoticeKindSettings) (opened, resolved int64, err error) {
	causes := map[string][]KeyDownCause{}
	rows, err := s.R.QueryContext(ctx, `SELECT n.id,a.kind,coalesce(json_extract(a.params_json,'$.verdict'),''),a.opened_at,n.last_seen_at FROM health_alert a LEFT JOIN inbound i ON a.kind='silent_port' AND i.id=a.subject JOIN node n ON n.id=CASE WHEN a.kind='silent_port' AND i.id IS NOT NULL THEN i.node_id ELSE a.node_id END WHERE a.resolved_at=0 AND a.kind IN `+keyDownKinds)
	if err != nil {
		return 0, 0, err
	}
	for rows.Next() {
		var c KeyDownCause
		if err = rows.Scan(&c.Node, &c.Kind, &c.Verdict, &c.OpenedAt, &c.NodeSeenAt); err != nil {
			rows.Close()
			return 0, 0, err
		}
		causes[c.Node] = append(causes[c.Node], c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, 0, err
	}
	app, tg := 0, 0
	if kind.Channels&UserNoticeApp != 0 {
		app = 1
	}
	if kind.Channels&UserNoticeTelegram != 0 {
		tg = 1
	}
	rows, err = s.R.QueryContext(ctx, intArgs(userKeyDownSQL(), "?1", "?3", "?4", "?5"), unix(now.Add(-time.Duration(kind.QuietMaxHours)*time.Hour)), "incident_key_down", app, tg, unix(now.Add(-time.Duration(kind.QuietMin)*time.Minute)))
	if err != nil {
		return 0, 0, err
	}
	var devices []KeyDownDevice
	for rows.Next() {
		var d KeyDownDevice
		var home, profile string
		if err = rows.Scan(&d.ID, &d.User, &d.Name, &d.LastSeenAt, &d.ServedHours, &home, &profile, &d.ReachableSince, &d.LastNoticeAt, &d.UserHasOpenIncident, &d.UserHasWorkingNode); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if err = json.Unmarshal([]byte(home), &d.HomeNodes); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if err = json.Unmarshal([]byte(profile), &d.ProfileNodes); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if len(d.HomeNodes) == 0 {
			d.HomeNodes = slices.Clone(d.ProfileNodes)
		}
		devices = append(devices, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, 0, err
	}
	approval := ""
	if kind.Mode == "ask" {
		approval = "pending"
	}
	loud := 0
	if kind.Loud {
		loud = 1
	}
	for _, n := range DecideKeyDown(unix(now), keyDownSettings(kind), causes, devices) {
		p := map[string]any{"device": n.Device, "since": n.Since, "nodes": n.Nodes, "alt": n.Alt, "cause": kind.RequireCause}
		if n.Name != "" {
			p["name"] = n.Name
		}
		b, e := json.Marshal(p)
		if e != nil {
			return opened, resolved, e
		}
		r, e := s.W.ExecContext(ctx, `INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval) SELECT 'unn_'||lower(hex(randomblob(16))),u.id,'incident_key_down',?,?,?,(CASE WHEN ?<>0 AND EXISTS(SELECT 1 FROM user_telegram_chat t WHERE t.user_id=u.id) THEN 1 ELSE 0 END | CASE WHEN ?<>0 AND EXISTS(SELECT 1 FROM device d INDEXED BY device_app_notify WHERE d.user_id=u.id AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify='on') THEN 2 ELSE 0 END),?,?,? FROM user u WHERE u.id=? ON CONFLICT(dedupe) DO NOTHING`, n.Dedupe, string(b), loud, tg, app, unix(now), unix(now), approval, n.User)
		if e != nil {
			return opened, resolved, e
		}
		count, e := r.RowsAffected()
		if e != nil {
			return opened, resolved, e
		}
		opened += count
	}
	r, err := s.W.ExecContext(ctx, `INSERT INTO user_notice (id,user_id,kind,dedupe,params_json,loud,channels,created_at,due_at,approval) SELECT 'unn_'||lower(hex(randomblob(16))),n.user_id,n.kind,n.dedupe||':resolved',json_object('edit',json(n.tg_message_refs),'resolved',d.last_seen_at,'tz',coalesce(CAST((SELECT v FROM setting WHERE k='`+SettingPanelTimezone+`') AS INTEGER),0)),?,(CASE WHEN EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(n.tg_message_refs) THEN n.tg_message_refs ELSE '{}' END)) THEN 1 ELSE 2 END),?,? ,'' FROM user_notice n JOIN device d ON d.id=json_extract(n.params_json,'$.device') AND d.user_id=n.user_id WHERE n.kind='incident_key_down' AND n.result='sent' AND n.dedupe NOT LIKE '%:resolved' AND n.done_at>=? AND d.revoked_at IS NULL AND d.last_seen_at>n.created_at AND (EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(n.tg_message_refs) THEN n.tg_message_refs ELSE '{}' END)) OR (n.channels & 2) <> 0) AND NOT EXISTS(SELECT 1 FROM user_notice x WHERE x.dedupe=n.dedupe||':resolved') ON CONFLICT(dedupe) DO NOTHING`, loud, unix(now), unix(now), unix(now.Add(-time.Duration(kind.QuietMaxHours)*time.Hour)))
	if err != nil {
		return opened, 0, err
	}
	resolved, err = r.RowsAffected()
	return
}

// KeyDownStill checks the original alert immediately before delivery.
func (s *Store) KeyDownStill(ctx context.Context, n UserNotice) (bool, error) {
	var p struct {
		Device string   `json:"device"`
		Since  int64    `json:"since"`
		Nodes  []string `json:"nodes"`
		Cause  *bool    `json:"cause"`
	}
	if json.Unmarshal([]byte(n.ParamsJSON), &p) != nil || p.Device == "" || len(p.Nodes) == 0 {
		return false, nil
	}
	b, err := json.Marshal(p.Nodes)
	if err != nil {
		return false, err
	}
	var ok bool
	err = s.R.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM device d WHERE d.id=? AND d.user_id=? AND d.revoked_at IS NULL AND d.last_seen_at<=?) AND NOT EXISTS(SELECT 1 FROM user_incident i WHERE i.user_id=? AND i.soft=0 AND i.resolved_at=0) AND (? OR EXISTS(SELECT 1 FROM json_each(?) j JOIN health_alert a LEFT JOIN inbound i ON a.kind='silent_port' AND i.id=a.subject WHERE (CASE WHEN a.kind='silent_port' AND i.id IS NOT NULL THEN i.node_id ELSE a.node_id END)=j.value AND a.resolved_at=0 AND a.kind IN `+keyDownKinds+` AND (a.kind<>'country_blocked' OR coalesce(json_extract(a.params_json,'$.verdict'),'')<>'tcp_blocked')))`, p.Device, n.UserID, p.Since, n.UserID, p.Cause != nil && !*p.Cause, string(b)).Scan(&ok)
	return ok, err
}

func keyDownSettings(v UserNoticeKindSettings) KeyDownSettings {
	return KeyDownSettings{
		QuietMin: v.QuietMin, UsualHours: v.UsualHours, CooldownMin: v.CooldownMin,
		CauseBeforeMin: v.CauseBeforeMin, CauseAfterMin: v.CauseAfterMin,
		QuietMaxHours: v.QuietMaxHours, RequireCause: v.RequireCause, DeviceName: v.DeviceName,
	}
}

// KeyDownCause describes an incident on a node and its most recent observation.
type KeyDownCause struct {
	Node, Kind, Verdict  string
	OpenedAt, NodeSeenAt int64
}

// KeyDownDevice contains the device and user facts needed for a notice decision.
type KeyDownDevice struct {
	ID, User, Name      string
	LastSeenAt          int64
	ServedHours         int
	HomeNodes           []string
	ProfileNodes        []string
	ReachableSince      int64
	LastNoticeAt        int64
	UserHasOpenIncident bool
	UserHasWorkingNode  bool
}

// KeyDownNotice describes a notice to produce for a silent device.
type KeyDownNotice struct {
	Device, User, Dedupe string
	Since                int64
	Nodes                []string
	Alt                  bool
	Name                 string
}

func keyDownCauseKind(c KeyDownCause) bool {
	switch c.Kind {
	case "node_down", "no_traffic", "silent_port":
		return true
	case "country_blocked":
		return c.Verdict != "tcp_blocked"
	default:
		return false
	}
}

// DecideKeyDown returns notices for eligible devices in their input order.
func DecideKeyDown(now int64, s KeyDownSettings, causes map[string][]KeyDownCause, devs []KeyDownDevice) []KeyDownNotice {
	var notices []KeyDownNotice
	for _, d := range devs {
		if d.ServedHours < s.UsualHours || d.LastSeenAt < now-int64(s.QuietMaxHours)*3600 ||
			d.LastSeenAt > now-int64(s.QuietMin)*60 || d.ReachableSince == 0 || d.LastSeenAt < d.ReachableSince ||
			(d.LastNoticeAt > 0 && d.LastNoticeAt > now-int64(s.CooldownMin)*60) ||
			d.UserHasOpenIncident || !d.UserHasWorkingNode || len(d.HomeNodes) == 0 {
			continue
		}
		if s.RequireCause {
			covered := true
			for _, node := range d.HomeNodes {
				found := false
				for _, c := range causes[node] {
					if keyDownCauseKind(c) && (c.Kind == "node_down" || c.NodeSeenAt >= now-300) &&
						d.LastSeenAt >= c.OpenedAt-int64(s.CauseBeforeMin)*60 &&
						d.LastSeenAt <= c.OpenedAt+int64(s.CauseAfterMin)*60 {
						found = true
						break
					}
				}
				if !found {
					covered = false
					break
				}
			}
			if !covered {
				continue
			}
		}
		n := KeyDownNotice{Device: d.ID, User: d.User, Dedupe: fmt.Sprintf("incident_key_down:%s:%d", d.ID, d.LastSeenAt), Since: d.LastSeenAt, Nodes: slices.Clone(d.HomeNodes)}
		if s.DeviceName {
			n.Name = d.Name
		}
		for _, node := range d.ProfileNodes {
			if slices.Contains(d.HomeNodes, node) {
				continue
			}
			blocked := false
			for _, c := range causes[node] {
				if keyDownCauseKind(c) {
					blocked = true
					break
				}
			}
			if !blocked {
				n.Alt = true
				break
			}
		}
		notices = append(notices, n)
	}
	return notices
}
