package health

import (
	"context"
	"slices"
	"strconv"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	relayTargetPrefix      = "relay:"
	relayAutoCheckInterval = 30 * time.Minute
	// relayOtherLegBudget bounds the probe of the other family, a leg check of its own: it never eats into the diagnosis's roundBudget.
	relayOtherLegBudget = 45 * time.Second
)

func relayTargetID(id string) string { return relayTargetPrefix + id }

func scheduledTarget(sn *snapshot, id string) *target {
	if t := sn.targets[id]; t != nil {
		return t
	}
	return sn.relayTargets[id]
}

func (s *Service) scheduledSkipReason(t *target, live map[string]store.NodeLiveRow) string {
	if t.relay == nil {
		return s.skipReason(t, live[t.node.ID])
	}
	if t.relay.entry.State != "active" || !live[t.relay.entry.ID].Connected {
		return skipNodeOffline
	}
	return s.skipReason(t, live[t.node.ID])
}

func relayTargetKey(t *target) string {
	if t == nil || t.relay == nil {
		return ""
	}
	return t.relay.key
}

// roundRelay probes the exit inbound through the entry's forwarded port. Its result lives in check_json.monitor and never
// enters the exit inbound's client-eye history or failure streak.
func (s *Service) roundRelay(ctx context.Context, id string) (Result, bool) {
	s.invalidateSnapshot()
	sn, err := s.snapshot(ctx)
	if err != nil {
		return Result{}, false
	}
	t := sn.relayTargets[id]
	if t == nil || t.relay == nil {
		return Result{}, false
	}
	if reason, ok := s.relaySkip(ctx, t); !ok || reason != "" {
		return Result{}, false
	}

	res, skipped := s.attempt(ctx, t)
	if skipped {
		return Result{}, false
	}
	if res.Status != adminv1.CheckStatus_CHECK_STATUS_OK {
		select {
		case <-ctx.Done():
			return Result{}, false
		case <-time.After(s.cfg.RetryDelay):
		}
		if reason, ok := s.relaySkip(ctx, t); !ok || reason != "" {
			return Result{}, false
		}
		if again, skipped := s.attempt(ctx, t); !skipped {
			res = again
		}
	}
	if res.Status != adminv1.CheckStatus_CHECK_STATUS_OK {
		res.Status = adminv1.CheckStatus_CHECK_STATUS_FAILED
		if res.ErrorCode == "" {
			res.ErrorCode = "timeout"
		}
	}

	link := t.relay.link
	previous, _ := link.Check()
	key := relayTargetKey(t)
	now := s.now()
	monitor := store.RelayMonitorCheck{AtUnix: now.Unix(), OK: res.Status == adminv1.CheckStatus_CHECK_STATUS_OK,
		ResponseMS: res.ResponseMS, TargetKey: key}
	if !monitor.OK {
		monitor.Code = res.ErrorCode
		monitor.Stage = relayStageForCode(res.ErrorCode)
		monitor.FailStreak = 1
		if previous.Monitor != nil && !previous.Monitor.OK && previous.Monitor.TargetKey == key && previous.Monitor.AtUnix > 0 &&
			now.Unix() >= previous.Monitor.AtUnix && now.Sub(time.Unix(previous.Monitor.AtUnix, 0)) <= 2*s.interval(ctx)+time.Minute {
			monitor.FailStreak = previous.Monitor.FailStreak + 1
		}
	}
	// A passing client probe cannot replace the leg and path proof subscriptions require.
	checked := false
	if !monitor.OK || !link.Usable() {
		if previous.Monitor != nil {
			monitor.AutoCheckAt = previous.Monitor.AutoCheckAt
			monitor.AutoCheckTargetKey = previous.Monitor.AutoCheckTargetKey
		}
		checked = s.diagnoseRelay(ctx, link, key, &monitor, sn.legProbes[link.ID])
	} else {
		// a healthy relay is not diagnosed; the one that may return to IPv4 still keeps IPv4 probed
		s.probeOtherLeg(ctx, link, true, sn.legProbes[link.ID])
	}
	if err := s.st.SetRelayMonitorCheck(ctx, link.ID, monitor); err != nil && err != store.ErrNotFound {
		s.log.Warn("health: store relay monitor", "code", "relay_monitor_store_failed", "relay", link.ID, "err", err)
	}
	if link.Reverse() && !checked {
		if check, ok := link.Check(); !ok || check.Leg.At <= 0 || now.Unix() >= check.Leg.At && now.Sub(time.Unix(check.Leg.At, 0)) >= relayAutoCheckInterval {
			checkCtx, cancel := context.WithTimeout(ctx, roundBudget)
			if _, err := s.fl.CheckRelay(checkCtx, link.ID, store.RelayStageLeg); err != nil && ctx.Err() == nil {
				s.log.Warn("health: direct relay probe", "code", "relay_direct_probe_failed", "relay", link.ID, "err", err)
			}
			cancel()
		}
	}
	if s.cfg.ControlRelay != nil {
		s.cfg.ControlRelay(ctx, link.ID)
	}
	return res, true
}

func (s *Service) relaySkip(ctx context.Context, t *target) (string, bool) {
	exitLive, err := s.liveNode(ctx, t.node.ID)
	if err != nil {
		return "", false
	}
	if reason := s.skipReason(t, exitLive); reason != "" {
		return reason, true
	}
	entryLive, err := s.liveNode(ctx, t.relay.entry.ID)
	if err != nil {
		return "", false
	}
	if t.relay.entry.State != "active" || !entryLive.Connected {
		return skipNodeOffline, true
	}
	return "", true
}

// probeOtherLeg probes the leg over the family the relay is not on, when the panel may move this relay (leg "auto") and wants to
// know: its monitor failed, or it stands on IPv6 and the owner wants it back on IPv4 (leg_return); and the stored probe, none when
// it is stale for its target (probe.ok false), is due. An IPv6 leg needs the entry's relay-forward/2, so without it nothing is sent.
// The probe has a budget of its own and stores its result itself (Fleet.ProbeRelayOtherLeg).
func (s *Service) probeOtherLeg(ctx context.Context, link store.RelayLink, monitorOK bool, probe legProbe) {
	if !link.LegAuto() || monitorOK && !(link.LegReturn && link.ActiveFamily() == store.RelayFamily6) {
		return
	}
	if link.OtherFamily() == store.RelayFamily6 && !slices.Contains(link.ViaNodeCaps, agentcap.RelayForwardV6) {
		return
	}
	if !probe.ok {
		probe.other = store.RelayOtherLeg{}
	}
	if !probe.other.Due(s.now()) {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, relayOtherLegBudget)
	defer cancel()
	if _, err := s.fl.ProbeRelayOtherLeg(probeCtx, link.ID); err != nil && ctx.Err() == nil {
		s.log.Warn("health: probe the other leg of a relay", "code", "relay_other_leg_probe_failed", "relay", link.ID, "err", err)
	}
}

func (s *Service) diagnoseRelay(ctx context.Context, link store.RelayLink, targetKey string, monitor *store.RelayMonitorCheck, probe legProbe) bool {
	id := link.ID
	now := s.now()
	due := monitor.AutoCheckTargetKey != targetKey || monitor.AutoCheckAt == 0 ||
		(now.Unix() >= monitor.AutoCheckAt && now.Sub(time.Unix(monitor.AutoCheckAt, 0)) >= relayAutoCheckInterval)
	if !due {
		return false
	}
	monitor.AutoCheckAt, monitor.AutoCheckTargetKey = now.Unix(), targetKey
	if err := s.st.SetRelayMonitorCheck(ctx, id, *monitor); err != nil {
		s.log.Warn("health: reserve relay diagnosis", "code", "relay_diagnosis_reserve_failed", "relay", id, "err", err)
		return false
	}
	defer s.probeOtherLeg(ctx, link, monitor.OK, probe)
	checkCtx, cancel := context.WithTimeout(ctx, roundBudget)
	defer cancel()
	var stages []string
	if monitor.OK && link.Reverse() {
		// A failed direct leg is normal on the bridge. A full check would skip the working path.
		stages = []string{store.RelayStagePath}
	} else if !monitor.OK && link.Network == "tcp" && link.Mode != store.RelayModeDNAT && slices.Contains(link.ViaNodeCaps, agentcap.RelayReverse) &&
		slices.Contains(link.ExitNodeCaps, agentcap.RelayReverse) {
		// a failed round may be the direct way failing (or freezing): the controller then needs to know, in the same pass, whether
		// the exit reaches the entry's bridge endpoint, or it cannot move the relay before the next diagnosis, half an hour on
		stages = []string{store.RelayStageLeg, store.RelayStagePath, store.RelayStageReverseReach}
	}
	check, err := s.fl.CheckRelay(checkCtx, id, stages...)
	if err != nil {
		s.log.Warn("health: diagnose relay", "code", "relay_diagnosis_failed", "relay", id, "err", err)
		return true // keep the periodic leg probe for the next round
	}
	if monitor.OK {
		return true
	}
	switch {
	case link.Reverse() && check.Bridge.Status != "ok":
		monitor.Stage, monitor.Code = "bridge", check.Bridge.Code
		if monitor.Code == "" {
			monitor.Code = "disconnected"
		}
	case check.Leg.Status == "fail":
		monitor.Stage, monitor.Code = "leg", check.Leg.Code
	case check.Path.Status == "fail":
		monitor.Stage, monitor.Code = "entry", check.Path.Code
	case check.Verified() && monitor.Stage != "freeze":
		monitor.Stage = "path"
	}
	return true
}

func relayStageForCode(code string) string {
	if code == "freeze" {
		return "freeze"
	}
	return "path"
}

func (s *Service) addRelayDownConds(ctx context.Context, now time.Time, sn *snapshot, links []store.RelayLink, active []store.HealthAlert, d *derived) {
	activeKeys := make(map[key]bool, len(active))
	for _, alert := range active {
		activeKeys[key{alert.Kind, alert.NodeID, alert.Subject}] = true
	}
	add := func(c cond) { d.conds[c.key] = c }
	staleAfter := d.staleAfter
	for _, link := range links {
		k := key{kRelayDown, link.ViaNodeID, link.ID}
		entryDown := key{kNodeDown, link.ViaNodeID, ""}
		exitDown := key{kNodeDown, link.ExitNodeID, ""}
		exitCheck := key{kCheckFailed, link.ExitNodeID, link.InboundID}
		exitSilent := key{kNoTraffic, link.ExitNodeID, ""}
		if activeKeys[entryDown] || activeKeys[exitDown] || activeKeys[exitCheck] || activeKeys[exitSilent] ||
			d.conds[entryDown].kind != "" || d.conds[exitDown].kind != "" || d.conds[exitCheck].kind != "" || d.conds[exitSilent].kind != "" {
			d.superseded[k] = true
			continue
		}
		if d.holdNode[link.ViaNodeID] || d.holdNode[link.ExitNodeID] {
			d.holdKeys[k] = true
			continue
		}
		t := sn.relayTargets[relayTargetID(link.ID)]
		if t == nil {
			continue
		}
		check, ok := t.relay.link.Check() // the view for the current target: a legacy-keyed monitor is re-keyed there
		if !ok || check.Monitor == nil {
			d.holdKeys[k] = true
			continue
		}
		monitor := check.Monitor
		if monitor.AtUnix <= 0 || now.Unix() < monitor.AtUnix || now.Sub(time.Unix(monitor.AtUnix, 0)) > staleAfter ||
			monitor.TargetKey == "" || monitor.TargetKey != relayTargetKey(t) {
			d.holdKeys[k] = true
			continue
		}
		if monitor.OK {
			continue
		}
		if monitor.FailStreak < failStreakMin {
			d.holdKeys[k] = true
			continue
		}
		stage := monitor.Stage
		if stage != "leg" && stage != "entry" && stage != "path" && stage != "bridge" && stage != "freeze" {
			stage = relayStageForCode(monitor.Code)
		}
		add(cond{key: k, severity: sevWarning, why: "health.alert.relay_down.why." + stage, params: map[string]string{
			"relay": link.ViaNodeName, "exit": link.ExitNodeName, "exit_profile": link.ProfileName,
			"port": strconv.Itoa(int(link.Port)), "stage": stage,
		}})
	}
}
