package store

import (
	"encoding/json"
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
	// DeviceName: device_removed names the device (its label) as well as its type.
	DeviceName bool
}

type userNoticeKindSetting struct {
	Mode     *string `json:"mode"`
	Loud     *bool   `json:"loud"`
	Channels *int    `json:"channels"`
	Days     []int   `json:"days"`
	Percent  *int    `json:"percent"`
	// DeviceName is "device_name"
	DeviceName *bool `json:"device_name"`
}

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
	case "expiry_soon":
		out.Days = []int{int(DefaultUserExpiryFirstThreshold.Hours() / 24), int(DefaultUserExpirySecondThreshold.Hours() / 24)}
	case "quota_warn":
		out.Percent = DefaultUserQuotaWarningPercent
	}
	var set userNoticeKindSetting
	if err := json.Unmarshal([]byte(global[UserNoticeSettingPrefix+kind]), &set); err == nil {
		if set.Mode != nil && (*set.Mode == "off" || *set.Mode == "ask" || *set.Mode == "auto") {
			out.Mode = *set.Mode
		}
		if set.Loud != nil {
			out.Loud = *set.Loud
		}
		if set.Channels != nil && *set.Channels >= 1 && *set.Channels <= (UserNoticeTelegram|UserNoticeApp) {
			out.Channels = *set.Channels
		}
		if days, ok := cleanNoticeDays(set.Days); ok && kind == "expiry_soon" {
			out.Days = days
		}
		if set.Percent != nil && *set.Percent >= 1 && *set.Percent <= 99 && kind == "quota_warn" {
			out.Percent = *set.Percent
		}
		if set.DeviceName != nil && kind == "device_removed" {
			out.DeviceName = *set.DeviceName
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
