package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/update"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

const (
	stRunning = pb.InboundRunState_INBOUND_RUN_STATE_RUNNING
	stFailed  = pb.InboundRunState_INBOUND_RUN_STATE_FAILED
)

// dyingEngine is a fakeEngine whose Apply is counted also when it fails, and heals what had stopped by itself when it works.
type dyingEngine struct {
	*fakeEngine
	tries  map[string]int
	panics map[string]bool
	inside func(plugin.InboundSpec) // runs inside Apply
	half   map[string]bool          // a panic leaves the inbound STARTING, as in the engines that add it before its start
}

func (e *dyingEngine) Health() []plugin.EngineHealth {
	out := e.fakeEngine.Health()
	for i := range out {
		if e.half[out[i].InboundID] {
			out[i].State = plugin.RunStarting
		}
	}
	return out
}

func (e *dyingEngine) Apply(ctx context.Context, spec plugin.InboundSpec, creds []plugin.UserCred) (engine.ApplyReport, error) {
	e.tries[spec.ID]++
	if e.inside != nil {
		e.inside(spec)
	}
	if e.panics[spec.ID] {
		if e.half != nil {
			e.half[spec.ID] = true
		}
		panic("fake apply failure")
	}
	rep, err := e.fakeEngine.Apply(ctx, spec, creds)
	if err == nil {
		delete(e.unhealthy, spec.ID)
	}
	return rep, err
}

// reviveStand runs the agent's passes one by one on a clock of its own: inb_a is the inbound that fails, inb_b its neighbour.
type reviveStand struct {
	*harness
	e        *dyingEngine
	now      time.Time
	inside   func(plugin.InboundSpec) // of the engine of every process
	upMarker *update.Marker           // the update every process finds unconfirmed
	killed   bool                     // the next processes find that the last one was killed
	boot     string                   // the host's boot of the next processes
}

func newReviveStand(t *testing.T) *reviveStand {
	s := &reviveStand{harness: newHarness(t, harnessOpts{noStart: true}), now: time.Unix(1700000000, 0)}
	s.process()
	return s
}

// process starts the agent's process: an empty engine and nothing remembered but the state directory.
func (s *reviveStand) process() {
	s.eng = newFakeEngine("fake")
	s.eng.unhealthy = map[string]bool{}
	s.a = s.newAgent()
	s.e = &dyingEngine{fakeEngine: s.eng, tries: map[string]int{}, panics: map[string]bool{}, inside: s.inside}
	s.a.engines["fake"] = s.e
	s.a.clock = func() time.Time { return s.now }
	s.a.upMarker, s.a.prevKilled, s.a.bootID = s.upMarker, s.killed, s.boot
	s.a.restore(context.Background())
	s.a.warm = true
}

func (s *reviveStand) apply(ds *pb.DesiredState) map[string]*pb.InboundResult {
	s.t.Helper()
	r := s.a.applyDesired(context.Background(), ds)
	if r == nil || r.Error != "" {
		s.t.Fatalf("applyDesired = %+v", r)
	}
	return inboundResults(r.Inbounds)
}

func (s *reviveStand) sweep() map[string]*pb.InboundResult {
	return inboundResults(s.a.reconcile(context.Background(), s.a.snapshotModel(), nil))
}

// triesDuring passes every 30 s for d and returns the seconds, from the first pass, at which inb_a was applied.
func (s *reviveStand) triesDuring(d time.Duration, before func()) (at []int) {
	for off := time.Duration(0); off < d; off += 30 * time.Second {
		if before != nil {
			before()
		}
		n := s.e.tries["inb_a"]
		s.sweep()
		if s.e.tries["inb_a"] != n {
			at = append(at, int(off/time.Second))
		}
		s.now = s.now.Add(30 * time.Second)
	}
	return at
}

func (s *reviveStand) events() (out []string) {
	for _, m := range s.a.out.after(0) {
		if e := m.GetEvent(); e != nil && e.InboundId == "inb_a" {
			code := e.Code
			if r := e.Params["reason"]; r != "" {
				code += " " + r
			}
			out = append(out, code)
		}
	}
	return out
}

func TestInboundThatStopsByItselfIsStartedAgain(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
	s.e.unhealthy["inb_a"] = true
	if got := s.sweep()["inb_a"]; got.State != stRunning || got.Error != "" {
		t.Fatalf("after a pass = %v, want running", got)
	}
	s.sweep()
	if s.e.tries["inb_a"] != 2 || s.e.tries["inb_b"] != 1 {
		t.Fatalf("applies = %v, want one more of inb_a only", s.e.tries)
	}
	if got, want := s.events(), []string{"engine_started profile_added", "engine_started recovered"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// Every pass for two minutes, then 1, 2, 4 and 5 minutes between the tries, whatever the failure is.
func TestLastingFailureIsTriedLessAndLessOften(t *testing.T) {
	want := []int{0, 30, 60, 90, 120, 180, 300, 540, 840, 1140, 1440, 1740}
	for _, c := range []struct {
		name string
		fail func(*reviveStand)
	}{
		{"stopped by itself", func(s *reviveStand) {
			s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
			s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
		}},
		{"never started", func(s *reviveStand) {
			s.e.applyErr["inb_a"] = errors.New("port is busy")
			s.a.setModel(mustMerge(s.t, fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0))))
		}},
		{"panics", func(s *reviveStand) {
			s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
			s.e.unhealthy["inb_a"], s.e.panics["inb_a"] = true, true
		}},
		{"panics half way", func(s *reviveStand) {
			s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
			s.e.unhealthy["inb_a"], s.e.panics["inb_a"], s.e.half = true, true, map[string]bool{}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newReviveStand(t)
			c.fail(s)
			before := len(s.events())
			if got := s.triesDuring(30*time.Minute, nil); !slices.Equal(got, want) {
				t.Fatalf("tries at %v s, want %v", got, want)
			}
			if got := s.sweep()["inb_a"]; got.State != stFailed || got.Error == "" {
				t.Fatalf("result during a pause = %v, want failed with its reason", got)
			}
			if got := s.events()[before:]; !slices.Equal(got, []string{"engine_failed"}) {
				t.Fatalf("events = %v, want one engine_failed", got)
			}
			if s.e.tries["inb_b"] != 1 {
				t.Fatalf("the neighbour was applied %d times", s.e.tries["inb_b"])
			}
		})
	}
}

func mustMerge(t *testing.T, ds *pb.DesiredState) *model {
	t.Helper()
	m, err := merge(newModel(), ds, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An inbound that dies soon after every start gets the pauses too, and one event for the whole time.
func TestInboundThatKeepsDyingIsPacedAndToldOnce(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	got := s.triesDuring(time.Hour, func() { s.e.unhealthy["inb_a"] = true })
	if len(got) != 18 { // eight up to 540 s, then one in five minutes
		t.Fatalf("%d tries in an hour at %v, want 18", len(got), got)
	}
	if got, want := s.events(), []string{"engine_started profile_added", "engine_started recovered"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestTenHealthyMinutesEndTheStreak(t *testing.T) {
	for _, c := range []struct {
		healthy time.Duration
		want    []int
	}{
		{9 * time.Minute, []int{0, 60}},
		{11 * time.Minute, []int{0, 30, 60, 90, 120}},
	} {
		s := newReviveStand(t)
		s.apply(fullState(1, inb("inb_a", 0, 0)))
		s.e.unhealthy["inb_a"] = true
		s.sweep()
		if got := s.triesDuring(c.healthy, nil); got != nil {
			t.Fatalf("a healthy inbound was applied at %v", got)
		}
		s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
		if got := s.triesDuring(150*time.Second, nil); !slices.Equal(got, c.want) {
			t.Fatalf("after %v of health: tries at %v, want %v", c.healthy, got, c.want)
		}
	}
}

// What the panel or an admin changes does not wait for the end of a pause.
func TestPauseHoldsBackNoChange(t *testing.T) {
	withCred := inb("inb_a", 0, 0, cred("c1"), cred("c2"))
	otherSpec := inb("inb_a", 0, 0, cred("c1"))
	otherSpec.Spec.Listen.Port = 444
	neighbour := inb("inb_b", 0, 0)
	neighbour.Spec.Listen.Port = 445
	delta := func(in *pb.InboundState) *pb.DesiredState {
		return &pb.DesiredState{Revision: 2, BaseRevision: 1, Inbounds: []*pb.InboundState{in}}
	}
	for name, act := range map[string]func(*reviveStand){
		"credentials":     func(s *reviveStand) { s.apply(delta(withCred)) },
		"spec":            func(s *reviveStand) { s.apply(delta(otherSpec)) },
		"another inbound": func(s *reviveStand) { s.apply(delta(neighbour)) },
		"restart command": func(s *reviveStand) {
			s.a.restartInbound(context.Background(), &pb.RestartInbound{InboundId: "inb_a"})
		},
		"applied anew by the agent": func(s *reviveStand) { delete(s.a.held, "inb_a"); s.sweep() },
	} {
		t.Run(name, func(t *testing.T) {
			s := newReviveStand(t)
			s.apply(fullState(1, inb("inb_a", 0, 0, cred("c1")), inb("inb_b", 0, 0)))
			s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
			s.triesDuring(15*time.Minute, nil)
			n := s.e.tries["inb_a"]
			s.sweep()
			if s.e.tries["inb_a"] != n {
				t.Fatal("no pause to test")
			}
			act(s)
			if got := s.e.tries["inb_a"]; got != n+1 {
				t.Fatalf("%d tries after the change, want one", got-n)
			}
			if name == "spec" || name == "restart command" { // a streak of its own, from the quick tries
				if got := s.triesDuring(90*time.Second, nil); !slices.Equal(got, []int{0, 30, 60}) {
					t.Fatalf("tries after a new start at %v", got)
				}
			}
		})
	}
}

// A running inbound that refused a change of its people (one of them lost the access) is asked again at every pass, and a new reason is told.
func TestRefusedChangeOfARunningInboundDoesNotWait(t *testing.T) {
	for name, refuse := range map[string]func(*reviveStand){
		"error": func(s *reviveStand) { s.e.applyErr["inb_a"] = errors.New("live update failed") },
		"panic": func(s *reviveStand) { s.e.panics["inb_a"] = true },
	} {
		t.Run(name, func(t *testing.T) {
			s := newReviveStand(t)
			s.apply(fullState(1, inb("inb_a", 0, 0, cred("c1"), cred("c2"))))
			refuse(s)
			s.apply(&pb.DesiredState{Revision: 2, BaseRevision: 1, Inbounds: []*pb.InboundState{inb("inb_a", 0, 0, cred("c1"))}})
			if got := s.triesDuring(20*time.Minute, nil); len(got) != 40 {
				t.Fatalf("%d tries in 40 passes: %v", len(got), got)
			}
			delete(s.e.panics, "inb_a")
			s.e.applyErr["inb_a"] = errors.New("another reason")
			s.sweep() // it runs, so this is no streak of failures, which is told once: every new reason is
			if got, want := s.events(), []string{"engine_started profile_added", "engine_failed", "engine_failed"}; !slices.Equal(got, want) {
				t.Fatalf("events = %v, want %v", got, want)
			}
		})
	}
}

// Ten minutes in a row: a failure between two shorter healthy times does not end the streak.
func TestHealthyTimeStartsAnewAfterAFailure(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	for range 2 {
		s.e.unhealthy["inb_a"] = true
		if got := s.triesDuring(6*time.Minute, nil); !slices.Equal(got, []int{0}) {
			t.Fatalf("tries at %v, want one", got)
		}
	}
	s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
	if got := s.triesDuring(150*time.Second, nil); !slices.Equal(got, []int{0, 120}) {
		t.Fatalf("tries at %v, want the pauses of the same streak", got)
	}
}

// It fails in a pause and comes back by itself before the next try: that failure was seen too.
func TestHealthyTimeStartsAnewAfterAFailureInAPause(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
	s.triesDuring(545*time.Second, nil) // the last try at 540 s, the next one five minutes later
	delete(s.e.applyErr, "inb_a")
	live := s.a.revivals["inb_a"]
	delete(s.e.unhealthy, "inb_a")
	s.a.held["inb_a"].res.State, s.a.held["inb_a"].res.Error = stRunning, "" // back by itself
	s.sweep()
	if live.alive.IsZero() {
		t.Fatal("the healthy time did not start")
	}
	s.e.unhealthy["inb_a"] = true
	s.sweep()
	if !live.alive.IsZero() {
		t.Fatal("a failure in a pause did not end the healthy time")
	}
}

// Said to be back, then its starts change nothing: the last word is that it is down.
func TestFailureAfterARecoveryIsTold(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.e.unhealthy["inb_a"], s.e.applyErr["inb_a"] = true, errors.New("port is busy")
	s.sweep()
	delete(s.e.applyErr, "inb_a")
	s.sweep()
	s.a.engines["fake"] = s.eng // its Apply heals nothing
	s.eng.unhealthy["inb_a"] = true
	s.triesDuring(time.Hour, nil)
	if got, want := s.events(), []string{"engine_started profile_added", "engine_failed", "engine_started recovered", "engine_failed"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

// An engine that takes the start and goes on saying FAILED is told as a failure, not as a recovery.
func TestStartThatChangesNothingIsAFailure(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.a.engines["fake"] = s.eng // its Apply heals nothing
	s.eng.unhealthy["inb_a"] = true
	s.triesDuring(time.Hour, nil)
	if got, want := s.events(), []string{"engine_started profile_added", "engine_failed"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestInboundStoppedOnPurposeIsNotRevived(t *testing.T) {
	for name, stop := range map[string]func(a *Agent, in *inbound){
		"disabled":    func(_ *Agent, in *inbound) { in.spec.Enabled = false },
		"blocked":     func(a *Agent, _ *inbound) { a.blocked = map[string]string{"inb_a": "no WARP"} },
		"no name":     func(a *Agent, _ *inbound) { a.noRun = map[string]string{"inb_a": "the name is taken"} },
		"parse error": func(_ *Agent, in *inbound) { in.parseErr = "bad listen" },
		"apply error": func(_ *Agent, in *inbound) { in.applyErr = "engine panic" },
	} {
		t.Run(name, func(t *testing.T) {
			s := newReviveStand(t)
			s.apply(fullState(1, inb("inb_a", 0, 0)))
			in := s.a.snapshotModel().inbounds["inb_a"]
			stop(s.a, in)
			s.a.applyInbound(context.Background(), in, s.now, false) // a disabled one is handed to the engine once
			s.e.unhealthy["inb_a"] = true
			n := s.e.tries["inb_a"]
			for range 40 {
				s.a.applyInbound(context.Background(), in, s.now, false)
				s.now = s.now.Add(30 * time.Second)
			}
			if s.e.tries["inb_a"] != n || len(s.a.revivals) != 0 {
				t.Fatalf("applied %d times more, streaks %v", s.e.tries["inb_a"]-n, s.a.revivals)
			}
		})
	}
}

// crash ends the process as a crash inside Apply of inb_a does, and starts the next one.
func (s *reviveStand) crash() {
	s.t.Helper()
	spec := s.a.snapshotModel().inbounds["inb_a"].spec
	s.a.beginApplyMarker("inb_a", statehash.Spec(spec))
	s.process()
}

func (s *reviveStand) want(res *pb.InboundResult, state pb.InboundRunState, text string) {
	s.t.Helper()
	if res == nil || res.State != state || res.Error != text {
		s.t.Fatalf("result = %v, want %v %q", res, state, text)
	}
}

func (s *reviveStand) noMarkFile() {
	s.t.Helper()
	for _, name := range []string{fileApplyMark, fileCrashes} {
		if _, err := os.Stat(filepath.Join(s.dir, name)); !errors.Is(err, os.ErrNotExist) {
			s.t.Fatalf("%s is still there: %v", name, err)
		}
	}
}

func TestOneCrashInApplyHoldsTheInboundForFiveMinutes(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
	s.noMarkFile()
	s.crash()
	s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
	s.want(s.a.held["inb_b"].res, stRunning, "")
	// neither a pass nor the panel's push of the same spec ends the hold, with other people in it or not
	s.want(s.apply(&pb.DesiredState{Revision: 2, BaseRevision: 1, Inbounds: []*pb.InboundState{inb("inb_a", 0, 0, cred("c1"))}})["inb_a"], stFailed, crashHeldText)
	if got := s.triesDuring(crashHold, nil); got != nil {
		t.Fatalf("applied during the hold at %v", got)
	}
	s.want(s.sweep()["inb_a"], stRunning, "")
	s.noMarkFile()
	if got, want := s.events(), []string{"engine_failed", "engine_started recovered"}; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	s.crash() // the apply that worked ended the count
	s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
}

func TestSecondCrashInARowStopsTheInbound(t *testing.T) {
	changed := inb("inb_a", 0, 0)
	changed.Spec.Listen.Port = 444
	for name, start := range map[string]func(*reviveStand){
		"new spec": func(s *reviveStand) { s.apply(fullState(3, changed)) },
		"restart command": func(s *reviveStand) {
			s.a.restartInbound(context.Background(), &pb.RestartInbound{InboundId: "inb_a"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReviveStand(t)
			s.apply(fullState(1, inb("inb_a", 0, 0)))
			s.crash()
			s.now = s.now.Add(crashHold)
			s.crash()
			s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
			if got := s.triesDuring(time.Hour, nil); got != nil {
				t.Fatalf("applied by the passes at %v", got)
			}
			s.process() // a normal restart does not lift it, nor does the panel's full state
			s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
			s.want(s.apply(fullState(2, inb("inb_a", 0, 0, cred("c1"))))["inb_a"], stFailed, crashStoppedText)
			start(s)
			s.want(s.sweep()["inb_a"], stRunning, "")
		})
	}
}

func TestRestartCommandDoesNotWaitAfterACrash(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.crash()
	if r := s.a.restartInbound(context.Background(), &pb.RestartInbound{InboundId: "inb_a"}); !r.Ok {
		t.Fatalf("restart right after a crash = %v", r)
	}
}

// Only a crash counts: not an apply that failed or panicked, and not a normal restart of the process.
func TestFailedApplyIsNotACrash(t *testing.T) {
	s := newReviveStand(t)
	s.e.applyErr["inb_a"] = errors.New("port is busy")
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.noMarkFile()
	delete(s.e.applyErr, "inb_a")
	s.e.panics["inb_a"] = true
	s.want(s.sweep()["inb_a"], stFailed, "engine panic: fake apply failure")
	s.noMarkFile()
	s.process()
	s.want(s.a.held["inb_a"].res, stRunning, "")

	s.crash()
	s.now = s.now.Add(crashHold)
	s.e.applyErr["inb_a"] = errors.New("port is busy")
	s.want(s.sweep()["inb_a"], stFailed, "port is busy")
	s.process() // one crash, one failed apply, one normal restart: still one crash, and the wait starts anew
	s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
	s.now = s.now.Add(crashHold)
	s.want(s.sweep()["inb_a"], stRunning, "")
	s.noMarkFile()
}

// The mark is on disk while the engine is inside Apply: that is all a crash leaves behind.
func TestApplyIsMarkedOnDiskWhileItRuns(t *testing.T) {
	s := newReviveStand(t)
	marked := ""
	s.e.inside = func(plugin.InboundSpec) {
		file, err := loadApplyMarks(s.dir, fileApplyMark)
		if err != nil {
			t.Error(err)
		}
		marked = file.Inbounds["inb_a"]
	}
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	if want := statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec); marked != want {
		t.Fatalf("on disk inside Apply: %q, want %q", marked, want)
	}
	s.noMarkFile()
}

// A crash on a new spec: the saved state still holds the old one, which starts and works. That must not clear the count of the
// new one, or the panel's next push would take the node down again, for ever.
func TestCrashOnANewSpecIsCountedAcrossTheOldOne(t *testing.T) {
	changed := inb("inb_a", 0, 0)
	changed.Spec.Listen.Port = 444
	push := &pb.DesiredState{Revision: 2, BaseRevision: 1, Inbounds: []*pb.InboundState{changed}}
	hash := statehash.Spec(mustMerge(t, fullState(1, changed)).inbounds["inb_a"].spec)
	for crashes, text := range map[int]string{1: crashHeldText, 2: crashStoppedText} {
		s := newReviveStand(t)
		s.apply(fullState(1, inb("inb_a", 0, 0)))
		for range crashes {
			s.a.beginApplyMarker("inb_a", hash)
			s.process()
			s.want(s.a.held["inb_a"].res, stRunning, "") // the old spec
		}
		s.want(s.apply(push)["inb_a"], stFailed, text)
		if s.eng.has("inb_a") {
			t.Fatal("the old spec still runs under a result that says failed")
		}
		if got := s.triesDuring(crashHold, nil); got != nil {
			t.Fatalf("applied during the hold at %v", got)
		}
		if crashes == 1 {
			s.want(s.sweep()["inb_a"], stRunning, "")
			s.noMarkFile()
		}
	}
}

// A crash belongs to the agent that crashed: another version, newer or older, starts with no count. An agent before the
// count wrote no version.
func TestAnotherAgentVersionForgetsTheCrashes(t *testing.T) {
	version := "1.0.0"
	s := newReviveStand(t)
	s.cfgMut = func(c *Config) { c.Version = version }
	s.process()
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	hash := statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec)
	for _, next := range []string{"1.0.1", "1.0.0"} { // an update, then the way back
		s.crash()
		s.now = s.now.Add(crashHold)
		s.crash()
		s.process()
		s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
		version = next
		s.process()
		s.want(s.a.held["inb_a"].res, stRunning, "")
		s.noMarkFile()
	}
	s.a.beginApplyMarker("inb_a", hash)
	version = "1.0.2"
	s.process()
	s.want(s.a.held["inb_a"].res, stRunning, "")
	if err := os.WriteFile(filepath.Join(s.dir, fileApplyMark), []byte(`{"inbounds":{"inb_a":"`+hash+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.process()
	s.want(s.a.held["inb_a"].res, stRunning, "")
	s.noMarkFile()
}

// The state cannot be written (a full disk): a restart would bring the removed inbound back, so its count goes with the late save.
func TestRemovalWrittenLaterClearsTheCrashes(t *testing.T) {
	s := newReviveStand(t)
	b := inb("inb_b", 0, 0)
	s.apply(fullState(1, inb("inb_a", 0, 0), b))
	s.crash()
	s.now = s.now.Add(crashHold)
	s.crash()
	path := filepath.Join(s.dir, fileState)
	if err := errors.Join(os.Remove(path), os.MkdirAll(filepath.Join(path, "x"), 0o700)); err != nil { // nothing can replace it
		t.Fatal(err)
	}
	s.apply(fullState(2, b))
	if file, err := loadApplyMarks(s.dir, fileCrashes); !s.a.stateNeedsPersist() || len(file.Crashes) != 1 {
		t.Fatalf("unsaved %v, counts %+v, %v", s.a.stateNeedsPersist(), file, err)
	}
	s.want(s.apply(fullState(3, inb("inb_a", 0, 0), b))["inb_a"], stFailed, crashStoppedText)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	s.a.persistModel(nil, true) // the next pass; the inbound is back, so nothing was removed
	s.want(s.sweep()["inb_a"], stFailed, crashStoppedText)

	if err := errors.Join(os.Remove(path), os.MkdirAll(filepath.Join(path, "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	s.apply(fullState(4, b))
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	s.a.persistModel(nil, true)
	s.noMarkFile()
	s.want(s.apply(fullState(5, inb("inb_a", 0, 0), b))["inb_a"], stRunning, "")
}

// A new inbound whose first Apply crashed is not in the saved state. Neither a save of that state nor a change of a neighbour
// may take its count for that of a removed one.
func TestCrashOfAnInboundThatWasNeverSaved(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_b", 0, 0)))
	a := inb("inb_a", 0, 0)
	hash := statehash.Spec(mustMerge(t, fullState(1, a)).inbounds["inb_a"].spec)
	push := func(base uint64, in *pb.InboundState) map[string]*pb.InboundResult {
		return s.apply(&pb.DesiredState{Revision: base + 1, BaseRevision: base, Inbounds: []*pb.InboundState{in}})
	}
	for range crashLimit {
		s.a.beginApplyMarker("inb_a", hash)
		s.process()
		s.a.persistModel(s.a.snapshotModel(), false)
	}
	push(1, inb("inb_b", 0, 0, cred("c1")))
	s.want(push(2, a)["inb_a"], stFailed, crashStoppedText)
}

// fullDisk: nothing can be written, a file can still be removed.
func (s *reviveStand) fullDisk(full bool) {
	for _, name := range []string{fileApplyMark, fileCrashes} {
		path := filepath.Join(s.dir, name+".tmp")
		err := os.RemoveAll(path)
		if full {
			err = os.MkdirAll(path, 0o700)
		}
		if err != nil {
			s.t.Error(err)
		}
	}
}

// On a full disk nothing is written, but a mark still goes: no crash is made up, and no count is lost.
func TestFullDiskMakesUpNoCrashAndLosesNoCount(t *testing.T) {
	for _, from := range []string{"before Apply", "inside Apply"} {
		t.Run(from, func(t *testing.T) {
			s := newReviveStand(t)
			b := inb("inb_b", 0, 0)
			s.apply(fullState(1, inb("inb_a", 0, 0), b))
			s.crash()
			s.now = s.now.Add(crashHold)
			s.crash()
			if s.e.inside = func(plugin.InboundSpec) { s.fullDisk(true) }; from == "before Apply" {
				s.fullDisk(true)
			}
			delete(s.a.held, "inb_b")
			s.want(s.sweep()["inb_b"], stRunning, "")
			s.fullDisk(false)
			s.process()
			s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
			s.want(s.a.held["inb_b"].res, stRunning, "")
		})
	}
}

// The disk is full when the agent starts after a crash: the mark is all that is known of it, and the Apply of a neighbour must
// leave it there until it is counted, once.
func TestCrashThatCannotBeCountedYetIsNotLost(t *testing.T) {
	for _, then := range []string{"restart", "pass", "success"} {
		t.Run(then, func(t *testing.T) {
			s := newReviveStand(t)
			s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
			s.a.beginApplyMarker("inb_a", statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec))
			s.fullDisk(true)
			s.process()
			s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
			s.want(s.a.held["inb_b"].res, stRunning, "")
			switch then {
			case "pass":
				s.fullDisk(false)
				s.a.handle(context.Background(), job{sweep: true})
				if file, err := loadApplyMarks(s.dir, fileCrashes); err != nil || len(file.Crashes["inb_a"]) != 1 {
					t.Fatalf("the pass did not write the count: %+v, %v", file, err)
				}
			case "success":
				s.now = s.now.Add(crashHold)
				s.want(s.sweep()["inb_a"], stRunning, "")
			}
			s.fullDisk(false)
			s.process()
			if then == "success" {
				s.want(s.a.held["inb_a"].res, stRunning, "")
				s.noMarkFile()
				return
			}
			s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
			s.process()
			s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
		})
	}
}

// The process stops after the counts were written and before the mark was removed: the mark is in the counts already.
func TestStopBetweenTheTwoWritesCountsNothingTwice(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0), inb("inb_b", 0, 0)))
	path, mark := filepath.Join(s.dir, fileApplyMark), []byte(nil)
	read := func() {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
		}
		mark = b
	}
	again := func() { // the last mark is still there
		if err := os.WriteFile(path, mark, 0o600); err != nil {
			t.Fatal(err)
		}
		s.process()
	}
	for _, id := range []string{"inb_b", "inb_a"} {
		s.a.beginApplyMarker(id, statehash.Spec(s.a.snapshotModel().inbounds[id].spec))
		read()
		s.process()
		again()
		s.want(s.a.held[id].res, stFailed, crashHeldText)
	}
	s.now = s.now.Add(crashHold)
	s.e.applyErr["inb_b"] = errors.New("port is busy") // its count keeps the file
	s.e.inside = func(spec plugin.InboundSpec) {
		if spec.ID == "inb_a" {
			read()
		}
	}
	s.want(s.sweep()["inb_a"], stRunning, "")
	again()
	s.want(s.a.held["inb_a"].res, stRunning, "")
	s.want(s.a.held["inb_b"].res, stFailed, crashHeldText)
}

// An agent from before the counts leaves their file alone, so a rollback to it and the same build again would bring them back.
func TestAgentThatDoesNotKnowTheCountsEndsThem(t *testing.T) {
	s := newReviveStand(t)
	s.cfgMut = func(c *Config) { c.Version = "1.0.1" }
	s.process()
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.crash()
	s.now = s.now.Add(crashHold)
	s.crash()
	for _, last := range []string{"1.0.1", "1.0.0"} {
		if err := os.WriteFile(filepath.Join(s.dir, fileLastVersion), []byte(last+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s.a.exitProbe = func(context.Context) exitFacts { return exitFacts{Restarts: -1} }
		s.a.announceStart(context.Background())
		s.process()
		if last == "1.0.1" {
			s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
		}
	}
	s.want(s.a.held["inb_a"].res, stRunning, "")
}

// A kill from outside or a lost host says little about the inbound it was applying: it is tried at once, then with pauses, and
// never given up. A real crash still counts, and a kill does not end its row.
func TestKilledInsideApplyIsNoCrash(t *testing.T) {
	for name, end := range map[string]func(s *reviveStand, killed bool){
		"killed": func(s *reviveStand, killed bool) { s.killed = killed },
		"host lost power": func(s *reviveStand, killed bool) {
			if killed {
				s.boot += "+"
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReviveStand(t)
			s.boot = "boot"
			s.process()
			s.apply(fullState(1, inb("inb_a", 0, 0)))
			end(s, true)
			s.crash()
			s.want(s.a.held["inb_a"].res, stRunning, "")
			s.noMarkFile() // the start that worked ended the row

			hash := statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec)
			again := func() { // the start after the kill does not come to an end either
				s.a.beginApplyMarker("inb_a", hash)
				end(s, true)
				s.process()
			}
			s.a.crashes["inb_a"] = map[string]int{hash: killedOnce}
			s.a.saveCrashes()
			for range 5 {
				again()
				s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
				s.now = s.now.Add(crashHold)
			}
			// what follows is the inbound's own crash: the first of its row, then a kill between, then the second
			for i, want := range []string{crashHeldText, crashHeldText, crashStoppedText} {
				s.a.beginApplyMarker("inb_a", hash)
				end(s, i == 1)
				s.process()
				s.want(s.a.held["inb_a"].res, stFailed, want)
				s.now = s.now.Add(crashHold)
			}
		})
	}
}

// The whole start of the process: what systemd says of the last run decides about the inbound it left inside Apply, also when
// the host has just booted and while an update is not confirmed.
func TestStartReadsHowTheLastRunEnded(t *testing.T) {
	for _, when := range []string{"later", "just booted", "update"} {
		for signal, kill := range map[string]bool{"KILL": true, "SEGV": false, "": false} {
			t.Run(when+", signal "+signal, func(t *testing.T) {
				s := newReviveStand(t)
				s.apply(fullState(1, inb("inb_a", 0, 0)))
				if err := os.WriteFile(filepath.Join(s.dir, fileLastVersion), []byte(s.a.cfg.Version+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				hash := statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec)
				s.a.beginApplyMarker("inb_a", hash)
				s.a = s.newAgent()
				s.a.exitProbe = func(context.Context) exitFacts { return exitFacts{Restarts: 1, Signal: signal} }
				switch when {
				case "just booted":
					s.a.host = &bootedHost{fakeHost: &fakeHost{}, at: s.a.now().Add(-time.Minute)}
				case "update":
					s.a.upMarker = &update.Marker{FromVersion: "1.0.0", ToVersion: s.a.cfg.Version}
				}
				s.a.announceStart(context.Background())
				s.a.loadApplyMarkers()
				want := 1
				if kill {
					want = killedOnce
				}
				if got := s.a.crashes["inb_a"][hash]; got != want {
					t.Fatalf("the count is %d, want %d", got, want)
				}
			})
		}
	}
}

type bootedHost struct {
	*fakeHost
	at time.Time
}

func (h *bootedHost) Facts(ctx context.Context) hostctl.Facts {
	f := h.fakeHost.Facts(ctx)
	f.Boot = h.at
	return f
}

// The count of a kill cannot be written (a full disk): the next process would take every kill for the first one, so this one waits.
func TestKillThatIsNotOnDiskWaits(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	if err := os.MkdirAll(filepath.Join(s.dir, fileCrashes, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.killed = true
	for range 3 {
		s.a.beginApplyMarker("inb_a", statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec))
		s.process()
		s.want(s.a.held["inb_a"].res, stFailed, crashHeldText)
	}
	if at := s.triesDuring(2*crashHold, nil); len(at) != 1 || at[0] != int(crashHold/time.Second) {
		t.Fatalf("tried after %v s, want once after the wait", at)
	}
}

// A new build waits for nothing until its update is confirmed: held, the inbound would roll the build back.
func TestCrashInAnUnconfirmedUpdateDoesNotHold(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.upMarker = &update.Marker{FromVersion: "1.0.0", ToVersion: "1.0.1"}
	s.crash()
	s.want(s.a.held["inb_a"].res, stRunning, "")
	hash := statehash.Spec(s.a.snapshotModel().inbounds["inb_a"].spec)
	s.a.crashes["inb_a"] = map[string]int{hash: 1}
	s.a.saveCrashes()
	s.a.beginApplyMarker("inb_a", hash) // the second crash in a row: the start after the first one died too
	s.process()
	s.want(s.a.held["inb_a"].res, stFailed, crashStoppedText)
}

// A restart command ends the count also of an inbound that may not run now.
func TestRestartOfABlockedInboundEndsTheCount(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	s.crash()
	in := s.a.snapshotModel().inbounds["inb_a"]
	in.applyErr = "engine panic"
	s.a.applyInbound(context.Background(), in, s.now, true)
	s.noMarkFile()
}

// An admin who tries one crashing spec after another does not make the file grow, and the last one keeps its count. None of these
// pushes gets past its Apply.
func TestCrashFileDoesNotGrow(t *testing.T) {
	s := newReviveStand(t)
	s.apply(fullState(1, inb("inb_a", 0, 0)))
	for i := range uint32(3 * crashSpecs) {
		in := inb("inb_a", 0, 0)
		in.Spec.Listen.Port = 1000 + i
		hash := statehash.Spec(mustMerge(t, fullState(1, in)).inbounds["inb_a"].spec)
		s.a.beginApplyMarker("inb_a", hash) // the push of this spec takes the process down
		s.process()
		file, err := loadApplyMarks(s.dir, fileCrashes)
		if err != nil || len(file.Crashes["inb_a"]) > crashSpecs || file.Crashes["inb_a"][hash] != 1 {
			t.Fatalf("after %d specs: %+v, %v", i+1, file, err)
		}
	}
}
