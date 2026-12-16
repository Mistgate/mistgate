//go:build !js

package fleet

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
)

// The panel side of the speed meter (node_speed.go) against fake agents: the order of the commands (serve on the target, run on the
// sender, stop on the target), what each carries, the capability gate, the caps, the cancel, and that no address reaches the result.

func meterPair(t *testing.T, senderCaps, targetCaps []string) (x *l3Env, sender, target *agent, senderConn, targetConn *conn) {
	t.Helper()
	x, target = newL3Env(t)
	sender, senderConn = addPortCheckPeer(x, "sender", "provider-b", "DE", senderCaps...)
	targetConn, _, _ = connectCaps(target, "meter-target", targetCaps...)
	x.exec(`UPDATE node SET address = '203.0.113.10' WHERE id = ?`, target.nodeID)
	return
}

var meterCaps = []string{agentcap.Speed, agentcap.SpeedMeter}

func startMeter(x *l3Env, ctx context.Context, from, to string) <-chan NodeSpeedResult {
	out := make(chan NodeSpeedResult, 1)
	go func() { out <- x.f.NodeSpeed(ctx, from, to) }()
	return out
}

func awaitMeter(t *testing.T, ch <-chan NodeSpeedResult) NodeSpeedResult {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the meter did not finish")
		return NodeSpeedResult{}
	}
}

func honestMeterAnswer() map[string]string {
	return map[string]string{"down_mbit_s": "412.3", "up_mbit_s": "380.0", "down_bytes": strconv.Itoa(64 << 20), "up_bytes": strconv.Itoa(60 << 20),
		"down_ms": "1303", "up_ms": "1325", "connect_ms": "38", "rtt_us": "38460", "jitter_us": "1240", "pings": "10"}
}

func TestNodeSpeedServesRunsStopsAndAnswersWithoutAnAddress(t *testing.T) {
	x, sender, target, senderConn, targetConn := meterPair(t, meterCaps, meterCaps)
	result := startMeter(x, x.ctx, sender.nodeID, target.nodeID)

	serve := waitSpeed(targetConn, speedStepServeMeter)
	if len(serve.Tag) != 16 || serve.Count != meterMB || serve.Pps != meterHard || serve.Host != "" || len(serve.Ports) != 0 {
		t.Fatalf("serve = %+v", serve)
	}
	replyPortCommand(targetConn, serve.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"port": "40123"}})
	run := waitSpeed(senderConn, speedStepRunMeter)
	if run.Host != probeTargetAddress || len(run.Ports) != 1 || run.Ports[0] != 40123 || !bytes.Equal(run.Tag, serve.Tag) || run.Count != meterMB || run.Pps != meterHard {
		t.Fatalf("run = %+v", run)
	}
	replyPortCommand(senderConn, run.RequestId, &agentv1.CommandResult{Ok: true, Params: honestMeterAnswer()})
	stop := waitSpeed(targetConn, 3)
	if !bytes.Equal(stop.Tag, serve.Tag) {
		t.Fatalf("stop carries another token: %+v", stop)
	}
	replyPortCommand(targetConn, stop.RequestId, &agentv1.CommandResult{Ok: true})

	got := awaitMeter(t, result)
	if got.Error != "" || got.DownMbitS != 412.3 || got.UpMbitS != 380 || got.PingMS != 38.5 || got.JitterMS != 1.2 || got.DownBytes != 64<<20 || got.UpBytes != 60<<20 || got.DurationMS != 2628 {
		t.Fatalf("result = %+v", got)
	}
	noAddress(t, "the result", fmt.Sprintf("%+v", got))
	// both nodes' traffic of that hour is the meter's: the capacity report leaves it out
	for _, id := range []string{sender.nodeID, target.nodeID} {
		if at, err := x.st.SpeedTestTimes(x.ctx, id, time.Unix(0, 0)); err != nil || len(at) != 1 {
			t.Errorf("speed test times of %s = %v, %v", id, at, err)
		}
	}
	// the two nodes are free again
	if release, ok := x.f.holdSpeedPair(sender.nodeID, target.nodeID); !ok {
		t.Error("the nodes stayed held after the meter")
	} else {
		release()
	}
}

func TestNodeSpeedStopsBothEndsWhenCancelled(t *testing.T) {
	x, sender, target, senderConn, targetConn := meterPair(t, meterCaps, meterCaps)
	ctx, cancel := context.WithCancel(x.ctx)
	result := startMeter(x, ctx, sender.nodeID, target.nodeID)
	serve := waitSpeed(targetConn, speedStepServeMeter)
	replyPortCommand(targetConn, serve.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"port": "40123"}})
	waitSpeed(senderConn, speedStepRunMeter) // the sender is running and never answers
	cancel()
	// a stop with the token reaches the target and the sender: the sender may still be moving data
	for name, c := range map[string]*conn{"target": targetConn, "sender": senderConn} {
		stop := waitSpeed(c, 3)
		if !bytes.Equal(stop.Tag, serve.Tag) {
			t.Errorf("the stop of the %s carries another token", name)
		}
		replyPortCommand(c, stop.RequestId, &agentv1.CommandResult{Ok: true})
	}
	got := awaitMeter(t, result)
	if got.Error != "canceled" || got.DownMbitS != 0 {
		t.Fatalf("a cancelled meter = %+v", got)
	}
	if release, ok := x.f.holdSpeedPair(sender.nodeID, target.nodeID); !ok {
		t.Error("the nodes stayed held after a cancel")
	} else {
		release()
	}
}

func TestNodeSpeedMapsAnErrorOfTheSenderAndStillStopsTheTarget(t *testing.T) {
	for agentError, want := range map[string]string{"refused": "unreachable", "timeout": "timeout", "busy": "busy", "no_route": "no_route", "failed: dial tcp 203.0.113.10:1": "failed"} {
		x, sender, target, senderConn, targetConn := meterPair(t, meterCaps, meterCaps)
		result := startMeter(x, x.ctx, sender.nodeID, target.nodeID)
		serve := waitSpeed(targetConn, speedStepServeMeter)
		replyPortCommand(targetConn, serve.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"port": "40124"}})
		run := waitSpeed(senderConn, speedStepRunMeter)
		replyPortCommand(senderConn, run.RequestId, &agentv1.CommandResult{Error: agentError})
		stop := waitSpeed(targetConn, 3)
		replyPortCommand(targetConn, stop.RequestId, &agentv1.CommandResult{Ok: true})
		got := awaitMeter(t, result)
		if got.Error != want || got.DownMbitS != 0 {
			t.Errorf("%q: result = %+v, want %q", agentError, got, want)
		}
		noAddress(t, "the result", fmt.Sprintf("%+v", got))
	}
}

func TestNodeSpeedTargetThatCannotServeIsAnErrorAndNothingRuns(t *testing.T) {
	x, sender, target, senderConn, targetConn := meterPair(t, meterCaps, meterCaps)
	result := startMeter(x, x.ctx, sender.nodeID, target.nodeID)
	serve := waitSpeed(targetConn, speedStepServeMeter)
	replyPortCommand(targetConn, serve.RequestId, &agentv1.CommandResult{Error: "busy"})
	if got := awaitMeter(t, result); got.Error != "busy" {
		t.Fatalf("result = %+v, want busy", got)
	}
	for _, c := range []*conn{senderConn} {
		select {
		case m := <-c.in:
			if m.GetSpeedTest() != nil {
				t.Fatalf("the sender was sent %v although the target did not serve", m)
			}
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func TestNodeSpeedRefusesAnOldAgentOnEitherEndAndSendsItNothing(t *testing.T) {
	x, _ := newL3Env(t)
	modern, modernConn := addPortCheckPeer(x, "modern", "provider-a", "TR", meterCaps...)
	old, oldConn := addPortCheckPeer(x, "old", "provider-b", "DE", agentcap.Speed, agentcap.SpeedChannel) // the agent before the meter
	x.exec(`UPDATE node SET address = '203.0.113.10' WHERE id = ?`, modern.nodeID)
	for _, test := range []struct {
		name     string
		from, to string
	}{{"old sender", old.nodeID, modern.nodeID}, {"old target", modern.nodeID, old.nodeID}} {
		if got := awaitMeter(t, startMeter(x, x.ctx, test.from, test.to)); got.Error != "agent_too_old" {
			t.Fatalf("%s: %+v", test.name, got)
		}
	}
	for _, c := range []*conn{oldConn, modernConn} {
		timer := time.After(200 * time.Millisecond)
	wait:
		for {
			select {
			case m := <-c.in:
				if m.GetSpeedTest() != nil {
					t.Fatalf("an agent was sent a speed command that one end cannot take: %v", m)
				}
			case <-timer:
				break wait
			}
		}
	}
	// the request layer names the capability of each step too: a meter step is not a speed/1 or speed-channel/1 one
	for size, want := range map[uint32]string{1: agentcap.Speed, 2: agentcap.Speed, 4: agentcap.SpeedChannel, 5: agentcap.SpeedChannel, speedStepServeMeter: agentcap.SpeedMeter, speedStepRunMeter: agentcap.SpeedMeter} {
		frame := &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_SpeedTest{SpeedTest: &agentv1.UdpSend{Size: size}}}
		if capability, _ := requestCapability(frame, false); capability != want {
			t.Errorf("step %d needs %q, got %q", size, capability, want)
		}
	}
}

func TestNodeSpeedOneTestAtATimeOnANodeAndNotWithAPathSpeed(t *testing.T) {
	x, sender, target, _, targetConn := meterPair(t, meterCaps, meterCaps)
	first := startMeter(x, x.ctx, sender.nodeID, target.nodeID)
	waitSpeed(targetConn, speedStepServeMeter) // the first meter holds both nodes and waits for the target
	if got := awaitMeter(t, startMeter(x, x.ctx, sender.nodeID, target.nodeID)); got.Error != "busy" {
		t.Errorf("a second meter on the same pair = %+v, want busy", got)
	}
	// a path_speed on the same target is refused the same way (the set of busy nodes is shared)
	if _, err := x.f.startSpeed(x.ctx, "nod_other", target.nodeID); err == nil || !strings.Contains(err.Error(), "already runs") {
		t.Errorf("a path speed while a meter runs = %v, want a refusal", err)
	}
	_ = first // it ends with the test's context
}

func TestParseMeterResultRefusesFiguresThatMakeNoSense(t *testing.T) {
	good := honestMeterAnswer()
	if r, ok := parseMeterResult(good); !ok || r.DownMbitS != 412.3 {
		t.Fatalf("the honest answer = %+v, %v", r, ok)
	}
	with := func(key, value string) map[string]string {
		p := honestMeterAnswer()
		if value == "" {
			delete(p, key)
		} else {
			p[key] = value
		}
		return p
	}
	for name, p := range map[string]map[string]string{
		"empty":          {},
		"a missing rate": with("up_mbit_s", ""),
		"a rate of zero": with("down_mbit_s", "0"),
		"nan":            with("down_mbit_s", "NaN"),
		"an absurd rate": with("down_mbit_s", "9999999"),
		"a rate that is not the bytes over the time": with("down_mbit_s", "900"),
		"more bytes than asked":                      with("down_bytes", strconv.Itoa(65<<20)),
		"no bytes":                                   with("up_bytes", "0"),
		"no time":                                    with("up_ms", "0"),
		"a time past the limit":                      with("up_ms", "999999"),
		"no ping":                                    with("rtt_us", "x"),
		"a ping of minutes":                          with("rtt_us", "999999999999"),
		"no pings answered":                          with("pings", "0"),
		"more pings than asked":                      with("pings", "11"),
	} {
		if r, ok := parseMeterResult(p); ok {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
}
