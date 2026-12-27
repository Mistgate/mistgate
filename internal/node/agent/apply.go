package agent

import (
	"context"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

// applyDesired merges one DesiredState into the model, drives the engines to it and describes the outcome.
// It returns nil for a message that is ignored (an old delta).
func (a *Agent) applyDesired(ctx context.Context, ds *pb.DesiredState) *pb.ApplyResult {
	start := time.Now()
	cur := a.snapshotModel()
	res := &pb.ApplyResult{Revision: ds.Revision}
	done := func() *pb.ApplyResult {
		res.DurationMs = uint32(time.Since(start).Milliseconds())
		return res
	}
	if ds.BaseRevision != 0 && ds.Revision < cur.revision {
		a.log.Debug("old delta ignored", "revision", ds.Revision, "applied", cur.revision)
		a.forgetGateLogins(ds.Settings)
		return nil
	}
	if ds.BaseRevision != 0 && ds.Revision == cur.revision { // re-delivery of what we already run
		a.persistModel(cur, true)
		res.Status = pb.ApplyStatus_APPLY_STATUS_APPLIED
		res.StateHash = a.observedHash(cur)
		res.Inbounds = a.cachedResults(cur)
		res.Status = applyStatus(res.Inbounds)
		if cur.partial {
			res.Status = pb.ApplyStatus_APPLY_STATUS_PARTIAL
		}
		res.Relays = a.relay.results
		res.Bridges = a.bridgeResults()
		return done()
	}

	next, err := merge(cur, ds, a.knows)
	var partial *partialStateError
	if err != nil && errors.As(err, &partial) {
		err = nil
	}
	switch {
	case errors.Is(err, errBaseMismatch):
		a.log.Info("delta on the wrong base", "base", ds.BaseRevision, "applied", cur.revision)
		res.Status, res.Error = pb.ApplyStatus_APPLY_STATUS_BASE_MISMATCH, err.Error()
		res.StateHash = a.observedHash(cur)
		return done()
	case err != nil:
		a.log.Warn("desired state rejected", "code", "desired_state_rejected", "revision", ds.Revision, "err", err)
		res.Status, res.Error = pb.ApplyStatus_APPLY_STATUS_REJECTED, err.Error()
		res.StateHash = a.observedHash(cur)
		return done()
	}
	if partial != nil {
		a.reportStateIssues(partial.issues)
	}
	if ds.Settings != nil {
		// Latched before the store: a switch-off that marks the node leaves no moment without DNS. ds.Settings is also
		// next.settings, so the saved model keeps the mark too.
		a.keepResolverGiven(ds.Settings)
		a.settings.Store(ds.Settings)
		a.kickResolverHealth()
		a.applySubHost(ds.Settings) // before the fronts are planned below
		if ds.Settings.GetOsStatus() {
			a.wakeOsStatusReader()
		}
		a.configureNetworks(ds.Settings)
		a.wakeBlocklist()
		a.mirror.set(ds.Settings.SubMirrorKey, ds.Settings.SubMirror)
		a.applyPanelLink(ds.Settings) // a new address is tried at the next reconnect: this session and its work go on
	}
	a.startAwgKmod(ctx, next)
	if ds.StateHash != "" && ds.StateHash != next.hash() {
		// Not fatal: the authoritative comparison is the observed hash below, but this tells us whether the
		// merge itself diverged from the panel's idea of the state.
		a.log.Warn("merged state hash differs from the panel's", "code", "state_hash_mismatch", "revision", ds.Revision, "base", ds.BaseRevision)
	}

	if added, removed, changed, _ := diffModels(cur, next); added+removed+changed != 0 {
		for _, r := range a.revivals { // another inbound may have let go of what a failed one waits for: try at once
			r.next = time.Time{}
		}
	}
	results := a.reconcile(ctx, next, nil)
	a.setModel(next)
	a.noteRemoved(ds, next)
	a.persistModel(next, false)
	res.Status = applyStatus(results)
	if partial != nil || next.partial {
		res.Status = pb.ApplyStatus_APPLY_STATUS_PARTIAL
	}
	res.Inbounds = results
	res.Relays = a.relay.results
	res.Bridges = a.bridgeResults()
	res.StateHash = a.observedHash(next)
	if ds.BaseRevision == 0 { // deltas are frequent; only a full apply is an event worth reporting
		added, removed, changed, users := diffModels(cur, next)
		a.event(pb.Severity_SEVERITY_INFO, "state_applied", "", map[string]string{
			"revision": strconv.FormatUint(next.revision, 10), "inbounds": strconv.Itoa(len(results)),
			"added": strconv.Itoa(added), "removed": strconv.Itoa(removed), "changed": strconv.Itoa(changed), "users": strconv.Itoa(users),
		})
	}
	a.log.Info("desired state applied", "revision", next.revision, "full", ds.BaseRevision == 0, "inbounds", len(results), "status", res.Status)
	return done()
}

func applyStatus(results []*pb.InboundResult) pb.ApplyStatus {
	for _, r := range results {
		if r.Error != "" {
			return pb.ApplyStatus_APPLY_STATUS_PARTIAL
		}
	}
	return pb.ApplyStatus_APPLY_STATUS_APPLIED
}

// diffModels counts what a full apply changed against the state the agent held: inbounds added, removed, with another
// spec, and credentials (users' devices) added, removed or changed across all inbounds present on both sides.
func diffModels(cur, next *model) (added, removed, changed, creds int) {
	for id, n := range next.inbounds {
		o := cur.inbounds[id]
		if o == nil {
			added++
			creds += len(n.creds)
			continue
		}
		if statehash.Spec(o.spec) != statehash.Spec(n.spec) {
			changed++
		}
		for cid, nc := range n.creds {
			if oc, ok := o.creds[cid]; !ok || !reflect.DeepEqual(oc, nc) {
				creds++
			}
		}
		for cid := range o.creds {
			if _, ok := n.creds[cid]; !ok {
				creds++
			}
		}
	}
	for id, o := range cur.inbounds {
		if next.inbounds[id] == nil {
			removed++
			creds += len(o.creds)
		}
	}
	return
}

// reconcile drives the engines and the host to next. Inbounds whose spec and ACTIVE credential set are
// unchanged since the last successful apply are not touched, so a change on one inbound never disturbs
// the others. force lists inbounds that must be applied even if unchanged (restart).
func (a *Agent) reconcile(ctx context.Context, next *model, force map[string]bool) []*pb.InboundResult {
	prev := a.snapshotModel()
	prevRelayClaims := a.relay.claims
	fronts := a.planShares(next) // before the removal below, which needs to know who changes place
	// The host side of the L3 protocols comes first (l3.go): WARP, then the routes and the firewall of the tunnel
	// interfaces, then the engines that create those interfaces. An inbound that depends on a step that failed is
	// blocked (a.blocked) instead of started.
	a.engineSettings(ctx, next)
	a.syncWarp(ctx, next)
	a.syncTunnels(ctx, next)
	reverseClaims := a.listeningRelayTCPClaims(next)
	if len(reverseClaims) > 0 || (next.bridgeServe != nil && next.bridgeServe.Port != 0) {
		preRelayClaims := withRelayClaims(tcpPortClaims(next), reverseClaims)
		preRelayClaims = mergeTCPPortClaims(withRelayClaims(tcpPortClaims(prev), prevRelayClaims), preRelayClaims)
		a.syncTCPClaims(ctx, preRelayClaims)
	}
	a.syncBridgeServe(ctx, next)
	// The forwards come before the engines too: a TCP port a forward holds is a claim like an inbound's, so a decoy site
	// gives it up while the forward is installed and keeps it when the forward failed.
	a.syncRelays(ctx, next)
	nextTCP := withRelayClaims(tcpPortClaims(next), a.relay.claims)
	claimedTCP := mergeTCPPortClaims(withRelayClaims(tcpPortClaims(prev), prevRelayClaims), nextTCP)
	var removedFailures []*pb.InboundResult
	for _, id := range prev.ids() {
		old := prev.inbounds[id]
		n := next.inbounds[id]
		// An inbound that runs somewhere else than the plan puts it (alone, behind a front, or not at all) is removed and
		// applied again: a port is held by the front or by one engine, never by both.
		moved := a.held[id] != nil && a.held[id].place != a.place[id]
		if n != nil && n.parseErr == "" && n.applyErr == "" && n.spec.Protocol == old.spec.Protocol && !moved {
			continue
		}
		if moved && n != nil {
			if a.replaced == nil {
				a.replaced = map[string]bool{}
			}
			a.replaced[id] = true
		}
		if e := a.engines[old.spec.Protocol]; e != nil {
			if err := a.removeEngine(ctx, old.spec.Protocol, e, id); err != nil {
				if isEnginePanic(err) {
					if n != nil {
						n.applyErr = err.Error()
					} else {
						removedFailures = append(removedFailures, &pb.InboundResult{InboundId: id, State: pb.InboundRunState_INBOUND_RUN_STATE_FAILED, Error: err.Error()})
						a.event(pb.Severity_SEVERITY_ERROR, "engine_failed", id, map[string]string{"error": err.Error()})
					}
				} else {
					a.log.Warn("remove inbound", "code", "inbound_remove_failed", "inbound", id, "err", err)
				}
			}
		}
		delete(a.held, id)
		delete(a.revivals, id)
	}
	a.syncTCPClaims(ctx, claimedTCP) // a Hysteria2 site gives its TCP port up here, before the front binds it
	a.syncFronts(fronts)
	a.syncHost(ctx, fronts)
	a.syncMirror(ctx, fronts)
	a.syncGate(ctx, fronts)
	now := a.now()
	results := make([]*pb.InboundResult, 0, len(next.inbounds))
	for _, id := range next.ids() {
		results = append(results, a.applyInbound(ctx, next.inbounds[id], now, force[id]))
	}
	a.syncTCPClaims(ctx, nextTCP)
	a.markRoutes(results)
	// NFQUEUE rules are installed before an AWG interface is created. Refresh its interface-index map now that
	// the engines have applied, so packets use exact active interface identities from this point on.
	a.syncTorrentGuardApplied(ctx, next, results)
	active := successfullyAppliedEnabledInbounds(results)
	hops := a.syncHops(ctx, next, results, active)
	firewallReady := a.syncInboundPorts(ctx, next, active, hops)
	a.startReverseRelays(firewallReady)
	a.syncBridgeDials(ctx, next, results)
	a.noteCerts(results)
	results = append(results, removedFailures...)
	var failed []string
	for _, r := range results {
		if r.Error != "" {
			failed = append(failed, r.InboundId)
		}
	}
	a.failedApply.Store(&failed)
	a.publishBridgeInfo()
	return results
}

func tcpPortClaims(next *model) map[uint16]string {
	claimed := make(map[uint16]string)
	for _, id := range next.ids() {
		spec := next.inbounds[id].spec
		if next.inbounds[id].parseErr == "" && next.inbounds[id].applyErr == "" && spec.Enabled && spec.Listen.Network == "tcp" {
			if _, exists := claimed[spec.Listen.Port]; !exists { // ids are sorted; keep the same lower-id winner as hop checks
				claimed[spec.Listen.Port] = id
			}
		}
	}
	if next.bridgeServe != nil && next.bridgeServe.Port != 0 {
		if _, exists := claimed[next.bridgeServe.Port]; !exists {
			claimed[next.bridgeServe.Port] = "bridge-site"
		}
	}
	return claimed
}

func mergeTCPPortClaims(prev, next map[uint16]string) map[uint16]string {
	claimed := make(map[uint16]string, len(prev)+len(next))
	for port, id := range prev {
		claimed[port] = id
	}
	for port, id := range next {
		claimed[port] = id
	}
	return claimed
}

func (a *Agent) syncTCPClaims(ctx context.Context, claimed map[uint16]string) {
	for _, protocol := range a.protocols {
		if user, ok := a.engines[protocol].(engine.TCPPortUser); ok {
			user.TCPClaims(ctx, claimed)
		}
	}
}

func (a *Agent) applyInbound(ctx context.Context, in *inbound, now time.Time, force bool) *pb.InboundResult {
	spec := in.spec
	eng := a.engines[spec.Protocol]
	creds := in.active(now)
	expired := len(in.creds) - len(creds)
	sh, ch := statehash.Spec(spec), statehash.Creds(creds)
	h := a.held[spec.ID]
	// An inbound that may not run now (egress WARP without WARP, or the host side of its path failed) is checked before
	// the cache: a running one is stopped, there is never a silent direct exit.
	why, blocked := a.blocked[spec.ID]
	blocked = blocked && spec.Enabled
	mayRun := !blocked && in.parseErr == "" && in.applyErr == "" && a.noRun[spec.ID] == ""
	crashed := ""
	if force {
		a.forgetCrash(spec.ID)
	}
	if mayRun {
		crashed = a.crashHeld(spec.ID, sh)
	}
	mayRun = mayRun && crashed == ""
	if !mayRun || !spec.Enabled || force || h == nil || h.spec != sh {
		delete(a.revivals, spec.ID)
	}
	wasFailing := h != nil && h.res.State == pb.InboundRunState_INBOUND_RUN_STATE_FAILED
	down := false // it is not running although it should: it failed after its start, or the start itself failed
	if mayRun && spec.Enabled && h != nil && h.spec == sh {
		live, known := liveState(eng, spec.ID)
		// STARTING after a start that failed: a panic left it half way.
		down = (known && live == plugin.RunFailed) || (wasFailing && (!known || live == plugin.RunStarting))
	}
	if r := a.revivals[spec.ID]; down && r != nil {
		r.alive = time.Time{} // also in a pause: it may come back by itself before the next try
	}
	if mayRun && h != nil && !force && h.spec == sh && h.creds == ch {
		r, clock := a.revivals[spec.ID], a.clock()
		switch {
		case down && r != nil && clock.Before(r.next): // the pause between two tries
			res := proto.Clone(h.res).(*pb.InboundResult)
			a.refreshState(res)
			res.State = pb.InboundRunState_INBOUND_RUN_STATE_FAILED
			return res
		case !down && !wasFailing:
			if r != nil && r.seenAlive(clock) {
				delete(a.revivals, spec.ID)
			}
			res := proto.Clone(h.res).(*pb.InboundResult)
			a.refreshState(res)
			return res
		}
		// What is left goes to the engine again: an inbound that is down, and one that runs but refused its last change (that
		// change may take a person's access away, so it does not wait).
	}
	if down && !wasFailing {
		a.log.Warn("inbound stopped by itself, starting it again", "code", "inbound_revive", "inbound", spec.ID, "protocol", spec.Protocol)
		wasFailing = true
	}

	var rep engine.ApplyReport
	var err error
	if in.applyErr != "" {
		err = errors.New(in.applyErr)
	} else if in.parseErr != "" {
		err = errors.New(in.parseErr)
	} else if msg := a.noRun[spec.ID]; msg != "" {
		err = errors.New(msg)
	} else if blocked {
		err = a.blockedFail(ctx, spec, why)
	} else if crashed != "" {
		err = a.blockedFail(ctx, spec, crashed) // the spec before it may still run, with the people it had
	} else {
		rep, err = a.applyEngine(ctx, spec, creds, eng)
	}
	r := a.revivals[spec.ID]
	if mayRun && spec.Enabled {
		if err != nil && !down { // a failed start opens a streak; a refused change of an inbound that runs does not
			live, known := liveState(eng, spec.ID)
			down = !known || live != plugin.RunRunning
		}
		if down {
			if r == nil {
				r = &revival{since: a.clock()}
				a.revivals[spec.ID] = r
			}
			r.tried(a.clock())
		}
	}
	res := &pb.InboundResult{InboundId: spec.ID, SpecHash: sh}
	replaced := a.replaced[spec.ID]
	delete(a.replaced, spec.ID)
	if err != nil {
		res.State, res.Error = pb.InboundRunState_INBOUND_RUN_STATE_FAILED, err.Error()
		tell := h == nil || h.res.Error != res.Error || h.res.State != pb.InboundRunState_INBOUND_RUN_STATE_FAILED
		if r != nil { // once in a streak, and again only when it was said to be back
			tell = !r.toldDown || r.toldAlive
			r.toldDown, r.toldAlive = true, false
		}
		if tell {
			if !isEnginePanic(err) {
				a.log.Error("inbound failed", "code", "inbound_apply_failed", "inbound", spec.ID, "err", err)
			}
			if isBackendUnavailable(err) { // agent.proto "AWG AND WARP": awg_backend_unavailable {reason}
				a.event(pb.Severity_SEVERITY_ERROR, "awg_backend_unavailable", spec.ID, map[string]string{"reason": res.Error})
			} else {
				a.event(pb.Severity_SEVERITY_ERROR, "engine_failed", spec.ID, map[string]string{"error": res.Error})
			}
		}
	} else {
		if rep.SpecHash != "" {
			res.SpecHash = rep.SpecHash
		}
		res.CredCount = uint32(rep.CredCount)
		res.Restarted = rep.Restarted
		if w := append(append([]string(nil), in.credWarn...), rep.Warnings...); len(w) != 0 {
			res.Error = fmt.Sprintf("%d credential%s skipped: %s", len(w), plural(len(w)), strings.Join(w, "; "))
		}
		res.CertPinSha256 = rep.Cert.PinSHA256
		if !rep.Cert.NotAfter.IsZero() {
			res.CertNotAfterUnix = rep.Cert.NotAfter.Unix()
		}
		res.State = pb.InboundRunState_INBOUND_RUN_STATE_RUNNING
		if !spec.Enabled {
			res.State = pb.InboundRunState_INBOUND_RUN_STATE_STOPPED
		}
		a.refreshState(res)
		// The reason is what the agent knows; the panel adds who asked when it was an admin (profile name and
		// protocol are joined in by the event list).
		switch {
		case !spec.Enabled:
		case replaced: // the port it runs on changed hands (a front came or went): the same inbound, started again
			a.event(pb.Severity_SEVERITY_INFO, "engine_restarted", spec.ID, map[string]string{"protocol": spec.Protocol, "reason": "config_changed"})
		case force:
			a.event(pb.Severity_SEVERITY_INFO, "engine_restarted", spec.ID, map[string]string{"protocol": spec.Protocol, "reason": "restart_command"})
		case rep.Restarted && h != nil && !wasFailing:
			a.event(pb.Severity_SEVERITY_INFO, "engine_restarted", spec.ID, map[string]string{"protocol": spec.Protocol, "reason": "config_changed"})
		case r != nil && h != nil && res.State == pb.InboundRunState_INBOUND_RUN_STATE_FAILED: // the start said yes, the engine says no
			if !r.toldDown || r.toldAlive {
				r.toldDown, r.toldAlive = true, false
				a.event(pb.Severity_SEVERITY_ERROR, "engine_failed", spec.ID, map[string]string{"error": res.Error})
			}
		case r != nil && h != nil && r.toldAlive: // it dies again and again after its start: said once in a streak
		case h == nil || wasFailing:
			if r != nil {
				r.toldAlive = true
			}
			why := "profile_added"
			switch {
			case !a.warm: // the persisted state coming back after the process started
				why = "agent_start"
			case wasFailing:
				why = "recovered"
			}
			a.event(pb.Severity_SEVERITY_INFO, "engine_started", spec.ID, map[string]string{"protocol": spec.Protocol, "reason": why})
		}
	}
	prevExpired := 0
	if h != nil {
		prevExpired = h.expired
	}
	if expired > prevExpired {
		a.event(pb.Severity_SEVERITY_INFO, "credential_expired", spec.ID, map[string]string{"count": strconv.Itoa(expired - prevExpired)})
	}
	a.held[spec.ID] = &held{spec: sh, creds: ch, place: a.place[spec.ID], expired: expired, res: proto.Clone(res).(*pb.InboundResult)}
	return res
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

type enginePanicError struct{ reason string }

func (e *enginePanicError) Error() string { return e.reason }

func enginePanicReason(v any) string {
	var detail string
	switch p := v.(type) {
	case string:
		detail = p
	case error:
		detail = p.Error()
	default:
		detail = fmt.Sprintf("%T", p)
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = fmt.Sprintf("%T", v)
	}
	if len(detail) > 160 {
		detail = detail[:160]
	}
	return "engine panic: " + detail
}

func isEnginePanic(err error) bool {
	var target *enginePanicError
	return errors.As(err, &target)
}

func (a *Agent) applyEngine(ctx context.Context, spec plugin.InboundSpec, creds []plugin.UserCred, eng engine.Engine) (rep engine.ApplyReport, err error) {
	a.beginApplyMarker(spec.ID, statehash.Spec(spec))
	defer func() {
		if v := recover(); v != nil {
			err = &enginePanicError{reason: enginePanicReason(v)}
			a.log.Error("engine panic", "code", "engine_apply_panic", "protocol", spec.Protocol, "inbound", spec.ID, "operation", "apply", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
		}
		a.finishApplyMarker(spec.ID, err == nil)
	}()
	// This catches synchronous engine panics only; panics in goroutines started by an engine are out of scope.
	return eng.Apply(ctx, spec, creds)
}

func (a *Agent) removeEngine(ctx context.Context, protocol string, eng engine.Engine, id string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &enginePanicError{reason: enginePanicReason(v)}
			a.log.Error("engine panic", "code", "engine_remove_panic", "protocol", protocol, "inbound", id, "operation", "remove", "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
		}
	}()
	return eng.Remove(ctx, id)
}

// loadApplyMarkers reads, once, what the last process left. An inbound that was inside Apply took it down, unless
// the process was ended from outside: a normal stop waits for Apply to return.
func (a *Agent) loadApplyMarkers() {
	if a.applyMarkersLoaded {
		return
	}
	left, counts := a.readApplyMarks(fileApplyMark), a.readApplyMarks(fileCrashes)
	a.applyMarkers, a.crashes, a.applyMarkersLoaded = map[string]string{}, counts.Crashes, true
	a.markTry, a.crashTry = left.Try, counts.Try
	if a.crashes == nil {
		a.crashes = map[string]map[string]int{}
	}
	if len(left.Inbounds) != 0 && (left.Try == 0 || left.Try != counts.Try) {
		killed := a.prevKilled || left.Boot != "" && a.bootID != "" && left.Boot != a.bootID
		for id, hash := range left.Inbounds {
			specs := a.crashes[id]
			was := specs[hash]
			n := max(was, 0) + 1
			if killed && was <= 0 {
				n = max(was-1, killedAgain)
			} else if killed {
				n = was // a kill neither adds to the crashes nor ends their row
			}
			if specs == nil || specs[hash] == 0 && len(specs) >= crashSpecs { // the file does not grow with every spec that is tried
				specs = map[string]int{}
				a.crashes[id] = specs
			}
			specs[hash] = n
			if killed {
				a.log.Warn("the agent was killed while applying an inbound", "code", "inbound_apply_killed", "inbound", id)
			} else {
				a.log.Error("the agent crashed while applying an inbound", "code", "inbound_apply_crashed", "inbound", id, "crashes", n)
			}
		}
		a.uncounted = left.Inbounds
		a.saveCrashes()
	}
	a.saveApplyMarkers("")
	// From every start of the process: a restart does not cut the wait short. A new build has no wait until its update is
	// confirmed: held, the inbound would count as failed until the window closes, and one power cut would roll a good build
	// back. If the build itself crashes there, the second time stops the inbound and rolls it back.
	if len(a.crashes) != 0 && a.upMarker == nil {
		a.crashHeldTill = a.clock().Add(crashHold)
	}
}

// readApplyMarks: another agent, newer or older, may not crash where that one did, so what another version left is dropped, as
// is a file that cannot be read.
func (a *Agent) readApplyMarks(name string) applyMarks {
	m, err := loadApplyMarks(a.cfg.StateDir, name)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return applyMarks{}
	case err != nil:
		a.log.Warn("apply crash marker ignored", "code", "apply_crash_marker_read_failed", "file", name, "err", err)
	case m.Version != a.cfg.Version:
		a.log.Info("crashes of another agent version forgotten", "was", m.Version, "file", name)
	default:
		return m
	}
	_ = os.Remove(filepath.Join(a.cfg.StateDir, name))
	return applyMarks{}
}

// saveApplyMarkers writes the mark of the running Apply, or removes it. A mark whose crash is not in fileCrashes yet stays: it is
// all that is known of that crash.
func (a *Agent) saveApplyMarkers(id string) {
	if a.crashesUnsaved {
		a.saveCrashes()
	}
	if len(a.uncounted) != 0 {
		return
	}
	m := applyMarks{}
	if len(a.applyMarkers) != 0 {
		m = applyMarks{Version: a.cfg.Version, Boot: a.bootID, Try: mrand.Uint64() | 1, Inbounds: a.applyMarkers}
	}
	if err := saveApplyMarks(a.cfg.StateDir, fileApplyMark, m); err != nil {
		a.log.Error("write apply crash marker", "code", "apply_crash_marker_write_failed", "inbound", id, "err", err)
		return
	}
	a.markTry = m.Try
	if m.Try == 0 && (a.crashTry != 0 || a.crashesUnsaved) && len(a.crashes) == 0 {
		a.saveCrashes() // the mark is gone, so nothing needs its Try: the file goes too
	}
}

// saveCrashes writes the counts and the mark they include. What could not be written is tried again with every mark and pass.
func (a *Agent) saveCrashes() {
	m := applyMarks{Version: a.cfg.Version, Try: a.markTry, Crashes: a.crashes}
	if err := saveApplyMarks(a.cfg.StateDir, fileCrashes, m); err != nil {
		if !a.crashesUnsaved {
			a.log.Error("write apply crash count", "code", "apply_crash_marker_write_failed", "err", err)
		}
		a.crashesUnsaved = true
		return
	}
	a.crashTry, a.crashesUnsaved, a.uncounted = a.markTry, false, nil
}

func (a *Agent) beginApplyMarker(id, specHash string) {
	a.loadApplyMarkers()
	a.applyMarkers[id] = specHash
	a.saveApplyMarkers(id)
}

// finishApplyMarker: Apply returned, so it did not crash the agent. Only one that worked ends the count of crashes in a row,
// and only of its own spec: after a crash on a new spec the saved state still holds the old one, which starts and works. Each
// spec has a count of its own for the same reason: with one count, two specs that both crash would clear each other's.
func (a *Agent) finishApplyMarker(id string, applied bool) {
	hash := a.applyMarkers[id]
	delete(a.applyMarkers, id)
	if applied && a.crashes[id][hash] != 0 {
		delete(a.crashes[id], hash)
		if len(a.crashes[id]) == 0 {
			delete(a.crashes, id)
		}
		if a.uncounted[id] == hash {
			delete(a.uncounted, id)
		}
		a.saveCrashes() // before the mark goes
	}
	a.saveApplyMarkers(id)
}

// forgetCrash: an admin asked for a restart, or the inbound is gone.
func (a *Agent) forgetCrash(ids ...string) {
	a.loadApplyMarkers()
	known := false
	for _, id := range ids {
		known = known || a.crashes[id] != nil
		delete(a.crashes, id)
		delete(a.uncounted, id)
	}
	if known {
		a.saveCrashes()
		a.saveApplyMarkers("")
	}
}

// noteRemoved remembers the inbounds ds takes away; persistModel ends their counts once that is on disk, as a restart before that
// brings them back. That an inbound is not in the state says nothing by itself: one whose first Apply crashed was never saved.
func (a *Agent) noteRemoved(ds *pb.DesiredState, next *model) {
	a.loadApplyMarkers()
	for id := range a.crashes {
		if next.inbounds[id] == nil && (ds.BaseRevision == 0 || slices.Contains(ds.RemovedInboundIds, id)) {
			a.crashesGone = append(a.crashesGone, id)
		}
	}
}

func (a *Agent) reportStateIssues(issues []stateIssue) {
	for _, issue := range issues {
		if issue.kind == "inbound" {
			continue // applyInbound reports the failed inbound with its parse reason.
		}
		a.log.Warn("desired state item skipped", "code", "desired_item_skipped", "kind", issue.kind, "id", issue.id, "reason", issue.reason)
		a.event(pb.Severity_SEVERITY_ERROR, "desired_state_item_skipped", issue.id, map[string]string{"kind": issue.kind, "error": issue.reason})
	}
}

// refreshState takes the live run state from the engine's health, which can change after Apply.
func (a *Agent) refreshState(res *pb.InboundResult) {
	for _, p := range a.protocols {
		for _, hh := range a.engines[p].Health() {
			if hh.InboundID != res.InboundId {
				continue
			}
			res.State = pb.InboundRunState(hh.State)
			if hh.State == plugin.RunFailed && hh.Detail != "" {
				res.Error = hh.Detail
			}
			// the certificate may have been issued (ACME) or renewed after the engine answered Apply; a result that
			// carried none must not blank the panel's value on a later re-delivery
			if hh.CertPinSHA256 != "" {
				res.CertPinSha256 = hh.CertPinSHA256
				if !hh.CertNotAfter.IsZero() {
					res.CertNotAfterUnix = hh.CertNotAfter.Unix()
				}
			}
		}
	}
}

// syncHops installs the port-hop redirects of the inbounds that are up. It changes the firewall only when
// the set of hops changed. A failure is reported on the affected inbounds and retried on the next apply.
func successfullyAppliedEnabledInbounds(results []*pb.InboundResult) map[string]bool {
	active := make(map[string]bool, len(results))
	for _, r := range results {
		if r.Error == "" && r.State == pb.InboundRunState_INBOUND_RUN_STATE_RUNNING {
			active[r.InboundId] = true
		}
	}
	return active
}

func (a *Agent) syncHops(ctx context.Context, next *model, results []*pb.InboundResult, active map[string]bool) []hostctl.Hop {
	var hops []hostctl.Hop
	rej := map[string]string{}
	for _, id := range next.ids() {
		s := next.inbounds[id].spec
		if s.Enabled && active[id] && s.Listen.HopFrom != 0 {
			h := hostctl.Hop{InboundID: id, Network: s.Listen.Network, From: s.Listen.HopFrom, To: s.Listen.HopTo, Port: s.Listen.Port}
			// A range the node must not redirect is refused for THIS inbound only; the others still install.
			if err := checkHop(h, hops, next, a.host.SSHPorts()); err != nil {
				rej[id] = "port hop rejected: " + err.Error()
				continue
			}
			hops = append(hops, h)
		}
	}
	for id, msg := range rej {
		if a.hopRej[id] != msg {
			a.log.Error("port hop rejected", "code", "port_hop_rejected", "inbound", id, "reason", msg)
			a.event(pb.Severity_SEVERITY_ERROR, "hop_rejected", id, map[string]string{"error": msg})
		}
	}
	a.hopRej = rej
	overlayHopRej(results, rej)
	if a.hopsSet && hopsEqual(hops, a.hops) {
		return hops
	}
	if err := a.host.SetPortHops(ctx, hops); err != nil {
		a.hopsSet = false
		if a.nftNote(err) != nil { // a missing nft is said once (nft.go), not at every sweep
			a.log.Error("port hopping not installed", "code", "port_hop_sync_failed", "err", err)
			a.event(pb.Severity_SEVERITY_ERROR, "hop_failed", "", map[string]string{"error": err.Error()})
		}
		for _, r := range results {
			for _, h := range hops {
				if h.InboundID == r.InboundId && r.Error == "" {
					r.Error = "port hop: " + err.Error()
				}
			}
		}
		return nil
	}
	a.hops, a.hopsSet = hops, true
	a.nftOK()
	return hops
}

// syncInboundPorts mirrors only enabled listeners whose engine apply succeeded. UDP hop ranges are included only after
// their exact nft redirect was accepted and installed. A failure is a node-level warning, not an inbound error: the
// listener runs, and the host firewall may well be open by the owner's own rules.
func (a *Agent) syncInboundPorts(ctx context.Context, next *model, active map[string]bool, hops []hostctl.Hop) bool {
	byHop := make(map[string]hostctl.Hop, len(hops))
	for _, h := range hops {
		byHop[h.InboundID] = h
	}
	udpSet := make(map[hostctl.UDPInboundPort]struct{})
	tcpSet := make(map[uint16]struct{})
	var errs []error
	for _, id := range next.ids() {
		s := next.inbounds[id].spec
		if !s.Enabled || !active[id] {
			continue
		}
		switch s.Listen.Network {
		case "udp":
			if s.Listen.Port == 0 {
				errs = append(errs, fmt.Errorf("inbound %s has an invalid UDP listener port %d", id, s.Listen.Port))
				continue
			}
			udpSet[hostctl.UDPInboundPort{Port: s.Listen.Port}] = struct{}{}
			if h, ok := byHop[id]; ok && h.Network == "udp" {
				udpSet[hostctl.UDPInboundPort{From: h.From, To: h.To}] = struct{}{}
			}
		case "tcp":
			if s.Listen.Port == 0 {
				errs = append(errs, fmt.Errorf("inbound %s has an invalid TCP listener port %d", id, s.Listen.Port))
				continue
			}
			tcpSet[s.Listen.Port] = struct{}{}
		}
		for _, side := range plugin.SideListens(s) {
			switch side.Network {
			case "udp":
				if side.Port != 0 {
					udpSet[hostctl.UDPInboundPort{Port: side.Port}] = struct{}{}
				}
			case "tcp":
				if side.Port != 0 {
					tcpSet[side.Port] = struct{}{}
				}
			}
		}
	}
	if port := a.mirrorPort(); port != 0 { // no inbound may open it
		tcpSet[port] = struct{}{}
	}
	if a.bridgeSite != nil {
		if port := a.bridgeSite.Port(); port != 0 {
			tcpSet[port] = struct{}{}
		}
	}
	if a.resolverUp {
		// A closed UFW would drop the tunnels' DNS: an accept in our own table does not undo its drop. The sockets are on
		// tunnel addresses only, and the tunnel table drops what comes to them from any other interface.
		for _, port := range a.resolverPorts {
			udpSet[hostctl.UDPInboundPort{Port: port}] = struct{}{}
			tcpSet[port] = struct{}{}
		}
	}
	for port := range a.relay.listenerPorts {
		tcpSet[port] = struct{}{}
	}
	for port := range a.relay.fwdTCP {
		tcpSet[port] = struct{}{}
	}
	for port := range a.relay.fwdUDP {
		udpSet[hostctl.UDPInboundPort{Port: port}] = struct{}{}
	}
	for _, listener := range a.relay.pending {
		tcpSet[listener.Port] = struct{}{}
	}
	udp := make([]hostctl.UDPInboundPort, 0, len(udpSet))
	for port := range udpSet {
		udp = append(udp, port)
	}
	sort.Slice(udp, func(i, j int) bool {
		if udp[i].Port != udp[j].Port {
			return udp[i].Port < udp[j].Port
		}
		if udp[i].From != udp[j].From {
			return udp[i].From < udp[j].From
		}
		return udp[i].To < udp[j].To
	})
	tcp := make([]uint16, 0, len(tcpSet))
	for port := range tcpSet {
		tcp = append(tcp, port)
	}
	sort.Slice(tcp, func(i, j int) bool { return tcp[i] < tcp[j] })
	err := a.syncInbound(ctx, udp, tcp)
	a.noteResolverUFW(a.resolverUp && errors.Is(err, hostctl.ErrResolverRules))
	if err != nil {
		errs = append(errs, err)
	}
	if fm, ok := a.firewallManager(); ok {
		// after the inbound rules, and even when they failed (a rollback after a reboot must not wait on an unrelated
		// rule): a managed UFW keeps its SSH, 80 and exception rules in step. Its failure does not hold the relays; it is
		// said once per distinct error.
		err := fm.SyncFirewallGuard(ctx, a.web80())
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if msg != a.firewallGuardErr {
			a.firewallGuardErr = msg
			if err != nil {
				a.log.Warn("managed UFW guard rules were not reconciled", "code", "firewall_guard_sync_failed", "err", err)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		a.markHostFirewallSyncFailure(err, udp, tcp)
		return false
	} else {
		a.clearHostFirewallSyncFailure()
	}
	return true
}

// markHostFirewallSyncFailure reports one warning per distinct failure; the same failure on later reconciles is quiet.
// "ports" lists the UDP ports and hop ranges the server's firewall has to let in ("443, 20000-20010"), for the owner.
func (a *Agent) markHostFirewallSyncFailure(err error, udp []hostctl.UDPInboundPort, tcp []uint16) {
	errMsg := err.Error()
	if a.hostFirewallErr != errMsg {
		a.hostFirewallErr = errMsg
		a.log.Warn("host firewall inbound rules were not fully reconciled", "code", "host_firewall_sync_failed", "err", err)
		list := make([]string, len(udp))
		for i, p := range udp {
			if p.Port != 0 {
				list[i] = strconv.Itoa(int(p.Port))
			} else {
				list[i] = fmt.Sprintf("%d-%d", p.From, p.To)
			}
		}
		if len(tcp) > 0 {
			tcpPorts := make([]string, len(tcp))
			for i, port := range tcp {
				tcpPorts[i] = strconv.Itoa(int(port))
			}
			list = append(list, "tcp:"+strings.Join(tcpPorts, ","))
		}
		a.event(pb.Severity_SEVERITY_WARNING, "host_firewall_sync_failed", "", map[string]string{"error": errMsg, "ports": strings.Join(list, ", ")})
	}
}

func (a *Agent) clearHostFirewallSyncFailure() {
	if a.hostFirewallErr == "" {
		return
	}
	resolved := a.hostFirewallErr
	a.hostFirewallErr = ""
	a.event(pb.Severity_SEVERITY_INFO, "host_firewall_sync_recovered", "", map[string]string{"resolved_error": resolved})
}

// checkHop is hostctl.ValidateHop plus what only the agent knows: the ports and side listeners of the
// node's inbounds on the same network and the hops already accepted in this round (ids are visited in
// order, so the lower id wins an overlap and the higher one is refused).
func checkHop(h hostctl.Hop, accepted []hostctl.Hop, m *model, ssh []uint16) error {
	reserved := append([]uint16(nil), ssh...)
	for id, in := range m.inbounds {
		for _, listen := range append([]plugin.Listen{in.spec.Listen}, plugin.SideListens(in.spec)...) {
			if listen.Network != h.Network || listen.Port == 0 {
				continue
			}
			if id == h.InboundID && listen.Network == in.spec.Listen.Network && listen.Port == in.spec.Listen.Port {
				continue // ValidateHop lets the inbound's own port lie in its range
			}
			reserved = append(reserved, listen.Port)
		}
	}
	if err := hostctl.ValidateHop(h, reserved); err != nil {
		return err
	}
	for _, o := range accepted {
		if o.Network == h.Network && h.From <= o.To && o.From <= h.To {
			return fmt.Errorf("hop range %d-%d overlaps the range of inbound %s", h.From, h.To, o.InboundID)
		}
	}
	return nil
}

// overlayHopRej puts the hop refusals onto the inbound results (the engine part of the inbound is fine,
// only its port-hop range is not installed).
func overlayHopRej(results []*pb.InboundResult, rej map[string]string) {
	for _, r := range results {
		if msg := rej[r.InboundId]; msg != "" && r.Error == "" {
			r.Error = msg
		}
	}
}

func hopsEqual(x, y []hostctl.Hop) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func (a *Agent) cachedResults(m *model) []*pb.InboundResult {
	var out []*pb.InboundResult
	for _, id := range m.ids() {
		if h := a.held[id]; h != nil {
			r := proto.Clone(h.res).(*pb.InboundResult)
			a.refreshState(r)
			out = append(out, r)
		}
	}
	overlayHopRej(out, a.hopRej)
	return out
}

// observedHash hashes what the engines ACTUALLY hold (Engine.Observed), with two deliberate additions so
// that intended behaviour is not reported as drift: credentials the agent withheld because their term
// ended (the panel still lists them until it recomputes), and inbounds that are disabled or that lost their name on a
// shared port (an engine keeps nothing for them, the panel still lists them).
func (a *Agent) observedHash(m *model) string {
	now := a.now()
	var all []statehash.Inbound
	have := map[string]bool{}
	for _, p := range a.protocols {
		for _, o := range a.engines[p].Observed() {
			have[o.Spec.ID] = true
			if in := m.inbounds[o.Spec.ID]; in != nil {
				o.Creds = withExpired(o.Creds, in, now)
			}
			all = append(all, o)
		}
	}
	for id, in := range m.inbounds {
		if in.parseErr == "" && in.applyErr == "" && (!in.spec.Enabled || a.isNoRun(id)) && !have[id] {
			all = append(all, statehash.Inbound{Spec: in.spec, Creds: in.sortedCreds()})
		}
	}
	return statehash.StateBridge(all, m.warp, m.relays, m.bridgeServe, m.bridgeDials)
}

func withExpired(held []plugin.UserCred, in *inbound, now time.Time) []plugin.UserCred {
	have := make(map[string]bool, len(held))
	for _, c := range held {
		have[c.CredID] = true
	}
	out := held
	copied := false
	for _, c := range in.sortedCreds() {
		if have[c.CredID] || c.ValidUntil.IsZero() || c.ValidUntil.After(now) {
			continue
		}
		if !copied {
			out = append([]plugin.UserCred(nil), held...)
			copied = true
		}
		out = append(out, c)
	}
	return out
}

// hash is the state hash of the model as the panel computes it.
func (m *model) hash() string {
	all := make([]statehash.Inbound, 0, len(m.inbounds))
	for _, id := range m.ids() {
		in := m.inbounds[id]
		if in.parseErr != "" {
			continue
		}
		all = append(all, statehash.Inbound{Spec: in.spec, Creds: in.sortedCreds()})
	}
	return statehash.StateBridge(all, m.warp, m.relays, m.bridgeServe, m.bridgeDials)
}
