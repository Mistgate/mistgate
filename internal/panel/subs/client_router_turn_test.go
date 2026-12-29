package subs_test

import (
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/routerlink"
)

// numbered is a router that brings the number of the last answer, and keeps what it sent.
type numbered struct {
	*routerEnv
	turn string
	sent []byte
}

func (r *numbered) answer(body []byte) routerlink.Answer {
	r.t.Helper()
	var a routerlink.Answer
	r.opened(r.send(routerPoll, r.dev.Key, body), routerlink.LabelAnswer, &a)
	return a
}

// ask is one poll. lost: the router does not see the answer.
func (r *numbered) ask(lost bool, last int64, results ...routerlink.Result) routerlink.Answer {
	r.t.Helper()
	r.sent = r.pollBody(r.key, last, func(m map[string]any) {
		m["turn"] = r.turn
		if len(results) > 0 {
			m["results"] = results
		}
	})
	a := r.answer(r.sent)
	if a.Turn == "" || a.Turn == r.turn {
		r.t.Fatalf("no new number: %+v", a)
	}
	if !lost {
		r.turn = a.Turn
	}
	return a
}

// stale: nothing of the poll was taken and nothing was handed out.
func (r *numbered) stale(what string, a routerlink.Answer) {
	r.t.Helper()
	if !a.Stale || a.EveryS != 5 || a.Ack != 0 || a.Watch || a.Cmd != nil {
		r.t.Fatalf("%s: %+v, want only a new number", what, a)
	}
}

func (r *numbered) taken(what string, a routerlink.Answer) routerlink.Answer {
	r.t.Helper()
	if a.Stale {
		r.t.Fatalf("%s was not taken: %+v", what, a)
	}
	return a
}

func newNumbered(t *testing.T) *numbered {
	r := &numbered{routerEnv: newRouterEnv(t)}
	r.bind()
	r.stale("the first poll", r.ask(false, 0))
	r.taken("the second", r.ask(false, 0))
	return r
}

// Whatever was lost or started anew, one more poll puts it right.
func TestRouterNumberIsFoundAgain(t *testing.T) {
	r := newNumbered(t)
	again := func(what string) {
		t.Helper()
		r.stale(what, r.ask(false, 0))
		r.taken("the poll after "+what, r.ask(false, 0))
	}
	r.taken("a poll", r.ask(true, 0))
	again("a lost answer")
	r.taken("a poll", r.ask(true, 0))
	for range 3 {
		r.stale("a lost answer and one more", r.ask(true, 0))
	}
	again("lost answers in a row")
	r.turn = ""
	again("a restart of the router")
	r.now = r.now.Add(-48 * time.Hour)
	r.taken("a poll after the clock went back", r.ask(false, 0))
	r.exec(`UPDATE router SET turn = 'of-the-backup'`)
	again("a copy of the panel's database")
	r.exec(`UPDATE router SET turn = ''`)
	again("a restored panel")
	r.bind() // the same hello
	r.taken("a poll after the same hello", r.ask(false, 0))
}

// A poll sent again by somebody else says nothing, takes nothing and ends nothing.
func TestOldRouterPollChangesNothing(t *testing.T) {
	r := newNumbered(t)
	r.queue()
	if a := r.taken("a poll", r.ask(false, 0)); a.Cmd == nil || a.Cmd.Seq != 1 {
		t.Fatalf("the command: %+v", a)
	}
	first := r.sent
	seen := must(r.st.Router(r.ctx, r.dev.DeviceID))
	r.now = r.now.Add(time.Minute)
	r.stale("the same poll again", r.answer(first))
	if now := must(r.st.Router(r.ctx, r.dev.DeviceID)); !now.SeenAt.Equal(seen.SeenAt) || now.Turn != seen.Turn {
		t.Fatalf("an old poll changed the router: %+v, was %+v", now, seen)
	}
	r.taken("the router's own poll after it", r.ask(false, 0))

	// started counts only in a poll that was taken, and so does a result.
	state := func(want string) {
		t.Helper()
		list, err := r.st.RouterCommands(r.ctx, r.dev.DeviceID, 1, r.now)
		if err != nil || len(list) != 1 || list[0].State != want {
			t.Fatalf("command = %+v, %v, want %s", list, err, want)
		}
	}
	for _, say := range []string{"started", "done"} {
		before := map[string]string{"started": "given", "done": "started"}[say]
		res := routerlink.Result{Seq: 1, Act: routerlink.ActSubsRefresh, State: say}
		r.turn = ""
		r.stale(say+" after a restart", r.ask(false, 1, res))
		state(before)
		r.taken(say, r.ask(true, 1, res))
		state(say)
		// The way through the VPN lost the answer, the router says it again.
		r.stale(say+" by the second way", r.ask(false, 1, res))
		if a := r.taken(say+" again", r.ask(false, 1, res)); (a.Ack == 1) != (say == "done") {
			t.Fatalf("%s: ack = %d", say, a.Ack)
		}
		state(say)
	}
}

// A version that does not know the number works as before, until the router once brought one.
func TestRouterWithoutTheNumber(t *testing.T) {
	e := newRouterEnv(t)
	e.bind()
	e.queue()
	for range 2 {
		if a := e.poll(0); a.Cmd == nil || a.Stale || a.Turn != "" {
			t.Fatalf("an old version: %+v", a)
		}
	}
	old := e.pollBody(e.key, 0, nil)
	r := &numbered{routerEnv: e}
	r.stale("the first poll of the new version", r.ask(false, 0))
	r.taken("the second", r.ask(false, 0))
	// It would repeat the same poll for ever: it is told to come rarely.
	if a := r.answer(old); !a.Stale || a.Cmd != nil || a.EveryS != 600 {
		t.Fatalf("an old version after the new one: %+v", a)
	}
	r.taken("the new version after it", r.ask(false, 0))
}

// The router learns the number from a panel whose key it does not trust yet: else the panel would never hear that it does not.
func TestRouterThatDoesNotTrustThePanelBringsTheNumber(t *testing.T) {
	r := newNumbered(t)
	a := r.answer(r.pollBody(r.key, 0, func(m map[string]any) { m["turn"], m["panel_key"] = r.turn, "other" }))
	if a.Stale || a.Turn == "" || a.Cmd != nil || a.EveryS != 600 {
		t.Fatalf("answer = %+v", a)
	}
	if must(r.st.Router(r.ctx, r.dev.DeviceID)).Trusted {
		t.Error("the panel does not know it")
	}
}
