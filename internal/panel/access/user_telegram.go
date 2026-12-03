package access

import (
	"context"
	"errors"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The notifications to the person in Telegram, as the person's own page sees them (subs/telegram.go): which bot, the chats the
// person linked, the one-time link and the switches. The page only ever gets the row id of a chat, its language, when it was linked
// and whether announcements are on: never the Telegram chat id, its ciphertext or MAC, or the token. A person acts on their own
// chats only: every row is looked up with the user id of the link. The link code, the limit and the hash are the store's (the people's
// bot itself, package telegram, is not part of the Workers that serve the page).

// PageTelegramChat is one chat of the person, as the page shows it.
type PageTelegramChat struct {
	ID       string
	Lang     string
	Muted    bool // announcements are off
	LinkedAt time.Time
}

// PageTelegramState is what the block of the page draws: Bot is "" when there is no bot to link to (the block is hidden).
type PageTelegramState struct {
	Bot       string
	Limit     int
	Chats     []PageTelegramChat
	ExpiresIn time.Duration // how long the pending link still works, rounded up to a second; 0: none waits
}

// PageTelegramState reads the block of a person.
func (s *Service) PageTelegramState(ctx context.Context, userID string) (PageTelegramState, error) {
	var out PageTelegramState
	bot, err := s.st.UserTelegramBotUsername(ctx)
	if err != nil {
		return out, s.internal("read people's bot", err)
	}
	if bot == "" {
		return out, nil
	}
	chats, err := s.st.UserTelegramChats(ctx, userID)
	if err != nil {
		return out, s.internal("list people's chats", err)
	}
	out.Bot, out.Limit, out.Chats = bot, s.st.UserTelegramChatLimit(ctx, userID), make([]PageTelegramChat, 0, len(chats))
	for _, c := range chats {
		out.Chats = append(out.Chats, PageTelegramChat{ID: c.ID, Lang: c.Lang, Muted: c.Muted, LinkedAt: c.LinkedAt})
	}
	now := s.now()
	switch exp, err := s.st.UserTelegramCodeExpiry(ctx, userID, now); {
	case err == nil:
		out.ExpiresIn = exp.Sub(now).Truncate(time.Second) + time.Second
	case !errors.Is(err, store.ErrNotFound):
		return out, s.internal("read people's link code", err)
	}
	return out, nil
}

// BeginPageTelegramLink makes a fresh one-time link for the person and returns its t.me address. A person who has as many chats as
// the limit allows gets "chat_limit" and nothing is made; no bot is "no_bot".
func (s *Service) BeginPageTelegramLink(ctx context.Context, by, userID string) (string, error) {
	bot, err := s.st.UserTelegramBotUsername(ctx)
	if err != nil {
		return "", s.internal("read people's bot", err)
	}
	if bot == "" {
		return "", failed("no_bot")
	}
	n, err := s.st.CountUserTelegramChats(ctx, userID)
	if err != nil {
		return "", s.internal("count people's chats", err)
	}
	if limit := s.st.UserTelegramChatLimit(ctx, userID); n >= limit {
		return "", failed("chat_limit: %d", limit)
	}
	code, _, err := s.st.NewUserTelegramCode(ctx, userID, s.now())
	if err != nil {
		return "", s.internal("create people's link code", err)
	}
	s.audit(ctx, by, "user_telegram_link_begin", map[string]any{"user_id": userID})
	return "https://t.me/" + bot + "?start=" + code, nil
}

// CancelPageTelegramLink withdraws the pending link of the person.
func (s *Service) CancelPageTelegramLink(ctx context.Context, by, userID string) error {
	had, err := s.st.DeleteUserTelegramCode(ctx, userID)
	if err != nil {
		return s.internal("cancel people's link code", err)
	}
	if had {
		s.audit(ctx, by, "user_telegram_link_cancel", map[string]any{"user_id": userID})
	}
	return nil
}

// UnlinkPageTelegramChat disconnects one chat of the person; a chat that is gone (or is not theirs) is not an error, the answer is the same.
func (s *Service) UnlinkPageTelegramChat(ctx context.Context, by, userID, chat string) error {
	had, err := s.st.UnlinkUserTelegramChat(ctx, userID, chat)
	if err != nil {
		return s.internal("unlink people's chat", err)
	}
	if had {
		s.audit(ctx, by, "user_telegram_unlink", map[string]any{"user_id": userID, "by": "user"})
	}
	return nil
}

// MutePageTelegramChat switches the announcements of one chat of the person off (muted) or on.
func (s *Service) MutePageTelegramChat(ctx context.Context, by, userID, chat string, muted bool) error {
	switch err := s.st.SetUserTelegramChatMuted(ctx, userID, chat, muted); {
	case errors.Is(err, store.ErrNotFound):
		return notFound("chat")
	case err != nil:
		return s.internal("mute people's chat", err)
	}
	s.audit(ctx, by, "user_telegram_mute", map[string]any{"user_id": userID, "muted": muted})
	return nil
}
