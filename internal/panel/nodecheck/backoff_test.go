//go:build !js

package nodecheck

import (
	"errors"
	"slices"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// perDay ticks the scheduler every minute for days days and counts the commands of the family (0: all) the fleet got in each of them.
func (e *regionEnv) perDay(days int, family uint32) []int {
	e.t.Helper()
	count := func() (n int) {
		for _, c := range e.link.asked() {
			if family == 0 || c.Family == family {
				n++
			}
		}
		return n
	}
	var out []int
	for d := 0; d < days; d++ {
		before := count()
		for m := 0; m < 24*60; m++ {
			e.svc.tick(e.ctx)
			e.svc.Wait()
			e.advance(time.Minute)
		}
		out = append(out, count()-before)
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
	if got := e.perDay(3, 0); !slices.Equal(got, []int{5, 1, 1}) {
		t.Errorf("commands per day = %v, want [5 1 1]", got)
	}
}

func TestBusyNodeIsAskedLessAndLess(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = busyAnswer
	// 10m, 20m, ... 6h: 9 commands in the first day, then four a day (before: 144 a day)
	if got := e.perDay(3, 0); !slices.Equal(got, []int{9, 4, 4}) {
		t.Errorf("commands per day = %v, want [9 4 4]", got)
	}
}

// IPv4 answers every day and IPv6 never does: the answer of IPv4 does not end the waits of IPv6.
func TestAnswerOfOtherFamilyDoesNotEndTheBackoff(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		if req.Family == 6 {
			return nil, errors.New("link lost")
		}
		return e.agent(id, req)
	}
	// IPv6: 1h, 2h, 4h, 8h, 16h, then a day, as a node that answers nothing
	if got := e.perDay(3, 6); !slices.Equal(got, []int{5, 1, 1}) {
		t.Errorf("IPv6 commands per day = %v, want [5 1 1]", got)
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
	// and it gets no answer either: the waits at the new address start over (an hour, then two)
	e.advance(30 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+1 {
		t.Errorf("the new address was asked again after 30 minutes: %d commands", got-n)
	}
	e.advance(31 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+2 {
		t.Fatalf("the new address was not asked again after an hour: %d commands", got-n)
	}
	e.advance(90 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+2 {
		t.Errorf("the new address was asked again after 90 minutes of a 2 hour wait: %d commands", got-n)
	}
}
