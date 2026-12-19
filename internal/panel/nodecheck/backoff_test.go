//go:build !js

package nodecheck

import (
	"errors"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// perDay ticks the scheduler every minute for days days and counts the commands the fleet got in each of them.
func (e *regionEnv) perDay(days int) []int {
	e.t.Helper()
	var out []int
	for d := 0; d < days; d++ {
		before := len(e.link.asked())
		for m := 0; m < 24*60; m++ {
			e.svc.tick(e.ctx)
			e.svc.Wait()
			e.advance(time.Minute)
		}
		out = append(out, len(e.link.asked())-before)
	}
	return out
}

func noAnswer(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
	return nil, errors.New("link lost")
}

func busyAnswer(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
	return &agentv1.CommandResult{Error: "busy"}, nil
}

func TestNodeThatDoesNotAnswerIsAskedLessAndLess(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = noAnswer
	// 1h, 2h, 4h, 8h, 16h, then a day: 5 commands in the first day, then one a day (before: 24 a day)
	got := e.perDay(3)
	if got[0] < 3 || got[0] > 6 || got[1] > 2 || got[2] > 2 || got[1]+got[2] < 1 {
		t.Errorf("commands per day = %v, want at most 6, then about one a day", got)
	}
}

func TestBusyNodeIsAskedLessAndLess(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = busyAnswer
	// 10m, 20m, ... 6h: 9 commands in the first day, then four a day (before: 144 a day)
	got := e.perDay(3)
	if got[0] < 5 || got[0] > 10 || got[1] > 5 || got[2] > 5 {
		t.Errorf("commands per day = %v, want at most 10, then about four a day", got)
	}
}

func TestAnswerEndsTheBackoffAndTheButtonToo(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = noAnswer
	for range 3 { // waits of 1h, 2h, 4h
		e.runBoth("nod_1", "schedule")
	}
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(3*time.Hour)) {
		t.Error("the third run in a row that got no answer waits less than 4 hours")
	}
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(4*time.Hour)) {
		t.Error("the wait is longer than 4 hours")
	}
	// the button: its run is not held against the node, and what comes of it starts the waits over
	e.svc.start(e.node("nod_1"), kindIPRegion, "button", e.clock())
	e.svc.Wait()
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(61*time.Minute)) {
		t.Error("a run of the button that got no answer waits more than an hour")
	}
	for range 2 {
		e.runBoth("nod_1", "schedule")
	}
	// an answer
	e.link.handler = e.agent
	e.runBoth("nod_1", "schedule")
	if len(mustRows(t, e, "nod_1")) == 0 {
		t.Fatal("no rows after an answer")
	}
	e.advance(25 * time.Hour)
	e.link.handler = noAnswer
	e.runBoth("nod_1", "schedule")
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(30*time.Minute)) {
		t.Error("the node is not put off after no answer")
	}
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(61*time.Minute)) {
		t.Error("the first run that got no answer after an answer waits more than an hour")
	}
}

func TestChangedAddressIsAskedDuringTheBackoff(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule") // rows for the old address
	e.link.handler = noAnswer
	e.advance(25 * time.Hour)
	for _, wait := range []time.Duration{0, time.Hour, 2 * time.Hour} { // waits of 1h, 2h, 4h
		e.advance(wait)
		e.svc.tick(e.ctx)
		e.svc.Wait()
	}
	n := len(e.link.asked())
	e.advance(90 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n {
		t.Fatalf("a node that did not answer 3 times in a row was asked again after 90 minutes: %d commands", got-n)
	}
	e.setAddress("nod_1", "203.0.113.99")
	e.svc.tick(e.ctx) // the plain wait of the last run (an hour) is over: as before
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+1 {
		t.Fatalf("a changed address was not asked: %d commands", got-n)
	}
	// and it gets no answer either: the next wait is the long one, not an hour
	e.advance(90 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+1 {
		t.Errorf("the new address was asked again after 90 minutes: %d commands", got-n)
	}
}
