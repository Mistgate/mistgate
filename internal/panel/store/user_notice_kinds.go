package store

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
)

// What a kind of notice does, from the code's defaults, the owner's global settings and one person's own. Two keys hold it:
//
//   - user_notify_setting "notice.<kind>": a JSON object whose every field is optional, a field that is missing or not valid
//     means its default: {"mode":"off|ask|auto","loud":true,"channels":3,"days":[3,1],"percent":80,"device_name":false}. "days" (the days before the
//     end of the term, for expiry_soon), "percent" (of the quota, for quota_warn) and "device_name" (the name of the device in
//     device_removed, off by default: it often holds a person's name) belong to those kinds only.
//   - user_notify_override "notice_off": a JSON array of the kinds switched off for that person.

const (
	UserNoticeSettingPrefix = "notice."
	UserNoticeOffKey        = "notice_off"
)

// UserNoticeKindSettings is the resolved policy of one kind of notice for one person (or, with no person, for everybody).
type UserNoticeKindSettings struct {
	Mode     string // "off", "ask" or "auto"
	Loud     bool
	Channels int   // UserNoticeTelegram | UserNoticeApp
	Days     []int // expiry_soon: how many days before the end of the term, largest first
	Percent  int   // quota_warn: the share of the quota that has been used
	PerDay   int   // device_limit and torrent: maximum notices per day
	// DeviceName: device_removed and incident_key_down name the device (its label) as well as its type.
	DeviceName bool
	// incident_key_down: a key falls silent quiet_min after its last handshake, having been served in usual_hours of
	// the 24 hours before; its node's cause opened within cause_before_min before or cause_after_min after; at most one
	// notice per device per cooldown_min; silences older than quiet_max_hours are not told.
	QuietMin       int
	UsualHours     int
	CooldownMin    int
	CauseBeforeMin int
	CauseAfterMin  int
	QuietMaxHours  int
	RequireCause   bool
}

type userNoticeKindSetting struct {
	Mode     *string `json:"mode,omitempty"`
	Loud     *bool   `json:"loud,omitempty"`
	Channels *int    `json:"channels,omitempty"`
	Days     []int   `json:"days,omitempty"`
	Percent  *int    `json:"percent,omitempty"`
	PerDay   *int    `json:"per_day,omitempty"`
	// DeviceName is "device_name"
	DeviceName     *bool `json:"device_name,omitempty"`
	QuietMin       *int  `json:"quiet_min,omitempty"`
	UsualHours     *int  `json:"usual_hours,omitempty"`
	CooldownMin    *int  `json:"cooldown_min,omitempty"`
	CauseBeforeMin *int  `json:"cause_before_min,omitempty"`
	CauseAfterMin  *int  `json:"cause_after_min,omitempty"`
	QuietMaxHours  *int  `json:"quiet_max_hours,omitempty"`
	RequireCause   *bool `json:"require_cause,omitempty"`
}

// UserNoticeGroups are the kinds of the table of the settings in the order of the screen (the owner's broadcast is not in it).
var UserNoticeGroups = []struct {
	ID    string
	Kinds []string
}{
	{"term_traffic", []string{"expiry_soon", "expired", "quota_warn", "quota_over", "restored"}},
	{"access_devices", []string{"link_rotated", "device_removed", "awg_reconfig", "tg_key_changed", "device_limit"}},
	{"failures", []string{"incident_all_down", "incident_key_down", "incident_primary_down"}},
	{"violations", []string{"torrent"}},
}

func validNoticeMode(m string) bool  { return m == "off" || m == "ask" || m == "auto" }
func validNoticeChannels(n int) bool { return n >= 1 && n <= (UserNoticeTelegram|UserNoticeApp) }
func validNoticePercent(n int) bool  { return n >= 1 && n <= 99 }

// ResolveUserNoticeKind is the policy of a kind: its default (DefaultUserNoticeKinds), changed by the global settings, then
// switched off when the person's own settings say so. own may be nil. ok is false for a kind that does not exist. A value that does
// not make sense (a mode that is none of the three, channels outside 1 to 3, days or a percent out of range) is ignored: the
// default stays, so a bad row can never silence or flood a kind.
func ResolveUserNoticeKind(kind string, global, own map[string]string) (UserNoticeKindSettings, bool) {
	def, ok := DefaultUserNoticeKinds()[kind]
	if !ok {
		return UserNoticeKindSettings{}, false
	}
	out := UserNoticeKindSettings{Mode: def.Mode, Loud: def.Loud, Channels: def.Channels}
	switch kind {
	case "incident_key_down":
		out.QuietMin = 15
		out.UsualHours = 12
		out.CooldownMin = 360
		out.CauseBeforeMin = 180
		out.CauseAfterMin = 60
		out.QuietMaxHours = 24
		out.RequireCause = true
	case "expiry_soon":
		out.Days = []int{int(DefaultUserExpiryFirstThreshold.Hours() / 24), int(DefaultUserExpirySecondThreshold.Hours() / 24)}
	case "quota_warn":
		out.Percent = DefaultUserQuotaWarningPercent
	case "device_limit", "torrent":
		out.PerDay = 1
	}
	var set userNoticeKindSetting
	if err := json.Unmarshal([]byte(global[UserNoticeSettingPrefix+kind]), &set); err == nil {
		if set.Mode != nil && validNoticeMode(*set.Mode) {
			out.Mode = *set.Mode
		}
		if set.Loud != nil {
			out.Loud = *set.Loud
		}
		if set.Channels != nil && validNoticeChannels(*set.Channels) {
			out.Channels = *set.Channels
		}
		if days, ok := cleanNoticeDays(set.Days); ok && kind == "expiry_soon" {
			out.Days = days
		}
		if set.Percent != nil && validNoticePercent(*set.Percent) && kind == "quota_warn" {
			out.Percent = *set.Percent
		}
		if set.DeviceName != nil && (kind == "device_removed" || kind == "incident_key_down") {
			out.DeviceName = *set.DeviceName
		}
		if kind == "incident_key_down" && set.QuietMin != nil && *set.QuietMin >= 5 && *set.QuietMin <= 240 {
			out.QuietMin = *set.QuietMin
		}
		if kind == "incident_key_down" && set.UsualHours != nil && *set.UsualHours >= 1 && *set.UsualHours <= 24 {
			out.UsualHours = *set.UsualHours
		}
		if kind == "incident_key_down" && set.CooldownMin != nil && *set.CooldownMin >= 0 && *set.CooldownMin <= 1440 {
			out.CooldownMin = *set.CooldownMin
		}
		if kind == "incident_key_down" && set.CauseBeforeMin != nil && *set.CauseBeforeMin >= 0 && *set.CauseBeforeMin <= 1440 {
			out.CauseBeforeMin = *set.CauseBeforeMin
		}
		if kind == "incident_key_down" && set.CauseAfterMin != nil && *set.CauseAfterMin >= 0 && *set.CauseAfterMin <= 1440 {
			out.CauseAfterMin = *set.CauseAfterMin
		}
		if kind == "incident_key_down" && set.QuietMaxHours != nil && *set.QuietMaxHours >= 1 && *set.QuietMaxHours <= 168 {
			out.QuietMaxHours = *set.QuietMaxHours
		}
		if kind == "incident_key_down" && set.RequireCause != nil {
			out.RequireCause = *set.RequireCause
		}
		if set.PerDay != nil && *set.PerDay >= 1 && *set.PerDay <= 24 && (kind == "device_limit" || kind == "torrent") {
			out.PerDay = *set.PerDay
		}
	}
	var off []string
	if json.Unmarshal([]byte(own[UserNoticeOffKey]), &off) == nil {
		for _, k := range off {
			if strings.TrimSpace(k) == kind {
				out.Mode = "off"
			}
		}
	}
	return out, true
}

// UserNoticeOff is the kinds switched off for one person (own is UserNotifyOverrides), in the order of the table; a name that
// is not a kind is dropped.
func UserNoticeOff(own map[string]string) []string {
	var stored []string
	if json.Unmarshal([]byte(own[UserNoticeOffKey]), &stored) != nil {
		return nil
	}
	for i := range stored {
		stored[i] = strings.TrimSpace(stored[i])
	}
	var out []string
	for _, g := range UserNoticeGroups {
		for _, k := range g.Kinds {
			if slices.Contains(stored, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// ErrUserNoticeKind: a name that is not a kind of notice of the table.
var ErrUserNoticeKind = errors.New("store: unknown kind of notice")

// UserNoticeValueError is a change of a kind that makes no sense. Code says why, in the words of the API: mode_invalid,
// channels_invalid, days_invalid, percent_invalid (out of range), param_not_for_kind (days for a kind that has none ...).
type UserNoticeValueError struct{ Code string }

func (e UserNoticeValueError) Error() string { return "store: notice setting: " + e.Code }

// NormalizeUserNoticeOff checks a list of kinds to switch off for one person and returns it in the order of the table, without
// repeats. A name that is not a kind is ErrUserNoticeKind.
func NormalizeUserNoticeOff(kinds []string) ([]string, error) {
	for _, k := range kinds {
		if _, ok := DefaultUserNoticeKinds()[strings.TrimSpace(k)]; !ok {
			return nil, ErrUserNoticeKind
		}
	}
	b, _ := json.Marshal(kinds)
	return UserNoticeOff(map[string]string{UserNoticeOffKey: string(b)}), nil
}

// UserNoticeKindPatch is a change of some fields of one kind; a field left nil (Days: empty) stays as it is.
type UserNoticeKindPatch struct {
	Mode       *string
	Loud       *bool
	Channels   *int
	Days       []int // expiry_soon only
	Percent    *int  // quota_warn only
	DeviceName *bool // device_removed and incident_key_down only
	PerDay     *int  // device_limit and torrent only
	// The rest are incident_key_down only.
	QuietMin       *int
	UsualHours     *int
	CooldownMin    *int
	CauseBeforeMin *int
	CauseAfterMin  *int
	QuietMaxHours  *int
	RequireCause   *bool
}

// PatchUserNoticeKind is the JSON of the global setting of a kind (cur, "" for none) with the patch put on it: the stored value
// of user_notify_setting "notice.<kind>", or "" when the result is the default and the key is to go. A value that ResolveUserNoticeKind
// would ignore is an error here (ErrUserNoticeKind for a kind that does not exist, UserNoticeValueError for the rest), never
// silently dropped.
func PatchUserNoticeKind(kind, cur string, p UserNoticeKindPatch) (string, error) {
	if _, ok := DefaultUserNoticeKinds()[kind]; !ok {
		return "", ErrUserNoticeKind
	}
	var set userNoticeKindSetting
	_ = json.Unmarshal([]byte(cur), &set) // a row that is not valid is as good as none
	bad := func(code string) error { return UserNoticeValueError{code} }
	if p.Mode != nil {
		if !validNoticeMode(*p.Mode) {
			return "", bad("mode_invalid")
		}
		set.Mode = p.Mode
	}
	if p.Loud != nil {
		set.Loud = p.Loud
	}
	if p.Channels != nil {
		if !validNoticeChannels(*p.Channels) {
			return "", bad("channels_invalid")
		}
		set.Channels = p.Channels
	}
	if len(p.Days) > 0 {
		days, ok := cleanNoticeDays(p.Days) // a repeat is not ok: a mistake, not something to merge
		if kind != "expiry_soon" {
			return "", bad("param_not_for_kind")
		}
		if !ok {
			return "", bad("days_invalid")
		}
		set.Days = days
	}
	if p.Percent != nil {
		if kind != "quota_warn" {
			return "", bad("param_not_for_kind")
		}
		if !validNoticePercent(*p.Percent) {
			return "", bad("percent_invalid")
		}
		set.Percent = p.Percent
	}
	if p.DeviceName != nil {
		if kind != "device_removed" && kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		set.DeviceName = p.DeviceName
	}
	if p.PerDay != nil {
		if kind != "device_limit" && kind != "torrent" {
			return "", bad("param_not_for_kind")
		}
		if *p.PerDay < 1 || *p.PerDay > 24 {
			return "", bad("per_day_invalid")
		}
		set.PerDay = p.PerDay
	}
	if p.QuietMin != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.QuietMin < 5 || *p.QuietMin > 240 {
			return "", bad("quiet_min_invalid")
		}
		set.QuietMin = p.QuietMin
	}
	if p.UsualHours != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.UsualHours < 1 || *p.UsualHours > 24 {
			return "", bad("usual_hours_invalid")
		}
		set.UsualHours = p.UsualHours
	}
	if p.CooldownMin != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.CooldownMin < 0 || *p.CooldownMin > 1440 {
			return "", bad("cooldown_min_invalid")
		}
		set.CooldownMin = p.CooldownMin
	}
	if p.CauseBeforeMin != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.CauseBeforeMin < 0 || *p.CauseBeforeMin > 1440 {
			return "", bad("cause_before_min_invalid")
		}
		set.CauseBeforeMin = p.CauseBeforeMin
	}
	if p.CauseAfterMin != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.CauseAfterMin < 0 || *p.CauseAfterMin > 1440 {
			return "", bad("cause_after_min_invalid")
		}
		set.CauseAfterMin = p.CauseAfterMin
	}
	if p.QuietMaxHours != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		if *p.QuietMaxHours < 1 || *p.QuietMaxHours > 168 {
			return "", bad("quiet_max_hours_invalid")
		}
		set.QuietMaxHours = p.QuietMaxHours
	}
	if p.RequireCause != nil {
		if kind != "incident_key_down" {
			return "", bad("param_not_for_kind")
		}
		set.RequireCause = p.RequireCause
	}
	b, _ := json.Marshal(set)
	if got, _ := ResolveUserNoticeKind(kind, map[string]string{UserNoticeSettingPrefix + kind: string(b)}, nil); got.equal(defaultUserNoticeKind(kind)) {
		return "", nil
	}
	return string(b), nil
}

func defaultUserNoticeKind(kind string) UserNoticeKindSettings {
	d, _ := ResolveUserNoticeKind(kind, nil, nil)
	return d
}

func (a UserNoticeKindSettings) equal(b UserNoticeKindSettings) bool {
	return a.Mode == b.Mode && a.Loud == b.Loud && a.Channels == b.Channels && a.Percent == b.Percent && a.PerDay == b.PerDay && a.DeviceName == b.DeviceName &&
		a.QuietMin == b.QuietMin && a.UsualHours == b.UsualHours && a.CooldownMin == b.CooldownMin && a.CauseBeforeMin == b.CauseBeforeMin && a.CauseAfterMin == b.CauseAfterMin && a.QuietMaxHours == b.QuietMaxHours && a.RequireCause == b.RequireCause && slices.Equal(a.Days, b.Days)
}

// UserNoticeKindView is one row of the table of the settings: the kind, its group, what it does now, what it does by default.
type UserNoticeKindView struct {
	Kind, Group    string
	Value, Default UserNoticeKindSettings
	Changed        bool
	Stored         string // the stored setting as it is, "" for none
}

// UserNoticeKindViews is the table of the settings in the order of the screen, from the global settings (UserNotifySettings).
func UserNoticeKindViews(global map[string]string) []UserNoticeKindView {
	var out []UserNoticeKindView
	for _, g := range UserNoticeGroups {
		for _, k := range g.Kinds {
			v, _ := ResolveUserNoticeKind(k, global, nil)
			d := defaultUserNoticeKind(k)
			out = append(out, UserNoticeKindView{Kind: k, Group: g.ID, Value: v, Default: d, Changed: !v.equal(d), Stored: global[UserNoticeSettingPrefix+k]})
		}
	}
	return out
}

// cleanNoticeDays is days sorted largest first without repeats; ok is false when there are none, more than five, or one outside
// 1 to 365.
func cleanNoticeDays(days []int) ([]int, bool) {
	if len(days) == 0 || len(days) > 5 {
		return nil, false
	}
	out := append([]int(nil), days...)
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	for i, d := range out {
		if d < 1 || d > 365 || (i > 0 && d == out[i-1]) {
			return nil, false
		}
	}
	return out, true
}
