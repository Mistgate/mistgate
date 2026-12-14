//go:build mistv1

package mist

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

type trafficKey struct{ inbound, cred string }
type delta struct {
	up, down         uint64
	connects, failed uint32
}

// Atomically add to a single key. A simultaneous Collect either takes the
// update now, or deletes the old value and the update retries in a fresh slot.
func (in *inbound) record(id string, d delta) {
	m := &in.e.deltas
	key := trafficKey{in.spec.ID, id}
	for {
		old, loaded := m.LoadOrStore(key, d)
		if !loaded {
			return
		}
		v := old.(delta)
		v.up += d.up
		v.down += d.down
		v.connects += d.connects
		v.failed += d.failed
		if m.CompareAndSwap(key, old, v) {
			return
		}
	}
}

func (in *inbound) traffic(principal string, up, down int64) {
	// A pump can finish after the credential was revoked and removed.
	_, id, ok := strings.Cut(principal, ":")
	if ok && up >= 0 && down >= 0 {
		in.record(id, delta{up: uint64(up), down: uint64(down)})
	}
}

func (e *eng) Collect(ctx context.Context) (engine.Collected, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return engine.Collected{}, err
	}
	var out engine.Collected
	e.deltas.Range(func(key, _ any) bool {
		raw, ok := e.deltas.LoadAndDelete(key)
		if !ok {
			return true
		}
		k, d := key.(trafficKey), raw.(delta)
		if d.up != 0 || d.down != 0 {
			out.Traffic = append(out.Traffic, plugin.UserTraffic{CredID: k.cred, InboundID: k.inbound, Up: d.up, Down: d.down})
		}
		if d.connects != 0 || d.failed != 0 {
			out.Links = append(out.Links, plugin.LinkStat{CredID: k.cred, InboundID: k.inbound, Connects: d.connects, AuthFailed: d.failed})
		}
		return true
	})
	for _, in := range e.inbounds {
		if in.sessions == nil {
			continue
		}
		next := map[string]time.Time{}
		for principal, n := range in.sessions.Counts() {
			c := in.idx.Load().byPrincipal[principal]
			if !validAt(c, e.env.Now()) {
				continue
			}
			since, ok := in.firstSeen[principal]
			if !ok {
				since = e.env.Now()
			}
			next[principal] = since
			for range n {
				out.Sessions = append(out.Sessions, plugin.Session{CredID: c.c.CredID, InboundID: in.spec.ID, Since: since})
			}
		}
		in.firstSeen = next
	}
	slices.SortFunc(out.Traffic, func(a, b plugin.UserTraffic) int {
		return cmp.Or(strings.Compare(a.InboundID, b.InboundID), strings.Compare(a.CredID, b.CredID))
	})
	slices.SortFunc(out.Sessions, func(a, b plugin.Session) int {
		return cmp.Or(strings.Compare(a.InboundID, b.InboundID), strings.Compare(a.CredID, b.CredID), a.Since.Compare(b.Since))
	})
	slices.SortFunc(out.Links, func(a, b plugin.LinkStat) int {
		return cmp.Or(strings.Compare(a.InboundID, b.InboundID), strings.Compare(a.CredID, b.CredID))
	})
	return out, nil
}
