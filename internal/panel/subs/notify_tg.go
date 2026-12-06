package subs

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The block "Notifications in Telegram" of the page: a person links a chat of their own to the bot of the notifications and
// manages those chats. Under the subscription link, POST, JSON in and out, behind the page password, the cross-origin check and the
// owner's self-service switch, like the device calls:
//
//	POST <link>/telegram                         {}                  the block as it is now
//	POST <link>/telegram/link                    {}                  a fresh one-time link (the pending one stops working)
//	POST <link>/telegram/cancel                  {}                  withdraw the pending link
//	POST <link>/telegram/<chat>/unlink           {}                  disconnect one chat
//	POST <link>/telegram/<chat>/mute             {"muted": bool}     announcements of one chat off (true) or on
//
//	200 {"bot": "<username>", "limit": 3, "chats": [{"id","lang","muted","linked_unix"}], "expires_in": 897, "url": "https://t.me/..."}
//
// bot is "" when there is no bot to link to (the page then hides the block); expires_in is how many seconds the pending link
// still works (0: none waits), counted by the panel, so the page does not depend on its own clock; url comes with /link only.
// A change goes through the same hourly budget of writes as the devices; reading the block (the page asks every few seconds while
// it waits for Telegram) does not spend it. Errors: 409 no_bot, 409 chat_limit (the person has as many chats as the limit allows),
// 404 not_found (a chat that is not theirs, for /mute). A person never gets the Telegram chat id of a chat, only its row id.

// PageTelegram is what the endpoints call; *access.Service implements it. A Source that does not leaves them off.
type PageTelegram interface {
	PageTelegramState(ctx context.Context, userID string) (access.PageTelegramState, error)
	BeginPageTelegramLink(ctx context.Context, by, userID string) (string, error)
	CancelPageTelegramLink(ctx context.Context, by, userID string) error
	UnlinkPageTelegramChat(ctx context.Context, by, userID, chat string) error
	MutePageTelegramChat(ctx context.Context, by, userID, chat string, muted bool) error
}

// pageTGNotify is the part of the page data that switches the block on: it is there only when a bot is set, the owner allows
// self-service and the page can write.
type pageTGNotify struct {
	Endpoint string `json:"endpoint"`
}

type tgChatJSON struct {
	ID         string `json:"id"`
	Lang       string `json:"lang"`
	Muted      bool   `json:"muted"`
	LinkedUnix int64  `json:"linked_unix"`
}

type tgAnswer struct {
	Bot       string       `json:"bot"`
	Limit     int          `json:"limit"`
	Chats     []tgChatJSON `json:"chats"`
	ExpiresIn int          `json:"expires_in"`
	URL       string       `json:"url,omitempty"`
}

func (h *handler) serveTelegram(w http.ResponseWriter, r *http.Request, token, sub, client string, now time.Time) {
	ctx := r.Context()
	v, _, ok := h.enter(w, r, token, client, now, h.ptg != nil, subsettings.SelfService, "self_service_disabled")
	if !ok {
		return
	}
	var chat, action string
	switch rest := strings.TrimPrefix(strings.TrimPrefix(sub, "telegram"), "/"); {
	case sub == "telegram":
	case rest == "link" || rest == "cancel":
		action = rest
	default:
		id, act, found := strings.Cut(rest, "/")
		if !found || !validDeviceID(id) || (act != "unlink" && act != "mute") {
			jsonError(w, http.StatusNotFound, "not_found", "")
			return
		}
		chat, action = id, act
	}
	var in struct {
		Muted bool `json:"muted"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	// reading the block is free; a change is a write of the page
	if action != "" && !h.admitWrite(ctx, w, token, client, v, false) {
		return
	}
	by, url := "user:"+v.UserID, ""
	var err error
	switch action {
	case "link":
		url, err = h.ptg.BeginPageTelegramLink(ctx, by, v.UserID)
	case "cancel":
		err = h.ptg.CancelPageTelegramLink(ctx, by, v.UserID)
	case "unlink":
		err = h.ptg.UnlinkPageTelegramChat(ctx, by, v.UserID, chat)
	case "mute":
		err = h.ptg.MutePageTelegramChat(ctx, by, v.UserID, chat, in.Muted)
	}
	if err != nil {
		writeAccessError(w, err)
		return
	}
	s, err := h.ptg.PageTelegramState(ctx, v.UserID)
	if err != nil {
		writeAccessError(w, err)
		return
	}
	out := tgAnswer{Bot: s.Bot, Limit: s.Limit, Chats: make([]tgChatJSON, 0, len(s.Chats)), ExpiresIn: int(s.ExpiresIn / time.Second), URL: url}
	for _, c := range s.Chats {
		out.Chats = append(out.Chats, tgChatJSON{ID: c.ID, Lang: c.Lang, Muted: c.Muted, LinkedUnix: c.LinkedAt.Unix()})
	}
	writeJSON(w, http.StatusOK, out)
}
