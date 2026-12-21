package resolver

import (
	"sync"
	"time"
)

// Tunables. They are variables so tests can shorten them.
var (
	breakerWindow = 30 * time.Second // recursions are counted over this window
	breakerHold   = 60 * time.Second // recursion is skipped for this long once the breaker trips
)

const (
	breakerMin     = 20 // recursions needed in the window before the breaker may trip
	breakerPercent = 50 // trip when more than this share of them failed
	breakerSlots   = 30 // the window is kept as this many time slots, so a record costs O(slots), not O(queries)
)

// breaker stops recursion for a while when it keeps failing, so a client does not wait for a dead recursion path on
// every query.
type breaker struct {
	mu    sync.Mutex
	slots [breakerSlots]struct {
		id            int64 // which slot of time this counts; stale slots are reset on use
		total, failed int
	}
	until time.Time
	trips uint64
}

// open reports whether recursion may be tried now.
func (b *breaker) open(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !now.Before(b.until)
}

// record notes one recursion outcome and trips the breaker when the window holds enough recent failures.
func (b *breaker) record(now time.Time, failed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	width := breakerWindow / breakerSlots
	if width <= 0 {
		width = 1
	}
	id := now.UnixNano() / int64(width)
	s := &b.slots[id%breakerSlots]
	if s.id != id {
		s.id, s.total, s.failed = id, 0, 0
	}
	s.total++
	if failed {
		s.failed++
	}
	total, failures := 0, 0
	for i := range b.slots {
		if id-b.slots[i].id < breakerSlots {
			total += b.slots[i].total
			failures += b.slots[i].failed
		}
	}
	if total >= breakerMin && failures*100 > total*breakerPercent && !now.Before(b.until) {
		b.until = now.Add(breakerHold)
		b.trips++
	}
}

func (b *breaker) count() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.trips
}
