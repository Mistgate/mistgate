package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/panel/store"
)

type blockingNodeBundleSource struct {
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
	once    sync.Once
	hash    string
}

func (s *blockingNodeBundleSource) Sync(ctx context.Context, _ int64) (bool, error) {
	s.calls.Add(1)
	s.once.Do(func() { close(s.started) })
	select {
	case <-s.release:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (s *blockingNodeBundleSource) BundleStatus() (bool, string) { return true, s.hash }

func TestBundleSyncRunsOffLoopSingleFlightsAndClearsRefusal(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	nodeID := e.addNode("de1", nodeOpts{})
	current := e.s.current()
	hash := sha256.Sum256(current.raw)
	source := &blockingNodeBundleSource{started: make(chan struct{}), release: make(chan struct{}), hash: hex.EncodeToString(hash[:])}
	e.s.cfg.NodeBundleSource = source
	e.s.cfg.Tick = 10 * time.Millisecond
	e.s.cfg.BundlePoll = time.Hour
	e.s.cfg.Rescan = time.Hour
	e.s.cfg.Prune = time.Hour

	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() {
		e.s.Run(ctx)
		close(done)
	}()
	select {
	case <-source.started:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("bundle sync did not start")
	}
	e.s.startNodeBundleSync(ctx) // a second poll while the first source call is still blocked

	// Run's worker tick clears the in-memory updating projection when no rollout is active.
	e.s.setUpdating(map[string]bool{nodeID: true})
	if !e.s.Updating(nodeID) {
		t.Fatal("test setup: sentinel updating state was not set")
	}
	deadline := time.NewTimer(time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for e.s.Updating(nodeID) {
		select {
		case <-ticker.C:
		case <-deadline.C:
			cancel()
			t.Fatal("the slow bundle sync prevented the update loop from processing a tick")
		}
	}

	if got := source.calls.Load(); got != 1 {
		t.Fatalf("overlapping bundle polls started %d syncs, want one", got)
	}
	if _, err := e.s.start(e.ctx, []string{nodeID}, 0); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "the GitHub node bundle is being installed") {
		t.Fatalf("rollout start during sync = %v, want the bundle-installing refusal", err)
	}

	close(source.release)
	waitForBundleSync(t, e.s, false)
	if err := e.s.beginPanelUpdate(e.ctx); err != nil {
		t.Fatalf("panel update remained refused after the bundle sync finished: %v", err)
	}
	e.s.finishPanelUpdate()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("update loop did not stop")
	}
}

func waitForBundleSync(t *testing.T, s *Service, want bool) {
	t.Helper()
	deadline := time.NewTimer(time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		s.mu.Lock()
		got := s.bundleSyncing
		s.mu.Unlock()
		if got == want {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("bundleSyncing did not become %v", want)
		}
	}
}

// syncCounter is a bundle source that has nothing newer; each call is counted and, when set, looks at what is going on.
type syncCounter struct {
	calls atomic.Int32
	look  func()
}

func (s *syncCounter) Sync(context.Context, int64) (bool, error) {
	if s.look != nil {
		s.look()
	}
	s.calls.Add(1)
	return false, nil
}

func (s *syncCounter) BundleStatus() (bool, string) { return false, "" }

// runWorker runs the service with a fast tick and polls that never come; stop ends it and fails the test when it hangs.
func (e *env) runWorker() (stop func()) {
	e.t.Helper()
	e.s.cfg.Tick = 5 * time.Millisecond
	e.s.cfg.BundlePoll, e.s.cfg.Rescan, e.s.cfg.Prune = time.Hour, time.Hour, time.Hour
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() {
		e.s.Run(ctx)
		close(done)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				e.t.Error("the update loop did not stop")
			}
		})
	}
	e.t.Cleanup(stop)
	return stop
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestNodeBundleWaitingForThePanelUpdateDoesNotHoldTheStop(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	helper, source := &fakePanelUpdater{}, &syncCounter{}
	helper.installing.Store(true)
	e.s.cfg.PanelUpdater, e.s.cfg.NodeBundleSource = helper, source
	stop := e.runWorker()
	time.Sleep(30 * time.Millisecond)
	stop()
	if n := source.calls.Load(); n != 0 {
		t.Fatalf("%d syncs during the panel update", n)
	}
}

// An update that failed without replacing the panel ends in the same process: a poll that fell into it is made up for.
func TestNodeBundleIsFetchedAfterAFailedPanelUpdate(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	helper, source := &fakePanelUpdater{}, &syncCounter{}
	e.s.cfg.PanelUpdater, e.s.cfg.NodeBundleSource = helper, source
	e.runWorker()
	eventually(t, "no sync at the start", func() bool { return source.calls.Load() == 1 })
	waitForBundleSync(t, e.s, false)
	helper.installing.Store(true)
	e.s.startNodeBundleSync(e.ctx) // the poll
	time.Sleep(30 * time.Millisecond)
	if n := source.calls.Load(); n != 1 {
		t.Fatalf("%d syncs, want none during the panel update", n-1)
	}
	helper.installing.Store(false)
	eventually(t, "the bundle was not fetched after the failed panel update", func() bool { return source.calls.Load() == 2 })
}

// A schedule was made for the bundle that is in the folder: when both waited for the panel, the schedule goes first.
func TestDueScheduleGoesBeforeTheWaitingNodeBundle(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	id := e.addNode("de1", nodeOpts{})
	b := e.s.current()
	if err := e.st.SetNodeUpdateSchedule(e.ctx, store.NodeUpdateScheduleRow{NodeID: id, ToVersion: b.manifest.Version, ToBuilt: b.manifest.Built,
		ScheduledAt: e.clk.Now().Unix(), CreatedBy: "adm_test", CreatedAt: e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	helper, source := &fakePanelUpdater{}, &syncCounter{}
	helper.installing.Store(true)
	e.s.cfg.PanelUpdater, e.s.cfg.NodeBundleSource = helper, source
	e.runWorker()
	time.Sleep(30 * time.Millisecond)
	helper.installing.Store(false)
	eventually(t, "the due schedule did not start", func() bool { _, err := e.st.ActiveRollout(e.ctx); return err == nil })
	if n := source.calls.Load(); n != 0 {
		t.Fatal("the bundle was fetched before the due schedule")
	}
}

// What stops a sync still does, one after the other, and each is said once. The rollout is closed by the worker: a step went back to
// the queue after the cancel.
func TestWaitingNodeBundleKeepsTheRulesAndSaysTheReasonOnce(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	var logs bytes.Buffer
	e.s.log = slog.New(slog.NewTextHandler(&logs, nil))
	helper, source := &fakePanelUpdater{}, &syncCounter{}
	e.s.cfg.PanelUpdater, e.s.cfg.NodeBundleSource = helper, source
	look := func() {
		for range 3 {
			e.s.startNodeBundleSync(e.ctx)
			e.s.startWaitingNodeBundleSync(e.ctx)
		}
		e.s.wg.Wait()
	}
	ro := e.startRollout(e.addNode("de1", nodeOpts{}))
	helper.installing.Store(true)
	look()
	helper.installing.Store(false)
	look()
	if ok, err := e.st.PauseRollout(e.ctx, ro.ID, store.RolloutRunning, "", pauseCancelWait, nil); err != nil || !ok {
		t.Fatal(ok, err)
	}
	look()
	if n := source.calls.Load(); n != 0 {
		t.Fatalf("%d syncs during the panel update and the rollout", n)
	}
	for _, why := range []string{syncBlockPanel, syncBlockRollout} {
		if n := strings.Count(logs.String(), "reason="+why+"\n"); n != 1 {
			t.Errorf("reason %s is in the log %d times, want once\n%s", why, n, logs.String())
		}
	}
	e.s.tick(e.ctx)
	e.wantRollout(store.RolloutCancelled, "")
	e.s.startWaitingNodeBundleSync(e.ctx)
	e.s.wg.Wait()
	e.s.startWaitingNodeBundleSync(e.ctx) // nothing waits any more
	e.s.wg.Wait()
	if n := source.calls.Load(); n != 1 {
		t.Fatalf("%d syncs after the rollout, want one", n)
	}
}

func TestNodeBundleIsFetchedOnceTheDatabaseAnswersAgain(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	var logs bytes.Buffer
	e.s.log = slog.New(slog.NewTextHandler(&logs, nil))
	source := &syncCounter{}
	e.s.cfg.NodeBundleSource = source
	silent, cancel := context.WithCancel(e.ctx)
	cancel()
	e.s.startNodeBundleSync(silent)
	e.s.startWaitingNodeBundleSync(silent)
	if n := strings.Count(logs.String(), "node_bundle_rollouts_unreadable"); n != 1 {
		t.Errorf("the failure is in the log %d times, want once\n%s", n, logs.String())
	}
	e.s.startWaitingNodeBundleSync(e.ctx)
	e.s.wg.Wait()
	if n := source.calls.Load(); n != 1 {
		t.Fatalf("%d syncs, want one", n)
	}
}

// failingSource fails while down is set.
type failingSource struct {
	syncCounter
	down atomic.Bool
}

func (s *failingSource) Sync(ctx context.Context, built int64) (bool, error) {
	changed, _ := s.syncCounter.Sync(ctx, built)
	if s.down.Load() {
		return false, errors.New("connection reset")
	}
	return changed, nil
}

// A download that broke off is tried again after 1, 2, 4 and 8 minutes, then only by the poll; one that worked starts the pauses anew.
func TestAFailedNodeBundleSyncIsTriedAgainSoon(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	source := &failingSource{}
	source.down.Store(true)
	e.s.cfg.NodeBundleSource = source
	look := func(what string, want int32) {
		t.Helper()
		e.s.startWaitingNodeBundleSync(e.ctx) // every tick of the worker
		e.s.wg.Wait()
		if n := source.calls.Load(); n != want {
			t.Fatalf("%s: %d syncs, want %d", what, n, want)
		}
	}
	for round := range 2 {
		source.calls.Store(0)
		e.syncBundle()
		n := int32(1)
		for _, pause := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
			e.clk.Advance(pause - time.Second)
			look("before the pause of "+pause.String(), n)
			e.clk.Advance(time.Second)
			n++
			look("after the pause of "+pause.String(), n)
		}
		e.clk.Advance(24 * time.Hour)
		look("after the last pause", n)
		if round == 0 {
			source.down.Store(false)
			e.syncBundle() // the poll
			e.clk.Advance(24 * time.Hour)
			look("after one that worked", n+1)
			source.down.Store(true)
		}
	}
}
