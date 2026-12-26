//go:build !js

package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestIngestStatsHealsAFailedInboundThatStartedAgain(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	f := newFleetBatchFixture(t, s, "heal")
	other := newFleetBatchFixture(t, s, "heal_other")
	failed := f.now
	fail := func(enabled int) {
		t.Helper()
		if _, err := s.W.ExecContext(ctx, `UPDATE inbound SET state = 'failed', last_error = 'bind', enabled = ?, updated_at = ? WHERE id IN (?, ?)`,
			enabled, failed.Unix(), f.inboundID, other.inboundID); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id string) (state, lastError string) {
		t.Helper()
		if err := s.R.QueryRowContext(ctx, `SELECT state, last_error FROM inbound WHERE id = ?`, id).Scan(&state, &lastError); err != nil {
			t.Fatal(err)
		}
		return
	}
	ingest := func(seq uint64, in FleetStatsIn) FleetStatsOut {
		t.Helper()
		in.NodeID, in.Instance, in.Seq, in.Now = f.nodeID, "instance", seq, failed.Add(time.Minute)
		in.HourStart = in.Now.Unix() / 3600 * 3600
		out, err := s.IngestStats(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	started := func(d time.Duration) []FleetRunning {
		return []FleetRunning{{InboundID: f.inboundID, StartedAt: failed.Add(d)}, {InboundID: other.inboundID, StartedAt: failed.Add(d)}}
	}

	// It refused a change and runs as before: started before the failure was written.
	fail(1)
	for seq, d := range []time.Duration{-time.Hour, 0} {
		if out := ingest(uint64(seq+1), FleetStatsIn{Running: started(d)}); out.Healed != nil {
			t.Fatalf("started %v from the failure: healed %v", d, out.Healed)
		}
	}
	if got, _ := state(f.inboundID); got != "failed" {
		t.Fatalf("an inbound started before its failure = %q", got)
	}

	// A repeated batch writes nothing.
	if out := ingest(2, FleetStatsIn{Running: started(time.Second)}); !out.Duplicate || out.Healed != nil {
		t.Fatalf("repeated batch = %+v", out)
	}
	if got, _ := state(f.inboundID); got != "failed" {
		t.Fatalf("after a repeated batch = %q", got)
	}

	fail(0)
	if out := ingest(3, FleetStatsIn{Running: started(time.Second)}); out.Healed != nil {
		t.Fatalf("a switched-off inbound healed: %v", out.Healed)
	}

	// The failure was written between the read of the batch and its write: the statement looks again.
	fail(1)
	heal, err := inboundHealStmt(f.nodeID, failed, []fleetInboundHealWrite{{InboundID: f.inboundID, StartedAt: failed.Unix()}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.batch(ctx, heal); err != nil {
		t.Fatal(err)
	}
	if got, _ := state(f.inboundID); got != "failed" {
		t.Fatalf("a failure newer than the start = %q", got)
	}

	// The certificate of the same batch moves updated_at to the time of the batch: the healing goes first.
	out := ingest(4, FleetStatsIn{Running: started(time.Second),
		Certs: []FleetInboundCert{{InboundID: f.inboundID, Pin: "new-pin", NotAfter: failed.Add(time.Hour)}}})
	if !reflect.DeepEqual(out.Healed, []string{f.inboundID}) {
		t.Fatalf("healed = %v, want the node's own inbound only", out.Healed)
	}
	if got, lastError := state(f.inboundID); got != "active" || lastError != "" {
		t.Fatalf("after healing = %q %q", got, lastError)
	}
	if got, lastError := state(other.inboundID); got != "failed" || lastError != "bind" {
		t.Fatalf("another node's inbound = %q %q", got, lastError)
	}
}

func TestNodeLiveReturnsTheFailingListWithoutTheView(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	f := newFleetBatchFixture(t, s, "failing")
	if _, _, err := s.NodeHello(ctx, f.nodeID, 1, HelloInfo{Instance: "instance"}, f.now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		live string
		want []InboundFailing
	}{
		{`{}`, nil},
		{`{"health":[]}`, nil}, // a projection written before the list existed
		{`{"failing":[{"id":"inb_a","since":10,"detail":"bind"},{"id":"inb_b","since":10,"up":20}]}`,
			[]InboundFailing{{ID: "inb_a", Since: 10, Detail: "bind"}, {ID: "inb_b", Since: 10, Up: 20}}},
	} {
		if _, err := s.W.ExecContext(ctx, `UPDATE node_live SET live_json = ? WHERE node_id = ?`, c.live, f.nodeID); err != nil {
			t.Fatal(err)
		}
		rows, err := s.NodeLive(ctx, f.now, f.nodeID, false)
		if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0].Failing, c.want) || rows[0].LiveJSON != "" {
			t.Errorf("NodeLive(%s) = %+v, %v; want failing %+v", c.live, rows, err, c.want)
		}
	}
}
