//go:build !js

package nodecheck

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The weekly speed measurement (backend-checks-plan PR5): every node measures once a week against a node of our own in Russia (a node of
// the fleet whose country is RU), with no public speed server. It is a check of its own beside the others in the runner: the agent
// side is the speed meter (fleet.NodeSpeed, agent.proto "SPEED METER"), the history is the node_speed table, and the hold on the nodes
// is the runner's own: a node is in one run at a time, and so is the target, so two nodes never measure to the same node together and
// a run is never on a node that another check runs on.
//
// What is moved is bounded by the agents: a run moves at most 2 x 64 MiB and takes at most 40 seconds. A node's address is never here:
// the fleet reads the target's from the store for the one command that dials it.

const (
	kindNodeSpeed = "node_speed"

	// speedEvery is the schedule: a node whose last run is older than this is due. A run is not tied to a time of day: the nodes are
	// spread by when each last ran, and the runner starts at most one run on a target at a time, so they follow one another.
	speedEvery = 7 * 24 * time.Hour
	// speedRetryAfterError is when a node whose last run failed measures again.
	speedRetryAfterError = 12 * time.Hour
	speedCooldown        = time.Hour // the button
	// speedStale is the age after which a result is shown as stale: a week, the retries and a little more.
	speedStale = 10 * 24 * time.Hour
	// speedKeep is how long the history is kept.
	speedKeep         = 26 * 7 * 24 * time.Hour
	speedDefaultWeeks = 12
	speedMaxWeeks     = 26
	speedHistoryRows  = 60 // at most this many runs of the history in an answer (a weekly check, the button and the retries)

	// the target is a node of this declared country
	speedTargetCountry = "RU"
)

// What the fleet offers as the measuring point (GetNodeSpeedResponse.target).
const (
	targetOK      = "ok"
	targetNone    = "no_target"
	targetOffline = "target_offline"
)

// speedLink is what the speed check needs of the fleet: one run of the meter.
type speedLink interface {
	NodeSpeed(ctx context.Context, fromID, toID string) fleet.NodeSpeedResult
}

// speedCapable says the node's agent is connected and can run the meter.
func speedCapable(l store.NodeLiveRow) bool {
	return l.Connected && slices.Contains(l.AgentCaps, agentcap.SpeedMeter)
}

// speedTargets are the nodes of the fleet that can be measured against from n, in the order they are tried: active, of country RU,
// not n itself. offer is what the fleet offers: none at all, none that is connected with an agent that can serve, or at least one.
func speedTargets(n store.NodeRow, nodes []store.NodeRow, live map[string]store.NodeLiveRow) (usable []store.NodeRow, offer string) {
	seen := false
	for _, c := range nodes {
		if c.ID == n.ID || c.State != "active" || !strings.EqualFold(strings.TrimSpace(c.CountryCode), speedTargetCountry) {
			continue
		}
		seen = true
		if speedCapable(live[c.ID]) {
			usable = append(usable, c)
		}
	}
	slices.SortFunc(usable, func(a, b store.NodeRow) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	switch {
	case len(usable) > 0:
		return usable, targetOK
	case seen:
		return nil, targetOffline
	}
	return nil, targetNone
}

// speedDue says whether a node's measurement is due: it has none, the last one is older than a week, or the last one failed and the
// retry time has passed. The decision comes from the stored rows, so a restart does not start a run that is not due.
func speedDue(last *store.NodeSpeedRow, now time.Time) bool {
	if last == nil {
		return true
	}
	age := now.Sub(time.Unix(last.AtUnix, 0))
	if last.State == "error" {
		return age >= speedRetryAfterError
	}
	return age >= speedEvery
}

// claimSpeed holds the node and the first of the candidates that is free for a run: both are in no other run. It returns the
// candidate, or false when the node is held or all of them are.
func (s *Service) claimSpeed(nodeID string, candidates []store.NodeRow, started time.Time) (store.NodeRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.active[nodeID]; held {
		return store.NodeRow{}, false
	}
	for _, c := range candidates {
		if _, held := s.active[c.ID]; held {
			continue
		}
		s.active[nodeID] = &activeRun{kind: kindNodeSpeed, started: started}
		s.active[c.ID] = &activeRun{kind: kindNodeSpeed, started: started}
		s.startedAt[key(nodeID, kindNodeSpeed)] = started
		return c, true
	}
	return store.NodeRow{}, false
}

// tickSpeed starts the measurements that are due. A run is started only when the node and a target are both free, so the nodes follow
// one another on a target: a node that finds none free waits for the next tick.
func (s *Service) tickSpeed(ctx context.Context, nodes []store.NodeRow, live map[string]store.NodeLiveRow, now time.Time) {
	if s.speed == nil {
		return
	}
	latest, err := s.st.LatestNodeSpeeds(ctx)
	if err != nil {
		s.warn(ctx, "read node speeds", "node_check_read_failed", err)
		return
	}
	lastBy := map[string]*store.NodeSpeedRow{}
	for i := range latest {
		lastBy[latest[i].NodeID] = &latest[i]
	}
	for _, n := range nodes {
		if n.State != "active" || !speedCapable(live[n.ID]) || s.heldOrWaiting(n.ID, kindNodeSpeed, now) || !speedDue(lastBy[n.ID], now) {
			continue
		}
		targets, _ := speedTargets(n, nodes, live)
		if len(targets) == 0 {
			continue
		}
		if target, ok := s.claimSpeed(n.ID, targets, now); ok {
			s.launchSpeed(n, target, "schedule", now)
		}
	}
}

// launchSpeed runs a claimed pair's measurement in the background, in the service's lifetime, once the fleet has a place for it.
func (s *Service) launchSpeed(n, target store.NodeRow, trigger string, started time.Time) {
	s.mu.Lock()
	ctx := s.life
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.release(n.ID)
		defer s.release(target.ID)
		select { // a place among the runs of the fleet
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		case <-ctx.Done():
			return
		}
		s.mu.Lock()
		for _, id := range []string{n.ID, target.ID} {
			if a := s.active[id]; a != nil {
				a.running = true
			}
		}
		s.mu.Unlock()
		s.runSpeed(ctx, n, target, trigger, started)
	}()
}

// speedErrorCodes are the codes of a failed run that are stored (the fleet's words; any other is "failed").
var speedErrorCodes = []string{"unreachable", "no_route", "timeout", "failed"}

// runSpeed is one measurement and what comes of it. A run that did not reach the agents (an end offline or too old, a test already
// running) stores nothing and is tried again later; one that ran and failed is stored as an error, and the earlier data stay.
func (s *Service) runSpeed(ctx context.Context, n, target store.NodeRow, trigger string, started time.Time) {
	res := s.speed.NodeSpeed(ctx, n.ID, target.ID)
	switch res.Error {
	case "":
	case "canceled":
		return
	case "busy":
		if ctx.Err() == nil {
			s.later(n.ID, kindNodeSpeed, busyRetry)
		}
		return
	case "node_offline", "agent_too_old":
		if ctx.Err() == nil {
			s.later(n.ID, kindNodeSpeed, noAnswerRetry)
		}
		return
	}
	row := store.NodeSpeedRow{NodeID: n.ID, AtUnix: s.now().Unix(), StartedUnix: started.Unix(), Trigger: trigger, State: "done",
		TargetID: target.ID, TargetName: reachText(target.Name, 200)}
	if res.Error != "" {
		row.State, row.Error = "error", res.Error
		if !slices.Contains(speedErrorCodes, row.Error) {
			row.Error = "failed"
		}
		s.log.Info("node speed failed", "node", n.ID, "target", target.ID, "error", row.Error)
	} else {
		row.DownKbit, row.UpKbit = int64(math.Round(res.DownMbitS*1000)), int64(math.Round(res.UpMbitS*1000))
		row.PingUS, row.JitterUS = int64(math.Round(res.PingMS*1000)), int64(math.Round(res.JitterMS*1000))
		row.Bytes = int64(res.DownBytes + res.UpBytes)
	}
	// the result is kept even when the service is ending; the panel waits for this write, so it has a bound
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.st.AddNodeSpeed(saveCtx, row); err != nil {
		s.warn(ctx, "store node speed", "node_check_store_failed", err)
	}
}
