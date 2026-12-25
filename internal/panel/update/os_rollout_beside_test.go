package update

import (
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// An OS update and an agent update beside each other: a job on a node holds the other kind whatever the state of its rollout,
// and a stopped rollout with nothing on any node holds nothing.

const osRunningRefusal = "an OS update of a node is running; wait for it to finish"

func wantRefusal(t *testing.T, what string, err error, want string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition || ce.Message() != want {
		t.Fatalf("%s = %v, want %q", what, err, want)
	}
}

func (e *env) wantOthersHeld(node string) {
	e.t.Helper()
	_, err := e.s.start(e.ctx, []string{node}, 0)
	wantRefusal(e.t, "an agent rollout beside an OS job", err, osRunningRefusal)
	wantRefusal(e.t, "a panel update beside an OS job", e.s.beginPanelUpdate(e.ctx), osRunningRefusal+" before updating the panel")
	e.s.cfg.NodeBundleSource = &countingBundleSource{}
	defer func() { e.s.cfg.NodeBundleSource = nil }()
	if why := e.s.bundleSyncBlock(e.ctx); why != syncBlockOsRollout {
		e.t.Fatalf("the bundle sync beside an OS job: %q", why)
	}
}

func (e *env) wantOthersFree(node string) {
	e.t.Helper()
	if _, err := e.s.start(e.ctx, []string{node}, 0); err != nil {
		e.t.Fatalf("an agent rollout with no OS job on any node: %v", err)
	}
	if _, err := e.s.cancel(e.ctx, ""); err != nil {
		e.t.Fatal(err)
	}
	if err := e.s.beginPanelUpdate(e.ctx); err != nil {
		e.t.Fatalf("a panel update with no OS job on any node: %v", err)
	}
	e.s.finishPanelUpdate()
}

// osStops are the owner's two ways to stop an OS rollout, and what is left of it once its job is over.
var osStops = []struct {
	name        string
	stop        func(e *env) error
	status, key string
}{
	{"paused", func(e *env) error { _, err := e.s.pauseOs(e.ctx, ""); return err }, store.RolloutPaused, pauseOwner},
	{"cancelled", func(e *env) error { _, err := e.s.cancelOs(e.ctx, ""); return err }, store.RolloutCancelled, ""},
}

func TestAStoppedOsRolloutHoldsTheOthersUntilItsJobEnds(t *testing.T) {
	for _, tc := range osStops {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.defaultBundle()
			id, other := e.osNode("de1"), e.addNode("nl1", nodeOpts{})
			e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
			e.osTick()
			if err := tc.stop(e); err != nil {
				t.Fatal(err)
			}
			e.wantOthersHeld(other)
			e.osEvent(id, "os_update_done", map[string]string{"job_id": e.osStep(id).JobID, "reboot": "not_asked"})
			e.osTick()
			e.wantOsStep(id, store.OsStepGating, "")
			e.wantOthersHeld(other) // the node is being checked after the job
			e.hl.set(id, 1, 1, 0)
			e.osTick()
			e.wantOsStep(id, store.OsStepPassed, "")
			e.wantOsRollout(tc.status, tc.key)
			e.wantOthersFree(other)
		})
	}
}

// The node is gone and its job never ends: the panel gives it up in time, and the others are free without the owner.
func TestAnOsJobOfALostNodeDoesNotHoldTheOthersForever(t *testing.T) {
	for _, tc := range osStops {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.defaultBundle()
			id, other := e.osNode("de1"), e.addNode("nl1", nodeOpts{})
			e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
			e.osTick()
			e.osDown(id)
			if err := tc.stop(e); err != nil {
				t.Fatal(err)
			}
			e.clk.Advance(14 * time.Minute)
			e.osTick()
			e.wantOthersHeld(other)
			e.clk.Advance(2 * time.Minute)
			e.osTick()
			e.wantOsStep(id, store.OsStepFailed, osErrNotBack)
			e.wantOthersFree(other)
		})
	}
}

func TestResumeWaitsForTheOtherKindOfUpdate(t *testing.T) {
	const agentsRefusal = "os_blocked: reason=" + blockAgentRollout
	e := newEnv(t)
	e.defaultBundle()
	id, other := e.osNode("de1"), e.addNode("nl1", nodeOpts{})
	resumeOs := func() error { _, err := e.s.resumeOs(e.ctx, "", false); return err }
	resume := func() error { _, err := e.s.resume(e.ctx, ""); return err }
	pause := func() {
		t.Helper()
		if _, err := e.s.pauseByOwner(e.ctx, ""); err != nil {
			t.Fatal(err)
		}
	}
	pauseOs := func() {
		t.Helper()
		if _, err := e.s.pauseOs(e.ctx, ""); err != nil {
			t.Fatal(err)
		}
	}
	e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
	pauseOs()

	if err := e.s.beginPanelUpdate(e.ctx); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "resume an OS update during a panel update", resumeOs(), "os_blocked: reason="+blockPanelBusy)
	e.s.finishPanelUpdate()

	e.startRollout(other)
	wantRefusal(t, "resume an OS update during an agent rollout", resumeOs(), agentsRefusal)
	pause() // nothing was sent: a paused agent rollout holds nothing either
	if err := resumeOs(); err != nil {
		t.Fatalf("resume an OS update beside a paused agent rollout: %v", err)
	}
	wantRefusal(t, "resume an agent rollout during an OS update", resume(), osRunningRefusal)
	e.osTick()
	pauseOs()
	wantRefusal(t, "resume an agent rollout with an OS job on a node", resume(), osRunningRefusal)
	e.osEvent(id, "os_update_failed", map[string]string{"job_id": e.osStep(id).JobID, "code": "install_failed"})
	e.osTick()
	e.wantOsStep(id, store.OsStepFailed, osErrJobFailed)
	if err := resume(); err != nil {
		t.Fatalf("resume an agent rollout after the OS job ended: %v", err)
	}
	e.tick()
	e.wantStep(other, store.StepSent, "")
	pause()
	wantRefusal(t, "resume an OS update with an agent update on a node", resumeOs(), agentsRefusal)
}

// Two clicks at once: one of them wins.
func TestAnOsResumeAndAnAgentStartAtOnce(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	id, other := e.osNode("de1"), e.addNode("nl1", nodeOpts{})
	for range 10 {
		e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
		if _, err := e.s.pauseOs(e.ctx, ""); err != nil {
			t.Fatal(err)
		}
		var osErr, agentErr error
		var wg sync.WaitGroup
		wg.Go(func() { _, osErr = e.s.resumeOs(e.ctx, "", false) })
		wg.Go(func() { _, agentErr = e.s.start(e.ctx, []string{other}, 0) })
		wg.Wait()
		if (osErr == nil) == (agentErr == nil) {
			t.Fatalf("the OS update resumed: %v, the agent rollout started: %v; want exactly one", osErr, agentErr)
		}
		if agentErr == nil {
			if _, err := e.s.cancel(e.ctx, ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.s.cancelOs(e.ctx, ""); err != nil {
			t.Fatal(err)
		}
	}
}

// The resume of an OS update waits for the step of a stopped agent rollout, so that step must end by itself too: with its node
// silent, gone or retired, and after a panel restart. Otherwise the two rollouts would hold each other.
func TestAStoppedAgentStepAlwaysEndsAndFreesTheOsUpdate(t *testing.T) {
	stops := map[string]func(e *env) error{
		"paused":    func(e *env) error { _, err := e.s.pauseByOwner(e.ctx, ""); return err },
		"cancelled": func(e *env) error { _, err := e.s.cancel(e.ctx, ""); return err },
	}
	for stopName, stop := range stops {
		for _, state := range []string{store.StepSent, store.StepGating} {
			for _, after := range []string{"the node stays and says nothing", "the node is gone", "the panel restarts", "the node is retired"} {
				t.Run(stopName+", "+state+", "+after, func(t *testing.T) {
					e := newEnv(t)
					e.defaultBundle()
					id, other := e.osNode("de1"), e.addNode("nl1", nodeOpts{})
					e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
					if _, err := e.s.pauseOs(e.ctx, ""); err != nil {
						t.Fatal(err)
					}
					e.startRollout(other)
					e.tick()
					if state == store.StepGating {
						e.upgrade(other)
						e.tick()
					}
					e.wantStep(other, state, "")
					if err := stop(e); err != nil {
						t.Fatal(err)
					}
					if after != "the node stays and says nothing" {
						e.drop(other)
					}
					switch after {
					case "the panel restarts":
						e.restart()
						e.s.recoverOs(e.ctx)
					case "the node is retired":
						e.exec(`UPDATE node SET state = 'retired' WHERE id = ?`, other)
					}
					_, err := e.s.resumeOs(e.ctx, "", false)
					wantRefusal(t, "the resume with an agent update on a node", err, "os_blocked: reason="+blockAgentRollout)
					e.clk.Advance(e.s.cfg.AnswerWait + e.s.cfg.ReconnectWait + e.s.cfg.GateWait)
					e.tick()
					if x := e.step(other); !x.Decided() {
						t.Fatalf("the step is still %s", x.State)
					}
					if _, err := e.s.resumeOs(e.ctx, "", false); err != nil {
						t.Fatalf("the OS update is still held: %v", err)
					}
				})
			}
		}
	}
}
