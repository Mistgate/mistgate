//go:build !js

package store

import (
	"context"
	"testing"
)

// node_check keeps one row per node, check and family (an upsert), the rows go with the node, the CHECK constraints refuse a kind or
// a state the panel does not know, and the change journal is read newest first and pruned by time.
func TestNodeCheckStore(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	exec := func(q string, args ...any) error {
		_, err := st.W.ExecContext(ctx, q, args...)
		return err
	}
	for _, id := range []string{"nod_nc_a", "nod_nc_b"} {
		if err := exec(`INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, '203.0.113.7', 'active', 1)`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	row := func(node, kind string, family int64, at int64, state string) NodeCheckRow {
		return NodeCheckRow{NodeID: node, Kind: kind, Family: family, AtUnix: at, StartedUnix: at - 5, Trigger: "schedule", State: state, AddrTag: "0123456789abcdef", ResultJSON: `{}`}
	}

	// the same key is replaced, another family or kind is another row
	for _, r := range []NodeCheckRow{row("nod_nc_a", "ip_region", 4, 100, "done"), row("nod_nc_a", "ip_region", 4, 200, "partial"), row("nod_nc_a", "ip_region", 6, 150, "no_ipv6"),
		row("nod_nc_a", "site_reach", 4, 120, "error"), row("nod_nc_b", "ip_region", 4, 300, "done")} {
		if err := st.PutNodeCheck(ctx, r); err != nil {
			t.Fatalf("put %+v: %v", r, err)
		}
	}
	got, err := st.NodeChecks(ctx, "nod_nc_a")
	if err != nil || len(got) != 3 {
		t.Fatalf("NodeChecks(a) = %+v, %v; want 3 rows", got, err)
	}
	if first := got[0]; first.Kind != "ip_region" || first.Family != 4 || first.AtUnix != 200 || first.State != "partial" || first.StartedUnix != 195 || first.Trigger != "schedule" || first.AddrTag != "0123456789abcdef" {
		t.Errorf("the upsert kept the old row: %+v", first)
	}
	if all, err := st.AllNodeChecks(ctx, "ip_region"); err != nil || len(all) != 3 {
		t.Errorf("AllNodeChecks(ip_region) = %d rows, %v; want 3 (a/4, a/6, b/4)", len(all), err)
	}
	if all, err := st.AllNodeChecks(ctx, "site_reach"); err != nil || len(all) != 1 {
		t.Errorf("AllNodeChecks(site_reach) = %d rows, %v; want 1", len(all), err)
	}

	// a kind, a state, a family or a trigger the table does not know is refused, and nothing is written
	for _, bad := range []NodeCheckRow{row("nod_nc_a", "speed", 4, 1, "done"), row("nod_nc_a", "ip_region", 4, 1, "running"), row("nod_nc_a", "ip_region", 5, 1, "done"),
		{NodeID: "nod_nc_a", Kind: "ip_region", Family: 4, Trigger: "cron", State: "done", ResultJSON: "{}"}, row("nod_missing", "ip_region", 4, 1, "done")} {
		if err := st.PutNodeCheck(ctx, bad); err == nil {
			t.Errorf("PutNodeCheck(%+v) was accepted", bad)
		}
	}
	if got, _ := st.NodeChecks(ctx, "nod_nc_a"); len(got) != 3 {
		t.Errorf("a refused row changed the table: %d rows", len(got))
	}

	// the change journal: newest first, only since the time asked, pruned before a time
	for _, c := range []NodeCheckChange{{"nod_nc_a", "ip_region", 4, 10, "NL", "DE"}, {"nod_nc_a", "ip_region", 4, 30, "DE", "NL"}, {"nod_nc_a", "ip_region", 6, 20, "NL", "FR"}, {"nod_nc_b", "ip_region", 4, 25, "NL", "DE"}} {
		if err := st.AddNodeCheckChange(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	ch, err := st.NodeCheckChanges(ctx, "nod_nc_a", 15)
	if err != nil || len(ch) != 2 || ch[0].AtUnix != 30 || ch[1].AtUnix != 20 || ch[0].NewValue != "NL" || ch[1].Family != 6 {
		t.Fatalf("NodeCheckChanges(a, since 15) = %+v, %v", ch, err)
	}
	if err := st.PruneNodeCheckChanges(ctx, 25); err != nil {
		t.Fatal(err)
	}
	if ch, _ := st.NodeCheckChanges(ctx, "nod_nc_a", 0); len(ch) != 1 || ch[0].AtUnix != 30 {
		t.Errorf("after pruning before 25 node a has %+v, want the change at 30 only", ch)
	}
	if ch, _ := st.NodeCheckChanges(ctx, "nod_nc_b", 0); len(ch) != 1 {
		t.Errorf("node b has %+v, want its change at 25", ch)
	}

	// deleting the node takes its results and its changes
	if err := exec(`DELETE FROM node WHERE id = 'nod_nc_a'`); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.NodeChecks(ctx, "nod_nc_a"); len(got) != 0 {
		t.Errorf("results of a deleted node stay: %+v", got)
	}
	if ch, _ := st.NodeCheckChanges(ctx, "nod_nc_a", 0); len(ch) != 0 {
		t.Errorf("changes of a deleted node stay: %+v", ch)
	}
	if got, _ := st.NodeChecks(ctx, "nod_nc_b"); len(got) != 1 {
		t.Errorf("node b lost its result: %+v", got)
	}
}
