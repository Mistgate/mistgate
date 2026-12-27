package dnstunnel

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"sort"
	"sync/atomic"
	"time"

	mgdns "masterdnsvpn-go"

	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/plugin"
)

// index is immutable once stored in inbound.idx: the hooks of the fork read it without a lock, so Apply replaces it with a
// new one instead of editing it. The fork names a credential by its kid (16 hex characters, the id on the device), the panel
// by CredID; both ways are here.
type index struct {
	byID  map[string]*credState
	byKID map[string]*credState
	fork  *mgdns.CredentialIndex // the same devices, for the fork's server
}

type credState struct {
	inboundID string
	id        string
	kid       string
	secret    [sha256.Size]byte      // of "<kid>.<key>", to tell a kept credential from a re-keyed one
	owner     atomic.Pointer[string] // the user id; the panel may give a kept credential to another user

	validUntil atomic.Int64
	limit      atomic.Pointer[ratelimit.Limiter]
	person     atomic.Pointer[ratelimit.Limiter]
	up, down   atomic.Uint64
	held       atomic.Int32 // connections to the internet and calls that may still count traffic for this credential
	removed    atomic.Bool
}

// userID is the person the credential belongs to, "" when unknown.
func (cs *credState) userID() string {
	if id := cs.owner.Load(); id != nil {
		return *id
	}
	return ""
}

func (cs *credState) expired(now time.Time) bool {
	until := cs.validUntil.Load()
	return until != 0 && now.Unix() >= until
}

// credData is UserCred.Data: the device's id and key as the panel issued them ("<kid>.<key>" is the device's credential,
// the key is 64 hex or 43 base64url characters).
type credData struct {
	KID string `json:"kid"`
	Key string `json:"key"`
}

// buildIndex returns the index for creds, the credentials it accepted and a warning (never a key) for each one it skipped.
// A credential that kept its id and key keeps its state, so its counters and its sessions go on.
func buildIndex(inboundID string, old *index, creds []plugin.UserCred, users *ratelimit.Registry) (*index, []plugin.UserCred, []string) {
	ordered := cloneCreds(creds)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].CredID < ordered[j].CredID })
	next := &index{byID: make(map[string]*credState, len(ordered)), byKID: make(map[string]*credState, len(ordered))}
	type parsed struct {
		cred   plugin.UserCred
		kid    string
		secret [sha256.Size]byte
		ids    mgdns.Credential
	}
	var list []parsed
	var accepted []plugin.UserCred
	var warnings []string
	seenID := make(map[string]struct{}, len(ordered))
	seenKID := make(map[string]struct{}, len(ordered))
	for _, cred := range ordered {
		if cred.CredID == "" {
			warnings = append(warnings, "credential without an id was skipped")
			continue
		}
		if _, dup := seenID[cred.CredID]; dup {
			warnings = append(warnings, "duplicate credential id was skipped")
			continue
		}
		seenID[cred.CredID] = struct{}{}
		var d credData
		if err := json.Unmarshal(cred.Data, &d); err != nil {
			warnings = append(warnings, "credential data was invalid")
			continue
		}
		secret := d.KID + "." + d.Key
		parsedCred, err := mgdns.ParseCredential(secret)
		if err != nil {
			warnings = append(warnings, "credential kid or key was invalid")
			continue
		}
		kid := parsedCred.ID()
		if _, dup := seenKID[kid]; dup {
			warnings = append(warnings, "duplicate credential kid was skipped")
			continue
		}
		seenKID[kid] = struct{}{}
		list = append(list, parsed{cred: cred, kid: kid, secret: sha256.Sum256([]byte(secret)), ids: parsedCred})
		accepted = append(accepted, cred)
	}

	holders := make([]ratelimit.Holder, len(list))
	for i, p := range list {
		holders[i] = ratelimit.Holder{CredID: p.cred.CredID, UserID: p.cred.UserID, BPS: p.cred.UserRateLimitBps}
	}
	personLimits := users.Sync(inboundID, holders)

	forkCreds := make([]mgdns.Credential, 0, len(list))
	for _, p := range list {
		forkCreds = append(forkCreds, p.ids)
		var cs *credState
		if old != nil {
			if prev := old.byID[p.cred.CredID]; prev != nil && prev.kid == p.kid && subtle.ConstantTimeCompare(prev.secret[:], p.secret[:]) == 1 {
				cs = prev
			}
		}
		if cs == nil {
			cs = &credState{inboundID: inboundID, id: p.cred.CredID, kid: p.kid, secret: p.secret}
		}
		// A kept credential is live: the hooks read its fields, so nothing but its atomics is written here.
		cs.removed.Store(false)
		userID := p.cred.UserID
		cs.owner.Store(&userID)
		var validUntil int64
		if !p.cred.ValidUntil.IsZero() {
			validUntil = p.cred.ValidUntil.Unix()
		}
		cs.validUntil.Store(validUntil)
		switch current := cs.limit.Load(); {
		case p.cred.RateLimitBps == 0:
			cs.limit.Store(nil)
		case current == nil || current.BPS() != p.cred.RateLimitBps:
			cs.limit.Store(ratelimit.New(p.cred.RateLimitBps))
		}
		cs.person.Store(personLimits[p.cred.CredID])
		next.byID[p.cred.CredID] = cs
		next.byKID[p.kid] = cs
	}
	next.fork, _ = mgdns.NewCredentialIndex(forkCreds...) // the kids are distinct: the only error is a duplicate
	return next, accepted, warnings
}
