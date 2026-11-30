package health

import (
	"fmt"
	"sort"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// A model of a fleet over days, read the way the evaluator reads it: every 10 minutes a tick, a full count whenever a new hour
// has closed, a stand-in lifecycle on top of the verdicts (open on silent, hold while the server stays empty, close when people
// return). The world: 3 nodes with 3 servers each (3 profiles, one server of each profile per node), 40 devices of 20 people (more where a test says so), a
// day rhythm (5% online at night), most apps choose a server by themselves and fall back to another when theirs does not answer,
// the rest are fixed to their home server and go quiet when it does. A scenario's `roam` is the share of an auto app's online hours
// in which it wanders to some other server for no reason.

const (
	simNodes   = 3
	simSlots   = 3
	simServers = simNodes * simSlots
	simHour    = int64(silentHour)
	simDay     = 24 * simHour
	simStart   = int64(20_400) * simDay // a midnight, the model's day 0
)

type scenario struct {
	seed          uint64
	blocked       func(server int, hour int64) bool // the server's port does not answer in this hour
	nodeDown      func(node int, hour int64) bool   // the node is rebooting: it serves nobody and sends no statistics
	connects      func(node int, now int64) int64   // when the node's agent last connected
	portChange    map[int]int64                     // server -> when its port changed: its since moves, fixed-server devices keep the old port
	smallServer   int                               // a server few devices use (-1 = none)
	startedBefore int64                             // the servers were made this long before the model starts
	roam          float64                           // the share of an auto app's online hours spent on a server that is not its own
	devices       int                               // how many devices the fleet has (40 unless the test needs more people per server)
}

type simWorld struct {
	sc scenario
}

func splitmix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// roll is a number in [0,1) fixed by the seed, the device, the hour and what is asked.
func (w *simWorld) roll(dev int, hour int64, salt uint64) float64 {
	return float64(splitmix(w.sc.seed^splitmix(uint64(dev)^splitmix(uint64(hour)^splitmix(salt))))>>11) / float64(1<<53)
}

func (w *simWorld) node(server int) int { return server / simSlots }

func (w *simWorld) user(dev int) int { return dev / 2 }

func (w *simWorld) auto(dev int) bool { return dev%5 < 4 } // 80% choose a server by themselves

func (w *simWorld) home(dev int) int {
	if w.sc.smallServer >= 0 && dev%13 == 0 {
		return w.sc.smallServer // devices 0, 13, 26, 39: four, but baseline needs five
	}
	h := dev % (simServers - 1)
	if w.sc.smallServer >= 0 && h >= w.sc.smallServer {
		h++
	}
	return h
}

func (w *simWorld) online(dev int, hour int64) bool {
	hod := (hour / simHour) % 24
	p := 0.3
	switch {
	case hod < 6:
		p = 0.05
	case hod < 9:
		p = 0.4
	case hod < 18:
		p = 0.6
	case hod < 23:
		p = 0.75
	}
	return w.roll(dev, hour, 1) < p
}

// serve is the server that serves the device in the hour, -1 for none.
func (w *simWorld) serve(dev int, hour int64) int {
	if !w.online(dev, hour) {
		return -1
	}
	pick := w.home(dev)
	if w.auto(dev) && w.roll(dev, hour, 2) < w.sc.roam {
		for k := 0; ; k++ { // a wandering app takes some other server
			c := int(w.roll(dev, hour, uint64(10+k)) * simServers)
			if c != pick && c != w.sc.smallServer {
				pick = c
				break
			}
		}
	}
	if t, ok := w.sc.portChange[pick]; ok && hour >= t && !w.auto(dev) {
		return -1 // never got the new port
	}
	if w.unreachable(pick, hour) {
		if !w.auto(dev) {
			return -1
		}
		for k := 1; k < simServers; k++ { // the app switches to the next server that answers
			c := (pick + k) % simServers
			if c != w.sc.smallServer && !w.unreachable(c, hour) {
				return c
			}
		}
		return -1
	}
	return pick
}

func (w *simWorld) unreachable(server int, hour int64) bool {
	return (w.sc.blocked != nil && w.sc.blocked(server, hour)) || (w.sc.nodeDown != nil && w.sc.nodeDown(w.node(server), hour))
}

func (w *simWorld) samples(node int, hour int64) int64 {
	if w.sc.nodeDown != nil && w.sc.nodeDown(node, hour) {
		return 0
	}
	return 360
}

func devID(d int) string  { return fmt.Sprintf("dev%d", d) }
func nodeID(n int) string { return fmt.Sprintf("nod_%d", n) }
func inbID(s int) string  { return fmt.Sprintf("inb_%d", s) }
func srvOf(id string) int { var s int; fmt.Sscanf(id, "inb_%d", &s); return s }

// input is what store.SilentPortInput returns for the window at `now`.
func (w *simWorld) input(now int64) (in store.SilentInput, h1, h2 int64) {
	h1, h2 = silentWindow(now)
	from := h1 - silentBaseHours*simHour
	type acc struct {
		last, n  int64
		in1, in2 bool
	}
	rows := map[[2]int]*acc{}
	tries := map[int]int64{}
	for h := from; h <= h2; h += simHour {
		for d := range w.sc.devices {
			s := w.serve(d, h)
			if s < 0 {
				continue
			}
			a := rows[[2]int{d, s}]
			if a == nil {
				a = &acc{}
				rows[[2]int{d, s}] = a
			}
			switch {
			case h == h1:
				a.in1 = true
			case h == h2:
				a.in2 = true
			default:
				a.last = h
				a.n++
			}
			if h >= h1 {
				tries[s]++
			}
		}
	}
	keys := make([][2]int, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]*100+keys[i][1] < keys[j][0]*100+keys[j][1] })
	for _, k := range keys {
		a := rows[k]
		in.Devices = append(in.Devices, store.SilentDevice{NodeID: nodeID(w.node(k[1])), InboundID: inbID(k[1]), DeviceID: devID(k[0]),
			UserID: fmt.Sprintf("usr%d", w.user(k[0])), Direct: true, LastBefore: a.last, Hours: a.n, InH1: a.in1, InH2: a.in2})
	}
	for s := range simServers {
		in.Tries = append(in.Tries, store.SilentTries{NodeID: nodeID(w.node(s)), InboundID: inbID(s), Tries: tries[s]})
		since := simStart - w.sc.startedBefore
		if t, ok := w.sc.portChange[s]; ok && t <= now {
			since = t
		}
		in.Since = append(in.Since, store.SilentSince{NodeID: nodeID(w.node(s)), InboundID: inbID(s), Since: since})
	}
	for n := range simNodes {
		in.Samples = append(in.Samples, store.SilentSamples{NodeID: nodeID(n), H1: w.samples(n, h1), H2: w.samples(n, h2)})
	}
	return in, h1, h2
}

type simEvent struct {
	at   int64
	key  string // node/inbound, node/address
	kind string // open | close
	res  silentResult
}

type simRun struct {
	events  []simEvent
	judged  int            // server verdicts that were not "not_judged"
	reasons map[string]int // not_judged and suspect reasons seen
	open    map[string]bool
}

func (r *simRun) opens(key string) []simEvent {
	var out []simEvent
	for _, e := range r.events {
		if e.kind == "open" && (key == "" || e.key == key) {
			out = append(out, e)
		}
	}
	return out
}

func (r *simRun) closes(key string) []simEvent {
	var out []simEvent
	for _, e := range r.events {
		if e.kind == "close" && (key == "" || e.key == key) {
			out = append(out, e)
		}
	}
	return out
}

// run ticks every 10 minutes from `from` to `to`; the count runs whenever a new hour has closed.
func (w *simWorld) run(from, to int64) *simRun {
	r := &simRun{reasons: map[string]int{}, open: map[string]bool{}}
	var lastH2 int64
	for now := from; now <= to; now += 600 {
		in, h1, h2 := w.input(now)
		if h2 == lastH2 {
			continue
		}
		lastH2 = h2
		x := newSilentIndex(in, h1, h2)
		var servers []silentServer
		for s := range simServers {
			node := nodeID(w.node(s))
			last := int64(0)
			if w.sc.connects != nil {
				last = w.sc.connects(w.node(s), now)
			}
			servers = append(servers, silentServer{NodeID: node, InboundID: inbID(s), ProfileID: fmt.Sprintf("prf_%d", s%simSlots),
				Profile: fmt.Sprintf("P%d", s%simSlots), Protocol: "hysteria2", Network: "udp", Port: uint16(443 + 1000*(s%simSlots)),
				AgentLinks: true, Connected: true, LastConnected: last, TriesKnown: true,
				Open: r.open[node+"/"+inbID(s)] || r.open[node+"/address"]})
		}
		results := judgeSilentFleet(servers, x)
		addr, covered := map[string]bool{}, map[string]bool{}
		for _, res := range results {
			if res.InboundID == "" {
				addr[res.NodeID] = true
			}
			if res.State != silentNotJudged {
				r.judged++
			}
			if res.Reason != "" {
				r.reasons[res.Reason]++
			}
		}
		// An address that is gone this recount (people came back to one port) leaves its ports held for this round only: they open
		// nothing now, and are counted on their own from the next hour.
		for key := range r.open {
			if node, ok := cutSuffix(key, "/address"); ok && r.open[key] && !addr[node] {
				covered[node] = true
			}
		}
		for _, res := range results {
			key := res.NodeID + "/" + res.InboundID
			if res.InboundID == "" {
				key = res.NodeID + "/address"
			}
			portCovered := res.InboundID != "" && (addr[res.NodeID] || covered[res.NodeID])
			switch {
			case !r.open[key] && res.State == silentSilent && !portCovered:
				r.open[key] = true
				r.events = append(r.events, simEvent{now, key, "open", res})
			case r.open[key] && res.State == silentOK:
				r.open[key] = false
				r.events = append(r.events, simEvent{now, key, "close", res})
			}
		}
		for key := range r.open { // an address that is gone closes
			if node, ok := cutSuffix(key, "/address"); ok && r.open[key] && !addr[node] {
				r.open[key] = false
				r.events = append(r.events, simEvent{now, key, "close", silentResult{}})
			}
		}
	}
	return r
}

func cutSuffix(s, suffix string) (string, bool) {
	if len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix {
		return s[:len(s)-len(suffix)], true
	}
	return s, false
}

func newSim(seed uint64, mod func(*scenario)) *simWorld {
	sc := scenario{seed: seed, smallServer: -1, startedBefore: 100 * simHour, devices: 40}
	if mod != nil {
		mod(&sc)
	}
	return &simWorld{sc: sc}
}

func at(day int64, hour, minute int64) int64 { return simStart + day*simDay + hour*simHour + minute*60 }

const (
	runFrom = 5 // the first day that is counted (the world has its history from before)
	runDays = 7
)

func fmtAt(t int64) string {
	d, rest := (t-simStart)/simDay, (t-simStart)%simDay
	return fmt.Sprintf("day %d %02d:%02d", d, rest/simHour, rest%simHour/60)
}

var simSeeds = []uint64{1, 2, 3, 4, 5}

// Seven days without a block: nothing opens, whether or not apps wander to other servers, and the detector did judge servers (the
// quiet is not a silence of the test).
func TestSilentScenarioQuietWeek(t *testing.T) {
	for _, roam := range []float64{0, 0.01, 0.02, 0.05} {
		for _, seed := range simSeeds {
			r := newSim(seed, func(sc *scenario) { sc.roam = roam }).run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
			if len(r.events) != 0 {
				t.Errorf("roam %.2f seed %d: %d events in a quiet week: first %+v at %s", roam, seed, len(r.events), r.events[0].res, fmtAt(r.events[0].at))
			}
			if r.judged < 7*24*simServers/2 {
				t.Errorf("roam %.2f seed %d: only %d verdicts were more than not_judged (reasons %v)", roam, seed, r.judged, r.reasons)
			}
		}
	}
}

// A port blocked at 12:40 (the hour 13 is the first empty one): it opens once, when the second empty hour has closed, and closes
// when people come back.
func TestSilentScenarioBlockAndLift(t *testing.T) {
	const server = 4
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.blocked = func(s int, h int64) bool { return s == server && h >= at(7, 13, 0) && h < at(7, 18, 0) }
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		key := nodeID(w.node(server)) + "/" + inbID(server)
		opens, closes := r.opens(""), r.closes("")
		if len(opens) != 1 || opens[0].key != key || opens[0].at < at(7, 14, 10) || opens[0].at > at(7, 17, 10) {
			t.Fatalf("seed %d: opens = %v, want exactly one for %s between 14:10 and 17:10", seed, describe(opens), key)
		}
		if o := opens[0].res; o.Variant != variantNothingArrives || o.Moved < silentMinMoved || o.Since > at(7, 13, 0) || o.Since < at(7, 10, 0) {
			t.Errorf("seed %d: opened with %+v", seed, o)
		}
		if len(closes) != 1 || closes[0].key != key || closes[0].at > at(7, 19, 10) {
			t.Errorf("seed %d: closes = %v, want one by 19:10", seed, describe(closes))
		}
	}
}

// A block that starts at 01:00: the night has nobody to move, so nothing opens before the people are up; then it opens once.
func TestSilentScenarioNightBlock(t *testing.T) {
	const server = 4
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.blocked = func(s int, h int64) bool { return s == server && h >= at(7, 1, 0) }
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		opens := r.opens("")
		if len(opens) != 1 || opens[0].at < at(7, 7, 10) || opens[0].at > at(7, 14, 10) || len(r.closes("")) != 0 {
			t.Fatalf("seed %d: opens = %v closes = %v, want one open in the morning and no close", seed, describe(opens), describe(r.closes("")))
		}
	}
}

// A block that lasts five days stays open: the baseline of a server that nobody used for 72 hours is gone, and that must not close it.
func TestSilentScenarioLongBlockStaysOpen(t *testing.T) {
	const server = 4
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.blocked = func(s int, h int64) bool { return s == server && h >= at(2, 13, 0) }
		})
		r := w.run(at(runFrom-2, 0, 10), at(runFrom+runDays, 0, 0))
		if len(r.opens("")) != 1 || len(r.closes("")) != 0 {
			t.Fatalf("seed %d: opens = %v closes = %v, want one open and no close", seed, describe(r.opens("")), describe(r.closes("")))
		}
	}
}

// The port of a server changes: for a day nothing is judged, and the people who never got the new port do not make it silent.
func TestSilentScenarioPortChange(t *testing.T) {
	const server = 4
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) { sc.portChange = map[int]int64{server: at(7, 10, 0)} })
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		if len(r.events) != 0 {
			t.Fatalf("seed %d: events after a port change: %v", seed, describe(r.events))
		}
		if r.reasons[reasonWarmingUp] == 0 {
			t.Errorf("seed %d: the server was never warming up (%v)", seed, r.reasons)
		}
	}
}

// A server with four devices is never judged.
func TestSilentScenarioSmallServer(t *testing.T) {
	const server = 8
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.smallServer = server
			sc.blocked = func(s int, h int64) bool { return s == server && h >= at(7, 1, 0) }
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		if len(r.events) != 0 || r.reasons[reasonFewDevices] == 0 {
			t.Fatalf("seed %d: events %v, few_devices seen %d times", seed, describe(r.events), r.reasons[reasonFewDevices])
		}
	}
}

// An agent that reconnects every half hour cannot be judged, however the server is doing.
func TestSilentScenarioAgentReconnects(t *testing.T) {
	const server = 4
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.blocked = func(s int, h int64) bool { return s == server && h >= at(7, 1, 0) }
			sc.connects = func(_ int, now int64) int64 { return now / 1800 * 1800 }
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		if len(r.events) != 0 || r.reasons[reasonReconnect] == 0 {
			t.Fatalf("seed %d: events %v, agent_reconnected seen %d times", seed, describe(r.events), r.reasons[reasonReconnect])
		}
	}
}

// A node that is updated at 03:00: it serves nobody for an hour, sends no statistics for it and its agent connects again at 03:10.
func TestSilentScenarioNodeUpdate(t *testing.T) {
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.nodeDown = func(n int, h int64) bool { return n == 1 && h == at(7, 3, 0) }
			sc.connects = func(n int, now int64) int64 {
				if n == 1 && now >= at(7, 3, 10) {
					return at(7, 3, 10)
				}
				return 0
			}
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		if len(r.events) != 0 || r.reasons[reasonReconnect] == 0 {
			t.Fatalf("seed %d: events %v, reasons %v", seed, describe(r.events), r.reasons)
		}
	}
}

// The whole address of a node stops answering: one alert for the address, none for its ports, and it closes when the block lifts. The
// fleet has 120 devices here: with 40 a server has too few people for every port of the node to cross the thresholds in the same
// hour. Only the node under test is judged: people who fled to the other nodes for the day stay in their baseline for 72 hours
// and, with the regulars of a thin server offline at night, can make a false open there (the visitor effect of the report).
func TestSilentScenarioAddressBlock(t *testing.T) {
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.devices = 120
			sc.blocked = func(s int, h int64) bool { return s/simSlots == 1 && h >= at(7, 12, 0) && h < at(7, 20, 0) }
		})
		r := w.run(at(runFrom, 0, 10), at(runFrom+runDays, 0, 0))
		opens, closes := onNode(r.opens(""), "nod_1/"), onNode(r.closes(""), "nod_1/")
		if len(opens) != 1 || opens[0].key != "nod_1/address" || len(opens[0].res.Ports) != simSlots || opens[0].at > at(7, 16, 10) {
			t.Fatalf("seed %d: opens = %v, want one address alert with %d ports by 16:10", seed, describe(opens), simSlots)
		}
		if len(closes) != 1 || closes[0].key != "nod_1/address" || closes[0].at > at(7, 21, 10) {
			t.Errorf("seed %d: closes = %v, want the address closed by 21:10", seed, describe(closes))
		}
	}
}

func onNode(es []simEvent, prefix string) []simEvent {
	var out []simEvent
	for _, e := range es {
		if len(e.key) >= len(prefix) && e.key[:len(prefix)] == prefix {
			out = append(out, e)
		}
	}
	return out
}

// The owner takes one profile away from the group: its servers on every node go empty at once, which changes no timestamp. It is
// shown as suspect and never opens. Counted through the evening only: the next morning the servers cross the thresholds in different
// hours, the first one is alone in being silent and opens (the staggering of the report); the rule judges the servers of one count.
func TestSilentScenarioProfileEverywhere(t *testing.T) {
	for _, seed := range simSeeds {
		w := newSim(seed, func(sc *scenario) {
			sc.devices = 120 // with 40, one node's server crosses the thresholds an hour before the others and opens before the rule sees them all
			sc.blocked = func(s int, h int64) bool { return s%simSlots == 0 && h >= at(7, 12, 0) }
		})
		r := w.run(at(runFrom, 0, 10), at(7, 22, 0))
		if len(r.events) != 0 || r.reasons[reasonProfileAll] == 0 {
			t.Fatalf("seed %d: events %v, profile_everywhere seen %d times", seed, describe(r.events), r.reasons[reasonProfileAll])
		}
	}
}

func describe(es []simEvent) []string {
	var out []string
	for _, e := range es {
		out = append(out, fmt.Sprintf("%s %s %s", e.kind, e.key, fmtAt(e.at)))
	}
	return out
}
