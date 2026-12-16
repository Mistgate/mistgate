package subs_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

func announcementService(t *testing.T) (*subs.Service, context.Context, *store.Store) {
	m := newM3Rig(t)
	svc := subs.NewService(m.st, subsettings.NewCache(m.st, nil), builtin.Registry(),
		func(ctx context.Context) (instance.Settings, error) { return instance.Load(ctx, m.st) }, nil, nil)
	return svc, auth.WithAdmin(m.ctx, store.Admin{ID: "adm_owner"}), m.st
}

func create(t *testing.T, svc *subs.Service, ctx context.Context, a *adminv1.Announcement) (*adminv1.Announcement, error) {
	t.Helper()
	r, err := svc.CreateAnnouncement(ctx, connect.NewRequest(&adminv1.CreateAnnouncementRequest{Announcement: a}))
	if err != nil {
		return nil, err
	}
	return r.Msg.Announcement, nil
}

func TestAnnouncementRPCs(t *testing.T) {
	svc, ctx, st := announcementService(t)
	now := time.Now()

	// create: id and times are the panel's; the date is now when not given
	a, err := create(t, svc, ctx, &adminv1.Announcement{Tag: "work", Titles: map[string]string{"en": "  Maintenance ", "ru": "Работы"}, Texts: map[string]string{"en": "Tonight at 02:00"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.Id, "ann_") || a.DateUnix < now.Unix()-5 || a.CreatedUnix == 0 || !a.Active || a.Titles["en"] != "Maintenance" || a.Texts["ru"] != "" {
		t.Errorf("created = %v", a)
	}

	// a pinned one, an ended one, an upcoming end
	pin := must(create(t, svc, ctx, &adminv1.Announcement{Tag: "important", Pinned: true, DateUnix: now.Add(-48 * time.Hour).Unix(), Titles: map[string]string{"zh": "重要"}}))
	ended := must(create(t, svc, ctx, &adminv1.Announcement{Tag: "new", DateUnix: now.Add(-72 * time.Hour).Unix(), EndsUnix: now.Add(-time.Hour).Unix(), Titles: map[string]string{"en": "Old news"}}))
	if ended.Active {
		t.Error("an announcement past its end is active")
	}
	list := must(svc.ListAnnouncements(ctx, connect.NewRequest(&adminv1.ListAnnouncementsRequest{}))).Msg.Announcements
	var ids []string
	for _, x := range list {
		ids = append(ids, x.Id)
	}
	if want := []string{pin.Id, a.Id, ended.Id}; strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("list = %v, want pinned, the active one, then the ended one: %v", ids, want)
	}

	// update: the date stays when not sent; created_unix stays
	up, err := svc.UpdateAnnouncement(ctx, connect.NewRequest(&adminv1.UpdateAnnouncementRequest{Announcement: &adminv1.Announcement{Id: a.Id, Tag: "update", Titles: map[string]string{"en": "Maintenance moved"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := up.Msg.Announcement; got.DateUnix != a.DateUnix || got.CreatedUnix != a.CreatedUnix || got.Tag != "update" || got.Texts["en"] != "" || got.Titles["ru"] != "" {
		t.Errorf("updated = %v (date and created stay, what was not sent is gone)", got)
	}

	// refused: bad tag, no title, a text without a title, an unknown language, too long, control characters, an end before the date
	long := strings.Repeat("я", 121)
	for name, bad := range map[string]*adminv1.Announcement{
		"tag":         {Tag: "gossip", Titles: map[string]string{"en": "x"}},
		"no title":    {Tag: "new"},
		"text only":   {Tag: "new", Titles: map[string]string{"en": "x"}, Texts: map[string]string{"ru": "только текст"}},
		"language":    {Tag: "new", Titles: map[string]string{"de": "x"}},
		"long title":  {Tag: "new", Titles: map[string]string{"ru": long}},
		"control":     {Tag: "new", Titles: map[string]string{"en": "a\x00b"}},
		"end":         {Tag: "new", DateUnix: 2000, EndsUnix: 1000, Titles: map[string]string{"en": "x"}},
		"newline":     {Tag: "new", Titles: map[string]string{"en": "a\nb"}},
		"invisible":   {Tag: "new", Titles: map[string]string{"en": "a‮b"}},
		"long text":   {Tag: "new", Titles: map[string]string{"en": "x"}, Texts: map[string]string{"en": strings.Repeat("a", 1001)}},
		"nil message": nil,
	} {
		if _, err := create(t, svc, ctx, bad); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: err = %v, want invalid argument", name, err)
		}
	}
	// a text may have lines
	if _, err := create(t, svc, ctx, &adminv1.Announcement{Tag: "new", Titles: map[string]string{"en": "x"}, Texts: map[string]string{"en": "one\ntwo"}}); err != nil {
		t.Errorf("a text with two lines: %v", err)
	}

	// missing ones
	if _, err := svc.UpdateAnnouncement(ctx, connect.NewRequest(&adminv1.UpdateAnnouncementRequest{Announcement: &adminv1.Announcement{Id: "ann_nope", Tag: "new", Titles: map[string]string{"en": "x"}}})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("update of a missing one: %v", err)
	}
	if _, err := svc.DeleteAnnouncement(ctx, connect.NewRequest(&adminv1.DeleteAnnouncementRequest{Id: "ann_nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("delete of a missing one: %v", err)
	}

	// delete, and the audit never holds the text
	if _, err := svc.DeleteAnnouncement(ctx, connect.NewRequest(&adminv1.DeleteAnnouncementRequest{Id: ended.Id})); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Announcement(ctx, ended.Id); err == nil {
		t.Error("a deleted announcement is still stored")
	}
	seen := map[string]bool{}
	for _, row := range must(st.ListAudit(ctx, "", 0, 50)) {
		if strings.HasPrefix(row.Action, "announcement_") {
			seen[row.Action] = true
			if row.Actor != "adm_owner" || strings.Contains(row.Params, "Maintenance") || strings.Contains(row.Params, "Old news") || !strings.Contains(row.Params, "ann_") {
				t.Errorf("audit row %s = %+v: it names the announcement by id and holds no text", row.Action, row)
			}
		}
	}
	for _, act := range []string{"announcement_create", "announcement_update", "announcement_delete"} {
		if !seen[act] {
			t.Errorf("no audit row %s", act)
		}
	}
}

// At most announcementsMax (100): the 101st is refused until one is deleted.
func TestAnnouncementLimit(t *testing.T) {
	svc, ctx, _ := announcementService(t)
	var last *adminv1.Announcement
	for i := 0; i < 100; i++ {
		last = must(create(t, svc, ctx, &adminv1.Announcement{Tag: "new", Titles: map[string]string{"en": "n"}}))
	}
	if _, err := create(t, svc, ctx, &adminv1.Announcement{Tag: "new", Titles: map[string]string{"en": "n"}}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("the 101st: %v", err)
	}
	must(svc.DeleteAnnouncement(ctx, connect.NewRequest(&adminv1.DeleteAnnouncementRequest{Id: last.Id})))
	if _, err := create(t, svc, ctx, &adminv1.Announcement{Tag: "new", Titles: map[string]string{"en": "n"}}); err != nil {
		t.Errorf("after a delete: %v", err)
	}
}
