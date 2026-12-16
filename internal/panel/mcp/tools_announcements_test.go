//go:build !js

package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

func (w *world) ListAnnouncements(context.Context, *connect.Request[adminv1.ListAnnouncementsRequest]) (*connect.Response[adminv1.ListAnnouncementsResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := &adminv1.ListAnnouncementsResponse{}
	for _, a := range w.anns {
		out.Announcements = append(out.Announcements, proto.Clone(a).(*adminv1.Announcement))
	}
	return connect.NewResponse(out), nil
}

func (w *world) CreateAnnouncement(_ context.Context, r *connect.Request[adminv1.CreateAnnouncementRequest]) (*connect.Response[adminv1.CreateAnnouncementResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.annWrites = append(w.annWrites, "create")
	a := proto.Clone(r.Msg.GetAnnouncement()).(*adminv1.Announcement)
	a.Id = "ann_new"
	a.Active = true
	w.anns = append(w.anns, a)
	return connect.NewResponse(&adminv1.CreateAnnouncementResponse{Announcement: a}), nil
}

func (w *world) UpdateAnnouncement(_ context.Context, r *connect.Request[adminv1.UpdateAnnouncementRequest]) (*connect.Response[adminv1.UpdateAnnouncementResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.annWrites = append(w.annWrites, "update")
	for i, a := range w.anns {
		if a.GetId() == r.Msg.GetAnnouncement().GetId() {
			w.anns[i] = proto.Clone(r.Msg.GetAnnouncement()).(*adminv1.Announcement)
			return connect.NewResponse(&adminv1.UpdateAnnouncementResponse{Announcement: w.anns[i]}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("announcement not found"))
}

func (w *world) DeleteAnnouncement(_ context.Context, r *connect.Request[adminv1.DeleteAnnouncementRequest]) (*connect.Response[adminv1.DeleteAnnouncementResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.annWrites = append(w.annWrites, "delete")
	for i, a := range w.anns {
		if a.GetId() == r.Msg.GetId() {
			w.anns = append(w.anns[:i], w.anns[i+1:]...)
			return connect.NewResponse(&adminv1.DeleteAnnouncementResponse{}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("announcement not found"))
}

func seedAnnouncement(e *testEnv) {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	e.w.anns = []*adminv1.Announcement{{Id: "ann_1", DateUnix: 1700000000, Tag: "work", Pinned: true, Active: true,
		Titles: map[string]string{"en": "Maintenance tonight", "ru": "Работы этой ночью"}, Texts: map[string]string{"en": "The servers restart at 02:00 UTC."}}}
}

func TestAnnouncementsList(t *testing.T) {
	e := newTestEnv(t)
	seedAnnouncement(e)
	_, readonly := e.token(ProfileReadonly)
	v := decode[announcementsV](t, mustOK(t, e.session(readonly), "announcements_list", map[string]any{}))
	if len(v.Announcements) != 1 || v.Announcements[0].ID != "ann_1" || v.Announcements[0].Tag != "work" || !v.Announcements[0].Pinned || v.Announcements[0].Titles["ru"] != "Работы этой ночью" {
		t.Fatalf("announcements_list: %+v", v)
	}
	e.w.mu.Lock()
	e.w.anns = nil
	e.w.mu.Unlock()
	if out := mustOK(t, e.session(readonly), "announcements_list", map[string]any{}); !strings.Contains(out, `"announcements":[]`) {
		t.Fatalf("no announcements must be an empty list: %s", out)
	}
}

// Only a token of the admin profile or above plans a change, and the plan waits for the owner: the texts are shown word for word.
func TestAnnouncementUpsertPlanAndApply(t *testing.T) {
	e := newTestEnv(t)
	_, readonly := e.token(ProfileReadonly)
	for _, n := range toolNames(t, e.session(readonly)) {
		if strings.HasPrefix(n, "announcement_") {
			t.Fatalf("a read-only token sees %s", n)
		}
	}
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)

	create := planOf(t, s, "announcement_upsert", map[string]any{"tag": "new", "titles": map[string]any{"en": "A new server", "ru": "Новый сервер"},
		"texts": map[string]any{"en": "Try the new node in Germany."}, "date": "2026-12-01", "ends": "2026-12-31", "pinned": true})
	if !create.NeedsApproval || len(create.Danger) == 0 || create.Danger[0] != dangerPage {
		t.Fatalf("create plan: %+v", create)
	}
	if f := factIn(t, create.Facts, "announcement_text"); !f.Untrusted || !strings.Contains(f.Value, "Try the new node in Germany.") {
		t.Fatalf("the text was not shown word for word as untrusted: %+v", f)
	}
	if len(e.w.annWrites) != 0 {
		t.Fatal("a plan changed the panel")
	}
	approvePlan(t, e, create)
	out := applyOf(t, s, "announcement_upsert", create.ConfirmToken)
	if len(e.w.annWrites) != 1 || e.w.annWrites[0] != "create" || out.Status != StatusApplied {
		t.Fatalf("apply: %+v writes=%v", out, e.w.annWrites)
	}
	got := e.w.anns[0]
	if got.GetTag() != "new" || !got.GetPinned() || got.GetTitles()["ru"] != "Новый сервер" || got.GetDateUnix() != time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Unix() || got.GetEndsUnix() != time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("stored: %+v", got)
	}
	if calls := e.w.calls(adminv1connect.SubscriptionServiceCreateAnnouncementProcedure); len(calls) != 1 || calls[0].Approved != create.PlanID {
		t.Fatalf("create ran without the owner's grant: %+v", calls)
	}
}

func TestAnnouncementUpsertRefusals(t *testing.T) {
	e := newTestEnv(t)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	for name, args := range map[string]map[string]any{
		"tag":         {"tag": "sale", "titles": map[string]any{"en": "x"}},
		"no title":    {"tag": "new", "titles": map[string]any{}},
		"language":    {"tag": "new", "titles": map[string]any{"de": "x"}},
		"text alone":  {"tag": "new", "titles": map[string]any{"en": "x"}, "texts": map[string]any{"ru": "текст"}},
		"date":        {"tag": "new", "titles": map[string]any{"en": "x"}, "date": "yesterday"},
		"ends before": {"tag": "new", "titles": map[string]any{"en": "x"}, "date": "2026-12-10", "ends": "2026-12-01"},
		"too long":    {"tag": "new", "titles": map[string]any{"en": strings.Repeat("a", 121)}},
		"secret":      {"tag": "new", "titles": map[string]any{"en": "x"}, "texts": map[string]any{"en": "token tk1_QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"}},
		"unknown id":  {"id": "ann_nope", "tag": "new", "titles": map[string]any{"en": "x"}},
		"same":        {"id": "ann_1", "tag": "work", "titles": map[string]any{"en": "Maintenance tonight", "ru": "Работы этой ночью"}, "texts": map[string]any{"en": "The servers restart at 02:00 UTC."}, "pinned": true},
	} {
		seedAnnouncement(e)
		out := mustFail(t, s, "announcement_upsert_plan", args)
		noCanary(t, name, out)
		if len(e.plans.byID) != 0 {
			t.Fatalf("%s created a stored plan", name)
		}
	}
}

func TestAnnouncementReplaceStopsWhenItChanged(t *testing.T) {
	e := newTestEnv(t)
	seedAnnouncement(e)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	p := planOf(t, s, "announcement_upsert", map[string]any{"id": "ann_1", "tag": "important", "titles": map[string]any{"en": "Maintenance moved"}, "pinned": true})
	if f := factIn(t, p.Facts, "announcement_replaces"); !strings.Contains(f.Value, "Maintenance tonight") {
		t.Fatalf("a replace plan must show what it replaces: %+v", p.Facts)
	}
	approvePlan(t, e, p)
	e.w.mu.Lock()
	e.w.anns[0].Pinned = false // someone edited it between the plan and the apply
	e.w.mu.Unlock()
	applyError(t, s, "announcement_upsert", p.ConfirmToken)
	if stored := storedPlan(t, e, p.PlanID); stored.Status != StatusFailed || stored.OutcomeCode != "changed_since_plan" {
		t.Fatalf("a changed announcement was overwritten: %+v", stored)
	}
	if len(e.w.annWrites) != 0 {
		t.Fatalf("writes after a stale plan: %v", e.w.annWrites)
	}

	// a fresh plan replaces it, and the replaced announcement takes exactly what was given
	p = planOf(t, s, "announcement_upsert", map[string]any{"id": "ann_1", "tag": "important", "titles": map[string]any{"en": "Maintenance moved"}})
	approvePlan(t, e, p)
	applyOf(t, s, "announcement_upsert", p.ConfirmToken)
	got := e.w.anns[0]
	if len(e.w.annWrites) != 1 || e.w.annWrites[0] != "update" || got.GetId() != "ann_1" || got.GetTag() != "important" || len(got.GetTitles()) != 1 || len(got.GetTexts()) != 0 || got.GetPinned() || got.GetDateUnix() != 1700000000 {
		t.Fatalf("replace: %+v writes=%v", got, e.w.annWrites)
	}
}

func TestAnnouncementDeletePlanAndApply(t *testing.T) {
	e := newTestEnv(t)
	seedAnnouncement(e)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	if out := mustFail(t, s, "announcement_delete_plan", map[string]any{"id": "ann_nope"}); !strings.Contains(out, "not found") {
		t.Fatalf("unknown id: %s", out)
	}
	p := planOf(t, s, "announcement_delete", map[string]any{"id": "ann_1"})
	if !p.NeedsApproval || factIn(t, p.Facts, "announcement_id").Value != "ann_1" || !strings.Contains(factIn(t, p.Facts, "announcement_title").Value, "Maintenance tonight") {
		t.Fatalf("delete plan: %+v", p)
	}
	if len(e.w.anns) != 1 {
		t.Fatal("a plan deleted the announcement")
	}
	approvePlan(t, e, p)
	applyOf(t, s, "announcement_delete", p.ConfirmToken)
	if len(e.w.anns) != 0 || len(e.w.annWrites) != 1 || e.w.annWrites[0] != "delete" {
		t.Fatalf("delete: anns=%v writes=%v", e.w.anns, e.w.annWrites)
	}
}
