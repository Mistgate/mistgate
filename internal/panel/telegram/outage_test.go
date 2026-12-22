package telegram

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// outage is an env with one owner's chat whose Telegram can be switched off and on.
func outage(t *testing.T) (e *env, down func(), up func()) {
	e = newEnv(t, func(c *Config) { c.RetryMax = 1 })
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.addNode("nod_1", "de1")
	e.setBot()
	e.link(owner, 1)
	plan := func(n int) {
		e.tg.mu.Lock()
		defer e.tg.mu.Unlock()
		e.tg.sendPlan = nil
		for range n {
			e.tg.sendPlan = append(e.tg.sendPlan, planned{status: http.StatusBadGateway})
		}
	}
	return e, func() { plan(100) }, func() { plan(0) }
}

func TestAlertIsToldWhenTelegramComesBack(t *testing.T) {
	e, down, up := outage(t)
	down()
	a := alert("node_down", "nod_1", 3)
	e.svc.AlertTransition(a, false)
	for range 3 {
		if !e.svc.flush(context.Background()) {
			t.Fatal("nothing left to try again")
		}
		e.clk.advance(2 * queueKeep) // an alert that is still open is news, however long Telegram was away
	}
	up()
	if e.svc.flush(context.Background()) {
		t.Fatal("something is left")
	}
	if got := e.tg.sentTo(1); len(got) != 1 || !strings.Contains(got[0], "Node is unreachable") {
		t.Fatalf("got %q", got)
	}
}

// An alert that opened and ended while Telegram was away is one message, the opening first.
func TestAlertThatEndedMeanwhileIsOneMessage(t *testing.T) {
	e, down, up := outage(t)
	down()
	a := alert("node_down", "nod_1", 3)
	e.svc.AlertTransition(a, false)
	e.svc.flush(context.Background())
	e.clk.advance(2 * queueKeep)
	a.ResolvedAt = e.clk.now()
	e.svc.AlertTransition(a, true)
	up()
	e.svc.flush(context.Background())
	got := e.tg.sentTo(1)
	if len(got) != 1 || !strings.Contains(got[0], "Resolved") || strings.Index(got[0], "Node is unreachable") > strings.Index(got[0], "Resolved") || strings.Count(got[0], "Node is unreachable") != 2 {
		t.Fatalf("got %q", got)
	}
}

// What has ended and could not be told for a day is dropped whole; an alert that flaps keeps only where it stands now.
func TestQueueAgesOutAndKeepsTheLastState(t *testing.T) {
	e, down, up := outage(t)
	down()
	a := alert("node_down", "nod_1", 3)
	e.svc.AlertTransition(a, false)
	e.svc.PlanWaiting("node_fix", "ops")
	a.ResolvedAt = e.clk.now()
	e.svc.AlertTransition(a, true)
	e.clk.advance(queueKeep)
	if e.svc.flush(context.Background()) || e.tg.count("sendMessage") != 0 {
		t.Fatal("day-old news is still queued")
	}

	for range 3 {
		a.ResolvedAt = time.Time{}
		e.svc.AlertTransition(a, false)
		e.svc.flush(context.Background())
		a.ResolvedAt = e.clk.now()
		e.svc.AlertTransition(a, true)
		e.svc.flush(context.Background())
	}
	a.ResolvedAt = time.Time{}
	e.svc.AlertTransition(a, false)
	up()
	e.svc.flush(context.Background())
	if got := e.tg.sentTo(1); len(got) != 1 || strings.Contains(got[0], "Resolved") || strings.Count(got[0], "Node is unreachable") != 1 {
		t.Fatalf("got %q", got)
	}
}

// An end that says nothing (an admin closed the alert, a worse one replaced it) takes the waiting opening with it, also while
// that opening is out with a send.
func TestSilentEndTakesBackTheWaitingAlert(t *testing.T) {
	for _, inFlight := range []bool{false, true} {
		e, down, up := outage(t)
		down()
		a := alert("node_down", "nod_1", 3)
		e.svc.AlertTransition(a, false)
		end := func() {
			a.ResolvedAt, a.Resolution = e.clk.now(), "dismissed"
			e.svc.AlertTransition(a, true)
		}
		if inFlight {
			e.svc.mu.Lock()
			items := e.svc.pending
			e.svc.pending, e.svc.sending = nil, true
			e.svc.mu.Unlock()
			end()
			e.svc.requeueUndelivered(items, nil, nil)
			e.svc.sending = false
		} else {
			e.svc.flush(context.Background())
			end()
		}
		up()
		e.svc.flush(context.Background())
		if got := e.tg.sentTo(1); len(got) != 0 {
			t.Fatalf("in flight %v: got %q", inFlight, got)
		}
		// and a later one is news again
		a.ResolvedAt, a.Resolution = time.Time{}, ""
		e.svc.AlertTransition(a, false)
		e.svc.flush(context.Background())
		if got := e.tg.sentTo(1); len(got) != 1 {
			t.Fatalf("in flight %v: the next alert: %q", inFlight, got)
		}
	}
}

// The send loop itself tries again after a growing pause, with no new event.
func TestSendLoopTriesAgain(t *testing.T) {
	var waits []time.Duration
	up := make(chan func(), 1)
	e := newEnv(t, func(c *Config) {
		c.RetryMax = 1
		c.Wait = func(ctx context.Context, d time.Duration, _ <-chan struct{}) bool {
			if ctx.Err() != nil { // the end of the test can cut the round that sent the message: that pause is not one of them
				return false
			}
			if d >= retryFirst && d <= retryCap {
				waits = append(waits, d) // only the send loop waits this long
				if len(waits) == 5 {
					(<-up)()
				}
				return ctx.Err() == nil
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Millisecond):
				return true
			}
		}
	})
	owner := e.addAdmin("adm_o", "Owner", store.RoleOwner)
	e.setBot()
	e.link(owner, 1)
	e.tg.mu.Lock()
	for range 100 {
		e.tg.sendPlan = append(e.tg.sendPlan, planned{status: http.StatusBadGateway})
	}
	e.tg.mu.Unlock()
	up <- func() {
		e.tg.mu.Lock()
		e.tg.sendPlan = nil
		e.tg.mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.svc.AlertTransition(alert("node_down", "nod_1", 3), false)
	go func() { defer close(done); e.svc.sendLoop(ctx) }()
	waitFor(t, "the message after the outage", func() bool { return len(e.tg.sentTo(1)) == 1 })
	cancel()
	<-done
	want := []time.Duration{retryFirst, 2 * retryFirst, 4 * retryFirst, retryCap, retryCap}
	if !slices.Equal(waits, want) {
		t.Fatalf("pauses %v, want %v", waits, want)
	}
}

// Notices that waited behind a refused token are not sent as news once their moment has passed.
func TestOldNoticesAreNotSent(t *testing.T) {
	e := newSendEnv(t)
	e.svc.kinds = defaultUserKinds()
	e.addUser("usr_a")
	e.joinChat("usr_a", 500, "en")
	e.reset()
	e.utg.mu.Lock()
	e.utg.badToken = true
	e.utg.mu.Unlock()
	id, _, err := e.st.SendUserBroadcast(context.Background(), store.UserBroadcast{Text: "Tonight from 22 to 23", Audience: "all", Channels: 1}, e.clk.now())
	if err != nil || id == "" {
		t.Fatal(err)
	}
	for _, kind := range []string{"device_removed", "link_rotated", "restored"} {
		e.noticeFor(kind, "usr_a", kind, true, `{"platform":"ios"}`, store.UserNoticeTelegram)
	}
	e.pass()
	e.clk.advance(2 * 24 * time.Hour)
	e.utg.mu.Lock()
	e.utg.badToken = false
	e.utg.mu.Unlock()
	e.pass()
	got := ""
	for _, m := range e.sentMsgs() {
		got += m.Text + "\n"
	}
	// two days: the announcement and "works again" are over, the removed device and the new address are not
	if strings.Contains(got, "Tonight") || strings.Contains(got, "works again") || !strings.Contains(got, "device") || !strings.Contains(got, "address") {
		t.Fatalf("got %q", got)
	}
	for kind, want := range map[string]string{"restored": store.UserNoticeSkippedStale, "broadcast": store.UserNoticeDropped, "link_rotated": store.UserNoticeSent} {
		var result string
		if err := e.st.W.QueryRow(`SELECT result FROM user_notice WHERE kind = ?`, kind).Scan(&result); err != nil || result != want {
			t.Errorf("%s ended %q, %v; want %q", kind, result, err, want)
		}
	}
}

// A chat that could not be given one message gets nothing later before it.
func TestLaterNewsDoesNotOvertake(t *testing.T) {
	e, _, _ := outage(t)
	e.tg.mu.Lock()
	e.tg.sendPlan = []planned{{status: http.StatusBadGateway}} // only the first of the two messages fails
	e.tg.mu.Unlock()
	for _, c := range []string{"a", "b"} {
		line := strings.Repeat(c, maxMessage-1) // too long to share a message
		e.svc.enqueue(item{to: everyone, text: func(L, string) string { return line }})
	}
	e.svc.flush(context.Background())
	e.svc.flush(context.Background())
	got := e.tg.sentTo(1)
	if len(got) != 2 || got[0][0] != 'a' || got[1][0] != 'b' {
		t.Fatalf("got %d messages out of order", len(got))
	}
}

// A full queue lets go of the oldest alert whole: its end does not stay behind alone.
func TestFullQueueDropsAnAlertWhole(t *testing.T) {
	e, _, _ := outage(t)
	a := alert("node_down", "nod_1", 3)
	e.svc.AlertTransition(a, false)
	a.ResolvedAt = e.clk.now()
	e.svc.AlertTransition(a, true)
	for range maxPending - 1 {
		e.svc.enqueue(item{to: everyone, text: func(L, string) string { return "news" }})
	}
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	if len(e.svc.pending) != maxPending-1 || slices.ContainsFunc(e.svc.pending, func(it item) bool { return it.alert != "" }) {
		t.Fatalf("%d queued, with a part of the alert left", len(e.svc.pending))
	}
}

// A flush waits for the one that is out: otherwise it would send later news first, and an alert closed meanwhile would come
// back with what the first one could not deliver.
func TestFlushesDoNotOverlap(t *testing.T) {
	e, _, _ := outage(t)
	e.svc.flushMu.Lock() // a flush is out
	e.svc.AlertTransition(alert("node_down", "nod_1", 3), false)
	done := make(chan struct{})
	go func() { e.svc.FlushNow(context.Background()); close(done) }()
	time.Sleep(50 * time.Millisecond)
	if got := e.tg.sentTo(1); len(got) != 0 {
		t.Fatalf("sent while another flush is out: %q", got)
	}
	e.svc.flushMu.Unlock()
	<-done
	if got := e.tg.sentTo(1); len(got) != 1 {
		t.Fatalf("after the first flush ended: %q", got)
	}
}
