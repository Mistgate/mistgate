//go:build !js

package tasks

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	tasksv1 "github.com/mistgate/mistgate/gen/mistgate/tasks/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A read that fails at the end of a run leaves the task scheduled.
func TestTaskKeepsItsScheduleWhenTheLastReadFails(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	resp, err := rpc{f.svc}.CreateTask(f.as(f.owner), connect.NewRequest(&tasksv1.CreateTaskRequest{Task: checkInput("Morning check")}))
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.st.ScheduledTask(ctx, resp.Msg.Task.Id)
	if err != nil {
		t.Fatal(err)
	}
	run := store.ScheduledTaskRun{ID: "run_1", TaskID: task.ID, TaskVersion: task.Version, Trigger: "schedule", StartedAt: f.now()}
	if ok, err := f.st.ClaimScheduledTask(ctx, run, "lease_1", f.now(), f.now().Add(time.Hour), time.Time{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	f.st.R.Close() // every read fails from here on, writes work
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	f.svc.wg.Add(1)
	f.svc.execute(runCtx, task, run, "lease_1", nil, &activeRun{cancel: cancel})
	var next int64
	if err := f.st.W.QueryRow(`SELECT next_run_at FROM scheduled_task WHERE id = ?`, task.ID).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if next <= f.now().Unix() {
		t.Fatalf("next run %d: the task will not run again", next)
	}
}
