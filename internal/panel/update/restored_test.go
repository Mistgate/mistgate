//go:build !js

package update

import (
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func (e *env) commandCount() int {
	return len(e.fl.sent()) + len(e.fl.rolledBack()) + len(e.fl.osJobs())
}

// restored starts the panel on the database as a restore leaves it; hold false is the database as the backup had it, an ordinary
// restart. It returns how many commands had been sent before that start.
func (e *env) restored(hold bool) int {
	e.t.Helper()
	before := e.commandCount()
	if hold {
		for range 2 { // a second run changes nothing
			if err := e.st.HoldRestoredWork(e.ctx, e.clk.Now()); err != nil {
				e.t.Fatal(err)
			}
		}
	}
	e.restart()
	e.s.recoverOs(e.ctx)
	return before
}

// commands plays three hours of passes and counts what was sent to nodes, from the start of the panel on.
func (e *env) commands(before int) int {
	e.t.Helper()
	for range 180 {
		e.clk.Advance(time.Minute)
		e.s.processScheduledNodeUpdates(e.ctx)
		e.tick()
		e.osTick()
	}
	return e.commandCount() - before
}

// A backup made at any moment of a rollout, an OS update or before a schedule sends nothing to the nodes once it is restored.
// Without the hold every one of these goes on by itself: that is what the second run of each case shows.
func TestRestoredPanelSendsNothingByItself(t *testing.T) {
	osRun := func(e *env) (string, string) {
		a, b := e.osNode("de1"), e.osNode("nl1")
		if _, err := e.s.startOs(e.ctx, []string{a, b}, store.OsModeSecurity, store.OsRebootIfRequired); err != nil {
			e.t.Fatal(err)
		}
		return a, b
	}
	for name, setUp := range map[string]func(e *env){
		"rollout, nothing sent yet": func(e *env) {
			e.startRollout(e.addNode("de1", nodeOpts{}), e.addNode("nl1", nodeOpts{}))
		},
		"rollout, the first node is updating": func(e *env) {
			a := e.addNode("de1", nodeOpts{})
			e.startRollout(a, e.addNode("nl1", nodeOpts{}))
			e.tick()
			e.wantStep(a, store.StepSent, "")
			e.upgrade(a)
			e.commit(a)
		},
		"rollout, the first node is being checked and fails": func(e *env) {
			a := e.addNode("de1", nodeOpts{inbounds: 1})
			e.startRollout(a, e.addNode("nl1", nodeOpts{inbounds: 1}))
			e.hl.set(a, 1, 0, 1)
			e.tick()
			e.upgrade(a)
			e.tick()
			e.wantStep(a, store.StepGating, "")
		},
		"rollout being cancelled, its node is checked and fails": func(e *env) {
			a := e.addNode("de1", nodeOpts{inbounds: 1})
			ro := e.startRollout(a, e.addNode("nl1", nodeOpts{inbounds: 1}))
			e.hl.set(a, 1, 0, 1)
			e.tick()
			e.upgrade(a)
			e.tick()
			if _, err := e.s.cancel(e.ctx, ro.ID); err != nil {
				e.t.Fatal(err)
			}
			e.wantRollout(store.RolloutPaused, pauseCancelWait)
		},
		"schedule for tomorrow": func(e *env) {
			id := e.addNode("de1", nodeOpts{})
			if err := e.st.SetNodeUpdateSchedule(e.ctx, store.NodeUpdateScheduleRow{NodeID: id, ToVersion: "0.2.0-new", ToBuilt: newBuilt,
				ScheduledAt: e.clk.Now().Add(time.Hour).Unix(), CreatedBy: "adm_test", CreatedAt: e.clk.Now()}); err != nil {
				e.t.Fatal(err)
			}
		},
		"OS update, nothing sent yet": func(e *env) { osRun(e) },
		"OS update, the first job is on its node": func(e *env) {
			a, _ := osRun(e)
			e.fl.onOs = e.lostAnswer()
			e.osTick()
			e.wantOsStep(a, store.OsStepSent, "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, hold := range []bool{true, false} {
				e := newEnv(t)
				e.defaultBundle()
				setUp(e)
				if n := e.commands(e.restored(hold)); (n == 0) != hold {
					t.Errorf("held %v: %d commands were sent to the nodes", hold, n)
				}
			}
		})
	}
}

// The owner decides: Resume looks at each node anew, Cancel ends the rollout at once.
func TestRestoredRolloutWaitsForTheOwner(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	a, b := e.addNode("de1", nodeOpts{}), e.addNode("nl1", nodeOpts{})
	ro := e.startRollout(a, b)
	e.tick()
	e.wantStep(a, store.StepSent, "")
	e.restored(true)
	e.wantRollout(store.RolloutPaused, store.PauseRestored)
	e.wantStep(a, store.StepPending, "")
	if e.s.Updating(a) {
		t.Error("the node reads as being updated")
	}
	e.upgrade(a) // it had taken the update after the backup
	if _, err := e.s.resume(e.ctx, ro.ID); err != nil {
		t.Fatal(err)
	}
	e.tick()
	e.tick()
	e.wantStep(a, store.StepSkipped, errUpToDate)
	e.wantStep(b, store.StepSent, "")
	if got := e.fl.sent(); len(got) != 2 || got[1] != b {
		t.Errorf("updates went to %v", got)
	}

	e = newEnv(t)
	e.defaultBundle()
	a = e.addNode("de1", nodeOpts{})
	ro = e.startRollout(a)
	e.tick()
	e.restored(true)
	if _, err := e.s.cancel(e.ctx, ro.ID); err != nil {
		t.Fatal(err)
	}
	e.wantRollout(store.RolloutCancelled, "")
}

func TestRestoredRolloutKeepsItsPauseAndEndsItsCancel(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	a := e.addNode("de1", nodeOpts{})
	ro := e.startRollout(a, e.addNode("nl1", nodeOpts{}))
	e.tick()
	if _, err := e.s.pauseByOwner(e.ctx, ro.ID); err != nil {
		t.Fatal(err)
	}
	e.restored(true)
	e.wantRollout(store.RolloutPaused, pauseOwner)
	e.wantStep(a, store.StepPending, "")

	e = newEnv(t)
	e.defaultBundle()
	a = e.addNode("de1", nodeOpts{})
	ro = e.startRollout(a, e.addNode("nl1", nodeOpts{}))
	e.tick()
	if _, err := e.s.cancel(e.ctx, ro.ID); err != nil {
		t.Fatal(err)
	}
	e.restored(true)
	e.tick()
	e.wantRollout(store.RolloutCancelled, "")
	e.wantStep(a, store.StepFailed, errNoAnswer)
}

func TestRestoredOsUpdateWaitsForTheOwner(t *testing.T) {
	for _, state := range []string{store.OsStepSent, store.OsStepRebooting, store.OsStepGating} {
		e := newEnv(t)
		id := e.osNode("de1")
		if state == store.OsStepSent {
			e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
			e.osTick()
		} else {
			e.reachReboot(id)
		}
		if state == store.OsStepGating {
			e.clk.Advance(3 * time.Minute)
			e.osBoot(id, e.clk.Now().Add(-time.Minute), kernelNew)
			e.osTick()
		}
		e.wantOsStep(id, state, "")
		e.restored(true)
		ro := e.wantOsRollout(store.RolloutPaused, store.PauseRestored)
		if x := e.wantOsStep(id, store.OsStepPending, ""); x.JobID != "" || x.Sends != 0 || !x.AckedAt.IsZero() {
			t.Errorf("%s: the step still holds its job: %+v", state, x)
		}
		if state != store.OsStepSent {
			continue
		}
		if _, err := e.s.resumeOs(e.ctx, ro.ID, false); err != nil {
			t.Fatal(err)
		}
		e.osTick()
		if got := e.fl.osJobs(); len(got) != 2 || got[0].req.JobID == got[1].req.JobID {
			t.Errorf("after the owner's Resume: %+v", got)
		}
	}
	// a cancel that waited for the node, in the old rows too
	for _, old := range []bool{false, true} {
		e := newEnv(t)
		id := e.osNode("de1")
		ro := e.startOs(id, store.OsModeSecurity, store.OsRebootIfRequired)
		e.osTick()
		if _, err := e.s.cancelOs(e.ctx, ro.ID); err != nil {
			t.Fatal(err)
		}
		e.wantOsRollout(store.RolloutPaused, pauseCancelWait)
		if old {
			e.exec(`UPDATE os_rollout SET pause_key = 'owner', pause_params_json = '{"cancel_requested":"true"}'`)
		}
		e.restored(true)
		e.osTick()
		e.wantOsRollout(store.RolloutCancelled, "")
		e.wantOsStep(id, store.OsStepFailed, errNoAnswer)
	}
}

// A run that only reboots has nothing to say that it was done: the node's boot id has to. One that rebooted after the backup is
// left alone, one that did not gets the command.
func TestRestoredRebootIsNotRepeated(t *testing.T) {
	for _, rebooted := range []bool{true, false} {
		e := newEnv(t)
		id := e.osNode("de1")
		ro := e.startOs(id, store.OsModeRebootOnly, store.OsRebootAlways)
		e.osTick()
		e.wantOsStep(id, store.OsStepSent, "")
		e.restored(true)
		if rebooted {
			e.osStatus(id, func(s *agentv1.OsStatus) { s.BootIdHash = "fedcba9876543210" })
		}
		if _, err := e.s.resumeOs(e.ctx, ro.ID, false); err != nil {
			t.Fatal(err)
		}
		e.osTick()
		want, jobs := store.OsStepSent, 2
		if rebooted {
			want, jobs = store.OsStepSkipped, 1
		}
		x := e.osStep(id)
		if got := len(e.fl.osJobs()); x.State != want || got != jobs {
			t.Errorf("rebooted %v: the step is %s after %d commands, want %s after %d", rebooted, x.State, got, want, jobs)
		}
		if x.State == store.OsStepSent && x.Params[store.OsRestoredBoot] != "" {
			t.Error("the old boot id outlives the new command")
		}
	}
}
