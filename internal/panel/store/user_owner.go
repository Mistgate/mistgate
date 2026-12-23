package store

import (
	"context"
	"encoding/hex"
	"time"
)

// The notices of what the owner does to a person's access: link_rotated, device_removed and tg_key_changed (spec 5 and 6). The
// row is a statement of the very batch that makes the change, so a change that did not happen leaves no row and one that did
// leaves exactly one: the dedupe key names the event. What the person does on their own page never comes here (it has its own
// store calls that do not write a row). A row is made only for a person with a Telegram chat who has not switched the kind off;
// it is for the Telegram channel only, like the status notices. The mode and sound come from the owner's settings, read before the
// batch (a setting is no part of the change); ask makes a draft with approval pending.

// ownerNoticeSettings is the policy of an owner's-action kind; ok is false when it makes no row (off, or no Telegram channel).
func (s *Store) ownerNoticeSettings(ctx context.Context, kind string) (set UserNoticeKindSettings, ok bool, err error) {
	global, err := s.UserNotifySettings(ctx)
	if err != nil {
		return set, false, err
	}
	set, ok = ResolveUserNoticeKind(kind, global, nil)
	return set, ok && set.Mode != "off" && set.Channels&UserNoticeTelegram != 0, nil
}

// ownerNoticeStmt inserts the row of the SELECT body (user id, dedupe key and params; ?5 and up are args), the way the status
// producer does: ?1 now, ?2 the kind, ?3 loud, ?4 approval.
func ownerNoticeStmt(set UserNoticeKindSettings, kind string, now time.Time, body string, args ...any) Stmt {
	loud, approval := 0, UserNoticeApprovalNone
	if set.Loud {
		loud = 1
	}
	if set.Mode == "ask" {
		approval = UserNoticeApprovalPending
	}
	return Stmt{Query: intArgs(userStatusInsert+body+userStatusTail, "?1", "?3"), Args: append([]any{unix(now), kind, loud, approval}, args...)}
}

// ownerNoticeAudience is the condition on the person (user u) of every owner's-action row: a Telegram chat, and the kind (?2) not
// switched off for them.
const ownerNoticeAudience = `EXISTS (SELECT 1 FROM user_telegram_chat c WHERE c.user_id = u.id) AND `

// ownerPersonNotice is the statement of a row with no params for a person's notice: ?5 the person, ?6 the dedupe key. It is none
// when the kind makes no row.
func (s *Store) ownerPersonNotice(ctx context.Context, kind, user, dedupe string, now time.Time) ([]Stmt, error) {
	set, ok, err := s.ownerNoticeSettings(ctx, kind)
	if err != nil || !ok {
		return nil, err
	}
	return []Stmt{ownerNoticeStmt(set, kind, now, `SELECT u.id AS user_id, ?6 AS dedupe, '{}' AS params FROM user u
		WHERE u.id = ?5 AND `+ownerNoticeAudience+userStatusNotOff("u.id"), user, dedupe)}, nil
}

// ownerDeviceNotice is the statement of the row device_removed of device ?5 (?6: 1 when the name of the device goes in). The row
// reads the device as the same batch leaves it (revoked): its type (the platform, and whether it is an iPad), the last time it
// was seen (the later of the last fetch or handshake and the last connection a node counted), and the label when asked for. A plain
// WireGuard key goes without its label: the owner gave it, and the person's page does not show the key.
func (s *Store) ownerDeviceNotice(ctx context.Context, device string, now time.Time) ([]Stmt, error) {
	set, ok, err := s.ownerNoticeSettings(ctx, "device_removed")
	if err != nil || !ok {
		return nil, err
	}
	name := 0
	if set.DeviceName {
		name = 1
	}
	return []Stmt{ownerNoticeStmt(set, "device_removed", now, `SELECT u.id AS user_id, 'device_removed:' || d.id AS dedupe,
		json_object('platform', d.platform, 'pad', instr(lower(d.model), 'ipad') > 0, 'last', max(d.last_seen_at, d.last_connected_at),
			'name', CASE WHEN ?6 = 1 AND NOT EXISTS (SELECT 1 FROM device_credential k JOIN profile p ON p.id = k.profile_id
				WHERE k.device_id = d.id AND NOT (`+userStatusNotWireGuard+`)) THEN d.model ELSE '' END) AS params
		FROM device d JOIN user u ON u.id = d.user_id WHERE d.id = ?5 AND `+ownerNoticeAudience+userStatusNotOff("u.id"), device, name)}, nil
}

// linkRotatedDedupe names the event: the person and the new link (the first bytes of its hash, which is no secret on its own).
func linkRotatedDedupe(user string, hash []byte) string {
	return "link_rotated:" + user + ":" + hex.EncodeToString(hash[:min(len(hash), 8)])
}
