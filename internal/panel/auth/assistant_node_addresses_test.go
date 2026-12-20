package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	adminv1connect "github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The owner's panel-wide setting lets the built-in assistant (a turn and its follow-ups, never a scheduled task) see node
// addresses. It is off by default, read on every call, and turning it off hides them again at the next call.
func TestAssistantNodeAddressesSetting(t *testing.T) {
	s, st, clock := newTestService(t)
	ctx := context.Background()
	adminID := "adm_assistant_addresses"
	if _, err := st.W.ExecContext(ctx, `INSERT INTO admin(id,display_name,role,user_handle,created_at) VALUES(?,?,?,?,?)`, adminID, "Owner", store.RoleOwner, []byte("addresses-handle"), clock.Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.W.ExecContext(ctx, `INSERT INTO assistant_settings(id,enabled,audience) VALUES(1,1,3)`); err != nil {
		t.Fatal(err)
	}
	turn, err := st.EnsureAssistantToken(ctx, adminID, store.ProfileAdmin, *clock)
	if err != nil {
		t.Fatal(err)
	}
	followUp, err := st.EnsureAssistantFollowUpToken(ctx, adminID, store.ProfileAdmin, *clock)
	if err != nil {
		t.Fatal(err)
	}
	scheduled, err := st.EnsureScheduledToken(ctx, adminID, *clock)
	if err != nil {
		t.Fatal(err)
	}

	type seen struct {
		hidden  bool
		allowed bool
	}
	var got seen
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = seen{hidden: HidesNodeAddresses(r.Context()), allowed: PrincipalFrom(r.Context()).AllowNodeAddresses}
		w.WriteHeader(http.StatusNoContent)
	})
	call := func(identity func(context.Context) context.Context) seen {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://panel.invalid"+adminv1connect.UserServiceListUsersProcedure, nil)
		req = req.WithContext(identity(req.Context()))
		rec := httptest.NewRecorder()
		s.RequireSession(next).ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("assistant request: status %d", rec.Code)
		}
		return got
	}
	turnCtx := func(c context.Context) context.Context {
		return WithAssistant(c, turn.ID, turn.Profile, adminID, "Owner")
	}
	followUpCtx := func(c context.Context) context.Context {
		return WithAssistantFollowUp(c, followUp.ID, followUp.Profile, adminID, "Owner")
	}
	scheduledCtx := func(c context.Context) context.Context {
		return WithScheduledTask(c, scheduled.ID, adminID, "Owner")
	}

	// off by default: every assistant identity is hidden and none has the permission
	for name, identity := range map[string]func(context.Context) context.Context{"turn": turnCtx, "follow-up": followUpCtx, "scheduled": scheduledCtx} {
		if r := call(identity); !r.hidden || r.allowed {
			t.Errorf("%s with the setting off: hidden=%v allowed=%v, want hidden", name, r.hidden, r.allowed)
		}
	}

	if err := st.SetSettingIfChanged(ctx, store.SettingAssistantNodeAddresses, "1"); err != nil {
		t.Fatal(err)
	}
	if r := call(turnCtx); r.hidden || !r.allowed {
		t.Errorf("turn with the setting on: hidden=%v allowed=%v, want visible", r.hidden, r.allowed)
	}
	if r := call(followUpCtx); r.hidden || !r.allowed {
		t.Errorf("follow-up with the setting on: hidden=%v allowed=%v, want visible", r.hidden, r.allowed)
	}
	if r := call(scheduledCtx); !r.hidden || r.allowed {
		t.Errorf("scheduled task with the setting on: hidden=%v allowed=%v, want hidden", r.hidden, r.allowed)
	}

	// the MCP text cutter follows the same rule (the scheduled task is forced hidden even with the setting on)
	textCutter := func(identity context.Context) bool {
		_, cut := s.TextCutter(identity)
		return cut != nil
	}
	if textCutter(WithAssistant(ctx, turn.ID, turn.Profile, adminID, "Owner")) {
		t.Error("TextCutter cuts the assistant's turn with the setting on")
	}
	if textCutter(WithAssistantFollowUp(ctx, followUp.ID, followUp.Profile, adminID, "Owner")) {
		t.Error("TextCutter cuts the assistant's follow-up with the setting on")
	}
	if !textCutter(WithScheduledTask(ctx, scheduled.ID, adminID, "Owner")) {
		t.Error("TextCutter does not cut a scheduled task with the setting on")
	}

	// turning it off hides them again at the next call
	if err := st.SetSettingIfChanged(ctx, store.SettingAssistantNodeAddresses, "0"); err != nil {
		t.Fatal(err)
	}
	if r := call(turnCtx); !r.hidden || r.allowed {
		t.Errorf("turn after turning the setting off: hidden=%v allowed=%v, want hidden", r.hidden, r.allowed)
	}
	if r := call(followUpCtx); !r.hidden || r.allowed {
		t.Errorf("follow-up after turning the setting off: hidden=%v allowed=%v, want hidden", r.hidden, r.allowed)
	}
	if !textCutter(WithAssistant(ctx, turn.ID, turn.Profile, adminID, "Owner")) {
		t.Error("TextCutter does not cut the assistant's turn with the setting off")
	}
	if !textCutter(WithAssistantFollowUp(ctx, followUp.ID, followUp.Profile, adminID, "Owner")) {
		t.Error("TextCutter does not cut the assistant's follow-up with the setting off")
	}
}
