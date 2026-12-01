package health

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The silent-port detector in the evaluator. Once an hour (when h2, the newest closed hour, moves on) it counts the fleet from the
// link_hour statistics (silent.go) and stores the findings in one setting (store.SilentPorts); every pass turns the stored findings
// into alert conditions. Nothing here knows an address: the alerts and the setting carry node ids, inbound ids, profile names and ports.

// silentAddress is the subject of the alert that says the whole address of a node is silent.
const silentAddress = "address"

// EnableSilentPorts turns the detector on in this process. Only the roles that run the evaluator call it (app.Build and
// app.BuildJobs): the detector is about 90 KiB of code that the admin Worker, which never evaluates, must not link. A process
// without it holds the silent_port alerts as they are (evaluateLocked).
func (s *Service) EnableSilentPorts() { s.silent = s.addSilentConds }

// silentPortOf is the port a client connects to, as the alert says it.
func silentPortOf(t *target) string { return strconv.Itoa(int(t.nodePort())) }

// silentTargets are the servers the detector judges, by node and inbound: enabled, on an active node, handed out directly in the
// subscriptions, not behind a CDN. (A relay is not an inbound of the snapshot's nodes.)
func silentTargets(sn *snapshot) map[srvKey]*target {
	out := map[srvKey]*target{}
	for _, n := range sn.nodes {
		if n.State != "active" {
			continue
		}
		for _, t := range sn.byNode[n.ID] {
			if t.in.Enabled && t.err == nil && t.in.DirectInSubscriptions && cdnHost(t) == "" {
				out[srvKey{n.ID, t.in.ID}] = t
			}
		}
	}
	return out
}

// silentServers is the servers to judge with what the evaluator knows of them. A server is judged as "open" (its alert is held while
// it stays empty) when its alert is open, when the alert of its node's whole address is, or when it was held in the last count and the
// address is no longer silent: it stays judged by what it was for one more count, instead of a baseline that may have run out
// with the address alert closing.
func silentServers(sn *snapshot, targets map[srvKey]*target, live map[string]store.NodeLiveRow, act map[key]store.HealthAlert, prev store.SilentPorts) []silentServer {
	prevHeld := map[srvKey]bool{}
	prevAddress := map[string]bool{}
	for node, fs := range prev.Nodes {
		for _, f := range fs {
			prevHeld[srvKey{node, f.InboundID}] = f.Reason == reasonHeld
			prevAddress[node] = prevAddress[node] || f.InboundID == ""
		}
	}
	nodes := map[string]store.NodeRow{}
	judged := map[string]int{}
	for _, n := range sn.nodes {
		nodes[n.ID] = n
	}
	for k := range targets {
		judged[k.node]++
	}
	var out []silentServer
	for k, t := range targets {
		n, l := nodes[k.node], live[k.node]
		_, addrOpen := act[key{kSilentPort, k.node, silentAddress}]
		_, portOpen := act[key{kSilentPort, k.node, k.inbound}]
		var tries bool
		switch t.spec.Protocol {
		case "hysteria2", "awg":
			tries = true
		case "vless":
			tries = slices.Contains(l.AgentCaps, agentcap.Links3)
		}
		out = append(out, silentServer{
			NodeID: k.node, InboundID: k.inbound, ProfileID: t.in.ProfileID, Profile: t.in.ProfileName, Protocol: t.in.Protocol,
			Network: t.spec.Listen.Network, Port: t.nodePort(),
			AgentLinks: slices.Contains(l.AgentCaps, agentcap.Links), Connected: l.Connected, LastConnected: n.LastConnectedAt.Unix(),
			TriesKnown: tries, OnlyServer: judged[k.node] == 1,
			Open: portOpen || addrOpen || (prevHeld[k] && !prevAddress[k.node]),
		})
	}
	return out
}

// silentFindings is the result of a count: every verdict that is not "ok". A server held open keeps the Since and the numbers it was
// opened with, because the baseline it was counted from runs out after a few days while the silence goes on; so does the address.
func silentFindings(rs []silentResult, h2 int64, prev store.SilentPorts) store.SilentPorts {
	old := map[srvKey]store.SilentFinding{}
	for node, fs := range prev.Nodes {
		for _, f := range fs {
			old[srvKey{node, f.InboundID}] = f
		}
	}
	out := store.SilentPorts{Hour: h2, Nodes: map[string][]store.SilentFinding{}}
	for _, r := range rs {
		if r.State == silentOK {
			continue
		}
		f := store.SilentFinding{InboundID: r.InboundID, Profile: r.Profile, Protocol: r.Protocol, Network: r.Network, Port: r.Port,
			State: r.State, Reason: r.Reason, Variant: r.Variant, Since: r.Since,
			Baseline: uint32(r.Baseline), Moved: uint32(r.Moved), MovedPeople: uint32(r.People), Stayed: uint32(r.Stayed), Ports: r.Ports}
		if o := old[srvKey{r.NodeID, r.InboundID}]; (r.Reason == reasonHeld || r.InboundID == "") && o.State == silentSilent && o.Since > 0 {
			f.Since, f.Baseline, f.Moved, f.MovedPeople, f.Stayed = o.Since, o.Baseline, o.Moved, o.MovedPeople, o.Stayed
		}
		if o := old[srvKey{r.NodeID, r.InboundID}]; quietFinding(f) { // until the second source is gathered again (at once) it keeps what it had
			f.Evidence, f.Confirm = o.Evidence, o.Confirm
		}
		out.Nodes[r.NodeID] = append(out.Nodes[r.NodeID], f)
	}
	return out
}

// addSilentConds is the detector's part of an evaluator pass. It never closes what it cannot judge: when the stored result or the
// statistics cannot be read, or the new count cannot be stored, every silent_port alert is held as it is.
func (s *Service) addSilentConds(ctx context.Context, now time.Time, sn *snapshot, live map[string]store.NodeLiveRow, active []store.HealthAlert, d *derived, portChecks []store.PortCheck) {
	act := map[key]store.HealthAlert{}
	activeKeys := make(map[key]bool, len(active))
	for _, a := range active {
		k := key{a.Kind, a.NodeID, a.Subject}
		activeKeys[k] = true
		if a.Kind == kSilentPort {
			act[k] = a
		}
	}
	holdAll := func() {
		for k := range act {
			d.holdKeys[k] = true
		}
	}
	raw, err := s.silentRaw(ctx)
	var prev store.SilentPorts
	if err == nil {
		prev, err = store.ParseSilentPorts(raw)
	}
	if err != nil {
		s.log.Warn("health: read the silent ports", "code", "silent_ports_read_failed", "err", err)
		holdAll()
		return
	}
	targets := silentTargets(sn)
	h1, h2 := silentWindow(now.Unix())
	if len(targets) == 0 && len(act) == 0 {
		// Nothing to judge and nothing to hold: no call at all, unless the fleet emptied and a result is left of it, which is cleared
		// once (it would show in every node's silent ports for good).
		if len(prev.Nodes) > 0 {
			s.silentStore(ctx, store.SilentPorts{Hour: h2}, raw, holdAll)
		}
		return
	}
	cur := prev
	changed := false
	if prev.Hour != h2 {
		in, err := s.st.SilentPortInput(ctx, h1-silentBaseHours*silentHour, h1, h2)
		if err != nil {
			s.log.Warn("health: read the silent-port statistics", "code", "silent_ports_input_failed", "err", err)
			holdAll()
			return
		}
		cur = silentFindings(judgeSilentFleet(silentServers(sn, targets, live, act, prev), newSilentIndex(in, h1, h2)), h2, prev)
		s.silentHints(ctx, sn, &cur)
		changed = true
	}
	// The second source is gathered while something is silent or suspect, every silentEvidenceEvery (and at once after a count, whose
	// result has none yet): the stored checks and reports are cheap to read, the count is not.
	if silentQuiet(cur) && now.Unix()-cur.At >= silentEvidenceEvery {
		s.silentEvidence(ctx, now, sn, &cur, portChecks)
		cur.At = now.Unix()
		changed = true
	}
	if changed && !s.silentStore(ctx, cur, raw, holdAll) {
		return
	}

	// What explains a silent server more exactly: a check that fails on it, a node that carries nothing at all, a country that blocks it.
	has := func(k key) bool { _, ok := d.conds[k]; return ok || activeKeys[k] }
	nodes := map[string]bool{}
	for node := range cur.Nodes {
		nodes[node] = true
	}
	for k := range act {
		nodes[k.node] = true
	}
	for node := range nodes {
		if d.holdNode[node] {
			continue // the node is not on the link: its alerts stay as they are and nothing opens
		}
		var address *store.SilentFinding
		ports := map[string]store.SilentFinding{}
		var unjudged bool // a port the detector could not judge for the agent's or the statistics' sake
		for i, f := range cur.Nodes[node] {
			switch {
			case f.InboundID == "":
				address = &cur.Nodes[node][i]
			default:
				ports[f.InboundID] = f
			}
			unjudged = unjudged || (f.State == silentNotJudged && (f.Reason == reasonAgentOld || f.Reason == reasonReconnect || f.Reason == reasonStatsGap))
		}
		addrKey := key{kSilentPort, node, silentAddress}
		_, addrOpen := act[addrKey]
		nodeExplained := has(key{kNoTraffic, node, ""}) || has(key{kCountryBlocked, node, ""})

		if address != nil {
			// The whole address: one alert, and the alerts of its ports end as superseded by it.
			for k := range act {
				if k.node == node && k != addrKey {
					d.superseded[k] = true
				}
			}
			if nodeExplained {
				d.superseded[addrKey] = true
				continue
			}
			ipv6 := ""
			if address.IPv6Entry {
				ipv6 = "1"
			}
			params := map[string]string{"ports": joinPorts(address.Ports), "moved": u32(address.Moved), "baseline": u32(address.Baseline),
				"ipv6_entry": ipv6, "relays": strconv.Itoa(len(address.RelayEntries)), "confirm": address.Confirm}
			d.conds[addrKey] = cond{key: addrKey, severity: sevWarning, why: "health.alert.silent_port.why.address", params: params}
			for k, t := range targets {
				if k.node == node && slices.Contains(address.Ports, t.nodePort()) {
					supersedeUsersImpacted(d, node, t.in.Protocol)
				}
			}
			continue
		}
		if addrOpen && unjudged {
			d.holdKeys[addrKey] = true // the node could not be judged this hour: its address alert is neither kept nor closed by it
		}
		// The count in which the address stopped being silent closes its alert as cleared; the ports that are still silent open
		// their own alerts after it, not in the same pass.
		canOpen := !addrOpen

		ids := map[string]bool{}
		for id := range ports {
			ids[id] = true
		}
		for k := range act {
			if k.node == node && k != addrKey {
				ids[k.subject] = true
			}
		}
		for id := range ids {
			k := key{kSilentPort, node, id}
			a, isOpen := act[k]
			t, f := targets[srvKey{node, id}], ports[id]
			switch {
			case isOpen && (t == nil || a.Params["port"] != silentPortOf(t)):
				d.superseded[k] = true // the server is gone, off, behind a CDN, or has another port now
			case isOpen && f.State == silentNotJudged:
				d.holdKeys[k] = true
			case t == nil || f.State != silentSilent || strconv.Itoa(int(f.Port)) != silentPortOf(t):
				// no verdict of concern (an open alert closes as cleared), or one about a port the server no longer has
			case has(key{kCheckFailed, node, id}) || nodeExplained:
				d.superseded[k] = true
			case isOpen || canOpen:
				d.conds[k] = cond{key: k, severity: sevWarning, why: "health.alert.silent_port.why.port", params: map[string]string{
					"profile": f.Profile, "port": silentPortOf(t), "network": f.Network, "moved": u32(f.Moved), "baseline": u32(f.Baseline),
					"people": u32(f.MovedPeople), "since_unix": strconv.FormatInt(f.Since, 10), "variant": f.Variant, "confirm": f.Confirm}}
				supersedeUsersImpacted(d, node, t.in.Protocol)
			}
		}
	}
}

// silentRaw is the stored result as the pass read it with its other settings, or read now when the pass could not.
func (s *Service) silentRaw(ctx context.Context) (string, error) {
	if pre, ok := ctx.Value(passSettingsKey{}).(map[string]string); ok {
		return pre[store.SettingSilentPorts], nil
	}
	v, err := s.st.Setting(ctx, store.SettingSilentPorts)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return v, err
}

// silentStore stores a result, and no call is made when it is the one already stored (raw). It reports whether the pass may go on:
// when the result could not be stored the alerts are held as they are.
func (s *Service) silentStore(ctx context.Context, cur store.SilentPorts, raw string, holdAll func()) bool {
	data, err := store.EncodeSilentPorts(cur)
	if err == nil && data != raw {
		err = s.st.SetSettingIfChanged(ctx, store.SettingSilentPorts, data)
	}
	if err != nil {
		s.log.Warn("health: store the silent ports", "code", "silent_ports_write_failed", "err", err)
		holdAll()
		return false
	}
	return true
}

// silentHints adds to the finding of a silent address the facts that say more about it: whether the node has an IPv6 entry (only
// that it has one, never the address), what the newest IPv6 country check from the people's country said of it, and the names of the
// entry nodes of the enabled relays that exit on this node. They are facts, not a verdict: people with IPv6 count as having stayed,
// so the hint says that some of them may still get through.
func (s *Service) silentHints(ctx context.Context, sn *snapshot, cur *store.SilentPorts) {
	var addresses []string
	for node, fs := range cur.Nodes {
		if slices.ContainsFunc(fs, func(f store.SilentFinding) bool { return f.InboundID == "" }) {
			addresses = append(addresses, node)
		}
	}
	if len(addresses) == 0 {
		return
	}
	verdict := map[string]string{} // by node: the newest IPv6 country verdict for the people's country
	if rows, err := s.st.RecentCountryChecks(ctx, familyV6, countryRecent, addresses...); err != nil {
		s.log.Warn("health: read the IPv6 country checks", "code", "silent_ports_hint_failed", "err", err)
	} else {
		country := s.peopleCountry(ctx)
		for _, r := range rows { // newest first inside a node
			if _, ok := verdict[r.NodeID]; !ok && strings.EqualFold(r.Country, country) {
				verdict[r.NodeID] = r.Verdict
			}
		}
	}
	entry := map[string]bool{}
	for _, n := range sn.nodes {
		entry[n.ID] = n.IPv6Entry != ""
	}
	relays := map[string][]string{} // by exit node: the entry nodes' names
	for _, t := range sn.relayTargets {
		if !slices.Contains(relays[t.node.ID], t.relay.entry.Name) {
			relays[t.node.ID] = append(relays[t.node.ID], t.relay.entry.Name)
		}
	}
	for _, node := range addresses {
		slices.Sort(relays[node])
		for i, f := range cur.Nodes[node] {
			if f.InboundID == "" {
				cur.Nodes[node][i].IPv6Entry, cur.Nodes[node][i].IPv6Verdict, cur.Nodes[node][i].RelayEntries = entry[node], verdict[node], relays[node]
			}
		}
	}
}

// peopleCountry is the country the people connect from, as the owner set it for the country check (RU until then).
func (s *Service) peopleCountry(ctx context.Context) string {
	v, err := s.st.Setting(ctx, countryreach.CountrySetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("health: read the country", "code", "silent_ports_country_failed", "err", err)
	}
	return countryreach.ParseCountry(v)
}

// supersedeUsersImpacted takes the users_impacted condition of a protocol of a node away: the silent port says the same, more exactly.
func supersedeUsersImpacted(d *derived, node, protocol string) {
	k := key{kUsersImpacted, node, protocol}
	delete(d.conds, k)
	d.superseded[k] = true
}

func u32(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

func joinPorts(ports []uint16) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(int(p))
	}
	return strings.Join(s, ", ")
}
