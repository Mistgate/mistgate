package resolver

import (
	"context"

	core "github.com/mistgate/mistgate-dns/resolver"
)

// Check asks the core that answers now, the standby one on standby, a random name past its cache (core.Resolver.Check).
func (h *Resolver) Check(ctx context.Context) (core.Check, error) { return h.current().Check(ctx) }

// Take returns what the resolver did since the last Take: Queries, Hits (stale answers from the cache among them), Blocked,
// Fallbacks (none of a standby core, where forwarding is the normal way) and SERVFAIL. The other fields are zero. What a
// core did is kept when it is replaced; the outcome of a query that still runs on a replaced core is not counted.
func (h *Resolver) Take() core.Counters {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fold()
	out := h.pending
	h.pending = core.Counters{}
	return out
}

// fold adds what the current core did since the last fold to what Take returns next. h.mu is held.
func (h *Resolver) fold() {
	if h.r == nil {
		return
	}
	c, p := h.r.Stats(), &h.pending
	p.Queries += c.Queries - h.folded.Queries
	p.Hits += c.Hits + c.StaleServed - h.folded.Hits - h.folded.StaleServed
	p.Blocked += c.Blocked - h.folded.Blocked
	p.SERVFAIL += c.SERVFAIL - h.folded.SERVFAIL
	if !h.standbyCore {
		p.Fallbacks += c.Fallbacks - h.folded.Fallbacks
	}
	h.folded = c
}
