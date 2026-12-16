//go:build !js

package fleet

import (
	"context"
	"crypto/rand"
	"math"
	"strconv"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The weekly speed measurement of a node to the fleet's own node in Russia (backend-checks-plan PR5; agent.proto "SPEED METER"). It
// is the path_speed machinery in a mode of its own: the target arms a listener for one connection with a one-time token, the sender
// moves the data and measures, and the listener is closed again whatever happens. The nodecheck service decides which node measures
// to which and when; this file does one run.
//
// The target's address stays here: it is read from the store and goes to the sender in the one command that has to dial it, and
// nowhere else (the result, the logs and the errors carry no address).

const (
	meterMB   = 64 // the volume cap of one direction, MiB: a run moves at most twice this (about 128 MiB)
	meterHard = 40 // the longest the whole meter may take, seconds; the listener's life too
	// meterRunWait is how long the sender's answer is waited for: the whole meter and a little more
	meterRunWait = (meterHard + 10) * time.Second
)

// NodeSpeedResult is what a meter run found. Error is "" or one of: node_offline, agent_too_old (an end that cannot run it),
// busy (a test already runs on a node, or the fleet's limit), unreachable (the target refused), no_route, timeout, canceled (ctx ended), failed.
type NodeSpeedResult struct {
	Error              string
	DownMbitS, UpMbitS float64
	PingMS, JitterMS   float64
	DownBytes, UpBytes uint64
	DurationMS         uint32
}

// holdSpeedPair takes both nodes for one meter: one test at a time on a node (path_speed and the channel measure share the set), and
// the fleet's limit on running probes. The returned function gives them back.
func (f *Fleet) holdSpeedPair(a, b string) (func(), bool) {
	p := &f.probes
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.speedBusy == nil {
		p.speedBusy = map[string]struct{}{}
	}
	if _, running := p.speedBusy[a]; running {
		return nil, false
	}
	if _, running := p.speedBusy[b]; running {
		return nil, false
	}
	if p.active >= maxActiveProbes {
		return nil, false
	}
	p.speedBusy[a], p.speedBusy[b] = struct{}{}, struct{}{}
	p.active++
	return func() {
		p.mu.Lock()
		delete(p.speedBusy, a)
		delete(p.speedBusy, b)
		p.active--
		p.mu.Unlock()
	}, true
}

// NodeSpeed measures from one node to another: ping and jitter, upload and download over one connection. Both are fleet nodes by id.
// It returns when the run is over; a cancelled ctx stops it on both ends.
func (f *Fleet) NodeSpeed(ctx context.Context, fromID, toID string) NodeSpeedResult {
	var res NodeSpeedResult
	fail := func(code string) NodeSpeedResult {
		res.Error = code
		return res
	}
	if fromID == "" || toID == "" || fromID == toID {
		return fail("failed")
	}
	release, ok := f.holdSpeedPair(fromID, toID)
	if !ok {
		return fail("busy")
	}
	defer release()

	from, err := f.probeNode(ctx, fromID)
	if err != nil {
		return fail("failed")
	}
	to, err := f.probeNode(ctx, toID)
	if err != nil {
		return fail("failed")
	}
	liveRows, err := f.Live(ctx)
	if err != nil {
		f.log.Warn("read live nodes for the speed meter", "code", "store_failed", "err", err)
		return fail("failed")
	}
	live := liveRowsByID(liveRows)
	fromLive, code := f.probeLive(live, from.ID, agentcap.SpeedMeter)
	if code == "" {
		_, code = f.probeLive(live, to.ID, agentcap.SpeedMeter)
	}
	if code != "" {
		return fail(code)
	}
	toLive := live[to.ID]
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fail("failed")
	}
	// the commands travel in the UdpSend message (agent.proto "SPEED METER" says what each field means there)
	step := func(size uint32, host string, port uint32, reqID string) *agentv1.ConnectResponse {
		u := &agentv1.UdpSend{RequestId: reqID, Host: host, Tag: token[:], Count: meterMB, Pps: meterHard, Size: size}
		if port != 0 {
			u.Ports = []uint32{port}
		}
		return &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_SpeedTest{SpeedTest: u}}
	}
	armed, err := f.commandWithLive(ctx, to.ID, speedServeWait, func(reqID string) *agentv1.ConnectResponse {
		return step(speedStepServeMeter, "", 0, reqID)
	}, &toLive)
	if err != nil {
		return fail(meterAbort(ctx))
	}
	if armed == nil || !armed.Ok {
		return fail(speedCommandError(armed))
	}
	// The meter fills the links of both nodes from here on: the capacity report must not read that hour's traffic as people's.
	defer func() {
		f.noteSpeedTest(ctx, from.ID)
		f.noteSpeedTest(ctx, to.ID)
	}()
	// whatever happens next, the target's listener is closed again: it lives for one connection or meterHard seconds otherwise
	defer func() {
		stop := func(id string, live *store.NodeLiveRow) {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), speedStopWait)
			defer cancel()
			_, _ = f.commandWithLive(stopCtx, id, speedStopWait, func(reqID string) *agentv1.ConnectResponse {
				return step(3, "", 0, reqID)
			}, live)
		}
		if ctx.Err() != nil {
			// cancelled: the sender may still be moving data and does not know the panel stopped waiting; each end is told on its own, so
			// one that does not answer does not hold the other up
			done := make(chan struct{})
			go func() { stop(from.ID, &fromLive); close(done) }()
			stop(to.ID, &toLive)
			<-done
			return
		}
		stop(to.ID, &toLive)
	}()
	port, err := strconv.ParseUint(armed.Params["port"], 10, 16)
	if err != nil || port == 0 {
		return fail("failed")
	}
	ran, err := f.commandWithLive(ctx, from.ID, meterRunWait, func(reqID string) *agentv1.ConnectResponse {
		return step(speedStepRunMeter, to.Address, uint32(port), reqID)
	}, &fromLive)
	if err != nil {
		return fail(meterAbort(ctx))
	}
	if ran == nil || !ran.Ok {
		return fail(speedCommandError(ran))
	}
	parsed, ok := parseMeterResult(ran.Params)
	if !ok {
		return fail("failed")
	}
	return parsed
}

// meterAbort is the code of a command that got no answer: the caller gave up (ctx), or the link did not answer.
func meterAbort(ctx context.Context) string {
	if ctx.Err() != nil {
		return "canceled"
	}
	return "failed"
}

// parseMeterResult reads the sender's numbers; a number that makes no sense is a failed run, never a figure. A figure must agree with
// the bytes and the time it comes from, and no volume is above what was asked.
func parseMeterResult(p map[string]string) (NodeSpeedResult, bool) {
	var r NodeSpeedResult
	num := func(key string, max uint64) (uint64, bool) {
		v, err := strconv.ParseUint(p[key], 10, 64)
		return v, err == nil && v <= max
	}
	direction := func(rate, bytesKey, msKey string) (mbit float64, bytes uint64, ms uint64, ok bool) {
		mbit, err := strconv.ParseFloat(p[rate], 64)
		bytes, okB := num(bytesKey, meterMB<<20)
		ms, okM := num(msKey, (meterHard+5)*1000)
		if err != nil || !okB || !okM || bytes == 0 || ms == 0 || math.IsNaN(mbit) || mbit <= 0 || mbit > maxBandwidthMbps {
			return 0, 0, 0, false
		}
		if calc := float64(bytes) * 8 / (float64(ms) / 1000) / 1e6; math.Abs(calc-mbit) > calc*0.05+0.2 {
			return 0, 0, 0, false
		}
		return math.Round(mbit*10) / 10, bytes, ms, true
	}
	down, downBytes, downMS, ok1 := direction("down_mbit_s", "down_bytes", "down_ms")
	up, upBytes, upMS, ok2 := direction("up_mbit_s", "up_bytes", "up_ms")
	rtt, ok3 := num("rtt_us", 10_000_000)
	jitter, ok4 := num("jitter_us", 10_000_000)
	pings, ok5 := num("pings", 10)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || pings == 0 {
		return r, false
	}
	r.DownMbitS, r.UpMbitS, r.DownBytes, r.UpBytes = down, up, downBytes, upBytes
	r.PingMS, r.JitterMS = math.Round(float64(rtt)/100)/10, math.Round(float64(jitter)/100)/10
	r.DurationMS = uint32(downMS + upMS)
	return r, true
}
