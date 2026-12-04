//go:build !js

package mcp

import (
	"errors"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/gen/mistgate/usernotify/v1/usernotifyv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The owner's broadcast to the people who use the panel (UserNotifyService.SendUserBroadcast). The plan counts who it would reach and
// shows the text word for word; only the owner's approval of that plan lets the apply send it, and the apply sends what the plan
// stored, nothing the agent can change in between. The pause between two broadcasts is the panel's: an apply inside it is refused.

// dangerUserBroadcast: it sends a message to people.
const dangerUserBroadcast = "user_broadcast"

type userBroadcastArgs struct {
	ReasonField
	Text     string   `json:"text" jsonschema:"the message, 1 to 1000 characters, sent word for word to each person (no links when it goes to Telegram: the bot never sends one)"`
	Audience string   `json:"audience" jsonschema:"all (everybody who has a channel, but the people the owner disabled), group (the people of group_ids) or users (the people of user_ids)"`
	GroupIDs []string `json:"group_ids,omitempty" jsonschema:"audience group: ids from groups_list, at most 50"`
	UserIDs  []string `json:"user_ids,omitempty" jsonschema:"audience users: ids from users_search, at most 50"`
	Channels []string `json:"channels,omitempty" jsonschema:"telegram, app or both (the default); a person gets the channels asked for that they have"`
	Loud     bool     `json:"loud,omitempty" jsonschema:"true sends with a sound; the default is silent"`
}

// userBroadcastStored is what the plan keeps and the apply sends.
type userBroadcastStored struct {
	Text     string   `json:"text"`
	Audience string   `json:"audience"`
	IDs      []string `json:"ids,omitempty"`
	Channels int      `json:"channels"`
	Loud     bool     `json:"loud"`
}

func (s userBroadcastStored) request() *usernotifyv1.UserBroadcastRequest {
	return &usernotifyv1.UserBroadcastRequest{Text: s.Text, Audience: s.Audience, Ids: s.IDs, Channels: int32(s.Channels), Loud: s.Loud}
}

// broadcastProblems are the words of what the check of the panel found wrong (UserBroadcastReach.validation_error).
var broadcastProblems = map[string]string{
	"empty":            "text is empty",
	"too_long":         "text is longer than 1000 characters",
	"link":             "text holds a link, and the bot of the people never sends one: take the link out, or send to the app only (channels: [\"app\"])",
	"audience_invalid": "audience is not valid",
	"nobody":           "nobody would get it: no person of this audience has a Telegram chat that is not muted or a device with the app's notifications on",
}

// stored validates the arguments and puts them in the form the panel takes.
func (a userBroadcastArgs) stored() (userBroadcastStored, error) {
	out := userBroadcastStored{Text: strings.TrimSpace(a.Text), Audience: strings.ToLower(strings.TrimSpace(a.Audience)), Loud: a.Loud}
	var err error
	if out.Channels, err = noticeChannelMask(a.Channels); err != nil {
		return out, err
	}
	switch out.Audience {
	case "all":
		if len(a.GroupIDs) > 0 || len(a.UserIDs) > 0 {
			return out, errors.New("audience all takes no group_ids or user_ids")
		}
	case "group":
		if len(a.UserIDs) > 0 {
			return out, errors.New("audience group takes group_ids only")
		}
		if out.IDs, err = uniqueIDs("group_ids", a.GroupIDs, false); err != nil {
			return out, err
		}
	case "users":
		if len(a.GroupIDs) > 0 {
			return out, errors.New("audience users takes user_ids only")
		}
		if out.IDs, err = uniqueIDs("user_ids", a.UserIDs, false); err != nil {
			return out, err
		}
	default:
		return out, errors.New("audience must be all, group or users")
	}
	return out, nil
}

var userBroadcast = changeSpec[userBroadcastArgs]{
	name: auth.UserBroadcastTool, min: ProfileOperator, danger: true,
	procs: procs(usernotifyv1connect.UserNotifyServiceCheckUserBroadcastProcedure, usernotifyv1connect.UserNotifyServiceSendUserBroadcastProcedure,
		usernotifyv1connect.UserNotifyServiceGetUserBroadcastProcedure, adminv1connect.GroupServiceListGroupsProcedure),
	desc: "Send a message to the people who use the panel (not to its admins), by Telegram and in the app: to all of them, to the people of some groups, or to chosen people. " +
		"The text goes word for word, 1 to 1000 characters; with Telegram among the channels it holds no link. A person is told by each channel asked for that they have " +
		"(a Telegram chat that is not muted, a device with the app's notifications on); people with none get nothing and are counted apart. " +
		"The plan shows the text and how many people it reaches, and needs the owner's approval of it in the admin panel; the panel allows one broadcast per pause (10 minutes unless the owner set another).",
	plan: func(c *call, a userBroadcastArgs) (*planned, error) {
		s, err := a.stored()
		if err != nil {
			return nil, err
		}
		var groups map[string]string
		if s.Audience == "group" {
			if groups, err = c.groupNames(); err != nil {
				return nil, err
			}
			for _, id := range s.IDs {
				if _, ok := groups[id]; !ok {
					return nil, errors.New("unknown group " + clean(id, 80))
				}
			}
		}
		r, err := c.cl.UserNotify.CheckUserBroadcast(c.ctx, connect.NewRequest(s.request()))
		if err != nil {
			return nil, apiError(err)
		}
		if p := r.Msg.GetValidationError(); p != "" && p != "too_soon" {
			if msg, ok := broadcastProblems[p]; ok {
				return nil, errors.New(msg)
			}
			return nil, errors.New("the panel refuses this broadcast: " + clean(p, 40))
		}
		facts, err := approvalTextFacts("broadcast_text", s.Text)
		if err != nil {
			return nil, err
		}
		switch s.Audience {
		case "all":
			facts = append(facts, codedFact("broadcast_audience", "everybody who has a channel", "broadcast_all"))
		case "group":
			names := make([]string, 0, len(s.IDs))
			for _, id := range s.IDs {
				names = append(names, nm(groups[id]))
			}
			f := codedFact("broadcast_audience", "the people of: "+strings.Join(names, ", "), "broadcast_group", "names", strings.Join(names, ", "))
			f.UntrustedParams = []string{"names"}
			facts = append(facts, f)
		default:
			facts = append(facts, codedFact("broadcast_audience", plural(len(s.IDs), "chosen person", "chosen people"), "broadcast_users", "n", strconv.Itoa(len(s.IDs))))
		}
		m := r.Msg
		facts = append(facts,
			codedFact("broadcast_reach", plural(int(m.GetReach()), "person", "people")+" (Telegram "+strconv.Itoa(int(m.GetTg()))+", app "+strconv.Itoa(int(m.GetApp()))+")", "broadcast_reach",
				"n", strconv.Itoa(int(m.GetReach())), "tg", strconv.Itoa(int(m.GetTg())), "app", strconv.Itoa(int(m.GetApp()))),
			Fact{Key: "broadcast_no_channel", Value: strconv.Itoa(int(m.GetNoChannel()))},
			Fact{Key: "broadcast_channels", Value: broadcastChannelsText(s.Channels)},
			codedFact("broadcast_loud", strconv.FormatBool(s.Loud), "boolean", "value", strconv.FormatBool(s.Loud)))
		if next := m.GetNextAllowedUnix(); next != 0 {
			facts = append(facts, timeFact("broadcast_not_before", next))
		}
		return &planned{Summary: "Send a message to people. The owner must approve the text word for word.", Facts: facts, Danger: []string{dangerUserBroadcast}, Params: s,
			AuditParams: map[string]any{"audience": s.Audience, "ids": len(s.IDs), "channels": s.Channels, "loud": s.Loud, "reach": m.GetReach(), "runes": len([]rune(s.Text))}}, nil
	},
	// The apply sends the stored text to the stored audience. The panel's own pause and counts decide at that moment, not the plan's.
	applyStored: func(c *call, pl Plan) (done, error) {
		var s userBroadcastStored
		if err := strictJSON([]byte(pl.ParamsJSON), &s); err != nil || s.Text == "" {
			return done{}, failure("plan_unreadable", "the stored plan is unreadable: make a new plan")
		}
		r, err := c.cl.UserNotify.SendUserBroadcast(c.ctx, connect.NewRequest(s.request()))
		if err != nil {
			if connect.CodeOf(err) == connect.CodeFailedPrecondition {
				switch {
				case strings.Contains(err.Error(), "too_soon"):
					msg := "too_soon: another broadcast was sent a moment ago and the panel keeps a pause between two; nothing was sent. Make a new plan once the pause is over"
					if g, gerr := c.cl.UserNotify.GetUserBroadcast(c.ctx, connect.NewRequest(&usernotifyv1.GetUserBroadcastRequest{})); gerr == nil && g.Msg.GetNextAllowedUnix() != 0 {
						msg += " (the next is allowed at " + fmtTime(g.Msg.GetNextAllowedUnix()) + ")"
					}
					return done{}, failure("broadcast_too_soon", msg)
				case strings.Contains(err.Error(), "nobody"):
					return done{}, failure("broadcast_nobody", "nobody is reached any more (no chat and no device left): nothing was sent")
				}
			}
			return done{}, apiError(err)
		}
		return doneWith("user_broadcast_sent", "Broadcast sent to "+plural(int(r.Msg.GetReach()), "person", "people")+"; its id is "+clean(r.Msg.GetId(), 80)+".", "n", strconv.Itoa(int(r.Msg.GetReach()))), nil
	},
}

func broadcastChannelsText(mask int) string {
	switch mask {
	case store.UserNoticeTelegram:
		return "Telegram"
	case store.UserNoticeApp:
		return "Mistgate app"
	}
	return "Telegram + Mistgate app"
}
