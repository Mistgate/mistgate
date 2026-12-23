package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// The producer of the status notices to people: expiry_soon, expired, quota_warn, quota_over and restored. It looks at the state
// of the people (the term, the quota, the status the access sweep keeps) and inserts the rows that are missing, in SQL, so that
// a minute on the edge costs one read and one batch whatever the number of people. Rules, all in the statements below:
//
//   - only a person with a Telegram chat gets a row, and only for an event that happened after the first of their chats was
//     linked and not more than 24 hours ago: turning the feature on, or linking a chat, never sends the past (spec 5);
//   - the dedupe key names the event, so the same event is inserted once, and a renewal (a new end of the term) or a new quota
//     period is a new event;
//   - the row is for the Telegram channel only; the app sees the term and the traffic itself (spec 6a);
//   - what goes in is a page at most: what does not fit is inserted by the next call, as the rows already there leave the
//     candidates.
//
// When a quota threshold was crossed is not stored, so it is read off the hourly traffic: the use before the hour of the cut
// (the later of the first link and 24 hours ago, rounded down to the hour) must still be under the threshold. The hour is the
// grain: a crossing in the hour of the cut counts as after it, and one after that hour is never missed.

// UserStatusKinds are the kinds ProduceUserStatusNotices makes, in the order it makes them. awg_reconfig is the one that is not
// about the term or the traffic: a key of AmneziaWG that the profile's last critical change left stale (below).
var UserStatusKinds = []string{"expiry_soon", "expired", "quota_warn", "quota_over", "restored", "awg_reconfig"}

// userStatusRestoredLookback is how far back the sent "expired" and "quota_over" notices are looked at for "restored": the default
// retention of the journal, which removes them anyway.
const userStatusRestoredLookback = DefaultUserNoticeRetentionDays * 24 * time.Hour

// HasUserTelegramChats says whether any person has a Telegram chat: the early exit of the producer, one row read.
func (s *Store) HasUserTelegramChats(ctx context.Context) (bool, error) {
	var one int
	err := s.R.QueryRowContext(ctx, `SELECT 1 FROM user_telegram_chat LIMIT 1`).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// userStatusAudience is the people with a chat and the time of their first chat; it joins as c.
const userStatusAudience = `JOIN (SELECT user_id, min(linked_at) AS first FROM user_telegram_chat GROUP BY user_id) c ON c.user_id = `

// userStatusNotOff keeps out the people who switched the kind (?2) off for themselves (user_notify_override).
func userStatusNotOff(person string) string {
	return `NOT EXISTS (SELECT 1 FROM user_notify_override o WHERE o.user_id = ` + person + ` AND o.key = '` + UserNoticeOffKey + `'
		AND EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(o.value_json) THEN o.value_json ELSE '[]' END) j WHERE j.value = ?2))`
}

// userStatusInsert is the head of every statement: ?1 now, ?2 the kind, ?3 loud, ?4 approval (none or pending), ?5 the page size,
// ?6 (only the kinds that have one) the days (a JSON array), the percent or the earliest finish time. The SELECT that follows
// gives the user id, the dedupe key and the params.
const userStatusInsert = `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval)
	SELECT 'unn_' || lower(hex(randomblob(16))), t.user_id, ?2, t.dedupe, t.params, ?3, 1, ?1, ?1, ?4 FROM (`

// userStatusTail closes a statement: the page, and the dedupe that makes a repeat a no-op (a candidate is never one that has its row).
const userStatusTail = `) t WHERE 1 ON CONFLICT (dedupe) DO NOTHING`

// A candidate: the audience joins as c and the user as u. recent is the use since the hour of the cut.
const userStatusRecent = `COALESCE((SELECT sum(b.bytes_up + b.bytes_down) FROM traffic_bucket b
	WHERE b.user_id = u.id AND b.hour_start >= max(c.first, ?1 - 86400) / 3600 * 3600), 0)`

// userStatusNotWireGuard keeps out the keys of a plain WireGuard profile (p): the person's page does not have them, so no
// notice sends them there for one.
const userStatusNotWireGuard = `json_extract(p.settings_json, '$.version') IS NOT 'wg'`

// intArgs makes the numeric parameters of a statement integers where they are used: D1 may hand a number over as a real, and a
// real would make the integer division of the days a fraction and a key like "quota_warn:u:1:80.0".
func intArgs(query string, params ...string) string {
	pairs := make([]string, 0, 2*len(params))
	for _, p := range params {
		pairs = append(pairs, p, "CAST("+p+" AS INTEGER)")
	}
	return strings.NewReplacer(pairs...).Replace(query)
}

var userStatusSQL = map[string]string{
	// ?6 is the days before the end of the term. The event is the moment the term had that many days left.
	"expiry_soon": userStatusInsert + `
		SELECT u.id AS user_id, 'expiry_soon:' || u.id || ':' || u.expires_at || ':' || d.value AS dedupe,
			json_object('days', (u.expires_at - ?1 + 86399) / 86400, 'expires', u.expires_at) AS params
		FROM json_each(?6) d
		JOIN user u ON u.expires_at IS NOT NULL AND u.disabled = 0 AND u.expires_at > ?1 AND u.expires_at - d.value * 86400 <= ?1
		` + userStatusAudience + `u.id
		WHERE u.expires_at - d.value * 86400 >= max(c.first, ?1 - 86400)
			AND ` + userStatusNotOff("u.id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'expiry_soon:' || u.id || ':' || u.expires_at || ':' || d.value)
		LIMIT ?5` + userStatusTail,

	"expired": userStatusInsert + `
		SELECT u.id AS user_id, 'expired:' || u.id || ':' || u.expires_at AS dedupe, json_object('expires', u.expires_at) AS params
		FROM user u ` + userStatusAudience + `u.id
		WHERE u.expires_at IS NOT NULL AND u.disabled = 0 AND u.expires_at <= ?1 AND u.expires_at >= max(c.first, ?1 - 86400)
			AND ` + userStatusNotOff("u.id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'expired:' || u.id || ':' || u.expires_at)
		LIMIT ?5` + userStatusTail,

	// ?6 is the percent. A person at or over the quota is quota_over's (the sweep makes them "limited" within the minute).
	"quota_warn": userStatusInsert + `
		SELECT u.id AS user_id, 'quota_warn:' || u.id || ':' || u.period_start || ':' || ?6 AS dedupe,
			json_object('pct', ?6, 'used', u.used_bytes, 'quota', u.quota_bytes, 'period', u.period_start, 'reset', u.quota_reset) AS params
		FROM user u ` + userStatusAudience + `u.id
		WHERE u.status = 'active' AND u.disabled = 0 AND u.quota_bytes > 0 AND u.used_bytes < u.quota_bytes AND u.used_bytes * 100 >= u.quota_bytes * ?6
			AND (u.used_bytes - ` + userStatusRecent + `) * 100 < u.quota_bytes * ?6
			AND ` + userStatusNotOff("u.id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'quota_warn:' || u.id || ':' || u.period_start || ':' || ?6)
		LIMIT ?5` + userStatusTail,

	"quota_over": userStatusInsert + `
		SELECT u.id AS user_id, 'quota_over:' || u.id || ':' || u.period_start AS dedupe,
			json_object('used', u.used_bytes, 'quota', u.quota_bytes, 'period', u.period_start, 'reset', u.quota_reset) AS params
		FROM user u ` + userStatusAudience + `u.id
		WHERE u.status = 'limited' AND u.disabled = 0 AND u.quota_bytes > 0 AND u.used_bytes >= u.quota_bytes
			AND u.used_bytes - ` + userStatusRecent + ` < u.quota_bytes
			AND ` + userStatusNotOff("u.id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'quota_over:' || u.id || ':' || u.period_start)
		LIMIT ?5` + userStatusTail,

	// A person's AmneziaWG key is stale when its config was made for an older critical_epoch of its profile than the profile has:
	// the same test as the "needs a new key" badge and the health alert. One row per person, profile and epoch, whatever the number of
	// their keys. The event is the bump of the epoch; its time is the profile's updated_at (UpdateProfile and BumpProfileEpoch set
	// it), so a later edit of the profile makes a stale key of an older bump look new for 24 hours: it still is stale, and is told once.
	"awg_reconfig": userStatusInsert + `
		SELECT u.id AS user_id, 'awg_reconfig:' || u.id || ':' || p.id || ':' || p.critical_epoch AS dedupe,
			json_object('profile', p.id, 'epoch', p.critical_epoch) AS params
		FROM profile p
		JOIN device_credential k ON k.profile_id = p.id AND k.protocol = 'awg' AND k.path = '' AND k.revoked_at IS NULL AND k.config_epoch < p.critical_epoch
		JOIN device d ON d.id = k.device_id AND d.revoked_at IS NULL AND d.kind = 'key'
		JOIN awg_peer ap ON ap.credential_id = k.id AND ap.released_at = 0
		JOIN user u ON u.id = d.user_id AND u.status = 'active' AND u.disabled = 0
		` + userStatusAudience + `u.id
		WHERE p.updated_at >= max(c.first, ?1 - 86400)
			AND ` + userStatusNotWireGuard + `
			AND ` + userStatusNotOff("u.id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'awg_reconfig:' || u.id || ':' || p.id || ':' || p.critical_epoch)
		GROUP BY u.id, p.id
		LIMIT ?5` + userStatusTail,

	// ?6 is the earliest finish time looked at. Active is the stored status and also what the clock says (the sweep may lag a
	// minute behind an expiry, and a "restored" sent then would use up the event for the real return). A person is told once for the newest "expired" or "quota_over" that was sent to
	// them, and only when it is newer than their last "restored" (older ones do not come back after it).
	"restored": userStatusInsert + `
		SELECT n.user_id AS user_id, 'restored:' || n.id AS dedupe, json_object('after', n.kind, 'notice', n.id) AS params
		FROM user_notice n JOIN user u ON u.id = n.user_id
		WHERE n.done_at >= ?6 AND n.kind IN ('expired', 'quota_over') AND n.result = 'sent'
			AND u.status = 'active' AND u.disabled = 0 AND (u.expires_at IS NULL OR u.expires_at > ?1) AND (u.quota_bytes = 0 OR u.used_bytes < u.quota_bytes)
			AND EXISTS (SELECT 1 FROM user_telegram_chat c WHERE c.user_id = n.user_id)
			AND ` + userStatusNotOff("n.user_id") + `
			AND NOT EXISTS (SELECT 1 FROM user_notice x WHERE x.dedupe = 'restored:' || n.id)
			AND n.done_at > COALESCE((SELECT max(r.created_at) FROM user_notice r WHERE r.user_id = n.user_id AND r.kind = 'restored'), 0)
			AND NOT EXISTS (SELECT 1 FROM user_notice m WHERE m.user_id = n.user_id AND m.kind IN ('expired', 'quota_over') AND m.result = 'sent'
				AND (m.done_at > n.done_at OR (m.done_at = n.done_at AND m.id > n.id)))
		LIMIT ?5` + userStatusTail,
}

func init() {
	for kind, query := range userStatusSQL {
		params := []string{"?1", "?3", "?5"}
		if kind == "quota_warn" || kind == "restored" { // the other kinds have a JSON array or nothing in ?6
			params = append(params, "?6")
		}
		userStatusSQL[kind] = intArgs(query, params...)
	}
}

// ProduceUserStatusNotices inserts the status notices that are missing for the kinds in plan (the kinds that are off, or have no
// Telegram channel, are skipped) and returns how many rows each kind got. A kind that got limit rows may have more waiting: call
// again. Every statement runs in one batch, so a minute on the edge is one round trip. Ask mode inserts a draft for the owner
// (approval pending, no draft group: each row is its own); auto inserts a row the sender takes at once.
func (s *Store) ProduceUserStatusNotices(ctx context.Context, now time.Time, limit int, plan map[string]UserNoticeKindSettings) (map[string]int64, error) {
	if limit <= 0 {
		return nil, nil
	}
	var kinds []string
	var stmts []Stmt
	for _, kind := range UserStatusKinds {
		set, ok := plan[kind]
		if !ok || set.Mode == "off" || set.Channels&UserNoticeTelegram == 0 {
			continue
		}
		loud := 0
		if set.Loud {
			loud = 1
		}
		approval := UserNoticeApprovalNone
		if set.Mode == "ask" {
			approval = UserNoticeApprovalPending
		}
		args := []any{unix(now), kind, loud, approval, limit}
		switch kind {
		case "expiry_soon":
			if len(set.Days) == 0 {
				continue
			}
			b, _ := json.Marshal(set.Days)
			args = append(args, string(b))
		case "quota_warn":
			if set.Percent < 1 || set.Percent > 99 {
				continue
			}
			args = append(args, set.Percent)
		case "restored":
			args = append(args, unix(now.Add(-userStatusRestoredLookback)))
		}
		kinds = append(kinds, kind)
		stmts = append(stmts, Stmt{Query: userStatusSQL[kind], Args: args})
	}
	if len(stmts) == 0 {
		return nil, nil
	}
	results, err := s.batch(ctx, stmts...)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(kinds))
	for i, kind := range kinds {
		out[kind] = results[i].RowsAffected
	}
	return out, nil
}
