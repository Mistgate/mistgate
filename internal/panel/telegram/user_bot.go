package telegram

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The bot of the people: a second bot, never the owner's, through which the panel tells the people who use it about their term,
// their traffic and failures. This file is the half that listens: it hears "/start <code>" (a person links a chat), /stop and
// /mute, and answers nobody else. Sending the notices is the outbox sender's job. The state of the bot (token, offset, last error)
// lives in user_telegram_bot, so every Worker and every process sees one card.
//
// Updates come by long polling only. The VPS polls for ever; the edge polls only while a link code is waiting, under the lease
// "user-telegram-poll" so that two isolates do not poll one bot (Telegram answers the second with 409).

const (
	userTokenRecordID = "user_telegram_bot.token"
	userLinkCodeTTL   = 15 * time.Minute
	userPollLease     = "user-telegram-poll"
	// userChatLimitKey is the key of the chat limit in user_notify_setting (everybody) and user_notify_override (one person).
	userChatLimitKey = "telegram_chat_limit"
	maxChatLimit     = 10
)

// The state of the bot of the people, what GetUserBot says (and what user_telegram_bot.last_error holds, bar "ok").
const (
	userBotOK            = "ok"
	userBotUnauthorized  = "unauthorized"
	userBotUnreachable   = "unreachable"
	userBotConflict      = "conflict"
	userBotSameAsOwner   = "same_as_owner"
	userBotNotConfigured = ""
)

// chatMAC is the keyed MAC of a Telegram chat id: how a message from a chat finds its link without the id being stored in the clear.
func (s *Service) chatMAC(chat int64) []byte {
	h := hmac.New(sha256.New, s.chatKey)
	h.Write([]byte(strconv.FormatInt(chat, 10)))
	return h.Sum(nil)
}

// chatRecordID binds a sealed chat id to its chat: a blob cannot be moved to another row.
func chatRecordID(mac []byte) string { return "user_telegram_chat:" + hex.EncodeToString(mac) }

// openChatID reads the Telegram chat id of a stored chat.
func (s *Service) openChatID(c store.UserTelegramChat) (int64, error) {
	pt, err := s.vault.Open(c.ChatEnc, chatRecordID(c.ChatMAC))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(pt), 10, 64)
}

// userToken is the token of the people's bot, opened from the vault for one use.
func (s *Service) userToken(b store.UserTelegramBot) (vault.Redacted, bool) {
	pt, err := s.vault.Open(b.Token, userTokenRecordID)
	if err != nil {
		s.log.Error("telegram: the stored people's bot token cannot be opened", "code", "user_telegram_token_open_failed", "err", err)
		return "", false
	}
	return vault.Redacted(pt), true
}

// userBotIsOwners: the people's bot is the owner's own (the owner changed theirs to it after it was set here). Both would take the
// same updates, so neither is polled for the people.
func (s *Service) userBotIsOwners(ctx context.Context, botID int64) bool {
	b, err := s.st.TelegramBot(ctx)
	return err == nil && b.BotID == botID
}

// userBotChanged ends the poll in flight and makes the loop look at the new bot at once.
func (s *Service) userBotChanged() {
	s.mu.Lock()
	stop := s.userPollStop
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	select {
	case s.userWake <- struct{}{}:
	default:
	}
}

// ---- polling

// userPollLoop is the VPS: one long poll after another until ctx ends.
func (s *Service) userPollLoop(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		ran, err := s.pollUserBot(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			wait := backoff
			var ae *apiError
			if errors.As(err, &ae) && ae.RetryAfter > 0 {
				wait = retryAfterWait(ae.RetryAfter)
			} else {
				backoff = min(backoff*2, 5*time.Minute)
			}
			s.log.Warn("telegram: people's bot getUpdates", "code", errCode(err), "retry_in", wait.String())
			s.wait(ctx, wait, s.userWake)
		case !ran:
			s.wait(ctx, 15*time.Second, s.userWake)
		default:
			backoff = time.Second
		}
	}
}

// PollPendingUserLink is a bounded poll of the people's bot on its own. It asks D1 for a waiting link code first, so with none the
// edge makes no call to Telegram, and holds the lease while it polls. The edge tick uses PollPendingLinkCodes, which does the one
// read for both bots.
func (s *Service) PollPendingUserLink(ctx context.Context) error {
	pending, err := s.st.HasPendingUserTelegramCode(ctx, s.now())
	if err != nil || !pending {
		return err
	}
	return s.pollUserLink(ctx)
}

// pollUserLink is one bounded poll of the people's bot, under the lease user-telegram-poll.
func (s *Service) pollUserLink(ctx context.Context) error {
	holder := store.NewID("lease_")
	taken, err := s.st.TakeLease(ctx, userPollLease, holder, 45*time.Second, s.now())
	if err != nil || !taken {
		return err
	}
	defer func() {
		if err := s.st.ReleaseLease(context.WithoutCancel(ctx), userPollLease, holder); err != nil && ctx.Err() == nil {
			s.log.Warn("telegram: release people's poll lease", "code", "user_telegram_lease_release_failed", "err", err)
		}
	}()
	_, err = s.pollUserBot(ctx)
	return err
}

// pollUserBot is one getUpdates of the people's bot and the handling of what it brought. ran says whether it asked Telegram at
// all (false: no bot, or a bot the owner uses too). A failure is stored as the card's error and returned.
func (s *Service) pollUserBot(ctx context.Context) (ran bool, err error) {
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if s.userBotIsOwners(ctx, b.BotID) {
		s.saveUserPoll(ctx, b.Offset, userBotSameAsOwner, time.Time{})
		return false, nil
	}
	tok, ok := s.userToken(b)
	if !ok {
		return false, nil
	}
	pctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.PollTimeout+15)*time.Second)
	s.mu.Lock()
	s.userPollStop = cancel
	s.mu.Unlock()
	ups, err := s.uapi.getUpdates(pctx, tok, b.Offset, s.cfg.PollTimeout)
	cut := pctx.Err() // before cancel: set only when the poll was cut short
	cancel()
	s.mu.Lock()
	s.userPollStop = nil
	s.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if cut != nil && !errors.Is(cut, context.DeadlineExceeded) {
			return true, nil // the bot changed under the poll: start over with the new one
		}
		code := errCode(err)
		s.saveUserPoll(ctx, b.Offset, code, time.Time{})
		return true, err
	}
	// Another isolate may have replaced the bot while this poll was in flight; its updates and its offset belong to the old one.
	if cur, err := s.st.UserTelegramBot(ctx); err != nil || cur.BotID != b.BotID {
		return true, err
	}
	offset := b.Offset
	for _, u := range ups {
		offset = max(offset, u.UpdateID+1)
		if u.Message != nil {
			s.handleUserMessage(ctx, tok, *u.Message)
		}
	}
	s.saveUserPoll(ctx, offset, "", s.now())
	return true, nil
}

func (s *Service) saveUserPoll(ctx context.Context, offset int64, code string, ok time.Time) {
	if _, err := s.st.SaveUserTelegramBotPoll(ctx, offset, code, ok); err != nil && ctx.Err() == nil {
		s.log.Warn("telegram: save people's bot poll", "code", "user_telegram_poll_store_failed", "err", err)
	}
}

// ---- what a person says to the bot

// handleUserMessage answers a private chat. A chat that is not linked gets an answer only to "/start <code>"; every other word from
// it, and everything from a group, gets none, so a stranger who finds the bot learns nothing from it.
func (s *Service) handleUserMessage(ctx context.Context, tok vault.Redacted, m tgMessage) {
	if m.Chat.Type != "private" {
		return
	}
	fields := strings.Fields(m.Text)
	if len(fields) == 0 {
		return
	}
	cmd, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	mac := s.chatMAC(m.Chat.ID)
	chat, err := s.st.UserTelegramChatByMAC(ctx, mac)
	linked := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("telegram: read people's chat", "code", "user_telegram_chat_read_failed", "err", err)
		return
	}
	switch {
	case cmd == "/start" && len(fields) >= 2:
		s.linkUserChat(ctx, tok, m, mac, chat, linked, fields[1])
	case !linked:
		return
	case cmd == "/start":
		s.userReply(ctx, tok, m.Chat.ID, mac, userWelcome.in(chat.Lang))
	case cmd == "/stop":
		if ok, err := s.st.UnlinkUserTelegramChatByMAC(ctx, mac); err != nil {
			s.log.Warn("telegram: unlink people's chat", "code", "user_telegram_unlink_failed", "err", err)
		} else if ok {
			s.auditAs(ctx, "user:"+chat.UserID, "user_telegram_unlink", map[string]any{"user_id": chat.UserID, "by": "chat"}, store.AuditBot)
			s.userReply(ctx, tok, m.Chat.ID, nil, userStopped.in(chat.Lang))
		}
	case cmd == "/mute" || cmd == "/unmute":
		muted := cmd == "/mute" && !chat.Muted // /mute switches, /unmute only ever switches off
		if err := s.st.SetUserTelegramChatMuted(ctx, chat.UserID, chat.ID, muted); err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				s.log.Warn("telegram: mute people's chat", "code", "user_telegram_mute_failed", "err", err)
			}
			return
		}
		text := userUnmuted
		if muted {
			text = userMuted
		}
		s.userReply(ctx, tok, m.Chat.ID, mac, text.in(chat.Lang))
	}
}

// linkUserChat takes the code of "/start <code>" and links the chat to the person it was made for. A code that is not good, a chat
// that belongs to another person and a person with as many chats as the limit allows each get a short reason in the person's own
// language. A new link is told to the person's other chats, and written to the audit.
func (s *Service) linkUserChat(ctx context.Context, tok vault.Redacted, m tgMessage, mac []byte, chat store.UserTelegramChat, linked bool, code string) {
	panelLang, _ := s.panel(ctx)
	lang := userLang(langCode(m), string(panelLang))
	if linked {
		lang = chat.Lang // an answer to a chat that is known follows its own language, not what the client says today
	}
	user, err := s.st.TakeUserTelegramCode(ctx, codeHash(code), s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.userReply(ctx, tok, m.Chat.ID, mac, userBadCode.in(lang))
		return
	case err != nil:
		s.log.Warn("telegram: consume people's link code", "code", "user_telegram_link_consume_failed", "err", err)
		return
	}
	if linked && chat.UserID == user {
		s.userReply(ctx, tok, m.Chat.ID, mac, userWelcome.in(lang)) // the same chat linking again changes nothing and tells nobody
		return
	}
	limit := s.userChatLimit(ctx, user)
	before, err := s.st.UserTelegramChats(ctx, user)
	if err != nil {
		s.log.Warn("telegram: read people's chats", "code", "user_telegram_chat_read_failed", "err", err)
		return
	}
	enc := s.vault.Seal([]byte(strconv.FormatInt(m.Chat.ID, 10)), chatRecordID(mac))
	switch err := s.st.LinkUserTelegramChat(ctx, user, mac, enc, lang, limit, s.now()); {
	case errors.Is(err, store.ErrUserTelegramChatLimit):
		s.userReply(ctx, tok, m.Chat.ID, mac, userLimitText(lang, limit))
		return
	case errors.Is(err, store.ErrUserTelegramChatTaken):
		s.userReply(ctx, tok, m.Chat.ID, mac, userTaken.in(lang))
		return
	case errors.Is(err, store.ErrNotFound): // the person was deleted while the code waited
		s.userReply(ctx, tok, m.Chat.ID, mac, userBadCode.in(lang))
		return
	case err != nil:
		s.log.Warn("telegram: link people's chat", "code", "user_telegram_link_failed", "err", err)
		return
	}
	s.auditAs(ctx, "user:"+user, "user_telegram_link", map[string]any{"user_id": user, "chats": len(before) + 1}, store.AuditBot)
	s.userReply(ctx, tok, m.Chat.ID, mac, userWelcome.in(lang))
	for _, c := range before { // the person's other chats hear of it, loudly: it may not have been the person
		id, err := s.openChatID(c)
		if err != nil {
			s.log.Warn("telegram: open people's chat", "code", "user_telegram_chat_open_failed", "err", err)
			continue
		}
		s.userReply(ctx, tok, id, c.ChatMAC, userNewChat.in(c.Lang))
	}
}

func langCode(m tgMessage) string {
	if m.From == nil {
		return ""
	}
	return m.From.LanguageCode
}

// userReply sends a plain message from the people's bot. A chat that cannot be written to any more (the person blocked the bot or
// deleted the chat) is forgotten; mac is nil for a chat that is forgotten already.
func (s *Service) userReply(ctx context.Context, tok vault.Redacted, chat int64, mac []byte, text string) {
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := s.uapi.sendMessage(sctx, tok, chat, text)
	if err == nil || ctx.Err() != nil {
		return
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.chatGone() && mac != nil {
		if _, err := s.st.UnlinkUserTelegramChatByMAC(ctx, mac); err != nil {
			s.log.Warn("telegram: unlink people's chat", "code", "user_telegram_unlink_failed", "err", err)
		}
		return
	}
	s.log.Warn("telegram: people's reply", "code", errCode(err))
}

// ---- link codes and the chat limit

// newUserCode makes the one-time code of a person (26 characters of base32: 130 bits, so 128 bits of entropy) that lives
// userLinkCodeTTL. A new code replaces the person's earlier one. Only its hash is stored.
func (s *Service) newUserCode(ctx context.Context, user string) (code string, expires time.Time, err error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	code = strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]))
	expires = s.now().Add(userLinkCodeTTL)
	if err := s.st.SetUserTelegramCode(ctx, codeHash(code), user, expires); err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// userChatLimits is the limit of everybody (the setting, or the default) and the person's own (0 when there is none).
func (s *Service) userChatLimits(ctx context.Context, user string) (global, own int) {
	global = store.DefaultUserTelegramChatLimit
	if all, err := s.st.UserNotifySettings(ctx); err == nil {
		if n, ok := limitValue(all[userChatLimitKey]); ok {
			global = n
		}
	}
	if user != "" {
		if ov, err := s.st.UserNotifyOverrides(ctx, user); err == nil {
			own, _ = limitValue(ov[userChatLimitKey])
		}
	}
	return global, own
}

// userChatLimit is how many chats a person may link.
func (s *Service) userChatLimit(ctx context.Context, user string) int {
	global, own := s.userChatLimits(ctx, user)
	if own > 0 {
		return own
	}
	return global
}

// limitValue reads a stored limit (a JSON number); ok is false for none or one out of range.
func limitValue(v string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	return n, err == nil && n >= 1 && n <= maxChatLimit
}
