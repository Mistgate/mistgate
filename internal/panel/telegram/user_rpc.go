package telegram

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// The calls of TelegramService about the bot of the people and the chats of a person (levels: auth/policy.go). None is open to API
// tokens or MCP. Nothing here returns the token or a Telegram chat id.

var errUserNotFound = fail(connect.CodeNotFound, "user_not_found")

// userBotProto is the card of the bot: what is stored, how the last poll went and the counts.
func (s *Service) userBotProto(ctx context.Context) (*adminv1.UserBot, error) {
	global, _ := s.userChatLimits(ctx, "")
	out := &adminv1.UserBot{ChatLimit: int32(global), ChatLimitDefault: store.DefaultUserTelegramChatLimit}
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Configured, out.Username, out.State = true, b.Username, userBotOK
	switch {
	case s.userBotIsOwners(ctx, b.BotID):
		out.State = userBotSameAsOwner
	case b.LastError != "":
		out.State = b.LastError
	}
	people, chats, lastSent, err := s.st.UserTelegramStats(ctx)
	if err != nil {
		return nil, err
	}
	out.LinkedPeople, out.LinkedChats = int32(people), int32(chats)
	if !lastSent.IsZero() {
		out.LastSentUnix = lastSent.Unix()
	}
	return out, nil
}

func (s *Service) userBotCard(ctx context.Context) (*adminv1.UserBot, error) {
	card, err := s.userBotProto(ctx)
	if err != nil {
		s.log.Error("telegram: people's bot status", "code", "user_telegram_status_failed", "err", err)
		return nil, errInternal
	}
	return card, nil
}

func (r rpc) GetUserBot(ctx context.Context, _ *connect.Request[adminv1.GetUserBotRequest]) (*connect.Response[adminv1.GetUserBotResponse], error) {
	if _, err := auth.SignedInSession(ctx); err != nil {
		return nil, err
	}
	card, err := r.s.userBotCard(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.GetUserBotResponse{Bot: card}), nil
}

func (r rpc) SetUserBot(ctx context.Context, req *connect.Request[adminv1.SetUserBotRequest]) (*connect.Response[adminv1.SetUserBotResponse], error) {
	a, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.s.stepUp(ctx); err != nil {
		return nil, err
	}
	s := r.s
	token := vault.Redacted(strings.TrimSpace(req.Msg.Token))
	if !botTokenRe.MatchString(token.Reveal()) {
		return nil, fail(connect.CodeInvalidArgument, "token_invalid")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	me, err := s.uapi.getMe(cctx, token)
	if err != nil {
		if errCode(err) == "unauthorized" {
			return nil, fail(connect.CodeFailedPrecondition, "telegram_unauthorized")
		}
		return nil, fail(connect.CodeUnavailable, "telegram_unreachable")
	}
	if !me.IsBot || me.Username == "" {
		return nil, fail(connect.CodeInvalidArgument, "token_invalid")
	}
	// The owner's own bot is for the owner: it would hear the people's chats and the people would hear the panel's alerts.
	if s.userBotIsOwners(ctx, me.ID) {
		return nil, fail(connect.CodeFailedPrecondition, "user_bot_same_as_owner")
	}
	// Long polling and a webhook exclude each other; the panel takes no webhook, so one left on this bot is removed.
	if err := s.uapi.deleteWebhook(cctx, token); err != nil {
		s.log.Warn("telegram: people's bot deleteWebhook", "code", errCode(err))
	}
	dropped, err := s.st.SetUserTelegramBot(ctx, store.UserTelegramBot{Token: s.vault.Seal([]byte(token.Reveal()), userTokenRecordID), BotID: me.ID, Username: me.Username}, s.now())
	if err != nil {
		s.log.Error("telegram: save people's bot", "code", "user_telegram_bot_save_failed", "err", err)
		return nil, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_bot_set", map[string]any{"bot": me.Username, "dropped_chats": dropped})
	s.userBotChanged()
	card, err := s.userBotCard(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.SetUserBotResponse{Bot: card, DroppedChats: int32(dropped)}), nil
}

func (r rpc) ClearUserBot(ctx context.Context, _ *connect.Request[adminv1.ClearUserBotRequest]) (*connect.Response[adminv1.ClearUserBotResponse], error) {
	a, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	if err := r.s.stepUp(ctx); err != nil {
		return nil, err
	}
	s := r.s
	dropped, err := s.st.ClearUserTelegramBot(ctx)
	if err != nil {
		s.log.Error("telegram: clear people's bot", "code", "user_telegram_bot_clear_failed", "err", err)
		return nil, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_bot_clear", map[string]any{"dropped_chats": dropped})
	s.userBotChanged()
	card, err := s.userBotCard(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.ClearUserBotResponse{Bot: card, DroppedChats: int32(dropped)}), nil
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

func (r rpc) BeginUserTelegramLink(ctx context.Context, req *connect.Request[adminv1.BeginUserTelegramLinkRequest]) (*connect.Response[adminv1.BeginUserTelegramLinkResponse], error) {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return nil, err
	}
	s, user := r.s, req.Msg.UserId
	if err := s.userOrNotFound(ctx, user); err != nil {
		return nil, err
	}
	b, err := s.st.UserTelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fail(connect.CodeFailedPrecondition, "user_bot_not_configured")
	}
	if err != nil {
		s.log.Error("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
		return nil, errInternal
	}
	n, err := s.st.CountUserTelegramChats(ctx, user)
	if err != nil {
		s.log.Error("telegram: count people's chats", "code", "user_telegram_chat_count_failed", "err", err)
		return nil, errInternal
	}
	if n >= s.userChatLimit(ctx, user) {
		return nil, fail(connect.CodeResourceExhausted, "user_chat_limit")
	}
	code, expires, err := s.newUserCode(ctx, user)
	if err != nil {
		s.log.Error("telegram: create people's link code", "code", "user_telegram_link_create_failed", "err", err)
		return nil, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_link_begin", map[string]any{"user_id": user})
	return connect.NewResponse(&adminv1.BeginUserTelegramLinkResponse{
		DeepLink: "https://t.me/" + b.Username + "?start=" + code, ExpiresUnix: expires.Unix(),
	}), nil
}

func (r rpc) CancelUserTelegramLink(ctx context.Context, req *connect.Request[adminv1.CancelUserTelegramLinkRequest]) (*connect.Response[adminv1.CancelUserTelegramLinkResponse], error) {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return nil, err
	}
	s, user := r.s, req.Msg.UserId
	had, err := s.st.DeleteUserTelegramCode(ctx, user)
	if err != nil {
		s.log.Error("telegram: cancel people's link code", "code", "user_telegram_link_cancel_failed", "err", err)
		return nil, errInternal
	}
	if had {
		s.auditCtx(ctx, a, "user_telegram_link_cancel", map[string]any{"user_id": user})
	}
	return connect.NewResponse(&adminv1.CancelUserTelegramLinkResponse{}), nil
}

func (r rpc) ListUserTelegramChats(ctx context.Context, req *connect.Request[adminv1.ListUserTelegramChatsRequest]) (*connect.Response[adminv1.ListUserTelegramChatsResponse], error) {
	if _, err := auth.SignedInSession(ctx); err != nil {
		return nil, err
	}
	s, user := r.s, req.Msg.UserId
	if err := s.userOrNotFound(ctx, user); err != nil {
		return nil, err
	}
	chats, err := s.st.UserTelegramChats(ctx, user)
	if err != nil {
		s.log.Error("telegram: list people's chats", "code", "user_telegram_chat_list_failed", "err", err)
		return nil, errInternal
	}
	out := &adminv1.ListUserTelegramChatsResponse{}
	for _, c := range chats {
		p := &adminv1.UserTelegramChat{Id: c.ID, Lang: c.Lang, Muted: c.Muted, LinkedUnix: c.LinkedAt.Unix()}
		if !c.LastSentAt.IsZero() {
			p.LastSentUnix = c.LastSentAt.Unix()
		}
		out.Chats = append(out.Chats, p)
	}
	if exp, err := s.st.UserTelegramCodeExpiry(ctx, user, s.now()); err == nil {
		out.PendingExpiresUnix = exp.Unix()
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Error("telegram: read people's link code", "code", "user_telegram_link_read_failed", "err", err)
		return nil, errInternal
	}
	global, own := s.userChatLimits(ctx, user)
	out.ChatLimit, out.ChatLimitOverride = int32(global), int32(own)
	if own > 0 {
		out.ChatLimit = int32(own)
	}
	switch _, err := s.st.UserTelegramBot(ctx); {
	case err == nil:
		out.BotConfigured = true
	case !errors.Is(err, store.ErrNotFound):
		s.log.Error("telegram: read people's bot", "code", "user_telegram_bot_read_failed", "err", err)
		return nil, errInternal
	}
	return connect.NewResponse(out), nil
}

func (r rpc) UnlinkUserTelegramChat(ctx context.Context, req *connect.Request[adminv1.UnlinkUserTelegramChatRequest]) (*connect.Response[adminv1.UnlinkUserTelegramChatResponse], error) {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return nil, err
	}
	s := r.s
	had, err := s.st.UnlinkUserTelegramChat(ctx, req.Msg.UserId, req.Msg.ChatId)
	if err != nil {
		s.log.Error("telegram: unlink people's chat", "code", "user_telegram_unlink_failed", "err", err)
		return nil, errInternal
	}
	if had {
		s.auditCtx(ctx, a, "user_telegram_unlink", map[string]any{"user_id": req.Msg.UserId, "by": "admin"})
	}
	return connect.NewResponse(&adminv1.UnlinkUserTelegramChatResponse{}), nil
}

func (r rpc) SetUserTelegramChatMuted(ctx context.Context, req *connect.Request[adminv1.SetUserTelegramChatMutedRequest]) (*connect.Response[adminv1.SetUserTelegramChatMutedResponse], error) {
	a, err := auth.SignedInSession(ctx)
	if err != nil {
		return nil, err
	}
	s := r.s
	switch err := s.st.SetUserTelegramChatMuted(ctx, req.Msg.UserId, req.Msg.ChatId, req.Msg.Muted); {
	case errors.Is(err, store.ErrNotFound):
		return nil, fail(connect.CodeNotFound, "chat_not_found")
	case err != nil:
		s.log.Error("telegram: mute people's chat", "code", "user_telegram_mute_failed", "err", err)
		return nil, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_mute", map[string]any{"user_id": req.Msg.UserId, "muted": req.Msg.Muted})
	return connect.NewResponse(&adminv1.SetUserTelegramChatMutedResponse{}), nil
}

func (r rpc) SetUserTelegramChatLimit(ctx context.Context, req *connect.Request[adminv1.SetUserTelegramChatLimitRequest]) (*connect.Response[adminv1.SetUserTelegramChatLimitResponse], error) {
	a, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	s, user, n := r.s, req.Msg.UserId, int(req.Msg.Limit)
	if n != 0 && (n < 1 || n > maxChatLimit) {
		return nil, fail(connect.CodeInvalidArgument, "limit_out_of_range")
	}
	if user != "" {
		if err := s.userOrNotFound(ctx, user); err != nil {
			return nil, err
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
		return nil, errInternal
	}
	s.auditCtx(ctx, a, "user_telegram_chat_limit", map[string]any{"user_id": user, "limit": n})
	return connect.NewResponse(&adminv1.SetUserTelegramChatLimitResponse{}), nil
}
