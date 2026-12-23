package agent

import (
	"context"
	"sync"
)

// mirrorPlaces bounds what the requests of a mirror hold in memory at once: so many places, and of them so many for one
// source. A client that asks and does not read keeps its place until the time of sending is up, so without the second bound
// one subscriber could take them all.
type mirrorPlaces struct {
	total, each int

	mu   sync.Mutex
	used int
	held map[string]int
	free chan struct{} // closed when a place is given back, and replaced
}

func newMirrorPlaces(total, each int) *mirrorPlaces {
	return &mirrorPlaces{total: total, each: each, held: map[string]int{}, free: make(chan struct{})}
}

// try takes a place for source if there is one now; free is closed when the answer may have changed.
func (p *mirrorPlaces) try(source string) (ok bool, free <-chan struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used >= p.total || p.held[source] >= p.each {
		return false, p.free
	}
	p.used++
	p.held[source]++
	return true, nil
}

// take waits for a place until ctx ends.
func (p *mirrorPlaces) take(ctx context.Context, source string) bool {
	for {
		ok, free := p.try(source)
		if ok {
			return true
		}
		select {
		case <-free:
		case <-ctx.Done():
			return false
		}
	}
}

func (p *mirrorPlaces) give(source string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.used--
	if p.held[source]--; p.held[source] == 0 {
		delete(p.held, source)
	}
	close(p.free)
	p.free = make(chan struct{})
}

// share says source holds all it may.
func (p *mirrorPlaces) share(source string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.held[source] >= p.each
}

// sendFrom moves a request whose answer of size bytes is ready from its place in from to one of h.sending, so that a client
// that takes its time holds up nobody who still needs the panel or a snapshot. A small answer needs no place at all. ok is
// false when so many answers wait for this source already: kept in from, the next ones would take that from the others. An
// answer too large for h.sending, or one that finds it full of others, stays where it is. done gives back what the request
// holds then.
func (h *subMirrorHandler) sendFrom(from *mirrorPlaces, source string, size int) (done func(), ok bool) {
	stay := func() { from.give(source) }
	if size <= mirrorSendSmall {
		from.give(source)
		return func() {}, true
	}
	if size <= mirrorSendBody {
		if taken, _ := h.sending.try(source); taken {
			from.give(source)
			return func() { h.sending.give(source) }, true
		}
		if h.sending.share(source) {
			return stay, false
		}
	}
	return stay, true
}

func (p *mirrorPlaces) inUse() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.used
}
