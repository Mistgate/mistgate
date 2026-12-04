package store

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

const (
	userJournalPage  = 100 // rows of one DELETE: a D1 query stays small
	userJournalPages = 5   // pages of one table in one run: with the read, at most 21 D1 calls
)

// What a run holds back from the notices it may remove: a row an open incident points at or that is its message (the message is
// edited when the incident ends) and a row of a draft whose card is still open.
const userJournalNoticeFree = ` AND (t.incident_id IS NULL OR NOT EXISTS (SELECT 1 FROM user_incident i WHERE i.id = t.incident_id AND i.resolved_at = 0))` +
	` AND NOT EXISTS (SELECT 1 FROM user_incident i WHERE i.notice_id = t.id AND i.resolved_at = 0)` +
	` AND (t.draft_id IS NULL OR NOT EXISTS (SELECT 1 FROM user_draft d WHERE d.id = t.draft_id AND d.closed_at = 0))`

// What goes, by table: the condition on the alias t, with one ? for the cutoff. An unfinished Telegram row is in none of them.
// ponytail: the app-only scan reads every unfinished row once an hour; an index on (created_at) WHERE done_at = 0 AND channels & 1 = 0
// when the journal is big enough for that read to matter.
var userJournalPurges = []struct{ table, where string }{
	{"user_notice", `t.done_at > 0 AND t.done_at < ?` + userJournalNoticeFree},                                                                   // finished
	{"user_notice", `t.done_at = 0 AND t.channels & 1 = 0 AND t.approval <> 'pending' AND t.created_at < ?` + userJournalNoticeFree},             // app-only: nothing finishes them
	{"user_incident", `t.resolved_at > 0 AND t.resolved_at < ?`},                                                                                 // closed incidents
	{"user_draft", `t.closed_at > 0 AND t.closed_at < ? AND NOT EXISTS (SELECT 1 FROM user_notice r WHERE r.draft_id = t.id AND r.done_at = 0)`}, // decided drafts
}

// PurgeUserJournal is the retention of the journal: finished notices, app-only notices, resolved incidents and closed drafts older
// than olderThan go, in pages of userJournalPage rows and at most userJournalPages pages of a table; more says some are left. One
// read tells which of the four has anything to remove, so a run with nothing to remove is that read. Unfinished Telegram rows, open
// incidents, open drafts and the rows they point at stay. Deleting twice is harmless, so two isolates may run it together.
func (s *Store) PurgeUserJournal(ctx context.Context, olderThan time.Time) (more bool, err error) {
	cutoff := unix(olderThan)
	query, args, due := "SELECT ", []any{}, make([]any, len(userJournalPurges))
	for i, p := range userJournalPurges {
		if i > 0 {
			query += ", "
		}
		query += "EXISTS (SELECT 1 FROM " + p.table + " t WHERE " + p.where + ")"
		args, due[i] = append(args, cutoff), new(bool)
	}
	if err := s.R.QueryRowContext(ctx, query, args...).Scan(due...); err != nil {
		return false, err
	}
	for i, p := range userJournalPurges {
		if !*due[i].(*bool) {
			continue
		}
		del := "DELETE FROM " + p.table + " WHERE id IN (SELECT t.id FROM " + p.table + " t WHERE " + p.where + " LIMIT " + strconv.Itoa(userJournalPage) + ")"
		for page := 0; ; page++ {
			if page == userJournalPages {
				more = true
				break
			}
			r, err := s.W.ExecContext(ctx, del, cutoff)
			if err != nil {
				return more, err
			}
			if n, err := r.RowsAffected(); err != nil || n < userJournalPage {
				break
			}
		}
	}
	return more, nil
}

// UserJournalSettingKey is the key of user_notify_setting that holds the retention, {"days":30}. A key with no row, or a value out
// of the bounds, means DefaultUserNoticeRetentionDays.
const (
	UserJournalSettingKey = "journal"
	MinUserJournalDays    = 7 // not under the 7 days of the counts on the bot card
	MaxUserJournalDays    = 365
)

type UserJournalSettings struct {
	Days int `json:"days"`
}

func ResolveUserJournalSettings(global map[string]string) UserJournalSettings {
	var v UserJournalSettings
	if json.Unmarshal([]byte(global[UserJournalSettingKey]), &v) != nil || v.Days < MinUserJournalDays || v.Days > MaxUserJournalDays {
		v = UserJournalSettings{Days: DefaultUserNoticeRetentionDays}
	}
	return v
}
