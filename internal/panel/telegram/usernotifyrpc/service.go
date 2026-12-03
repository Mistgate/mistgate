// Package usernotifyrpc is the UserNotifyService (proto/mistgate/usernotify/v1): the bot of the people and their Telegram chats,
// for the admin. It only maps the messages to the proto-free calls of telegram.Service (user_admin.go), which does the work and
// checks who may call it. The roles that serve the admin API plug the handler in with app.Config.UserNotifyAPI; the Workers that
// do not (link, public, jobs, provision) never link it with its generated code and descriptors.
//
// Who may call what is the table of internal/panel/auth (policy_usernotify.go): none of it is open to API tokens or MCP.
package usernotifyrpc

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"

	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/gen/mistgate/usernotify/v1/usernotifyv1connect"
	"github.com/mistgate/mistgate/internal/panel/telegram"
)

// Handler is app.Config.UserNotifyAPI: the UserNotifyService over tg.
func Handler(tg *telegram.Service) (string, http.Handler) {
	return usernotifyv1connect.NewUserNotifyServiceHandler(rpc{tg}, connect.WithReadMaxBytes(16<<10))
}

type rpc struct{ tg *telegram.Service }

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func card(b telegram.UserBotStatus) *usernotifyv1.UserBot {
	return &usernotifyv1.UserBot{
		Configured: b.Configured, Username: b.Username, State: b.State, LastSentUnix: unix(b.LastSent),
		LinkedPeople: int32(b.People), LinkedChats: int32(b.Chats), ChatLimit: int32(b.ChatLimit), ChatLimitDefault: int32(b.DefaultLimit),
	}
}

func (r rpc) GetUserBot(ctx context.Context, _ *connect.Request[usernotifyv1.Empty]) (*connect.Response[usernotifyv1.UserBot], error) {
	b, err := r.tg.UserBot(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(card(b)), nil
}

func (r rpc) SetUserBot(ctx context.Context, req *connect.Request[usernotifyv1.SetUserBotRequest]) (*connect.Response[usernotifyv1.SetUserBotResponse], error) {
	b, dropped, err := r.tg.SetUserBot(ctx, req.Msg.Token)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.SetUserBotResponse{Bot: card(b), DroppedChats: int32(dropped)}), nil
}

func (r rpc) ClearUserBot(ctx context.Context, _ *connect.Request[usernotifyv1.Empty]) (*connect.Response[usernotifyv1.SetUserBotResponse], error) {
	b, dropped, err := r.tg.ClearUserBot(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.SetUserBotResponse{Bot: card(b), DroppedChats: int32(dropped)}), nil
}

func (r rpc) BeginUserTelegramLink(ctx context.Context, req *connect.Request[usernotifyv1.UserRef]) (*connect.Response[usernotifyv1.UserTelegramLink], error) {
	link, expires, err := r.tg.BeginUserLink(ctx, req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.UserTelegramLink{DeepLink: link, ExpiresUnix: expires.Unix()}), nil
}

func (r rpc) CancelUserTelegramLink(ctx context.Context, req *connect.Request[usernotifyv1.UserRef]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.CancelUserLink(ctx, req.Msg.UserId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}

func (r rpc) ListUserTelegramChats(ctx context.Context, req *connect.Request[usernotifyv1.UserRef]) (*connect.Response[usernotifyv1.ListUserTelegramChatsResponse], error) {
	c, err := r.tg.UserChats(ctx, req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	out := &usernotifyv1.ListUserTelegramChatsResponse{
		PendingExpiresUnix: unix(c.PendingExpires), ChatLimit: int32(c.Limit), ChatLimitOverride: int32(c.LimitOverride), BotConfigured: c.BotConfigured,
	}
	for _, ch := range c.Chats {
		out.Chats = append(out.Chats, &usernotifyv1.UserTelegramChat{Id: ch.ID, Lang: ch.Lang, Muted: ch.Muted, LinkedUnix: ch.LinkedAt.Unix(), LastSentUnix: unix(ch.LastSent)})
	}
	return connect.NewResponse(out), nil
}

func (r rpc) UnlinkUserTelegramChat(ctx context.Context, req *connect.Request[usernotifyv1.ChatRef]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.UnlinkUserChat(ctx, req.Msg.UserId, req.Msg.ChatId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}

func (r rpc) SetUserTelegramChatMuted(ctx context.Context, req *connect.Request[usernotifyv1.SetChatMutedRequest]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.MuteUserChat(ctx, req.Msg.UserId, req.Msg.ChatId, req.Msg.Muted); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}

func (r rpc) TestUserTelegramChat(ctx context.Context, req *connect.Request[usernotifyv1.ChatRef]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.TestUserChat(ctx, req.Msg.UserId, req.Msg.ChatId); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}

func (r rpc) SetUserTelegramChatLimit(ctx context.Context, req *connect.Request[usernotifyv1.SetChatLimitRequest]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.SetUserChatLimit(ctx, req.Msg.UserId, int(req.Msg.Limit)); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}
