package cause

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// Why is the answer in one piece: the cause, what follows from it, what else was seen and what could not be looked at.
//
// The rules, in short. Certain is said only of a state the panel knows itself and that cuts the person off from every node: the
// access is off, over or empty, or every node of theirs is connected and fresh checks of the panel fail on all of them while the
// person has not been on for an hour, no relay leads around the direct way that the panel checks, and nothing says that it is the
// panel's own way out that fails. A node that is silent is never certain, not even when all are: the panel does not check a
// silent node, so whether its VPN works is not known. What the counters and the country checks show is "looks like". The order of
// candidates makes no consequence of the rest: Because holds only what follows by definition, everything else is in Also. What
// could not be read, or is too old, is in NotChecked and never passes for "fine".
type Why struct {
	Cause   *Item
	Certain bool
	// Because: "keys_paused" (the access is off or over) and "counters_stale" (the node is silent: it sends no counters).
	Because []string
	Also    []Item
	// NoCause says why Cause is nil: "never_connected", "no_attempts" (every node counts and none saw one), "incomplete" (nothing
	// found, but not everything was checked), "no_sign" (the person connects, and all was checked that the panel can check) or "unclear" (Also holds signs that
	// name no cause, or nothing shows that a connection works).
	NoCause    string
	NotChecked []Gap
}

// Item is one thing seen. Codes are those of the findings, and four more: "nothing_deployed" (the person has profiles, none on a
// node of theirs), "node_unreachable" (connected, but fresh checks fail), "node_partly_in_country" and "device_idle" (idle while
// every place is taken; where the limit only counts devices it means nothing).
type Item struct {
	Code string
	// Nodes it is about, and how many the person has.
	Nodes      []Node
	NodesTotal int
	Devices    []string // device ids
	// Count of the events (refusals, stalls, freezes, ...) over the window, of all Devices together.
	Count uint32
	// Value is the measure of high_loss (permille) and high_rtt (ms): the worst of the devices.
	Value    uint32
	Evidence []string
}

// Gap is something that was not looked at: What is "counters", "checks", "country", "node_status", "alerts" or "events"; NodeID and NodeName
// are empty for the whole source. Reason is "unavailable" (the source did not answer), "node_offline", "agent_old", "stale" (no
// result within checkRounds rounds), "confirming" (one failed round, the next one tells), "not_yet", or the reason the round was
// skipped for ("client_unsupported", "inbound_disabled", "inbound_pending", ...).
type Gap struct{ What, NodeID, NodeName, Reason string }

const (
	// checkRounds is how many check intervals a result stays fresh: one late round is no news, three are.
	checkRounds          = 3
	defaultCheckInterval = 300 // GetChecksResponse.interval_s
	// failedRounds in a row are a failing check; the alert opens at the same number.
	failedRounds = 2
	recentS      = 3600
)

type checkState int

const (
	checksNone    checkState = iota // nothing of the person's is checked there
	checksPass                      // every fresh result passes
	checksFail                      // every one fails
	checksFailing                   // some fail, none passes, the others are not known
	checksMixed                     // some fail, some pass
	checksUnknown                   // no failure, but not every one is known
)

// lasting are the reasons that no later round changes: the panel has no client for the profile, or the owner switched it off there.
var lasting = []string{"client_unsupported", "inbound_disabled"}

// countryStale: the panel itself leaves a round out of the verdict once it is too old, and still sends what that round said. With a
// fresh verdict of another source nothing is missing.
func countryStale(c *adminv1.CountryCheck) bool {
	v := c.GetVerdict()
	known := v != adminv1.CountryVerdict_COUNTRY_VERDICT_UNSPECIFIED && v != adminv1.CountryVerdict_COUNTRY_VERDICT_UNKNOWN && v != adminv1.CountryVerdict_COUNTRY_VERDICT_LISTED
	return !known && c.GetGlobalpingVerdict() != adminv1.CountryVerdict_COUNTRY_VERDICT_UNSPECIFIED &&
		!slices.ContainsFunc(c.GetSourceVerdicts(), func(v *adminv1.SourceVerdict) bool { return v.GetSource() == "globalping" })
}

// readChecks sums up the checks of what the person gets on node n (a group's profile their apps leave out is not theirs); unknowns are
// the reasons why some are not known. An answer without the node's profiles is read by the protocol: that may take in a check of a
// profile they get elsewhere only, so nothing is certain then (explain).
func readChecks(in Input, n Node, row *adminv1.CheckRow) (state checkState, unknowns []string) {
	theirs := map[string]bool{}
	for _, p := range in.User.GetProfiles() {
		theirs[p.GetId()] = true
	}
	fresh := int64(cmp.Or(in.Checks.GetIntervalS(), defaultCheckInterval)) * checkRounds
	passed, failed := 0, 0
	for i, col := range in.Checks.GetColumns() {
		shown := col.GetProtocol()
		if col.GetAwgVersion() == "wg" {
			shown = "wg" // NodeAccess.protocols: protocols.ShownAs
		}
		if len(n.profiles) > 0 && !slices.Contains(n.profiles, col.GetProfileId()) || len(n.profiles) == 0 && (!theirs[col.GetProfileId()] || !slices.Contains(n.Protocols, shown)) {
			continue
		}
		var cell *adminv1.CheckCell // nil when the row is shorter than the header: not known
		if i < len(row.GetCells()) {
			if cell = row.GetCells()[i]; !cell.GetDeployed() {
				if len(n.profiles) == 0 {
					continue
				}
				cell = nil // it runs there, the checks have not noticed yet
			}
		}
		last, unknown := cell.GetLast(), ""
		switch {
		case last.GetStatus() == adminv1.CheckStatus_CHECK_STATUS_UNSPECIFIED:
			unknown = "not_yet"
		case last.GetStatus() == adminv1.CheckStatus_CHECK_STATUS_SKIPPED:
			unknown = cmp.Or(last.GetErrorCode(), "skipped")
		case in.Now-last.GetAtUnix() > fresh:
			unknown = "stale"
		case last.GetStatus() != adminv1.CheckStatus_CHECK_STATUS_FAILED:
			passed++
		case cell.GetFailStreak() < failedRounds:
			unknown = "confirming"
		default:
			failed++
		}
		if unknown != "" && !slices.Contains(unknowns, unknown) {
			unknowns = append(unknowns, unknown)
		}
	}
	for _, id := range n.profiles { // added a moment ago: the checks do not know it yet
		if !slices.Contains(unknowns, "not_yet") && !slices.ContainsFunc(in.Checks.GetColumns(), func(c *adminv1.CheckColumn) bool { return c.GetProfileId() == id }) {
			unknowns = append(unknowns, "not_yet")
		}
	}
	slices.Sort(unknowns)
	switch {
	case failed > 0 && passed > 0:
		return checksMixed, unknowns
	case failed > 0 && len(unknowns) > 0:
		return checksFailing, unknowns
	case failed > 0:
		return checksFail, nil
	case len(unknowns) > 0:
		return checksUnknown, unknowns
	case passed > 0:
		return checksPass, nil
	}
	return checksNone, nil
}

var (
	// certainCodes cut a person off from everything, in the order they are named.
	certainCodes = []string{"disabled", "expired", "over_quota", "no_profiles", "no_node_access", "nothing_deployed"}
	// likelyCodes can be the cause of trouble, the most telling first. The others only describe: rejects_auth among them, because a
	// refusal is of a term that ended, and whether it was before or after an extension the panel does not know.
	likelyCodes = []string{"handshake_unanswered", "node_down", "node_unreachable", "node_blocked_in_country", "handshake_answers_lost", "stalls",
		"tcp_freeze_16k", "freezes", "high_loss", "node_partly_in_country", "high_rtt", "device_limit_reached"}
	// harmless items do not contradict "the person connects and nothing is wrong".
	harmless = []string{"device_blocked", "device_idle", "device_limit_reached"}
)

func explain(in Input, r Result) Why {
	u := in.User.GetUser()
	var usable []Node // where something of the person's runs
	for _, n := range r.Nodes {
		if len(n.Protocols) > 0 {
			usable = append(usable, n)
		}
	}
	node := func(id string) int { return slices.IndexFunc(usable, func(n Node) bool { return n.ID == id }) }

	w := Why{NotChecked: gaps(in, usable)}
	var items []Item
	group := map[[2]string]int{} // one item per code and node, and one for all silent nodes
	put := func(code, key string, evidence ...string) *Item {
		k := [2]string{code, key}
		i, ok := group[k]
		if !ok {
			i = len(items)
			group[k] = i
			items = append(items, Item{Code: code, NodesTotal: len(usable)})
		}
		items[i].Evidence = append(items[i].Evidence, evidence...)
		return &items[i]
	}
	never, noAttempts := false, false
	for _, f := range r.Findings {
		code, key := f.Code, f.NodeID
		switch code {
		case "never_connected":
			never = true
			continue
		case "no_attempts_in_window":
			noAttempts = true
			continue
		case "no_counters": // said node by node in NotChecked
			continue
		case "device_limit_reached":
			if u.GetDeviceLimit() == 0 || u.GetDevicesUsed() < u.GetDeviceLimit() {
				continue // a device was refused before, there is room now
			}
		case "node_down":
			if node(f.NodeID) < 0 {
				continue // nothing of the person's runs there
			}
			key = ""
		case "node_problem":
			if i := node(f.NodeID); i < 0 || usable[i].checks == checksFail || usable[i].checks == checksFailing {
				continue // node_unreachable says it better
			}
		case "node_blocked_in_country":
			if i := node(f.NodeID); i < 0 || usable[i].Status == "down" { // a silent node is not checked from the country either
				continue
			}
			if f.Detail["verdict"] == "partial" {
				code = "node_partly_in_country"
			}
		}
		it := put(code, key, f.Evidence...)
		if i := node(f.NodeID); i >= 0 {
			addNode(it, usable[i])
		} else if f.conn != nil { // a node the person no longer has
			addNode(it, Node{ID: f.NodeID, Name: f.conn.NodeName})
		}
		if c := f.conn; c != nil {
			it.Devices = append(it.Devices, c.DeviceID)
			switch code {
			case "high_loss":
				it.Value = max(it.Value, *c.LossPermille)
			case "high_rtt":
				it.Value = max(it.Value, *c.RttMs)
			default:
				it.Count += map[string]uint32{"rejects_auth": c.Rejects, "handshake_unanswered": c.Initiations, "handshake_answers_lost": c.ResponsesUnmatched,
					"stalls": c.Stalls, "tcp_freeze_16k": c.TCPStalls16K, "freezes": c.Freezes}[code]
			}
		}
	}
	allFail := len(usable) > 0
	for _, n := range usable {
		allFail = allFail && (n.Status == "online" || n.Status == "no_traffic") && n.checks == checksFail && !n.relayed && len(n.profiles) > 0
		switch {
		case n.Status == "down":
		case n.checks == checksFail || n.checks == checksFailing: // also when the status is not known: only a connected node is checked
			addNode(put("node_unreachable", "", "check:"+n.ID), n)
		case n.checks == checksMixed: // one way in is broken, another works
			addNode(put("node_problem", n.ID, "check:"+n.ID), n)
		}
	}
	if len(r.Nodes) > 0 && len(usable) == 0 && len(in.User.GetProfiles()) > 0 {
		put("nothing_deployed", "", "user:nodes")
	}
	if u.GetDeviceLimit() > 0 && u.GetDevicesUsed() >= u.GetDeviceLimit() {
		for _, d := range in.User.GetDevices() {
			if d.GetIdle() {
				it := put("device_idle", d.GetId(), "device:"+d.GetId())
				it.Devices = append(it.Devices, d.GetId())
			}
		}
	}

	// the cause: what cuts the person off for certain, else the most telling sign
	pick := func(codes []string, ok func(Item) bool) {
		for _, code := range codes {
			for i, it := range items {
				if w.Cause == nil && it.Code == code && ok(it) {
					w.Cause = &it
					items = slices.Delete(slices.Clone(items), i, i+1)
				}
			}
		}
	}
	pick(certainCodes, func(Item) bool { return true })
	if w.Cause == nil && allFail && w.counted() && in.Alerts != nil && !recentlyOn(in, r) && !panelSuspected(in, usable) {
		pick([]string{"node_unreachable"}, func(Item) bool { return true })
	}
	w.Certain = w.Cause != nil
	pick(likelyCodes, func(it Item) bool {
		if it.Code == "device_limit_reached" { // full places alone keep nobody out: a device must have been refused
			return slices.ContainsFunc(it.Evidence, func(ref string) bool { return ref != "user:devices" })
		}
		return len(it.Nodes) == 0 || node(it.Nodes[0].ID) >= 0 // a sign from a node the person no longer has explains nothing
	})
	order := slices.Concat(certainCodes, likelyCodes)
	for i := range items { // the order of the sources must not show
		slices.Sort(items[i].Evidence)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		return cmp.Or(place(order, a.Code)-place(order, b.Code), strings.Compare(a.Code, b.Code), strings.Compare(nodeNames(a), nodeNames(b)), strings.Compare(a.Evidence[0], b.Evidence[0])) < 0
	})
	w.Also = items

	switch {
	case w.Cause == nil:
		w.NoCause = noCause(in, w, r, usable, never, noAttempts, u.GetOnline() || u.GetLastSeenUnix() >= in.Now-int64(in.Hours)*3600)
	case slices.Contains([]string{"disabled", "expired", "over_quota"}, w.Cause.Code):
		w.Because = []string{"keys_paused"}
	case w.Cause.Code == "node_down":
		w.Because = []string{"counters_stale"}
	}
	return w
}

func addNode(it *Item, n Node) {
	if !slices.ContainsFunc(it.Nodes, func(have Node) bool { return have.ID == n.ID }) {
		it.Nodes = append(it.Nodes, n)
	}
}

func nodeNames(it Item) (s string) {
	for _, n := range it.Nodes {
		s += n.Name + "/" + n.ID + " "
	}
	return s
}

func place(order []string, code string) int {
	if i := slices.Index(order, code); i >= 0 {
		return i
	}
	return len(order)
}

// recentlyOn says whether anything shows the person on a node within the last hour.
func recentlyOn(in Input, r Result) bool {
	u := in.User.GetUser()
	if u.GetOnline() || u.GetLastSeenUnix() > in.Now-recentS {
		return true
	}
	return slices.ContainsFunc(r.Connections, func(c Conn) bool { // LastHour is the start of its hour
		return c.Connects+uint32(min(c.OnlineS, 1)) > 0 && c.LastHour+3600 > in.Now-recentS
	})
}

// panelSuspected says whether an open alert blames the panel's own way to the nodes for failing checks (health/eval.go).
func panelSuspected(in Input, usable []Node) bool {
	return slices.ContainsFunc(in.Alerts.GetActive(), func(a *adminv1.Alert) bool {
		return a.GetKind() == adminv1.AlertKind_ALERT_KIND_CHECK_FAILED && (a.GetSubject() == "panel_egress" || a.GetSubject() == "probe_path" ||
			strings.HasSuffix(a.GetWhyKey(), ".panel_udp_path") && slices.ContainsFunc(usable, func(n Node) bool { return n.ID == a.GetNodeId() }))
	})
}

// counted says whether every node of the person counts connections and was read: only then "nobody connected" is known.
func (w Why) counted() bool {
	return !slices.ContainsFunc(w.NotChecked, func(g Gap) bool { return g.What == "counters" })
}

func noCause(in Input, w Why, r Result, usable []Node, never, noAttempts, seen bool) string {
	works, trouble := false, false
	u := in.User.GetUser()
	// LastHour is the newest hour of any counter: over a longer window it alone does not say that a connect is of today
	today := in.Hours <= 24 || u.GetOnline() || u.GetLastSeenUnix() > in.Now-24*3600
	for _, c := range r.Connections { // to a node they still have, within the last day
		works = works || today && (c.Connects > 0 || c.OnlineS > 0) && c.LastHour+3600 > in.Now-24*3600 && slices.ContainsFunc(usable, func(n Node) bool { return n.ID == c.NodeID })
	}
	for _, it := range w.Also {
		trouble = trouble || !slices.Contains(harmless, it.Code)
	}
	switch {
	case never && w.counted():
		return "never_connected"
	case slices.ContainsFunc(w.NotChecked, func(g Gap) bool { return !slices.Contains(lasting, g.Reason) }):
		return "incomplete"
	case works && !trouble: // also with a lasting gap, or the answer would be "incomplete" for ever; the gap stays in the list
		return "no_sign"
	case len(w.NotChecked) > 0:
		return "incomplete"
	case noAttempts && !works && !seen:
		return "no_attempts"
	}
	return "unclear"
}

// gaps are the sources that did not answer and the nodes that told nothing.
func gaps(in Input, usable []Node) []Gap {
	var out []Gap
	for _, s := range []struct {
		what   string
		failed bool
	}{{"counters", in.Connection == nil}, {"node_status", in.Overview == nil}, {"checks", in.Checks == nil}, {"alerts", in.Alerts == nil}, {"events", in.EventsFailed}} {
		if s.failed {
			out = append(out, Gap{What: s.what, Reason: "unavailable"})
		}
	}
	for _, n := range usable {
		add := func(what, reason string) {
			out = append(out, Gap{What: what, NodeID: n.ID, NodeName: n.Name, Reason: reason})
		}
		offline := n.Status == "down"
		if in.Connection != nil {
			switch {
			case offline:
				add("counters", "node_offline")
			case n.NoCounters:
				add("counters", "agent_old")
			}
		}
		if in.Overview != nil && n.Status == "unknown" {
			add("node_status", "unavailable")
		}
		if in.Checks != nil {
			switch {
			case offline:
				add("checks", "node_offline")
			case len(n.checksUnknown) > 0:
				for _, why := range n.checksUnknown {
					add("checks", why)
				}
			case n.checks == checksNone:
				add("checks", "not_yet")
			}
			if n.countryStale && !offline {
				add("country", "stale")
			}
		}
	}
	return out
}
