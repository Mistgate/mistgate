package fleet

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	runFailed   = agentv1.InboundRunState_INBOUND_RUN_STATE_FAILED
	runRunning  = agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING
	runStarting = agentv1.InboundRunState_INBOUND_RUN_STATE_STARTING
	runStopped  = agentv1.InboundRunState_INBOUND_RUN_STATE_STOPPED
)

func inboundHealth(id string, state agentv1.InboundRunState, detail string) *agentv1.InboundHealth {
	return &agentv1.InboundHealth{InboundId: id, State: state, Detail: detail}
}

func TestTrackFailing(t *testing.T) {
	start := time.Unix(1_800_000_000, 0).UTC()
	var state SessionState
	at := func(sec int, health ...*agentv1.InboundHealth) {
		trackFailing(&state, health, start.Add(time.Duration(sec)*time.Second))
	}
	entry := func(since, up int) map[string]failingInbound {
		e := failingInbound{Since: start.Unix() + int64(since)}
		if up >= 0 {
			e.Up = start.Unix() + int64(up)
		}
		return map[string]failingInbound{"inb_a": e}
	}
	want := func(what string, m map[string]failingInbound) {
		t.Helper()
		if !reflect.DeepEqual(state.Failing, m) {
			t.Fatalf("%s: %+v, want %+v", what, state.Failing, m)
		}
	}

	at(0, inboundHealth("inb_a", runRunning, "http/3: listen udp :443: bind"), inboundHealth("inb_s", runStarting, ""))
	want("running without HTTP/3 and starting are no failure", nil)
	at(0, inboundHealth("inb_a", runFailed, "bind"))
	want("first failure", entry(0, -1))
	at(10, inboundHealth("inb_a", runStarting, ""))
	want("an attempt", entry(0, -1))
	at(20, inboundHealth("inb_a", runFailed, "bind"))
	want("the next attempt does not restart the count", entry(0, -1))
	at(30, inboundHealth("inb_a", runRunning, ""))
	want("running again", entry(0, 30))
	at(89, inboundHealth("inb_a", runRunning, ""))
	want("59 s of running", entry(0, 30))
	at(90, inboundHealth("inb_a", runRunning, ""))
	want("a minute of running", nil)

	at(100, inboundHealth("inb_a", runFailed, "bind"))
	at(110, inboundHealth("inb_a", runRunning, ""))
	at(130, inboundHealth("inb_a", runFailed, "bind"))
	want("died soon after a start", entry(100, -1))
	at(140, inboundHealth("inb_a", runStopped, "disabled"))
	want("stopped", nil)
	at(150, inboundHealth("inb_a", runFailed, "bind"))
	at(160)
	want("gone from the batch", nil)

	down := store.InboundFailing{Since: start.Unix()}
	if down.Down(start.Add(59*time.Second)) || !down.Down(start.Add(time.Minute)) {
		t.Error("the threshold is a minute")
	}
	if up := (store.InboundFailing{Since: start.Unix(), Up: start.Unix() + 90}); up.Down(start.Add(time.Hour)) {
		t.Error("a running inbound is down")
	}

	var many []*agentv1.InboundHealth
	for i := range maxFailingInbounds + 10 {
		many = append(many, inboundHealth(fmt.Sprintf("inb_%03d", i), runFailed, ""))
	}
	at(200, many...)
	if len(state.Failing) != maxFailingInbounds {
		t.Fatalf("kept %d entries, want %d", len(state.Failing), maxFailingInbounds)
	}
	// An inbound that was kept stays when new ones come first in the batch.
	at(210, append([]*agentv1.InboundHealth{inboundHealth("inb_new", runFailed, "")}, many[:maxFailingInbounds]...)...)
	if _, ok := state.Failing["inb_new"]; ok || len(state.Failing) != maxFailingInbounds {
		t.Fatalf("a full map took a new entry: %d", len(state.Failing))
	}

	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var decoded SessionState
	if err := json.Unmarshal(raw, &decoded); err != nil || !reflect.DeepEqual(decoded.Failing, state.Failing) {
		t.Fatalf("round trip: %v", err)
	}
}

func TestRunningStatsDropsAStartFarAhead(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	running := func(id string, started time.Time) *agentv1.InboundHealth {
		return &agentv1.InboundHealth{InboundId: id, State: runRunning, StartedAtUnix: started.Unix()}
	}
	got := runningStats(&agentv1.StatsBatch{Health: []*agentv1.InboundHealth{
		running("inb_ok", now.Add(maxFuture)), running("inb_ahead", now.Add(maxFuture+time.Second)),
		{InboundId: "inb_unknown", State: runRunning}, {InboundId: "inb_failed", State: runFailed, StartedAtUnix: now.Unix()}, nil,
	}}, now)
	if len(got) != 1 || got[0].InboundID != "inb_ok" {
		t.Fatalf("running = %+v", got)
	}
}

func statsHealthFrame(seq uint64, at time.Time, health ...*agentv1.InboundHealth) *agentv1.ConnectRequest {
	return &agentv1.ConnectRequest{Seq: seq, Message: &agentv1.ConnectRequest_Stats{Stats: &agentv1.StatsBatch{
		IntervalStartUnix: at.Add(-10 * time.Second).Unix(), IntervalEndUnix: at.Unix(), Health: health,
	}}}
}

func TestStatsHealAnInboundAndTellTheRelayEntries(t *testing.T) {
	e, core, ctx, state, now := coreFixture(t, "core-heal")
	ids := e.fixture(state.NodeID)
	state = stepHello(t, core, ctx, state, now, hello("instance-heal", 0, "").GetHello()).State
	e.exec(`INSERT INTO relay (id, inbound_id, via_node_id, network, port, created_at, updated_at) VALUES ('rly_heal', ?, 'nod_b', 'udp', 9000, 1, 1)`, ids.i1)
	e.exec(`UPDATE inbound SET state = 'failed', last_error = 'bind', updated_at = ? WHERE id = ?`, now.Unix(), ids.i1)
	for len(e.f.kick) > 0 {
		<-e.f.kick
	}

	send := func(seq uint64, started time.Time) store.FleetInboundRow {
		t.Helper()
		h := inboundHealth(ids.i1, runRunning, "")
		h.StartedAtUnix = started.Unix()
		at := now.Add(time.Duration(seq) * 10 * time.Second)
		tr, err := coreStep(ctx, core, state, SessionEvent{Kind: EventAgentFrame, At: at, Frame: statsHealthFrame(seq, at, h)})
		if err != nil || tr.Close != nil {
			t.Fatalf("stats = %+v, %v", tr, err)
		}
		state = tr.State
		row, err := e.st.FleetInbound(e.ctx, ids.i1)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	if row := send(1, now.Add(-time.Hour)); row.State != "failed" || len(e.f.kick) != 0 {
		t.Fatalf("a refused change: state %q, kicks %d", row.State, len(e.f.kick))
	}
	if row := send(2, now.Add(5*time.Second)); row.State != "active" || row.LastError != "" || len(e.f.kick) != 1 {
		t.Fatalf("started again: %q %q, kicks %d", row.State, row.LastError, len(e.f.kick))
	}
}

func TestInboundThatStoppedWhileItRanShowsOnTheNode(t *testing.T) {
	e, core, ctx, state, now := coreFixture(t, "core-failing")
	ids := e.fixture(state.NodeID)
	at := now
	e.f.now = func() time.Time { return at }
	e.f.cfg.Now = e.f.now
	state = stepHello(t, core, ctx, state, now, hello("instance-failing", 0, "").GetHello()).State

	e.exec(`UPDATE inbound SET state = 'active', updated_at = ? WHERE node_id = ?`, now.Unix(), state.NodeID)

	const why, h3 = "bind: address already in use", "listen udp :443: bind: address already in use"
	send := func(seq uint64, i1 agentv1.InboundRunState) (failedRow, h3Row *adminv1.Inbound) {
		t.Helper()
		frame := statsHealthFrame(seq, at, inboundHealth(ids.i1, i1, "http/3: "+h3), inboundHealth(ids.i2, runFailed, why))
		frame.GetStats().Host = &agentv1.HostMetrics{} // every batch of an agent has it: it dates the row
		tr, err := coreStep(ctx, core, state, SessionEvent{Kind: EventAgentFrame, At: at, Frame: frame})
		if err != nil || tr.Close != nil {
			t.Fatalf("stats = %+v, %v", tr, err)
		}
		state = tr.State
		r, err := nodeService{e.f}.GetNode(e.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: state.NodeID}))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range r.Msg.Inbounds {
			switch in.Id {
			case ids.i1:
				h3Row = in
			case ids.i2:
				failedRow = in
			}
		}
		if failedRow == nil || h3Row == nil {
			t.Fatalf("inbounds = %+v", r.Msg.Inbounds)
		}
		return failedRow, h3Row
	}

	failedRow, h3Row := send(1, runRunning)
	if failedRow.State == adminv1.InboundState_INBOUND_STATE_FAILED || failedRow.LastError != "" {
		t.Errorf("failed just now: %v %q", failedRow.State, failedRow.LastError)
	}
	if h3Row.Http3Error != h3 || failedRow.Http3Error != "" || h3Row.State == adminv1.InboundState_INBOUND_STATE_FAILED {
		t.Errorf("HTTP/3: %q %q %v", h3Row.Http3Error, failedRow.Http3Error, h3Row.State)
	}
	rows, err := e.f.Live(e.ctx)
	want := []store.InboundFailing{{ID: ids.i2, Since: now.Unix(), Detail: why}}
	if err != nil || len(rows) != 2 {
		t.Fatalf("Live = %+v, %v", rows, err)
	}
	for _, row := range rows {
		if row.NodeID == state.NodeID && !reflect.DeepEqual(row.Failing, want) {
			t.Errorf("failing = %+v, want %+v", row.Failing, want)
		}
	}

	at = now.Add(store.InboundFailingAfter)
	failedRow, h3Row = send(2, runFailed)
	if h3Row.Http3Error != "" {
		t.Errorf("a server that does not run says HTTP/3 alone is down: %q", h3Row.Http3Error)
	}
	if failedRow.State != adminv1.InboundState_INBOUND_STATE_FAILED || failedRow.LastError != why {
		t.Errorf("failed for a minute: %v %q", failedRow.State, failedRow.LastError)
	}
	if row, err := e.st.FleetInbound(e.ctx, ids.i2); err != nil || row.State == "failed" {
		t.Errorf("the stored state is the last apply's: %+v, %v", row, err)
	}

	// An edit makes the old failure say nothing, while the node applies it and until statistics newer than the apply come.
	for i, x := range []struct {
		state   string
		updated time.Time
		want    adminv1.InboundState
	}{
		{"pending", at.Add(-time.Second), adminv1.InboundState_INBOUND_STATE_PENDING},
		{"active", at, adminv1.InboundState_INBOUND_STATE_ACTIVE},
		{"active", at.Add(-time.Second), adminv1.InboundState_INBOUND_STATE_FAILED},
	} {
		e.exec(`UPDATE inbound SET state = ?, updated_at = ? WHERE id = ?`, x.state, x.updated.Unix(), ids.i2)
		if failedRow, _ := send(uint64(3+i), runFailed); failedRow.State != x.want {
			t.Errorf("%s since %v: %v, want %v", x.state, x.updated, failedRow.State, x.want)
		}
	}
}

// A failure ends by a start the node reports after it, so the start must be on the panel's clock. An agent older than
// v0.2.4-dev.4 corrected it twice: on a node whose clock is wrong it is off by the skew once more. A clock that is slow puts
// the start ahead, and the failure stays until that time has come; a clock that is fast puts it before the failure, and the
// failure stays until the next apply or start.
func TestStoredFailureEndsByAStartOnThePanelClock(t *testing.T) {
	for _, skew := range []time.Duration{0, -24 * time.Hour, -10 * time.Minute, 10 * time.Minute, 24 * time.Hour} {
		e := newEnv(t)
		a := e.enroll("nodea")
		ids := e.fixture(a.nodeID)
		c, _, _ := connectFull(a, "inst1")
		now := time.Now()
		e.exec(`UPDATE inbound SET state = 'failed', last_error = 'bind', updated_at = ? WHERE id = ?`, now.Add(-time.Minute).Unix(), ids.i1)
		started := now.Add(-30 * time.Second)
		report := func(seq uint64, at time.Time) string {
			t.Helper()
			c.send(seq, healthBatch(&agentv1.InboundHealth{InboundId: ids.i1, State: agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING, StartedAtUnix: at.Unix()}))
			c.sync(seq + 1)
			in, err := e.st.FleetInbound(e.ctx, ids.i1)
			if err != nil {
				t.Fatal(err)
			}
			return in.State
		}
		if got := report(1, started.Add(skew)); (got == "failed") != (skew != 0) {
			t.Errorf("the start is off by %v: the inbound is %q", skew, got)
		}
		if got := report(3, started); got != "active" {
			t.Errorf("the start on the panel's clock after one off by %v: the inbound is %q", skew, got)
		}
	}
}
