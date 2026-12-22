package fleet

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentlink"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// linkPair is the panel's end of a link and the agent's end of the same socket, which reads nothing by itself.
func linkPair(t *testing.T, writeTimeout time.Duration) (websocketSessionStream, *websocket.Conn, *strings.Builder) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		accepted <- ws
		<-done
	}))
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(agentlink.MaxFrameSize)
	panel := <-accepted
	t.Cleanup(func() { _ = ws.CloseNow(); _ = panel.CloseNow(); close(done); srv.Close() })
	logs := &strings.Builder{}
	return websocketSessionStream{ctx: context.Background(), ioCtx: context.Background(), link: agentlink.NewLink(panel, nil, false),
		writeTimeout: writeTimeout, log: slog.New(slog.NewTextHandler(logs, nil))}, ws, logs
}

func desiredOfSize(n int) *agentv1.ConnectResponse {
	return &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_DesiredState{DesiredState: &agentv1.DesiredState{Revision: 1, StateHash: strings.Repeat("x", n)}}}
}

// A desired state no link frame can carry is named in the log and left out: the session stays for everything else.
func TestLinkSendLeavesOutAnOversizedState(t *testing.T) {
	s, agent, logs := linkPair(t, 0)
	if err := s.Send(desiredOfSize(agentlink.MaxFrameSize)); err != nil {
		t.Fatalf("oversized state: %v", err)
	}
	if !strings.Contains(logs.String(), "link_state_too_large") {
		t.Errorf("log: %q", logs.String())
	}
	if err := s.Send(desiredOfSize(10)); err != nil {
		t.Fatalf("the next frame: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, b, err := agentlink.ReadFrame(ctx, agent); err != nil || len(b) > 100 {
		t.Fatalf("the agent read %d bytes, %v", len(b), err)
	}
}

// The same on the edge, where the object sends the frames a step returns.
func TestLinkStepLeavesOutAnOversizedState(t *testing.T) {
	e := newCoreEnv(t)
	keys := make([]byte, 64)
	c := &linkCall{f: e.f, ctx: e.ctx, state: SessionState{NodeID: "nod_x", Seal: keys}}
	next := desiredOfSize(10)
	for _, m := range []*agentv1.ConnectResponse{desiredOfSize(agentlink.MaxFrameSize), next} {
		if err := c.send(m); err != nil {
			t.Fatal(err)
		}
	}
	out, err := c.finish()
	if err != nil || len(out.Frames) != 1 || c.state.SealDown != 1 {
		t.Fatalf("frames %d, seal counter %d, err %v", len(out.Frames), c.state.SealDown, err)
	}
	plain, err := agentlink.OpenFrame(keys, false, 0, out.Frames[0])
	if err != nil || len(plain) != proto.Size(next) {
		t.Fatalf("the frame that is left: %d bytes, %v", len(plain), err)
	}
	// Only a state is left out: it comes again by itself. Any other message was asked for by somebody.
	if err := c.send(&agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_LogRequest{LogRequest: &agentv1.LogRequest{RequestId: strings.Repeat("x", agentlink.MaxFrameSize)}}}); err != nil || len(c.out.Frames) != 2 {
		t.Fatalf("an oversized command was left out: %d frames, %v", len(c.out.Frames), err)
	}
}

// A long frame gets the time a poor line needs for it.
func TestLinkWriteTimeGrowsWithTheFrame(t *testing.T) {
	if small, full := linkWriteTimeout(100), linkWriteTimeout(agentlink.MaxFrameSize); small != time.Minute || full < 4*time.Minute {
		t.Errorf("small frame %v, full frame %v", small, full)
	}
}

// A write to a peer that stopped reading ends by itself: the loop that writes also watches the silence deadline.
func TestLinkWriteToASilentPeerEnds(t *testing.T) {
	s, _, _ := linkPair(t, 300*time.Millisecond)
	done := make(chan error, 1)
	go func() {
		for {
			if err := s.Send(desiredOfSize(3 << 20)); err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the write is still waiting")
	}
}

// A port's routes and a node's ports are bounded before they are stored.
func TestSharedPortsAreBounded(t *testing.T) {
	var rows []*agentv1.SharedPort
	for p := range 100 {
		sp := &agentv1.SharedPort{Port: uint32(1000 + p)}
		for i := range 1000 {
			sp.Routes = append(sp.Routes, &agentv1.SharedRoute{InboundId: fmt.Sprintf("inb_%d", i)})
		}
		rows = append(rows, nil, &agentv1.SharedPort{}, sp) // what is no port takes no place
	}
	ports := sharedPortsOf(rows)
	if len(ports) != maxSharedPorts || len(ports[0].Routes) != maxSharedRoutes {
		t.Fatalf("ports %d, routes %d", len(ports), len(ports[0].Routes))
	}
}

// Text a node sends is stored without characters that break or reorder lines.
func TestNodeTextIsCleanedBeforeItIsStored(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("de1")
	ids := e.fixture(a.nodeID)
	c, _, ds := connectFull(a, "inst1")
	const dirty, clean = "a\n\u202Eb\x1b", "a b"
	c.send(0, &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_ApplyResult{ApplyResult: &agentv1.ApplyResult{Revision: ds.Revision, StateHash: ds.StateHash,
		Status: agentv1.ApplyStatus_APPLY_STATUS_PARTIAL, Inbounds: []*agentv1.InboundResult{{InboundId: ids.i1, State: agentv1.InboundRunState_INBOUND_RUN_STATE_FAILED, Error: dirty}}}}})
	c.send(1, &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{Code: "node_note", Severity: 1, TimeUnix: time.Now().Unix(), Params: map[string]string{dirty: dirty}}}})
	var lastError string
	var params string
	waitFor(t, func() bool {
		_ = e.st.R.QueryRow(`SELECT coalesce(last_error, '') FROM inbound WHERE id = ?`, ids.i1).Scan(&lastError)
		_ = e.st.R.QueryRow(`SELECT params_json FROM event WHERE code = 'node_note'`).Scan(&params)
		return lastError != "" && params != ""
	})
	if lastError != clean || params != `{"ab":"a b"}` {
		t.Errorf("last_error %q, params %s", lastError, params)
	}
	if !store.IsPanelEventCode("link_downgrade_refused") {
		t.Error("a node can write link_downgrade_refused as its own event")
	}
	// a reserved code is no other code with something invisible in it
	for i, code := range []string{"node_down\x00", " node_down", "node_\u200bdown"} {
		c.send(uint64(2+i), &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{Code: code, Severity: 1, TimeUnix: time.Now().Unix()}}})
	}
	c.send(5, &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_Event{Event: &agentv1.Event{Code: "\u200b", Severity: 1, TimeUnix: time.Now().Unix()}}})
	waitFor(t, func() bool { return e.count(`SELECT count(*) FROM event WHERE code = 'agent_event'`) == 1 })
	if n := e.count(`SELECT count(*) FROM event WHERE code = 'node_down' AND node_id = ?`, a.nodeID); n != 0 {
		t.Errorf("%d node_down events written by the node", n)
	}
}

// An inbound deleted since keeps booking the tail of the node's own people, and nobody else's.
func TestStatsOfADeletedInboundBookOnlyPeopleOfTheNode(t *testing.T) {
	e, de1, _, _ := securityStatsFixture(t)
	e.exec(`INSERT INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol) VALUES (?, 'inb_gone', 'fakehy')`, de1.nodeID)
	c, _, _ := connectFull(de1, "stats-tombstone")
	sendSecurityStats(t, c, 1,
		&agentv1.TrafficDelta{CredId: "crd_alice_hy", InboundId: "inb_gone", BytesUp: 1000},
		&agentv1.TrafficDelta{CredId: "crd_bob_hy", InboundId: "inb_gone", BytesUp: 1000},
	)
	if alice, bob := e.count(`SELECT used_bytes FROM user WHERE id = 'usr_alice'`), e.count(`SELECT used_bytes FROM user WHERE id = 'usr_bob'`); alice != 1000 || bob != 0 {
		t.Fatalf("alice %d, bob %d", alice, bob)
	}
	// The node's only server is gone too. Alice had traffic here, so her tail counts; carol had none accepted yet, and still
	// counts because she may use a server of this kind on the node. dave is in no group that gives one.
	e.exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_other', 'other', 1)`)
	e.addUser(testUser{name: "carol", group: "grp_security", happ: true, all: true})
	e.addUser(testUser{name: "dave", group: "grp_other", happ: true, all: true})
	e.exec(`INSERT INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol) VALUES (?, 'inb_de1', 'fakehy')`, de1.nodeID)
	e.exec(`DELETE FROM inbound WHERE id = 'inb_de1'`)
	sendSecurityStats(t, c, 2,
		&agentv1.TrafficDelta{CredId: "crd_alice_hy", InboundId: "inb_de1", BytesUp: 500},
		&agentv1.TrafficDelta{CredId: "crd_carol_hy", InboundId: "inb_de1", BytesUp: 500},
		&agentv1.TrafficDelta{CredId: "crd_dave_hy", InboundId: "inb_de1", BytesUp: 500},
	)
	used := func(id string) int64 { return e.count(`SELECT used_bytes FROM user WHERE id = ?`, id) }
	if alice, carol, dave := used("usr_alice"), used("usr_carol"), used("usr_dave"); alice != 1500 || carol != 500 || dave != 0 {
		t.Fatalf("alice %d, carol %d, dave %d", alice, carol, dave)
	}
}
