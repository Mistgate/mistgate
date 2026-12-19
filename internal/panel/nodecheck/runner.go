//go:build !js

package nodecheck

import (
	"context"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The runner is the part every check shares (backend-checks-plan, PR1): it decides which node is due, holds a node to one run and the
// fleet to two, sends the command, and stores what the check's judge makes of the answer. A check is a kindSpec in kinds: the IP
// region check is registered in ipregion.go, the site check of PR2 is one more entry.

// job is one run of one family of one node.
type job struct {
	node    store.NodeRow
	family  int
	trigger string // schedule | button | ip_changed
	started time.Time
	prev    *store.NodeCheckRow // the row of this node, kind and family before this run, if any
	// req is the command that was sent, and off the ids that were switched off when it was made (both set by request). The judge reads
	// them from here and never makes the command again: the owner may switch a source while the run is out (up to 100 s), and what is
	// judged must be what the node was told.
	req *agentv1.NodeCheck
	off map[string]bool
	// at is the second ipRegionAsk told the sources apart by (a pause is over when it is not after it); idleFor counts from the same second, or a
	// source that is let go in between would be neither asked nor waited for.
	at int64
}

// judged is what a judge makes of an answer: the row to store and the changes to record.
type judged struct {
	row     store.NodeCheckRow
	changes []store.NodeCheckChange
}

// kindSpec is one check.
type kindSpec struct {
	cap      string        // the agent capability that runs it
	every    time.Duration // the schedule: once in this long, at the node's own time of day
	cooldown time.Duration // the pause the button leaves
	wait     time.Duration // how long to wait for the agent
	stale    time.Duration // a result older than this is stale
	// request is the command for a run, made from the switches as they are now; it sets j.off. nil means there is nothing to run: the
	// settings could not be read (nothing is asked on a state that is not known) or the owner has switched the check off.
	request func(s *Service, ctx context.Context, j *job) *agentv1.NodeCheck
	// judge makes the row of an answer that ran; an error is a result that is not the check's: the run fails.
	judge func(s *Service, j job, res *agentv1.CommandResult) (judged, error)
	// failed is the row of a run that failed (code: no_network | control_failed | failed): the earlier data stay under it.
	failed func(s *Service, j job, code string) (store.NodeCheckRow, error)
	// noIPv6 is the row of a v6 run on a node that has no IPv6.
	noIPv6 func(s *Service, j job) (store.NodeCheckRow, error)
}

// kinds are the checks, by the name stored in node_check.kind.
var kinds = map[string]*kindSpec{}

// activeRun is the run that holds a node (one at a time on a node, whatever the check).
type activeRun struct {
	kind    string
	running bool // false = waiting for a place among the fleet's runs
	family  int
	total   uint32
	started time.Time
	// prevStart is the node's last start before this claim, and reached is true once a command went to the node: an attempt that
	// never reached it (nothing to ask, switches off) gives the start back, so it does not pause the owner's button.
	prevStart time.Time
	reached   bool
}

const (
	noAnswerRetry = time.Hour        // a run that got no answer is tried again after this, and after twice that, ... (backoff)
	noAnswerMax   = 24 * time.Hour   // the longest wait after no answer: a node that is gone is asked once a day
	busyRetry     = 10 * time.Minute // the agent was busy
	busyMax       = 6 * time.Hour    // the longest wait after busy: the agent is there, so it is asked a few times a day
	tickEvery     = time.Minute
	dayInSeconds  = 24 * 60 * 60
)

// backoff is the wait over the runs of a node's check that got no answer or found the agent busy, in a row (any stored answer, or the
// button, ends the row): fails of them so far, the end of the wait the last one made, and the tag of the address and the family it
// was made at. Only an answer of that family (or the button) ends the row: an IPv4 answer says nothing of an IPv6 that is not there.
type backoff struct {
	fails  int
	until  time.Time
	tag    string
	family int
}

// Run is the scheduler: every minute it looks at the nodes and starts the checks that are due. It returns when ctx ends, after the
// runs it started have ended (they live in ctx).
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.life = ctx
	s.mu.Unlock()
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			s.wg.Wait()
			return
		case <-t.C:
		}
	}
}

func (s *Service) tick(ctx context.Context) {
	s.prune(ctx)
	if s.ip.DataDir != "" { // the data of the panel: a download is slow and must not hold the tick
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.geo.refresh(ctx)
		}()
	}
	if s.link == nil && s.speed == nil {
		return
	}
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		s.warn(ctx, "read nodes", "node_check_read_failed", err)
		return
	}
	live, err := s.st.NodeLive(ctx, s.now(), "", false)
	if err != nil {
		s.warn(ctx, "read live nodes", "node_check_read_failed", err)
		return
	}
	liveBy := map[string]store.NodeLiveRow{}
	for _, l := range live {
		liveBy[l.NodeID] = l
	}
	now := s.now()
	for _, kind := range slices.Sorted(mapsKeys(kinds)) {
		if s.link == nil {
			break
		}
		spec := kinds[kind]
		rows, err := s.st.AllNodeChecks(ctx, kind)
		if err != nil {
			s.warn(ctx, "read node checks", "node_check_read_failed", err)
			continue
		}
		byNode := map[string][]store.NodeCheckRow{}
		for _, r := range rows {
			byNode[r.NodeID] = append(byNode[r.NodeID], r)
		}
		for _, n := range nodes {
			if n.State != "active" || !capable(liveBy[n.ID], spec) {
				continue
			}
			if trigger, due := dueFor(n, byNode[n.ID], now, spec.every); due && !s.blocked(n.ID, kind, now, trigger == "ip_changed", addrTag(n.Address)) {
				s.start(n, kind, trigger, now)
			}
		}
	}
	s.tickSpeed(ctx, nodes, liveBy, now) // after the others: the daily checks have the first pick of the nodes
}

func mapsKeys[M ~map[K]V, K comparable, V any](m M) func(func(K) bool) {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// capable says the node's agent is connected and lists the check's capability.
func capable(l store.NodeLiveRow, spec *kindSpec) bool {
	return l.Connected && slices.Contains(l.AgentCaps, spec.cap)
}

// slotStart is the start of the node's current day of checks: the day is 24 hours long and starts at a time of day of the node's own
// (the hash of its id), so the fleet's checks are spread over the day.
func slotStart(nodeID string, now time.Time) int64 {
	h := fnv.New32a()
	h.Write([]byte(nodeID))
	off := int64(h.Sum32() % dayInSeconds)
	return (now.Unix()-off)/dayInSeconds*dayInSeconds + off
}

// dueFor says whether a node's check is due and why: it has no result, a result is from before the node's slot of today, or the
// address of the node changed since (the tag of the address is not the one the result was made for). The decision comes from the
// stored rows, so a restart does not start a check that is not due.
func dueFor(n store.NodeRow, rows []store.NodeCheckRow, now time.Time, every time.Duration) (trigger string, due bool) {
	tag := addrTag(n.Address)
	slot := slotStart(n.ID, now)
	if every != 24*time.Hour {
		slot = now.Add(-every).Unix()
	}
	have := map[int64]store.NodeCheckRow{}
	for _, r := range rows {
		have[r.Family] = r
	}
	due = false
	for _, fam := range []int64{4, 6} {
		r, ok := have[fam]
		switch {
		case !ok:
			due = true
		case r.AddrTag != tag:
			return "ip_changed", true
		case r.AtUnix < slot:
			due = true
		}
	}
	return "schedule", due
}

func key(nodeID, kind string) string { return nodeID + "|" + kind }

// heldOrWaiting is true while the node is in a run or has a retry time ahead.
func (s *Service) heldOrWaiting(nodeID, kind string, now time.Time) bool {
	return s.blocked(nodeID, kind, now, false, "")
}

// blocked is heldOrWaiting for a node whose check is due. A new address ends the wait of a family that had nothing to ask (what it
// waited for was counted for the old address, and a change of address is checked at once): the wait was made at another address than
// tag. A run for the new address that leaves the family alone again waits at that address, and does not open it a second time; the
// wait of a run that got no answer stays: that node is not there to ask. The longer wait of a node that has not answered for a while
// (backoff) is the schedule's only: a new address is asked once its first plain wait is over, and the next run that gets no answer
// at that address waits the long one again.
func (s *Service) blocked(nodeID, kind string, now time.Time, ipChanged bool, tag string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.active[nodeID]; held {
		return true
	}
	k := key(nodeID, kind)
	if at, idle := s.idling[k]; ipChanged && idle && at != tag {
		return false
	}
	if now.Before(s.retryAt[k]) {
		return true
	}
	b := s.backoffs[k]
	return now.Before(b.until) && !(ipChanged && b.tag != tag)
}

// claim holds the node for a run; false when it is held already.
func (s *Service) claim(nodeID, kind string, started time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.claimLocked(nodeID, kind, started)
}

func (s *Service) claimLocked(nodeID, kind string, started time.Time) bool {
	if _, held := s.active[nodeID]; held {
		return false
	}
	s.active[nodeID] = &activeRun{kind: kind, started: started, prevStart: s.startedAt[key(nodeID, kind)]}
	s.startedAt[key(nodeID, kind)] = started
	return true
}

// notReached gives back the start of a claim whose run never sent a command to the node.
func (s *Service) notReached(nodeID, kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.active[nodeID]; a != nil && !a.reached {
		if a.prevStart.IsZero() {
			delete(s.startedAt, key(nodeID, kind))
		} else {
			s.startedAt[key(nodeID, kind)] = a.prevStart
		}
	}
}

func (s *Service) release(nodeID string) {
	s.mu.Lock()
	delete(s.active, nodeID)
	s.mu.Unlock()
}

// start claims the node and runs the check in the background, in the service's lifetime.
func (s *Service) start(n store.NodeRow, kind, trigger string, now time.Time) bool {
	if !s.claim(n.ID, kind, now) {
		return false
	}
	if trigger == "button" { // the owner asks for it: what the node did not answer before is not held against this run
		s.answered(n.ID, kind, 0)
	}
	s.launch(n, kind, trigger)
	return true
}

// launch runs a claimed node's check.
func (s *Service) launch(n store.NodeRow, kind, trigger string) {
	s.mu.Lock()
	ctx := s.life
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.release(n.ID)
		select { // a place among the runs of the fleet
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-ctx.Done():
			return
		}
		s.mu.Lock()
		if a := s.active[n.ID]; a != nil {
			a.running = true
		}
		s.mu.Unlock()
		s.runNode(ctx, kinds[kind], kind, n, trigger)
	}()
}

// runNode runs the families of a node one after the other. A run that is not answered ends it: the other family would not be either.
// A family with nothing to ask is passed over and the other one goes on; the node is put off afterwards until the family has
// something to ask again.
func (s *Service) runNode(ctx context.Context, spec *kindSpec, kind string, n store.NodeRow, trigger string) {
	defer s.notReached(n.ID, kind) // a no-op once a command went to the node
	var idle time.Duration
	for _, family := range []int{4, 6} {
		if ctx.Err() != nil {
			return
		}
		ok, wait := s.runFamily(ctx, spec, kind, n, family, trigger)
		if !ok {
			return
		}
		if wait > 0 && (idle == 0 || wait < idle) {
			idle = wait // the nearest of the families passed over: the other one would wait for it for nothing
		}
	}
	s.mu.Lock() // the wait and the address it is made at, together
	defer s.mu.Unlock()
	k := key(n.ID, kind)
	if idle > 0 {
		s.retryAt[k] = s.now().Add(idle)
		s.idling[k] = addrTag(n.Address)
	} else if _, was := s.idling[k]; was { // every family was asked: what an earlier run waited for is over
		delete(s.retryAt, k)
		delete(s.idling, k)
	}
}

// runFamily is one command and what comes of it; it says whether the node answered at all. A family with nothing to ask is not a
// failure: it answers true with how long it is to be left alone.
func (s *Service) runFamily(ctx context.Context, spec *kindSpec, kind string, n store.NodeRow, family int, trigger string) (bool, time.Duration) {
	rows, err := s.st.NodeChecks(ctx, n.ID)
	if err != nil {
		s.warn(ctx, "read node checks", "node_check_read_failed", err)
		return false, 0
	}
	var prev *store.NodeCheckRow
	for i := range rows {
		if rows[i].Kind == kind && rows[i].Family == int64(family) {
			prev = &rows[i]
		}
	}
	j := job{node: n, family: family, trigger: trigger, started: s.now(), prev: prev}
	req := spec.request(s, ctx, &j)
	if req == nil {
		if ctx.Err() == nil {
			s.log.Debug("node check not run: its sources are switched off or could not be read", "check", kind, "node", n.ID, "family", family)
			s.later(n.ID, kind, noAnswerRetry)
		}
		return false, 0
	}
	// A scheduled run (or one for a new address) that comes back for the family that was passed over does not ask the one that was answered today again: its row
	// is of this day's slot (and of this address, and not an error: that is asked again), and a check that has its row is asked once a day.
	if trigger != "button" && spec.every == 24*time.Hour && prev != nil && prev.State != "error" && prev.AddrTag == addrTag(n.Address) && prev.AtUnix >= slotStart(n.ID, s.now()) {
		return true, 0
	}
	j.req = req
	asking := len(req.Sources)+len(req.Sites) > 0
	s.mu.Lock()
	if a := s.active[n.ID]; a != nil {
		a.family, a.total = family, uint32(len(req.Sources)+len(req.Sites))
		a.reached = a.reached || asking
	}
	s.mu.Unlock()
	if !asking {
		// The family has nothing to ask (what is left is on a pause, or has no IPv6) and the check is on. An empty list is never sent
		// (an old agent would take it for "everything"), and nothing is stored: the row of the last run keeps its ASN, reputation and
		// addresses. The family is passed over (the other one goes on) and the node is put off by the caller until the next daily slot
		// (the cadence of a check that has its row) or the end of the shortest pause, whichever is later: with the hour only, the family
		// with no fresh row would be due again each hour and the other family would be asked each hour with it, and a pause, which is
		// counted from the day's run, would still stand at the next slot and cost the family a whole day.
		s.log.Debug("node check family passed over: nothing to ask", "check", kind, "node", n.ID, "family", family)
		return true, s.idleFor(spec, kind, &j)
	}

	res, err := s.link.NodeCheck(ctx, n.ID, req, spec.wait)
	if err != nil || res == nil {
		if ctx.Err() == nil {
			s.log.Info("node check got no answer", "check", kind, "node", n.ID, "family", family)
			s.backOff(n.ID, kind, addrTag(n.Address), family, noAnswerRetry, noAnswerMax)
		}
		return false, 0
	}
	code := strings.TrimSpace(strings.SplitN(res.Error, ":", 2)[0])
	var row store.NodeCheckRow
	var changes []store.NodeCheckChange
	switch {
	case res.Ok:
		jd, jerr := spec.judge(s, j, res)
		if jerr != nil {
			s.log.Warn("node check answer refused", "code", "node_check_answer_refused", "check", kind, "node", n.ID, "family", family)
			row, err = spec.failed(s, j, "failed")
		} else {
			row, changes = jd.row, jd.changes
		}
	case code == "no_ipv6" && family == 6:
		row, err = spec.noIPv6(s, j)
	case code == "no_network" || code == "control_failed":
		row, err = spec.failed(s, j, code)
	case code == "busy":
		s.backOff(n.ID, kind, addrTag(n.Address), family, busyRetry, busyMax)
		return false, 0
	default: // bad_params, failed, a word this panel does not know
		row, err = spec.failed(s, j, "failed")
	}
	if err != nil {
		s.warn(ctx, "build node check row", "node_check_row_failed", err)
		return false, 0
	}
	if err := s.st.PutNodeCheck(ctx, row); err != nil {
		s.warn(ctx, "store node check", "node_check_store_failed", err)
		return false, 0
	}
	s.answered(n.ID, kind, family) // the node answered: the next run that gets none starts the waits over
	for _, c := range changes {
		if err := s.st.AddNodeCheckChange(ctx, c); err != nil {
			s.warn(ctx, "store node check change", "node_check_store_failed", err)
		}
	}
	return true, 0
}

// backOff puts the node's next run of a check off like later does (d, the wait a change of address is held for), and the schedule's
// for twice as long for every run in a row that got no answer or found the agent busy before this one, and no longer than ceil. The
// row is of one address: a run at another one starts it over.
func (s *Service) backOff(nodeID, kind, tag string, family int, d, ceil time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(nodeID, kind)
	b := s.backoffs[k]
	if b.tag != tag {
		b = backoff{}
	}
	wait := d
	for i := 0; i < b.fails && wait < ceil; i++ {
		wait *= 2
	}
	now := s.now()
	s.backoffs[k] = backoff{fails: b.fails + 1, until: now.Add(min(wait, ceil)), tag: tag, family: family}
	s.retryAt[k] = now.Add(d)
	delete(s.idling, k)
}

// answered ends the row of runs that got no answer when the answer is of the family that did not give one (0: any, the button's).
func (s *Service) answered(nodeID, kind string, family int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(nodeID, kind)
	if b, ok := s.backoffs[k]; ok && (family == 0 || b.family == family) {
		delete(s.backoffs, k)
	}
}

// later puts the node's next run of a check off.
func (s *Service) later(nodeID, kind string, d time.Duration) {
	s.mu.Lock()
	s.retryAt[key(nodeID, kind)] = s.now().Add(d)
	delete(s.idling, key(nodeID, kind))
	s.mu.Unlock()
}

// warn logs a failure of the panel's own: a word and the error, never an address.
func (s *Service) warn(ctx context.Context, msg, code string, err error) {
	if ctx.Err() != nil {
		return
	}
	s.log.Warn("node checks: "+msg, "code", code, "err", err)
}

// prune drops the consensus changes older than 30 days, once a day.
func (s *Service) prune(ctx context.Context) {
	now := s.now()
	s.mu.Lock()
	due := now.Sub(s.pruneAt) >= 24*time.Hour
	if due {
		s.pruneAt = now
	}
	s.mu.Unlock()
	if !due {
		return
	}
	if err := s.st.PruneNodeCheckChanges(ctx, now.Add(-changesWindow).Unix()); err != nil {
		s.warn(ctx, "prune node check changes", "node_check_store_failed", err)
	}
	if err := s.st.PruneNodeSpeeds(ctx, now.Add(-speedKeep).Unix()); err != nil {
		s.warn(ctx, "prune node speeds", "node_check_store_failed", err)
	}
}

// pause is how long the button is paused for a node and check: the cooldown counted from the start of the last run that reached the
// agent, whether it is kept in the database (a result's start, so a restart keeps it) or in memory (a run that has not finished).
func (s *Service) pause(spec *kindSpec, nodeID, kind string, rows []store.NodeCheckRow, now time.Time) time.Duration {
	var last time.Time
	for _, r := range rows {
		if r.Kind == kind {
			if t := time.Unix(r.StartedUnix, 0); t.After(last) {
				last = t
			}
		}
	}
	s.mu.Lock()
	if t := s.startedAt[key(nodeID, kind)]; t.After(last) {
		last = t
	}
	s.mu.Unlock()
	if last.IsZero() {
		return 0
	}
	return max(0, spec.cooldown-now.Sub(last))
}

// Wait returns when the runs in flight have ended (for tests).
func (s *Service) Wait() { s.wg.Wait() }

// idleFor is how long a family with nothing to ask is left alone: until the first moment a source that is on, and has the family, is
// asked again (the end of its pause, or of its window as a broken one: skipUntil, the rule that left it out), and no longer than to the
// node's next daily slot (a check that has its row is asked once a day anyway) and no shorter than a minute. A second is added to the
// moment: a time that is not after now is a source that is asked.
func (s *Service) idleFor(spec *kindSpec, kind string, j *job) time.Duration {
	now := s.now()
	limit := spec.every
	if spec.every == 24*time.Hour {
		limit = time.Unix(slotStart(j.node.ID, now)+dayInSeconds, 0).Sub(now)
	}
	wait := limit
	at := j.at
	if at == 0 {
		at = now.Unix()
	}
	if kind == kindIPRegion {
		prev := prevOf(*j)
		for _, in := range nodecheck.Sources() {
			if j.off[in.ID] || j.family == 6 && !in.V6 {
				continue // never asked: its pause says nothing
			}
			if until := skipUntil(prev, in.ID); until > at {
				wait = min(wait, time.Unix(until, 0).Sub(now)+time.Second)
			}
		}
	}
	return max(wait, time.Minute)
}
