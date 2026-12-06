package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What the admin API does about the kinds of notice and the journal (usernotifyrpc maps it to messages). Unlike the bot and the
// chats, which a signed-in admin alone may touch, these are open to API tokens and MCP: the reads to every token, the changes only
// inside a plan the owner approved (auth/policy_usernotify.go, whose middleware checks the grant). So the callers here are
// auth.AdminFrom (a token carries a synthetic admin with the role of its profile), not auth.SignedInSession. Nothing returned or
// written to the audit holds a chat id, a text or a token.

const (
	noticeLogDefault = 50
	noticeLogMax     = 200
)

func noticeActor(ctx context.Context) (store.Admin, error) {
	a, ok := auth.AdminFrom(ctx)
	if !ok {
		return a, fail(connect.CodeUnauthenticated, "not signed in")
	}
	return a, nil
}

// noticeOwner is the owner, or a token carrying out the plan of user_notify_settings_set that the owner approved: a helper's token
// makes that plan and the approval, not the token's role, is what lets its apply change the settings.
func noticeOwner(ctx context.Context) (store.Admin, error) {
	return noticeOwnerOf(ctx, auth.UserNotifySettingsTool)
}

// noticeOwnerOf is the owner, or a token carrying out the approved plan of tool.
func noticeOwnerOf(ctx context.Context, tool string) (store.Admin, error) {
	a, err := noticeActor(ctx)
	if err == nil && a.Role != store.RoleOwner && auth.ApprovedPlanTool(ctx) != tool {
		return a, fail(connect.CodePermissionDenied, "owner access required")
	}
	return a, err
}

func (s *Service) noticeFailed(what, code string, err error) error {
	s.log.Error("telegram: "+what, "code", code, "err", err)
	return errInternal
}

// UserNoticeSettings is the table of the settings, 13 kinds in the order of the screen.
func (s *Service) UserNoticeSettings(ctx context.Context) ([]store.UserNoticeKindView, error) {
	if _, err := noticeActor(ctx); err != nil {
		return nil, err
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return nil, s.noticeFailed("read notice settings", "user_notice_settings_read_failed", err)
	}
	return store.UserNoticeKindViews(global), nil
}

// UserNoticeGlobalSettings reads the effective settings and their stored values.
func (s *Service) UserNoticeGlobalSettings(ctx context.Context) (map[string]string, error) {
	if _, err := noticeActor(ctx); err != nil {
		return nil, err
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return nil, s.noticeFailed("read notice settings", "user_notice_settings_read_failed", err)
	}
	return global, nil
}

// UserNoticeSampleText is one text of the preview: the kind (or variant), the language and the rendered text.
type UserNoticeSampleText struct{ Lang, Kind, Text string }

var userNoticeLangs = []string{"en", "ru", "zh", "tr", "fa"}

// UserNoticeSamples renders what a person would read, for one language or, with lang "", for all five. It reads nothing from the
// store: the owner's days and percent are not in the samples yet (ponytail, user_samples.go).
func (s *Service) UserNoticeSamples(ctx context.Context, lang string) ([]UserNoticeSampleText, error) {
	if _, err := noticeActor(ctx); err != nil {
		return nil, err
	}
	langs := userNoticeLangs
	if lang != "" {
		if !slices.Contains(langs, lang) {
			return nil, fail(connect.CodeInvalidArgument, "lang_invalid")
		}
		langs = []string{lang}
	}
	var out []UserNoticeSampleText
	for _, l := range langs {
		for _, sample := range userNoticeSamples(l) {
			out = append(out, UserNoticeSampleText{Lang: l, Kind: sample.key, Text: sample.text})
		}
	}
	return out, nil
}

func noticeKindView(global map[string]string, kind string) store.UserNoticeKindView {
	for _, v := range store.UserNoticeKindViews(global) {
		if v.Kind == kind {
			return v
		}
	}
	return store.UserNoticeKindView{}
}

// SetUserNoticeKind changes some fields of one kind and returns it as it is now. A value that makes no sense is an error, never
// ignored. The owner's.
func (s *Service) SetUserNoticeKind(ctx context.Context, kind string, p store.UserNoticeKindPatch) (store.UserNoticeKindView, error) {
	a, err := noticeOwner(ctx)
	if err != nil {
		return store.UserNoticeKindView{}, err
	}
	if _, ok := store.DefaultUserNoticeKinds()[kind]; !ok {
		return store.UserNoticeKindView{}, fail(connect.CodeInvalidArgument, "kind_unknown")
	}
	if p.Mode == nil && p.Loud == nil && p.Channels == nil && len(p.Days) == 0 && p.Percent == nil && p.DeviceName == nil && p.PerDay == nil {
		return store.UserNoticeKindView{}, fail(connect.CodeInvalidArgument, "nothing_to_change")
	}
	key := store.UserNoticeSettingPrefix + kind
	val, err := s.st.UpdateUserNoticeKind(ctx, kind, p)
	var bad store.UserNoticeValueError
	if errors.As(err, &bad) {
		return store.UserNoticeKindView{}, fail(connect.CodeInvalidArgument, bad.Code)
	} else if err != nil {
		return store.UserNoticeKindView{}, s.noticeFailed("patch notice setting", "user_notice_setting_failed", err)
	}
	s.auditCtx(ctx, a, "user_notice_kind_set", map[string]any{"kind": kind, "setting": val})
	return noticeKindView(map[string]string{key: val}, kind), nil
}

// ResetUserNoticeKind returns one kind to the defaults of the code. The owner's.
func (s *Service) ResetUserNoticeKind(ctx context.Context, kind string) (store.UserNoticeKindView, error) {
	a, err := noticeOwner(ctx)
	if err != nil {
		return store.UserNoticeKindView{}, err
	}
	if _, ok := store.DefaultUserNoticeKinds()[kind]; !ok {
		return store.UserNoticeKindView{}, fail(connect.CodeInvalidArgument, "kind_unknown")
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return store.UserNoticeKindView{}, s.noticeFailed("read notice settings", "user_notice_settings_read_failed", err)
	}
	return s.saveNoticeKind(ctx, a, "user_notice_kind_reset", kind, store.UserNoticeSettingPrefix+kind, "", global)
}

// saveNoticeKind stores val as the setting under key (val "" deletes the key: the default), audits and returns the kind.
func (s *Service) saveNoticeKind(ctx context.Context, a store.Admin, action, kind, key, val string, global map[string]string) (store.UserNoticeKindView, error) {
	var err error
	if val == "" {
		err = s.st.DeleteUserNotifySetting(ctx, key)
		delete(global, key)
	} else {
		err = s.st.SetUserNotifySetting(ctx, key, val)
		global[key] = val
	}
	if err != nil {
		return store.UserNoticeKindView{}, s.noticeFailed("save notice setting", "user_notice_setting_failed", err)
	}
	s.auditCtx(ctx, a, action, map[string]any{"kind": kind, "setting": val})
	return noticeKindView(global, kind), nil
}

// UserNoticeOff is the kinds switched off for one person alone, in the order of the table, and the setting as stored ("" for none).
func (s *Service) UserNoticeOff(ctx context.Context, user string) (off []string, stored string, err error) {
	if _, err := noticeActor(ctx); err != nil {
		return nil, "", err
	}
	if err := s.userOrNotFound(ctx, user); err != nil {
		return nil, "", err
	}
	own, err := s.st.UserNotifyOverrides(ctx, user)
	if err != nil {
		return nil, "", s.noticeFailed("read notice overrides", "user_notice_override_read_failed", err)
	}
	return store.UserNoticeOff(own), own[store.UserNoticeOffKey], nil
}

// ApplyUserNoticeChanges carries out an approved plan: every change or none (plan_stale when a setting is no longer what the plan saw).
func (s *Service) ApplyUserNoticeChanges(ctx context.Context, kinds []store.UserNoticeChange, person *store.UserNoticeOffChange, settings ...store.UserNoticeSettingsChange) error {
	a, err := noticeOwner(ctx)
	if err != nil {
		return err
	}
	if len(kinds) == 0 && person == nil && (len(settings) == 0 || settings[0].Drafts == nil && settings[0].Incidents == nil && settings[0].Journal == nil && settings[0].Broadcast == nil) {
		return fail(connect.CodeInvalidArgument, "nothing_to_change")
	}
	if person != nil {
		if err := s.userOrNotFound(ctx, person.UserID); err != nil {
			return err
		}
	}
	err = s.st.ApplyUserNoticeChanges(ctx, kinds, person, settings...)
	var bad store.UserNoticeValueError
	switch {
	case errors.As(err, &bad):
		return fail(connect.CodeInvalidArgument, bad.Code)
	case errors.Is(err, store.ErrUserNoticeKind):
		return fail(connect.CodeInvalidArgument, "kind_unknown")
	case errors.Is(err, store.ErrUserNoticeStale):
		return fail(connect.CodeFailedPrecondition, "plan_stale")
	case err != nil:
		return s.noticeFailed("apply notice changes", "user_notice_apply_failed", err)
	}
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		names = append(names, k.Kind)
	}
	params := map[string]any{"kinds": names}
	if person != nil {
		params["user_id"], params["off"] = person.UserID, person.Off
	}
	if len(settings) == 1 {
		params["drafts"], params["incidents"], params["journal"], params["broadcast"] = settings[0].Drafts != nil, settings[0].Incidents != nil, settings[0].Journal != nil, settings[0].Broadcast != nil
	}
	s.auditCtx(ctx, a, "user_notice_changes_apply", params)
	return nil
}

// SetUserNoticeOff replaces the kinds switched off for one person; an empty list removes the setting. The owner's.
func (s *Service) SetUserNoticeOff(ctx context.Context, user string, kinds []string) ([]string, error) {
	a, err := noticeOwner(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.userOrNotFound(ctx, user); err != nil {
		return nil, err
	}
	off, err := store.NormalizeUserNoticeOff(kinds)
	if err != nil {
		return nil, fail(connect.CodeInvalidArgument, "kind_unknown")
	}
	if len(off) == 0 {
		err = s.st.DeleteUserNotifyOverride(ctx, user, store.UserNoticeOffKey)
	} else {
		b, _ := json.Marshal(off)
		err = s.st.SetUserNotifyOverride(ctx, user, store.UserNoticeOffKey, string(b))
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, errUserNotFound
	} else if err != nil {
		return nil, s.noticeFailed("save notice overrides", "user_notice_override_failed", err)
	}
	s.auditCtx(ctx, a, "user_notice_off_set", map[string]any{"user_id": user, "off": off})
	return off, nil
}

// noticePage checks what a page of the journal asks for and returns the cursor's created time and id and the limit to use.
func (s *Service) noticePage(ctx context.Context, user, filter string, limit int, cursor string) (created int64, id string, lim int, err error) {
	if filter != "" && filter != "not_delivered" {
		return 0, "", 0, fail(connect.CodeInvalidArgument, "filter_invalid")
	}
	if cursor != "" {
		c, after, ok := strings.Cut(cursor, ":")
		n, perr := strconv.ParseInt(c, 10, 64)
		if !ok || perr != nil || n <= 0 || after == "" {
			return 0, "", 0, fail(connect.CodeInvalidArgument, "cursor_invalid")
		}
		created, id = n, after
	}
	if user != "" {
		if err := s.userOrNotFound(ctx, user); err != nil {
			return 0, "", 0, err
		}
	}
	if limit <= 0 {
		limit = noticeLogDefault
	}
	return created, id, min(limit, noticeLogMax), nil
}

// noticeCursor is where the page after the one ending at this row begins.
func noticeCursor(at time.Time, id string) string { return strconv.FormatInt(at.Unix(), 10) + ":" + id }

// UserNotices is a page of the journal, newest first: of one person (user) or of everybody. filter is "" or "not_delivered". The
// cursor is the one the previous page returned; next is "" at the end.
func (s *Service) UserNotices(ctx context.Context, user, filter string, limit int, cursor string) (rows []store.UserNoticeLogEntry, next string, err error) {
	if _, err := noticeActor(ctx); err != nil {
		return nil, "", err
	}
	created, id, lim, err := s.noticePage(ctx, user, filter, limit, cursor)
	if err != nil {
		return nil, "", err
	}
	rows, err = s.st.UserNoticeLog(ctx, user, filter != "", created, id, lim+1)
	if err != nil {
		return nil, "", s.noticeFailed("read notice journal", "user_notice_log_read_failed", err)
	}
	if len(rows) > lim {
		rows = rows[:lim]
		next = noticeCursor(rows[lim-1].CreatedAt, rows[lim-1].ID)
	}
	return rows, next, nil
}

// UserNoticeHistoryItem is a notice of one person's history as the owner's screen shows it: the notice, the text as it reads (or
// would read) in the language asked for, the names of the nodes of its incident and when they came back, what the owner asked a
// broadcast to reach.
type UserNoticeHistoryItem struct {
	Notice         store.UserNoticeLogEntry
	Text           string
	Nodes          []string
	RestoredUnix   int64
	WantedChannels int
}

// UserNoticeHistory is a page of one person's journal with the texts rendered the way the sender writes them, in lang (the panel's
// language when ""), and how many of the person's notices were never delivered. A signed-in admin of any role, never a token: the
// texts hold the owner's own words and node names, which a token (MCP, a script) must not read.
func (s *Service) UserNoticeHistory(ctx context.Context, user, filter string, limit int, cursor, lang string) (items []UserNoticeHistoryItem, next string, notDelivered int, err error) {
	if _, err := auth.SignedInSession(ctx); err != nil {
		return nil, "", 0, err
	}
	if user == "" {
		return nil, "", 0, fail(connect.CodeInvalidArgument, "user_id_required")
	}
	if lang == "" {
		l, _ := s.panel(ctx)
		lang = userLang(string(l), "en")
	} else if !slices.Contains(userNoticeLangs, lang) {
		return nil, "", 0, fail(connect.CodeInvalidArgument, "lang_invalid")
	}
	created, id, lim, err := s.noticePage(ctx, user, filter, limit, cursor)
	if err != nil {
		return nil, "", 0, err
	}
	rows, err := s.st.UserNoticeHistoryLog(ctx, user, filter != "", created, id, lim+1)
	if err != nil {
		return nil, "", 0, s.noticeFailed("read notice history", "user_notice_history_read_failed", err)
	}
	if len(rows) > lim {
		rows = rows[:lim]
		next = noticeCursor(rows[lim-1].CreatedAt, rows[lim-1].ID)
	}
	if notDelivered, err = s.st.UserNoticeNotDeliveredCount(ctx, user); err != nil {
		return nil, "", 0, s.noticeFailed("count undelivered notices", "user_notice_history_read_failed", err)
	}
	global, err := s.st.UserNotifySettings(ctx)
	if err != nil {
		return nil, "", 0, s.noticeFailed("read notice settings", "user_notice_history_read_failed", err)
	}
	inc := store.ResolveUserIncidentSettings(global)
	var ids []string
	for _, r := range rows {
		var nodes []string
		_ = json.Unmarshal([]byte(r.NodesJSON), &nodes)
		ids = append(ids, nodes...)
	}
	names, err := s.st.NodeNames(ctx, ids)
	if err != nil {
		return nil, "", 0, s.noticeFailed("read node names", "user_notice_history_read_failed", err)
	}
	kinds := s.userKinds()
	for _, r := range rows {
		it := UserNoticeHistoryItem{Notice: r.UserNoticeLogEntry}
		params := parseUserParams(r.ParamsJSON)
		if params == nil {
			params = userParams{}
		}
		it.WantedChannels = int(params.num("want"))
		soft := r.Kind == userKindIncident && params["soft"] != nil // the owner's words are for the people hit, as in the sender
		if !soft {
			it.Text = r.ApprovalText
		}
		if it.Text == "" && kinds[r.Kind].text != nil { // a kind with no text, or none registered, reads as ""
			if r.Kind == userKindIncident && !soft && params["incident_template"] == nil { // an alert sent before the sender kept its words: the settings now
				params["incident_own"], params["incident_template"] = inc.Own, float64(inc.Template)
			}
			it.Text = kinds[r.Kind].text(lang, params)
		}
		var nodes []string
		_ = json.Unmarshal([]byte(r.NodesJSON), &nodes)
		for _, n := range nodes {
			if name, ok := names[n]; ok {
				it.Nodes = append(it.Nodes, name)
			} else {
				it.Nodes = append(it.Nodes, n) // the node is gone: its id still says which it was
			}
		}
		if r.ClosedBy == "recovered" {
			it.RestoredUnix = r.ResolvedAt
		}
		items = append(items, it)
	}
	return items, next, notDelivered, nil
}
