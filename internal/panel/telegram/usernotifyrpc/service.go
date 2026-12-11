// Package usernotifyrpc is the UserNotifyService (proto/mistgate/usernotify/v1): the bot of the people and their Telegram chats,
// for the admin. It only maps the messages to the proto-free calls of telegram.Service (user_admin.go), which does the work and
// checks who may call it. The roles that serve the admin API plug the handler in with app.Config.UserNotifyAPI; the Workers that
// do not (link, public, jobs, provision) never link it with its generated code and descriptors.
//
// Who may call what is the table of internal/panel/auth (policy_usernotify.go): the bot and the chats are not open to API tokens or
// MCP; the settings of the kinds, the person's switched-off kinds and the journal are (a change only inside a plan the owner approved).
package usernotifyrpc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"

	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/gen/mistgate/usernotify/v1/usernotifyv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram"
)

// Handler is app.Config.UserNotifyAPI: the UserNotifyService over tg.
func Handler(tg *telegram.Service) (string, http.Handler) {
	return usernotifyv1connect.NewUserNotifyServiceHandler(rpc{tg}, connect.WithReadMaxBytes(256<<10))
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
		LastOkUnix: unix(b.LastOK), Week: &usernotifyv1.UserNoticeCounts{Sent: int32(b.Week.Sent), Failed: int32(b.Week.Failed), Blocked: int32(b.Week.Blocked), Queued: int32(b.Week.Queued)},
	}
}

func (r rpc) GetUserBot(ctx context.Context, _ *connect.Request[usernotifyv1.Empty]) (*connect.Response[usernotifyv1.UserBot], error) {
	b, err := r.tg.UserBot(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(card(b)), nil
}

func (r rpc) TestUserBot(ctx context.Context, _ *connect.Request[usernotifyv1.Empty]) (*connect.Response[usernotifyv1.Empty], error) {
	if err := r.tg.TestUserBot(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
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

func noticeValues(v store.UserNoticeKindSettings) *usernotifyv1.UserNoticeValues {
	out := &usernotifyv1.UserNoticeValues{Mode: v.Mode, Loud: v.Loud, Channels: int32(v.Channels), Percent: int32(v.Percent), DeviceName: v.DeviceName, PerDay: int32(v.PerDay), QuietMin: int32(v.QuietMin), UsualHours: int32(v.UsualHours), CooldownMin: int32(v.CooldownMin), CauseBeforeMin: int32(v.CauseBeforeMin), CauseAfterMin: int32(v.CauseAfterMin), QuietMaxHours: int32(v.QuietMaxHours), RequireCause: v.RequireCause}
	for _, d := range v.Days {
		out.Days = append(out.Days, int32(d))
	}
	return out
}

func noticeKind(v store.UserNoticeKindView) *usernotifyv1.UserNoticeKind {
	return &usernotifyv1.UserNoticeKind{Kind: v.Kind, Group: v.Group, Value: noticeValues(v.Value), Default: noticeValues(v.Default), Changed: v.Changed, StoredJson: v.Stored}
}

func (r rpc) ListUserNoticeSamples(ctx context.Context, req *connect.Request[usernotifyv1.UserNoticeSamplesRequest]) (*connect.Response[usernotifyv1.UserNoticeSamples], error) {
	samples, err := r.tg.UserNoticeSamples(ctx, req.Msg.Lang)
	if err != nil {
		return nil, err
	}
	out := &usernotifyv1.UserNoticeSamples{}
	for _, sample := range samples {
		out.Samples = append(out.Samples, &usernotifyv1.UserNoticeSample{Lang: sample.Lang, Kind: sample.Kind, Text: sample.Text})
	}
	return connect.NewResponse(out), nil
}

func (r rpc) GetUserNoticeSettings(ctx context.Context, _ *connect.Request[usernotifyv1.Empty]) (*connect.Response[usernotifyv1.UserNoticeSettings], error) {
	global, err := r.tg.UserNoticeGlobalSettings(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(noticeSettings(global)), nil
}

// noticeSettings is the effective settings of one read of the stored ones; stored_json is the compare-and-set guard of an apply.
func noticeSettings(global map[string]string) *usernotifyv1.UserNoticeSettings {
	d := store.ResolveUserDraftSettings(global)
	i := store.ResolveUserIncidentSettings(global)
	j := store.ResolveUserJournalSettings(global)
	b := store.ResolveUserBroadcastSettings(global)
	out := &usernotifyv1.UserNoticeSettings{
		Journal:   &usernotifyv1.UserJournalSettings{Days: int32(j.Days), StoredJson: global[store.UserJournalSettingKey]},
		Broadcast: &usernotifyv1.UserBroadcastSettings{GapMin: int32(b.GapMin), StoredJson: global[store.UserBroadcastSettingKey]},
		Drafts:    &usernotifyv1.UserDraftSettings{TtlMin: int32(d.TTL / time.Minute), AutoSend: d.AutoSend, StoredJson: global[store.UserDraftsSettingKey]},
		Incidents: &usernotifyv1.UserIncidentSettings{OpenAfterMin: int32(i.OpenAfter / time.Minute), RecoverMin: int32(i.Recover / time.Minute), CooldownMin: int32(i.Cooldown / time.Minute), Template: int32(i.Template), Own: i.Own, Scope: i.Scope, StoredJson: global[store.UserIncidentsSettingKey]},
	}
	for _, k := range store.UserNoticeKindViews(global) {
		out.Kinds = append(out.Kinds, noticeKind(k))
	}
	return out
}

func noticePatch(m *usernotifyv1.SetUserNoticeKindRequest) store.UserNoticeKindPatch {
	p := store.UserNoticeKindPatch{Loud: m.Loud, DeviceName: m.DeviceName, RequireCause: m.RequireCause}
	if m.QuietMin != 0 {
		c := int(m.QuietMin)
		p.QuietMin = &c
	}
	if m.UsualHours != 0 {
		c := int(m.UsualHours)
		p.UsualHours = &c
	}
	if m.CooldownMin != 0 {
		c := int(m.CooldownMin)
		p.CooldownMin = &c
	}
	if m.CauseBeforeMin != 0 {
		c := int(m.CauseBeforeMin)
		p.CauseBeforeMin = &c
	}
	if m.CauseAfterMin != 0 {
		c := int(m.CauseAfterMin)
		p.CauseAfterMin = &c
	}
	if m.QuietMaxHours != 0 {
		c := int(m.QuietMaxHours)
		p.QuietMaxHours = &c
	}

	if m.Mode != "" {
		p.Mode = &m.Mode
	}
	if m.Channels != 0 {
		c := int(m.Channels)
		p.Channels = &c
	}
	if m.PerDay != 0 {
		c := int(m.PerDay)
		p.PerDay = &c
	}
	if m.Percent != 0 {
		c := int(m.Percent)
		p.Percent = &c
	}
	for _, d := range m.Days {
		p.Days = append(p.Days, int(d))
	}
	return p
}

func (r rpc) SetUserNoticeKind(ctx context.Context, req *connect.Request[usernotifyv1.SetUserNoticeKindRequest]) (*connect.Response[usernotifyv1.UserNoticeKind], error) {
	v, err := r.tg.SetUserNoticeKind(ctx, req.Msg.Kind, noticePatch(req.Msg))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(noticeKind(v)), nil
}

func (r rpc) ApplyUserNoticeChanges(ctx context.Context, req *connect.Request[usernotifyv1.ApplyUserNoticeChangesRequest]) (*connect.Response[usernotifyv1.Empty], error) {
	var kinds []store.UserNoticeChange
	for _, c := range req.Msg.Kinds {
		p := c.GetPatch()
		if p == nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("patch_required"))
		}
		patch := noticePatch(p)
		if c.CooldownMin != nil {
			v := int(*c.CooldownMin)
			patch.CooldownMin = &v
		}
		if c.CauseBeforeMin != nil {
			v := int(*c.CauseBeforeMin)
			patch.CauseBeforeMin = &v
		}
		if c.CauseAfterMin != nil {
			v := int(*c.CauseAfterMin)
			patch.CauseAfterMin = &v
		}
		kinds = append(kinds, store.UserNoticeChange{Kind: p.GetKind(), Reset: c.ToDefault, Patch: patch, Was: c.StoredJson})
	}
	var person *store.UserNoticeOffChange
	if p := req.Msg.Person; p != nil {
		person = &store.UserNoticeOffChange{UserID: p.UserId, Off: p.Off, Was: p.StoredJson}
	}
	settings, err := settingsChange(req.Msg)
	if err != nil {
		return nil, err
	}
	if err := r.tg.ApplyUserNoticeChanges(ctx, kinds, person, settings); err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.Empty{}), nil
}

func (r rpc) ResetUserNoticeKind(ctx context.Context, req *connect.Request[usernotifyv1.UserNoticeKindRef]) (*connect.Response[usernotifyv1.UserNoticeKind], error) {
	v, err := r.tg.ResetUserNoticeKind(ctx, req.Msg.Kind)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(noticeKind(v)), nil
}

func (r rpc) GetUserNoticeOverrides(ctx context.Context, req *connect.Request[usernotifyv1.UserRef]) (*connect.Response[usernotifyv1.UserNoticeOverrides], error) {
	off, stored, err := r.tg.UserNoticeOff(ctx, req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.UserNoticeOverrides{Off: off, StoredJson: stored}), nil
}

func (r rpc) SetUserNoticeOff(ctx context.Context, req *connect.Request[usernotifyv1.SetUserNoticeOffRequest]) (*connect.Response[usernotifyv1.UserNoticeOverrides], error) {
	off, err := r.tg.SetUserNoticeOff(ctx, req.Msg.UserId, req.Msg.Kinds)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.UserNoticeOverrides{Off: off}), nil
}

func (r rpc) ListUserNotices(ctx context.Context, req *connect.Request[usernotifyv1.ListUserNoticesRequest]) (*connect.Response[usernotifyv1.ListUserNoticesResponse], error) {
	m := req.Msg
	rows, next, err := r.tg.UserNotices(ctx, m.UserId, m.Filter, int(m.Limit), m.Cursor)
	if err != nil {
		return nil, err
	}
	out := &usernotifyv1.ListUserNoticesResponse{NextCursor: next}
	for _, n := range rows {
		out.Notices = append(out.Notices, noticeEntry(n))
	}
	return connect.NewResponse(out), nil
}

// noticeEntry is a row of the journal as the messages carry it: the facts of the notice, never its text.
func noticeEntry(n store.UserNoticeLogEntry) *usernotifyv1.UserNoticeEntry {
	return &usernotifyv1.UserNoticeEntry{
		Id: n.ID, UserId: n.UserID, Kind: n.Kind, CreatedUnix: unix(n.CreatedAt), DoneUnix: unix(n.DoneAt), Result: n.Result, Approval: n.Approval,
		Channels: int32(n.Channels), Loud: n.Loud, TelegramSent: int32(n.TGSent), AppTaken: int32(n.AppTaken), Attempts: int32(n.Attempts),
	}
}

func (r rpc) ListUserNoticeHistory(ctx context.Context, req *connect.Request[usernotifyv1.ListUserNoticeHistoryRequest]) (*connect.Response[usernotifyv1.ListUserNoticeHistoryResponse], error) {
	m := req.Msg
	rows, next, notDelivered, err := r.tg.UserNoticeHistory(ctx, m.UserId, m.Filter, int(m.Limit), m.Cursor, m.Lang)
	if err != nil {
		return nil, err
	}
	out := &usernotifyv1.ListUserNoticeHistoryResponse{NextCursor: next, NotDelivered: int32(notDelivered)}
	for _, it := range rows {
		out.Items = append(out.Items, &usernotifyv1.UserNoticeHistoryItem{
			Notice: noticeEntry(it.Notice), Text: it.Text, Nodes: it.Nodes, RestoredUnix: it.RestoredUnix, WantedChannels: int32(it.WantedChannels),
		})
	}
	return connect.NewResponse(out), nil
}

// settingsChange maps the drafts and incidents of a plan; a change with no value is a bad request.
func settingsChange(m *usernotifyv1.ApplyUserNoticeChangesRequest) (store.UserNoticeSettingsChange, error) {
	var out store.UserNoticeSettingsChange
	if c := m.Drafts; c != nil {
		if c.Value == nil {
			return out, connect.NewError(connect.CodeInvalidArgument, errors.New("drafts_required"))
		}
		out.Drafts, out.DraftsWas = &store.UserDraftSettings{TTL: time.Duration(c.Value.TtlMin) * time.Minute, AutoSend: c.Value.AutoSend}, c.StoredJson
	}
	if c := m.Incidents; c != nil {
		v := c.Value
		if v == nil {
			return out, connect.NewError(connect.CodeInvalidArgument, errors.New("incidents_required"))
		}
		out.Incidents, out.IncidentsWas = &store.UserIncidentSettings{OpenAfter: time.Duration(v.OpenAfterMin) * time.Minute, Recover: time.Duration(v.RecoverMin) * time.Minute,
			Cooldown: time.Duration(v.CooldownMin) * time.Minute, Template: int(v.Template), Own: v.Own, Scope: v.Scope}, c.StoredJson
	}
	if c := m.Journal; c != nil {
		if c.Value == nil {
			return out, connect.NewError(connect.CodeInvalidArgument, errors.New("journal_required"))
		}
		out.Journal, out.JournalWas = &store.UserJournalSettings{Days: int(c.Value.Days)}, c.StoredJson
	}
	if c := m.Broadcast; c != nil {
		if c.Value == nil {
			return out, connect.NewError(connect.CodeInvalidArgument, errors.New("broadcast_required"))
		}
		out.Broadcast, out.BroadcastWas = &store.UserBroadcastSettings{GapMin: int(c.Value.GapMin)}, c.StoredJson
	}
	return out, nil
}

func broadcastRequest(m *usernotifyv1.UserBroadcastRequest) store.UserBroadcast {
	return store.UserBroadcast{Text: m.Text, Audience: m.Audience, IDs: m.Ids, Channels: int(m.Channels), Loud: m.Loud}
}

func (r rpc) CheckUserBroadcast(ctx context.Context, req *connect.Request[usernotifyv1.UserBroadcastRequest]) (*connect.Response[usernotifyv1.UserBroadcastReach], error) {
	c, err := r.tg.CheckUserBroadcast(ctx, broadcastRequest(req.Msg))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.UserBroadcastReach{Reach: int32(c.Reach), NoChannel: int32(c.NoChannel), Tg: int32(c.Telegram), App: int32(c.App),
		ValidationError: c.Problem, NextAllowedUnix: unix(c.Next)}), nil
}

func (r rpc) SendUserBroadcast(ctx context.Context, req *connect.Request[usernotifyv1.UserBroadcastRequest]) (*connect.Response[usernotifyv1.SendUserBroadcastResponse], error) {
	id, reach, next, err := r.tg.SendUserBroadcast(ctx, broadcastRequest(req.Msg))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.SendUserBroadcastResponse{Id: id, Reach: int32(reach), NextAllowedUnix: unix(next)}), nil
}

func (r rpc) GetUserBroadcast(ctx context.Context, req *connect.Request[usernotifyv1.GetUserBroadcastRequest]) (*connect.Response[usernotifyv1.UserBroadcastSummary], error) {
	s, next, err := r.tg.UserBroadcastSummary(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&usernotifyv1.UserBroadcastSummary{Id: s.ID, Pending: int32(s.Pending), Sent: int32(s.Sent), Blocked: int32(s.Blocked), Dropped: int32(s.Dropped),
		AppTaken: int32(s.AppTaken), NextAllowedUnix: unix(next), SentUnix: unix(s.SentAt), Text: s.Text, People: int32(s.People), TgPeople: int32(s.TGPeople), AppPeople: int32(s.AppPeople)}), nil
}
