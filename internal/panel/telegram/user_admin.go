package telegram

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// What the admin API does about the bot of the people and the chats of a person. The Connect service itself is
// usernotifyrpc (proto/mistgate/usernotify/v1), which only maps these to messages: this file imports no generated message, so
// the Workers that do not serve that service carry none of its descriptors. Levels are in auth/policy_usernotify.go; none of it
// is open to API tokens or MCP, and every method here refuses a token principal again on its own. Nothing returns the token or
// a Telegram chat id.

var errUserNotFound = fail(connect.CodeNotFound, "user_not_found")

// UserBotStatus is the card of the bot of the people.
type UserBotStatus struct {
	Configured   bool
	Username     string
	State        string // "", "ok", "unauthorized", "unreachable", "conflict" or "same_as_owner"
	LastSent     time.Time
	LastOK       time.Time
	Week         store.UserNoticeCounts
	People       int // people with at least one chat
	Chats        int
	ChatLimit    int // of everybody
	DefaultLimit int
}

// UserChatInfo is one chat of a person, by its row id.
type UserChatInfo struct {
	ID, Lang           string
	Muted              bool
	LinkedAt, LastSent time.Time
}

// UserChats is a person's chats and what the tab of the person needs next to them.
type UserChats struct {
	Chats          []UserChatInfo
	PendingExpires time.Time // zero: no code waits
	Limit          int       // that applies to this person
	LimitOverride  int       // the person's own, 0 = none
	BotConfigured  bool
}

func (s *Service) userBotStatus(ctx context.Context) (UserBotStatus, error) {
	global, _ := s.userChatLimits(ctx, "")
	out := UserBotStatus{ChatLimit: global, DefaultLimit: store.DefaultUserTelegramChatLimit}
	counts, err := s.st.UserNoticeWeekCounts(ctx, s.now())
	if err != nil {
		return out, err
	}
	out.Week = counts
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Configured, out.Username, out.State = true, b.Username, userBotOK
	out.LastOK = b.LastOK
	switch {
	case s.userBotIsOwners(ctx, b.BotID):
		out.State = userBotSameAsOwner
	case b.LastError != "":
		out.State = b.LastError
	}
	people, chats, lastSent, err := s.st.UserTelegramStats(ctx)
	if err != nil {
		return out, err
	}
	out.People, out.Chats, out.LastSent = people, chats, lastSent
	return out, nil
}

// UserBotState is the state of the bot of the people with no session and no counts: for the status of the integrations and its
// alerts, which ask on every pass. configured is false without a bot; state is "ok", "unauthorized", "unreachable", "conflict" or
// "same_as_owner".
func (s *Service) UserBotState(ctx context.Context) (configured bool, state string, lastOK time.Time, err error) {
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, "", time.Time{}, nil
	}
	if err != nil {
		return false, "", time.Time{}, err
	}
	state = userBotOK
	switch {
	case s.userBotIsOwners(ctx, b.BotID):
		state = userBotSameAsOwner
	case b.LastError != "":
		state = b.LastError
	}
	return true, state, b.LastOK, nil
}

func (s *Service) userBotCard(ctx context.Context) (UserBotStatus, error) {
	card, err := s.userBotStatus(ctx)
	if err != nil {
		s.log.Error("telegram: people's bot status", "code", "user_telegram_status_failed", "err", err)
		return card, errInternal
	}
	return card, nil
}

// UserBot is the card of the bot, for any signed-in admin.
func (s *Service) UserBot(ctx context.Context) (UserBotStatus, error) {
	if _, err := auth.SignedInSession(ctx); err != nil {
		return UserBotStatus{}, err
	}
	return s.userBotCard(ctx)
}

// SetUserBot sets the bot of the people: the owner, after a step-up. dropped is how many chats went with the old bot.
func (s *Service) SetUserBot(ctx context.Context, rawToken string) (card UserBotStatus, dropped int, err error) {
	a, err := owner(ctx)
	if err != nil {
		return card, 0, err
	}
	if err := s.stepUp(ctx); err != nil {
		return card, 0, err
	}
	token := vault.Redacted(strings.TrimSpace(rawToken))
	if !botTokenRe.MatchString(token.Reveal()) {
		return card, 0, fail(connect.CodeInvalidArgument, "token_invalid")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	me, err := s.uapi.getMe(cctx, token)
	if err != nil {
		if errCode(err) == "unauthorized" {
			return card, 0, fail(connect.CodeFailedPrecondition, "telegram_unauthorized")
		}
		return card, 0, fail(connect.CodeUnavailable, "telegram_unreachable")
	}
	if !me.IsBot || me.Username == "" {
		return card, 0, fail(connect.CodeInvalidArgument, "token_invalid")
	}
	// The owner's own bot is for the owner: it would hear the people's chats and the people would hear the panel's alerts.
	if s.userBotIsOwners(ctx, me.ID) {
		return card, 0, fail(connect.CodeFailedPrecondition, "user_bot_same_as_owner")
	}
	// Long polling and a webhook exclude each other; the panel takes no webhook, so one left on this bot is removed.
	if err := s.uapi.deleteWebhook(cctx, token); err != nil {
		s.log.Warn("telegram: people's bot deleteWebhook", "code", errCode(err))
	}
	dropped, err = s.st.SetUserTelegramBot(ctx, store.UserTelegramBot{Token: s.vault.Seal([]byte(token.Reveal()), userTokenRecordID), BotID: me.ID, Username: me.Username}, s.now())
	if err != nil {
		s.log.Error("telegram: save people's bot", "code", "user_telegram_bot_save_failed", "err", err)
		return card, 0, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_bot_set", map[string]any{"bot": me.Username, "dropped_chats": dropped})
	s.userBotChanged()
	card, err = s.userBotCard(ctx)
	return card, dropped, err
}

// ClearUserBot switches the bot off and forgets every chat: the owner, after a step-up.
func (s *Service) ClearUserBot(ctx context.Context) (card UserBotStatus, dropped int, err error) {
	a, err := owner(ctx)
	if err != nil {
		return card, 0, err
	}
	if err := s.stepUp(ctx); err != nil {
		return card, 0, err
	}
	dropped, err = s.st.ClearUserTelegramBot(ctx)
	if err != nil {
		s.log.Error("telegram: clear people's bot", "code", "user_telegram_bot_clear_failed", "err", err)
		return card, 0, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_bot_clear", map[string]any{"dropped_chats": dropped})
	s.userBotChanged()
	card, err = s.userBotCard(ctx)
	return card, dropped, err
}

// userOrNotFound checks that the person exists.
func (s *Service) userOrNotFound(ctx context.Context, id string) error {
	if id == "" {
		return fail(connect.CodeInvalidArgument, "user_id_required")
	}
	ok, err := s.st.UserExists(ctx, id)
	if err != nil {
		s.log.Error("telegram: read user", "code", "user_telegram_user_read_failed", "err", err)
		return errInternal
	}
	if !ok {
		return errUserNotFound
	}
	return nil
}

// BeginUserLink hands out the link of a person: the t.me address that holds a fresh one-time code, and when it runs out.
func (s *Service) BeginUserLink(ctx context.Context, user string) (link string, expires time.Time, err error) {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return "", expires, err
	}
	if err := s.userOrNotFound(ctx, user); err != nil {
		return "", expires, err
	}
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return "", expires, fail(connect.CodeFailedPrecondition, "user_bot_not_configured")
	}
	if err != nil {
		s.log.Error("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
		return "", expires, errInternal
	}
	n, err := s.st.CountUserTelegramChats(ctx, user)
	if err != nil {
		s.log.Error("telegram: count people's chats", "code", "user_telegram_chat_count_failed", "err", err)
		return "", expires, errInternal
	}
	if n >= s.userChatLimit(ctx, user) {
		return "", expires, fail(connect.CodeResourceExhausted, "user_chat_limit")
	}
	code, expires, err := s.newUserCode(ctx, user)
	if err != nil {
		s.log.Error("telegram: create people's link code", "code", "user_telegram_link_create_failed", "err", err)
		return "", expires, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_link_begin", map[string]any{"user_id": user})
	return "https://t.me/" + b.Username + "?start=" + code, expires, nil
}

// CancelUserLink withdraws the pending code of a person.
func (s *Service) CancelUserLink(ctx context.Context, user string) error {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return err
	}
	had, err := s.st.DeleteUserTelegramCode(ctx, user)
	if err != nil {
		s.log.Error("telegram: cancel people's link code", "code", "user_telegram_link_cancel_failed", "err", err)
		return errInternal
	}
	if had {
		s.auditCtx(ctx, a, "user_telegram_link_cancel", map[string]any{"user_id": user})
	}
	return nil
}

// UserChats lists a person's chats and the pending link.
func (s *Service) UserChats(ctx context.Context, user string) (UserChats, error) {
	var out UserChats
	if _, err := auth.SignedInSession(ctx); err != nil {
		return out, err
	}
	if err := s.userOrNotFound(ctx, user); err != nil {
		return out, err
	}
	chats, err := s.st.UserTelegramChats(ctx, user)
	if err != nil {
		s.log.Error("telegram: list people's chats", "code", "user_telegram_chat_list_failed", "err", err)
		return out, errInternal
	}
	for _, c := range chats {
		out.Chats = append(out.Chats, UserChatInfo{ID: c.ID, Lang: c.Lang, Muted: c.Muted, LinkedAt: c.LinkedAt, LastSent: c.LastSentAt})
	}
	if exp, err := s.st.UserTelegramCodeExpiry(ctx, user, s.now()); err == nil {
		out.PendingExpires = exp
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Error("telegram: read people's link code", "code", "user_telegram_link_read_failed", "err", err)
		return out, errInternal
	}
	global, own := s.userChatLimits(ctx, user)
	out.Limit, out.LimitOverride = global, own
	if own > 0 {
		out.Limit = own
	}
	switch _, err := s.st.UserTelegramBot(ctx); {
	case err == nil:
		out.BotConfigured = true
	case !errors.Is(err, store.ErrNotFound):
		s.log.Error("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
		return out, errInternal
	}
	return out, nil
}

// UnlinkUserChat forgets one chat of a person.
func (s *Service) UnlinkUserChat(ctx context.Context, user, chat string) error {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return err
	}
	had, err := s.st.UnlinkUserTelegramChat(ctx, user, chat)
	if err != nil {
		s.log.Error("telegram: unlink people's chat", "code", "user_telegram_unlink_failed", "err", err)
		return errInternal
	}
	if had {
		s.auditCtx(ctx, a, "user_telegram_unlink", map[string]any{"user_id": user, "by": "admin"})
	}
	return nil
}

// MuteUserChat switches the announcements of one chat of a person.
func (s *Service) MuteUserChat(ctx context.Context, user, chat string, muted bool) error {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return err
	}
	switch err := s.st.SetUserTelegramChatMuted(ctx, user, chat, muted); {
	case errors.Is(err, store.ErrNotFound):
		return fail(connect.CodeNotFound, "chat_not_found")
	case err != nil:
		s.log.Error("telegram: mute people's chat", "code", "user_telegram_mute_failed", "err", err)
		return errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_mute", map[string]any{"user_id": user, "muted": muted})
	return nil
}

// SetUserChatLimit sets the chat limit of everybody (user "") or of one person, 1 to 10; 0 returns it to the default. The owner's.
func (s *Service) SetUserChatLimit(ctx context.Context, user string, n int) error {
	a, err := owner(ctx)
	if err != nil {
		return err
	}
	if n != 0 && (n < 1 || n > maxChatLimit) {
		return fail(connect.CodeInvalidArgument, "limit_out_of_range")
	}
	if user != "" {
		if err := s.userOrNotFound(ctx, user); err != nil {
			return err
		}
	}
	switch {
	case user == "" && n == 0:
		err = s.st.DeleteUserNotifySetting(ctx, userChatLimitKey)
	case user == "":
		err = s.st.SetUserNotifySetting(ctx, userChatLimitKey, strconv.Itoa(n))
	case n == 0:
		err = s.st.DeleteUserNotifyOverride(ctx, user, userChatLimitKey)
	default:
		err = s.st.SetUserNotifyOverride(ctx, user, userChatLimitKey, strconv.Itoa(n))
	}
	if err != nil {
		s.log.Error("telegram: set people's chat limit", "code", "user_telegram_limit_failed", "err", err)
		return errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_chat_limit", map[string]any{"user_id": user, "limit": n})
	return nil
}

// TestUserBot sends the test to the owner's admin-linked chat using the people's bot.
func (s *Service) TestUserBot(ctx context.Context) error {
	a, err := owner(ctx)
	if err != nil {
		return err
	}
	link, err := s.st.TelegramLink(ctx, a.ID)
	if errors.Is(err, store.ErrNotFound) {
		return fail(connect.CodeFailedPrecondition, "owner_chat_not_linked")
	}
	if err != nil {
		return errInternal
	}
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return fail(connect.CodeFailedPrecondition, "user_bot_not_configured")
	}
	if err != nil {
		return errInternal
	}
	tok, ok := s.userToken(b)
	if !ok {
		return errInternal
	}
	s.mu.Lock()
	key := "user_bot:" + a.ID
	last, exists := s.lastTest[key]
	tooSoon := exists && s.now().Sub(last) < s.cfg.UserBotTestEvery
	if !tooSoon {
		s.lastTest[key] = s.now()
	}
	s.mu.Unlock()
	if tooSoon {
		return fail(connect.CodeResourceExhausted, "telegram_test_too_soon")
	}
	lang, _ := s.panel(ctx)
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.uapi.sendMessage(sctx, tok, link.ChatID, userTest.in(string(lang))); err != nil {
		// 403 or "chat not found": the owner never pressed Start in the people's bot. Their own chat only; no person's chat is touched.
		var ae *apiError
		if errors.As(err, &ae) && ae.chatGone() {
			return fail(connect.CodeFailedPrecondition, "telegram_not_started")
		}
		if errCode(err) == "unauthorized" {
			_, _ = s.st.SetUserTelegramBotSendState(ctx, "unauthorized", time.Time{})
			return fail(connect.CodeFailedPrecondition, "telegram_unauthorized")
		}
		return fail(connect.CodeUnavailable, "telegram_unreachable")
	}
	_, _ = s.st.SetUserTelegramBotSendState(ctx, "", s.now())
	return nil
}

// unlinkBlocked forgets a chat that cannot be written to and records it as by:"blocked" (the card's weekly count) only when this
// call actually removed the chat. The audit carries the person's id, never the chat id or any text.
func (s *Service) unlinkBlocked(ctx context.Context, mac []byte) {
	c, rerr := s.st.UserTelegramChatByMAC(ctx, mac) // a failed read must not keep a dead chat linked
	removed, err := s.st.UnlinkUserTelegramChatByMAC(ctx, mac)
	if err != nil {
		s.log.Warn("telegram: unlink people's chat", "code", "user_telegram_unlink_failed", "err", err)
		return
	}
	if removed && rerr == nil {
		s.auditAs(ctx, "user:"+c.UserID, "user_telegram_unlink", map[string]any{"user_id": c.UserID, "by": "blocked"}, store.AuditBot)
	}
}

// TestUserChat sends the fixed test message to one chat of a person at once, outside the outbox, in the language of the chat. It
// answers nil when Telegram took it. A chat that blocked the bot is forgotten, and the answer says so ("telegram_blocked"); a
// refused token is "telegram_unauthorized" and shows on the card of the bot; any other failure is "telegram_unreachable".
func (s *Service) TestUserChat(ctx context.Context, user, chat string) error {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return err
	}
	chats, err := s.st.UserTelegramChats(ctx, user)
	if err != nil {
		s.log.Error("telegram: list people's chats", "code", "user_telegram_chat_list_failed", "err", err)
		return errInternal
	}
	var c store.UserTelegramChat
	for _, ch := range chats {
		if ch.ID == chat {
			c = ch
		}
	}
	if c.ID == "" {
		return fail(connect.CodeNotFound, "chat_not_found")
	}
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return fail(connect.CodeFailedPrecondition, "user_bot_not_configured")
	}
	if err != nil {
		s.log.Error("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
		return errInternal
	}
	tok, ok := s.userToken(b)
	if !ok {
		return errInternal
	}
	id, err := s.openChatID(c)
	if err != nil {
		s.log.Error("telegram: open people's chat", "code", "user_telegram_chat_open_failed", "err", err)
		return errInternal
	}
	s.mu.Lock()
	tooSoon := s.now().Sub(s.lastTest[c.ID]) < testEvery
	if !tooSoon {
		s.lastTest[c.ID] = s.now()
	}
	s.mu.Unlock()
	if tooSoon {
		return fail(connect.CodeResourceExhausted, "telegram_test_too_soon")
	}
	panelLang, _ := s.panel(ctx)
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.uapi.sendMessage(sctx, tok, id, userTest.in(userLang(c.Lang, string(panelLang)))); err != nil {
		var ae *apiError
		switch {
		case errors.As(err, &ae) && ae.chatGone():
			s.unlinkBlocked(ctx, c.ChatMAC)
			s.auditCtx(ctx, a, "user_telegram_test", map[string]any{"user_id": user, "result": "blocked"})
			return fail(connect.CodeFailedPrecondition, "telegram_blocked")
		case errCode(err) == "unauthorized":
			if _, err := s.st.SetUserTelegramBotSendState(ctx, "unauthorized", time.Time{}); err != nil {
				s.log.Warn("telegram: save people's bot send state", "code", "user_telegram_state_store_failed", "err", err)
			}
			return fail(connect.CodeFailedPrecondition, "telegram_unauthorized")
		}
		s.log.Warn("telegram: people's chat test", "code", errCode(err))
		return fail(connect.CodeUnavailable, "telegram_unreachable")
	}
	if _, err := s.st.SetUserTelegramBotSendState(ctx, "", s.now()); err != nil {
		s.log.Warn("telegram: save people's bot send state", "code", "user_telegram_state_store_failed", "err", err)
	}
	s.auditCtx(ctx, a, "user_telegram_test", map[string]any{"user_id": user, "result": "ok"})
	return nil
}
