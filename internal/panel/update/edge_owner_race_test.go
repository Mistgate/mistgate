package update

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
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

func TestEdgeCancelMeetsAnotherWriter(t *testing.T) {
	t.Run("a step fails", func(t *testing.T) {
		e, node, pass := edgeInFlight(t)
		e.beforeWrite(func() {
			pass()
			e.wantRollout(store.RolloutPaused, pauseGateFailed)
		})
		ro, err := e.s.cancel(e.ctx, "")
		if err != nil || ro.Status != store.RolloutCancelled {
			t.Fatalf("cancel = %s %s, %v", ro.Status, ro.PauseKey, err)
		}
		e.wantStep(node, store.StepFailed, errNoAnswer)
	})
	for _, sent := range []bool{false, true} {
		t.Run(fmt.Sprintf("a node is added, its command sent: %v", sent), func(t *testing.T) {
			e, f := newEdgeFixture(t, edgeReleaseTag, fakeReleaseOptions{})
			first, second := edgeNode(e, "de1", 0), edgeNode(e, "nl1", 1)
			startEdgeRollout(e, 0, first)
			other := e.newEdgeService(f.key, edgeReleaseTag)
			e.beforeWrite(func() {
				if _, err := other.start(e.ctx, []string{second}, 0); err != nil {
					t.Fatal(err)
				}
				if sent {
					e.drop(first) // skipped as offline, so its stage is over
					other.EdgeTick(e.ctx, e.clk.Now())
					other.EdgeTick(e.ctx, e.clk.Now())
					e.wantStep(second, store.StepSent, "")
				}
			})
			ro, err := e.s.cancel(e.ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			if sent {
				e.wantRollout(store.RolloutPaused, pauseCancelWait)
				e.wantStep(second, store.StepSent, "")
				return
			}
			if ro.Status != store.RolloutCancelled {
				t.Fatalf("cancel = %s %s", ro.Status, ro.PauseKey)
			}
			e.wantStep(second, store.StepSkipped, errCancelled)
		})
	}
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
		e, node, _ := edgeInFlight(t)
		e.beforeWrite(func() {
			e.setRollout(store.RolloutDone, "")
			e.exec(`UPDATE update_step SET state = 'pending'`)
		})
		_, err := e.s.cancel(e.ctx, "")
		wantPrecondition(t, err, "rollout is not active")
		e.wantRollout(store.RolloutDone, "")
		e.wantStep(node, store.StepPending, "") // nothing of an ended rollout is touched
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

// The pass has failed the step and has not paused yet: a cancel made right then ends the rollout, and the pass leaves it so.
func TestEdgeCancelBetweenTheFailureAndItsPause(t *testing.T) {
	e, node, pass := edgeInFlight(t)
	e.exec(`CREATE TRIGGER cancel_now AFTER UPDATE ON update_step WHEN NEW.state = 'failed'
		BEGIN UPDATE update_rollout SET status = 'cancelled', finished_at = 1; END`)
	pass()
	e.wantStep(node, store.StepFailed, errNoAnswer)
	e.wantRollout(store.RolloutCancelled, "")
}

func TestEdgeNodeAddedInThePassThatEndsTheRollout(t *testing.T) {
	e, _ := newEdgeFixture(t, edgeReleaseTag, fakeReleaseOptions{})
	first, second := edgeNode(e, "de1", 0), edgeNode(e, "nl1", 1)
	startEdgeRollout(e, 1, first, second)
	e.exec(`UPDATE update_step SET state = 'skipped' WHERE node_id = ?`, second) // not in the rollout yet
	edgeTick(e)
	e.upgrade(first)
	edgeTick(e)
	e.commit(first)
	e.afterNextLoad(`UPDATE update_step SET state = 'pending' WHERE node_id = ?`, second)
	edgeTick(e)
	e.wantStep(first, store.StepPassed, "")
	e.wantRollout(store.RolloutRunning, "")
	edgeTick(e)
	e.wantStep(second, store.StepSent, "")
}

// A manual rollback that the node refuses puts the step back in the queue, also when the owner cancelled while it was asked.
func TestAStepQueuedAgainAfterTheCancelIsCancelled(t *testing.T) {
	e, node, _ := edgeInFlight(t)
	e.exec(`UPDATE update_step SET state = 'pending', request_id = ''`)
	e.fl.onRollback = func(string) (*agentv1.CommandResult, error) {
		if ro, err := e.s.cancel(e.ctx, ""); err != nil || ro.PauseKey != pauseCancelWait {
			t.Errorf("cancel = %s %s, %v", ro.Status, ro.PauseKey, err)
		}
		return &agentv1.CommandResult{Error: "no_previous"}, nil
	}
	if _, err := e.s.rollbackNode(e.ctx, node); err == nil {
		t.Fatal("the node refused, and the rollback answered with success")
	}
	e.wantStep(node, store.StepPending, "")
	edgeTick(e)
	e.wantStep(node, store.StepSkipped, errCancelled)
	e.wantRollout(store.RolloutCancelled, "")
}

// A manual rollback marks the step of an active rollout. When the rollout ends right then, its step is left as it is, and the
// next try finds no rollout.
func TestEdgeManualRollbackMeetsTheEndOfTheRollout(t *testing.T) {
	e, node, _ := edgeInFlight(t)
	e.exec(`UPDATE update_step SET state = 'passed'`)
	now := e.s.now
	e.s.now = func() time.Time { // asked for between the read of the step and its write
		e.setRollout(store.RolloutDone, "")
		return now()
	}
	_, err := e.s.rollbackNode(e.ctx, node)
	wantPrecondition(t, err, "the update step changed; retry the rollback")
	e.wantStep(node, store.StepPassed, "")
}
