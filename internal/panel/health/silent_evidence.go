package health

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The second source of the silent-port detector: the checks and reports that are already stored and speak for or against a finding
// (the panel's check, the UDP and TCP port checks between nodes, path probes, own probes, the app's reports, the country check).
// Nothing is probed here; findings that are silent or suspect get them every silentEvidenceEvery. A piece of evidence names the node
// or probe that made it, never an address (store.PortCheck has one: it is not copied).

const (
	silentMaxEvidence   = 16              // pieces kept per finding
	silentEvidenceReach = 7 * 24 * 3600   // how far back anything is read, whatever the finding's since
	sourcePortCheck     = "port_check"    // sources of store.SilentEvidence
	sourceTCPCheck      = "tcp_check"     //
	sourceClient        = "client_report" //
	sourceCountry       = "country_check" //
)

// silentEvidenceSources is the order the sources are listed in a finding.
var silentEvidenceSources = []string{"panel_check", sourcePortCheck, sourceTCPCheck, "path_probe", "own_probe", sourceClient, sourceCountry}

// evItem is one stored check or report that may be about a finding. Port 0 is the node as a whole; Net "" is either network.
type evItem struct {
	Node string
	Port uint16
	Net  string // tcp | udp | ""
	store.SilentEvidence
}

// about reports whether the item is about the finding: one server by its port and network, or the whole address by any of its ports
// and by what is about the node as a whole.
func (it evItem) about(f store.SilentFinding) bool {
	if f.InboundID == "" {
		return it.Port == 0 || slices.Contains(f.Ports, it.Port)
	}
	return it.Port == f.Port && (it.Net == "" || it.Net == f.Network)
}

// quietFinding is a finding a second source is gathered for.
func quietFinding(f store.SilentFinding) bool {
	return f.State == silentSilent || f.State == silentSuspect
}

func silentQuiet(r store.SilentPorts) bool {
	for _, fs := range r.Nodes {
		if slices.ContainsFunc(fs, quietFinding) {
			return true
		}
	}
	return false
}

// udpVerdict and tcpVerdict put a check's own words into open, closed or other ("" when the check said nothing).
func udpVerdict(v string) string {
	switch v {
	case "ok":
		return "open"
	case "broken":
		return "closed"
	case "":
		return ""
	}
	return "other" // lossy: the port answers, badly
}

func tcpVerdict(v string) string {
	switch v {
	case "ours":
		return "open"
	case "refused", "timeout":
		return "closed"
	case "":
		return ""
	}
	return "other" // another program answers, or the port is busy
}

// portCheckItems are the senders of one UDP port check: the first, and the second of a paired check. The panel itself is not a node
// of the people's country and has no name here.
func portCheckItems(c store.PortCheck, names map[string]string) []evItem {
	var out []evItem
	add := func(sender, verdict string) {
		if name, v := names[sender], udpVerdict(verdict); name != "" && v != "" {
			out = append(out, evItem{Node: c.NodeID, Port: c.Port, Net: "udp",
				SilentEvidence: store.SilentEvidence{Source: sourcePortCheck, Verdict: v, By: name, At: c.CheckedAt.Unix()}})
		}
	}
	add(c.Sender, cmp.Or(c.SenderVerdict, c.Verdict)) // a paired check keeps the verdict it blamed the path for in Verdict
	add(c.ConfirmSender, c.ConfirmVerdict)
	return out
}

// applyEvidence gives every silent or suspect finding the items that are about it, and what they decide (confirmOf); the other
// findings carry none. local holds the names of the senders in the people's country.
func applyEvidence(cur *store.SilentPorts, items []evItem, local map[string]bool) {
	for node, fs := range cur.Nodes {
		for i := range fs {
			f := &fs[i]
			if !quietFinding(*f) {
				f.Evidence, f.Confirm = nil, ""
				continue
			}
			f.Evidence = evidenceFor(*f, node, items)
			f.Confirm = confirmOf(f.Evidence, f.Since, local)
		}
	}
}

// evidenceFor picks the items about a finding that are not older than its since minus an hour, one per source and sender (the
// newest; the app's reports one per verdict, summed over the ports of an address), in the order of the sources.
func evidenceFor(f store.SilentFinding, node string, items []evItem) []store.SilentEvidence {
	from := f.Since - silentEvidenceBack
	merged := map[string]store.SilentEvidence{}
	for _, it := range items {
		if it.Node != node || it.At < from || !it.about(f) {
			continue
		}
		key := it.Source + "|" + it.By
		if it.Source == sourceClient {
			key += "|" + it.Verdict
		}
		old, ok := merged[key]
		switch {
		case !ok:
			merged[key] = it.SilentEvidence
		case it.Source == sourceClient:
			old.Count += it.Count
			old.At = max(old.At, it.At)
			merged[key] = old
		case it.At > old.At:
			merged[key] = it.SilentEvidence
		}
	}
	out := make([]store.SilentEvidence, 0, len(merged))
	for _, e := range merged {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b store.SilentEvidence) int {
		return cmp.Or(cmp.Compare(slices.Index(silentEvidenceSources, a.Source), slices.Index(silentEvidenceSources, b.Source)),
			strings.Compare(a.By, b.By), strings.Compare(a.Verdict, b.Verdict))
	})
	if len(out) > silentMaxEvidence {
		out = out[:silentMaxEvidence]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// silentEvidence gathers the second source for the quiet findings: what is stored about their ports from the port checks already
// read by the pass, and what the TCP checks, the app's reports, the country check and (on the VPS) the panel's check, path probes and
// own probes say. A read that fails leaves the findings as they are; it is tried again in silentEvidenceEvery.
func (s *Service) silentEvidence(ctx context.Context, now time.Time, sn *snapshot, cur *store.SilentPorts, portChecks []store.PortCheck) {
	var nodes, addresses []string
	from := now.Unix()
	for node, fs := range cur.Nodes {
		quiet := false
		for _, f := range fs {
			if !quietFinding(f) {
				continue
			}
			quiet = true
			from = min(from, f.Since-silentEvidenceBack)
			if f.InboundID == "" && !slices.Contains(addresses, node) {
				addresses = append(addresses, node)
			}
		}
		if quiet {
			nodes = append(nodes, node)
		}
	}
	if len(nodes) == 0 {
		return
	}
	from = max(from, now.Unix()-silentEvidenceReach)
	fail := func(what string, err error) {
		s.log.Warn("health: silent-port evidence", "code", "silent_ports_evidence_failed", "source", what, "err", err)
	}
	names := make(map[string]string, len(sn.nodes))
	country := s.peopleCountry(ctx)
	local := map[string]bool{}
	for _, n := range sn.nodes {
		names[n.ID] = n.Name
		if n.CountryCode != "" && strings.EqualFold(n.CountryCode, country) {
			local[n.Name] = true
		}
	}

	var items []evItem
	for _, c := range portChecks {
		if slices.Contains(nodes, c.NodeID) {
			items = append(items, portCheckItems(c, names)...)
		}
	}
	tcp, err := s.st.TCPChecks(ctx, nodes...)
	if err != nil {
		fail("tcp_check", err)
		return
	}
	for _, c := range tcp {
		if name, v := names[c.Sender], tcpVerdict(c.Verdict); name != "" && v != "" {
			items = append(items, evItem{Node: c.NodeID, Port: c.Port, Net: "tcp",
				SilentEvidence: store.SilentEvidence{Source: sourceTCPCheck, Verdict: v, By: name, At: c.CheckedAt.Unix()}})
		}
	}
	reports, err := s.st.ClientProbePortCounts(ctx, time.Unix(from, 0))
	if err != nil {
		fail(sourceClient, err)
		return
	}
	for _, r := range reports {
		if slices.Contains(nodes, r.NodeID) {
			items = append(items, evItem{Node: r.NodeID, Port: r.Port,
				SilentEvidence: store.SilentEvidence{Source: sourceClient, Verdict: r.Verdict, At: r.Last.Unix(), Count: uint32(r.Reports)}})
		}
	}
	if len(addresses) > 0 { // the country check judges the address as a whole
		rows, err := s.st.RecentCountryChecks(ctx, familyV4, countryRecent, addresses...)
		if err != nil {
			fail(sourceCountry, err)
			return
		}
		seen := map[string]bool{}
		for _, r := range rows { // newest first inside a node
			v := map[string]string{"ok": "open", "blocked": "closed", "tcp_blocked": "closed"}[r.Verdict]
			if seen[r.NodeID] || v == "" || !strings.EqualFold(r.Country, country) {
				continue
			}
			seen[r.NodeID] = true
			items = append(items, evItem{Node: r.NodeID, SilentEvidence: store.SilentEvidence{Source: sourceCountry, Verdict: v, At: r.At.Unix()}})
		}
	}
	more, err := s.silentNativeEvidence(ctx, sn, nodes, from, names)
	if err != nil {
		fail("native", err)
		return
	}
	applyEvidence(cur, append(items, more...), local)
}
