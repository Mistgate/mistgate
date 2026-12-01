// Package proposaltest holds what the tests of the panel's proposals share: a made-up kind with an applier that keeps the
// contract of proposal.Applier, and ApplierContract, which every real applier of a kind must pass.
package proposaltest

import (
	"context"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Kind is the made-up kind the tests use: a value that is changed from one string to another (a real kind's change is a port
// or a target). Register it with proposal.Kinds before use (Register).
const Kind = "widget"

// Register puts Kind into proposal.Kinds with the limits, and returns the function that removes it (for t.Cleanup).
func Register(limits proposal.Limits, publicValues bool) func() {
	proposal.Kinds[Kind] = proposal.KindInfo{
		AutoClosed: map[string]string{"closed": "reason"}, PublicValues: publicValues, Revertible: true, Limits: limits,
	}
	return func() { delete(proposal.Kinds, Kind) }
}

// World is the thing a Fake changes and the node that has to accept it: one value, and whether the node works with it.
type World struct {
	mu        sync.Mutex
	value     string
	confirmed bool // the node runs with the value it was given
	rejects   bool // the node will refuse the next new value
	instant   bool // the node accepts a new value at once (AlwaysConfirm)
	Writes    int  // how many times the value was written
	Applies   int  // how many times the applier was called
}

// NewWorld is a world that holds value.
func NewWorld(value string) *World { return &World{value: value} }

// Get is the value now.
func (w *World) Get() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.value
}

// Set changes the value, as the owner would by hand; the node has not been told.
func (w *World) Set(v string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.value, w.confirmed = v, false
}

// Confirm makes the node accept the value it holds (the next check of the applier finds it working).
func (w *World) Confirm() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.confirmed = true
}

// AlwaysConfirm makes the node accept every new value at once, so one pass of the applier ends the proposal.
func (w *World) AlwaysConfirm() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.instant, w.confirmed = true, true
}

// Reject makes the node refuse the value it holds.
func (w *World) Reject() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rejects = true
}

func (w *World) compareAndSet(from, to string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.value != from {
		return false
	}
	w.value, w.confirmed = to, w.instant
	w.Writes++
	return true
}

// Applier is the applier of Kind over the world. It keeps the contract: a write that compares From, nothing written when the
// value already is To, "changed_meanwhile" for any other value, and the node's answer checked at the end.
func (w *World) Applier() proposal.Applier {
	return func(_ context.Context, p store.Proposal, _ time.Time) proposal.Result {
		w.mu.Lock()
		w.Applies++
		cur := w.value
		w.mu.Unlock()
		switch cur {
		case p.Change.From:
			if !w.compareAndSet(p.Change.From, p.Change.To) {
				return proposal.Result{} // lost a race: the next pass looks again
			}
		case p.Change.To:
		default:
			return proposal.Result{Status: store.ProposalStale, Code: "changed_meanwhile"}
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.rejects && w.value == p.Change.To {
			w.rejects = false
			w.value, w.confirmed = p.Change.From, false // the node refused: put the old value back
			w.Writes++
			return proposal.Result{Status: store.ProposalFailed, Code: "node_rejected", Params: map[string]string{"value": p.Change.To}}
		}
		if w.value == p.Change.To && w.confirmed {
			return proposal.Result{Status: store.ProposalApplied}
		}
		return proposal.Result{}
	}
}
