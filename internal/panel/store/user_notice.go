package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// The outbox of the notifications to people, their incidents and their settings. Tables: migration 00165, whose header holds the
// rules a reader needs (dedupe, approval, drafts, leases, channels). A write that changes a row compares what it expects (the
// approval, the lease id) in its WHERE clause, so two workers or two owner windows cannot both win; the loser gets false.

// The channels of a notice, bits of UserNotice.Channels.
const (
	UserNoticeTelegram = 1
	UserNoticeApp      = 2
)

// The approval of a notice, the values of user_notice.approval.
const (
	UserNoticeApprovalNone      = ""
	UserNoticeApprovalPending   = "pending"
	UserNoticeApprovalApproved  = "approved"
	UserNoticeApprovalDismissed = "dismissed"
	UserNoticeApprovalExpired   = "expired"
)

// The outcome of a finished notice, the values of user_notice.result. A dismissed or expired draft is finished with the result of
// the same name.
const (
	UserNoticeSent         = "sent"
	UserNoticeDropped      = "dropped"
	UserNoticeUnlinked     = "unlinked"
	UserNoticeSkippedStale = "skipped_stale"
	UserNoticeDismissed    = "dismissed"
	UserNoticeExpired      = "expired"
)

// UserNoticeCounts is the bot card's seven-day delivery summary and current queue.
type UserNoticeCounts struct {
	Sent, Failed, Blocked, Queued int
}

// UserNoticeWeekCounts counts finished notices of Telegram (not the app-only ones, which the people tick finishes) and blocked chats since seven days ago (the window is inclusive) and the notices
// waiting for Telegram now (app-only and unapproved ones are not waiting for it). It runs on every GetUserBot: the first two read
// user_notice_done, the last user_notice_due, the audit one walks audit_ts for the week.
// ponytail: the audit scan grows with the week's audit; a counter row if the audit gets large.
func (s *Store) UserNoticeWeekCounts(ctx context.Context, now time.Time) (UserNoticeCounts, error) {
	var c UserNoticeCounts
	cutoff := now.Add(-7 * 24 * time.Hour).Unix()
	err := s.R.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM user_notice WHERE done_at > 0 AND done_at >= ? AND result = 'sent' AND (channels & 1) <> 0),
		(SELECT count(*) FROM user_notice WHERE done_at > 0 AND done_at >= ? AND result IN ('dropped', 'unlinked') AND (channels & 1) <> 0),
		(SELECT count(*) FROM audit WHERE ts >= ? AND action = 'user_telegram_unlink' AND json_extract(params, '$.by') = 'blocked'),
		(SELECT count(*) FROM user_notice WHERE done_at = 0 AND approval IN ('', 'approved') AND (channels & 1) != 0)`, cutoff, cutoff, cutoff).Scan(&c.Sent, &c.Failed, &c.Blocked, &c.Queued)
	return c, err
}

// ErrUserNoticeResult: a notice cannot finish without a result.
var ErrUserNoticeResult = errors.New("store: a finished notice needs a result")

// ErrUserNoticeApproval: an approval can be set to approved or dismissed only.
var ErrUserNoticeApproval = errors.New("store: a notice is approved or dismissed")

// UserNotice is one row of user_notice. IncidentID and DraftID are "" when the notice has none (NULL in the table).
type UserNotice struct {
	ID, UserID string
	Kind       string // the kind of notice, "expiry_soon" ...
	Dedupe     string // unique: the same event enqueued twice makes one row
	ParamsJSON string // what the text is rendered from
	Loud       bool
	Channels   int // UserNoticeTelegram | UserNoticeApp
	CreatedAt  time.Time
	DueAt      time.Time // not sent before
	DraftID    string    // the owner's draft this row belongs to (ask mode): one draft covers the rows of every person it reaches
	Approval   string    // UserNoticeApproval*
	// ApprovalText is the owner's own text of a draft ("edit the text"); "" sends the rendered one.
	ApprovalText  string
	LeaseID       string
	LeaseUntil    time.Time
	Attempts      int
	DoneAt        time.Time // zero while unfinished
	Result        string    // UserNotice*, "" while unfinished
	TGSent        int       // chats that got it
	AppTakenCount int       // devices that pulled it
	IncidentID    string
	TGMessageRefs string // JSON object, user_telegram_chat.id -> message id (never the Telegram chat id)
}

// userNoticeColumns is the column list scanUserNotice reads.
const userNoticeColumns = `id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, draft_id, approval, approval_text,
	lease_id, lease_until, attempts, done_at, result, tg_sent, app_taken_count, incident_id, tg_message_refs`

func scanUserNotice(row rowScanner) (UserNotice, error) {
	var n UserNotice
	var created, due, leaseUntil, done int64
	var draft, incident sql.NullString
	err := row.Scan(&n.ID, &n.UserID, &n.Kind, &n.Dedupe, &n.ParamsJSON, &n.Loud, &n.Channels, &created, &due, &draft, &n.Approval,
		&n.ApprovalText, &n.LeaseID, &leaseUntil, &n.Attempts, &done, &n.Result, &n.TGSent, &n.AppTakenCount, &incident, &n.TGMessageRefs)
	if err != nil {
		return UserNotice{}, err
	}
	n.CreatedAt, n.DueAt, n.LeaseUntil, n.DoneAt = fromUnix(created), fromUnix(due), unixTime(leaseUntil), unixTime(done)
	n.DraftID, n.IncidentID = draft.String, incident.String
	return n, nil
}

// nullableRef is s as a column value: "" is NULL, so a partial index covers only the rows that have a reference.
func nullableRef(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// messageRefs is refs, or the empty JSON object.
func messageRefs(refs string) string {
	if refs == "" {
		return "{}"
	}
	return refs
}

// EnqueueUserNotice inserts the notice unless one with its dedupe key exists; it reports whether it was inserted. Lease, attempts
// and result are the notice's own to keep: only the fields of a new notice are read.
func (s *Store) EnqueueUserNotice(ctx context.Context, n UserNotice) (bool, error) {
	r, err := s.W.ExecContext(ctx, `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at,
			draft_id, approval, approval_text, incident_id, tg_message_refs)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9,
			CASE WHEN NOT EXISTS (SELECT 1 FROM user_draft WHERE id = ?10) THEN ?10
			ELSE COALESCE((SELECT MIN(draft_id) FROM user_notice WHERE approval = 'pending' AND substr(draft_id, 1, length(?10) + 1) = ?10 || '~'
					AND draft_id NOT IN (SELECT id FROM user_draft)),
				?10 || '~' || lower(hex(randomblob(3)))) END,
			?11, ?12, ?13, ?14)
		ON CONFLICT(dedupe) DO NOTHING`,
		n.ID, n.UserID, n.Kind, n.Dedupe, n.ParamsJSON, n.Loud, n.Channels, unix(n.CreatedAt), unix(n.DueAt),
		nullableRef(n.DraftID), n.Approval, n.ApprovalText, nullableRef(n.IncidentID), messageRefs(n.TGMessageRefs))
	if err != nil {
		return false, err
	}
	rows, err := r.RowsAffected()
	return rows > 0, err
}

// dueUserNoticeWhere selects the notices the Telegram sender takes: not finished, approved or needing no approval, due, not held,
// and sent to Telegram at all. A notice for the app only is never leased: the app pulls it (UserAppEvents) and nothing here
// finishes it.
const dueUserNoticeWhere = `done_at = 0 AND approval IN ('', 'approved') AND due_at <= ? AND lease_until <= ? AND (channels & 1) <> 0`

// HasDueUserNotices is the one-row read that says whether LeaseDueUserNotices would take anything: the edge tick asks it before it
// does any work.
func (s *Store) HasDueUserNotices(ctx context.Context, now time.Time) (bool, error) {
	var one int
	err := s.R.QueryRowContext(ctx, `SELECT 1 FROM user_notice WHERE `+dueUserNoticeWhere+` LIMIT 1`, unix(now), unix(now)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// LeaseDueUserNotices claims up to limit notices for Telegram that are due (see dueUserNoticeWhere) for leaseFor, the most
// overdue first. One statement picks and claims them, so two callers never get the same row; a row whose lease ran out (a worker
// that stopped) is taken again. The rows come back as they were claimed.
func (s *Store) LeaseDueUserNotices(ctx context.Context, now time.Time, leaseFor time.Duration, limit int) ([]UserNotice, error) {
	if limit <= 0 || leaseFor <= 0 {
		return nil, nil
	}
	// the batch form (not a plain query) is how the repo reads the rows of an UPDATE ... RETURNING on both editions
	results, err := s.batch(ctx, Stmt{Query: `UPDATE user_notice SET lease_id = ?, lease_until = ?
		WHERE id IN (SELECT id FROM user_notice WHERE ` + dueUserNoticeWhere + `
			ORDER BY due_at, id LIMIT ?)
		RETURNING ` + userNoticeColumns,
		Args: []any{NewID("unl_"), unix(now.Add(leaseFor)), unix(now), unix(now), limit}, Returning: true})
	if err != nil {
		return nil, err
	}
	var out []UserNotice
	for _, row := range results[0].Rows {
		n, err := scanUserNotice(batchRow(row))
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	// RETURNING has no order of its own
	sort.Slice(out, func(i, j int) bool {
		if !out[i].DueAt.Equal(out[j].DueAt) {
			return out[i].DueAt.Before(out[j].DueAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// FinishUserNotice ends a notice the caller holds the lease of: result, the chats that got it and the message ids (JSON, chat id
// -> message id). It reports false when the caller's lease is not the current one (it ran out and another worker took the row),
// so a stale worker cannot overwrite its successor. The devices that pulled it (AppTakenCount) are not its to write: they pull
// at any time.
func (s *Store) FinishUserNotice(ctx context.Context, id, leaseID string, now time.Time, result string, tgSent int, refs string) (bool, error) {
	return s.FinishUserNoticeWith(ctx, id, leaseID, now, result, tgSent, refs, nil)
}

// FinishUserNoticeWith is FinishUserNotice that also merges params (a JSON object of scalars) into the notice's params_json, in the
// same write that gives the result: what the sender used to render the text, kept so that the history reads what the person got, not
// what the settings say now. nil leaves the parameters as they are.
func (s *Store) FinishUserNoticeWith(ctx context.Context, id, leaseID string, now time.Time, result string, tgSent int, refs string, params map[string]any) (bool, error) {
	if result == "" {
		return false, ErrUserNoticeResult
	}
	set, args := "", []any{unix(now), result, tgSent, messageRefs(refs)}
	if len(params) > 0 {
		b, err := json.Marshal(params)
		if err != nil {
			return false, err
		}
		set, args = `, params_json = json_patch(CASE WHEN json_valid(params_json) THEN params_json ELSE '{}' END, ?)`, append(args, string(b))
	}
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET done_at = ?, result = ?, tg_sent = ?, tg_message_refs = ?, lease_id = '', lease_until = 0`+set+`
		WHERE id = ? AND lease_id = ? AND lease_id <> '' AND done_at = 0`, append(args, id, leaseID)...)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// RetryUserNotice gives the lease back to try again at due, with the attempts so far and the message ids of the chats that did get
// the message (so the retry sends to the others only). It reports false when the caller's lease is not the current one.
func (s *Store) RetryUserNotice(ctx context.Context, id, leaseID string, due time.Time, attempts int, refs string) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET due_at = ?, attempts = ?, tg_message_refs = ?, lease_id = '', lease_until = 0
		WHERE id = ? AND lease_id = ? AND lease_id <> '' AND done_at = 0`,
		unix(due), attempts, messageRefs(refs), id, leaseID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// decideUserNotices is the update behind SetUserNoticeApproval and the by-draft decisions: the pending rows that match where (with
// its arguments) are approved with the owner's text, or dismissed, which also finishes them so that retention removes them.
func (s *Store) decideUserNotices(ctx context.Context, approval, text string, preserveText bool, now time.Time, where string, args ...any) (int64, error) {
	st, err := decideUserNoticesStmt(approval, text, preserveText, now, where, args...)
	if err != nil {
		return 0, err
	}
	r, err := s.W.ExecContext(ctx, st.Query, st.Args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// decideUserNoticesStmt is the statement of decideUserNotices, to run alone or in a batch.
func decideUserNoticesStmt(approval, text string, preserveText bool, now time.Time, where string, args ...any) (Stmt, error) {
	switch approval {
	case UserNoticeApprovalApproved:
		return Stmt{Query: `UPDATE user_notice SET approval = 'approved', approval_text = CASE WHEN ? THEN approval_text ELSE ? END WHERE approval = 'pending' AND ` + where, Args: append([]any{preserveText, text}, args...)}, nil
	case UserNoticeApprovalDismissed:
		return Stmt{Query: `UPDATE user_notice SET approval = 'dismissed', approval_text = CASE WHEN ? THEN approval_text ELSE ? END, done_at = ?, result = 'dismissed'
			WHERE approval = 'pending' AND ` + where, Args: append([]any{preserveText, text, unix(now)}, args...)}, nil
	}
	return Stmt{}, ErrUserNoticeApproval
}

// SetUserNoticeApproval approves (with the owner's own text, or "" for the rendered one) or dismisses a notice that waits for the
// owner; false when it does not (it was decided, or expired).
func (s *Store) SetUserNoticeApproval(ctx context.Context, id, approval, text string, now time.Time) (bool, error) {
	n, err := s.decideUserNotices(ctx, approval, text, false, now, `id = ?`, id)
	return n > 0, err
}

// SetUserNoticeApprovalByDraft decides every row of a draft that still waits, in one statement: the owner answers one draft of an
// incident, the rows are one per person. It returns how many rows it decided.
func (s *Store) SetUserNoticeApprovalByDraft(ctx context.Context, draftID, approval, text string, now time.Time) (int64, error) {
	return s.decideUserNotices(ctx, approval, text, false, now, `draft_id = ?`, draftID)
}

// ExpireUserNoticeApprovals burns the drafts the owner did not answer within ttl of their creation, finishing their rows with the
// result "expired". A draft burns whole: when one of its rows is older than ttl, so are the others. It returns how many rows went.
func (s *Store) ExpireUserNoticeApprovals(ctx context.Context, now time.Time, ttl time.Duration) (int64, error) {
	before := unix(now.Add(-ttl))
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET approval = 'expired', done_at = ?, result = 'expired'
		WHERE approval = 'pending' AND (created_at <= ?
			OR draft_id IN (SELECT draft_id FROM user_notice WHERE approval = 'pending' AND created_at <= ?))`,
		unix(now), before, before)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// userAppKinds are the kinds the app shows as events: its own (the app sees the status ones itself). The same list is in the partial
// index user_notice_app_render of migration 00175.
const userAppKinds = `kind IN ('broadcast', 'incident_all_down', 'incident_key_down', 'incident_primary_down', 'torrent')`

// UserNoticesToRender are the notices with the app channel whose text for the app is not made yet (app_text NULL), oldest first, at
// most limit: the kinds the app shows, needing no approval or having it, due, not found stale, of the last seven days. The people tick
// reads them (telegram.RenderUserAppNotices) and gives each its text with SetUserNoticeAppText.
func (s *Store) UserNoticesToRender(ctx context.Context, now time.Time, limit int) ([]UserNotice, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+userNoticeColumns+` FROM user_notice
		WHERE app_text IS NULL AND (channels & 2) <> 0 AND `+userAppKinds+` AND approval IN ('', 'approved') AND due_at <= ? AND created_at >= ?
		AND result <> 'skipped_stale'
		ORDER BY created_at, id LIMIT ?`, unix(now), unix(now.Add(-7*24*time.Hour)), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNotice
	for rows.Next() {
		n, err := scanUserNotice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SetUserNoticeAppText gives a notice its text for the app, once; "" says there is nothing to show (the notice is not an event). It
// reports false when the notice has a text already (another isolate was first).
//
// A notice with no Telegram bit is never leased by the sender, so nothing else would finish it: with a non-empty result it is
// finished here, in the same write (done_at = now, result), unless it is finished already or still waits for the owner. A notice that
// Telegram also carries is the sender's to finish and keeps its result; "" leaves any notice open.
func (s *Store) SetUserNoticeAppText(ctx context.Context, id, text, result string, now time.Time) (bool, error) {
	const finish = `? <> '' AND (channels & 1) = 0 AND done_at = 0 AND approval IN ('', 'approved')`
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET app_text = ?,
		done_at = CASE WHEN `+finish+` THEN ? ELSE done_at END,
		result = CASE WHEN `+finish+` THEN ? ELSE result END
		WHERE id = ? AND app_text IS NULL`, text, result, unix(now), result, result, id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// UserAppEvent is an event of the app as sync tells it: the notice with its ready text, and when its incident ended (0: not an
// incident, or still open).
type UserAppEvent struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	At         int64  `json:"at"`
	Loud       bool   `json:"loud"`
	Text       string `json:"text"`
	ResolvedAt int64  `json:"resolved_at,omitempty"`
}

// TakeUserAppEvents is what the app of a person pulls on a device: the notices of the last seven days that have the app channel and
// a text for it, newest first, at most 20, but not one that ended as no delivery (stale, dismissed, expired). It reads what the tick made (UserNoticesToRender) and, only when some of them are new
// to the device, records them in one write; the trigger of user_notice_taken counts the devices in app_taken_count, once for each.
// Nothing is written for a device that has them all, and the events are returned if the write fails.
func (s *Store) TakeUserAppEvents(ctx context.Context, user, device string, now time.Time) (out []UserAppEvent, err error) {
	rows, err := s.R.QueryContext(ctx, `SELECT n.id, n.kind, n.created_at, n.loud, n.app_text, COALESCE(i.resolved_at, json_extract(res.params_json, '$.resolved'), 0), t.device_id IS NULL
		FROM user_notice n LEFT JOIN user_incident i ON i.id = n.incident_id
		LEFT JOIN user_notice res ON n.kind = 'incident_key_down' AND res.dedupe = n.dedupe || ':resolved' AND res.user_id = n.user_id AND res.kind = n.kind
		LEFT JOIN user_notice_taken t ON t.notice_id = n.id AND t.device_id = ?
		WHERE n.user_id = ? AND n.app_text <> '' AND (n.channels & 2) <> 0 AND n.created_at >= ?
			AND n.result NOT IN ('skipped_stale', 'dismissed', 'expired')
		ORDER BY n.created_at DESC, n.id DESC LIMIT 20`, device, user, unix(now.Add(-7*24*time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fresh []string
	for rows.Next() {
		var e UserAppEvent
		var isNew int
		if err := rows.Scan(&e.ID, &e.Kind, &e.At, &e.Loud, &e.Text, &e.ResolvedAt, &isNew); err != nil {
			return nil, err
		}
		out = append(out, e)
		if isNew == 1 {
			fresh = append(fresh, e.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(fresh) == 0 {
		return out, nil
	}
	rows.Close() // the write below must not wait for the read
	_, err = s.W.ExecContext(ctx, `INSERT OR IGNORE INTO user_notice_taken (notice_id, device_id)
		SELECT n.id, d.id FROM user_notice n JOIN device d ON d.id = ? AND d.user_id = n.user_id AND d.revoked_at IS NULL
		WHERE n.user_id = ? AND n.id IN (SELECT value FROM json_each(?))`, device, user, accJSON(fresh))
	return out, err
}

// SetDeviceAppNotify records the switch of the app on a device ("on" or "off"). A device that holds the value already is not written
// (the statement matches no row), and the caller, which read the device with it, does not ask. A switch to "on" records when (app_notify_at):
// an incident that began before it is not told to the person.
func (s *Store) SetDeviceAppNotify(ctx context.Context, user, device, value string, now time.Time) error {
	if value != "on" && value != "off" {
		return errors.New("store: invalid app notification preference")
	}
	_, err := s.W.ExecContext(ctx, `UPDATE device SET app_notify = ?, app_notify_at = CASE WHEN ? = 'on' THEN ? ELSE app_notify_at END
		WHERE id = ? AND user_id = ? AND revoked_at IS NULL AND app_notify <> ?`, value, value, unix(now), device, user, value)
	return err
}

// UserNoticeLogEntry is a row of the journal as an admin may see it: what was decided and what came of it, never the parameters
// or the text of the notice, nor the message refs (UserNoticeLog does not read them).
type UserNoticeLogEntry struct {
	ID, UserID, Kind, Approval, Result string
	Loud                               bool
	Channels, TGSent, AppTaken         int
	Attempts                           int
	CreatedAt, DoneAt                  time.Time
}

// UserNoticeHistoryEntry is a row of the journal with what the text of the notice is made from, for a session-only screen
// (UserNoticeHistory): the parameters, the owner's own words, and the incident the notice is about. Never a message ref or a chat.
type UserNoticeHistoryEntry struct {
	UserNoticeLogEntry
	ParamsJSON, ApprovalText string
	NodesJSON, ClosedBy      string // of the incident: the ids of its nodes, and how it closed ("recovered", ...); "[]" and "" without one
	ResolvedAt               int64  // of the incident, unix; 0 without one or while it is open
}

// UserNoticeLog is the journal, newest first: of one person, or of everybody when user is "". notDelivered keeps the notices that
// were given up or found no chat. A page ends where the next begins: pass the created time (unix) and id of the last row you got
// as beforeCreated and beforeID (0 and "" for the first page).
func (s *Store) UserNoticeLog(ctx context.Context, user string, notDelivered bool, beforeCreated int64, beforeID string, limit int) ([]UserNoticeLogEntry, error) {
	rows, err := s.userNoticeRows(ctx, false, user, notDelivered, beforeCreated, beforeID, limit)
	out := make([]UserNoticeLogEntry, len(rows))
	for i, r := range rows {
		out[i] = r.UserNoticeLogEntry
	}
	return out, err
}

// UserNoticeHistoryLog is UserNoticeLog with the parameters, the owner's words and the incident of each row. The same pages.
func (s *Store) UserNoticeHistoryLog(ctx context.Context, user string, notDelivered bool, beforeCreated int64, beforeID string, limit int) ([]UserNoticeHistoryEntry, error) {
	return s.userNoticeRows(ctx, true, user, notDelivered, beforeCreated, beforeID, limit)
}

// userNoticeRowsSQL is the page of the journal: by user_notice_user (user_id, created_at) for a person, the incident by its primary
// key; with history false the columns of the text are not selected at all.
func userNoticeRowsSQL(history bool, user string, notDelivered bool, beforeCreated int64, beforeID string, limit int) (string, []any) {
	q := `SELECT n.id, n.user_id, n.kind, n.created_at, n.done_at, n.result, n.approval, n.channels, n.loud, n.tg_sent, n.app_taken_count, n.attempts`
	if history {
		q += `, n.params_json, n.approval_text,
			COALESCE(i.nodes_json, CASE WHEN n.kind = 'incident_key_down' THEN json_extract(n.params_json, '$.nodes') END, json_extract(orig.params_json, '$.nodes'), '[]'),
			COALESCE(i.closed_by, CASE WHEN n.kind = 'incident_key_down' AND json_extract(res.params_json, '$.resolved') > 0 THEN 'recovered' END, ''),
			COALESCE(i.resolved_at, json_extract(res.params_json, '$.resolved'), 0)
			FROM user_notice n LEFT JOIN user_incident i ON i.id = n.incident_id
			LEFT JOIN user_notice orig ON n.kind = 'incident_key_down' AND substr(n.dedupe, -9) = ':resolved' AND orig.dedupe = substr(n.dedupe, 1, length(n.dedupe) - 9) AND orig.user_id = n.user_id AND orig.kind = n.kind
			LEFT JOIN user_notice res ON n.kind = 'incident_key_down' AND res.dedupe = COALESCE(orig.dedupe, n.dedupe) || ':resolved' AND res.user_id = n.user_id AND res.kind = n.kind`
	} else {
		q += `, '', '', '[]', '', 0 FROM user_notice n`
	}
	q += ` WHERE 1 = 1`
	var args []any
	if user != "" {
		q += ` AND n.user_id = ?`
		args = append(args, user)
	}
	if notDelivered {
		q += ` AND n.result IN ` + userNoticeUndelivered + ` AND (n.channels & 1) <> 0` // an app-only row is never «not delivered»
	}
	if beforeCreated > 0 {
		q += ` AND (n.created_at < ? OR (n.created_at = ? AND n.id < ?))`
		args = append(args, beforeCreated, beforeCreated, beforeID)
	}
	return q + ` ORDER BY n.created_at DESC, n.id DESC LIMIT ?`, append(args, limit)
}

func (s *Store) userNoticeRows(ctx context.Context, history bool, user string, notDelivered bool, beforeCreated int64, beforeID string, limit int) ([]UserNoticeHistoryEntry, error) {
	q, args := userNoticeRowsSQL(history, user, notDelivered, beforeCreated, beforeID, limit)
	rows, err := s.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserNoticeHistoryEntry
	for rows.Next() {
		var e UserNoticeHistoryEntry
		var created, done int64
		if err := rows.Scan(&e.ID, &e.UserID, &e.Kind, &created, &done, &e.Result, &e.Approval, &e.Channels, &e.Loud, &e.TGSent, &e.AppTaken, &e.Attempts,
			&e.ParamsJSON, &e.ApprovalText, &e.NodesJSON, &e.ClosedBy, &e.ResolvedAt); err != nil {
			return nil, err
		}
		e.CreatedAt, e.DoneAt = fromUnix(created), unixTime(done)
		out = append(out, e)
	}
	return out, rows.Err()
}

// userNoticeUndelivered is the condition of the partial index user_notice_undelivered: a query must say it the same way to use it.
const userNoticeUndelivered = `('dropped', 'unlinked')`

// INDEXED BY: without statistics the planner prefers the person's whole journal (user_notice_user) for a count, whose plan is the same size.
const userNoticeNotDeliveredSQL = `SELECT COUNT(*) FROM user_notice INDEXED BY user_notice_undelivered WHERE user_id = ? AND result IN ` + userNoticeUndelivered + ` AND (channels & 1) <> 0`

// UserNoticeNotDeliveredCount is how many notices of one person were given up or found no chat, by user_notice_user; the retention
// of the journal bounds it.
func (s *Store) UserNoticeNotDeliveredCount(ctx context.Context, user string) (int, error) {
	var n int
	err := s.R.QueryRowContext(ctx, userNoticeNotDeliveredSQL, user).Scan(&n)
	return n, err
}

// NodeNames maps the ids to the names of the nodes that exist, in one read; a retired node keeps its name, a deleted one is absent.
func (s *Store) NodeNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	b, _ := json.Marshal(ids)
	rows, err := s.R.QueryContext(ctx, `SELECT id, name FROM node WHERE id IN (SELECT value FROM json_each(?))`, string(b))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// PurgeUserNotices deletes the notices that finished before olderThan (the retention of the journal); it returns how many went.
func (s *Store) PurgeUserNotices(ctx context.Context, olderThan time.Time) (int64, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM user_notice WHERE done_at > 0 AND done_at < ?`, unix(olderThan))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// ErrUserIncidentOpen: the person already has an open incident. OpenUserIncident returns it with the open one.
var ErrUserIncidentOpen = errors.New("store: the person has an open incident")

// UserIncident is one row of user_incident: every server of a person's subscription was down. NoticeID is "" until the notice
// that carries the incident message exists.
type UserIncident struct {
	ID, UserID           string
	OpenedAt, ResolvedAt time.Time // ResolvedAt is zero while it is open
	NodesJSON            string    // ids of the nodes that went down
	NoticeID             string
}

const userIncidentColumns = `id, user_id, opened_at, resolved_at, nodes_json, notice_id`

func scanUserIncident(row rowScanner) (UserIncident, error) {
	var i UserIncident
	var opened, resolved int64
	var notice sql.NullString
	if err := row.Scan(&i.ID, &i.UserID, &opened, &resolved, &i.NodesJSON, &notice); err != nil {
		return UserIncident{}, err
	}
	i.OpenedAt, i.ResolvedAt, i.NoticeID = fromUnix(opened), unixTime(resolved), notice.String
	return i, nil
}

// OpenUserIncident opens an incident (ResolvedAt is ignored: a new one is open). A person has one open incident at most: when
// there is one already, nothing is written and the call returns it with ErrUserIncidentOpen. The insert and the read of the open
// row are one batch, so what comes back is the row that holds the person's slot.
func (s *Store) OpenUserIncident(ctx context.Context, i UserIncident) (UserIncident, error) {
	results, err := s.batch(ctx,
		Stmt{Query: `INSERT INTO user_incident (id, user_id, opened_at, resolved_at, nodes_json, notice_id) VALUES (?, ?, ?, 0, ?, ?)
			ON CONFLICT(user_id, soft) WHERE resolved_at = 0 DO NOTHING`,
			Args: []any{i.ID, i.UserID, unix(i.OpenedAt), i.NodesJSON, nullableRef(i.NoticeID)}},
		Stmt{Query: `SELECT ` + userIncidentColumns + ` FROM user_incident WHERE user_id = ? AND resolved_at = 0 AND soft = 0`, Args: []any{i.UserID}, Returning: true},
	)
	if err != nil {
		return UserIncident{}, err
	}
	if len(results[1].Rows) != 1 {
		return UserIncident{}, errors.New("store: opened incident not found")
	}
	open, err := scanUserIncident(batchRow(results[1].Rows[0]))
	if err != nil {
		return UserIncident{}, err
	}
	if results[0].RowsAffected == 0 {
		return open, ErrUserIncidentOpen
	}
	return open, nil
}

// ResolveUserIncident closes an open incident; it reports false when there is none with this id.
func (s *Store) ResolveUserIncident(ctx context.Context, id string, now time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE user_incident SET resolved_at = ? WHERE id = ? AND resolved_at = 0`, unix(now), id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// UserOpenIncident is the open incident of a person; ErrNotFound when there is none.
func (s *Store) UserOpenIncident(ctx context.Context, user string) (UserIncident, error) {
	i, err := scanUserIncident(s.R.QueryRowContext(ctx, `SELECT `+userIncidentColumns+` FROM user_incident WHERE user_id = ? AND resolved_at = 0 AND soft = 0`, user))
	if errors.Is(err, sql.ErrNoRows) {
		return UserIncident{}, ErrNotFound
	}
	return i, err
}

// PurgeUserIncidents deletes the incidents that were resolved before olderThan; it returns how many went.
func (s *Store) PurgeUserIncidents(ctx context.Context, olderThan time.Time) (int64, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM user_incident WHERE resolved_at > 0 AND resolved_at < ?`, unix(olderThan))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// UserNotifySettings is every global setting of the notifications, key -> JSON value. A key that is not there has its default
// (below).
func (s *Store) UserNotifySettings(ctx context.Context) (map[string]string, error) {
	return s.userNotifyValues(ctx, `SELECT key, value_json FROM user_notify_setting`)
}

// UserNotifyOverrides is the settings that apply to one person only (the chat limit, the kinds switched off), key -> JSON value.
func (s *Store) UserNotifyOverrides(ctx context.Context, user string) (map[string]string, error) {
	return s.userNotifyValues(ctx, `SELECT key, value_json FROM user_notify_override WHERE user_id = ?`, user)
}

func (s *Store) userNotifyValues(ctx context.Context, query string, args ...any) (map[string]string, error) {
	rows, err := s.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

// SetUserNotifySetting stores the JSON value of a global setting.
func (s *Store) SetUserNotifySetting(ctx context.Context, key, value string) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO user_notify_setting (key, value_json) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json`, key, value)
	return err
}

// DeleteUserNotifySetting returns a global setting to its default.
func (s *Store) DeleteUserNotifySetting(ctx context.Context, key string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM user_notify_setting WHERE key = ?`, key)
	return err
}

// noticeKindStmts are the guard and the write of one kind: the key must still hold was ("" for none), then val ("" deletes it).
func noticeKindStmts(key, was, val string) (Stmt, Stmt) {
	g := guard(`coalesce((SELECT value_json FROM user_notify_setting WHERE key = ?), '') = ?`, key, was)
	if val == "" {
		return g, Stmt{Query: `DELETE FROM user_notify_setting WHERE key = ?`, Args: []any{key}}
	}
	return g, Stmt{Query: `INSERT INTO user_notify_setting (key, value_json) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json`, Args: []any{key, val}}
}

// UpdateUserNoticeKind applies a patch against the latest stored value, retrying concurrent edits (a compare-and-swap on the
// stored value). It returns the value now stored, "" for the default.
func (s *Store) UpdateUserNoticeKind(ctx context.Context, kind string, p UserNoticeKindPatch) (string, error) {
	key := UserNoticeSettingPrefix + kind
	var val string
	_, err := s.retryGuarded(ctx, func() ([]Stmt, error) {
		global, err := s.UserNotifySettings(ctx)
		if err != nil {
			return nil, err
		}
		if val, err = PatchUserNoticeKind(kind, global[key], p); err != nil {
			return nil, err
		}
		g, w := noticeKindStmts(key, global[key], val)
		return []Stmt{g, w}, nil
	})
	return val, err
}

// ErrUserNoticeStale: a setting is no longer what a plan saw, so none of its changes was written.
var ErrUserNoticeStale = errors.New("store: the notice settings changed since the plan")

// UserNoticeChange is one kind of a plan: Reset, or Patch put on Was, the stored value ("" for none) the plan was made against.
type UserNoticeChange struct {
	Kind  string
	Reset bool
	Patch UserNoticeKindPatch
	Was   string
}

// UserNoticeOffChange replaces the kinds switched off for a person (none: the setting goes); Was is the stored list the plan saw.
type UserNoticeOffChange struct {
	UserID string
	Off    []string
	Was    string
}

// UserNoticeSettingsChange is a complete setting and the stored value the plan saw.
type UserNoticeSettingsChange struct {
	Drafts                              *UserDraftSettings
	Incidents                           *UserIncidentSettings
	Journal                             *UserJournalSettings
	Broadcast                           *UserBroadcastSettings
	DraftsWas, IncidentsWas, JournalWas string
	BroadcastWas                        string
}

// ApplyUserNoticeChanges writes the changes of a plan in one batch: all of them, or ErrUserNoticeStale and nothing when any
// setting differs from its Was. A value that makes no sense is refused (ErrUserNoticeKind, UserNoticeValueError) before anything runs.
func (s *Store) ApplyUserNoticeChanges(ctx context.Context, kinds []UserNoticeChange, person *UserNoticeOffChange, settings ...UserNoticeSettingsChange) error {
	var guards, writes []Stmt
	seen := map[string]bool{}
	for _, c := range kinds {
		if seen[c.Kind] {
			return UserNoticeValueError{"kind_twice"}
		}
		seen[c.Kind] = true
		val := ""
		if _, ok := DefaultUserNoticeKinds()[c.Kind]; !ok {
			return ErrUserNoticeKind
		}
		if !c.Reset {
			var err error
			if val, err = PatchUserNoticeKind(c.Kind, c.Was, c.Patch); err != nil {
				return err
			}
		}
		g, w := noticeKindStmts(UserNoticeSettingPrefix+c.Kind, c.Was, val)
		guards, writes = append(guards, g), append(writes, w)
	}
	if person != nil {
		off, err := NormalizeUserNoticeOff(person.Off)
		if err != nil {
			return err
		}
		// the person is still there: INSERT ... SELECT writes nothing for one who is gone, and the rest must not be written either
		guards = append(guards, guard(`EXISTS (SELECT 1 FROM user WHERE id = ?)`, person.UserID))
		guards = append(guards, guard(`coalesce((SELECT value_json FROM user_notify_override WHERE user_id = ? AND key = ?), '') = ?`, person.UserID, UserNoticeOffKey, person.Was))
		if len(off) == 0 {
			writes = append(writes, Stmt{Query: `DELETE FROM user_notify_override WHERE user_id = ? AND key = ?`, Args: []any{person.UserID, UserNoticeOffKey}})
		} else {
			b, _ := json.Marshal(off)
			writes = append(writes, Stmt{Query: `INSERT INTO user_notify_override (user_id, key, value_json) SELECT id, ?, ? FROM user WHERE id = ?
				ON CONFLICT(user_id, key) DO UPDATE SET value_json = excluded.value_json`, Args: []any{UserNoticeOffKey, string(b), person.UserID}})
		}
	}
	if len(settings) > 1 {
		return UserNoticeValueError{"settings_twice"}
	}
	if len(settings) == 1 {
		v := settings[0]
		if v.Journal != nil {
			if v.Journal.Days < MinUserJournalDays || v.Journal.Days > MaxUserJournalDays {
				return UserNoticeValueError{"journal_days_invalid"}
			}
			b, _ := json.Marshal(v.Journal)
			g, w := noticeKindStmts(UserJournalSettingKey, v.JournalWas, string(b))
			guards, writes = append(guards, g), append(writes, w)
		}
		if v.Broadcast != nil {
			if v.Broadcast.GapMin < 0 || v.Broadcast.GapMin > MaxUserBroadcastGapMin {
				return UserNoticeValueError{"broadcast_gap_invalid"}
			}
			b, _ := json.Marshal(v.Broadcast)
			g, w := noticeKindStmts(UserBroadcastSettingKey, v.BroadcastWas, string(b))
			guards, writes = append(guards, g), append(writes, w)
		}
		if v.Drafts != nil {
			if err := ValidUserDraftSettings(*v.Drafts); err != nil {
				return err
			}
			b, _ := json.Marshal(struct {
				TTLMin   int  `json:"ttl_min"`
				AutoSend bool `json:"auto_send"`
			}{int(v.Drafts.TTL / time.Minute), v.Drafts.AutoSend})
			g, w := noticeKindStmts(UserDraftsSettingKey, v.DraftsWas, string(b))
			guards, writes = append(guards, g), append(writes, w)
		}
		if v.Incidents != nil {
			if err := ValidUserIncidentSettings(*v.Incidents); err != nil {
				return err
			}
			i := v.Incidents
			b, _ := json.Marshal(struct {
				Open     int    `json:"open_after_min"`
				Recover  int    `json:"recover_min"`
				Cooldown int    `json:"cooldown_min"`
				Template int    `json:"template"`
				Own      string `json:"own"`
				Scope    string `json:"scope"`
			}{int(i.OpenAfter / time.Minute), int(i.Recover / time.Minute), int(i.Cooldown / time.Minute), i.Template, i.Own, i.Scope})
			g, w := noticeKindStmts(UserIncidentsSettingKey, v.IncidentsWas, string(b))
			guards, writes = append(guards, g), append(writes, w)
		}
	}
	if len(writes) == 0 {
		return nil
	}
	_, err := s.batch(ctx, append(guards, writes...)...)
	if errors.Is(err, errGuard) {
		return ErrUserNoticeStale
	}
	return err
}

// SetUserNotifyOverride stores the JSON value of a setting for one person; ErrNotFound when there is no such person.
func (s *Store) SetUserNotifyOverride(ctx context.Context, user, key, value string) error {
	r, err := s.W.ExecContext(ctx, `INSERT INTO user_notify_override (user_id, key, value_json)
		SELECT id, ?, ? FROM user WHERE id = ?
		ON CONFLICT(user_id, key) DO UPDATE SET value_json = excluded.value_json`, key, value, user)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUserNotifyOverride returns a setting of one person to the global one.
func (s *Store) DeleteUserNotifyOverride(ctx context.Context, user, key string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM user_notify_override WHERE user_id = ? AND key = ?`, user, key)
	return err
}

// The defaults of the settings. A key with no row in user_notify_setting means its default, so a default changes with the code.
const (
	DefaultUserTelegramChatLimit       = 3                // chats per person, 1 to 10 globally
	DefaultUserNoticeRetentionDays     = 30               // how long the journal keeps finished notices
	DefaultUserNoticeApprovalTTL       = 30 * time.Minute // how long a draft waits for the owner
	DefaultUserIncidentThreshold       = 10 * time.Minute // every server down for this long opens an incident
	DefaultUserIncidentCooldown        = time.Hour        // one incident per person per this time
	DefaultUserIncidentMinimumDuration = 5 * time.Minute  // a server must work this long, one after the outage, to close an incident
	DefaultUserQuotaWarningPercent     = 80
	DefaultUserExpiryFirstThreshold    = 72 * time.Hour
	DefaultUserExpirySecondThreshold   = 24 * time.Hour
)

// UserNoticeKindDefault is the policy of a kind of notice when no setting changes it.
type UserNoticeKindDefault struct {
	Mode     string // "off", "ask" (a draft the owner approves) or "auto"
	Loud     bool   // false sends it without a sound
	Channels int    // UserNoticeTelegram | UserNoticeApp
}

// DefaultUserNoticeKinds is the default policy of every kind of notice but the owner's broadcast, which is sent by hand. The map
// is new on every call, so a caller may change it.
func DefaultUserNoticeKinds() map[string]UserNoticeKindDefault {
	both := UserNoticeTelegram | UserNoticeApp
	auto := func(loud bool) UserNoticeKindDefault {
		return UserNoticeKindDefault{Mode: "auto", Loud: loud, Channels: both}
	}
	return map[string]UserNoticeKindDefault{
		"expiry_soon":           auto(false),
		"expired":               auto(true),
		"quota_warn":            auto(false),
		"quota_over":            auto(true),
		"restored":              auto(false),
		"link_rotated":          auto(true),
		"device_removed":        auto(true),
		"awg_reconfig":          auto(true),
		"tg_key_changed":        auto(false),
		"device_limit":          auto(false),
		"incident_all_down":     {Mode: "ask", Loud: true, Channels: both},
		"incident_key_down":     {Mode: "auto", Loud: false, Channels: both},
		"incident_primary_down": {Mode: "off", Loud: false, Channels: both},
		"torrent":               {Mode: "off", Loud: true, Channels: both},
	}
}
