package telegram

import (
	"context"
	"testing"
	"time"
)

// BotState is what the status of the integrations and its admin_bot_down alert read: the code, and since when it has been wrong.
func TestBotStateKeepsWhenTheTroubleBegan(t *testing.T) {
	e := newEnv(t)
	if code, since := e.svc.BotState(); code != "" || !since.IsZero() {
		t.Fatalf("a bot nobody polled: %q %v", code, since)
	}
	e.svc.setBotErr("unreachable")
	_, began := e.svc.BotState()
	if began.IsZero() || !began.Equal(e.clk.now()) {
		t.Fatalf("since = %v, want %v", began, e.clk.now())
	}
	e.clk.advance(10 * time.Minute)
	e.svc.setBotErr("conflict") // another code, same trouble: the clock is not restarted
	if code, since := e.svc.BotState(); code != "conflict" || !since.Equal(began) {
		t.Errorf("after another code: %q %v, want conflict since %v", code, since, began)
	}
	e.svc.setBotErr("")
	if code, since := e.svc.BotState(); code != "" || !since.IsZero() {
		t.Errorf("a good poll must clear it: %q %v", code, since)
	}
	e.clk.advance(time.Hour)
	e.svc.setBotErr("unauthorized")
	if _, since := e.svc.BotState(); !since.Equal(e.clk.now()) {
		t.Errorf("a new trouble begins now: %v", since)
	}
	e.svc.botChanged(true) // the owner set another bot: the old trouble means nothing to it
	if code, since := e.svc.BotState(); code != "" || !since.IsZero() {
		t.Errorf("a new bot starts clean: %q %v", code, since)
	}
}

func TestUserBotStateForTheIntegrationsRow(t *testing.T) {
	e := newUserEnv(t)
	ctx := context.Background()
	if configured, state, _, err := e.svc.UserBotState(ctx); err != nil || configured || state != "" {
		t.Fatalf("no bot: %v %q %v", configured, state, err)
	}
	e.setUserBot()
	configured, state, _, err := e.svc.UserBotState(ctx)
	if err != nil || !configured || state != "ok" {
		t.Fatalf("a fresh bot: %v %q %v", configured, state, err)
	}
	for _, tc := range []struct {
		plan planned
		want string
	}{
		{planned{status: 409, desc: "Conflict: terminated by other getUpdates request"}, "conflict"},
		{planned{status: 502, desc: "bad gateway"}, "unreachable"},
		{planned{status: 401, desc: "Unauthorized"}, "unauthorized"},
	} {
		e.utg.mu.Lock()
		e.utg.pollPlan = []planned{tc.plan}
		e.utg.mu.Unlock()
		if _, err := e.svc.pollUserBot(ctx); err == nil {
			t.Errorf("%s: no error", tc.want)
		}
		if _, got, _, err := e.svc.UserBotState(ctx); err != nil || got != tc.want {
			t.Errorf("after %d: %q %v, want %q", tc.plan.status, got, err, tc.want)
		}
	}
	e.poll()
	if _, got, lastOK, err := e.svc.UserBotState(ctx); err != nil || got != "ok" || lastOK.IsZero() {
		t.Errorf("after a good poll: %q %v %v", got, lastOK, err)
	}
}

// The status of the integrations is a read: it must not hold the service lock while it asks the store, nor start a poll.
func TestUserBotStateTalksToNobody(t *testing.T) {
	e := newUserEnv(t)
	e.setUserBot()
	e.utg.mu.Lock()
	before := e.utg.webhooks
	e.utg.mu.Unlock()
	for range 3 {
		if _, _, _, err := e.svc.UserBotState(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	e.utg.mu.Lock()
	defer e.utg.mu.Unlock()
	if e.utg.webhooks != before {
		t.Error("UserBotState called Telegram")
	}
}
