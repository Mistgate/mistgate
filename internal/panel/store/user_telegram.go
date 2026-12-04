package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// The Telegram side of the notifications to people: the bot of its own, the chats of the people who linked one and their
// one-time link codes. Tables: migration 00165. A chat belongs to a bot, so a different bot (or none) drops every link, every
// pending code and the Telegram channel of the notices still waiting, all in the same transaction.

var (
	// ErrUserTelegramChatLimit: the person already has as many chats as the limit allows.
	ErrUserTelegramChatLimit = errors.New("store: user telegram chat limit reached")
	// ErrUserTelegramChatTaken: the chat is linked to another person.
	ErrUserTelegramChatTaken = errors.New("store: user telegram chat already linked")
)

// UserTelegramBot is the stored bot of the notifications to people. Token is vault ciphertext and must never be returned by an
// RPC. Offset, LastError and LastOK are the state of the poller, for the card of the bot.
type UserTelegramBot struct {
	Token     []byte
	BotID     int64
	Username  string
	UpdatedAt time.Time
	Offset    int64
	LastError string
	LastOK    time.Time
}

// UserTelegramBot is the stored bot; ErrNotFound when none is set.
func (s *Store) UserTelegramBot(ctx context.Context) (UserTelegramBot, error) {
	var b UserTelegramBot
	var updated, lastOK int64
	err := s.R.QueryRowContext(ctx, `SELECT token, bot_id, username, updated_at, poll_offset, last_error, last_ok
		FROM user_telegram_bot WHERE id = 1`).Scan(&b.Token, &b.BotID, &b.Username, &updated, &b.Offset, &b.LastError, &lastOK)
	if errors.Is(err, sql.ErrNoRows) {
		return UserTelegramBot{}, ErrNotFound
	}
	if err != nil {
		return UserTelegramBot{}, err
	}
	b.UpdatedAt, b.LastOK = fromUnix(updated), unixTime(lastOK)
	return b, nil
}

// resetUserTelegramStmts drop what belongs to the bot stored now, unless it is the bot with id botID: its chats, its pending
// link codes, and the Telegram channel of the notices that have not finished (a notice for Telegram only goes, one for both
// channels keeps the app). The first statement's RowsAffected is the number of chats dropped. They must run before the bot row
// changes, because they read it.
func resetUserTelegramStmts(botID int64) []Stmt {
	other := `NOT EXISTS (SELECT 1 FROM user_telegram_bot WHERE id = 1 AND bot_id = ?)`
	return []Stmt{
		{Query: `DELETE FROM user_telegram_chat WHERE ` + other, Args: []any{botID}},
		{Query: `DELETE FROM user_telegram_code WHERE ` + other, Args: []any{botID}},
		{Query: `DELETE FROM user_notice WHERE done_at = 0 AND channels = ? AND ` + other, Args: []any{UserNoticeTelegram, botID}},
		{Query: `UPDATE user_notice SET channels = channels & ~? WHERE done_at = 0 AND (channels & ?) <> 0 AND ` + other,
			Args: []any{UserNoticeTelegram, UserNoticeTelegram, botID}},
	}
}

// SetUserTelegramBot stores the bot (token, id and username; the poller's state is kept for the same bot and zeroed for another).
// When it is another bot than the one stored, every chat, pending code and Telegram delivery goes with the old one; dropped says
// how many chats went.
func (s *Store) SetUserTelegramBot(ctx context.Context, b UserTelegramBot, now time.Time) (dropped int, err error) {
	stmts := append(resetUserTelegramStmts(b.BotID), Stmt{Query: `INSERT INTO user_telegram_bot (id, token, bot_id, username, updated_at)
		VALUES (1, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET token = excluded.token, username = excluded.username, updated_at = excluded.updated_at,
			poll_offset = CASE WHEN bot_id = excluded.bot_id THEN poll_offset ELSE 0 END,
			last_error = CASE WHEN bot_id = excluded.bot_id THEN last_error ELSE '' END,
			last_ok = CASE WHEN bot_id = excluded.bot_id THEN last_ok ELSE 0 END,
			bot_id = excluded.bot_id`,
		Args: []any{b.Token, b.BotID, b.Username, unix(now)}})
	results, err := s.batch(ctx, stmts...)
	if err != nil {
		return 0, err
	}
	return int(results[0].RowsAffected), nil
}

// ClearUserTelegramBot forgets the bot, every chat, every pending code and the Telegram channel of the unfinished notices (the
// app keeps its events); dropped says how many chats went.
func (s *Store) ClearUserTelegramBot(ctx context.Context) (dropped int, err error) {
	results, err := s.batch(ctx,
		// bot id 0 is no bot's id, so every row counts as another bot's
		append(resetUserTelegramStmts(0), Stmt{Query: `DELETE FROM user_telegram_bot`})...)
	if err != nil {
		return 0, err
	}
	return int(results[0].RowsAffected), nil
}

// SaveUserTelegramBotPoll stores the state of the poller: the next offset, the code of the last failure ("" after a success)
// and the time of the last success (zero: keep the stored one). False when no bot is set.
func (s *Store) SaveUserTelegramBotPoll(ctx context.Context, offset int64, lastError string, lastOK time.Time) (bool, error) {
	r, err := s.W.ExecContext(ctx, `UPDATE user_telegram_bot SET poll_offset = ?, last_error = ?, last_ok = max(last_ok, ?) WHERE id = 1`,
		offset, lastError, unixOrZero(lastOK))
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// SetUserTelegramBotSendState records how sending went, for the card of the bot, without touching the poller's offset: a failure
// code (the token was refused), or "" after a success, which clears a refused-token or unreachable error that a send has just
// disproved (a conflict is the poller's own and stays) and moves the time of the last success to ok. False when no bot is set.
func (s *Store) SetUserTelegramBotSendState(ctx context.Context, failure string, ok time.Time) (bool, error) {
	var r sql.Result
	var err error
	if failure != "" {
		r, err = s.W.ExecContext(ctx, `UPDATE user_telegram_bot SET last_error = ? WHERE id = 1`, failure)
	} else {
		r, err = s.W.ExecContext(ctx, `UPDATE user_telegram_bot SET last_ok = max(last_ok, ?),
			last_error = CASE WHEN last_error IN ('unauthorized', 'unreachable') THEN '' ELSE last_error END WHERE id = 1`, unixOrZero(ok))
	}
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// UserTelegramChat is one chat of a person. ChatEnc is vault ciphertext of the chat id, ChatMAC its keyed MAC.
type UserTelegramChat struct {
	ID, UserID           string
	ChatMAC, ChatEnc     []byte
	Lang                 string
	Muted                bool // announcements are off
	LinkedAt, LastSentAt time.Time
}

const userTelegramChatColumns = `id, user_id, chat_mac, chat_enc, lang, muted, linked_at, last_sent_at`

func scanUserTelegramChat(row rowScanner) (UserTelegramChat, error) {
	var c UserTelegramChat
	var linked, lastSent int64
	if err := row.Scan(&c.ID, &c.UserID, &c.ChatMAC, &c.ChatEnc, &c.Lang, &c.Muted, &linked, &lastSent); err != nil {
		return UserTelegramChat{}, err
	}
	c.LinkedAt, c.LastSentAt = fromUnix(linked), unixTime(lastSent)
	return c, nil
}

// LinkUserTelegramChat links a chat to a person unless the person already has limit chats (ErrUserTelegramChatLimit) or the
// chat belongs to another person (ErrUserTelegramChatTaken); ErrNotFound: no such person. The limit is part of the insert
// itself, so two calls at once cannot both take the last slot. A chat the person has linked already passes without a change.
func (s *Store) LinkUserTelegramChat(ctx context.Context, user string, mac, enc []byte, lang string, limit int, now time.Time) error {
	r, err := s.W.ExecContext(ctx, `INSERT INTO user_telegram_chat (id, user_id, chat_mac, chat_enc, lang, linked_at)
		SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM user WHERE id = ?)
			AND (SELECT count(*) FROM user_telegram_chat WHERE user_id = ?) < ?
		ON CONFLICT(chat_mac) DO NOTHING`,
		NewID("utc_"), user, mac, enc, lang, unix(now), user, user, limit)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	var owner string
	var userExists bool
	if err := s.W.QueryRowContext(ctx, `SELECT COALESCE((SELECT user_id FROM user_telegram_chat WHERE chat_mac = ?), ''),
		EXISTS (SELECT 1 FROM user WHERE id = ?)`, mac, user).Scan(&owner, &userExists); err != nil {
		return err
	}
	switch {
	case owner == user:
		return nil
	case owner != "":
		return ErrUserTelegramChatTaken
	case !userExists:
		return ErrNotFound
	default:
		return ErrUserTelegramChatLimit
	}
}

// UserTelegramChats lists a person's chats, the oldest first.
func (s *Store) UserTelegramChats(ctx context.Context, user string) ([]UserTelegramChat, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+userTelegramChatColumns+` FROM user_telegram_chat WHERE user_id = ? ORDER BY linked_at, id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UserTelegramChat
	for rows.Next() {
		c, err := scanUserTelegramChat(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UserTelegramChatByMAC is the chat with this MAC (what a message from the chat is looked up by); ErrNotFound when it is not linked.
func (s *Store) UserTelegramChatByMAC(ctx context.Context, mac []byte) (UserTelegramChat, error) {
	c, err := scanUserTelegramChat(s.R.QueryRowContext(ctx, `SELECT `+userTelegramChatColumns+` FROM user_telegram_chat WHERE chat_mac = ?`, mac))
	if errors.Is(err, sql.ErrNoRows) {
		return UserTelegramChat{}, ErrNotFound
	}
	return c, err
}

// CountUserTelegramChats is how many chats a person has linked.
func (s *Store) CountUserTelegramChats(ctx context.Context, user string) (int, error) {
	var n int
	err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM user_telegram_chat WHERE user_id = ?`, user).Scan(&n)
	return n, err
}

// UnlinkUserTelegramChat forgets a person's chat; it reports whether there was one.
func (s *Store) UnlinkUserTelegramChat(ctx context.Context, user, id string) (bool, error) {
	return s.deleteUserTelegramChat(ctx, `DELETE FROM user_telegram_chat WHERE user_id = ? AND id = ?`, user, id)
}

// UnlinkUserTelegramChatByMAC forgets the chat with this MAC (the person sent /stop, or blocked the bot); it reports whether
// there was one.
func (s *Store) UnlinkUserTelegramChatByMAC(ctx context.Context, mac []byte) (bool, error) {
	return s.deleteUserTelegramChat(ctx, `DELETE FROM user_telegram_chat WHERE chat_mac = ?`, mac)
}

func (s *Store) deleteUserTelegramChat(ctx context.Context, query string, args ...any) (bool, error) {
	r, err := s.W.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n > 0, err
}

// SetUserTelegramChatMuted switches the announcements of a person's chat off (true) or on; ErrNotFound when there is no such chat.
func (s *Store) SetUserTelegramChatMuted(ctx context.Context, user, id string, muted bool) error {
	return s.updateUserTelegramChat(ctx, `UPDATE user_telegram_chat SET muted = ? WHERE user_id = ? AND id = ?`, muted, user, id)
}

// SetUserTelegramChatLang sets the language of the messages to a person's chat; ErrNotFound when there is no such chat.
func (s *Store) SetUserTelegramChatLang(ctx context.Context, user, id, lang string) error {
	return s.updateUserTelegramChat(ctx, `UPDATE user_telegram_chat SET lang = ? WHERE user_id = ? AND id = ?`, lang, user, id)
}

// SetUserTelegramChatLastSent records when the last message reached a person's chat; ErrNotFound when there is no such chat.
func (s *Store) SetUserTelegramChatLastSent(ctx context.Context, user, id string, now time.Time) error {
	return s.updateUserTelegramChat(ctx, `UPDATE user_telegram_chat SET last_sent_at = ? WHERE user_id = ? AND id = ?`, unix(now), user, id)
}

func (s *Store) updateUserTelegramChat(ctx context.Context, query string, args ...any) error {
	r, err := s.W.ExecContext(ctx, query, args...)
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

// SetUserTelegramCode stores a one-time link code by its hash. A person has at most one pending code: a new one replaces it.
func (s *Store) SetUserTelegramCode(ctx context.Context, hash, user string, expires time.Time) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO user_telegram_code (hash, user_id, expires_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET hash = excluded.hash, expires_at = excluded.expires_at`, hash, user, unix(expires))
	return err
}

// HasPendingUserTelegramCode is the one-row check the edge tick uses before it starts a long poll.
func (s *Store) HasPendingUserTelegramCode(ctx context.Context, now time.Time) (bool, error) {
	var one int
	err := s.R.QueryRowContext(ctx, `SELECT 1 FROM user_telegram_code WHERE expires_at > ? LIMIT 1`, unix(now)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// PendingTelegramLinkCodes says in one read whether the owner's bot has anything to hear (an admin's link code waits, or a card of a
// draft is open and a button may be pressed) and whether a person's link code waits for the bot of the people: what the edge tick
// asks before it long-polls either bot.
func (s *Store) PendingTelegramLinkCodes(ctx context.Context, now time.Time) (admin, people bool, err error) {
	err = s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM telegram_link_code WHERE expires_at > ?) OR EXISTS (SELECT 1 FROM user_draft WHERE closed_at = 0),
		EXISTS (SELECT 1 FROM user_telegram_code WHERE expires_at > ?)`, unix(now), unix(now)).Scan(&admin, &people)
	return admin, people, err
}

// TakeUserTelegramCode atomically consumes a code before it expires and returns its person; ErrNotFound when the code is
// unknown, spent or expired. DELETE ... RETURNING makes concurrent polls single use.
func (s *Store) TakeUserTelegramCode(ctx context.Context, hash string, now time.Time) (string, error) {
	var user string
	err := s.W.QueryRowContext(ctx, `DELETE FROM user_telegram_code WHERE hash = ? AND expires_at > ? RETURNING user_id`, hash, unix(now)).Scan(&user)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return user, err
}

// UserTelegramStats counts the people with a chat, the chats, and says when the last message reached any of them (zero: never).
func (s *Store) UserTelegramStats(ctx context.Context) (people, chats int, lastSent time.Time, err error) {
	var last int64
	err = s.R.QueryRowContext(ctx, `SELECT count(DISTINCT user_id), count(*), COALESCE(max(last_sent_at), 0) FROM user_telegram_chat`).Scan(&people, &chats, &last)
	return people, chats, unixTime(last), err
}

// UserExists says whether there is a person with this id.
func (s *Store) UserExists(ctx context.Context, user string) (bool, error) {
	var ok bool
	err := s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user WHERE id = ?)`, user).Scan(&ok)
	return ok, err
}

// UserTelegramCodeExpiry is when the pending link code of a person runs out; ErrNotFound when there is none (or it has run out).
func (s *Store) UserTelegramCodeExpiry(ctx context.Context, user string, now time.Time) (time.Time, error) {
	var exp int64
	err := s.R.QueryRowContext(ctx, `SELECT expires_at FROM user_telegram_code WHERE user_id = ? AND expires_at > ?`, user, unix(now)).Scan(&exp)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	return fromUnix(exp), err
}

// DeleteUserTelegramCode withdraws the pending link code of a person; it reports whether there was one.
func (s *Store) DeleteUserTelegramCode(ctx context.Context, user string) (bool, error) {
	return s.deleteUserTelegramChat(ctx, `DELETE FROM user_telegram_code WHERE user_id = ?`, user)
}

// The link code and the chat limit are the store's, not the Telegram package's: the public Worker hands out a link on the page of a
// person (package access) and must not import the bot to do it.

const (
	// UserTelegramCodeTTL is how long a link code of a person lives.
	UserTelegramCodeTTL = 15 * time.Minute
	// UserTelegramChatLimitKey is the key of the chat limit in user_notify_setting (everybody) and user_notify_override (one person).
	UserTelegramChatLimitKey = "telegram_chat_limit"
	// MaxUserTelegramChatLimit is the largest chat limit that can be set.
	MaxUserTelegramChatLimit = 10
)

// UserTelegramCodeHash is what is stored of a link code: the hex of its SHA-256.
func UserTelegramCodeHash(code string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(h[:])
}

// NewUserTelegramCode makes the one-time link code of a person (26 characters of base32: 130 bits, so 128 bits of entropy) that
// lives UserTelegramCodeTTL from now. A new code replaces the person's earlier one. Only its hash is stored.
func (s *Store) NewUserTelegramCode(ctx context.Context, user string, now time.Time) (code string, expires time.Time, err error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	code = strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]))
	expires = now.Add(UserTelegramCodeTTL)
	if err := s.SetUserTelegramCode(ctx, UserTelegramCodeHash(code), user, expires); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// UserTelegramChatLimits is the limit of everybody (the setting, or the default) and the person's own (0 when there is none).
func (s *Store) UserTelegramChatLimits(ctx context.Context, user string) (global, own int) {
	global = DefaultUserTelegramChatLimit
	if all, err := s.UserNotifySettings(ctx); err == nil {
		if n, ok := UserTelegramLimitValue(all[UserTelegramChatLimitKey]); ok {
			global = n
		}
	}
	if user != "" {
		if ov, err := s.UserNotifyOverrides(ctx, user); err == nil {
			own, _ = UserTelegramLimitValue(ov[UserTelegramChatLimitKey])
		}
	}
	return global, own
}

// UserTelegramChatLimit is how many chats a person may link.
func (s *Store) UserTelegramChatLimit(ctx context.Context, user string) int {
	global, own := s.UserTelegramChatLimits(ctx, user)
	if own > 0 {
		return own
	}
	return global
}

// UserTelegramLimitValue reads a stored limit (a JSON number); ok is false for none or one out of range.
func UserTelegramLimitValue(v string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	return n, err == nil && n >= 1 && n <= MaxUserTelegramChatLimit
}

// UserTelegramBotUsername is the username of the people's bot as the page of a person offers it: "" when no bot is set, or when it is
// the owner's own (that bot is not polled for the people, so a link to it would never be taken).
func (s *Store) UserTelegramBotUsername(ctx context.Context) (string, error) {
	var name string
	err := s.R.QueryRowContext(ctx, `SELECT username FROM user_telegram_bot WHERE id = 1
		AND NOT EXISTS (SELECT 1 FROM telegram_bot WHERE id = 1 AND bot_id = user_telegram_bot.bot_id)`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}
