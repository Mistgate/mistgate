package subs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The announcements of the user page ("Announcements"). Reading is open to every admin; create, update and delete are the owner's (the
// level of each procedure is in auth/policy.go, and the MCP plans them with the owner's approval). A text is plain text: the page shows it
// as text, never as HTML, and the audit row says that an announcement changed, never what it said.

// AnnouncementTags are the tags of an announcement, in the order the owner's form lists them.
var AnnouncementTags = []string{"new", "work", "important", "servers", "update"}

const (
	announcementTitleMax = 120
	announcementTextMax  = 1000
	announcementsMax     = 100 // all of them, ended ones too
)

var errAnnouncementNotFound = connect.NewError(connect.CodeNotFound, errors.New("no such announcement"))

func (s *Service) announcementMessage(a store.Announcement, now time.Time) *adminv1.Announcement {
	return &adminv1.Announcement{Id: a.ID, DateUnix: a.DateUnix, Tag: a.Tag, Pinned: a.Pinned, EndsUnix: a.EndsUnix, Titles: a.Titles, Texts: a.Texts,
		CreatedUnix: a.CreatedUnix, UpdatedUnix: a.UpdatedUnix, Active: a.EndsUnix == 0 || a.EndsUnix > now.Unix()}
}

func (s *Service) ListAnnouncements(ctx context.Context, _ *connect.Request[adminv1.ListAnnouncementsRequest]) (*connect.Response[adminv1.ListAnnouncementsResponse], error) {
	rows, err := s.st.Announcements(ctx)
	if err != nil {
		return nil, s.internal("list announcements", err)
	}
	now := time.Now()
	out := &adminv1.ListAnnouncementsResponse{}
	for _, a := range rows {
		out.Announcements = append(out.Announcements, s.announcementMessage(a, now))
	}
	// The page's order: the ones it shows first, the ended ones after them (the store lists pinned first, then the newest).
	slices.SortStableFunc(out.Announcements, func(a, b *adminv1.Announcement) int {
		switch {
		case a.Active == b.Active:
			return 0
		case a.Active:
			return -1
		}
		return 1
	})
	return connect.NewResponse(out), nil
}

func (s *Service) CreateAnnouncement(ctx context.Context, req *connect.Request[adminv1.CreateAnnouncementRequest]) (*connect.Response[adminv1.CreateAnnouncementResponse], error) {
	now := time.Now()
	a, err := checkAnnouncement(req.Msg.GetAnnouncement(), now)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if n, err := s.st.CountAnnouncements(ctx); err != nil {
		return nil, s.internal("count announcements", err)
	} else if n >= announcementsMax {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("at most %d announcements: delete an old one first", announcementsMax))
	}
	a.ID, a.CreatedUnix, a.UpdatedUnix = store.NewID("ann_"), now.Unix(), now.Unix()
	if err := s.st.AddAnnouncement(ctx, a); err != nil {
		return nil, s.internal("add announcement", err)
	}
	s.auditAnnouncement(ctx, now, "announcement_create", a.ID)
	return connect.NewResponse(&adminv1.CreateAnnouncementResponse{Announcement: s.announcementMessage(a, now)}), nil
}

func (s *Service) UpdateAnnouncement(ctx context.Context, req *connect.Request[adminv1.UpdateAnnouncementRequest]) (*connect.Response[adminv1.UpdateAnnouncementResponse], error) {
	now := time.Now()
	in := req.Msg.GetAnnouncement()
	old, err := s.st.Announcement(ctx, in.GetId())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, errAnnouncementNotFound
	case err != nil:
		return nil, s.internal("read announcement", err)
	}
	if in.GetDateUnix() == 0 {
		in = &adminv1.Announcement{Id: in.Id, DateUnix: old.DateUnix, Tag: in.Tag, Pinned: in.Pinned, EndsUnix: in.EndsUnix, Titles: in.Titles, Texts: in.Texts} // 0 keeps the date
	}
	a, err := checkAnnouncement(in, now)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	a.ID, a.CreatedUnix, a.UpdatedUnix = old.ID, old.CreatedUnix, now.Unix()
	switch err := s.st.UpdateAnnouncement(ctx, a); {
	case errors.Is(err, store.ErrNotFound):
		return nil, errAnnouncementNotFound
	case err != nil:
		return nil, s.internal("update announcement", err)
	}
	s.auditAnnouncement(ctx, now, "announcement_update", a.ID)
	return connect.NewResponse(&adminv1.UpdateAnnouncementResponse{Announcement: s.announcementMessage(a, now)}), nil
}

func (s *Service) DeleteAnnouncement(ctx context.Context, req *connect.Request[adminv1.DeleteAnnouncementRequest]) (*connect.Response[adminv1.DeleteAnnouncementResponse], error) {
	id := req.Msg.GetId()
	switch err := s.st.DeleteAnnouncement(ctx, id); {
	case errors.Is(err, store.ErrNotFound):
		return nil, errAnnouncementNotFound
	case err != nil:
		return nil, s.internal("delete announcement", err)
	}
	s.auditAnnouncement(ctx, time.Now(), "announcement_delete", id)
	return connect.NewResponse(&adminv1.DeleteAnnouncementResponse{}), nil
}

// auditAnnouncement writes the audit row of a change: the id of the announcement, never its text.
func (s *Service) auditAnnouncement(ctx context.Context, now time.Time, action, id string) {
	params, _ := json.Marshal(map[string]string{"announcement": id})
	entry := store.AuditEntry{Actor: auth.ActorID(ctx), Action: action, Result: "ok", Params: string(params)}
	if ip := auth.ClientIPFrom(ctx); ip.IsValid() {
		entry.IP = ip.String()
	}
	if err := s.st.Audit(ctx, now, entry); err != nil {
		s.log.Warn("audit", "code", "subscription_audit_write_failed", "action", action, "err", err)
	}
}

// checkAnnouncement validates what the owner sent and returns the row to store (without id and times). Texts and titles are kept as sent,
// trimmed; a language outside the panel's five is refused rather than dropped, so a typo does not lose a text.
func checkAnnouncement(in *adminv1.Announcement, now time.Time) (store.Announcement, error) {
	if in == nil {
		return store.Announcement{}, errors.New("announcement is required")
	}
	if !slices.Contains(AnnouncementTags, in.Tag) {
		return store.Announcement{}, fmt.Errorf("tag must be one of %s", strings.Join(AnnouncementTags, ", "))
	}
	a := store.Announcement{DateUnix: in.DateUnix, Tag: in.Tag, Pinned: in.Pinned, EndsUnix: in.EndsUnix, Titles: map[string]string{}, Texts: map[string]string{}}
	if a.DateUnix == 0 {
		a.DateUnix = now.Unix()
	}
	if a.DateUnix < 0 || a.EndsUnix < 0 {
		return store.Announcement{}, errors.New("date_unix and ends_unix cannot be negative")
	}
	if a.EndsUnix != 0 && a.EndsUnix <= a.DateUnix {
		return store.Announcement{}, errors.New("ends_unix must be after date_unix (0 = no end)")
	}
	for lang := range in.Titles {
		if !slices.Contains(instance.Languages, lang) {
			return store.Announcement{}, fmt.Errorf("titles: language %q is not one of %s", lang, strings.Join(instance.Languages, ", "))
		}
	}
	for lang := range in.Texts {
		if !slices.Contains(instance.Languages, lang) {
			return store.Announcement{}, fmt.Errorf("texts: language %q is not one of %s", lang, strings.Join(instance.Languages, ", "))
		}
	}
	for _, lang := range instance.Languages {
		title, err := plainText(in.Titles[lang], announcementTitleMax, false)
		if err != nil {
			return store.Announcement{}, fmt.Errorf("titles[%s]: %w", lang, err)
		}
		text, err := plainText(in.Texts[lang], announcementTextMax, true)
		if err != nil {
			return store.Announcement{}, fmt.Errorf("texts[%s]: %w", lang, err)
		}
		switch {
		case title != "":
			a.Titles[lang] = title
			if text != "" {
				a.Texts[lang] = text
			}
		case text != "":
			return store.Announcement{}, fmt.Errorf("texts[%s]: a text needs a title in the same language", lang)
		}
	}
	if len(a.Titles) == 0 {
		return store.Announcement{}, errors.New("give a title in at least one language")
	}
	return a, nil
}

// plainText trims s and refuses control characters (a line break only where lines are allowed) and a text over max characters.
func plainText(s string, max int, lines bool) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if !utf8.ValidString(s) {
		return "", errors.New("not valid UTF-8")
	}
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("at most %d characters", max)
	}
	for _, r := range s {
		if (unicode.IsControl(r) && !(lines && r == '\n')) || unicode.Is(unicode.Cf, r) && r != '‌' && r != '‍' {
			return "", errors.New("no control or invisible formatting characters")
		}
	}
	return s, nil
}
