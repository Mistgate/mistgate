package store

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
)

// The address family of a relay's leg, the hop between the entry and the exit (relay.proto Relay.leg, migration 00161). People
// always reach the entry the way they did; only this hop may change its family. The kernel cannot DNAT a packet from one family
// into the other, so the entry carries an IPv6 leg of the direct way in userspace (agentcap.RelayForwardV6); the bridge needs no
// agent update, its site listens on both families.

// The owner's choice of the leg family (relay.proto Relay.leg) and the family it gives (Relay.active_leg).
const (
	RelayLegAuto = "auto"
	RelayLegIPv4 = "ipv4"
	RelayLegIPv6 = "ipv6"

	RelayFamily4 = "4"
	RelayFamily6 = "6"
)

// ValidRelayLeg says whether s is one of the owner's words for the leg family; "" is allowed and means "auto".
func ValidRelayLeg(s string) bool {
	return s == "" || s == RelayLegAuto || s == RelayLegIPv4 || s == RelayLegIPv6
}

// ActiveFamily is the family of the relay's leg: what the owner pinned ("ipv4", "ipv6"), and for "auto" the family the panel last
// chose (ActiveLeg, "4" when unset). The pinned family comes from Leg itself, not from the column: the access module builds a
// RelayLink in memory without the column to check a leg the owner asks for.
func (r Relay) ActiveFamily() string {
	switch r.Leg {
	case RelayLegIPv6:
		return RelayFamily6
	case RelayLegIPv4:
		return RelayFamily4
	}
	if r.ActiveLeg == RelayFamily6 {
		return RelayFamily6
	}
	return RelayFamily4
}

// NeedsForwarderV6 says the entry's agent must carry the leg in userspace (agentcap.RelayForwardV6): an IPv6 leg that may stand
// in the direct way. Only a TCP relay pinned to the bridge never does.
func (r Relay) NeedsForwarderV6() bool {
	return r.ActiveFamily() == RelayFamily6 && (r.Mode != RelayModeReverse || r.Network != "tcp")
}

// LegAgentOld says the entry's agent cannot carry this relay's leg.
func (l RelayLink) LegAgentOld() bool {
	return l.NeedsForwarderV6() && !slices.Contains(l.ViaNodeCaps, agentcap.RelayForwardV6)
}

// NodeAddrs is what the panel knows of a node's addresses for a relay leg: its own address (a name or an IPv4 literal), its IPv6
// entry (nodes.ipv6_entry, "" = off) and the doctor's view of its IPv6 uplink.
type NodeAddrs struct {
	Address, IPv6Entry string
	IPv6               IPv6Doctor
}

// Addrs is the node's addresses for a relay leg.
func (n AccessNode) Addrs() NodeAddrs {
	return NodeAddrs{Address: n.Address, IPv6Entry: n.IPv6Entry, IPv6: n.IPv6}
}

// Addrs is the node's addresses for a relay leg, with its doctor's IPv6 facts from doctors (Store.IPv6Doctors; nil is enough
// for an IPv4 leg).
func (n NodeRow) Addrs(doctors map[string]IPv6Doctor) NodeAddrs {
	return NodeAddrs{Address: n.Address, IPv6Entry: n.IPv6Entry, IPv6: doctors[n.ID]}
}

// LegHost is the node's address on a leg of this family: its own address for IPv4; for IPv6 its IPv6 entry when it is on (it
// passed a check from outside), else the first stable address the doctor names for its uplink. ok is false when the node has no
// such address: the caller must not invent one, and the leg check fails with no_ipv6_address.
func (a NodeAddrs) LegHost(family string) (host string, ok bool) {
	if family != RelayFamily6 {
		return a.Address, a.Address != ""
	}
	if v6, good := UsableIPv6(a.IPv6Entry); good {
		return v6, true
	}
	v6 := a.IPv6.FirstAddr()
	return v6, v6 != ""
}

// ForExit is ForInbound at the exit's address on the relay's leg. When the exit has no address of that family the view keeps no
// evidence of a target, the key is "" and ok is false: the relay cannot be used until the exit has one.
func (l RelayLink) ForExit(in FleetInboundRow, exit NodeAddrs, listen uint16) (view RelayLink, key string, ok bool) {
	host, ok := exit.LegHost(l.ActiveFamily())
	if !ok {
		return l.ForTarget("", ""), "", false
	}
	view, key = l.ForInbound(in, host, listen)
	return view, key, true
}

// RelayOtherLeg is the last probe of the leg over the family NOT in use (CheckRelay with other_leg; the controller of a later
// step). It lives in check_json.other_leg, which only SetRelayOtherLeg writes: a check of the family in use, a monitor round and
// the counters leave it alone. To and Network say what it was made for; a probe whose target is not the other family's target
// now is stale (OtherLegFor). To never leaves the panel.
type RelayOtherLeg struct {
	Family       string     `json:"family"`       // "4" | "6"
	To           string     `json:"to,omitempty"` // address:port it was made for
	Network      string     `json:"network,omitempty"`
	Leg          RelayStage `json:"leg"`
	ReverseReach RelayStage `json:"reverse_reach,omitzero"`
	// OKStreak counts probes that passed at least relayOtherLegStep apart (0 to relayOtherLegStreak), OKAt is the last one
	// counted, FailStreak the probes in a row that found the leg dead (up to relayOtherLegFails).
	OKStreak   uint32 `json:"ok_streak,omitempty"`
	OKAt       int64  `json:"ok_at,omitempty"`
	FailStreak uint32 `json:"fail_streak,omitempty"`
}

const (
	relayOtherLegStep   = 30 * time.Minute // two passing probes closer than this count once
	relayOtherLegStreak = 3
	relayOtherLegFails  = 16
)

// OtherFamily is the family the leg is not on.
func (r Relay) OtherFamily() string {
	if r.ActiveFamily() == RelayFamily6 {
		return RelayFamily4
	}
	return RelayFamily6
}

// OtherLeg is the stored probe of the other family as it was written, whatever it was made for; false when there is none. Like
// Bridge, a raw member: whoever shows or uses it asks OtherLegFor.
func (r Relay) OtherLeg() (RelayOtherLeg, bool) {
	var c struct {
		OtherLeg *RelayOtherLeg `json:"other_leg"`
	}
	if json.Unmarshal([]byte(r.CheckJSON), &c) != nil || c.OtherLeg == nil || c.OtherLeg.Family == "" {
		return RelayOtherLeg{}, false
	}
	return *c.OtherLeg, true
}

// OtherLegFor is the stored probe of the other family when it was made for the target that family has now: the exit's address on
// it and port, and the relay's network. False when there is none or it is stale. An exit with no address of that family has no
// target; a probe that said so (To empty) is still the answer.
func (l RelayLink) OtherLegFor(in FleetInboundRow, exit NodeAddrs, listen uint16) (RelayOtherLeg, bool) {
	o, ok := l.OtherLeg()
	if !ok || o.Family != l.OtherFamily() || o.Network != l.Network {
		return RelayOtherLeg{}, false
	}
	want := ""
	if host, ok := exit.LegHost(o.Family); ok {
		want = in.RelayExit(host, listen).String()
	}
	if o.To != want {
		return RelayOtherLeg{}, false
	}
	return o, true
}

// legDead says a stage code is a finding that the leg does not carry packets: nothing answers, or what answers is not the server.
// lossy, busy, an offline node, an old agent, a failed command or a spec that does not build say nothing about the leg itself.
func legDead(code string) bool {
	switch code {
	case "broken", "timeout", "refused", "other", "no_route", "no_ipv6_address":
		return true
	}
	return false
}

// LegVerdict is what a leg stage says in the words of relay.proto RelayReachHint: "reach" (it passed), "partial" (lossy), "blocked"
// (the leg is dead) and "" when it says nothing about the leg: not run, skipped, or failed for a reason of its own (busy, an
// offline node, an old agent).
func (s RelayStage) LegVerdict() string {
	switch {
	case s.Status == "ok":
		return "reach"
	case s.Status == "fail" && s.Code == "lossy":
		return "partial"
	case s.Status == "fail" && legDead(s.Code):
		return "blocked"
	}
	return ""
}

// NextOtherLeg is the probe just made, with the counts the previous one of the same target carried forward (a new target starts
// from zero). A pass counts once per relayOtherLegStep; a dead leg clears the passes and counts a failure; anything else leaves
// the counts as they were.
func NextOtherLeg(prev RelayOtherLeg, family, to, network string, leg, reach RelayStage) RelayOtherLeg {
	o := RelayOtherLeg{Family: family, To: to, Network: network, Leg: leg, ReverseReach: reach}
	if prev.Family == family && prev.To == to && prev.Network == network {
		o.OKStreak, o.OKAt, o.FailStreak = prev.OKStreak, prev.OKAt, prev.FailStreak
	}
	switch {
	case leg.Status == "ok":
		o.FailStreak = 0
		if o.OKStreak < relayOtherLegStreak && leg.At-o.OKAt >= int64(relayOtherLegStep/time.Second) {
			o.OKStreak++
			o.OKAt = leg.At
		}
	case leg.Status == "fail" && legDead(leg.Code):
		o.OKStreak, o.OKAt = 0, 0
		o.FailStreak = min(o.FailStreak+1, relayOtherLegFails)
	}
	return o
}

// SetRelayOtherLeg stores the probe of the other family. Only this member of check_json changes; ErrNotFound when the relay is gone.
func (s *Store) SetRelayOtherLeg(ctx context.Context, id string, o RelayOtherLeg) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	// The JSON is bound as text, so D1 cannot turn its numbers into REAL.
	res, err := s.W.ExecContext(ctx, `UPDATE relay SET check_json = json_set(COALESCE(check_json, '{}'), '$.other_leg', json(?)) WHERE id = ?`, string(b), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// The rule of the automatic move of a leg, without any I/O: what the panel may propose for a relay on leg "auto", given what it
// knows of the relay now. The caller (the evaluator of the relay_leg proposals) reads the facts and applies the limits and the
// automation mode (proposal.Decide); this part only says whether the relay has a problem, what would fix it and whether the
// evidence is enough for the panel to act without the owner.
const (
	RelayLegChangeField  = "leg_family" // ProposalChange.Field; From and To are the words "ipv4" and "ipv6"
	RelayLegReasonFailed = "leg_failed" // the leg in use does not carry packets and the other family does
	RelayLegReasonReturn = "leg_return" // the leg is healthy on IPv6, and the owner wants it back on IPv4 once IPv4 lives again

	relayLegFresh        = time.Hour     // a check, a monitor round or a probe older than this says nothing about now
	relayLegMonitorFails = 2             // failed monitor rounds in a row: the threshold of the relay_down alert
	relayLegAutoStreak   = 2             // passing probes of the other family (30 minutes apart) that let mode auto act
	relayLegReturnStreak = 3             // the same, for the return to IPv4: relayOtherLegStreak, the most a probe counts
	relayLegReturnHold   = 6 * time.Hour // how long a relay stays on IPv6 before it may return
	relayOtherLegMaxWait = 6 * time.Hour // the longest pause between two probes of a dead other family
	relayOtherLegBackoff = 4             // pause = step << min(failures-1, this), at most six hours: 30m, 1h, 2h, 4h, 6h
	relayLegNoAddress    = "no_ipv6_address"
	relayLegAgentOld     = "agent_old"
)

// LegAuto says the panel may move this relay's leg: the owner left it on "auto", and the relay does not stand on the bridge (a
// TCP relay in mode auto or reverse is served by the bridge, which the mode controller keeps going when the direct leg dies).
func (l RelayLink) LegAuto() bool { return l.Leg == RelayLegAuto && !l.BridgeServed() }

// RelayLegFinding is the verdict of RelayLegFindingOf. Problem false is "nothing to propose" (the zero value). Confirmed is what
// the automation mode "auto" may act on: a second source agrees, so the panel does not move a leg on one probe. Change is nil
// when there is a problem but no proven way out (the other family is dead or not probed, or the entry cannot carry IPv6).
type RelayLegFinding struct {
	Problem, Confirmed bool
	Reason             string // RelayLegReasonFailed or RelayLegReasonReturn
	Change             *ProposalChange
	Evidence           RelayLegEvidence
}

// RelayLegEvidence is what the verdict stands on, for the facts and the evidence lines of the proposal.
type RelayLegEvidence struct {
	From, To      string        // the families ("4", "6") the leg is on and the other one
	Withheld      string        // the code that kept the forward from the entry (no_ipv6_address, agent_old); else ""
	LegCode       string        // the code of the fresh dead check of the leg in use; else ""
	LegAt         int64         // when that check was made
	MonitorFails  uint32        // failed monitor rounds in a row of the target in use (0 when the last fresh round passed or none)
	OtherOKStreak uint32        // passing probes of the other family, 30 minutes apart
	OtherAt       int64         // when the other family was last probed
	Held          time.Duration // for a return: how long the relay has stood on its family (since Relay.LegMovedAt)
}

// legFresh says a record made at unix time at still counts at now: not in the future and not older than relayLegFresh.
func legFresh(at int64, now time.Time) bool {
	age := now.Unix() - at
	return at > 0 && age >= 0 && age <= int64(relayLegFresh/time.Second)
}

func legWord(family string) string {
	if family == RelayFamily6 {
		return RelayLegIPv6
	}
	return RelayLegIPv4
}

// RelayLegFindingOf is the rule. l must be the view for the relay's present target (RelayLink.ForTarget: the check and the
// monitor of an earlier target or family are dropped there), other the stored probe of the other family for the target that family
// has now (OtherLegFor; hasOther false when there is none or it is stale), and the entry's capabilities are l.ViaNodeCaps. The
// facts that make a leg "dead" are the ones the relay_down alert uses (a dead code, two failed monitor rounds) plus a fresh leg
// check of the same target; a family is "proven" when its own probe passed less than an hour ago. Two cases:
//
//   - leg_failed: the leg in use is dead (or the forward is withheld: the exit has no IPv6 address, the entry's agent is old).
//     Change when the other family is proven (and, for IPv6, the entry carries it); Confirmed when withheld or when the other
//     family passed two probes at least 30 minutes apart (NextOtherLeg clears the count on a failure).
//   - leg_return: only with relay.leg_return on, a relay on IPv6 that is healthy (a fresh passing check, no failing monitor round),
//     held there for relayLegReturnHold since the leg changed family (Relay.LegMovedAt: set by a move of the panel and by the
//     owner's change of the family, not by the entry's reports), while IPv4 passed three probes at least 30 minutes apart. A relay
//     with no move time (it stood on IPv6 before migration 00164 added the column) is not held: it never returns by itself until it
//     moves again. A return never trades a working leg for a dead one. Confirmed with Change.
func RelayLegFindingOf(l RelayLink, other RelayOtherLeg, hasOther bool, now time.Time) RelayLegFinding {
	if !l.LegAuto() || !l.Enabled || !l.Live() {
		return RelayLegFinding{}
	}
	cur, to := l.ActiveFamily(), l.OtherFamily()
	check, hasCheck := l.Check()
	ev := RelayLegEvidence{From: cur, To: to}
	withheld := l.State == "failed" && (l.LastError == relayLegNoAddress || l.LastError == relayLegAgentOld)
	if withheld {
		ev.Withheld = l.LastError
	}
	legSeen := hasCheck && legFresh(check.Leg.At, now)
	curDead := legSeen && check.Leg.Status == "fail" && legDead(check.Leg.Code)
	if curDead {
		ev.LegCode, ev.LegAt = check.Leg.Code, check.Leg.At
	}
	monitor := hasCheck && check.Monitor != nil && legFresh(check.Monitor.AtUnix, now)
	monFail := monitor && !check.Monitor.OK && check.Monitor.FailStreak >= relayLegMonitorFails
	if monitor && !check.Monitor.OK {
		ev.MonitorFails = check.Monitor.FailStreak
	}
	proven := hasOther && other.Family == to && other.Leg.Status == "ok" && legFresh(other.Leg.At, now)
	if hasOther {
		ev.OtherOKStreak, ev.OtherAt = other.OKStreak, other.Leg.At
	}

	if withheld || (curDead && monFail) {
		f := RelayLegFinding{Problem: true, Reason: RelayLegReasonFailed, Evidence: ev}
		if proven && (to != RelayFamily6 || slices.Contains(l.ViaNodeCaps, agentcap.RelayForwardV6)) {
			f.Change = &ProposalChange{Field: RelayLegChangeField, From: legWord(cur), To: legWord(to)}
			f.Confirmed = withheld || other.OKStreak >= relayLegAutoStreak
		}
		return f
	}

	if l.LegReturn && cur == RelayFamily6 && proven && other.OKStreak >= relayLegReturnStreak && l.State == "active" && !l.LegMovedAt.IsZero() {
		ev.Held = now.Sub(l.LegMovedAt)
		healthy := legSeen && check.Leg.Status == "ok" && !(monitor && !check.Monitor.OK)
		if healthy && ev.Held >= relayLegReturnHold {
			return RelayLegFinding{Problem: true, Confirmed: true, Reason: RelayLegReasonReturn, Evidence: ev,
				Change: &ProposalChange{Field: RelayLegChangeField, From: legWord(cur), To: legWord(to)}}
		}
	}
	return RelayLegFinding{}
}

// Due says the other family should be probed now (the evaluator runs CheckRelay with other_leg for a relay on "auto" with a
// problem, and for one on IPv6 with the return on). The zero value is no probe, always due. While the other family passes it is
// probed every half hour (the step NextOtherLeg counts a pass at); while it is dead the pause after the n-th failure in a row is
// 30 minutes, 1, 2, 4 hours, then six (the step doubled n-1 times). A probe that went stale with its target is no probe: the
// caller passes the zero value.
func (o RelayOtherLeg) Due(now time.Time) bool {
	if o.Family == "" || o.Leg.At <= 0 {
		return true
	}
	wait := min(relayOtherLegStep<<min(max(o.FailStreak, 1)-1, relayOtherLegBackoff), relayOtherLegMaxWait)
	return now.Unix()-o.Leg.At >= int64(wait/time.Second)
}
