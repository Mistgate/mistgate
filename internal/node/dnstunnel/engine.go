// Package dnstunnel is the node's DNS tunnel engine (experimental): the Mistgate fork of MasterDnsVPN, in-process. The node
// is the authoritative server of one zone per inbound, and the tunnel rides inside ordinary DNS queries that the devices'
// recursive resolvers deliver to it, so it works where only DNS gets out. The engine owns the sockets (UDP and TCP port
// 53 on each public IPv4 address of the node, see listen.go) and feeds every DNS message to the fork's server; the fork
// answers the zone itself (SOA, NS, A, REFUSED for names outside it), decrypts the tunnel and calls the engine to connect
// a stream (through Env.Egress) or to resolve a DNS query (through the node's resolvers).
//
// Nothing runs until an enabled inbound exists: no socket, no goroutine, no key file.
package dnstunnel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	mgdns "masterdnsvpn-go"

	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/ratelimit"
	"github.com/mistgate/mistgate/internal/node/resolver"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

const Protocol = "dnstunnel"

// Codes of the journal entries of this engine (the "code" attribute of every Warn and Error).
const (
	codeStartFailed = "dnstunnel_start_failed"
	codePortBusy    = "dnstunnel_port_busy"
	codeKeyFailed   = "dnstunnel_key_failed"
	codeResolveFail = "dnstunnel_resolve_failed"
)

// Addrs lists the IPv4 addresses the engine listens on. Production: every public-looking address of the node's interfaces
// (hostAddrs); tests replace it with loopback.
var Addrs = hostAddrs

// FactoryAt returns the engine factory; keyPath is the file that holds the node's static key, made at the first enabled
// inbound (key.go).
func FactoryAt(keyPath string) engine.Factory {
	return func(env engine.Env) (engine.Engine, error) { return newEngine(env, keyPath, defaultTimings), nil }
}

type timings struct {
	// rescan is how often the engine looks for new and vanished addresses of the node.
	rescan time.Duration
}

var defaultTimings = timings{rescan: 60 * time.Second}

type eng struct {
	env engine.Env
	log *slog.Logger
	now func() time.Time
	out func(string) (engine.Egress, error)
	dns func() []string
	// The server's own resolver, what an empty resolver list means: where it is and how the node reaches it. It is often a
	// loopback or private address, which the egress of the clients refuses; the client chooses only the question.
	hostDNS func() []string
	hostOut engine.Egress
	users   *ratelimit.Registry
	key     *nodeKey
	timing  timings

	mu       sync.Mutex
	inbounds map[string]*inbound
	retired  []*credState // removed or re-keyed credentials whose traffic is not collected yet
	closed   bool
}

var _ engine.Engine = (*eng)(nil)

func newEngine(env engine.Env, keyPath string, ts timings) *eng {
	e := &eng{env: env, log: env.Log, now: env.Now, out: env.Egress, dns: env.DNS, hostDNS: resolver.HostResolvers, hostOut: egress.New(nil, egress.AllowPrivate()),
		users: env.UserLimits, key: &nodeKey{path: keyPath}, timing: ts, inbounds: map[string]*inbound{}}
	if e.log == nil {
		e.log = slog.Default()
	}
	if e.now == nil {
		e.now = time.Now
	}
	if e.users == nil {
		e.users = ratelimit.NewRegistry()
	}
	if e.out == nil {
		direct := egress.New(env.DNS)
		e.out = func(name string) (engine.Egress, error) {
			if name != "" && name != "direct" {
				return nil, fmt.Errorf("egress %q is not available", name)
			}
			return direct, nil
		}
	}
	return e
}

func (e *eng) Protocol() string { return Protocol }

func (e *eng) Version() string { return "MasterDnsVPN " + mgdns.Version[:7] + " + mistgate" }

func (e *eng) Capabilities() engine.Capabilities {
	return engine.Capabilities{RateLimitPerCred: true, RateLimitPerUser: true, HardExpiry: true}
}

// ServerPublicKey is the public half of the node's static key: the value every device is given with its credential
// (server_public_key). It is empty until the first enabled inbound made the key. Health carries it to the panel.
func (e *eng) ServerPublicKey() string { return e.key.public() }

func (e *eng) Apply(ctx context.Context, spec plugin.InboundSpec, creds []plugin.UserCred) (engine.ApplyReport, error) {
	cfg, err := parseSpec(spec)
	if err != nil {
		return engine.ApplyReport{}, fmt.Errorf("dnstunnel inbound %q: %w", spec.ID, err)
	}
	spec = cloneSpec(spec)
	hash := statehash.Spec(spec)

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return engine.ApplyReport{}, errors.New("dnstunnel: engine is closed")
	}
	old := e.inbounds[spec.ID]
	var oldIndex *index
	if old != nil {
		oldIndex = old.idx.Load()
	}
	next, accepted, warnings := buildIndex(spec.ID, oldIndex, creds, e.users)
	report := func(restarted bool) engine.ApplyReport {
		return engine.ApplyReport{SpecHash: hash, CredCount: len(accepted), Restarted: restarted, Warnings: warnings}
	}

	if old != nil && old.specHash == hash && old.settled() {
		// The same inbound with another set of devices: the fork swaps its credential index, the sessions of the devices
		// that stay are not touched, those of removed or re-keyed ones are closed.
		old.creds = accepted
		old.swap(next)
		e.retireMissing(oldIndex, next)
		return report(false), nil
	}

	in := &inbound{e: e, spec: spec, specHash: hash, cfg: cfg, creds: accepted, state: plugin.RunStarting, since: time.Now()}
	in.idx.Store(next)
	restarted := false
	if old != nil {
		old.mu.Lock()
		restarted = old.state == plugin.RunRunning
		in.restarts = old.restarts
		if restarted {
			in.restarts++
		}
		old.mu.Unlock()
		old.stop() // the same port: the old sockets go first
		e.retireMissing(oldIndex, next)
	}
	e.inbounds[spec.ID] = in

	if !spec.Enabled {
		in.setState(plugin.RunStopped, "disabled")
		return report(restarted), nil
	}
	if err := in.start(ctx); err != nil {
		in.stop()
		in.setState(plugin.RunFailed, err.Error())
		return engine.ApplyReport{SpecHash: hash, CredCount: len(accepted), Restarted: restarted, Warnings: warnings}, fmt.Errorf("dnstunnel inbound %q: %w", spec.ID, err)
	}
	return report(restarted), nil
}

// retireMissing keeps the credentials that left the index (or changed their key) in e.retired until Collect has handed out
// what they counted: a stopped session counts its last bytes after the credential is gone.
func (e *eng) retireMissing(old, next *index) {
	if old == nil {
		return
	}
	for id, cs := range old.byID {
		if next.byID[id] != cs {
			cs.removed.Store(true)
			e.retired = append(e.retired, cs)
		}
	}
}

func (e *eng) Remove(_ context.Context, inboundID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if in := e.inbounds[inboundID]; in != nil {
		e.drop(in)
	}
	return nil
}

func (e *eng) drop(in *inbound) {
	in.stop()
	e.users.Sync(in.spec.ID, nil)
	for _, cs := range in.idx.Load().byID {
		cs.removed.Store(true)
		e.retired = append(e.retired, cs)
	}
	delete(e.inbounds, in.spec.ID)
}

func (e *eng) Collect(ctx context.Context) (engine.Collected, error) {
	if err := ctx.Err(); err != nil {
		return engine.Collected{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out engine.Collected
	flush := func(cs *credState) {
		if up, down := cs.up.Swap(0), cs.down.Swap(0); up != 0 || down != 0 {
			out.Traffic = append(out.Traffic, plugin.UserTraffic{CredID: cs.id, InboundID: cs.inboundID, Up: up, Down: down})
		}
	}
	for _, in := range e.sortedInbounds() {
		ix := in.idx.Load()
		for _, cs := range ix.byID {
			flush(cs)
		}
		if in.srv == nil {
			continue
		}
		for _, s := range in.srv.Sessions() {
			if cs := ix.byKID[s.CredentialID]; cs != nil {
				out.Sessions = append(out.Sessions, plugin.Session{CredID: cs.id, InboundID: in.spec.ID, Since: s.Created})
			}
		}
	}
	kept := e.retired[:0]
	for _, cs := range e.retired {
		held := cs.held.Load() > 0 // before the counters: what is counted between the two stays for the next Collect
		flush(cs)
		if held {
			kept = append(kept, cs)
		}
	}
	e.retired = kept
	sort.Slice(out.Traffic, func(i, j int) bool {
		a, b := out.Traffic[i], out.Traffic[j]
		return a.InboundID < b.InboundID || (a.InboundID == b.InboundID && a.CredID < b.CredID)
	})
	sort.Slice(out.Sessions, func(i, j int) bool {
		a, b := out.Sessions[i], out.Sessions[j]
		return a.InboundID < b.InboundID || (a.InboundID == b.InboundID && (a.CredID < b.CredID || (a.CredID == b.CredID && a.Since.Before(b.Since))))
	})
	return out, nil
}

// Kick closes every session of the credentials at once (the fork's CloseCredential): the next query of the device finds no
// session. The device may start a new one with its credential, which stays valid; remove the credential to end that.
func (e *eng) Kick(_ context.Context, credIDs []string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	hit := map[string]struct{}{}
	for _, in := range e.sortedInbounds() {
		if in.srv == nil {
			continue
		}
		ix := in.idx.Load()
		for _, id := range credIDs {
			if cs := ix.byID[id]; cs != nil && in.srv.CloseCredential(cs.kid) > 0 {
				hit[id] = struct{}{}
			}
		}
	}
	return len(hit), nil
}

func (e *eng) Observed() []statehash.Inbound {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]statehash.Inbound, 0, len(e.inbounds))
	for _, in := range e.sortedInbounds() {
		out = append(out, statehash.Inbound{Spec: cloneSpec(in.spec), Creds: cloneCreds(in.creds)})
	}
	return out
}

func (e *eng) Health() []plugin.EngineHealth {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]plugin.EngineHealth, 0, len(e.inbounds))
	for _, in := range e.sortedInbounds() {
		in.mu.Lock()
		out = append(out, plugin.EngineHealth{InboundID: in.spec.ID, State: in.state, Detail: in.detail, Restarts: in.restarts, Since: in.since,
			ServerPublicKey: e.key.public()})
		in.mu.Unlock()
	}
	return out
}

func (e *eng) Close(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, in := range e.sortedInbounds() {
		e.drop(in)
	}
	return nil
}

func (e *eng) sortedInbounds() []*inbound {
	ids := make([]string, 0, len(e.inbounds))
	for id := range e.inbounds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*inbound, len(ids))
	for i, id := range ids {
		out[i] = e.inbounds[id]
	}
	return out
}

func cloneSpec(spec plugin.InboundSpec) plugin.InboundSpec {
	spec.Settings = append(spec.Settings[:0:0], spec.Settings...)
	return spec
}

func cloneCreds(in []plugin.UserCred) []plugin.UserCred {
	out := make([]plugin.UserCred, len(in))
	for i, c := range in {
		c.Data = append(c.Data[:0:0], c.Data...)
		out[i] = c
	}
	return out
}
