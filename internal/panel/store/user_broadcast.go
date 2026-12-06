package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// The owner's broadcast: one notice of the kind "broadcast" for each person it reaches, written by one batch (SendUserBroadcast).
//
// The audience is "all" (everybody but the people the owner disabled: an expired term or used-up traffic does not leave a person
// out), "group" (a person's group or one of their extra groups is in ids) or "users" (ids). The channels of a person are the
// ones asked for (UserNoticeTelegram, UserNoticeApp) that they have: Telegram, a chat that is not muted (a broadcast respects
// /mute); the app, a device that has the notifications on (the partial index device_app_notify). A person with none is not written
// for, and so no row has channels 0.
//
// The notice holds the owner's text in approval_text (the sender and the app text read it as written) and, in params_json, "want",
// the channels asked for. Its dedupe is "broadcast:<id>:<person>", so a broadcast's rows are one range of the unique index.
//
// The pause between two broadcasts is the setting "broadcast" ({"gap_min":10}); its state is the key "broadcast.last"
// ({"id","at"}) of the same table. The check of the pause, the new state and the rows are one batch: of two owners who send together
// the second finds the pause started and writes nothing.

const (
	UserBroadcastKind       = "broadcast"
	UserBroadcastSettingKey = "broadcast"
	userBroadcastLastKey    = "broadcast.last"
	userBroadcastMaxIDs     = 5000
	// DefaultUserBroadcastGap is the pause between two broadcasts when the setting does not say.
	DefaultUserBroadcastGap = 10 * time.Minute
	// MaxUserBroadcastGapMin is the longest pause the setting may ask for: a day.
	MaxUserBroadcastGapMin = 1440
)

// ErrUserBroadcastTooSoon: the pause after the last broadcast is not over; nothing was written.
var ErrUserBroadcastTooSoon = errors.New("store: the pause between broadcasts is not over")

// ErrUserBroadcastAudience: the audience is not all, group or users, or names too many ids.
var ErrUserBroadcastAudience = errors.New("store: the audience of the broadcast is invalid")

// UserBroadcastSettings is the pause between two broadcasts, in minutes (0 to 1440).
type UserBroadcastSettings struct {
	GapMin int `json:"gap_min"`
}

// ResolveUserBroadcastSettings is the effective pause: the stored one, or the default when there is none or it is out of bounds.
func ResolveUserBroadcastSettings(global map[string]string) UserBroadcastSettings {
	var v struct {
		GapMin *int `json:"gap_min"`
	}
	if json.Unmarshal([]byte(global[UserBroadcastSettingKey]), &v) != nil || v.GapMin == nil || *v.GapMin < 0 || *v.GapMin > MaxUserBroadcastGapMin {
		return UserBroadcastSettings{GapMin: int(DefaultUserBroadcastGap / time.Minute)}
	}
	return UserBroadcastSettings{GapMin: *v.GapMin}
}

// UserBroadcast is what a broadcast is and to whom; the text is already validated and trimmed (telegram.ValidateUserBroadcast).
type UserBroadcast struct {
	Text     string
	Audience string   // "all", "group" or "users"
	IDs      []string // group ids, or user ids
	Channels int      // UserNoticeTelegram | UserNoticeApp; 0 = both
	Loud     bool
}

// UserBroadcastReach counts the people of the audience: Reach have at least one channel, NoChannel none; Telegram and App count
// the people each reaches (one person may be in both).
type UserBroadcastReach struct {
	Reach, NoChannel, Telegram, App int
}

const (
	broadcastHasChat   = `EXISTS (SELECT 1 FROM user_telegram_chat c WHERE c.user_id = u.id AND c.muted = 0)`
	broadcastHasDevice = `EXISTS (SELECT 1 FROM device d INDEXED BY device_app_notify WHERE d.user_id = u.id AND d.key_hash IS NOT NULL AND d.revoked_at IS NULL AND d.app_notify = 'on')`
)

// people is the "FROM user u WHERE ..." of the audience, with its ch column (the channels this person gets) and its arguments.
func (b UserBroadcast) people() (query string, args []any, err error) {
	want := b.Channels
	if want == 0 {
		want = UserNoticeTelegram | UserNoticeApp
	}
	if want < 0 || want > UserNoticeTelegram|UserNoticeApp || len(b.IDs) > userBroadcastMaxIDs {
		return "", nil, ErrUserBroadcastAudience
	}
	var ch []string
	if want&UserNoticeTelegram != 0 {
		ch = append(ch, `(CASE WHEN `+broadcastHasChat+` THEN 1 ELSE 0 END)`)
	}
	if want&UserNoticeApp != 0 {
		ch = append(ch, `(CASE WHEN `+broadcastHasDevice+` THEN 2 ELSE 0 END)`)
	}
	where := ""
	switch ids := accJSON(b.IDs); b.Audience {
	case "all":
		where = `1`
	case "group":
		where, args = `(u.group_id IN (SELECT value FROM json_each(?)) OR EXISTS (SELECT 1 FROM user_extra_group x WHERE x.user_id = u.id AND x.group_id IN (SELECT value FROM json_each(?))))`, []any{ids, ids}
	case "users":
		where, args = `u.id IN (SELECT value FROM json_each(?))`, []any{ids}
	default:
		return "", nil, ErrUserBroadcastAudience
	}
	return `SELECT u.id AS id, ` + strings.Join(ch, " + ") + ` AS ch FROM user u WHERE u.disabled = 0 AND ` + where, args, nil
}

// CountUserBroadcast says who the broadcast would reach. One read; the numbers are of this moment.
func (s *Store) CountUserBroadcast(ctx context.Context, b UserBroadcast) (UserBroadcastReach, error) {
	var out UserBroadcastReach
	q, args, err := b.people()
	if err != nil {
		return out, err
	}
	var total int
	err = s.R.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(ch = 0), 0), coalesce(sum((ch & 1) <> 0), 0), coalesce(sum((ch & 2) <> 0), 0) FROM (`+q+`)`, args...).
		Scan(&total, &out.NoChannel, &out.Telegram, &out.App)
	out.Reach = total - out.NoChannel
	return out, err
}

// UserBroadcastLast is the last broadcast: its id and when it was sent ("" and the zero time for none).
func (s *Store) UserBroadcastLast(ctx context.Context) (id string, at time.Time, global map[string]string, err error) {
	global, err = s.UserNotifySettings(ctx)
	if err != nil {
		return "", at, nil, err
	}
	var v struct {
		ID string `json:"id"`
		At int64  `json:"at"`
	}
	if json.Unmarshal([]byte(global[userBroadcastLastKey]), &v) == nil && v.ID != "" {
		return v.ID, unixTime(v.At), global, nil
	}
	return "", at, global, nil
}

// UserBroadcastNext is when the next broadcast is allowed; the zero time when it is allowed now.
func (s *Store) UserBroadcastNext(ctx context.Context, now time.Time) (time.Time, error) {
	_, at, global, err := s.UserBroadcastLast(ctx)
	if err != nil || at.IsZero() {
		return time.Time{}, err
	}
	next := at.Add(time.Duration(ResolveUserBroadcastSettings(global).GapMin) * time.Minute)
	if !next.After(now) {
		return time.Time{}, nil
	}
	return next, nil
}

// SendUserBroadcast writes one notice for each person the broadcast reaches and starts the pause, in one batch. It returns the id
// of the broadcast and how many people it wrote for. ErrUserBroadcastTooSoon when the last broadcast was less than the pause ago,
// and then nothing was written; a send that reaches nobody (the people lost their channels meanwhile) writes nothing and does not
// start the pause: the stamp is written only when rows of this broadcast exist, in the same batch.
func (s *Store) SendUserBroadcast(ctx context.Context, b UserBroadcast, now time.Time) (id string, reach int64, err error) {
	q, args, err := b.people()
	if err != nil {
		return "", 0, err
	}
	global, err := s.UserNotifySettings(ctx)
	if err != nil {
		return "", 0, err
	}
	gap := time.Duration(ResolveUserBroadcastSettings(global).GapMin) * time.Minute
	id = NewID("ubc_")
	want := b.Channels
	if want == 0 {
		want = UserNoticeTelegram | UserNoticeApp
	}
	last, _ := json.Marshal(struct {
		ID string `json:"id"`
		At int64  `json:"at"`
	}{id, now.Unix()})
	params := fmt.Sprintf(`{"want":%d}`, want)
	results, err := s.batch(ctx,
		guard(`NOT EXISTS (SELECT 1 FROM user_notify_setting WHERE key = ? AND coalesce(json_extract(value_json, '$.at'), 0) > ?)`, userBroadcastLastKey, now.Add(-gap).Unix()),
		Stmt{Query: `INSERT INTO user_notice (id, user_id, kind, dedupe, params_json, loud, channels, created_at, due_at, approval_text)
			SELECT 'ubn_' || lower(hex(randomblob(10))), p.id, 'broadcast', ? || p.id, ?, ?, p.ch, ?, ?, ? FROM (` + q + `) p WHERE p.ch <> 0`,
			Args: append([]any{"broadcast:" + id + ":", params, b.Loud, now.Unix(), now.Unix(), b.Text}, args...)},
		// the pause starts only when rows of this broadcast were written: a send that wrote none (everybody lost their channels) costs nothing
		Stmt{Query: `INSERT INTO user_notify_setting (key, value_json) SELECT ?, ? WHERE EXISTS (SELECT 1 FROM user_notice WHERE dedupe >= ? AND dedupe < ?)
			ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json`, Args: []any{userBroadcastLastKey, string(last), "broadcast:" + id + ":", "broadcast:" + id + ";"}},
	)
	if errors.Is(err, errGuard) {
		return "", 0, ErrUserBroadcastTooSoon
	}
	if err != nil {
		return "", 0, err
	}
	return id, results[1].RowsAffected, nil
}

// UserBroadcastStatus is how a broadcast fares: the people it was written for and, of those meant for Telegram, how it went (Pending
// is not done, Blocked is a person left with no chat, Dropped is a refusal or the last retry failed), and how many people the
// app has given it to. Counted from the rows by dedupe; zeros for an id that has no rows (purged, or never made).
type UserBroadcastStatus struct {
	ID                                        string
	SentAt                                    time.Time
	Text                                      string
	People, TGPeople, AppPeople               int
	Pending, Sent, Blocked, Dropped, AppTaken int
}

// UserBroadcastSummary counts the rows of one broadcast (the last one when id is "") with one range read of the unique index dedupe.
func (s *Store) UserBroadcastSummary(ctx context.Context, id string) (UserBroadcastStatus, error) {
	out := UserBroadcastStatus{ID: id}
	if id == "" {
		last, _, _, err := s.UserBroadcastLast(ctx)
		if err != nil || last == "" {
			return out, err
		}
		out.ID = last
	}
	from, to := "broadcast:"+out.ID+":", "broadcast:"+out.ID+";" // ';' follows ':'
	var created int64
	err := s.R.QueryRowContext(ctx, `SELECT count(*),
			coalesce(sum((channels & 1) <> 0), 0), coalesce(sum((channels & 2) <> 0), 0),
			coalesce(sum((channels & 1) <> 0 AND done_at = 0), 0), coalesce(sum((channels & 1) <> 0 AND result = 'sent'), 0),
			coalesce(sum((channels & 1) <> 0 AND result = 'unlinked'), 0), coalesce(sum((channels & 1) <> 0 AND result = 'dropped'), 0),
			coalesce(sum((channels & 2) <> 0 AND app_taken_count > 0), 0), coalesce(min(created_at), 0)
		FROM user_notice WHERE dedupe >= ? AND dedupe < ?`, from, to).
		Scan(&out.People, &out.TGPeople, &out.AppPeople, &out.Pending, &out.Sent, &out.Blocked, &out.Dropped, &out.AppTaken, &created)
	if err != nil || out.People == 0 {
		return out, err
	}
	out.SentAt = unixTime(created)
	err = s.R.QueryRowContext(ctx, `SELECT approval_text FROM user_notice WHERE dedupe >= ? AND dedupe < ? LIMIT 1`, from, to).Scan(&out.Text)
	return out, err
}
