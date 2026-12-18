package fleet

import (
	"slices"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// One entry carrying the servers of several exits (issue #47): each is its own relay with its own port, the entry's desired state
// lists every forward, and in the bridge mode the entry serves all of its exits.

// secondExit enrols a second exit node, "exit2", with a server of the profile on it.
func (x *relayEnv) secondExit(inbound, profile string) *agent {
	x.t.Helper()
	exit2 := x.enroll("exit2")
	now := time.Now().Unix()
	x.exec(`UPDATE node SET state = 'active' WHERE id = ?`, exit2.nodeID)
	x.exec(`INSERT INTO inbound (id, profile_id, node_id, spec_version, state, created_at, updated_at) VALUES (?, ?, ?, 1, 'active', ?, ?)`,
		inbound, profile, exit2.nodeID, now, now)
	x.f.StateChanged()
	return exit2
}

func TestOneEntryForwardsToTheServersOfTwoExits(t *testing.T) {
	x := newRelayEnv(t)
	x.exec(`INSERT INTO profile (id, protocol, name, settings_json, version, created_at, updated_at) VALUES ('prf_hy3', 'fakehy', 'hy3', '{"port":6443}', 1, 1, 1)`)
	x.secondExit("inb_exit_b", "prf_hy3")
	x.relay("rly_a", 8443, true)
	x.relayOf("rly_b", "inb_exit_b", 9443, true)

	c, m, ds := connectCaps(x.entry, "new", agentcap.RelayForward)
	want := []plugin.RelayForward{
		{ID: "rly_a", Network: "udp", Port: 8443, ToHost: "exit.example.com", ToPort: 4443},
		{ID: "rly_b", Network: "udp", Port: 9443, ToHost: "exit2.example.com", ToPort: 6443},
	}
	if ds.Relays == nil || len(ds.Relays.Items) != 2 || !slices.Equal(m.relays, want) {
		t.Fatalf("the entry's forwards = %v (the agent holds %v), want %v", ds.Relays, m.relays, want)
	}
	if len(ds.Inbounds) != 0 {
		t.Errorf("the entry was sent inbounds: %v", ds.Inbounds)
	}

	// The two exits are independent: one server failing takes only its own forward off the entry.
	x.exec(`UPDATE inbound SET state = 'failed' WHERE id = 'inb_exit_b'`)
	x.f.StateChanged()
	if d := c.next(m); d.Relays == nil || len(d.Relays.Items) != 1 || !slices.Equal(m.relays, want[:1]) {
		t.Fatalf("after the second exit's server failed: %v", d.Relays)
	}
}

// In the bridge mode the entry serves every exit it carries a server of, once, sorted.
func TestBridgeEntryServesEveryExitItCarries(t *testing.T) {
	x := newRelayEnv(t)
	x.relayWithBridgeCandidate("rly_a", store.RelayModeDNAT)
	exit2 := x.secondExit("inb_exit2_tcp", "prf_vless_tcp") // the profile was made by the first relay's TCP server
	x.exec(`UPDATE node SET agent_caps = 'relay-reverse/1 vless-tls/1' WHERE id = ?`, exit2.nodeID)
	if err := x.st.CreateRelay(x.ctx, store.Relay{ID: "rly_b", InboundID: "inb_exit2_tcp", ViaNodeID: x.entry.nodeID, Network: "tcp", Port: 7444, Mode: store.RelayModeAuto}, time.Now()); err != nil {
		t.Fatal(err)
	}
	on := true
	x.setRelay("rly_b", store.RelayPatch{Enabled: &on})
	x.entryReportsPin()

	serve, _ := x.desiredOf(x.entry.nodeID)
	exits := []string{x.exit.nodeID, exit2.nodeID}
	slices.Sort(exits)
	if serve == nil || serve.Port != 8443 || serve.Path != bridgePath || !slices.Equal(serve.ExitNodeIDs, exits) {
		t.Fatalf("the entry's BridgeServe = %+v, want both exits %v", serve, exits)
	}
	// Each exit is told only of the entry, and its own relay.
	for id, relay := range map[string]string{x.exit.nodeID: "rly_a", exit2.nodeID: "rly_b"} {
		if _, dials := x.desiredOf(id); len(dials) > 1 || len(dials) == 1 && (dials[0].EntryNodeID != x.entry.nodeID || len(dials[0].Targets) != 1 || dials[0].Targets[0].RelayID != relay) {
			t.Errorf("exit %s dials %+v, want at most the entry with relay %s", id, dials, relay)
		}
	}
}
