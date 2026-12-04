//go:build !js

package mcp

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	usernotifyv1 "github.com/mistgate/mistgate/gen/mistgate/usernotify/v1"
	"github.com/mistgate/mistgate/gen/mistgate/usernotify/v1/usernotifyv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The notices the panel sends to people (UserNotifyService, proto/mistgate/usernotify/v1): what each kind does, who has kinds switched
// off, the journal of what was sent, and the change of the first two as a plan the owner approves. Nothing here reaches a Telegram
// chat id, an account, the bot token or the text of a message: the service has none to give. The broadcast is another tool.

// dangerUserNotices: it changes what the panel tells the people who use it.
const dangerUserNotices = "user_notices"

func userNotifyTools() []toolDef {
	return slices.Concat([]toolDef{
		readTool("user_notify_settings_get", ProfileReadonly,
			procs(usernotifyv1connect.UserNotifyServiceGetUserNoticeSettingsProcedure, usernotifyv1connect.UserNotifyServiceGetUserNoticeOverridesProcedure),
			"What the panel tells the people who use it, per kind of notice: 13 kinds in four groups (term_traffic, access_devices, failures, violations), in the order of the settings screen. "+
				"Per kind: mode (off, ask = a draft the owner approves in the admin bot, auto), loud (false = no sound), channels (telegram, app), days (expiry_soon: days before the end of the term), "+
				"percent (quota_warn: share of the quota), device_name (device_removed: names the device, not only its type), the same fields as defaults and changed (it differs from the defaults). "+
				"With user_id it also lists the kinds switched off for that one person (off_for_person). Change with user_notify_settings_set_plan.",
			func(c *call, in userNotifySettingsArg) (any, error) {
				if in.UserID != "" {
					if err := validID("user_id", in.UserID); err != nil {
						return nil, err
					}
				}
				kinds, err := c.noticeKinds()
				if err != nil {
					return nil, err
				}
				v := &UserNotifySettingsV{Kinds: []noticeKindV{}}
				for _, k := range kinds.GetKinds() {
					v.Kinds = append(v.Kinds, noticeKindView(k))
				}
				if in.UserID != "" {
					off, _, err := c.noticeOff(in.UserID)
					if err != nil {
						return nil, err
					}
					v.Person = &noticePersonV{UserID: in.UserID, Off: off}
				}
				return v, nil
			}),
		readTool("user_notify_log", ProfileReadonly, procs(usernotifyv1connect.UserNotifyServiceListUserNoticesProcedure),
			"The journal of the notices to people, newest first, for as long as the panel keeps it (30 days by default): of everybody, or of one person with user_id. "+
				"Per notice: kind, created and finished times (done_unix 0 = not finished), result (sent, dropped = Telegram gave up after the retries, unlinked = the person had no chat left, "+
				"skipped_stale = no longer true when its time came, dismissed or expired = the owner refused the draft or did not answer), approval (a draft the owner decided, empty = none needed), "+
				"channels, loud, and how many chats got it and how many devices of the app pulled it. Never the text, the chats or the accounts. "+
				"not_delivered keeps only the notices that were given up or found no chat. next_cursor continues the walk: pass it back as cursor.",
			func(c *call, in userNotifyLogArg) (any, error) {
				if in.UserID != "" {
					if err := validID("user_id", in.UserID); err != nil {
						return nil, err
					}
				}
				req := &usernotifyv1.ListUserNoticesRequest{UserId: in.UserID, Limit: int32(listLimit(in.Limit)), Cursor: clean(in.Cursor, 80)}
				if in.NotDelivered {
					req.Filter = "not_delivered"
				}
				r, err := c.cl.UserNotify.ListUserNotices(c.ctx, connect.NewRequest(req))
				if err != nil {
					return nil, apiError(err)
				}
				v := &UserNotifyLogV{Notices: []noticeLogV{}, NextCursor: clean(r.Msg.GetNextCursor(), 80)}
				for _, n := range r.Msg.GetNotices() {
					v.Notices = append(v.Notices, noticeLogV{
						ID: clean(n.GetId(), 80), UserID: clean(n.GetUserId(), 80), Kind: clean(n.GetKind(), 40), CreatedUnix: n.GetCreatedUnix(), DoneUnix: n.GetDoneUnix(),
						Result: clean(n.GetResult(), 20), Approval: clean(n.GetApproval(), 20), Channels: channelNames(n.GetChannels()), Loud: n.GetLoud(),
						TelegramSent: n.GetTelegramSent(), AppTaken: n.GetAppTaken(),
					})
				}
				return v, nil
			}),
	}, change(userNotifySet))
}

type userNotifySettingsArg struct {
	UserID string `json:"user_id,omitempty" jsonschema:"a person's id from users_search: also list the kinds switched off for that person alone"`
}

type userNotifyLogArg struct {
	UserID       string `json:"user_id,omitempty" jsonschema:"only this person's notices (an id from users_search); empty = everybody"`
	NotDelivered bool   `json:"not_delivered,omitempty" jsonschema:"only the notices that were given up or found no chat"`
	Limit        int    `json:"limit,omitempty" jsonschema:"how many, newest first (default 50, at most 100)"`
	Cursor       string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page"`
}

// UserNotifySettingsV is the user_notify_settings_get result.
type UserNotifySettingsV struct {
	Kinds  []noticeKindV  `json:"kinds"`
	Person *noticePersonV `json:"person,omitempty"`
}

type noticePersonV struct {
	UserID string   `json:"user_id"`
	Off    []string `json:"off_for_person"`
}

type noticeKindV struct {
	Kind    string        `json:"kind"`
	Group   string        `json:"group"`
	Value   noticeValuesV `json:"value"`
	Default noticeValuesV `json:"default"`
	Changed bool          `json:"changed"`
}

type noticeValuesV struct {
	Mode       string   `json:"mode"`
	Loud       bool     `json:"loud"`
	Channels   []string `json:"channels"`
	Days       []int32  `json:"days,omitempty"`
	Percent    int32    `json:"percent,omitempty"`
	DeviceName *bool    `json:"device_name,omitempty"` // device_removed only
}

// channelNames is a channels bit mask as words.
func channelNames(mask int32) []string {
	out := []string{}
	if mask&store.UserNoticeTelegram != 0 {
		out = append(out, "telegram")
	}
	if mask&store.UserNoticeApp != 0 {
		out = append(out, "app")
	}
	return out
}

func noticeValuesView(kind string, v *usernotifyv1.UserNoticeValues) noticeValuesV {
	out := noticeValuesV{Mode: clean(v.GetMode(), 10), Loud: v.GetLoud(), Channels: channelNames(v.GetChannels()), Days: v.GetDays(), Percent: v.GetPercent()}
	if kind == "device_removed" {
		out.DeviceName = ptr(v.GetDeviceName())
	}
	return out
}

func noticeKindView(k *usernotifyv1.UserNoticeKind) noticeKindV {
	return noticeKindV{Kind: clean(k.GetKind(), 40), Group: clean(k.GetGroup(), 40), Value: noticeValuesView(k.GetKind(), k.GetValue()),
		Default: noticeValuesView(k.GetKind(), k.GetDefault()), Changed: k.GetChanged()}
}

// UserNotifyLogV is the user_notify_log result.
type UserNotifyLogV struct {
	Notices    []noticeLogV `json:"notices"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type noticeLogV struct {
	ID           string   `json:"id"`
	UserID       string   `json:"user_id"`
	Kind         string   `json:"kind"`
	CreatedUnix  int64    `json:"created_unix"`
	DoneUnix     int64    `json:"done_unix"`
	Result       string   `json:"result"`
	Approval     string   `json:"approval,omitempty"`
	Channels     []string `json:"channels"`
	Loud         bool     `json:"loud"`
	TelegramSent int32    `json:"telegram_sent"`
	AppTaken     int32    `json:"app_taken"`
}

func (c *call) noticeKinds() (*usernotifyv1.UserNoticeSettings, error) {
	r, err := c.cl.UserNotify.GetUserNoticeSettings(c.ctx, connect.NewRequest(&usernotifyv1.Empty{}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg, nil
}

// noticeOff is the kinds switched off for a person and the setting as stored, which a plan keeps to see that it is still current.
func (c *call) noticeOff(user string) ([]string, string, error) {
	r, err := c.cl.UserNotify.GetUserNoticeOverrides(c.ctx, connect.NewRequest(&usernotifyv1.UserRef{UserId: user}))
	if err != nil {
		return nil, "", apiError(err)
	}
	off := []string{}
	for _, k := range r.Msg.GetOff() {
		off = append(off, clean(k, 40))
	}
	return off, r.Msg.GetStoredJson(), nil
}

// ---- the change

type noticeKindArg struct {
	Kind       string   `json:"kind" jsonschema:"expiry_soon, expired, quota_warn, quota_over, restored, link_rotated, device_removed, awg_reconfig, tg_key_changed, device_limit, incident_all_down, incident_primary_down or torrent"`
	Reset      bool     `json:"reset,omitempty" jsonschema:"return the kind to the defaults of the panel; give no other field with it"`
	Mode       string   `json:"mode,omitempty" jsonschema:"off, ask (a draft the owner approves in the admin bot) or auto"`
	Loud       *bool    `json:"loud,omitempty" jsonschema:"true sends with a sound, false without"`
	Channels   []string `json:"channels,omitempty" jsonschema:"telegram, app or both"`
	Days       []int    `json:"days,omitempty" jsonschema:"expiry_soon only: one to five distinct days before the end of the term, 1 to 365"`
	Percent    int      `json:"percent,omitempty" jsonschema:"quota_warn only: the share of the quota that has been used, 1 to 99"`
	DeviceName *bool    `json:"device_name,omitempty" jsonschema:"device_removed only: name the device as well as its type (the name often holds a person's name)"`
}

type noticePersonArg struct {
	UserID string   `json:"user_id" jsonschema:"a person's id from users_search"`
	Off    []string `json:"off" jsonschema:"the complete list of kinds switched off for this person alone (kind names as above); an empty list returns the person to the global settings"`
}

type userNotifySetArgs struct {
	ReasonField
	Kinds  []noticeKindArg  `json:"kinds,omitempty" jsonschema:"the kinds to change, each once; give only the fields to change"`
	Person *noticePersonArg `json:"person,omitempty" jsonschema:"the kinds switched off for one person; replaces that person's list"`
}

// noticeChannelMask is the bit mask of channel words; an empty list is 0 (not changed).
func noticeChannelMask(words []string) (int, error) {
	mask := 0
	for _, w := range words {
		switch strings.ToLower(strings.TrimSpace(w)) {
		case "telegram":
			mask |= store.UserNoticeTelegram
		case "app":
			mask |= store.UserNoticeApp
		default:
			return 0, errors.New("channels must be telegram, app or both")
		}
	}
	return mask, nil
}

// noticeValueMessages are the words of a refusal of the store's own rules (store.PatchUserNoticeKind), so the plan says it before the apply does.
var noticeValueMessages = map[string]string{
	"mode_invalid":       "mode must be off, ask or auto",
	"channels_invalid":   "channels must be telegram, app or both",
	"days_invalid":       "days must be one to five distinct values from 1 to 365",
	"percent_invalid":    "percent must be from 1 to 99",
	"param_not_for_kind": "days belong to expiry_soon, percent to quota_warn and device_name to device_removed only",
}

// patch is the change a kind's fields ask for; changes is false when none is set.
func (k *noticeKindArg) patch() (p store.UserNoticeKindPatch, changes bool, err error) {
	mask, err := noticeChannelMask(k.Channels)
	if err != nil {
		return p, false, err
	}
	if k.Mode != "" {
		p.Mode = &k.Mode
	}
	if mask != 0 {
		p.Channels = &mask
	}
	if k.Percent != 0 {
		p.Percent = &k.Percent
	}
	p.Loud, p.Days, p.DeviceName = k.Loud, k.Days, k.DeviceName
	changes = p.Mode != nil || p.Loud != nil || p.Channels != nil || len(p.Days) > 0 || p.Percent != nil || p.DeviceName != nil
	if _, err := store.PatchUserNoticeKind(k.Kind, "", p); err != nil {
		var bad store.UserNoticeValueError
		if errors.As(err, &bad) {
			return p, changes, errors.New(k.Kind + ": " + noticeValueMessages[bad.Code])
		}
		return p, changes, errors.New("unknown kind " + clean(k.Kind, 40))
	}
	return p, changes, nil
}

// noticeText is the values as one line of words.
func noticeText(field string, v *usernotifyv1.UserNoticeValues) string {
	switch field {
	case "mode":
		return v.GetMode()
	case "sound":
		if v.GetLoud() {
			return "loud"
		}
		return "silent"
	case "channels":
		return strings.Join(channelNames(v.GetChannels()), "+")
	case "days":
		days := make([]string, 0, len(v.GetDays()))
		for _, d := range v.GetDays() {
			days = append(days, strconv.Itoa(int(d)))
		}
		return strings.Join(days, ",")
	case "percent":
		return strconv.Itoa(int(v.GetPercent())) + "%"
	}
	if v.GetDeviceName() { // device_name
		return "device named"
	}
	return "type only"
}

// noticeAfter is the values of a kind once the arguments are applied to its current values (cur) or to its defaults (reset).
func noticeAfter(cur, def *usernotifyv1.UserNoticeValues, k noticeKindArg) *usernotifyv1.UserNoticeValues {
	if k.Reset {
		return def
	}
	out := &usernotifyv1.UserNoticeValues{Mode: cur.GetMode(), Loud: cur.GetLoud(), Channels: cur.GetChannels(), Days: cur.GetDays(), Percent: cur.GetPercent(), DeviceName: cur.GetDeviceName()}
	if k.Mode != "" {
		out.Mode = k.Mode
	}
	if k.Loud != nil {
		out.Loud = *k.Loud
	}
	if mask, _ := noticeChannelMask(k.Channels); mask != 0 {
		out.Channels = int32(mask)
	}
	if len(k.Days) > 0 {
		out.Days = nil
		for _, d := range k.Days {
			out.Days = append(out.Days, int32(d))
		}
		slices.SortFunc(out.Days, func(a, b int32) int { return int(b - a) })
	}
	if k.Percent != 0 {
		out.Percent = int32(k.Percent)
	}
	if k.DeviceName != nil {
		out.DeviceName = *k.DeviceName
	}
	return out
}

var noticeFields = []string{"mode", "sound", "channels", "days", "percent", "device_name"}

// noticeDiff says what differs between two values of a kind: "mode auto -> ask; days 3,1 -> 7,3,1"; "" when nothing does.
func noticeDiff(kind string, before, after *usernotifyv1.UserNoticeValues) string {
	var parts []string
	for _, f := range noticeFields {
		if f == "days" && kind != "expiry_soon" || f == "percent" && kind != "quota_warn" || f == "device_name" && kind != "device_removed" {
			continue
		}
		if a, b := noticeText(f, before), noticeText(f, after); a != b {
			parts = append(parts, f+" "+a+" -> "+b)
		}
	}
	return strings.Join(parts, "; ")
}

var userNotifySet = changeSpec[userNotifySetArgs]{
	name: auth.UserNotifySettingsTool, min: ProfileOperator, danger: true,
	procs: procs(usernotifyv1connect.UserNotifyServiceGetUserNoticeSettingsProcedure, usernotifyv1connect.UserNotifyServiceGetUserNoticeOverridesProcedure,
		usernotifyv1connect.UserNotifyServiceApplyUserNoticeChangesProcedure, adminv1connect.UserServiceGetUserProcedure),
	desc: "Change what the panel tells people: per kind of notice its mode (off, ask, auto), sound, channels (telegram, app) and, for three kinds, days (expiry_soon), percent (quota_warn) " +
		"or device_name (device_removed); reset: true returns a kind to the defaults. person switches kinds off for one person alone (the complete list). " +
		"Give only the fields to change; read the current ones with user_notify_settings_get. A value out of range is refused. The plan shows each change as before -> after and needs the owner's approval in the admin panel.",
	plan: func(c *call, a userNotifySetArgs) (*planned, error) {
		if len(a.Kinds) == 0 && a.Person == nil {
			return nil, errors.New("give kinds, person or both")
		}
		if len(a.Kinds) > 13 {
			return nil, errors.New("kinds: at most 13, each once")
		}
		cur, err := c.noticeKinds()
		if err != nil {
			return nil, err
		}
		byKind := map[string]*usernotifyv1.UserNoticeKind{}
		for _, k := range cur.GetKinds() {
			byKind[k.GetKind()] = k
		}
		var facts []Fact
		var names []string // each kind once
		var changed []noticeKindStored
		for i := range a.Kinds {
			k := &a.Kinds[i]
			k.Kind, k.Mode = strings.ToLower(strings.TrimSpace(k.Kind)), strings.ToLower(strings.TrimSpace(k.Mode))
			now, ok := byKind[k.Kind]
			if !ok {
				return nil, errors.New("unknown kind " + clean(k.Kind, 40))
			}
			if slices.Contains(names, k.Kind) {
				return nil, errors.New("kinds: " + k.Kind + " is named twice")
			}
			_, changes, err := k.patch()
			if err != nil {
				return nil, err
			}
			if k.Reset && changes {
				return nil, errors.New(k.Kind + ": reset takes no other field")
			}
			if !k.Reset && !changes {
				return nil, errors.New(k.Kind + ": give a field to change, or reset")
			}
			names = append(names, k.Kind)
			after := noticeAfter(now.GetValue(), now.GetDefault(), *k)
			if diff := noticeDiff(k.Kind, now.GetValue(), after); diff != "" {
				facts = append(facts, Fact{Key: "notice", Value: k.Kind + ": " + diff})
				if !k.Reset {
					before := now.GetValue()
					if before.GetMode() == after.GetMode() {
						k.Mode = ""
					}
					if before.GetLoud() == after.GetLoud() {
						k.Loud = nil
					}
					if before.GetChannels() == after.GetChannels() {
						k.Channels = nil
					}
					if slices.Equal(before.GetDays(), after.GetDays()) {
						k.Days = nil
					}
					if before.GetPercent() == after.GetPercent() {
						k.Percent = 0
					}
					if before.GetDeviceName() == after.GetDeviceName() {
						k.DeviceName = nil
					}
				}
				changed = append(changed, noticeKindStored{*k, now.GetStoredJson()})
			}
		}
		stored := userNotifyStored{Kinds: changed}
		if a.Person != nil {
			p := a.Person
			if err := validID("person.user_id", p.UserID); err != nil {
				return nil, err
			}
			u, err := c.getUser(p.UserID)
			if err != nil {
				return nil, err
			}
			off, was, err := c.noticeOff(p.UserID)
			if err != nil {
				return nil, err
			}
			for i, k := range p.Off {
				p.Off[i] = strings.ToLower(strings.TrimSpace(k))
				if _, ok := byKind[p.Off[i]]; !ok {
					return nil, errors.New("person.off: unknown kind " + clean(k, 40))
				}
			}
			after, _ := store.NormalizeUserNoticeOff(p.Off)
			if !slices.Equal(off, after) {
				facts = append(facts, Fact{Key: "user", Value: nm(u.GetUser().GetName()), Untrusted: true},
					Fact{Key: "notice_off", Value: noticeList(off) + " -> " + noticeList(after)})
				stored.Person = &noticePersonStored{noticePersonArg{UserID: p.UserID, Off: after}, was}
			}
		}
		if len(facts) == 0 {
			return nil, errors.New("nothing changes: the settings are already as asked")
		}
		shown := make([]string, 0, len(stored.Kinds))
		for _, k := range stored.Kinds {
			shown = append(shown, k.Kind)
		}
		return &planned{Summary: "Change what the panel tells people: the settings of some kinds of notice, or the kinds switched off for one person. The owner must approve this change.",
			Facts: facts, Danger: []string{dangerUserNotices}, Params: stored, AuditParams: map[string]any{"kinds": shown, "person": stored.Person != nil}}, nil
	},
	// The apply writes exactly what the card showed (the stored plan holds only the fields that differ) and only if the settings are
	// still what the plan saw: the panel checks every stored value and writes all the changes in one batch, or none.
	applyStored: func(c *call, pl Plan) (done, error) {
		var a userNotifyStored
		if err := strictJSON([]byte(pl.ParamsJSON), &a); err != nil || len(a.Kinds) == 0 && a.Person == nil {
			return done{}, failure("plan_unreadable", "the stored plan is unreadable: make a new plan")
		}
		req := &usernotifyv1.ApplyUserNoticeChangesRequest{}
		for _, k := range a.Kinds {
			mask, _ := noticeChannelMask(k.Channels)
			patch := &usernotifyv1.SetUserNoticeKindRequest{Kind: k.Kind, Mode: k.Mode, Loud: k.Loud, Channels: int32(mask), Percent: int32(k.Percent), DeviceName: k.DeviceName}
			for _, d := range k.Days {
				patch.Days = append(patch.Days, int32(d))
			}
			req.Kinds = append(req.Kinds, &usernotifyv1.UserNoticeChange{Patch: patch, ToDefault: k.Reset, StoredJson: k.Was})
		}
		if p := a.Person; p != nil {
			req.Person = &usernotifyv1.UserNoticePersonChange{UserId: p.UserID, Off: p.Off, StoredJson: p.Was}
		}
		if _, err := c.cl.UserNotify.ApplyUserNoticeChanges(c.ctx, connect.NewRequest(req)); err != nil {
			if connect.CodeOf(err) == connect.CodeFailedPrecondition && strings.Contains(err.Error(), "plan_stale") {
				return done{}, failure("plan_stale", "The settings changed after this plan was made, so nothing was written. Read them again with user_notify_settings_get and make a new plan.")
			}
			return done{}, apiError(err)
		}
		text := "Notice settings saved: " + plural(len(a.Kinds), "kind", "kinds")
		if a.Person != nil {
			text += " and one person's switched-off kinds"
		}
		return doneWith("user_notify_settings_changed", text+".", "kinds", strconv.Itoa(len(a.Kinds)), "person", strconv.FormatBool(a.Person != nil)), nil
	},
}

// userNotifyStored is what a plan keeps: only the fields that change, and for each kind and person the setting as it was stored when
// the plan was made ("" for none), which the apply checks.
type userNotifyStored struct {
	Kinds  []noticeKindStored  `json:"kinds,omitempty"`
	Person *noticePersonStored `json:"person,omitempty"`
}

type noticeKindStored struct {
	noticeKindArg
	Was string `json:"was"`
}

type noticePersonStored struct {
	noticePersonArg
	Was string `json:"was"`
}

func noticeList(kinds []string) string {
	if len(kinds) == 0 {
		return "none"
	}
	return strings.Join(kinds, ", ")
}
