package mist

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"time"

	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/plugin"
)

type credential struct {
	c              plugin.UserCred
	principal      string
	device, person *ratelimit.Limiter
}

type index struct {
	creds       []plugin.UserCred
	byDigest    map[[32]byte]*credential
	byPrincipal map[string]*credential
	byID        map[string]*credential
}

// The panel sends a verifier, never the bearer value. Accept only the one
// documented field; duplicated keys and unknown fields are invalid.
var verifier = regexp.MustCompile(`^\s*\{\s*"sha256"\s*:\s*"([0-9a-f]{64})"\s*\}\s*$`)
var bearer = regexp.MustCompile(`^[0-9a-f]{64}$`)

func digest(data []byte) ([32]byte, bool) {
	var d [32]byte
	matches := verifier.FindSubmatch(data)
	if len(matches) != 2 {
		return d, false
	}
	_, err := hex.Decode(d[:], matches[1])
	return d, err == nil
}

// update runs under the engine's reconcile lock. Readers see a complete old
// or new index. A verifier rotation invalidates already authenticated paths,
// even if the panel reused the credential id.
func (in *inbound) update(creds []plugin.UserCred) []string {
	old := in.idx.Load()
	next := &index{byDigest: map[[32]byte]*credential{}, byPrincipal: map[string]*credential{}, byID: map[string]*credential{}}
	ids := make(map[string]int)
	digests := make(map[[32]byte]int)
	for _, c := range creds {
		ids[c.CredID]++
		if d, ok := digest(c.Data); ok {
			digests[d]++
		}
	}
	var holders []ratelimit.Holder
	var warnings []string
	for _, c := range creds {
		d, ok := digest(c.Data)
		if !ok || c.CredID == "" || ids[c.CredID] != 1 || digests[d] != 1 || c.UserRateLimitBps != 0 && c.UserID == "" {
			warnings = append(warnings, "mist: ignored invalid or ambiguous credential")
			continue
		}
		c.Data = bytes.Clone(c.Data)
		entry := &credential{c: c}
		if old != nil {
			if prev := old.byDigest[d]; prev != nil && prev.c.CredID == c.CredID && prev.c.UserID == c.UserID && prev.c.DeviceID == c.DeviceID {
				entry.principal = prev.principal
				entry.device = prev.device
			}
		}
		if entry.principal == "" {
			in.generation++
			entry.principal = strconv.FormatUint(in.generation, 10) + ":" + c.CredID
		}
		switch {
		case c.RateLimitBps == 0:
			entry.device = nil
		case entry.device == nil:
			entry.device = ratelimit.New(c.RateLimitBps)
		case c.RateLimitBps != entry.device.BPS():
			entry.device.SetBPS(c.RateLimitBps)
		}
		if in.spec.Enabled && c.UserRateLimitBps != 0 && validAt(entry, in.e.env.Now()) {
			holders = append(holders, ratelimit.Holder{CredID: c.CredID, UserID: c.UserID, BPS: c.UserRateLimitBps})
		}
		next.creds = append(next.creds, c)
		next.byDigest[d], next.byPrincipal[entry.principal], next.byID[c.CredID] = entry, entry, entry
	}
	for id, limiter := range in.e.env.UserLimits.Sync(in.spec.ID, holders) {
		next.byID[id].person = limiter
	}
	in.idx.Store(next)
	if in.sessions != nil {
		in.kickExpired()
	}
	return warnings
}

func validAt(entry *credential, now time.Time) bool {
	return entry != nil && (entry.c.ValidUntil.IsZero() || now.Before(entry.c.ValidUntil))
}

func (in *inbound) authorize(token string) (string, bool) {
	if bearer.MatchString(token) {
		// Hash the UTF-8 token as issued, not its decoded bytes.
		entry := in.idx.Load().byDigest[sha256.Sum256([]byte(token))]
		if validAt(entry, in.e.env.Now()) {
			in.record(entry.c.CredID, delta{connects: 1})
			return entry.principal, true
		}
	}
	in.record("", delta{failed: 1})
	return "", false
}

func (in *inbound) allow(principal string) bool {
	return validAt(in.idx.Load().byPrincipal[principal], in.e.env.Now())
}

// person groups the devices of one user, over all inbounds. A credential without a user is on its own; a withdrawn one has no group, which
// the session server refuses.
func (in *inbound) person(principal string) string {
	cred := in.idx.Load().byPrincipal[principal]
	switch {
	case cred == nil:
		return ""
	case cred.c.UserID == "":
		return "credential " + in.spec.ID + " " + principal // principals repeat between inbounds
	default:
		return "user " + cred.c.UserID
	}
}

func (in *inbound) kickExpired() {
	for principal := range in.sessions.Counts() {
		if !in.allow(principal) {
			in.sessions.Kick(principal)
		}
	}
}

// The session limit bounds the scan. Also retire idle, disconnected sessions
// so they cannot occupy quota until the normal resume timeout.
func (in *inbound) enforceExpiry() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-in.done:
			return
		case <-ticker.C:
			in.kickExpired()
		}
	}
}

func (e *eng) Kick(_ context.Context, ids []string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	kicked := map[string]bool{}
	for _, in := range e.inbounds {
		if in.sessions == nil {
			continue
		}
		idx := in.idx.Load()
		for _, id := range ids {
			if c := idx.byID[id]; c != nil && in.sessions.Kick(c.principal) > 0 {
				kicked[id] = true
			}
		}
	}
	return len(kicked), nil
}
