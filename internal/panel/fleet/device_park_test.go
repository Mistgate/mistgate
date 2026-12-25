package fleet

import (
	"math"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// The whole way of the keys: an idle device loses them on the node when the other device of the person takes the only place,
// and has them back, unchanged, when the place is free.
func TestNodeFollowsThePlaces(t *testing.T) {
	e := newEnv(t)
	e.run()
	a := e.enroll("nodea")
	ids := e.fixture(a.nodeID)
	now := time.Now().Unix()
	e.exec(`UPDATE inbound SET enabled = 0 WHERE id <> ?`, ids.i1)
	e.exec(`INSERT INTO device (id, user_id, hwid_hash, first_seen_at, last_seen_at, created_at) VALUES ('dev_alice2', 'usr_alice', x'02', 1, 1, 1)`)
	e.exec(`INSERT INTO device_credential (id, device_id, user_id, protocol, secret_enc, data_json, created_at) VALUES ('crd_alice2_hy', 'dev_alice2', 'usr_alice', 'fakehy', x'00', '{"v":"two"}', 1)`)
	e.exec(`UPDATE user SET device_limit = 1 WHERE id = 'usr_alice'`)
	e.exec(`UPDATE device SET last_seen_at = 1, created_at = 1 WHERE user_id = 'usr_alice'`) // both are idle, the place is free
	e.exec(`INSERT INTO setting (k, v) VALUES ('link_device_limit', 'enforce') ON CONFLICT (k) DO UPDATE SET v = excluded.v`)
	e.exec(`UPDATE node SET stats_at = ? WHERE id = ?`, now, a.nodeID)
	c, m, _ := connectFull(a, "inst1")
	keys := func(want ...string) {
		t.Helper()
		for _, id := range []string{"crd_alice_hy", "crd_alice2_hy"} {
			_, has := m.in[ids.i1].creds[id]
			if has != (len(want) > 0 && (want[0] == id || len(want) > 1 && want[1] == id)) {
				t.Errorf("the node has %s: %v, want %v", id, has, want)
			}
		}
	}
	next := func() {
		t.Helper()
		ds := c.desired()
		if !m.apply(ds) || m.hash() != ds.StateHash {
			t.Fatal("the state did not apply")
		}
	}
	keys("crd_alice_hy", "crd_alice2_hy")

	// The first one connects. The report alone is what tells the panel, and nobody has to do anything.
	c.send(1, statsBatch(now-10, now, nil, []*agentv1.Session{{CredId: "crd_alice_hy", InboundId: ids.i1, ConnectedAtUnix: now}}))
	next()
	keys("crd_alice_hy")

	e.exec(`UPDATE device SET revoked_at = 1 WHERE id = 'dev_alice'`)
	e.exec(`UPDATE device_credential SET revoked_at = 1 WHERE device_id = 'dev_alice'`)
	e.f.StateChanged()
	next()
	keys("crd_alice2_hy")
}

// A report with more connections than the panel takes is no evidence of silence.
func TestCutReportIsNotBelieved(t *testing.T) {
	e, core, ctx, state, now := coreFixture(t, "core-cut")
	tr := stepHello(t, core, ctx, state, now, hello("instance-cut", 0, "").GetHello())
	for i, step := range []struct {
		sessions int
		up       uint64
		blind    bool
	}{{maxStatsDeltas, 0, false}, {1, math.MaxInt64, true}, {1, 0, false}, {maxStatsDeltas + 1, 0, true}} {
		sessions := make([]*agentv1.Session, step.sessions)
		for j := range sessions {
			sessions[j] = &agentv1.Session{CredId: "unknown"}
		}
		var traffic []*agentv1.TrafficDelta
		if step.up > 0 { // more than any link carries: the guard drops it
			traffic = append(traffic, &agentv1.TrafficDelta{CredId: "unknown", BytesUp: step.up})
		}
		at := now.Add(time.Duration(i) * 10 * time.Second)
		var err error
		tr, err = coreStep(ctx, core, tr.State, SessionEvent{Kind: EventAgentFrame, At: at, Frame: &agentv1.ConnectRequest{Seq: uint64(i + 1),
			Message: &agentv1.ConnectRequest_Stats{Stats: &agentv1.StatsBatch{IntervalStartUnix: at.Add(-10 * time.Second).Unix(), IntervalEndUnix: at.Unix(), Sessions: sessions, Traffic: traffic}}}})
		if err != nil {
			t.Fatal(err)
		}
		var stats, blind int64
		if err := e.st.R.QueryRow(`SELECT stats_at, stats_blind_at FROM node WHERE id = ?`, state.NodeID).Scan(&stats, &blind); err != nil {
			t.Fatal(err)
		}
		if stats != at.Unix() || (blind == at.Unix()) != step.blind {
			t.Errorf("%d connections, %d bytes: heard at %d, blind until %d, want blind %v at %d", step.sessions, step.up, stats, blind, step.blind, at.Unix())
		}
	}
}
