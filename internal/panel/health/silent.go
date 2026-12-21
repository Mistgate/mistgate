package health

import (
	"math"
	"slices"
	"sort"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The silent-port detector: a server whose devices still connect through other servers of the fleet while the server itself
// serves nobody. It compares devices, not traffic and not the hour of day: a device is "moved" when the server served it in the
// baseline and now something else serves it, so a night or a quiet server leaves nobody to move. Everything here is a pure
// function of data the store reads (store.SilentPortInput); wiring it to alerts, events and Telegram is the evaluator's job.

// The thresholds. Hours are unix seconds.
const (
	silentHour            = 3600
	silentLag             = 10 * 60         // an hour counts as closed this long after it ends: counters flush every 10 minutes
	silentBaseHours       = 72              // how far back the store reads devices (the baseline is cut again at the server's since)
	silentWarmup          = 24 * silentHour // after a creation, port change, enabling or share change the server is not judged
	silentReconnectMargin = 10 * 60         // the node must not have reconnected after h1 minus this
	silentMinSamples      = 30              // host-metric batches a node sent in each window hour: statistics were flowing
	silentMinBaseline     = 5               // devices the server served before; fewer and it is not judged
	silentMinBaseHours    = 3               // a device is in the baseline when the server served it in this many different hours of it
	silentMainShare       = 3               // a device is in the baseline when the server has at least 1/this of its hours (a shelter is not its home)
	silentGoneAfter       = 24 * silentHour // a device that has lived on another server this long longer than on this one left for good
	silentMinMoved        = 3               // silent: devices that went to other servers
	silentMinPeople       = 2               // silent: of at least this many people
	silentStayedSilent    = 4               // silent: stayed*4 <= moved
	silentStayedSuspect   = 2               // suspect: stayed*2 <= moved
	silentHoldMax         = 1               // a server that served at most this many devices in an hour is empty; one more and an alert closes
	silentMinTries        = 3               // handshakes_fail: attempts that reached the server in the window and did not finish
	silentMinAddressPorts = 2               // the whole address is silent when this many judged ports are silent at once
	silentMinProfileNodes = 2               // a profile silent on this many nodes, and on all that were judged, is a group change
	silentEvidenceBack    = silentHour      // evidence counts from the server's since minus this
	silentEvidenceEvery   = 10 * 60         // evidence is gathered again this often while something is silent or suspect
)

// States and reasons of a finding (the strings of store.SilentFinding and of the API).
const (
	silentOK         = "ok"
	silentNotJudged  = "not_judged"
	silentSuspect    = "suspect"
	silentSilent     = "silent"
	reasonAgentOld   = "agent_old"
	reasonReconnect  = "agent_reconnected"
	reasonStatsGap   = "stats_gap"
	reasonWarmingUp  = "warming_up"
	reasonFewDevices = "few_devices"
	reasonFewMoved   = "few_moved"
	reasonOnePerson  = "one_person"
	reasonPartial    = "partial"
	reasonOneHour    = "one_hour"
	reasonNodeQuiet  = "node_quiet"
	reasonProfileAll = "profile_everywhere"
	reasonHeld       = "held"
)

const (
	variantNothingArrives = "nothing_arrives"
	variantHandshakeFail  = "handshakes_fail"
)

// silentWindow is the two closed hours the count looks at: h2 the newest closed one, h1 the one before.
func silentWindow(now int64) (h1, h2 int64) {
	h2 = (now - silentHour - silentLag) / silentHour * silentHour
	return h2 - silentHour, h2
}

// silentServer is a server the detector may judge and what the evaluator knows about it besides the statistics.
type silentServer struct {
	NodeID, InboundID, ProfileID, Profile, Protocol, Network string
	Port                                                     uint16
	AgentLinks                                               bool  // the agent has links/1
	Connected                                                bool  // the node is on the link now
	LastConnected                                            int64 // unix seconds of the node's last (re)connect
	TriesKnown                                               bool  // the engine shows connection attempts (vless needs links/3)
	OnlyServer                                               bool  // the only judged server of its node
	Open                                                     bool  // a silent_port alert for this server is open
}

// silentDev is one device that the server served directly: when it was last served before h1 (0 = not in the baseline), in how many
// different hours before h1 it was served (a device that looked in once or twice is a visitor, not a user), whether
// it was in h1 and in h2, and whether anything else (another server, another node, a relay key of this server) served it then.
type silentDev struct {
	User               string
	LastBefore, Hours  int64
	Total              int64 // its hours on every server and key, this one's among them
	DirectH1, DirectH2 bool
	ElseH1, ElseH2     bool
	Home               bool // it is served now by a server it used before this one: this one was a shelter
	Gone               bool // it is served now by a server it used a day later than this one: it left long ago
}

// silentCase is everything judgeSilent needs for one server.
type silentCase struct {
	silentServer
	H1, H2, Since        int64
	SamplesH1, SamplesH2 int64
	Devs                 []silentDev
	OthersServed         bool  // another server of the node served someone in the window
	Tries                int64 // attempts that reached the server in the window
	Unfinished           int64 // of them, the ones that did not finish (see unfinishedOf)
}

// silentResult is the verdict on one server, or on the whole address of a node (InboundID "", Ports set).
type silentResult struct {
	silentServer
	State, Reason, Variant string
	Baseline, Moved        int
	People, Stayed         int
	Known                  int  // devices with a last service after since and enough hours, before the shelter and gone filters
	Empty                  bool // the server served at most silentHoldMax devices in each of h1 and h2, whatever the baseline
	Since                  int64
	Ports                  []uint16
}

// quiet reports whether the server counts as silent for the address and profile rules: silent, or silent but for the other servers of
// its node being quiet too (which is what a blocked address looks like from each of its ports).
func (r silentResult) quiet() bool {
	return r.State == silentSilent || (r.State == silentSuspect && r.Reason == reasonNodeQuiet)
}

// judgeSilent is the verdict on one server.
func judgeSilent(c silentCase) silentResult {
	r := silentResult{silentServer: c.silentServer}
	switch {
	case !c.AgentLinks:
		return notJudged(r, reasonAgentOld)
	case !c.Connected || c.LastConnected > c.H1-silentReconnectMargin:
		return notJudged(r, reasonReconnect)
	case c.SamplesH1 < silentMinSamples || c.SamplesH2 < silentMinSamples:
		return notJudged(r, reasonStatsGap)
	case c.Since > c.H1-silentWarmup:
		return notJudged(r, reasonWarmingUp)
	}

	var servedH1, servedH2, lastServed int64
	people := map[string]bool{}
	for _, d := range c.Devs {
		if d.DirectH1 {
			servedH1++
			lastServed = max(lastServed, c.H1)
		}
		if d.DirectH2 {
			servedH2++
			lastServed = max(lastServed, c.H2)
		}
		if d.LastBefore < c.Since || d.Hours < silentMinBaseHours {
			continue // not known here: never served before (0), only before the server last changed, or just a visitor
		}
		r.Known++
		if d.Hours*silentMainShare < d.Total {
			continue // a server the device uses now and then, not its own
		}
		if !d.DirectH1 && !d.DirectH2 && (d.Home || d.Gone) {
			continue // not served here now, and not news: it went back home, or left for another server long ago
		}
		r.Baseline++
		lastServed = max(lastServed, d.LastBefore)
		switch {
		case d.DirectH1 || d.DirectH2:
			r.Stayed++
		case d.ElseH1 || d.ElseH2:
			r.Moved++
			people[d.User] = true
		}
	}
	r.People = len(people)
	r.Empty = servedH1 <= silentHoldMax && servedH2 <= silentHoldMax
	if lastServed > 0 {
		r.Since = lastServed + silentHour
	}

	// An open alert holds while the server stays empty, whatever is left of the baseline; people coming back close it.
	if c.Open {
		if servedH2 > silentHoldMax {
			return okResult(r)
		}
		r.State, r.Reason = silentSilent, reasonHeld
		r.Variant = variantOf(c)
		return r
	}
	if r.Baseline < silentMinBaseline {
		return silentResult{silentServer: c.silentServer, State: silentNotJudged, Reason: reasonFewDevices, Baseline: r.Baseline, Known: r.Known, Empty: r.Empty}
	}

	emptyH1, emptyH2 := servedH1 <= silentHoldMax, servedH2 <= silentHoldMax // r.Empty is both
	core := r.Moved >= silentMinMoved && r.People >= silentMinPeople && r.Stayed*silentStayedSilent <= r.Moved
	switch {
	case core && emptyH1 && emptyH2 && (c.OthersServed || c.OnlyServer):
		r.State = silentSilent
	case core && emptyH1 && emptyH2:
		r.State, r.Reason = silentSuspect, reasonNodeQuiet
	case r.Moved >= 1 && r.Stayed*silentStayedSuspect <= r.Moved:
		r.State = silentSuspect
		switch {
		case r.Moved < silentMinMoved:
			r.Reason = reasonFewMoved
		case r.People < silentMinPeople:
			r.Reason = reasonOnePerson
		case core && emptyH2 && !emptyH1:
			r.Reason = reasonOneHour
		default:
			r.Reason = reasonPartial
		}
	default:
		return okResult(r)
	}
	r.Variant = variantOf(c)
	return r
}

// okResult is a verdict of no concern: it keeps only what the profile rule reads.
func okResult(r silentResult) silentResult {
	return silentResult{silentServer: r.silentServer, State: silentOK, Known: r.Known, Empty: r.Empty}
}

func notJudged(r silentResult, reason string) silentResult {
	r.State, r.Reason = silentNotJudged, reason
	return r
}

// variantOf says what the server saw while it was quiet: no attempt at all (the port does not receive), or attempts that do not finish
// (the handshake is cut). An engine that does not show attempts, and one or two unfinished attempts, say nothing; attempts that
// finished say nothing either: a device that stayed checks in, and the panel's probe is not counted at all.
func variantOf(c silentCase) string {
	switch {
	case !c.TriesKnown:
		return ""
	case c.Tries == 0:
		return variantNothingArrives
	case c.Unfinished >= silentMinTries:
		return variantHandshakeFail
	}
	return ""
}

// applyProfileRule demotes a profile that every node where it counts has quiet or emptied, and at least two nodes: that is the owner
// changing what a group gets, which no timestamp shows, not a blocked port. The servers hit are counted, not only the silent ones:
// the emptying is at the same hour everywhere but the thresholds of silent are crossed at different hours, and the baselines burn out
// after two or three days so the neighbours drop to few_devices and the last one alone would open. A server counts when it was
// judged, or had enough known devices for the filters to have left it too few. It is hit when it is quiet (a held finding is) or empty; a held
// finding is never demoted (the owner closes an alert he opened himself by changing the profile). The rest stay as
// suspect/profile_everywhere.
func applyProfileRule(rs []silentResult) {
	type tally struct {
		counted, hit int
		nodes        map[string]bool
	}
	byProfile := map[string]*tally{}
	for _, r := range rs {
		if !(r.State != silentNotJudged && r.State != "") && !(r.Reason == reasonFewDevices && r.Known >= silentMinBaseline) {
			continue
		}
		t := byProfile[r.ProfileID]
		if t == nil {
			t = &tally{nodes: map[string]bool{}}
			byProfile[r.ProfileID] = t
		}
		t.counted++
		t.nodes[r.NodeID] = true
		if r.quiet() || r.Empty { // a held finding is silent, so quiet
			t.hit++
		}
	}
	for i, r := range rs {
		if t := byProfile[r.ProfileID]; t != nil && r.quiet() && r.Reason != reasonHeld && len(t.nodes) >= silentMinProfileNodes && t.hit == t.counted {
			rs[i].State, rs[i].Reason = silentSuspect, reasonProfileAll
		}
	}
}

// judgeAddress is the verdict "the whole address of the node is silent" from the verdicts on the node's servers: at least two judged
// servers on at least two ports, every one of them quiet, and the node as a whole having lost its people. The agent is on the link
// (a server that was not judged for the agent's sake means no verdict on the node). It returns no result when the address is fine
// or cannot be told; the verdicts on the ports stay as they are.
func judgeAddress(rs []silentResult) (silentResult, bool) {
	var out silentResult
	ports := map[uint16]bool{}
	variants := map[string]bool{}
	for _, r := range rs {
		switch {
		case r.State == silentNotJudged && (r.Reason == reasonAgentOld || r.Reason == reasonReconnect || r.Reason == reasonStatsGap):
			return silentResult{}, false
		case r.State == silentNotJudged:
			continue
		case !r.quiet():
			return silentResult{}, false
		}
		ports[r.Port] = true
		variants[r.Variant] = true
		out.NodeID, out.Baseline, out.Moved, out.People, out.Stayed = r.NodeID, out.Baseline+r.Baseline, out.Moved+r.Moved, out.People+r.People, out.Stayed+r.Stayed
		out.Since = max(out.Since, r.Since)
	}
	if len(ports) < silentMinAddressPorts || out.Stayed*silentStayedSilent > out.Moved {
		return silentResult{}, false
	}
	for p := range ports {
		out.Ports = append(out.Ports, p)
	}
	slices.Sort(out.Ports)
	if len(variants) == 1 {
		for v := range variants {
			out.Variant = v
		}
	}
	out.State = silentSilent
	return out, true
}

// confirmOf reads the second source: the newest stored check or probe that decides says the port is closed (confirmed) or open
// (refuted). Evidence older than since minus an hour is not about this silence. A check between nodes counts only when its sender
// is in the country of the people (local holds the names of such senders); own probes and country checks are in the country
// already. The panel's own check and the app's reports are shown but never decide: this needs a probe or a check from outside.
func confirmOf(ev []store.SilentEvidence, since int64, local map[string]bool) string {
	var newest int64
	verdict := ""
	for _, e := range ev {
		switch e.Source {
		case "port_check", "tcp_check", "path_probe":
			if !local[e.By] {
				continue
			}
		case "own_probe", "country_check":
		default:
			continue
		}
		if e.At < since-silentEvidenceBack || (e.Verdict != "open" && e.Verdict != "closed") {
			continue
		}
		// the newer wins; on the same second the open one, so that "confirmed" is never claimed on a tie
		if e.At > newest || (e.At == newest && e.Verdict == "open") {
			newest, verdict = e.At, e.Verdict
		}
	}
	switch verdict {
	case "closed":
		return "confirmed"
	case "open":
		return "refuted"
	}
	return ""
}

// srvKey is one server in the statistics.
type srvKey struct{ node, inbound string }

// silentIndex is the store's input arranged by device and server.
type silentIndex struct {
	h1, h2     int64
	byDevice   map[string][]store.SilentDevice
	direct     map[srvKey][]string // device ids with a direct row on the server
	nodeServed map[string]map[string]bool
	tries      map[srvKey]store.SilentTries
	samples    map[string][2]int64
	since      map[srvKey]int64
}

func newSilentIndex(in store.SilentInput, h1, h2 int64) *silentIndex {
	x := &silentIndex{h1: h1, h2: h2, byDevice: map[string][]store.SilentDevice{}, direct: map[srvKey][]string{},
		nodeServed: map[string]map[string]bool{}, tries: map[srvKey]store.SilentTries{}, samples: map[string][2]int64{}, since: map[srvKey]int64{}}
	for _, d := range in.Devices {
		x.byDevice[d.DeviceID] = append(x.byDevice[d.DeviceID], d)
		if d.Direct {
			k := srvKey{d.NodeID, d.InboundID}
			x.direct[k] = append(x.direct[k], d.DeviceID)
		}
		if d.InH1 || d.InH2 {
			if x.nodeServed[d.NodeID] == nil {
				x.nodeServed[d.NodeID] = map[string]bool{}
			}
			x.nodeServed[d.NodeID][d.InboundID] = true
		}
	}
	for _, t := range in.Tries {
		x.tries[srvKey{t.NodeID, t.InboundID}] = t
	}
	for _, s := range in.Samples {
		x.samples[s.NodeID] = [2]int64{s.H1, s.H2}
	}
	for _, s := range in.Since {
		x.since[srvKey{s.NodeID, s.InboundID}] = s.Since
	}
	return x
}

// caseOf collects what judgeSilent needs for one server. A server the statistics know no since for is treated as just changed.
func (x *silentIndex) caseOf(s silentServer) silentCase {
	k := srvKey{s.NodeID, s.InboundID}
	t := x.tries[k]
	c := silentCase{silentServer: s, H1: x.h1, H2: x.h2, Since: math.MaxInt64, Tries: reachedOf(s.Protocol, t), Unfinished: unfinishedOf(s.Protocol, t)}
	if v, ok := x.since[k]; ok {
		c.Since = v
	}
	c.SamplesH1, c.SamplesH2 = x.samples[s.NodeID][0], x.samples[s.NodeID][1]
	for in := range x.nodeServed[s.NodeID] {
		if in != s.InboundID {
			c.OthersServed = true
		}
	}
	for _, id := range x.direct[k] {
		var d silentDev
		var first int64
		for _, row := range x.byDevice[id] {
			d.User = row.UserID
			d.Total += row.Hours
			if row.NodeID == s.NodeID && row.InboundID == s.InboundID {
				if row.Direct {
					d.LastBefore, d.Hours, d.DirectH1, d.DirectH2, first = row.LastBefore, row.Hours, row.InH1, row.InH2, row.FirstBefore
				} else { // a relay key of this very server
					d.ElseH1, d.ElseH2 = d.ElseH1 || row.InH1, d.ElseH2 || row.InH2
				}
				continue
			}
			d.ElseH1, d.ElseH2 = d.ElseH1 || row.InH1, d.ElseH2 || row.InH2
		}
		for _, row := range x.byDevice[id] { // the servers that serve it now, against this one
			if (row.NodeID == s.NodeID && row.InboundID == s.InboundID) || !(row.InH1 || row.InH2) {
				continue
			}
			d.Home = d.Home || (row.FirstBefore > 0 && row.FirstBefore < first)
			d.Gone = d.Gone || row.LastBefore >= d.LastBefore+silentGoneAfter
		}
		c.Devs = append(c.Devs, d)
	}
	return c
}

// judgeSilentFleet is the whole count: a verdict per server, the profile rule over the fleet, and a whole-address verdict per node
// (InboundID "") appended after the verdicts on its ports. Sorted by node, then server.
func judgeSilentFleet(servers []silentServer, x *silentIndex) []silentResult {
	rs := make([]silentResult, len(servers))
	for i, s := range servers {
		rs[i] = judgeSilent(x.caseOf(s))
	}
	applyProfileRule(rs)
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].NodeID != rs[j].NodeID {
			return rs[i].NodeID < rs[j].NodeID
		}
		return rs[i].InboundID < rs[j].InboundID
	})
	var out []silentResult
	for i := 0; i < len(rs); {
		j := i
		for j < len(rs) && rs[j].NodeID == rs[i].NodeID {
			j++
		}
		out = append(out, rs[i:j]...)
		if addr, ok := judgeAddress(rs[i:j]); ok {
			out = append(out, addr)
		}
		i = j
	}
	return out
}

// unfinishedOf is how many of the attempts that reached a server did not finish, as its engine counts it: Hysteria2 and VLESS
// handshakes that timed out after the node answered the hello (links/3; an older agent reports none, so it gives no variant),
// less the hellos for another server name (scanners: their cut handshakes are not people's; a finished foreign hello can hide a cut one,
// which leaves the alert without a variant rather than naming a cause that is not there); AmneziaWG stalled rounds plus
// userspace initiations the node did not answer or whose answer the device never confirmed. Any other engine counts every attempt.
func unfinishedOf(protocol string, t store.SilentTries) int64 {
	switch protocol {
	case "hysteria2", "vless":
		return max(0, t.HsUnfinished-t.Foreign)
	case "awg":
		return t.Stalls + max(0, t.Initiations-t.Responses+t.Unmatched)
	}
	return t.Tries
}

// reachedOf is how many attempts reached a server: Tries, and for AmneziaWG also its accepted connections, which on the kernel
// backend are the only sign that a device got through.
func reachedOf(protocol string, t store.SilentTries) int64 {
	if protocol == "awg" {
		return t.Tries + t.Connects
	}
	return t.Tries
}
