package store

import (
	"context"
	"math"
	"testing"
	"time"
)

// exerciseNodeResolverState: the report with its state_since, and the hourly counters. It leaves nod_a and nod_b with a
// report each until it retires nod_b.
func exerciseNodeResolverState(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, id := range []string{"nod_a", "nod_b", "nod_gone"} {
		exec(`INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'node.example.com', 'active', 1)`, id, id)
	}
	if err := s.RetireNode(ctx, "nod_gone", time.Now()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 12, 30, 0, 0, time.UTC)
	read := func(view bool) NodeResolverReport {
		t.Helper()
		rows, err := s.NodeLive(ctx, now, "nod_a", view)
		if err != nil || len(rows) != 1 {
			t.Fatalf("NodeLive: %d rows, %v", len(rows), err)
		}
		return rows[0].Resolver
	}
	set := func(at time.Time, report string, since time.Time) {
		t.Helper()
		if unmarked, err := s.SetNodeResolver(ctx, "nod_a", report, at); err != nil || !unmarked {
			t.Fatalf("set: unmarked=%v %v", unmarked, err)
		}
		// no node_live row here: the report does not depend on the link
		if got := read(true); got.JSON != report || !got.ReportedAt.Equal(at) || !got.StateSince.Equal(since) {
			t.Fatalf("report %s at %v: %+v, want since %v", report, at, got, since)
		}
	}
	minute := func(n int) time.Time { return now.Add(time.Duration(n) * time.Minute) }
	set(minute(0), `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_OK","latencyMs":3}`, minute(0))
	set(minute(1), `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_OK","latencyMs":9}`, minute(0))
	set(minute(2), `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_FAILED","errorCode":"probe_timeout"}`, minute(2))
	set(minute(3), `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_FAILED","errorCode":"probe_timeout","latencyMs":1}`, minute(2))
	set(minute(4), `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_FAILED","errorCode":"probe_failed"}`, minute(4))
	set(minute(5), `{"mode":"RESOLVER_MODE_STANDBY","check":"RESOLVER_CHECK_FAILED","errorCode":"probe_failed"}`, minute(5))
	if got := read(false); got.JSON != "" {
		t.Fatalf("without the view: %+v", got)
	}

	exec(`UPDATE node SET resolver_given_unix = 5 WHERE id = 'nod_a'`)
	if unmarked, err := s.SetNodeResolver(ctx, "nod_a", `{}`, now); err != nil || unmarked {
		t.Fatalf("a marked node: unmarked=%v %v", unmarked, err)
	}
	if err := s.DeleteNodeResolver(ctx, "nod_a"); err != nil || read(true).JSON != "" {
		t.Fatalf("delete: %v, %+v", err, read(true))
	}
	for _, id := range []string{"nod_a", "nod_b", "nod_gone"} {
		if _, err := s.SetNodeResolver(ctx, id, `{}`, now); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.NodeResolverReports(ctx); err != nil || len(got) != 2 || got["nod_a"] != `{}` || got["nod_gone"] != "" {
		t.Fatalf("reports: %v, %v", got, err)
	}

	hour := now.Truncate(time.Hour)
	seq := uint64(0)
	count := func(node string, at time.Time, c ResolverCounts) {
		t.Helper()
		seq++
		in := FleetStatsIn{NodeID: node, Instance: "i-" + node, Session: 1, Seq: seq, Now: at, HourStart: at.Truncate(time.Hour).Unix(), Resolver: &c}
		for range 2 { // the second time it is a repeat of the same batch
			if _, err := s.IngestStats(ctx, in); err != nil {
				t.Fatal(err)
			}
		}
	}
	count("nod_a", now.Add(-24*time.Hour), ResolverCounts{Queries: 1000})
	count("nod_a", now.Add(-23*time.Hour), ResolverCounts{Queries: 100, PerMin: 500})
	count("nod_a", now.Add(-time.Minute), ResolverCounts{Queries: 10, CacheHits: 4, Blocked: 3, Fallbacks: 2, Servfail: 1, PerMin: 900})
	count("nod_a", now, ResolverCounts{Queries: 1, CacheHits: 1, Blocked: 1, Fallbacks: 1, Servfail: 1, PerMin: 7})
	count("nod_b", now, ResolverCounts{Queries: math.MaxUint64})
	days, err := s.NodeResolverDays(ctx, "", now)
	if err != nil {
		t.Fatal(err)
	}
	want := ResolverDay{Queries: 111, CacheHits: 5, Blocked: 4, Fallbacks: 3, Servfail: 2, PerMin: 7, CountedAt: now}
	if got := days["nod_a"]; got != want {
		t.Fatalf("day = %+v, want %+v", got, want)
	}
	if got := days["nod_b"].Queries; got != maxResolverCount {
		t.Fatalf("a huge counter = %d", got)
	}
	// an hour later the oldest bucket is out, and one node can be asked for alone
	days, err = s.NodeResolverDays(ctx, "nod_a", hour.Add(time.Hour))
	if err != nil || len(days) != 1 || days["nod_a"].Queries != 11 {
		t.Fatalf("an hour later: %+v, %v", days, err)
	}
	// 48 h are kept: the bucket that touches the cut stays.
	count("nod_a", now.Add(-48*time.Hour), ResolverCounts{Queries: 1})
	count("nod_a", now.Add(-49*time.Hour), ResolverCounts{Queries: 1})
	if n, err := s.PruneNodeResolverHours(ctx, now.Add(-48*time.Hour)); err != nil || n != 1 {
		t.Fatalf("prune removed %d, %v", n, err)
	}
	// a retired node's report goes with it
	if err := s.RetireNode(ctx, "nod_b", now); err != nil {
		t.Fatal(err)
	}
	if got, err := s.NodeResolverReports(ctx); err != nil || len(got) != 1 || got["nod_b"] != "" {
		t.Fatalf("reports after a retire: %v, %v", got, err)
	}
}
