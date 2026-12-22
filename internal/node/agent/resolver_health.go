package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/doctor"
)

// The node resolver as the node sees it (agent.proto: StatsBatch.resolver and resolver_counters): a self check on a
// goroutine of its own, what the last reconcile could not put up, the block list and the counters. None of it runs on a
// node whose resolver is off and not marked, and no name and no client address is in any of it.
const (
	resolverCheckEvery   = time.Minute
	resolverCheckAgain   = 5 * time.Second  // a bad result is asked once more after this
	resolverCheckTimeout = 10 * time.Second // the core stops at 5 s by itself
	// The core has one word for all that fails: a check that took this long had no answer in time.
	resolverCheckSlow  = 2 * time.Second
	resolverCountEvery = time.Minute
)

// resolverHealth is what the agent knows of its node resolver. The check itself runs without the lock.
type resolverHealth struct {
	mu      sync.Mutex
	wake    chan struct{} // the settings changed
	running bool          // the check loop
	told    chan struct{} // closed, and replaced, when a check is over or the loop ends
	// How often the resolver was started again: a check of the one before does not stand for this one.
	restarts atomic.Uint64
	// The last check, and the mode it was of ("" = none).
	of    string
	check pb.ResolverCheck
	took  time.Duration
	at    time.Time
	code  string // of a failed check
	// What the last reconcile could not put up: sockets, the nft tables of the tunnels, the UFW rules.
	listenFault, tableFault, ufwFault bool
	names                             int // in the block list the resolver holds
	listAt                            time.Time
	counted                           time.Time // the end of the batch that last took the counters
}

// resolverMode says how the resolver answers now, with a key that changes with every switch and restart and with its servers.
// "" = it serves nothing: off and not marked, or a build without it.
func (a *Agent) resolverMode() (pb.ResolverMode, string) {
	on := a.NodeResolverEnabled()
	if a.cfg.ResolverCheck == nil || !on && !a.NodeResolverStandby() {
		return pb.ResolverMode_RESOLVER_MODE_UNSPECIFIED, ""
	}
	mode, servers := pb.ResolverMode_RESOLVER_MODE_STANDBY, a.DNS()
	if on {
		mode = pb.ResolverMode_RESOLVER_MODE_SELF
		if len(servers) > 0 {
			mode = pb.ResolverMode_RESOLVER_MODE_SERVERS
		}
	}
	return mode, strconv.FormatUint(a.health.restarts.Load(), 10) + " " + mode.String() + " " + strings.Join(servers, " ")
}

// kickResolverHealth is called after the settings changed: it starts the check loop, or wakes it. The loop ends by itself
// once the resolver serves nothing.
func (a *Agent) kickResolverHealth() {
	if a.runCtx == nil {
		return
	}
	h := &a.health
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.running {
		if _, key := a.resolverMode(); key != "" {
			h.running = true
			go a.resolverHealthLoop(a.runCtx) // not waited for: a check that hangs must not hold the agent's exit
		}
		return
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// resolverHealthLoop checks the resolver once a minute and at once after a switch.
func (a *Agent) resolverHealthLoop(ctx context.Context) {
	h := &a.health
	var due <-chan time.Time
	for ctx.Err() == nil {
		h.mu.Lock()
		_, key := a.resolverMode()
		if key == "" {
			h.running, h.of, h.code = false, "", ""
			h.tell()
			h.mu.Unlock()
			a.recheckResolver()
			return
		}
		checked := h.of
		h.mu.Unlock()
		if key != checked || due == nil {
			check, took, code, stands := a.probeResolver(ctx, key)
			if ctx.Err() != nil {
				return
			}
			h.mu.Lock()
			if _, now := a.resolverMode(); !stands || now != key {
				h.mu.Unlock()
				due = nil // switched meanwhile: this result is of the old mode, ask again at once
				continue
			}
			changed := code != h.code
			news := changed || check != h.check || key != h.of // after a switch the doctor may have said "pending"
			h.of, h.check, h.took, h.at, h.code = key, check, took, time.Now(), code
			h.tell()
			h.mu.Unlock()
			if news {
				a.recheckResolver()
			}
			if changed && code != "" {
				a.log.Warn("the node resolver does not answer", "code", "resolver_check_failed", "reason", code)
			} else if changed {
				a.log.Info("the node resolver answers again")
			}
			due = a.resolverAfter(resolverCheckEvery)
		}
		select {
		case <-ctx.Done():
			return
		case <-due:
			due = nil
		case <-h.wake:
		}
	}
}

// tell wakes those who wait for the end of a check. h.mu is held.
func (h *resolverHealth) tell() {
	close(h.told)
	h.told = make(chan struct{})
}

// recheckResolver sends the doctor's word on the resolver anew: its next report may be ten minutes away. What changes here
// comes once a check or once a sweep, so nothing holds it back further. It waits for nothing and may be called with h.mu held.
func (a *Agent) recheckResolver() {
	if a.runCtx == nil || a.cur.Load() == nil { // without a stream the report after the next connect has it
		return
	}
	go a.recheck(a.runCtx, []string{doctor.CheckNodeResolver})
}

// doctorRestartResolver is doctor.Env.RestartNodeResolver. The worker does the restart, as a sweep that begins with it: once
// it has the job, the end of ctx (the panel's link went down) ends only the waiting, and the resolver is not left stopped.
func (a *Agent) doctorRestartResolver(ctx context.Context) error {
	done := make(chan *pb.CommandResult, 1)
	select {
	case a.jobs <- job{sweep: true, restartResolver: true, res: done}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	h := &a.health
	for {
		h.mu.Lock()
		_, key := a.resolverMode()
		checked, told := h.of == key, h.told
		h.mu.Unlock()
		switch {
		case key == "":
			return errors.New("the node resolver was switched off meanwhile")
		case checked:
			return nil
		}
		select {
		case <-told:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// probeResolver checks the mode of key once and, after a bad result, once more: the second word is the one that counts, so
// that one lost packet raises no alarm. A switch during the pause ends it, with nothing asked for the mode that is gone;
// stands = false then.
func (a *Agent) probeResolver(ctx context.Context, key string) (check pb.ResolverCheck, took time.Duration, code string, stands bool) {
	check, took, code = a.checkResolver(ctx)
	if check == pb.ResolverCheck_RESOLVER_CHECK_OK {
		return check, took, code, true
	}
	pause := a.resolverAfter(resolverCheckAgain)
	for over := false; !over; {
		select {
		case <-ctx.Done():
			return check, took, code, false
		case <-pause:
			over = true
		case <-a.health.wake: // the same pause goes on when the settings changed in something else
		}
		if _, now := a.resolverMode(); now != key {
			return check, took, code, false
		}
	}
	check, took, code = a.checkResolver(ctx)
	return check, took, code, true
}

func (a *Agent) checkResolver(ctx context.Context) (pb.ResolverCheck, time.Duration, string) {
	ctx, cancel := context.WithTimeout(ctx, resolverCheckTimeout)
	defer cancel()
	c, err := a.cfg.ResolverCheck(ctx)
	switch {
	case err == nil && !c.Fallback:
		return pb.ResolverCheck_RESOLVER_CHECK_OK, c.Took, ""
	case err == nil:
		return pb.ResolverCheck_RESOLVER_CHECK_FALLBACK, c.Took, ""
	case errors.Is(err, context.DeadlineExceeded) || c.Took >= resolverCheckSlow:
		return pb.ResolverCheck_RESOLVER_CHECK_FAILED, c.Took, "probe_timeout"
	}
	return pb.ResolverCheck_RESOLVER_CHECK_FAILED, c.Took, "probe_failed"
}

// resolverReport is StatsBatch.resolver: the last check as it stands. It is there whenever the resolver is on or the node is
// marked, whatever is broken and before the first check: a batch without it tells the panel that the node serves nothing.
// off brings the times to the panel's clock.
func (a *Agent) resolverReport(off time.Duration) *pb.ResolverHealth {
	mode, key := a.resolverMode()
	if key == "" {
		return nil
	}
	h := &a.health
	h.mu.Lock()
	defer h.mu.Unlock()
	r := &pb.ResolverHealth{Mode: mode, Check: pb.ResolverCheck_RESOLVER_CHECK_PENDING, AddressGiven: a.NodeResolverStandby()}
	if h.of == key {
		r.Check, r.ErrorCode, r.CheckedUnix = h.check, h.code, h.at.Add(off).Unix()
		r.LatencyMs = uint32(max(h.took.Milliseconds(), 1)) // 0 means none
	}
	switch {
	case r.ErrorCode != "":
	case h.listenFault:
		r.ErrorCode = "listen_failed"
	case h.tableFault || h.ufwFault:
		r.ErrorCode = "firewall_failed"
	}
	if mode != pb.ResolverMode_RESOLVER_MODE_STANDBY && h.names > 0 { // standby blocks nothing
		r.BlockNames, r.BlockUpdatedUnix = uint32(h.names), h.listAt.Add(off).Unix()
	}
	return r
}

// resolverCounters is StatsBatch.resolver_counters: what the resolver did since the batch that last took them, once a
// minute. end is that of the batch. nil = nothing to add.
func (a *Agent) resolverCounters(end time.Time) *pb.ResolverCounters {
	if a.cfg.ResolverTake == nil {
		return nil
	}
	h := &a.health
	h.mu.Lock()
	defer h.mu.Unlock()
	if since := end.Sub(h.counted); since >= 0 && since < resolverCountEvery {
		return nil
	}
	h.counted = end
	c := a.cfg.ResolverTake()
	if c.Queries|c.Hits|c.Blocked|c.Fallbacks|c.SERVFAIL == 0 {
		return nil
	}
	return &pb.ResolverCounters{Queries: c.Queries, CacheHits: c.Hits, Blocked: c.Blocked, Fallbacks: c.Fallbacks, Servfail: c.SERVFAIL}
}

// doctorNodeResolver is doctor.Env.NodeResolver: the report as it stands, without a new check.
func (a *Agent) doctorNodeResolver() (doctor.NodeResolver, bool) {
	r := a.resolverReport(time.Duration(a.offset.Load()) * time.Second)
	if r == nil {
		return doctor.NodeResolver{}, false
	}
	d := doctor.NodeResolver{
		Mode:      strings.ToLower(strings.TrimPrefix(r.Mode.String(), "RESOLVER_MODE_")),
		Check:     strings.ToLower(strings.TrimPrefix(r.Check.String(), "RESOLVER_CHECK_")),
		Latency:   time.Duration(r.LatencyMs) * time.Millisecond,
		ErrorCode: r.ErrorCode, BlockNames: int(r.BlockNames), AddressGiven: r.AddressGiven,
	}
	if r.CheckedUnix != 0 {
		d.Checked = time.Unix(r.CheckedUnix, 0)
	}
	return d, true
}

func (a *Agent) noteResolverTunnels(listenFault, tableFault bool) {
	a.health.mu.Lock()
	defer a.health.mu.Unlock()
	changed := a.health.listenFault != listenFault || a.health.tableFault != tableFault
	a.health.listenFault, a.health.tableFault = listenFault, tableFault
	a.faultsNoted(changed)
}

func (a *Agent) noteResolverUFW(fault bool) {
	a.health.mu.Lock()
	defer a.health.mu.Unlock()
	changed := a.health.ufwFault != fault
	a.health.ufwFault = fault
	a.faultsNoted(changed)
}

// faultsNoted sends the doctor's word when the faults changed. After a switch or a restart it leaves that to the check that
// is on its way, which knows more; with the last check forgotten its result is news, whatever it is. h.mu is held.
func (a *Agent) faultsNoted(changed bool) {
	if !changed {
		return
	}
	if _, key := a.resolverMode(); key != "" && a.health.of == key {
		a.recheckResolver()
	} else {
		a.health.of = ""
	}
}

// noteBlocklist records the list the resolver was handed: how many names it blocks and when the agent got it; 0 = none.
func (a *Agent) noteBlocklist(names int, at time.Time) {
	a.health.mu.Lock()
	defer a.health.mu.Unlock()
	a.health.names, a.health.listAt = names, at
}
