package agent

import (
	"time"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

const (
	// reviveQuick: for this long after a failure every pass (30 s) starts the inbound again. After a reboot a port or an
	// interface may appear only a minute later.
	reviveQuick = 2 * time.Minute
	// reviveCalm: an inbound that ran this long without a failure is healthy again, and the next failure starts from the
	// quick tries. Longer than the longest pause: one that dies soon after every start must not come back to the quick tries.
	reviveCalm = 10 * time.Minute
	// crashHold: the wait after the agent died inside Apply, which cut everybody on the node. It starts anew with each start
	// of the process until an Apply works.
	crashHold = 5 * time.Minute
	// crashLimit: crashes in a row on one spec after which only a new spec or a restart command starts the inbound.
	crashLimit = 2
	// The process was ended from outside while it was inside Apply: a kill (no memory, a stop that took too long) or a host that
	// lost power. That says little about the spec: it is tried again at once, after a second time in a row it waits crashHold,
	// and it is never given up.
	killedOnce, killedAgain = -1, -2
	// crashSpecs bounds the specs of one inbound the file keeps a count for.
	crashSpecs = 8

	// The panel tells them by the code in front.
	crashHeldText    = "crash_held: skipped after a crash while applying it"
	crashStoppedText = "crash_stopped: the agent crashed twice while applying it; change the profile or restart it"
)

// revivePauses follow the quick tries. A start can take down what still serves on the inbound, writes to the log and can move
// the firewall, so a lasting failure (a port that something else holds) comes to twelve tries an hour instead of 120.
var revivePauses = [...]time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 5 * time.Minute}

// revival is one streak of failures of an inbound: from the first failure until reviveCalm of health, a new spec or a
// restart command. Owned by the worker goroutine, like held. Its times are a.clock's, never the panel's time.
type revival struct {
	since     time.Time // the first failure
	next      time.Time // no try before it (the zero time: at the next pass)
	alive     time.Time // healthy since; zero while it is down
	slow      int       // tries made after reviveQuick
	toldDown  bool      // engine_failed was sent
	toldAlive bool      // engine_started was sent after it
}

func (r *revival) tried(now time.Time) {
	if now.Sub(r.since) < reviveQuick {
		return
	}
	r.next = now.Add(revivePauses[min(r.slow, len(revivePauses)-1)])
	r.slow++
}

// seenAlive is called at every pass that finds the inbound healthy; true ends the streak.
func (r *revival) seenAlive(now time.Time) bool {
	if r.alive.IsZero() {
		r.alive = now
	}
	return now.Sub(r.alive) >= reviveCalm
}

// liveState is the run state the engine reports now; ok is false when it holds no such inbound.
func liveState(e engine.Engine, id string) (state plugin.RunState, ok bool) {
	for _, h := range e.Health() {
		if h.InboundID == id {
			return h.State, true
		}
	}
	return 0, false
}

// crashHeld says why the inbound must not be applied now after a crash; "" = it may be.
func (a *Agent) crashHeld(id, specHash string) string {
	a.loadApplyMarkers()
	switch n := a.crashes[id][specHash]; {
	case n >= crashLimit:
		return crashStoppedText
	// A first kill that is not on disk would be the first again after the next one, and so on without a pause.
	case (n > 0 || n == killedAgain || n < 0 && a.uncounted[id] == specHash) && a.clock().Before(a.crashHeldTill):
		return crashHeldText
	}
	return ""
}
