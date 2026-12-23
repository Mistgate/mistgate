package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	core "github.com/mistgate/mistgate-dns/resolver"
	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/doctor"
	"github.com/mistgate/mistgate/internal/node/hostctl"
)

type checkAnswer struct {
	fallback bool
	took     time.Duration
	err      error
}

// fakeCheck is the resolver's self check: one answer of the script per call, the last one repeating.
type fakeCheck struct {
	mu      sync.Mutex
	answers []checkAnswer // none = all is well
	calls   int
	hold    chan struct{} // while set, a call waits for it to close
}

func (f *fakeCheck) check(ctx context.Context) (core.Check, error) {
	f.mu.Lock()
	f.calls++
	var a checkAnswer
	if len(f.answers) > 0 {
		a = f.answers[min(f.calls, len(f.answers))-1]
	}
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return core.Check{}, ctx.Err()
		}
	}
	return core.Check{Fallback: a.fallback, Took: a.took}, a.err
}

func (f *fakeCheck) called() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// release lets the calls that wait go on, and holds no more.
func (f *fakeCheck) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.hold)
	f.hold = nil
}

// checkClock takes the place of time.After for the check loop: the test sees every pause asked and ends it.
type checkClock struct{ asked chan checkPause }

type checkPause struct {
	d    time.Duration
	fire chan time.Time
}

func newCheckClock() *checkClock { return &checkClock{asked: make(chan checkPause, 64)} }

func (c *checkClock) after(d time.Duration) <-chan time.Time {
	p := checkPause{d, make(chan time.Time, 1)}
	c.asked <- p
	return p.fire
}

// next is the pause the loop asks for now, which has to be d long.
func (c *checkClock) next(t *testing.T, d time.Duration) checkPause {
	t.Helper()
	select {
	case p := <-c.asked:
		if p.d != d {
			t.Fatalf("a pause of %v, want %v", p.d, d)
		}
		return p
	case <-time.After(8 * time.Second):
		t.Fatalf("no pause of %v", d)
		return checkPause{}
	}
}

func endPause(p checkPause) { p.fire <- time.Now() }

// checkedNode is a running node with the fake check and clock.
func checkedNode(t *testing.T, f *fakeCheck) (*harness, *checkClock) {
	t.Helper()
	c := newCheckClock()
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(cfg *Config) { cfg.ResolverCheck = f.check }})
	h.a.sweepEvery, h.a.resolverAfter = time.Hour, c.after
	h.start()
	h.waitConnected()
	return h, c
}

func wantCheck(t *testing.T, h *harness, step string, mode pb.ResolverMode, check pb.ResolverCheck, code string) {
	t.Helper()
	r := h.a.resolverReport(0)
	if r == nil || r.Mode != mode || r.Check != check || r.ErrorCode != code {
		t.Errorf("%s: %v, want mode %v, check %v, code %q", step, r, mode, check, code)
	}
}

func checking(h *harness) bool {
	h.a.health.mu.Lock()
	defer h.a.health.mu.Unlock()
	return h.a.health.running
}

// Off and never marked, nothing runs, and a batch is byte for byte that of a build without the resolver.
func TestResolverHealthOfANodeThatNeverHadIt(t *testing.T) {
	f, c := &fakeCheck{}, newCheckClock()
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(cfg *Config) {
		cfg.ResolverCheck = f.check
		cfg.ResolverTake = func() core.Counters { return core.Counters{} } // nothing was ever asked
	}})
	h.a.sweepEvery, h.a.statsEvery, h.a.resolverAfter = time.Hour, time.Hour, c.after // no batch but the test's own
	h.start()
	h.waitConnected()
	pushSettings(t, h, 1, &pb.NodeSettings{})
	pushSettings(t, h, 2, &pb.NodeSettings{DnsResolvers: []string{"192.0.2.1"}})
	batch := func() []byte {
		t.Helper()
		b := h.a.buildBatch(t.Context(), time.Unix(1000, 0), time.Unix(1010, 0))
		b.Host, b.Journal = nil, nil // what the machine measures differs from call to call
		raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	with := batch()
	if checking(h) || f.called() != 0 || len(c.asked) != 0 {
		t.Errorf("loop %v, %d checks", checking(h), f.called())
	}
	h.a.cfg.ResolverCheck, h.a.cfg.ResolverTake = nil, nil
	if without := batch(); !bytes.Equal(with, without) {
		t.Errorf("the batches differ: %d and %d bytes", len(with), len(without))
	}
}

const (
	modeSelf      = pb.ResolverMode_RESOLVER_MODE_SELF
	modeServers   = pb.ResolverMode_RESOLVER_MODE_SERVERS
	modeStandby   = pb.ResolverMode_RESOLVER_MODE_STANDBY
	checkPending  = pb.ResolverCheck_RESOLVER_CHECK_PENDING
	checkOK       = pb.ResolverCheck_RESOLVER_CHECK_OK
	checkFallback = pb.ResolverCheck_RESOLVER_CHECK_FALLBACK
	checkFailed   = pb.ResolverCheck_RESOLVER_CHECK_FAILED
)

// Once a minute; a bad result is asked again after 5 seconds, and the second word is the one reported.
func TestResolverCheckIsConfirmed(t *testing.T) {
	slow := checkAnswer{err: errors.New("unavailable"), took: 3 * time.Second}
	quick := checkAnswer{err: errors.New("unavailable"), took: 10 * time.Millisecond}
	around := checkAnswer{fallback: true, took: time.Second}
	f := &fakeCheck{answers: []checkAnswer{slow, {}, quick, slow, around, around, around, {took: 40 * time.Millisecond}}}
	h, c := checkedNode(t, f)
	pushSettings(t, h, 1, &pb.NodeSettings{NodeResolverEnabled: true})

	again := c.next(t, 5*time.Second)
	wantCheck(t, h, "one bad result", modeSelf, checkPending, "")
	endPause(again)
	minute := c.next(t, time.Minute)
	wantCheck(t, h, "one lost, then well", modeSelf, checkOK, "")

	endPause(minute)
	endPause(c.next(t, 5*time.Second))
	minute = c.next(t, time.Minute)
	wantCheck(t, h, "bad twice", modeSelf, checkFailed, "probe_timeout")

	endPause(minute)
	endPause(c.next(t, 5*time.Second))
	minute = c.next(t, time.Minute)
	wantCheck(t, h, "through the fallback twice", modeSelf, checkFallback, "")

	endPause(minute)
	endPause(c.next(t, 5*time.Second))
	c.next(t, time.Minute)
	wantCheck(t, h, "through the fallback once", modeSelf, checkOK, "")
	if r := h.a.resolverReport(0); r.LatencyMs != 40 || r.CheckedUnix == 0 {
		t.Errorf("latency %d, checked %d", r.LatencyMs, r.CheckedUnix)
	}
	if got := f.called(); got != 8 {
		t.Errorf("%d checks", got)
	}
}

// A check that hangs holds nothing up; a switch is checked at once, and a result of the mode before is not reported.
func TestResolverCheckFollowsTheSwitches(t *testing.T) {
	f := &fakeCheck{hold: make(chan struct{})}
	h, c := checkedNode(t, f)
	pushSettings(t, h, 1, &pb.NodeSettings{NodeResolverEnabled: true}) // the apply answers while the check hangs
	eventually(t, func() bool { return f.called() == 1 }, "the first check")
	wantCheck(t, h, "no check finished", modeSelf, checkPending, "")
	pushSettings(t, h, 2, &pb.NodeSettings{NodeResolverEnabled: true, DnsResolvers: []string{"192.0.2.1"}})
	wantCheck(t, h, "switched while checking", modeServers, checkPending, "")
	f.release()
	c.next(t, time.Minute)
	if got := f.called(); got != 2 {
		t.Errorf("%d checks after the switch", got)
	}
	wantCheck(t, h, "checked again", modeServers, checkOK, "")

	// The next switch is checked at once, the minute of the one before is not waited for.
	pushSettings(t, h, 3, &pb.NodeSettings{NodeResolverEnabled: true})
	c.next(t, time.Minute)
	wantCheck(t, h, "switched", modeSelf, checkOK, "")

	pushSettings(t, h, 4, &pb.NodeSettings{})
	eventually(t, func() bool { return !checking(h) }, "the loop to end")
	if r := h.a.resolverReport(0); r != nil {
		t.Errorf("off and not marked: %v", r)
	}
	calls := f.called()
	pushSettings(t, h, 5, &pb.NodeSettings{NodeResolverStandby: true})
	c.next(t, time.Minute)
	wantCheck(t, h, "standby", modeStandby, checkOK, "")
	if r := h.a.resolverReport(0); !r.AddressGiven || f.called() != calls+1 {
		t.Errorf("report %v after %d more checks", r, f.called()-calls)
	}
}

// A switch during the 5 seconds is not waited out, and a switch-off sends no second check. What changes nothing of the
// resolver leaves the pause as it was.
func TestResolverPauseHearsTheSwitch(t *testing.T) {
	f := &fakeCheck{answers: []checkAnswer{{err: errors.New("unavailable")}}}
	h, c := checkedNode(t, f)
	heard := func() { eventually(t, func() bool { return len(h.a.health.wake) == 0 }, "the loop to hear it") }
	pushSettings(t, h, 1, &pb.NodeSettings{NodeResolverEnabled: true})
	c.next(t, 5*time.Second) // never ended
	pushSettings(t, h, 2, &pb.NodeSettings{NodeResolverEnabled: true, DnsResolvers: []string{"192.0.2.1"}})
	again := c.next(t, 5*time.Second) // the new mode was checked at once
	if got := f.called(); got != 2 {
		t.Errorf("%d checks after the switch", got)
	}
	pushSettings(t, h, 3, &pb.NodeSettings{NodeResolverEnabled: true, DnsResolvers: []string{"192.0.2.1"}, StatsIntervalS: 30})
	heard()
	endPause(again)
	minute := c.next(t, time.Minute) // the same pause went on: no other was asked for
	wantCheck(t, h, "the second word", modeServers, checkFailed, "probe_failed")
	if got := f.called(); got != 3 {
		t.Errorf("%d checks", got)
	}

	endPause(minute)
	c.next(t, 5*time.Second)
	calls := f.called()
	pushSettings(t, h, 4, &pb.NodeSettings{})
	eventually(t, func() bool { return !checking(h) }, "the loop to end")
	if got := f.called(); got != calls {
		t.Errorf("%d checks after a switch-off", got-calls)
	}
}

// The panel drops a node's report on a batch without it, so the first batch after a start has it already, from the saved
// settings, before any check has finished.
func TestResolverReportIsInTheFirstBatch(t *testing.T) {
	for name, tc := range map[string]struct {
		st    *pb.NodeSettings
		mode  pb.ResolverMode
		given bool
	}{
		"on":             {&pb.NodeSettings{NodeResolverEnabled: true}, modeSelf, false},
		"on, marked":     {&pb.NodeSettings{NodeResolverEnabled: true, NodeResolverStandby: true, DnsResolvers: []string{"192.0.2.1"}}, modeServers, true},
		"off and marked": {&pb.NodeSettings{NodeResolverStandby: true}, modeStandby, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeCheck{hold: make(chan struct{})}
			h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) { c.ResolverCheck = f.check }})
			t.Cleanup(f.release)
			m := newModel()
			m.revision, m.settings = 1, tc.st
			if err := saveState(h.dir, m); err != nil {
				t.Fatal(err)
			}
			h.panel.srv.Close() // the batches wait in the queue
			h.a.statsEvery = 20 * time.Millisecond
			h.start()
			var first *pb.StatsBatch
			eventually(t, func() bool {
				for _, msg := range h.a.out.after(0) {
					if first = msg.GetStats(); first != nil {
						return true
					}
				}
				return false
			}, "the first batch")
			if r := first.Resolver; r == nil || r.Mode != tc.mode || r.Check != checkPending || r.AddressGiven != tc.given || r.ErrorCode != "" {
				t.Errorf("first batch: %v", r)
			}
		})
	}
}

// What the last reconcile could not put up is said while there is a tunnel to miss it, and only then.
func TestResolverReportsWhatTheTunnelsMiss(t *testing.T) {
	f, ok := &fakeSockets{}, &fakeCheck{}
	x, apply := resolverNode(t, f, func(a *Agent) { a.cfg.ResolverCheck = ok.check })
	a := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	b := awgInb("inb_b", 40001, "10.66.8", "direct", awgCred("c2"))
	b.Spec.Tunnel.AddrV6 = "fd66:66:0:2::1/64" // tunnels may not overlap
	var rev uint64
	step := func(name, code string, inbounds ...*pb.InboundState) {
		t.Helper()
		rev++
		apply(rev, true, inbounds...)
		if r := x.a.resolverReport(0); r == nil || r.ErrorCode != code {
			t.Errorf("%s: %v, want the code %q", name, r, code)
		}
	}
	busy := []uint16{15353, 16353, 17353, 18353}
	refused := errors.New("nft: refused")
	ufw := func(err error) {
		x.host.mu.Lock()
		defer x.host.mu.Unlock()
		x.host.udpErr = err
	}
	redirect := func(err error) {
		x.tun.tmu.Lock()
		defer x.tun.tmu.Unlock()
		x.tun.dnsErr = err
	}
	step("well", "", a)
	f.hold(busy...)
	step("no free ports", "listen_failed", a)
	step("no free ports and no tunnel left", "")
	f.hold()
	step("free again", "", a)
	f.mu.Lock()
	f.deaf = netip.MustParseAddr("10.66.8.1")
	f.mu.Unlock()
	step("a socket on one of two tunnels only", "listen_failed", a, b)
	f.mu.Lock()
	f.deaf = netip.Addr{}
	f.mu.Unlock()
	x.tun.setErr(refused)
	step("the tunnel table refused", "firewall_failed", a)
	x.tun.setErr(nil)
	step("taken again", "", a)
	redirect(refused)
	step("the redirect refused", "firewall_failed", a)
	step("the last tunnel gone and its redirect not deleted", "")
	step("and at the next pass", "")
	redirect(nil)
	ufw(fmt.Errorf("ufw allow: %w", hostctl.ErrResolverRules))
	step("UFW refused the ports", "firewall_failed", a)
	ufw(errors.New("another listener's rule"))
	step("UFW failed elsewhere", "", a)
}

func TestResolverReportsTheBlockList(t *testing.T) {
	sink, f := &blocklistSink{}, &fakeCheck{}
	raw := gzipped(t, []byte(blocklistHead+"ads.example.com\ntrack.example.com\n# a comment\n@ok.example.com\n"))
	h := blocklistHarness(t, sink)
	h.a.cfg.ResolverCheck = f.check
	serveBlocklist(h.panel, raw)
	h.panel.settings.Store(blocklistSettings(true, raw))
	h.start()
	h.waitConnected()
	names := func() uint32 {
		if r := h.a.resolverReport(0); r != nil {
			return r.BlockNames
		}
		return 0
	}
	eventually(t, func() bool { return names() == 2 }, "the fetched list")
	if at := h.a.resolverReport(0).BlockUpdatedUnix; at < time.Now().Add(-time.Hour).Unix() {
		t.Errorf("updated %d", at)
	}
	off := blocklistSettings(false, raw)
	off.NodeResolverStandby = true
	pushSettings(t, h, 1, off)
	// The list leaves the report's memory with the resolver's, not only the report of a standby.
	eventually(t, func() bool {
		h.a.health.mu.Lock()
		defer h.a.health.mu.Unlock()
		return h.a.health.names == 0
	}, "the list to be forgotten")
	if r := h.a.resolverReport(0); r == nil || r.BlockNames != 0 || r.BlockUpdatedUnix != 0 {
		t.Errorf("standby blocks nothing: %v", r)
	}
	pushSettings(t, h, 2, blocklistSettings(true, raw))
	eventually(t, func() bool { return names() == 2 }, "the list after the switch")

	// From the disk after a restart, with the time the agent got it.
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
	stored := time.Unix(1700000000, 0)
	if err := os.Chtimes(filepath.Join(h.dir, blocklistFileName), stored, stored); err != nil {
		t.Fatal(err)
	}
	h.a = h.newAgent()
	h.a.sweepEvery, h.a.cfg.ResolverCheck = time.Hour, f.check
	h.panel.srv.Close()
	h.start()
	eventually(t, func() bool { return names() == 2 }, "the stored list")
	if at := h.a.resolverReport(0).BlockUpdatedUnix; at != stored.Unix() {
		t.Errorf("updated %d, stored %d", at, stored.Unix())
	}
}

// The counters are taken once a minute of batches, and what is taken goes into that one batch.
func TestResolverCountersOnceAMinute(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	var taken int
	var next core.Counters
	h.a.cfg.ResolverTake = func() core.Counters { taken++; return next }
	start := time.Unix(1_000_000, 0)
	batch := func(after time.Duration) *pb.ResolverCounters {
		return h.a.buildBatch(t.Context(), start, start.Add(after)).ResolverCounters
	}
	next = core.Counters{Queries: 9, Hits: 4, Blocked: 3, Fallbacks: 2, SERVFAIL: 1}
	got := batch(10 * time.Second)
	if got == nil || got.Queries != 9 || got.CacheHits != 4 || got.Blocked != 3 || got.Fallbacks != 2 || got.Servfail != 1 {
		t.Errorf("counters %v", got)
	}
	for _, after := range []time.Duration{20 * time.Second, 69 * time.Second} {
		if c := batch(after); c != nil || taken != 1 {
			t.Errorf("after %v: %v, taken %d times", after, c, taken)
		}
	}
	next = core.Counters{Queries: 1}
	if c := batch(70 * time.Second); c == nil || c.Queries != 1 || taken != 2 {
		t.Errorf("a minute later: %v, taken %d times", c, taken)
	}
	next = core.Counters{}
	if c := batch(3 * time.Minute); c != nil || taken != 3 {
		t.Errorf("nothing done: %v, taken %d times", c, taken)
	}
}

func TestDoctorSeesTheNodeResolver(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	h.a.cfg.ResolverCheck = (&fakeCheck{}).check
	look := h.a.doctorEnv().NodeResolver
	if got, ok := look(); ok {
		t.Fatalf("off and not marked: %+v", got)
	}
	h.a.settings.Store(&pb.NodeSettings{NodeResolverEnabled: true})
	if got, ok := look(); !ok || got.Mode != "self" || got.Check != "pending" || !got.Checked.IsZero() || got.AddressGiven {
		t.Fatalf("before the first check: %+v %v", got, ok)
	}
	_, key := h.a.resolverMode()
	h.a.health.mu.Lock()
	h.a.health.of, h.a.health.check, h.a.health.took, h.a.health.at, h.a.health.names = key, checkFailed, 40*time.Millisecond, time.Unix(1700000000, 0), 7
	h.a.health.code = "probe_failed"
	h.a.health.mu.Unlock()
	got, _ := look()
	if got.Check != "failed" || got.ErrorCode != "probe_failed" || got.Latency != 40*time.Millisecond || got.Checked.Unix() != 1700000000 || got.BlockNames != 7 {
		t.Fatalf("after a check: %+v", got)
	}
}

// The restart is over when a new check is, and an end of the wait for it (the panel's link broke) does not leave the
// resolver without its sockets.
func TestDoctorRestartsTheNodeResolver(t *testing.T) {
	f, ck, c := &fakeSockets{}, &fakeCheck{}, newCheckClock()
	begun, gate := make(chan struct{}, 8), make(chan struct{})
	x, apply := resolverNode(t, f, func(a *Agent) {
		a.cfg.ResolverCheck, a.resolverAfter = ck.check, c.after
		a.cfg.ResolverRestart = func() {
			begun <- struct{}{}
			<-gate
			f.restart()
		}
	})
	tunnel := awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1"))
	apply(1, true, tunnel)
	c.next(t, time.Minute)

	limit, stop := context.WithTimeout(t.Context(), 30*time.Second) // only against a hang
	defer stop()
	ctx, cancel := context.WithCancel(limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- x.a.doctorRestartResolver(ctx) }()
	select {
	case <-begun:
	case <-limit.Done():
		t.Fatal("the worker never began")
	}
	cancel() // the worker is in the middle of it
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("the wait ended with %v", err)
	}
	close(gate)
	c.next(t, time.Minute)
	wantCheck(t, x.harness, "the wait was given up", modeSelf, checkOK, "")
	if all, at := x.ord.all(), x.ord.index("restart"); at < 0 || !slices.Contains(all[:at], "retry") || !slices.Contains(all[at:], "sockets:1") || ck.called() != 2 {
		t.Errorf("the sockets did not open again, or refused rules wait: %v, %d checks", all, ck.called())
	}

	// The panel gives the node servers while the check runs: its result is of the old way, the next one counts.
	held := func(calls int) { // a restart up to its check, which waits for release
		t.Helper()
		ck.mu.Lock()
		ck.hold = make(chan struct{})
		ck.mu.Unlock()
		go func() { done <- x.a.doctorRestartResolver(limit) }()
		eventually(t, func() bool { return ck.called() == calls }, "the new check")
	}
	held(3)
	select {
	case err := <-done:
		t.Fatalf("it came back before the check was over: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	ds := fullState(2, tunnel)
	ds.Settings = &pb.NodeSettings{NodeResolverEnabled: true, DnsResolvers: []string{"192.0.2.1"}}
	mustApply(t, x.panel, ds)
	ck.release()
	if err := <-done; err != nil || ck.called() != 4 {
		t.Errorf("switched meanwhile: %v after %d checks", err, ck.called())
	}
	wantCheck(t, x.harness, "switched meanwhile", modeServers, checkOK, "")

	if err := x.a.doctorRestartResolver(limit); err != nil || ck.called() != 5 {
		t.Errorf("restarted: %v after %d checks", err, ck.called())
	}
	// What a sweep could not put up is told without waiting for a check.
	f.hold(15353, 16353, 17353, 18353)
	x.a.jobs <- job{sweep: true}
	for code := ""; code != doctor.CodeNodeResolverTunnels; { // after the reports of the checks above
		code = nextDoctor(t, x.harness).Results[0].DetailCode
	}
	f.hold()
	held(6)
	apply(3, false)
	ck.release()
	if err := <-done; err == nil || limit.Err() != nil {
		t.Errorf("switched off meanwhile: %v", err)
	}
	if err := x.a.doctorRestartResolver(limit); err == nil || limit.Err() != nil {
		t.Errorf("a resolver that is off: %v", err)
	}
}

// The panel hears at once what became of the resolver, and nothing while it stays as it is.
func TestDoctorReportFollowsTheNodeResolver(t *testing.T) {
	bad := checkAnswer{err: errors.New("unavailable")}
	ck, c := &fakeCheck{answers: []checkAnswer{{}, bad, bad, bad, bad, {}}}, newCheckClock()
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(cfg *Config) {
		cfg.ResolverCheck, cfg.ResolverRestart = ck.check, func() {}
	}})
	h.a.sweepEvery, h.a.resolverAfter = time.Hour, c.after
	h.start()
	h.waitConnected()
	word := func(want string) {
		t.Helper()
		r := nextDoctor(t, h)
		if !r.Partial || r.RequestId != "" || resultIDs(r) != doctor.CheckNodeResolver || r.Results[0].DetailCode != want {
			t.Fatalf("report %v, want %s", r, want)
		}
	}
	pushSettings(t, h, 1, &pb.NodeSettings{NodeResolverEnabled: true})
	minute := c.next(t, time.Minute)
	word(doctor.CodeNodeResolverOK)
	endPause(minute)
	endPause(c.next(t, 5*time.Second))
	c.next(t, time.Minute)
	word(doctor.CodeNodeResolverDown)

	fix := &pb.ConnectResponse{Message: &pb.ConnectResponse_ApplyFix{ApplyFix: &pb.ApplyFix{RequestId: "req_fix", FixId: doctor.FixRestartResolver}}}
	h.panel.send(fix)
	endPause(c.next(t, 5*time.Second))
	c.next(t, time.Minute)
	if r := h.panel.nextCmd(); r.Ok || r.RequestId != "req_fix" {
		t.Fatalf("a restart that did not help: %+v", r)
	}
	word(doctor.CodeNodeResolverDown) // the agent looks again only after a fix that helped: this is the new check's word
	h.panel.send(fix)
	if r := h.panel.nextCmd(); !r.Ok || r.RequestId != "req_fix" || r.Affected != 1 {
		t.Fatalf("the fix: %+v", r)
	}
	word(doctor.CodeNodeResolverOK) // the change
	word(doctor.CodeNodeResolverOK) // the look after every fix
	endPause(c.next(t, time.Minute))
	c.next(t, time.Minute)
	select {
	case r := <-h.panel.doctors:
		t.Fatalf("nothing changed: %v", r)
	case <-time.After(200 * time.Millisecond):
	}
	pushSettings(t, h, 2, &pb.NodeSettings{})
	word(doctor.CodeNodeResolverOff)
}
