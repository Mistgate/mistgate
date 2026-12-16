package agent

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// speed-meter/1: ping, jitter, upload and download over one connection (agent.proto "SPEED METER"), over loopback.

var meterToken = []byte("meter-token-0123")

func meterMessage(id string, step uint32, host string, port, mb, seconds uint32, token []byte) *pb.ConnectResponse {
	return channelMessage(id, step, host, port, mb, seconds, token, false)
}

func TestSpeedMeterCapabilityIsAdvertised(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	if got := (<-h.panel.hellos).Capabilities; !contains(got, "speed-meter/1") {
		t.Fatalf("capabilities %v do not list speed-meter/1", got)
	}
}

func TestMeterMovesBothWaysWithinTheCapAndTheTargetAgreesOnTheUpload(t *testing.T) {
	ln := channelListener(t)
	type served struct{ err error }
	ch := make(chan served, 1)
	go func() {
		ch <- served{serveMeter(context.Background(), ln, meterToken, 8<<20, time.Second, 5*time.Second)}
	}()
	res, err := runMeter(context.Background(), ln.Addr().String(), meterToken, 8<<20, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.rtts) != meterPings || res.upBytes != 8<<20 || res.downBytes != 8<<20 || res.upDur <= 0 || res.downDur <= 0 {
		t.Fatalf("result %+v", res)
	}
	if s := <-ch; s.err != nil {
		t.Fatalf("the target ended with %v", s.err)
	}
	median, jitter := rttStats(res.rtts)
	if median < 0 || jitter < 0 { // loopback is faster than the clock of some systems
		t.Errorf("ping %v, jitter %v", median, jitter)
	}
	// one connection only: the listener is closed after it
	if c, err := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond); err == nil {
		c.Close()
		t.Error("the listener still accepts after its connection")
	}
}

func TestMeterWindowEndsTheTransferWhateverTheCap(t *testing.T) {
	ln := channelListener(t)
	go serveMeter(context.Background(), ln, meterToken, unbounded, 300*time.Millisecond, 5*time.Second)
	begin := time.Now()
	res, err := runMeter(context.Background(), ln.Addr().String(), meterToken, unbounded, 300*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begin); took > 3*time.Second {
		t.Errorf("a meter with a 300 ms window took %v", took)
	}
	if res.upBytes <= 0 || res.downBytes <= 0 || res.upDur > 2*time.Second || res.downDur > 2*time.Second {
		t.Errorf("result %+v", res)
	}
}

func TestMeterListenerServesOnlyTheTokenAndStrangersDoNotUseItUp(t *testing.T) {
	ln := channelListener(t)
	done := make(chan error, 1)
	go func() {
		done <- serveMeter(context.Background(), ln, meterToken, 8<<20, 500*time.Millisecond, 5*time.Second)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("0123456789abcdef")) // a wrong token
	if closed, n := closedWithin(c, 2*time.Second); !closed || n != 0 {
		t.Errorf("a wrong token: closed=%v, %d bytes served", closed, n)
	}
	c.Close()
	c, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte("x")) // a stranger that hangs up before the token is complete
	c.Close()
	// the real sender still gets in
	if _, err := runMeter(context.Background(), ln.Addr().String(), meterToken, 8<<20, 500*time.Millisecond); err != nil {
		t.Fatalf("the sender after two strangers: %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("the target ended with %v", err)
	}
}

func TestMeterTargetEndsWithItsContextAndItsLimit(t *testing.T) {
	ln := channelListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveMeter(ctx, ln, meterToken, 8<<20, time.Second, 30*time.Second) }()
	time.Sleep(50 * time.Millisecond)
	cancel() // the panel's session ended or a stop came
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the target kept listening after its context ended")
	}
	ln2 := channelListener(t)
	start := time.Now()
	if err := serveMeter(context.Background(), ln2, meterToken, 8<<20, time.Second, 300*time.Millisecond); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("a listener nobody connected to: err=%v after %v, want an error at its limit", err, time.Since(start))
	}
}

func TestMeterRunCancelsWithItsContext(t *testing.T) {
	ln := channelListener(t) // accepts and says nothing: the ping is never answered
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(5 * time.Second)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := runMeter(ctx, ln.Addr().String(), meterToken, 8<<20, time.Second)
		errc <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("a cancelled meter answered")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the meter did not stop when its context ended")
	}
}

func TestMeterRunCommandThroughTheHandlerAnswersTheFigures(t *testing.T) {
	ln := channelListener(t)
	go serveMeter(context.Background(), ln, meterToken, 8<<20, time.Second, 10*time.Second)
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.panel.send(meterMessage("run", speedStepRunMeter, "127.0.0.1", uint32(ln.Addr().(*net.TCPAddr).Port), 8, 20, meterToken))
	r := h.panel.nextCmd()
	if !r.Ok {
		t.Fatalf("run answered %+v", r)
	}
	for _, key := range []string{"down_mbit_s", "up_mbit_s", "down_bytes", "up_bytes", "down_ms", "up_ms", "connect_ms", "rtt_us", "jitter_us", "pings"} {
		if _, err := strconv.ParseFloat(r.Params[key], 64); err != nil {
			t.Errorf("%s = %q", key, r.Params[key])
		}
	}
	if r.Params["up_bytes"] != strconv.Itoa(8<<20) || r.Params["down_bytes"] != strconv.Itoa(8<<20) || r.Params["pings"] != strconv.Itoa(meterPings) {
		t.Errorf("answer %+v", r.Params)
	}
}

func TestMeterServeAndStopThroughTheHandler(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.panel.send(meterMessage("serve", speedStepServeMeter, "", 0, 8, 20, meterToken))
	serve := h.panel.nextCmd()
	port, err := strconv.Atoi(serve.Params["port"])
	if !serve.Ok || err != nil || port == 0 {
		t.Fatalf("serve answered %+v", serve)
	}
	// one test at a time
	h.panel.send(meterMessage("again", speedStepServeMeter, "", 0, 8, 20, meterToken))
	if r := h.panel.nextCmd(); r.Ok || r.Error != "busy" {
		t.Fatalf("a second serve answered %+v, want busy", r)
	}
	// a stop with another token leaves it armed, with its own closes it
	h.panel.send(meterMessage("stop-other", 3, "", 0, 0, 0, []byte("0123456789abcdef")))
	h.panel.nextCmd()
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second); err != nil {
		t.Fatalf("a stop with a foreign token closed the listener: %v", err)
	} else {
		c.Close()
	}
	h.panel.send(meterMessage("stop", 3, "", 0, 0, 0, meterToken))
	if r := h.panel.nextCmd(); !r.Ok {
		t.Fatalf("stop answered %+v", r)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 200*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the listener still accepts after a stop with its token")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMeterRefusesWhatIsOutsideTheCapsAndTheWrongDestinations(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	for name, m := range map[string]*pb.ConnectResponse{
		"7 MB":          meterMessage("a", speedStepServeMeter, "", 0, 7, 20, meterToken),
		"65 MB":         meterMessage("b", speedStepServeMeter, "", 0, 65, 20, meterToken),
		"under 20 s":    meterMessage("c", speedStepServeMeter, "", 0, 8, 19, meterToken),
		"over 40 s":     meterMessage("d", speedStepServeMeter, "", 0, 8, 41, meterToken),
		"a short token": meterMessage("e", speedStepServeMeter, "", 0, 8, 20, []byte("short")),
		"run, no host":  meterMessage("f", speedStepRunMeter, "", 4000, 8, 20, meterToken),
		"run, no port":  meterMessage("g", speedStepRunMeter, "127.0.0.1", 0, 8, 20, meterToken),
	} {
		h.panel.send(m)
		if r := h.panel.nextCmd(); r.Ok || r.Error != "bad_params" {
			t.Errorf("%s: %+v, want bad_params", name, r)
		}
	}
	for _, host := range []string{"169.254.169.254", "0.0.0.0", "224.0.0.1"} {
		h.panel.send(meterMessage("host", speedStepRunMeter, host, 4000, 8, 20, meterToken))
		if r := h.panel.nextCmd(); r.Ok || r.Error != "unsupported_host" {
			t.Errorf("%s: %+v, want unsupported_host", host, r)
		}
	}
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	h.panel.send(meterMessage("closed", speedStepRunMeter, "127.0.0.1", uint32(port), 8, 20, meterToken))
	if r := h.panel.nextCmd(); r.Ok || r.Error != "refused" {
		t.Errorf("a closed port: %+v, want refused", r)
	}
}

func TestMeterIsBusyWhileABandwidthTestRuns(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.a.measuring.Store(true)
	defer h.a.measuring.Store(false)
	h.panel.send(meterMessage("busy", speedStepServeMeter, "", 0, 8, 20, meterToken))
	if r := h.panel.nextCmd(); r.Ok || r.Error != "busy" {
		t.Fatalf("answered %+v, want busy", r)
	}
}

func TestRTTStats(t *testing.T) {
	ms := time.Millisecond
	median, jitter := rttStats([]time.Duration{10 * ms, 20 * ms, 10 * ms, 40 * ms, 30 * ms})
	if median != 20*ms || jitter != 15*ms {
		t.Errorf("median %v jitter %v, want 20ms and 15ms", median, jitter)
	}
	if m, j := rttStats(nil); m != 0 || j != 0 {
		t.Errorf("no samples: %v %v", m, j)
	}
}
