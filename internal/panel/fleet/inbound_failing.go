package fleet

import (
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A node starts an inbound that stopped by itself again without an ApplyResult, and may fail to: only its statistics say how
// an inbound is doing between two applies.

// maxFailingInbounds bounds what the session state keeps of them.
const maxFailingInbounds = 64

// failingInbound is one inbound that was reported failed, in panel time (unix seconds).
type failingInbound struct {
	Since int64 `json:"s"`
	Up    int64 `json:"u,omitempty"` // running again since; 0 = not running
}

// trackFailing takes one batch's health into state.Failing. An entry keeps its Since through every new attempt, and goes once
// the inbound has run for store.InboundFailingAfter, is stopped or is gone: one that dies soon after each start stays.
func trackFailing(state *SessionState, health []*agentv1.InboundHealth, now time.Time) {
	next := make(map[string]failingInbound)
	added := 0
	for i, h := range health {
		if i == maxLiveRunningInbounds {
			break
		}
		if h == nil || h.InboundId == "" {
			continue
		}
		id := clip(h.InboundId, 64)
		f, known := state.Failing[id]
		if _, seen := next[id]; seen {
			continue
		}
		switch h.State {
		case agentv1.InboundRunState_INBOUND_RUN_STATE_FAILED:
			if !known {
				if len(state.Failing)+added >= maxFailingInbounds {
					continue
				}
				added++
				f.Since = now.Unix()
			}
			f.Up = 0
		case agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING:
			if !known {
				continue
			}
			if f.Up == 0 {
				f.Up = now.Unix()
			}
			if now.Unix()-f.Up >= int64(store.InboundFailingAfter/time.Second) {
				continue
			}
		case agentv1.InboundRunState_INBOUND_RUN_STATE_STOPPED:
			continue
		default: // starting: an attempt, not an outcome
			if !known {
				continue
			}
		}
		next[id] = f
	}
	if len(next) == 0 {
		next = nil
	}
	state.Failing = next
}

// runningStats is the inbounds the batch reports as running, with when each started. A start further ahead than maxFuture
// is a wrong clock and says nothing (store.IngestStats heals a failed row by it).
func runningStats(st *agentv1.StatsBatch, now time.Time) []store.FleetRunning {
	var running []store.FleetRunning
	for i, h := range st.Health {
		if i == maxLiveRunningInbounds {
			break
		}
		if h.GetState() != agentv1.InboundRunState_INBOUND_RUN_STATE_RUNNING || h.StartedAtUnix <= 0 || h.StartedAtUnix > now.Add(maxFuture).Unix() {
			continue
		}
		running = append(running, store.FleetRunning{InboundID: h.InboundId, StartedAt: time.Unix(h.StartedAtUnix, 0).UTC()})
	}
	return running
}
