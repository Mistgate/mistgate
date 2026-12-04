package store

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// The drafts of the notices to people that wait for the owner (mode ask), and the cards that tell him. Table: migration 00166. The
// rows of a draft are user_notice rows with approval 'pending' (decided by SetUserNoticeApprovalByDraft, burned by
// ExpireUserNoticeApprovals); here is what the owner's bot needs on top: the same rows made into one draft, the card of each, and
// the settings of how long a draft waits.

// UserDraftsSettingKey is the key of user_notify_setting that holds the settings of the drafts, {"ttl_min":30,"auto_send":false}.
const UserDraftsSettingKey = "drafts"

// The closing of a card, the values of user_draft.outcome.
const (
	UserDraftSent      = "sent"
	UserDraftDismissed = "dismissed"
	UserDraftExpired   = "expired"
)

// UserDraftSettings is how drafts of ask mode are treated.
type UserDraftSettings struct {
	TTL      time.Duration // how long a draft waits for the owner
	AutoSend bool          // at the end of that time the draft goes out by itself instead of burning
}

// ResolveUserDraftSettings reads the settings of the drafts from the global settings: a missing or bad field means its default
// (30 minutes, burn), so a bad row never makes a draft go out or live for ever. ttl_min is 1 to 1440.
func ResolveUserDraftSettings(global map[string]string) UserDraftSettings {
	out := UserDraftSettings{TTL: DefaultUserNoticeApprovalTTL}
	var set struct {
		TTLMin   *int  `json:"ttl_min"`
		AutoSend *bool `json:"auto_send"`
	}
	if json.Unmarshal([]byte(global[UserDraftsSettingKey]), &set) != nil {
		return out
	}
	if set.TTLMin != nil && *set.TTLMin >= 1 && *set.TTLMin <= 1440 {
		out.TTL = time.Duration(*set.TTLMin) * time.Minute
	}
	if set.AutoSend != nil {
		out.AutoSend = *set.AutoSend
	}
	return out
}

// ValidUserDraftSettings checks the values before writing and names the invalid field.
func ValidUserDraftSettings(v UserDraftSettings) error {
	if v.TTL < time.Minute || v.TTL > 1440*time.Minute || v.TTL%time.Minute != 0 {
		return UserNoticeValueError{"ttl_min_invalid"}
	}
	return nil
}

// UserDraftWork says in one read whether a draft waits for an answer (a pending row) or a card is still open: nothing else in the
// drafts' pass has anything to do when both are false.
func (s *Store) UserDraftWork(ctx context.Context) (pending, open bool, err error) {
	err = s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_notice WHERE approval = 'pending'),
		EXISTS (SELECT 1 FROM user_draft WHERE closed_at = 0)`).Scan(&pending, &open)
	return pending, open, err
}

// overdueUserNotice is the condition of a draft that waited ttl (two arguments, both the instant it was made before): a draft burns
// or goes out whole, so one old row takes the others of its draft with it.
const overdueAge = `created_at <= ? OR draft_id IN (SELECT draft_id FROM user_notice WHERE approval = 'pending' AND created_at <= ?)`
const overdueUserNotice = `approval = 'pending' AND (` + overdueAge + `)`

// ApproveOverdueUserNotices approves, with no text of the owner's, the drafts that waited ttl (the setting "auto_send": the
// alternative of ExpireUserNoticeApprovals). It returns how many rows it approved.
func (s *Store) ApproveOverdueUserNotices(ctx context.Context, now time.Time, ttl time.Duration) (int64, error) {
	before := unix(now.Add(-ttl))
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET approval = 'approved' WHERE `+overdueUserNotice, before, before)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// GroupUserDrafts makes a card row for every draft that waits and has none yet. Rows with no draft join one draft per kind (the
// producers of the status kinds make a row, and so a draft, per person: 40 people whose term ends are one card); rows of a draft
// that has an id (an incident) keep it. Only what was made at or before settled is taken, so a burst that is still being written
// is not cut in two. Both statements are safe to repeat and to run twice at once, and a crash between them is mended by the next
// pass: the second one finds the draft ids the first one gave.
func (s *Store) GroupUserDrafts(ctx context.Context, now, settled time.Time) error {
	// the id is the kind and the millisecond of the pass; text, not a bound number, so D1 and SQLite write the same digits
	if _, err := s.W.ExecContext(ctx, `UPDATE user_notice SET draft_id = 'dg_' || kind || '_' || ?
		WHERE approval = 'pending' AND draft_id IS NULL AND created_at <= ?`, strconv.FormatInt(now.UnixMilli(), 10), unix(settled)); err != nil {
		return err
	}
	_, err := s.W.ExecContext(ctx, `INSERT INTO user_draft (id, kind, created_at)
		SELECT draft_id, MIN(kind), MIN(created_at) FROM user_notice
		WHERE approval = 'pending' AND draft_id IS NOT NULL AND draft_id NOT IN (SELECT id FROM user_draft)
		GROUP BY draft_id HAVING MAX(created_at) <= ?
		ON CONFLICT(id) DO NOTHING`, unix(settled))
	return err
}

// UserDraft is the card of a draft with what its rows say now. The counts are people (a person with two rows counts once).
type UserDraft struct {
	ID, Kind  string
	CreatedAt time.Time // when the oldest row of the draft was made: the draft burns a wait after it
	ShownAt   time.Time // zero until every owner chat has its card
	DecidedAt time.Time // zero until a decided card could not be closed: the panel gives up a while after
	Msgs      string    // JSON object, admin id -> id of the card message
	Outcome   string    // UserDraft*, "" while the card is open
	People    int       // how many people the closed card told about
	// Pending, Approved and Expired count people by the state of their rows; a draft with none of them was dismissed.
	Pending, Approved, Expired int
	// Informed is how many of the Pending people hold a soft incident (UserIncidentSoftParams): they were not hit, their group or
	// fleet was. The people hit are Pending - Informed.
	Informed int
	Text     string // the owner's own text of the rows, "" while there is none
	Sample   string // params_json of the first row that is not a soft incident: the text of the card is rendered from it
}

const userDraftSelect = `SELECT d.id, d.kind, d.created_at, d.shown_at, d.decided_at, d.msgs, d.outcome, d.people,
	COUNT(DISTINCT CASE WHEN n.approval = 'pending' THEN n.user_id END),
	COUNT(DISTINCT CASE WHEN n.approval = 'pending' AND n.kind = 'incident_all_down' AND n.params_json = '` + UserIncidentSoftParams + `' THEN n.user_id END),
	COUNT(DISTINCT CASE WHEN n.approval = 'approved' THEN n.user_id END),
	COUNT(DISTINCT CASE WHEN n.approval = 'expired' THEN n.user_id END),
	COALESCE((SELECT p.approval_text FROM user_notice p WHERE p.draft_id = d.id AND p.approval_text <> '' ORDER BY p.created_at, p.id LIMIT 1), ''),
	COALESCE((SELECT p.params_json FROM user_notice p WHERE p.draft_id = d.id AND p.params_json <> '` + UserIncidentSoftParams + `' ORDER BY p.created_at, p.id LIMIT 1), '{}')
	FROM user_draft d LEFT JOIN user_notice n ON n.draft_id = d.id `

func scanUserDraft(row rowScanner) (UserDraft, error) {
	var d UserDraft
	var created, shown, decided int64
	err := row.Scan(&d.ID, &d.Kind, &created, &shown, &decided, &d.Msgs, &d.Outcome, &d.People, &d.Pending, &d.Informed, &d.Approved, &d.Expired, &d.Text, &d.Sample)
	d.CreatedAt, d.ShownAt, d.DecidedAt = fromUnix(created), unixTime(shown), unixTime(decided)
	return d, err
}

// userDrafts reads at most limit cards that match a WHERE clause of userDraftSelect (with its arguments), oldest first.
func (s *Store) userDrafts(ctx context.Context, where string, limit int, args ...any) ([]UserDraft, error) {
	rows, err := s.R.QueryContext(ctx, userDraftSelect+`WHERE `+where+` GROUP BY d.id ORDER BY d.created_at, d.id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserDraft
	for rows.Next() {
		d, err := scanUserDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const userDraftWaits = `EXISTS (SELECT 1 FROM user_notice w WHERE w.draft_id = d.id AND w.approval = 'pending')`

// OpenUserDrafts is the cards that are not closed, oldest first, at most 20.
func (s *Store) OpenUserDrafts(ctx context.Context) ([]UserDraft, error) {
	return s.userDrafts(ctx, `d.closed_at = 0`, 20)
}

// UnshownUserDrafts is the open cards that wait for an answer and are not on every owner's screen yet, oldest first. It is a read of
// its own so that the cards that are shown and still wait (any number of them) never crowd out a new one.
func (s *Store) UnshownUserDrafts(ctx context.Context, limit int) ([]UserDraft, error) {
	return s.userDrafts(ctx, `d.closed_at = 0 AND d.shown_at = 0 AND `+userDraftWaits, limit)
}

// DecidedUserDrafts is the open cards none of whose rows waits any more: their copies are to be edited and the card closed.
func (s *Store) DecidedUserDrafts(ctx context.Context) ([]UserDraft, error) {
	return s.userDrafts(ctx, `d.closed_at = 0 AND NOT `+userDraftWaits, 20)
}

// UserDraft is one card, closed or not; ErrNotFound when there is none with this id.
func (s *Store) UserDraft(ctx context.Context, id string) (UserDraft, error) {
	drafts, err := s.userDrafts(ctx, `d.id = ?`, 1, id)
	switch {
	case err != nil:
		return UserDraft{}, err
	case len(drafts) == 0:
		return UserDraft{}, ErrNotFound
	}
	return drafts[0], nil
}

// UserDraftByCard is the draft whose card for this admin is this message, open or not (a card of a closed draft stays in the chat);
// ErrNotFound when the message is no card of theirs.
func (s *Store) UserDraftByCard(ctx context.Context, adminID string, messageID int64) (UserDraft, error) {
	if messageID == 0 { // 0 is "no copy" in msgs
		return UserDraft{}, ErrNotFound
	}
	drafts, err := s.userDrafts(ctx, `EXISTS (SELECT 1 FROM json_each(d.msgs) m WHERE m.key = ? AND m.value = ?)`, 1, adminID, messageID)
	if err != nil {
		return UserDraft{}, err
	}
	if len(drafts) == 0 {
		return UserDraft{}, ErrNotFound
	}
	return drafts[0], nil
}

// SetUserDraftText is the owner's own text for a draft: it goes to every row that still waits, in one statement that is also the
// check of the deadline (as in DecideUserDraft). A draft that is decided, burnt, closed or has waited ttl changes nothing (0 rows), so
// a text never lands after the press or the clock that decided the draft, nor ahead of the pass that burns or auto-sends it, and the
// press that comes after it sends this text. The soft rows of an incident (UserIncidentSoftParams) are left out: they always read as
// their template, and a text stored on them would be one nobody says.
func (s *Store) SetUserDraftText(ctx context.Context, draftID, text string, now time.Time, ttl time.Duration) (int64, error) {
	before := unix(now.Add(-ttl))
	r, err := s.W.ExecContext(ctx, `UPDATE user_notice SET approval_text = ? WHERE draft_id = ? AND approval = 'pending' AND NOT (`+overdueAge+`)
		AND NOT (kind = 'incident_all_down' AND params_json = '`+UserIncidentSoftParams+`')
		AND EXISTS (SELECT 1 FROM user_draft d WHERE d.id = user_notice.draft_id AND d.closed_at = 0)`, text, draftID, before, before)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// DecideUserDraft is the owner's button: it decides the rows of the draft in one statement that is also the check of the deadline.
// A draft that has waited ttl decides nothing (0 rows): what the deadline does (burn, or send) is what stands, whenever it is run.
func (s *Store) DecideUserDraft(ctx context.Context, id, approval string, now time.Time, ttl time.Duration) (int64, error) {
	return s.DecideUserDraftBy(ctx, id, approval, now, ttl, "")
}

// UserDraftDecidedByKey is the key in a card's msgs that names the admin whose press decided the draft: "@by:" and the admin id, with
// the value 0 like a copy that is not there. It is written in the batch that decides the rows, so whoever edits the copies later (a
// retry, a second isolate) finds it; no admin id starts with "@", so it never stands for a copy.
const UserDraftDecidedByKey = "@by:"

// DecideUserDraftBy is DecideUserDraft that also records who decided (by, an admin id; "" for none). The record is made only when
// there are rows this press decides: a guard of the same shape as the decision precedes it in the same batch, so a press that came
// after the deadline records nothing.
func (s *Store) DecideUserDraftBy(ctx context.Context, id, approval string, now time.Time, ttl time.Duration, by string) (int64, error) {
	before := unix(now.Add(-ttl))
	where := `draft_id = ? AND NOT (` + overdueAge + `)`
	decide, err := decideUserNoticesStmt(approval, "", true, now, where, id, before, before)
	if err != nil {
		return 0, err
	}
	var stmts []Stmt
	if by != "" && !strings.ContainsAny(by, `"\`) {
		stmts = append(stmts, Stmt{Query: `UPDATE user_draft SET msgs = json_set(msgs, ?, 0) WHERE id = ? AND closed_at = 0
			AND EXISTS (SELECT 1 FROM user_notice WHERE approval = 'pending' AND ` + where + `)`,
			Args: []any{`$."` + UserDraftDecidedByKey + by + `"`, id, id, before, before}})
	}
	stmts = append(stmts, decide)
	res, err := s.batch(ctx, stmts...)
	if err != nil {
		return 0, err
	}
	return res[len(res)-1].RowsAffected, nil
}

// MarkUserDraftDecided notes when a decided card first could not be closed.
func (s *Store) MarkUserDraftDecided(ctx context.Context, id string, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `UPDATE user_draft SET decided_at = ? WHERE id = ? AND decided_at = 0`, unix(now), id)
	return err
}

// SetUserDraftShown stores the cards that were sent so far (msgs; the record of who decided stays) and, when every owner has one, the moment it was done.
func (s *Store) SetUserDraftShown(ctx context.Context, id, msgs string, shownAt time.Time) error {
	_, err := s.W.ExecContext(ctx, `UPDATE user_draft SET msgs = json_patch(?, coalesce((SELECT json_group_object(key, 0) FROM json_each(user_draft.msgs) WHERE key LIKE '@by:%'), '{}')), shown_at = ?
		WHERE id = ? AND closed_at = 0`, msgs, unixOrZero(shownAt), id)
	return err
}

// CloseUserDraft closes a card with the way the draft ended; false when it was closed already.
func (s *Store) CloseUserDraft(ctx context.Context, id, outcome string, people int, now time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE user_draft SET closed_at = ?, outcome = ?, people = ? WHERE id = ? AND closed_at = 0`, unix(now), outcome, people, id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// PurgeUserDrafts deletes the cards closed before olderThan (with the journal of the notices); it returns how many went.
func (s *Store) PurgeUserDrafts(ctx context.Context, olderThan time.Time) (int64, error) {
	r, err := s.W.ExecContext(ctx, `DELETE FROM user_draft WHERE closed_at > 0 AND closed_at < ?`, unix(olderThan))
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
