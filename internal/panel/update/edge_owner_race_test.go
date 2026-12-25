package update

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// On the edge the passes and the owner's calls run in different processes, so the rollout can change between the read and the
// write of either. What the owner is told must be what the rollout is.

// edgeInFlight is an edge rollout of one node with its command sent and overdue: the next pass fails the step and pauses.
func edgeInFlight(t *testing.T) (e *env, node string, pass func()) {
	t.Helper()
	e, f := newEdgeFixture(t, edgeReleaseTag, fakeReleaseOptions{})
	node = edgeNode(e, "de1", 0)
	startEdgeRollout(e, 0, node)
	edgeTick(e)
	e.wantStep(node, store.StepSent, "")
	e.clk.Advance(e.s.cfg.AnswerWait + e.s.cfg.ReconnectWait + time.Second)
	other := e.newEdgeService(f.key, edgeReleaseTag)
	return e, node, func() { other.EdgeTick(e.ctx, e.clk.Now()) }
}

// beforeWrite runs act once between the reads of the owner's call and its write: the name of the actor is asked for there.
func (e *env) beforeWrite(act func()) {
	ran := false
	e.s.cfg.Actor = func(context.Context) string {
		if !ran {
			ran = true
			act()
		}
		return "adm_test"
	}
	e.t.Cleanup(func() {
		if !ran {
			e.t.Error("nothing ran in the middle of the call")
		}
	})
}

func (e *env) setRollout(status, key string) {
	e.exec(`UPDATE update_rollout SET status = ?, pause_key = ?`, status, key)
}

func wantPrecondition(t *testing.T, err error, message string) {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition || ce.Message() != message {
		t.Fatalf("got %v, want %q", err, message)
	}
}

func TestEdgeCancelMeetsAFailure(t *testing.T) {
	t.Run("before the steps are read", func(t *testing.T) {
		e, node, pass := edgeInFlight(t)
		ran := false
		now := e.s.now
		e.s.now = func() time.Time { // the cancel asks the time once it has read the rollout
			if !ran {
				ran = true
				pass()
				e.wantRollout(store.RolloutPaused, pauseGateFailed)
			}
			return now()
		}
		ro, err := e.s.cancel(e.ctx, "")
		if err != nil || !ran || ro.Status != store.RolloutCancelled {
			t.Fatalf("cancel = %s %s, %v (the pass ran: %v)", ro.Status, ro.PauseKey, err, ran)
		}
		e.wantStep(node, store.StepFailed, errNoAnswer)
	})
	t.Run("after the steps are read", func(t *testing.T) {
		e, _, pass := edgeInFlight(t)
		e.beforeWrite(pass)
		ro, err := e.s.cancel(e.ctx, "")
		if err != nil || ro.Status != store.RolloutPaused || ro.PauseKey != pauseCancelWait {
			t.Fatalf("cancel = %s %s, %v", ro.Status, ro.PauseKey, err)
		}
		pass()
		e.wantRollout(store.RolloutCancelled, "")
	})
	t.Run("another owner pauses, the step is on the node", func(t *testing.T) {
		e, node, _ := edgeInFlight(t)
		e.beforeWrite(func() { e.setRollout(store.RolloutPaused, pauseOwner) })
		ro, err := e.s.cancel(e.ctx, "")
		if err != nil || ro.PauseKey != pauseCancelWait {
			t.Fatalf("cancel = %s %s, %v", ro.Status, ro.PauseKey, err)
		}
		e.wantStep(node, store.StepSent, "")
	})
	t.Run("the rollout is over", func(t *testing.T) {
		e, _, _ := edgeInFlight(t)
		e.beforeWrite(func() { e.setRollout(store.RolloutDone, "") })
		_, err := e.s.cancel(e.ctx, "")
		wantPrecondition(t, err, "rollout is not active")
		e.wantRollout(store.RolloutDone, "")
	})
}

func TestEdgePauseMeetsAnotherWriter(t *testing.T) {
	t.Run("a failure pauses first", func(t *testing.T) {
		e, _, pass := edgeInFlight(t)
		e.beforeWrite(pass)
		ro, err := e.s.pauseByOwner(e.ctx, "")
		if err != nil || ro.Status != store.RolloutPaused || ro.PauseKey != pauseGateFailed {
			t.Fatalf("pause = %s %s, %v", ro.Status, ro.PauseKey, err)
		}
	})
	t.Run("the rollout is over", func(t *testing.T) {
		e, _, _ := edgeInFlight(t)
		e.beforeWrite(func() { e.setRollout(store.RolloutDone, "") })
		_, err := e.s.pauseByOwner(e.ctx, "")
		wantPrecondition(t, err, "rollout is not active")
	})
}

func TestEdgeResumeMeetsAnotherWriter(t *testing.T) {
	for _, tc := range []struct{ name, status, key, want string }{
		{"another owner cancels", store.RolloutPaused, pauseCancelWait, "rollout cancellation is waiting for a node to finish"},
		{"a step fails", store.RolloutPaused, pauseGateFailed, "the active rollout changed; refresh the page and try again"},
		{"the rollout is over", store.RolloutCancelled, "", "rollout is not active"},
		{"another owner resumes", store.RolloutRunning, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _ := edgeInFlight(t)
			e.setRollout(store.RolloutPaused, pauseOwner)
			e.beforeWrite(func() { e.setRollout(tc.status, tc.key) })
			_, err := e.s.resume(e.ctx, "")
			if tc.want != "" {
				wantPrecondition(t, err, tc.want)
			} else if err != nil {
				t.Fatal(err)
			}
			e.wantRollout(tc.status, tc.key)
		})
	}
}

// The pass that ends the last step read the rollout as running: it does not close it over what the owner did meanwhile.
func TestEdgePassThatPassesTheLastStepKeepsTheOwnersWord(t *testing.T) {
	for _, tc := range []struct{ name, key, status, after string }{
		{"paused", pauseOwner, store.RolloutPaused, pauseOwner},
		{"cancelled", pauseCancelWait, store.RolloutCancelled, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newEdgeFixture(t, edgeReleaseTag, fakeReleaseOptions{})
			node := edgeNode(e, "de1", 0)
			startEdgeRollout(e, 0, node)
			edgeTick(e)
			e.upgrade(node)
			edgeTick(e)
			e.wantStep(node, store.StepGating, "")
			e.commit(node)
			e.afterNextLoad(`UPDATE update_rollout SET status = 'paused', pause_key = ?`, tc.key)
			edgeTick(e)
			e.wantStep(node, store.StepPassed, "")
			e.wantRollout(store.RolloutPaused, tc.key)
			edgeTick(e)
			e.wantRollout(tc.status, tc.after)
		})
	}
}
