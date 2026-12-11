//go:build !js

package mcp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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
			"What the panel tells the people who use it, per kind of notice: 14 kinds in four groups (term_traffic, access_devices, failures, violations), in the order of the settings screen. "+
				"Per kind: mode (off, ask = a draft the owner approves in the admin bot, auto), loud (false = no sound), channels (telegram, app), days (expiry_soon: days before the end of the term), "+
				"percent (quota_warn: share of the quota), device_name (device_removed: names the device, not only its type), the same fields as defaults and changed (it differs from the defaults). "+
				"journal_days is the journal retention; per_day is the daily cap for device_limit and torrent; broadcast_gap_min is the least pause, in minutes, between two broadcasts of the owner. "+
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
				d, i := draftsView(kinds.GetDrafts()), incidentsView(kinds.GetIncidents())
				i.Own, i.Scope = clean(i.Own, 300), clean(i.Scope, 10)
				v := &UserNotifySettingsV{Kinds: []noticeKindV{}, Drafts: &d, Incidents: &i, JournalDays: int(kinds.GetJournal().GetDays()), BroadcastGapMin: int(kinds.GetBroadcast().GetGapMin())}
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
				"channels, loud, how many chats got it, how many devices of the app pulled it, and attempts (how many times the sender tried). Never the text, the chats or the accounts. "+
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
						TelegramSent: n.GetTelegramSent(), AppTaken: n.GetAppTaken(), Attempts: n.GetAttempts(),
					})
				}
				return v, nil
			}),
	}, change(userNotifySet), change(userBroadcast))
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
	JournalDays     int               `json:"journal_days"`
	BroadcastGapMin int               `json:"broadcast_gap_min"`
	Drafts          *noticeDraftsV    `json:"drafts"`
	Incidents       *noticeIncidentsV `json:"incidents"`
	Kinds           []noticeKindV     `json:"kinds"`
	Person          *noticePersonV    `json:"person,omitempty"`
}

// noticeDraftsV and noticeIncidentsV are the effective settings of the drafts and of the incident notices (also what a plan keeps).
type noticeDraftsV struct {
	TTLMin   int  `json:"ttl_min"`
	AutoSend bool `json:"auto_send"`
}

type noticeIncidentsV struct {
	OpenAfterMin int    `json:"open_after_min"`
	RecoverMin   int    `json:"recover_min"`
	CooldownMin  int    `json:"cooldown_min"`
	Template     int    `json:"template"`
	Own          string `json:"own"`
	Scope        string `json:"scope"`
}

func draftsView(d *usernotifyv1.UserDraftSettings) noticeDraftsV {
	return noticeDraftsV{int(d.GetTtlMin()), d.GetAutoSend()}
}

// incidentsView keeps the raw text: a plan merges over it and writes it back, so only the copy that is shown is cleaned.
func incidentsView(i *usernotifyv1.UserIncidentSettings) noticeIncidentsV {
	return noticeIncidentsV{int(i.GetOpenAfterMin()), int(i.GetRecoverMin()), int(i.GetCooldownMin()), int(i.GetTemplate()), i.GetOwn(), i.GetScope()}
}

func (d noticeDraftsV) store() store.UserDraftSettings {
	return store.UserDraftSettings{TTL: time.Duration(d.TTLMin) * time.Minute, AutoSend: d.AutoSend}
}

func (i noticeIncidentsV) store() store.UserIncidentSettings {
	return store.UserIncidentSettings{OpenAfter: time.Duration(i.OpenAfterMin) * time.Minute, Recover: time.Duration(i.RecoverMin) * time.Minute,
		Cooldown: time.Duration(i.CooldownMin) * time.Minute, Template: i.Template, Own: i.Own, Scope: i.Scope}
}

// settingDiff adds "name was -> now" to out when the value changes.
func settingDiff[T comparable](out *[]string, name string, was, now T) {
	if was != now {
		*out = append(*out, fmt.Sprintf("%s %v -> %v", name, was, now))
	}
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
	QuietMin       *int32   `json:"quiet_min,omitempty"`
	UsualHours     *int32   `json:"usual_hours,omitempty"`
	CooldownMin    *int32   `json:"cooldown_min,omitempty"`
	CauseBeforeMin *int32   `json:"cause_before_min,omitempty"`
	CauseAfterMin  *int32   `json:"cause_after_min,omitempty"`
	QuietMaxHours  *int32   `json:"quiet_max_hours,omitempty"`
	RequireCause   *bool    `json:"require_cause,omitempty"`
	PerDay         int32    `json:"per_day,omitempty"`
	Mode           string   `json:"mode"`
	Loud           bool     `json:"loud"`
	Channels       []string `json:"channels"`
	Days           []int32  `json:"days,omitempty"`
	Percent        int32    `json:"percent,omitempty"`
	DeviceName     *bool    `json:"device_name,omitempty"` // device_removed and incident_key_down only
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
	out := noticeValuesV{Mode: clean(v.GetMode(), 10), Loud: v.GetLoud(), Channels: channelNames(v.GetChannels()), Days: v.GetDays(), Percent: v.GetPercent(), PerDay: v.GetPerDay()}
	if kind == "device_removed" || kind == "incident_key_down" {
		out.DeviceName = ptr(v.GetDeviceName())
	}
	if kind == "incident_key_down" {
		out.QuietMin = ptr(v.GetQuietMin())
		out.UsualHours = ptr(v.GetUsualHours())
		out.CooldownMin = ptr(v.GetCooldownMin())
		out.CauseBeforeMin = ptr(v.GetCauseBeforeMin())
		out.CauseAfterMin = ptr(v.GetCauseAfterMin())
		out.QuietMaxHours = ptr(v.GetQuietMaxHours())
		out.RequireCause = ptr(v.GetRequireCause())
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
	Attempts     int32    `json:"attempts"`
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
	QuietMin       *int     `json:"quiet_min,omitempty" jsonschema:"incident_key_down only: 5 to 240"`
	UsualHours     *int     `json:"usual_hours,omitempty" jsonschema:"incident_key_down only: 1 to 24"`
	CooldownMin    *int     `json:"cooldown_min,omitempty" jsonschema:"incident_key_down only: 0 to 1440"`
	CauseBeforeMin *int     `json:"cause_before_min,omitempty" jsonschema:"incident_key_down only: 0 to 1440"`
	CauseAfterMin  *int     `json:"cause_after_min,omitempty" jsonschema:"incident_key_down only: 0 to 1440"`
	QuietMaxHours  *int     `json:"quiet_max_hours,omitempty" jsonschema:"incident_key_down only: 1 to 168"`
	RequireCause   *bool    `json:"require_cause,omitempty" jsonschema:"incident_key_down only"`
	PerDay         *int     `json:"per_day,omitempty" jsonschema:"device_limit and torrent only: 1 to 24 notices per day"`
	Kind           string   `json:"kind" jsonschema:"expiry_soon, expired, quota_warn, quota_over, restored, link_rotated, device_removed, awg_reconfig, tg_key_changed, device_limit, incident_all_down, incident_key_down, incident_primary_down or torrent"`
	Reset          bool     `json:"reset,omitempty" jsonschema:"return the kind to the defaults of the panel; give no other field with it"`
	Mode           string   `json:"mode,omitempty" jsonschema:"off, ask (a draft the owner approves in the admin bot) or auto"`
	Loud           *bool    `json:"loud,omitempty" jsonschema:"true sends with a sound, false without"`
	Channels       []string `json:"channels,omitempty" jsonschema:"telegram, app or both"`
	Days           []int    `json:"days,omitempty" jsonschema:"expiry_soon only: one to five distinct days before the end of the term, 1 to 365"`
	Percent        int      `json:"percent,omitempty" jsonschema:"quota_warn only: the share of the quota that has been used, 1 to 99"`
	DeviceName     *bool    `json:"device_name,omitempty" jsonschema:"device_removed or incident_key_down only: name the device as well as its type (the name often holds a person's name)"`
}

type noticePersonArg struct {
	UserID string   `json:"user_id" jsonschema:"a person's id from users_search"`
	Off    []string `json:"off" jsonschema:"the complete list of kinds switched off for this person alone (kind names as above); an empty list returns the person to the global settings"`
}

type noticeDraftArg struct {
	TTLMin   *int  `json:"ttl_min,omitempty" jsonschema:"minutes a draft waits for the owner: 1 to 1440"`
	AutoSend *bool `json:"auto_send,omitempty" jsonschema:"true: the draft goes out by itself when the time is up; false: it is dropped"`
}
type noticeIncidentArg struct {
	OpenAfterMin *int    `json:"open_after_min,omitempty" jsonschema:"minutes every server must be down before an incident opens: 1 to 240"`
	RecoverMin   *int    `json:"recover_min,omitempty" jsonschema:"minutes a server must work again before the incident closes: 0 to 60"`
	CooldownMin  *int    `json:"cooldown_min,omitempty" jsonschema:"minutes before the same person may get another incident: 0 to 1440"`
	Template     *int    `json:"template,omitempty" jsonschema:"built-in message variant: 1 to 3"`
	Own          *string `json:"own,omitempty" jsonschema:"own wording added to the message, empty for none; at most 300 characters, no links"`
	Scope        *string `json:"scope,omitempty" jsonschema:"who is told: affected = only people whose servers are all down; group = also everyone in their groups; all = everyone with a linked chat"`
}

type userNotifySetArgs struct {
	JournalDays     *int `json:"journal_days,omitempty" jsonschema:"journal retention in days: 7 to 365"`
	BroadcastGapMin *int `json:"broadcast_gap_min,omitempty" jsonschema:"the least pause between two broadcasts of the owner, in minutes: 0 to 1440 (10 by default)"`
	ReasonField
	Drafts    *noticeDraftArg    `json:"drafts,omitempty" jsonschema:"how long a draft waits for the owner and what happens at the end; only the fields to change"`
	Incidents *noticeIncidentArg `json:"incidents,omitempty" jsonschema:"when an incident opens and closes, the text and who is told; only the fields to change"`
	Kinds     []noticeKindArg    `json:"kinds,omitempty" jsonschema:"the kinds to change, each once; give only the fields to change"`
	Person    *noticePersonArg   `json:"person,omitempty" jsonschema:"the kinds switched off for one person; replaces that person's list"`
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
	"mode_invalid":             "mode must be off, ask or auto",
	"channels_invalid":         "channels must be telegram, app or both",
	"days_invalid":             "days must be one to five distinct values from 1 to 365",
	"percent_invalid":          "percent must be from 1 to 99",
	"param_not_for_kind":       "days belong to expiry_soon, percent to quota_warn, device_name to device_removed or incident_key_down, per_day to device_limit or torrent, and key-down parameters to incident_key_down only",
	"quiet_min_invalid":        "quiet_min must be from 5 to 240",
	"usual_hours_invalid":      "usual_hours must be from 1 to 24",
	"cooldown_min_invalid":     "cooldown_min must be from 0 to 1440",
	"cause_before_min_invalid": "cause_before_min must be from 0 to 1440",
	"cause_after_min_invalid":  "cause_after_min must be from 0 to 1440",
	"quiet_max_hours_invalid":  "quiet_max_hours must be from 1 to 168",
	"per_day_invalid":          "per_day must be from 1 to 24",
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
	p.QuietMin = k.QuietMin
	p.UsualHours = k.UsualHours
	p.CooldownMin = k.CooldownMin
	p.CauseBeforeMin = k.CauseBeforeMin
	p.CauseAfterMin = k.CauseAfterMin
	p.QuietMaxHours = k.QuietMaxHours
	p.RequireCause = k.RequireCause
	p.Loud, p.Days, p.DeviceName, p.PerDay = k.Loud, k.Days, k.DeviceName, k.PerDay
	changes = p.Mode != nil || p.Loud != nil || p.Channels != nil || len(p.Days) > 0 || p.Percent != nil || p.DeviceName != nil || p.PerDay != nil || p.QuietMin != nil || p.UsualHours != nil || p.CooldownMin != nil || p.CauseBeforeMin != nil || p.CauseAfterMin != nil || p.QuietMaxHours != nil || p.RequireCause != nil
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
	case "quiet_min":
		return strconv.Itoa(int(v.GetQuietMin()))
	case "usual_hours":
		return strconv.Itoa(int(v.GetUsualHours()))
	case "cooldown_min":
		return strconv.Itoa(int(v.GetCooldownMin()))
	case "cause_before_min":
		return strconv.Itoa(int(v.GetCauseBeforeMin()))
	case "cause_after_min":
		return strconv.Itoa(int(v.GetCauseAfterMin()))
	case "quiet_max_hours":
		return strconv.Itoa(int(v.GetQuietMaxHours()))
	case "require_cause":
		return strconv.FormatBool(v.GetRequireCause())
	case "per_day":
		return strconv.Itoa(int(v.GetPerDay()))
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
	out := &usernotifyv1.UserNoticeValues{Mode: cur.GetMode(), Loud: cur.GetLoud(), Channels: cur.GetChannels(), Days: cur.GetDays(), Percent: cur.GetPercent(), DeviceName: cur.GetDeviceName(), PerDay: cur.GetPerDay(), QuietMin: cur.GetQuietMin(), UsualHours: cur.GetUsualHours(), CooldownMin: cur.GetCooldownMin(), CauseBeforeMin: cur.GetCauseBeforeMin(), CauseAfterMin: cur.GetCauseAfterMin(), QuietMaxHours: cur.GetQuietMaxHours(), RequireCause: cur.GetRequireCause()}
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
	if k.PerDay != nil {
		out.PerDay = int32(*k.PerDay)
	}
	if k.DeviceName != nil {
		out.DeviceName = *k.DeviceName
	}
	if k.QuietMin != nil {
		out.QuietMin = int32(*k.QuietMin)
	}
	if k.UsualHours != nil {
		out.UsualHours = int32(*k.UsualHours)
	}
	if k.CooldownMin != nil {
		out.CooldownMin = int32(*k.CooldownMin)
	}
	if k.CauseBeforeMin != nil {
		out.CauseBeforeMin = int32(*k.CauseBeforeMin)
	}
	if k.CauseAfterMin != nil {
		out.CauseAfterMin = int32(*k.CauseAfterMin)
	}
	if k.QuietMaxHours != nil {
		out.QuietMaxHours = int32(*k.QuietMaxHours)
	}
	if k.RequireCause != nil {
		out.RequireCause = *k.RequireCause
	}
	return out
}

var noticeFields = []string{"mode", "sound", "channels", "days", "percent", "device_name", "per_day", "quiet_min", "usual_hours", "cooldown_min", "cause_before_min", "cause_after_min", "quiet_max_hours", "require_cause"}

// noticeDiff says what differs between two values of a kind: "mode auto -> ask; days 3,1 -> 7,3,1"; "" when nothing does.
func noticeDiff(kind string, before, after *usernotifyv1.UserNoticeValues) string {
	var parts []string
	for _, f := range noticeFields {
		if f == "days" && kind != "expiry_soon" || f == "percent" && kind != "quota_warn" || f == "device_name" && kind != "device_removed" && kind != "incident_key_down" || f == "per_day" && kind != "device_limit" && kind != "torrent" {
			continue
		}
		if kind != "incident_key_down" && slices.Contains([]string{"quiet_min", "usual_hours", "cooldown_min", "cause_before_min", "cause_after_min", "quiet_max_hours", "require_cause"}, f) {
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
		"drafts (ttl_min, auto_send) and incidents (open_after_min, recover_min, cooldown_min, template, own, scope) are merged over the current values; give only the fields to change. " +
		"journal_days controls retention (7 to 365); broadcast_gap_min is the least pause between two broadcasts (0 to 1440); per_day controls device_limit and torrent (1 to 24). " +
		"Give only the fields to change; read the current ones with user_notify_settings_get. A value out of range is refused. The plan shows each change as before -> after and needs the owner's approval in the admin panel.",
	plan: func(c *call, a userNotifySetArgs) (*planned, error) {
		if len(a.Kinds) == 0 && a.Person == nil && a.Drafts == nil && a.Incidents == nil && a.JournalDays == nil && a.BroadcastGapMin == nil {
			return nil, errors.New("give kinds, person, drafts, incidents, journal_days or broadcast_gap_min")
		}
		if len(a.Kinds) > len(store.DefaultUserNoticeKinds()) {
			return nil, fmt.Errorf("kinds: at most %d, each once", len(store.DefaultUserNoticeKinds()))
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
					if before.GetPerDay() == after.GetPerDay() {
						k.PerDay = nil
					}
					if before.GetQuietMin() == after.GetQuietMin() {
						k.QuietMin = nil
					}
					if before.GetUsualHours() == after.GetUsualHours() {
						k.UsualHours = nil
					}
					if before.GetCooldownMin() == after.GetCooldownMin() {
						k.CooldownMin = nil
					}
					if before.GetCauseBeforeMin() == after.GetCauseBeforeMin() {
						k.CauseBeforeMin = nil
					}
					if before.GetCauseAfterMin() == after.GetCauseAfterMin() {
						k.CauseAfterMin = nil
					}
					if before.GetQuietMaxHours() == after.GetQuietMaxHours() {
						k.QuietMaxHours = nil
					}
					if before.GetRequireCause() == after.GetRequireCause() {
						k.RequireCause = nil
					}
					if before.GetDeviceName() == after.GetDeviceName() {
						k.DeviceName = nil
					}
				}
				changed = append(changed, noticeKindStored{*k, now.GetStoredJson()})
			}
		}
		stored := userNotifyStored{Kinds: changed}
		if a.JournalDays != nil {
			if *a.JournalDays < 7 || *a.JournalDays > 365 {
				return nil, errors.New("journal_days must be from 7 to 365")
			}
			was := cur.GetJournal()
			if int(was.GetDays()) != *a.JournalDays {
				facts = append(facts, Fact{Key: "people_journal_days", Value: fmt.Sprintf("%d -> %d", was.GetDays(), *a.JournalDays)})
				stored.Journal = &noticeJournalStored{Days: *a.JournalDays, Was: was.GetStoredJson()}
			}
		}
		if a.BroadcastGapMin != nil {
			if *a.BroadcastGapMin < 0 || *a.BroadcastGapMin > store.MaxUserBroadcastGapMin {
				return nil, errors.New("broadcast_gap_min must be from 0 to 1440")
			}
			was := cur.GetBroadcast()
			if int(was.GetGapMin()) != *a.BroadcastGapMin {
				facts = append(facts, Fact{Key: "people_broadcast_gap_min", Value: fmt.Sprintf("%d -> %d", was.GetGapMin(), *a.BroadcastGapMin)})
				stored.Broadcast = &noticeBroadcastStored{GapMin: *a.BroadcastGapMin, Was: was.GetStoredJson()}
			}
		}
		if a.Drafts != nil {
			was := draftsView(cur.GetDrafts())
			d, in := was, a.Drafts
			if in.TTLMin != nil && (*in.TTLMin < -1 || *in.TTLMin > 1<<20) {
				return nil, errors.New("drafts: ttl_min out of range")
			}
			if in.TTLMin != nil {
				d.TTLMin = *in.TTLMin
			}
			if in.AutoSend != nil {
				d.AutoSend = *in.AutoSend
			}
			if err := store.ValidUserDraftSettings(d.store()); err != nil {
				return nil, errors.New("drafts: " + err.Error())
			}
			var diff []string
			settingDiff(&diff, "ttl_min", was.TTLMin, d.TTLMin)
			settingDiff(&diff, "auto_send", was.AutoSend, d.AutoSend)
			if len(diff) > 0 {
				facts = append(facts, Fact{Key: "drafts", Value: strings.Join(diff, "; ")})
				stored.Drafts = &noticeDraftsStored{d, cur.GetDrafts().GetStoredJson()}
			}
		}
		if a.Incidents != nil {
			was := incidentsView(cur.GetIncidents())
			v, in := was, a.Incidents
			for _, f := range []struct {
				name string
				src  *int
				dst  *int
			}{{"open_after_min", in.OpenAfterMin, &v.OpenAfterMin}, {"recover_min", in.RecoverMin, &v.RecoverMin}, {"cooldown_min", in.CooldownMin, &v.CooldownMin}, {"template", in.Template, &v.Template}} {
				if f.src == nil {
					continue
				}
				if *f.src < -1 || *f.src > 1<<20 {
					return nil, errors.New("incidents: " + f.name + " out of range")
				}
				*f.dst = *f.src
			}
			if in.Own != nil {
				v.Own = *in.Own
			}
			if in.Scope != nil {
				v.Scope = *in.Scope
			}
			if err := store.ValidUserIncidentSettings(v.store()); err != nil {
				return nil, errors.New("incidents: " + err.Error())
			}
			var diff []string
			settingDiff(&diff, "open_after_min", was.OpenAfterMin, v.OpenAfterMin)
			settingDiff(&diff, "recover_min", was.RecoverMin, v.RecoverMin)
			settingDiff(&diff, "cooldown_min", was.CooldownMin, v.CooldownMin)
			settingDiff(&diff, "template", was.Template, v.Template)
			settingDiff(&diff, "own", was.Own, v.Own)
			settingDiff(&diff, "scope", was.Scope, v.Scope)
			if len(diff) > 0 {
				facts = append(facts, Fact{Key: "incidents", Value: strings.Join(diff, "; "), Untrusted: true})
				stored.Incidents = &noticeIncidentsStored{v, cur.GetIncidents().GetStoredJson()}
			}
		}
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
			Facts: facts, Danger: []string{dangerUserNotices}, Params: stored, AuditParams: map[string]any{"kinds": shown, "person": stored.Person != nil, "drafts": stored.Drafts != nil, "incidents": stored.Incidents != nil, "journal": stored.Journal != nil, "broadcast": stored.Broadcast != nil}}, nil
	},
	// The apply writes exactly what the card showed (the stored plan holds only the fields that differ) and only if the settings are
	// still what the plan saw: the panel checks every stored value and writes all the changes in one batch, or none.
	applyStored: func(c *call, pl Plan) (done, error) {
		var a userNotifyStored
		if err := strictJSON([]byte(pl.ParamsJSON), &a); err != nil || len(a.Kinds) == 0 && a.Person == nil && a.Drafts == nil && a.Incidents == nil && a.Journal == nil && a.Broadcast == nil {
			return done{}, failure("plan_unreadable", "the stored plan is unreadable: make a new plan")
		}
		req := &usernotifyv1.ApplyUserNoticeChangesRequest{}
		if j := a.Journal; j != nil {
			req.Journal = &usernotifyv1.UserJournalSettingsChange{Value: &usernotifyv1.UserJournalSettings{Days: int32(j.Days)}, StoredJson: j.Was}
		}
		if b := a.Broadcast; b != nil {
			req.Broadcast = &usernotifyv1.UserBroadcastSettingsChange{Value: &usernotifyv1.UserBroadcastSettings{GapMin: int32(b.GapMin)}, StoredJson: b.Was}
		}
		if d := a.Drafts; d != nil {
			req.Drafts = &usernotifyv1.UserDraftSettingsChange{Value: &usernotifyv1.UserDraftSettings{TtlMin: int32(d.TTLMin), AutoSend: d.AutoSend}, StoredJson: d.Was}
		}
		if i := a.Incidents; i != nil {
			req.Incidents = &usernotifyv1.UserIncidentSettingsChange{StoredJson: i.Was, Value: &usernotifyv1.UserIncidentSettings{OpenAfterMin: int32(i.OpenAfterMin),
				RecoverMin: int32(i.RecoverMin), CooldownMin: int32(i.CooldownMin), Template: int32(i.Template), Own: i.Own, Scope: i.Scope}}
		}
		for _, k := range a.Kinds {
			mask, _ := noticeChannelMask(k.Channels)
			patch := &usernotifyv1.SetUserNoticeKindRequest{Kind: k.Kind, Mode: k.Mode, Loud: k.Loud, Channels: int32(mask), Percent: int32(k.Percent), DeviceName: k.DeviceName}
			if k.PerDay != nil {
				patch.PerDay = int32(*k.PerDay)
			}
			if k.QuietMin != nil {
				patch.QuietMin = int32(*k.QuietMin)
			}
			if k.UsualHours != nil {
				patch.UsualHours = int32(*k.UsualHours)
			}
			if k.CooldownMin != nil {
				patch.CooldownMin = int32(*k.CooldownMin)
			}
			if k.CauseBeforeMin != nil {
				patch.CauseBeforeMin = int32(*k.CauseBeforeMin)
			}
			if k.CauseAfterMin != nil {
				patch.CauseAfterMin = int32(*k.CauseAfterMin)
			}
			if k.QuietMaxHours != nil {
				patch.QuietMaxHours = int32(*k.QuietMaxHours)
			}
			patch.RequireCause = k.RequireCause
			for _, d := range k.Days {
				patch.Days = append(patch.Days, int32(d))
			}
			change := &usernotifyv1.UserNoticeChange{Patch: patch, ToDefault: k.Reset, StoredJson: k.Was}
			if k.CooldownMin != nil {
				v := int32(*k.CooldownMin)
				change.CooldownMin = &v
			}
			if k.CauseBeforeMin != nil {
				v := int32(*k.CauseBeforeMin)
				change.CauseBeforeMin = &v
			}
			if k.CauseAfterMin != nil {
				v := int32(*k.CauseAfterMin)
				change.CauseAfterMin = &v
			}
			req.Kinds = append(req.Kinds, change)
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
		if a.Drafts != nil {
			text += "; the drafts"
		}
		if a.Incidents != nil {
			text += "; the incident notices"
		}
		return doneWith("user_notify_settings_changed", text+".", "kinds", strconv.Itoa(len(a.Kinds)), "person", strconv.FormatBool(a.Person != nil)), nil
	},
}

// userNotifyStored is what a plan keeps: only the fields that change, and for each kind and person the setting as it was stored when
// the plan was made ("" for none), which the apply checks.
type userNotifyStored struct {
	Journal   *noticeJournalStored   `json:"journal,omitempty"`
	Broadcast *noticeBroadcastStored `json:"broadcast,omitempty"`
	Drafts    *noticeDraftsStored    `json:"drafts,omitempty"`
	Incidents *noticeIncidentsStored `json:"incidents,omitempty"`
	Kinds     []noticeKindStored     `json:"kinds,omitempty"`
	Person    *noticePersonStored    `json:"person,omitempty"`
}

// The drafts and incidents are kept whole (the plan merged them over the current values), with the stored value it saw.
type noticeJournalStored struct {
	Days int    `json:"days"`
	Was  string `json:"was"`
}

type noticeBroadcastStored struct {
	GapMin int    `json:"gap_min"`
	Was    string `json:"was"`
}

type noticeDraftsStored struct {
	noticeDraftsV
	Was string `json:"was"`
}

type noticeIncidentsStored struct {
	noticeIncidentsV
	Was string `json:"was"`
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
