package store

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
)

// A minute-by-minute model of the evaluator that a later step adds around RelayLegFindingOf: every minute a monitor round of the
// leg in use, a leg check when the round fails (and every half hour), the probe of the other family when the finding has a
// problem (or, for a relay on IPv6 with the return on) as soon as RelayOtherLeg.Due says so, and the move when the finding is
// Confirmed. The limits (pause, at most so many in a window) belong to proposal.Decide and are not in the model: these tests show
// that the finding itself is stable. The world says which family carries packets at which minute.
type legSim struct {
	t       *testing.T
	min     int
	link    RelayLink
	check   RelayCheck
	fails   uint32
	other   RelayOtherLeg
	world   func(family string, min int) bool // does the leg of this family carry packets now
	probes  []int                             // the minutes the other family was probed
	moves   []legMove
	observe func(min int, f RelayLegFinding)
	noMove  bool // do not apply a confirmed finding
}

type legMove struct {
	min      int
	from, to string
	reason   string
}

func newLegSim(t *testing.T, onFamily string, legReturn bool, world func(string, int) bool) *legSim {
	link := legBaseLink()
	link.ActiveLeg, link.LegReturn = onFamily, legReturn
	link.ViaNodeCaps = []string{agentcap.RelayForward, agentcap.RelayForwardV6}
	s := &legSim{t: t, link: link, world: world}
	s.link.AppliedAt = s.now().Add(-24 * time.Hour)
	s.link.LegMovedAt = s.link.AppliedAt
	return s
}

func (s *legSim) now() time.Time { return legNow.Add(time.Duration(s.min) * time.Minute) }

func (s *legSim) otherValid() bool {
	return s.other.Family != "" && s.other.Family == s.link.OtherFamily()
}

func (s *legSim) tick() {
	now := s.now()
	fam := s.link.ActiveFamily()
	up := s.world(fam, s.min)
	if up {
		s.fails = 0
	} else {
		s.fails++
	}
	s.check.At = now.Unix()
	s.check.Monitor = &RelayMonitorCheck{AtUnix: now.Unix(), OK: up, FailStreak: s.fails}
	if !up || s.min%30 == 0 {
		leg := RelayStage{Status: "ok", At: now.Unix()}
		if !up {
			leg = RelayStage{Status: "fail", Code: "timeout", At: now.Unix()}
		}
		s.check.Leg = leg
	}
	b, _ := json.Marshal(s.check)
	s.link.CheckJSON = string(b)

	find := func() RelayLegFinding {
		other := RelayOtherLeg{}
		if s.otherValid() {
			other = s.other
		}
		return RelayLegFindingOf(s.link, other, s.otherValid(), now)
	}
	// the probe: a relay with a problem, or a relay on IPv6 that may return, probes the other family when it is due
	if first := RelayLegFindingOf(s.link, RelayOtherLeg{}, false, now); first.Problem || (s.link.LegReturn && fam == RelayFamily6) {
		if !s.otherValid() || s.other.Due(now) {
			leg := RelayStage{Status: "ok", At: now.Unix()}
			if !s.world(s.link.OtherFamily(), s.min) {
				leg = RelayStage{Status: "fail", Code: "timeout", At: now.Unix()}
			}
			prev := RelayOtherLeg{}
			if s.otherValid() {
				prev = s.other
			}
			s.other = NextOtherLeg(prev, s.link.OtherFamily(), "target", s.link.Network, leg, RelayStage{})
			s.probes = append(s.probes, s.min)
		}
	}
	f := find()
	if s.observe != nil {
		s.observe(s.min, f)
	}
	if f.Problem && f.Change != nil && f.Confirmed && !s.noMove {
		s.moves = append(s.moves, legMove{s.min, f.Change.From, f.Change.To, f.Reason})
		s.link.ActiveLeg = s.link.OtherFamily()
		s.link.AppliedAt, s.link.LegMovedAt = now, now // the entry reports the new forward within the minute
		s.check, s.fails, s.other = RelayCheck{}, 0, RelayOtherLeg{}
	}
	s.min++
}

func (s *legSim) run(minutes int) {
	for range minutes {
		s.tick()
	}
}

func legAlways(ok bool) func(string, int) bool { return func(string, int) bool { return ok } }

// (a) Both families are dead for a week: the panel has a problem and no way out, so it never has a change; the dead family is
// probed with a growing pause, 30 minutes, 1, 2, 4 hours, then every 6 hours.
func TestRelayLegBothFamiliesDead(t *testing.T) {
	s := newLegSim(t, RelayFamily4, true, legAlways(false))
	var problems, changes int
	s.observe = func(_ int, f RelayLegFinding) {
		if f.Problem {
			problems++
		}
		if f.Change != nil || f.Confirmed {
			changes++
		}
	}
	s.run(7 * 24 * 60)
	if changes != 0 || len(s.moves) != 0 {
		t.Fatalf("%d findings with a change, %d moves while both families are dead", changes, len(s.moves))
	}
	if problems < 7*24*60-5 {
		t.Fatalf("the problem was seen on %d minutes of %d", problems, 7*24*60)
	}
	var gaps []int
	for i := 1; i < len(s.probes); i++ {
		gaps = append(gaps, s.probes[i]-s.probes[i-1])
	}
	if len(gaps) < 5 || !slices.Equal(gaps[:5], []int{30, 60, 120, 240, 360}) {
		t.Fatalf("pauses between probes = %v", gaps[:min(len(gaps), 8)])
	}
	for _, g := range gaps[4:] {
		if g != 360 {
			t.Fatalf("a pause of %d minutes after the pauses have grown to six hours: %v", g, gaps)
		}
	}
	if want := 5 + (7*24*60-s.probes[4])/360; len(s.probes) != want && len(s.probes) != want+1 {
		t.Fatalf("%d probes in a week; want about %d", len(s.probes), want)
	}
}

// (b) IPv4 flaps and IPv6 is healthy. The finding moves the relay to IPv6 once and, with the return off, leaves it there. With the
// return on, a relay never goes back before it has been held for six hours and IPv4 has passed three probes half an hour apart, so
// a leg that flaps faster than that never makes it chatter.
func TestRelayLegFlappingIPv4(t *testing.T) {
	flap := func(up, down int) func(string, int) bool {
		return func(family string, min int) bool { return family == RelayFamily6 || min%(up+down) < up }
	}
	run := func(legReturn bool, up, down, days int) *legSim {
		s := newLegSim(t, RelayFamily4, legReturn, flap(up, down))
		s.run(days * 24 * 60)
		return s
	}
	t.Run("a fast flap with the return off", func(t *testing.T) {
		s := run(false, 45, 45, 10)
		if len(s.moves) != 1 || s.moves[0].to != "ipv6" || s.moves[0].reason != RelayLegReasonFailed {
			t.Fatalf("moves = %+v; want one move to IPv6", s.moves)
		}
		if s.moves[0].min > 80 {
			t.Fatalf("moved at minute %d of the first outage", s.moves[0].min)
		}
	})
	t.Run("a fast flap with the return on never passes three probes", func(t *testing.T) {
		s := run(true, 45, 45, 10)
		if len(s.moves) != 1 {
			t.Fatalf("moves = %+v; want only the first move to IPv6", s.moves)
		}
	})
	t.Run("a slow flap with the return on", func(t *testing.T) {
		s := run(true, 12*60, 12*60, 10)
		if len(s.moves) < 3 {
			t.Fatalf("moves = %+v; want it to go back and forth", s.moves)
		}
		for i, m := range s.moves {
			if i > 0 && m.reason == RelayLegReasonReturn && m.min-s.moves[i-1].min < 6*60 {
				t.Errorf("returned %d minutes after the move before: %+v", m.min-s.moves[i-1].min, s.moves[i-1:i+1])
			}
			if i > 0 && m.from == s.moves[i-1].from {
				t.Errorf("two moves from the same family in a row: %+v", s.moves[i-1:i+1])
			}
		}
	})
	t.Run("a slow flap with the return off", func(t *testing.T) {
		s := run(false, 12*60, 12*60, 10)
		if len(s.moves) != 1 {
			t.Fatalf("moves = %+v; want one move", s.moves)
		}
	})
}

// (c) IPv4 dies and IPv6 carries packets: a change as soon as the problem is seen and IPv6 probed once, and the panel acts by itself
// only on the second pass half an hour later, never before.
func TestRelayLegIPv4DeadIPv6Alive(t *testing.T) {
	const dieAt = 100
	world := func(family string, min int) bool { return family == RelayFamily6 || min < dieAt }
	s := newLegSim(t, RelayFamily4, false, world)
	firstProblem, firstChange, firstConfirmed := -1, -1, -1
	var afterMove int
	s.observe = func(min int, f RelayLegFinding) {
		if f.Problem && firstProblem < 0 {
			firstProblem = min
		}
		if f.Change != nil && firstChange < 0 {
			firstChange = min
		}
		if f.Confirmed && firstConfirmed < 0 {
			firstConfirmed = min
		}
		if len(s.moves) > 0 && min > s.moves[0].min && (f.Problem || f.Change != nil) {
			afterMove++
		}
	}
	s.run(3 * 24 * 60)
	if firstProblem != dieAt+1 {
		t.Errorf("the problem was seen at minute %d; the second failed round is at %d", firstProblem, dieAt+1)
	}
	if firstChange != firstProblem {
		t.Errorf("the change came at minute %d; the problem at %d", firstChange, firstProblem)
	}
	if firstConfirmed != firstChange+30 {
		t.Errorf("confirmed at minute %d; want 30 minutes after the first probe at %d", firstConfirmed, firstChange)
	}
	if len(s.moves) != 1 || s.moves[0].min != firstConfirmed || s.moves[0].from != "ipv4" || s.moves[0].to != "ipv6" {
		t.Errorf("moves = %+v", s.moves)
	}
	if afterMove != 0 {
		t.Errorf("%d findings after the relay moved to a leg that works", afterMove)
	}
}

// (c2) The same with the panel not allowed to act (a suggestion only): the finding stays the same for as long as it holds, and
// the probes of a passing family go on every half hour.
func TestRelayLegSuggestionStays(t *testing.T) {
	world := func(family string, min int) bool { return family == RelayFamily6 || min < 100 }
	s := newLegSim(t, RelayFamily4, false, world)
	s.noMove = true
	var seen int
	s.observe = func(min int, f RelayLegFinding) {
		if min > 101+30 && !(f.Problem && f.Confirmed && f.Change != nil && f.Change.To == "ipv6") {
			t.Fatalf("minute %d: the finding went away: %+v", min, f)
		}
		seen++
	}
	s.run(24 * 60)
	for i := 1; i < len(s.probes); i++ {
		if s.probes[i]-s.probes[i-1] != 30 {
			t.Fatalf("probes of a passing family: %v", s.probes)
		}
	}
}

// (d) The return: IPv4 is dead for ten hours while the relay sits on IPv6, then lives. The relay stays; it goes back only after IPv4
// passed three probes half an hour apart, and not before it was held six hours; never when IPv6 itself is in trouble or the owner
// did not ask for it.
func TestRelayLegReturnScenario(t *testing.T) {
	const recoverAt = 10 * 60
	ipv4Back := func(family string, min int) bool { return family == RelayFamily6 || min >= recoverAt }
	t.Run("IPv4 comes back", func(t *testing.T) {
		s := newLegSim(t, RelayFamily6, true, ipv4Back)
		s.link.LegMovedAt = s.now() // just moved
		s.run(48 * 60)
		if len(s.moves) != 1 || s.moves[0].reason != RelayLegReasonReturn || s.moves[0].from != "ipv6" {
			t.Fatalf("moves = %+v", s.moves)
		}
		m := s.moves[0].min
		// the first pass after the recovery is a probe at or after recoverAt; two more follow every half hour
		var firstPass int
		for _, p := range s.probes {
			if p >= recoverAt {
				firstPass = p
				break
			}
		}
		if m != firstPass+60 || m < 6*60 {
			t.Errorf("returned at minute %d; first passing probe at %d, held since 0", m, firstPass)
		}
		// the dead IPv4 was probed with a growing pause, which is what delays the first pass after the recovery
		if firstPass < recoverAt || firstPass > recoverAt+360 {
			t.Errorf("first passing probe at minute %d after a recovery at %d", firstPass, recoverAt)
		}
	})
	t.Run("IPv4 is back long before the hold ends", func(t *testing.T) {
		s := newLegSim(t, RelayFamily6, true, legAlways(true))
		s.link.LegMovedAt = s.now() // just moved
		s.run(12 * 60)
		if len(s.moves) != 1 || s.moves[0].min != 6*60 {
			t.Fatalf("moves = %+v; want the return when the hold ends, at minute 360", s.moves)
		}
	})
	t.Run("the owner did not ask", func(t *testing.T) {
		s := newLegSim(t, RelayFamily6, false, legAlways(true))
		s.link.LegMovedAt = s.now()
		s.run(5 * 24 * 60)
		if len(s.moves) != 0 || len(s.probes) != 0 {
			t.Fatalf("%d moves and %d probes with the option off", len(s.moves), len(s.probes))
		}
	})
	t.Run("IPv6 is shaky", func(t *testing.T) {
		// IPv6 loses a round now and then: a failed round in the last hour is not a healthy leg
		world := func(family string, min int) bool { return family == RelayFamily4 || min%90 != 0 }
		s := newLegSim(t, RelayFamily6, true, world)
		s.link.LegMovedAt = s.now()
		s.run(2 * 24 * 60)
		for _, m := range s.moves {
			if m.reason == RelayLegReasonReturn && s.world(RelayFamily6, m.min-1) == false {
				t.Errorf("returned at minute %d, right after IPv6 lost a round", m.min)
			}
		}
	})
	t.Run("both families are dead: nothing to go back to", func(t *testing.T) {
		s := newLegSim(t, RelayFamily6, true, legAlways(false))
		s.link.LegMovedAt = s.now()
		s.run(24 * 60)
		if len(s.moves) != 0 {
			t.Fatalf("moves = %+v", s.moves)
		}
	})
}
