//go:build !js

package store

import (
	"context"
	"testing"
)

// node_speed keeps a row for every run (a history), newest first; the rows go with the node; the CHECK constraints refuse a state or a
// trigger the panel does not know; pruning is by time.
func TestNodeSpeedStore(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	for _, id := range []string{"nod_sp_a", "nod_sp_b"} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.7', 'active', 1)`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	row := func(node string, at int64, state string) NodeSpeedRow {
		r := NodeSpeedRow{NodeID: node, AtUnix: at, StartedUnix: at - 20, Trigger: "schedule", State: state, TargetID: "nod_ru", TargetName: "msk1"}
		if state == "done" {
			r.DownKbit, r.UpKbit, r.PingUS, r.JitterUS, r.Bytes = 412_300, 380_000, 38_500, 1_200, 100<<20
		} else {
			r.Error = "timeout"
		}
		return r
	}
	for _, r := range []NodeSpeedRow{row("nod_sp_a", 100, "done"), row("nod_sp_a", 200, "done"), row("nod_sp_a", 300, "error"), row("nod_sp_b", 250, "done")} {
		if err := st.AddNodeSpeed(ctx, r); err != nil {
			t.Fatalf("add %+v: %v", r, err)
		}
	}
	got, err := st.NodeSpeeds(ctx, "nod_sp_a", 0, 10)
	if err != nil || len(got) != 3 || got[0].AtUnix != 300 || got[0].State != "error" || got[0].Error != "timeout" || got[2].AtUnix != 100 {
		t.Fatalf("NodeSpeeds(a) = %+v, %v; want the three runs newest first", got, err)
	}
	if got[1].DownKbit != 412_300 || got[1].PingUS != 38_500 || got[1].TargetName != "msk1" || got[1].Bytes != 100<<20 {
		t.Errorf("the stored figures changed: %+v", got[1])
	}
	if some, _ := st.NodeSpeeds(ctx, "nod_sp_a", 150, 1); len(some) != 1 || some[0].AtUnix != 300 {
		t.Errorf("since 150, limit 1 = %+v, want the run at 300", some)
	}
	if done, err := st.LatestNodeSpeedDone(ctx, "nod_sp_a"); err != nil || done == nil || done.AtUnix != 200 {
		t.Errorf("LatestNodeSpeedDone(a) = %+v, %v; want the run at 200 (the one at 300 failed)", done, err)
	}
	if done, err := st.LatestNodeSpeedDone(ctx, "nod_missing"); err != nil || done != nil {
		t.Errorf("LatestNodeSpeedDone(missing) = %+v, %v; want nil", done, err)
	}
	if latest, err := st.LatestNodeSpeeds(ctx); err != nil || len(latest) != 2 || latest[0].AtUnix != 300 || latest[1].AtUnix != 250 {
		t.Errorf("LatestNodeSpeeds = %+v, %v; want a at 300 and b at 250", latest, err)
	}

	// a state or a trigger the table does not know, a second run in the same second, a node that is not there
	for name, bad := range map[string]NodeSpeedRow{
		"a state":   {NodeID: "nod_sp_a", AtUnix: 1, Trigger: "schedule", State: "running"},
		"a trigger": {NodeID: "nod_sp_a", AtUnix: 1, Trigger: "cron", State: "done"},
		"a repeat":  row("nod_sp_a", 100, "done"),
		"no node":   row("nod_missing", 1, "done"),
	} {
		if err := st.AddNodeSpeed(ctx, bad); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	if err := st.PruneNodeSpeeds(ctx, 250); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.NodeSpeeds(ctx, "nod_sp_a", 0, 10); len(got) != 1 || got[0].AtUnix != 300 {
		t.Errorf("after pruning before 250 node a has %+v, want the run at 300 only", got)
	}
	if _, err := st.W.ExecContext(ctx, `DELETE FROM node WHERE id = 'nod_sp_a'`); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.NodeSpeeds(ctx, "nod_sp_a", 0, 10); len(got) != 0 {
		t.Errorf("runs of a deleted node stay: %+v", got)
	}
	if got, _ := st.NodeSpeeds(ctx, "nod_sp_b", 0, 10); len(got) != 1 {
		t.Errorf("node b lost its run: %+v", got)
	}
}
