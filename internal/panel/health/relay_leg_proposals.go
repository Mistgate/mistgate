package health

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/proposal"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The automaton of the relay_leg proposals in the evaluator: for every relay of the panel it asks the rule (store.RelayLegFindingOf)
// whether the leg of the relay should move to the other address family, and hands the answers to proposal.Run, which decides by the
// automation mode (the owner's per-relay, per-node or panel mode: suggest by default, off, auto) and the limits of the kind
// (proposal.Kinds), and writes the proposals. The applier is in the app package (relayLegApplier). Nothing here knows an address:
// the facts and the evidence carry codes, counts, times and the words "ipv4" and "ipv6".

// EnableRelayLegProposals turns the automaton on in this process; notify tells the owner what Run writes (proposal.Notify). Only the
// roles that run the evaluator and the executor call it (app.Build and app.BuildJobs): the admin Worker and the public ones, which
// never evaluate, must not link the automaton's code. A process without it leaves the relay_leg proposals as they are.
func (s *Service) EnableRelayLegProposals(notify proposal.Notify) {
	// What the automaton needs of the roles' shared code is behind these three, so the Workers that never evaluate (and the code of the
	// probe in the fleet, which the interface call would otherwise keep in each of them) do not link it.
	s.otherLeg = s.probeOtherLegDue
	s.legScan = s.scanRelayLeg
	s.relayLeg = func(ctx context.Context, now time.Time, sn *snapshot, links []store.RelayLink, d *derived) {
		s.runRelayLegProposals(ctx, now, sn, links, d, notify)
	}
}

// relayOtherLegBudget bounds the probe of the other family, a leg check of its own: it never eats into the diagnosis's roundBudget.
const relayOtherLegBudget = 45 * time.Second

// probeOtherLegDue probes the leg over the family the relay is not on, when the panel may move this relay (leg "auto") and wants to
// know: its monitor failed, or it stands on IPv6 and the owner wants it back on IPv4 (leg_return); and the stored probe, none when
// it is stale for its target (probe nil), is due. An IPv6 leg needs the entry's relay-forward/2, so without it nothing is sent.
// The probe has a budget of its own and stores its result itself (Fleet.ProbeRelayOtherLeg).
func (s *Service) probeOtherLegDue(ctx context.Context, link store.RelayLink, monitorOK bool, probe legProbe) {
	if !link.LegAuto() || monitorOK && !(link.LegReturn && link.ActiveFamily() == store.RelayFamily6) {
		return
	}
	if link.OtherFamily() == store.RelayFamily6 && !slices.Contains(link.ViaNodeCaps, agentcap.RelayForwardV6) {
		return
	}
	var last store.RelayOtherLeg
	if probe != nil {
		last = *probe
	}
	if !last.Due(s.now()) {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, relayOtherLegBudget)
	defer cancel()
	if _, err := s.fl.ProbeRelayOtherLeg(probeCtx, link.ID); err != nil && ctx.Err() == nil {
		s.log.Warn("health: probe the other leg of a relay", "code", "relay_other_leg_probe_failed", "relay", link.ID, "err", err)
	}
}

// scanRelayLeg is the snapshot's part for a relay on leg "auto": the stored probe of its other family, which may be IPv6 (so the
// doctors' facts are read if the snapshot has not), and the target the checks of the leg in use name.
func (s *Service) scanRelayLeg(ctx context.Context, sn *snapshot, link store.RelayLink, exit *target, doctors *map[string]store.IPv6Doctor) (err error) {
	if !link.LegAuto() {
		return nil
	}
	if *doctors == nil {
		if *doctors, err = s.st.IPv6Doctors(ctx); err != nil {
			return err
		}
	}
	addrs, listen := exit.node.Addrs(*doctors), exit.spec.Listen.Port
	info := &legInfo{}
	if host, ok := addrs.LegHost(link.ActiveFamily()); ok {
		info.to = exit.in.RelayExit(host, listen).String()
	}
	if o, ok := link.OtherLegFor(exit.in, addrs, listen); ok {
		info.probe = &o
	}
	if sn.legs == nil {
		sn.legs = map[string]*legInfo{}
	}
	sn.legs[link.ID] = info
	return nil
}

// RelayLegProposals says the automaton is on in this process (the role tests ask which Workers have it).
func (s *Service) RelayLegProposals() bool { return s.relayLeg != nil }

func (s *Service) runRelayLegProposals(ctx context.Context, now time.Time, sn *snapshot, links []store.RelayLink, d *derived, notify proposal.Notify) {
	if len(links) == 0 && !relayLegLeftOver(ctx) {
		return // nothing to judge and nothing to close: no relay and nothing of an earlier pass; no store call was made for it
	}
	subjects := make([]proposal.Subject, 0, len(links))
	for _, link := range links {
		subjects = append(subjects, relayLegSubject(link, sn, d, now))
	}
	if err := proposal.Run(ctx, s.st, proposal.KindRelayLeg, subjects, notify, now); err != nil && ctx.Err() == nil {
		s.log.Warn("health: relay leg proposals", "code", "relay_leg_proposals_failed", "err", err)
	}
}

// relayLegLeftOver says an earlier pass left something of a relay that is gone: a status entry (a hold, or the entry of an open
// proposal) in the status the evaluator read at the start of the pass together with its other settings (evaluateLocked), so this asks
// the store nothing. An open relay_leg proposal exists only while Run keeps a status entry for its subject, because Run writes one
// whenever Problem is true; a crash between the insert of a proposal and the write of its status is the accepted tiny gap (the
// proposal then waits for the next pass that has a relay, or for its expiry). A failed read leaves no value, and then the pass runs.
func relayLegLeftOver(ctx context.Context) bool {
	pre, ok := ctx.Value(passSettingsKey{}).(map[string]string)
	if !ok {
		return true
	}
	raw := pre[proposal.StatusKey(proposal.KindRelayLeg)]
	return raw != "" && raw != "{}"
}

// relayLegSubject is one relay as proposal.Run wants it. The mode is looked up the way GetAutomation shows it: the entry node, no
// profile, the relay as the server, so a relay's own "off" is a mode of scope server with the relay's id.
func relayLegSubject(link store.RelayLink, sn *snapshot, d *derived, now time.Time) proposal.Subject {
	sub := proposal.Subject{NodeID: link.ViaNodeID, InboundID: link.ID, Subject: link.ID}
	// a node that is down says nothing of the leg (relay_down is superseded by it), and one that is held has no verdict yet
	if d.superseded[key{kRelayDown, link.ViaNodeID, link.ID}] || d.holdNode[link.ViaNodeID] || d.holdNode[link.ExitNodeID] {
		return sub
	}
	view := link.ForTarget("", "")
	var other store.RelayOtherLeg
	hasOther := false
	if info := sn.legs[link.ID]; info != nil {
		if t := sn.relayTargets[relayTargetID(link.ID)]; t != nil && t.relay != nil {
			view = link.ForTarget(info.to, t.relay.key)
		}
		if info.probe != nil {
			other, hasOther = *info.probe, true
		}
	}
	f := store.RelayLegFindingOf(view, other, hasOther, now)
	if !f.Problem {
		return sub
	}
	sub.Reason, sub.Problem, sub.Confirmed, sub.Change = f.Reason, true, f.Confirmed, f.Change
	sub.Facts, sub.Why = relayLegFacts(f), relayLegWhy(f)
	return sub
}

// relayLegFacts is what happens to people: the entry builds a new forward and the relay leaves the subscriptions until its new
// target has a leg and a path check; the connections through it start again.
func relayLegFacts(f store.RelayLegFinding) []store.Fact {
	facts := []store.Fact{relayLegFact("relay_leg_reconnect", nil)}
	if f.Reason == store.RelayLegReasonReturn {
		facts = append(facts, relayLegFact("relay_leg_return", map[string]string{"hours": strconv.Itoa(int(f.Evidence.Held.Hours()))}))
	}
	return facts
}

// relayLegFact is a fact the screen words by its code (not a check's code: the scan of error_codes_test.go reads Code literals).
func relayLegFact(code string, params map[string]string) store.Fact {
	return store.Fact{Key: code, Code: code, Params: params}
}

// relayLegWhy is the evidence of the verdict as it was when the proposal was made: what the leg in use said, what the other family
// said. The families are the words "ipv4" and "ipv6".
func relayLegWhy(f store.RelayLegFinding) []store.Evidence {
	ev := f.Evidence
	from, to := map[string]string{"family": legWordOf(ev.From)}, map[string]string{"family": legWordOf(ev.To)}
	var why []store.Evidence
	if ev.Withheld != "" {
		why = append(why, store.Evidence{Source: "relay_leg_withheld", Verdict: "blocked", Params: map[string]string{"code": ev.Withheld, "family": from["family"]}})
	}
	if ev.LegCode != "" {
		p := map[string]string{"code": ev.LegCode, "family": from["family"]}
		why = append(why, store.Evidence{Source: "relay_leg_check", Verdict: "blocked", At: ev.LegAt, Params: p})
	}
	if ev.MonitorFails > 0 {
		why = append(why, store.Evidence{Source: "relay_monitor", Verdict: "blocked", Count: ev.MonitorFails, Params: from})
	}
	if ev.OtherAt > 0 {
		why = append(why, store.Evidence{Source: "relay_other_leg", Verdict: "reach", At: ev.OtherAt, Count: ev.OtherOKStreak, Params: to})
	}
	if f.Reason == store.RelayLegReasonReturn {
		why = append(why, store.Evidence{Source: "relay_held", Verdict: "reach", Count: uint32(max(0, int(ev.Held.Hours()))), Params: from})
	}
	return why
}

func legWordOf(family string) string {
	if family == store.RelayFamily6 {
		return store.RelayLegIPv6
	}
	return store.RelayLegIPv4
}
