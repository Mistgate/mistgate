//go:build !js

package fleet

import (
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The probe of the leg over the family the relay is not on (relay_check.go probeOtherLeg): it goes to the other family's address of
// the exit, keeps its result in check_json.other_leg and changes nothing else of the relay.

const exitV6, entryV6 = "2001:db8::12", "2001:db8::11"

// udpRun6 is udpRun over IPv6: the sender says it used that family and the exit counts with IPv6 headers.
func udpRun6(exit, sender *conn, countPort uint16, got uint64) (*agentv1.UdpCount, *agentv1.UdpSend) {
	arm := waitUDPCount(exit, false)
	replyPortCommand(exit, arm.RequestId, &agentv1.CommandResult{Ok: true})
	send := waitUDPSend(sender)
	replyPortCommand(sender, send.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"family": "6", "sent": strconv.Itoa(udpCheckSendCount)}})
	stop := waitUDPCount(exit, true)
	replyPortStop(exit, stop, "6", map[uint16]uint64{countPort: got}, map[uint16]uint64{countPort: got})
	return arm, send
}

type otherLegResult struct {
	leg store.RelayOtherLeg
	err error
}

func (x *checkEnv) startOtherLeg(id string) <-chan otherLegResult {
	out := make(chan otherLegResult, 1)
	go func() {
		o, err := x.f.ProbeRelayOtherLeg(x.ctx, id)
		out <- otherLegResult{o, err}
	}()
	return out
}

func awaitOtherLeg(t *testing.T, ch <-chan otherLegResult) store.RelayOtherLeg {
	t.Helper()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("ProbeRelayOtherLeg: %v", r.err)
		}
		return r.leg
	case <-time.After(15 * time.Second):
		t.Fatal("ProbeRelayOtherLeg did not return")
	}
	return store.RelayOtherLeg{}
}

// checkWithout is the relay's check_json as a map, without the member under test.
func (x *checkEnv) checkWithout(id, member string) map[string]json.RawMessage {
	x.t.Helper()
	l, err := x.st.RelayLink(x.ctx, id)
	if err != nil {
		x.t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(l.CheckJSON), &m); err != nil {
		x.t.Fatal(err)
	}
	delete(m, member)
	return m
}

func TestProbeRelayOtherLegSendsToTheOtherFamilyAndChangesNothingElse(t *testing.T) {
	x := newCheckEnv(t, "entry", "exit", "s1", "s2")
	x.relay("rly_u", 8443, false)
	x.live("rly_u")
	checkCh := x.start("rly_u")
	udpRun(x.xc, x.ec, 4443, udpCheckSendCount)
	udpRun(x.xc, x.c1, 4443, udpCheckSendCount)
	result(t, checkCh)
	before := x.checkWithout("rly_u", "other_leg")
	linkBefore := mustLink(t, x, "rly_u")

	// the exit has no IPv6 address: the answer is that, and nothing is sent
	o := awaitOtherLeg(t, x.startOtherLeg("rly_u"))
	if o.Family != "6" || o.Leg.Status != "fail" || o.Leg.Code != "no_ipv6_address" || o.Leg.Family != "6" || o.To != "" || o.FailStreak != 1 {
		t.Fatalf("a probe with no address = %+v", o)
	}
	idle(t, 100*time.Millisecond, x.ec, x.xc, x.c1, x.c2)

	x.exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, exitV6, x.exit.nodeID)
	probe := x.startOtherLeg("rly_u")
	arm, send := udpRun6(x.xc, x.ec, 4443, udpCheckSendCount)
	if send.Host != exitV6 || len(send.Ports) != 1 || send.Ports[0] != 4443 || len(arm.Ports) != 1 || arm.Ports[0] != 4443 {
		t.Fatalf("the probe went to arm %+v send %+v; want the exit's IPv6 address and its server port", arm, send)
	}
	o = awaitOtherLeg(t, probe)
	if o.Family != "6" || o.To != "["+exitV6+"]:4443" || o.Network != "udp" || o.Leg.Status != "ok" || o.Leg.Family != "6" || o.Leg.Sender != x.entry.nodeID ||
		o.Leg.Got != udpCheckSendCount || o.OKStreak != 1 || o.FailStreak != 0 || o.ReverseReach.Status != "" {
		t.Fatalf("the probe = %+v", o)
	}
	idle(t, 100*time.Millisecond, x.c1, x.c2) // no path stage: no third node sent anything

	// stored, not stale, and the rest of the relay is as it was
	l := mustLink(t, x, "rly_u")
	if stored, ok := l.OtherLeg(); !ok || stored != o {
		t.Fatalf("stored = %+v %v", stored, ok)
	}
	if !reflect.DeepEqual(x.checkWithout("rly_u", "other_leg"), before) {
		t.Errorf("check_json changed beyond other_leg:\n before %v\n after  %v", before, x.checkWithout("rly_u", "other_leg"))
	}
	if l.State != linkBefore.State || l.Leg != linkBefore.Leg || l.ActiveFamily() != "4" || l.Mode != linkBefore.Mode || l.ActiveMode != linkBefore.ActiveMode ||
		!l.UpdatedAt.Equal(linkBefore.UpdatedAt) || !l.Enabled {
		t.Errorf("the relay changed: before %+v after %+v", linkBefore.Relay, l.Relay)
	}

	// a second probe inside the half hour counts the pass once
	probe = x.startOtherLeg("rly_u")
	udpRun6(x.xc, x.ec, 4443, udpCheckSendCount)
	if again := awaitOtherLeg(t, probe); again.OKStreak != 1 || again.Leg.Status != "ok" {
		t.Errorf("a second pass inside the half hour = %+v", again)
	}
}

// A TCP relay that may stand on the bridge has the reverse reach probed over the same family too.
func TestProbeRelayOtherLegOfABridgeRelayAlsoProbesTheReverseReach(t *testing.T) {
	x := newReverseCheckEnv(t, true, true)
	x.tcpRelay(false)
	x.exec(`UPDATE node SET agent_caps = agent_caps || ' relay-reverse/1' WHERE id IN (?, ?)`, x.entry.nodeID, x.exit.nodeID)
	x.exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, exitV6, x.exit.nodeID)
	x.exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, entryV6, x.entry.nodeID)
	probe := x.startOtherLeg("rly_t")

	leg := waitTCPProbe(x.ec)
	if leg.Host != exitV6 || len(leg.Targets) != 1 || leg.Targets[0].Port != 8443 {
		t.Fatalf("leg probe = %+v", leg)
	}
	replyPortCommand(x.ec, leg.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"family": "6", "t8443": "ours"}})
	reverse := waitTCPProbe(x.xc)
	if reverse.Host != entryV6 || len(reverse.Targets) != 1 || reverse.Targets[0].Port != 443 {
		t.Fatalf("reverse reach probe = %+v", reverse)
	}
	replyPortCommand(x.xc, reverse.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"family": "6", "t443": "ours"}})

	o := awaitOtherLeg(t, probe)
	if o.Leg.Status != "ok" || o.Leg.Verdict != "ours" || o.ReverseReach.Status != "ok" || o.ReverseReach.Family != "6" || o.ReverseReach.Sender != x.exit.nodeID ||
		o.To != "["+exitV6+"]:8443" || o.Network != "tcp" {
		t.Fatalf("the probe = %+v", o)
	}
	if stored, ok := mustLink(t, x, "rly_t").OtherLeg(); !ok || stored != o {
		t.Fatalf("stored = %+v %v", stored, ok)
	}
	idle(t, 75*time.Millisecond, x.ec, x.xc)
}

// A relay that cannot stand on the bridge (a UDP one) has no reverse reach to probe.
func TestProbeRelayOtherLegOfAUDPRelayHasNoReverseReach(t *testing.T) {
	x := newCheckEnv(t, "entry", "exit")
	x.relay("rly_u", 8443, false)
	x.exec(`UPDATE node SET agent_caps = agent_caps || ' relay-reverse/1' WHERE id IN (?, ?)`, x.entry.nodeID, x.exit.nodeID)
	x.exec(`UPDATE node SET ipv6_entry = ?, address = ? WHERE id = ?`, exitV6, addrExit, x.exit.nodeID)
	probe := x.startOtherLeg("rly_u")
	udpRun6(x.xc, x.ec, 4443, 0)
	o := awaitOtherLeg(t, probe)
	if o.Leg.Status != "fail" || o.Leg.Code != "broken" || o.ReverseReach.Status != "" || o.FailStreak != 1 || o.OKStreak != 0 {
		t.Fatalf("a dead IPv6 leg of a UDP relay = %+v", o)
	}
	idle(t, 75*time.Millisecond, x.ec, x.xc)
}

// CheckRelay with the stage takes the gates of both nodes once: the probe runs under them, and a second acquire would wait for itself.
func TestCheckRelayOtherLegStageRunsUnderTheGatesItHolds(t *testing.T) {
	x := newCheckEnv(t, "entry", "exit", "s1", "s2")
	x.relay("rly_u", 8443, false)
	x.live("rly_u")
	x.exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, exitV6, x.exit.nodeID)
	res := x.start("rly_u", store.RelayStageLeg, store.RelayStagePath, store.RelayStageOtherLeg)
	udpRun(x.xc, x.ec, 4443, udpCheckSendCount)
	udpRun(x.xc, x.c1, 4443, udpCheckSendCount)
	_, send := udpRun6(x.xc, x.ec, 4443, udpCheckSendCount)
	c := result(t, res)
	if !c.Verified() || c.To != addrExit+":4443" || c.Leg.Family != "" {
		t.Fatalf("the check of the family in use = %+v", c)
	}
	if send.Host != exitV6 {
		t.Fatalf("the other leg went to %q", send.Host)
	}
	l := mustLink(t, x, "rly_u")
	if o, ok := l.OtherLeg(); !ok || o.Family != "6" || o.Leg.Status != "ok" {
		t.Fatalf("stored other leg = %+v %v", o, ok)
	}
	if stored, ok := l.Check(); !ok || stored != c {
		t.Errorf("the check was changed by the other leg: %+v", stored)
	}
	// without the stage the check never probes the other family
	res = x.start("rly_u")
	udpRun(x.xc, x.ec, 4443, udpCheckSendCount)
	udpRun(x.xc, x.c1, 4443, udpCheckSendCount)
	result(t, res)
	idle(t, 100*time.Millisecond, x.ec, x.xc)
}

func mustLink(t *testing.T, x *checkEnv, id string) store.RelayLink {
	t.Helper()
	l, err := x.st.RelayLink(x.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return l
}
