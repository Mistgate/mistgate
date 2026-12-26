package fleet

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// An AWG peer with a session moves the device's last_seen_at to its newest handshake; the page and the admin show it
// as "last handshake" and draw the online dot from it. Found by scripts/e2e-wsl.sh --awg: a device that carried
// traffic for minutes showed no handshake and was never online. Other protocols and older times change nothing.
func TestAwgSessionMovesTheDevicesLastSeenForward(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nodea")
	ids := e.fixture(a.nodeID)
	e.exec(`UPDATE device_credential SET protocol = 'awg' WHERE id = 'crd_alice_wg'`)
	var awgDevice, hyDevice string
	e.st.R.QueryRow(`SELECT device_id FROM device_credential WHERE id = 'crd_alice_wg'`).Scan(&awgDevice)
	e.st.R.QueryRow(`SELECT device_id FROM device_credential WHERE id = 'crd_erin_hy'`).Scan(&hyDevice)
	if awgDevice == "" || hyDevice == "" || awgDevice == hyDevice {
		t.Fatalf("fixture: devices %q %q", awgDevice, hyDevice)
	}
	seen := func(dev string) (v int64) {
		e.st.R.QueryRow(`SELECT last_seen_at FROM device WHERE id = ?`, dev).Scan(&v)
		return
	}
	e.exec(`UPDATE device SET last_seen_at = 0`) // a device that never connected
	hyBefore := seen(hyDevice)
	c, _, _ := connectFull(a, "inst1")
	now := time.Now().Unix()
	send := func(seq uint64, awgAt int64) {
		c.send(seq, statsBatch(now-10, now, nil, []*agentv1.Session{
			{CredId: "crd_alice_wg", InboundId: ids.i2, ConnectedAtUnix: awgAt},
			{CredId: "crd_erin_hy", InboundId: ids.i1, ConnectedAtUnix: now - 30},
		}))
		c.ack()
	}
	send(1, now-60)
	if got := seen(awgDevice); got != now-60 {
		t.Errorf("the awg device's last_seen_at = %d, want the handshake time %d", got, now-60)
	}
	if got := seen(hyDevice); got != hyBefore {
		t.Errorf("a hysteria2 session moved its device's last_seen_at: %d -> %d", hyBefore, got)
	}
	send(2, now-200) // an older handshake (a batch resent late) never moves it back
	if got := seen(awgDevice); got != now-60 {
		t.Errorf("an older handshake moved last_seen_at back to %d", got)
	}
	send(3, now+3600) // a clock from the future is clamped to this clock
	if got := seen(awgDevice); got < now-60 || got > time.Now().Unix()+1 {
		t.Errorf("a handshake from the future was stored as %d", got)
	}
}

// A plain WireGuard server goes under its own name in the node list, on the node's page and among the people online, while its
// key is still an "awg" one: the handshake reaches the device.
func TestWireGuardIsNamedInTheNodeViews(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nodea")
	ids := e.fixture(a.nodeID)
	e.exec(`UPDATE device_credential SET protocol = 'awg', profile_id = 'prf_2' WHERE id = 'crd_alice_wg'`)
	e.exec(`UPDATE device SET last_seen_at = 0`)
	nodes, _ := e.adminClients()
	c, _, _ := connectFull(a, "inst1")
	e.exec(`UPDATE profile SET protocol = 'awg', settings_json = '{"port":51820,"version":"wg"}' WHERE id = 'prf_2'`)
	now := time.Now().Unix()
	c.send(1, statsBatch(now-10, now, nil, []*agentv1.Session{{CredId: "crd_alice_wg", InboundId: ids.i2, ConnectedAtUnix: now - 60}}))
	c.ack()
	check := func(where string, n *adminv1.Node) {
		t.Helper()
		if !slices.Equal(n.Protocols, []string{"fakehy", "wg"}) || len(n.Online) != 1 || n.Online[0].Protocol != "wg" || n.Online[0].Users != 1 {
			t.Errorf("%s: protocols %v, online %v, want wg in both", where, n.Protocols, n.Online)
		}
	}
	list, err := nodes.ListNodes(e.ctx, connect.NewRequest(&adminv1.ListNodesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list.Msg.Nodes {
		if n.Id == a.nodeID {
			check("the list", n)
		}
	}
	page, err := nodes.GetNode(e.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: a.nodeID}))
	if err != nil {
		t.Fatal(err)
	}
	check("the page", page.Msg.Node)
	if on := page.Msg.OnlineUsers; len(on) != 1 || on[0].Protocol != "wg" {
		t.Errorf("people online on the page: %v, want one on wg", on)
	}
	var seen int64
	e.st.R.QueryRow(`SELECT last_seen_at FROM device WHERE id = (SELECT device_id FROM device_credential WHERE id = 'crd_alice_wg')`).Scan(&seen)
	if seen != now-60 {
		t.Errorf("last_seen_at = %d, want the handshake %d", seen, now-60)
	}
}

// A session of any protocol is a use of its device: it moves last_connected_at, which the idle rule reads, and leaves
// last_seen_at alone for a link device (that is its last subscription fetch; the page, the admin and the health check mean
// it so). An app that tunnels daily but never refetches its subscription therefore never goes idle.
func TestAnySessionMovesTheDevicesLastConnectedNotItsLastFetch(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nodea")
	ids := e.fixture(a.nodeID)
	var hyDevice, hyUser string
	e.st.R.QueryRow(`SELECT device_id, user_id FROM device_credential WHERE id = 'crd_erin_hy'`).Scan(&hyDevice, &hyUser)
	if hyDevice == "" {
		t.Fatal("fixture: the hysteria2 credential has no device")
	}
	old := time.Now().Add(-40 * 24 * time.Hour).Unix()
	e.exec(`UPDATE device SET last_seen_at = ?, created_at = ? WHERE id = ?`, old, old, hyDevice)
	idle := func() bool {
		counts, err := e.st.Access().DeviceCounts(context.Background(), []string{hyUser}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return counts[hyUser].Idle > 0
	}
	if !idle() {
		t.Fatal("fixture: a device last fetched 40 days ago is not idle")
	}
	c, _, _ := connectFull(a, "inst1")
	now := time.Now().Unix()
	c.send(1, statsBatch(now-10, now, nil, []*agentv1.Session{{CredId: "crd_erin_hy", InboundId: ids.i1, ConnectedAtUnix: now - 40*86400}}))
	c.ack()
	var seen, connected int64
	e.st.R.QueryRow(`SELECT last_seen_at, last_connected_at FROM device WHERE id = ?`, hyDevice).Scan(&seen, &connected)
	if seen != old || connected != now {
		t.Errorf("after a hysteria2 session last_seen_at = %d (want the old fetch %d), last_connected_at = %d (want %d)", seen, old, connected, now)
	}
	if idle() {
		t.Error("a device whose session is open for 40 days is still idle")
	}
}

// A node with a wrong clock does not make a working device look silent, nor used in the future; a batch that waited in the
// agent's queue is a use at the time it was made.
func TestTheUseOfADeviceIsNotTakenFromAWrongNodeClock(t *testing.T) {
	const day = 24 * 3600
	for name, c := range map[string]struct{ end, want int64 }{
		"right":                   {0, 0},
		"queued for three hours":  {-3 * 3600, -3 * 3600},
		"40 days behind":          {-40 * day, 0},
		"a little ahead":          {120, 0},
		"40 days ahead":           {40 * day, 0},
		"a node without any time": {-time.Now().Unix(), 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			a := e.enroll("nodea")
			ids := e.fixture(a.nodeID)
			s, _, _ := connectFull(a, "inst1")
			before := time.Now().Unix()
			end := before + c.end
			s.send(1, statsBatch(end-10, end, nil, []*agentv1.Session{{CredId: "crd_erin_hy", InboundId: ids.i1, ConnectedAtUnix: end - 30}}))
			s.ack()
			var used int64
			e.st.R.QueryRow(`SELECT last_connected_at FROM device WHERE id = (SELECT device_id FROM device_credential WHERE id = 'crd_erin_hy')`).Scan(&used)
			if used < before+c.want || used > time.Now().Unix()+c.want {
				t.Errorf("last_connected_at = %d, want %d", used, before+c.want)
			}
		})
	}
}
