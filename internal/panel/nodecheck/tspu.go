//go:build !js

package nodecheck

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// maxVantages is how many sites the matrix lists (spec 3.1); the summary counts the sites listed.
const maxVantages = 30

// The states of a site at a port (VantagePort.state) that the matrix sets.
const (
	stOpen        = "open"
	stDPICut      = "dpi_cut"
	stRefused     = "refused"
	stTimeout     = "timeout"
	stUnusable    = "probe_unusable"
	stUnsupported = "unsupported"
	stNotTested   = "not_tested"
)

// The states of a source (SourceInfo.state).
const (
	srcDone       = "done"
	srcStale      = "stale"
	srcNeverRun   = "never_run"
	srcDisabled   = "disabled"
	srcNotForThis = "unsupported" // the source has no round for this family or country
)

// GetTspuMatrix is spec 3 and 4: how the ports of a node look from the country the panel looks from (Russia by default), one row
// per site and port, from the newest round of each source; for a node that is in that country, what its own TSPU probe sees of
// the rest of the fleet. Nothing is measured here.
func (s *Service) GetTspuMatrix(ctx context.Context, req *connect.Request[nodecheckv1.GetTspuMatrixRequest]) (*connect.Response[nodecheckv1.GetTspuMatrixResponse], error) {
	family, err := reachFamily(req.Msg.GetFamily())
	if err != nil {
		return nil, err
	}
	node, err := s.reachNode(ctx, req.Msg.GetNodeId())
	if err != nil {
		return nil, err
	}
	cfg, err := s.reachConfig(ctx)
	if err != nil {
		return nil, s.readFailed(ctx, "read the source settings", err)
	}
	online, err := s.reachOnline(ctx, node.ID)
	if err != nil {
		return nil, s.readFailed(ctx, "read the node's liveness", err)
	}
	out, err := s.tspuMatrix(ctx, node, family, cfg, online)
	if err != nil {
		return nil, s.readFailed(ctx, "build the TSPU matrix", err)
	}
	if strings.EqualFold(node.CountryCode, cfg.country) {
		if out.Outbound, err = s.dpiFromNode(ctx, node, cfg, online); err != nil {
			return nil, s.readFailed(ctx, "build the outbound view", err)
		}
	}
	return connect.NewResponse(out), nil
}

// srcResult is what one source says of the node.
type srcResult struct {
	at    time.Time // the newest row of the node, zero = none
	sites []*nodecheckv1.Vantage
	live  []countryreach.Live
}

func (s *Service) tspuMatrix(ctx context.Context, node store.NodeRow, family int, cfg reachConfig, online bool) (*nodecheckv1.GetTspuMatrixResponse, error) {
	now := s.now()
	ports, err := s.nodePorts(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	results := map[string]*srcResult{}
	for _, src := range reachSources {
		results[src.id] = &srcResult{}
	}

	// Globalping: the newest round of the country and family.
	rows, err := s.st.NodeCountryChecks(ctx, node.ID, cfg.country, family, time.Time{}, 1)
	if err != nil {
		return nil, err
	}
	if len(rows) == 1 {
		r, row := results[srcGlobalping], rows[0]
		var eyeball bool
		r.at = row.At
		r.sites, eyeball = globalpingVantages(row.Detail, ports.udp, row.At)
		r.live = []countryreach.Live{{Source: countryreach.SourceGlobalping, Verdict: row.Verdict, Eyeball: eyeball, At: row.At}}
	}

	// The other sources have one round for both families: they speak for IPv4 only.
	applicable := map[string]bool{srcGlobalping: true}
	if family == 4 {
		applicable[srcOwnProbe], applicable[srcCheburchk], applicable[srcBsbord] = true, true, true
		applicable[srcTSPU] = cfg.country == countryreach.TSPUCountry
		if err := s.extSources(ctx, node.ID, results); err != nil {
			return nil, err
		}
		if applicable[srcTSPU] {
			if err := s.tspuSource(ctx, node.ID, results[srcTSPU]); err != nil {
				return nil, err
			}
		}
	}

	// Which sources count: on, with a round for this family, and (all of them, when none is fresh) with data.
	var fresh, withData []string
	for _, src := range reachSources {
		r := results[src.id]
		if !cfg.enabled[src.id] || !applicable[src.id] || r.at.IsZero() {
			continue
		}
		withData = append(withData, src.id)
		if now.Sub(r.at) <= cfg.staleAfter(src.id) {
			fresh = append(fresh, src.id)
		}
	}
	use := fresh
	if len(use) == 0 {
		use = withData
	}
	var sites []*nodecheckv1.Vantage
	var live []countryreach.Live
	var newest time.Time
	for _, id := range use {
		r := results[id]
		for _, v := range r.sites {
			if len(fresh) > 0 && now.Sub(time.Unix(v.AtUnix, 0)) > cfg.staleAfter(id) { // a site older than its source's window
				continue
			}
			sites = append(sites, v)
		}
		live = append(live, r.live...)
		newest = laterOf(newest, r.at)
	}
	if slices.Contains(use, srcOwnProbe) {
		placeProbePorts(results[srcOwnProbe].sites, ports.mainTCP(sites))
	}
	sortVantages(sites)
	if len(sites) > maxVantages {
		sites = sites[:maxVantages]
	}

	out := &nodecheckv1.GetTspuMatrixResponse{NodeId: node.ID, NodeName: reachText(node.Name, 200), Sites: sites}
	if len(sites) > 0 {
		out.UpdatedUnix = newest.Unix()
	}
	out.Summary = portSummaries(sites, ports, countryreach.Combine(live, nil).Confidence)
	for _, src := range reachSources {
		r := results[src.id]
		info := &nodecheckv1.SourceInfo{Id: src.id, Enabled: cfg.enabled[src.id], AddressShared: src.addressShared}
		if !r.at.IsZero() {
			info.LastRunUnix = r.at.Unix()
		}
		switch {
		case !cfg.enabled[src.id]:
			info.State = srcDisabled
		case !applicable[src.id]:
			info.State = srcNotForThis
		case r.at.IsZero():
			info.State = srcNeverRun
		case now.Sub(r.at) <= cfg.staleAfter(src.id):
			info.State = srcDone
		default:
			info.State = srcStale
		}
		out.Sources = append(out.Sources, info)
	}

	head := &nodecheckv1.CheckState{Check: "tspu_reach", Family: uint32(family), Trigger: "schedule", FinishedUnix: out.UpdatedUnix}
	switch {
	case !online:
		head.State = "node_offline"
	case len(withData) == 0 && family == 6 && node.IPv6Entry == "":
		head.State = "no_ipv6"
	case len(withData) == 0:
		head.State = "never_run"
	case len(sites) > 0 && !anyControl(sites):
		head.State, head.Error = "error", "control_failed"
	case len(fresh) == 0:
		head.State = "stale"
	case len(fresh) < enabledCount(cfg, applicable):
		head.State = "partial"
	default:
		head.State = "done"
	}
	out.Head = head
	return out, nil
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func enabledCount(cfg reachConfig, applicable map[string]bool) int {
	n := 0
	for _, src := range reachSources {
		if cfg.enabled[src.id] && applicable[src.id] {
			n++
		}
	}
	return n
}

func anyControl(sites []*nodecheckv1.Vantage) bool {
	return slices.ContainsFunc(sites, func(v *nodecheckv1.Vantage) bool { return v.ControlOk })
}

// ---------------------------------------------------------------------------------------------------
// Ports

// nodePorts is what the panel knows of the ports a node serves: the TCP ports of its last TCP port check with their role, and the
// UDP ports of its last UDP port check with the protocol (when the node runs one UDP protocol only; plain WireGuard is "wg", apart
// from AmneziaWG).
type nodePortSet struct {
	tcp     map[uint16]string
	udp     []uint16
	udpRole string
}

func (s *Service) nodePorts(ctx context.Context, nodeID string) (nodePortSet, error) {
	set := nodePortSet{tcp: map[uint16]string{}}
	tcp, err := s.st.TCPChecks(ctx, nodeID)
	if err != nil {
		return set, err
	}
	for _, c := range tcp {
		set.tcp[c.Port] = c.Role
	}
	udp, err := s.st.PortChecks(ctx, nodeID)
	if err != nil {
		return set, err
	}
	for _, c := range udp { // the row has the target's address: only the port is read
		if !slices.Contains(set.udp, c.Port) {
			set.udp = append(set.udp, c.Port)
		}
	}
	slices.Sort(set.udp)
	if len(set.udp) > 0 {
		inbounds, err := s.st.FleetInbounds(ctx, nodeID, true)
		if err != nil {
			return set, err
		}
		for _, in := range inbounds {
			if in.Protocol != "hysteria2" && in.Protocol != "awg" {
				continue
			}
			switch role := protocols.ShownAs(in.Protocol, []byte(in.Settings)); set.udpRole {
			case "", role:
				set.udpRole = role
			default:
				set.udpRole = "" // two UDP protocols on the node: no port can be told apart by the check's rows
				return set, nil
			}
		}
	}
	return set, nil
}

// mainTCP is the port the fleet summary reads: 443 when the node serves it, else the lowest TCP port.
func (p nodePortSet) mainTCP(sites []*nodecheckv1.Vantage) uint16 {
	all := tcpPortsOf(p, sites)
	if slices.Contains(all, 443) {
		return 443
	}
	if len(all) > 0 {
		return all[0]
	}
	return 0
}

// tcpPortsOf is every TCP port the node is known by: the port checks' and those a site reported on, ascending.
func tcpPortsOf(p nodePortSet, sites []*nodecheckv1.Vantage) []uint16 {
	seen := map[uint16]bool{}
	for port := range p.tcp {
		seen[port] = true
	}
	for _, v := range sites {
		for _, vp := range v.Ports {
			if vp.Proto == "tcp" && vp.Port > 0 && vp.Port < 65536 {
				seen[uint16(vp.Port)] = true
			}
		}
	}
	out := make([]uint16, 0, len(seen))
	for port := range seen {
		out = append(out, port)
	}
	slices.Sort(out)
	return out
}

// ---------------------------------------------------------------------------------------------------
// Sources

// gpDetail is what is read of a Globalping round (country_check.detail_json): the probes and what each saw. Nothing else is copied.
type gpDetail struct {
	Ports  []uint16  `json:"ports"`
	Probes []gpProbe `json:"probes"`
}

type gpProbe struct {
	Network string   `json:"network"`
	ASN     uint32   `json:"asn"`
	City    string   `json:"city"`
	Eyeball bool     `json:"eyeball"`
	Valid   bool     `json:"valid"`
	ICMPOK  bool     `json:"icmp_ok"`
	ICMPMs  uint32   `json:"icmp_ms"`
	TCP     []gpPort `json:"tcp"`
}

type gpPort struct {
	Port uint16 `json:"port"`
	OK   bool   `json:"ok"`
	MS   uint32 `json:"ms"`
}

// globalpingVantages: a probe is a site. A TCP port that connected is open with its time, one that did not is a timeout; a probe
// whose control failed is unusable on every port it was asked for; UDP is not something Globalping does. A probe from an eyeball
// network is shown as home: Globalping does not tell a home network from a mobile one. eyeball is whether any probe was.
func globalpingVantages(detail string, udp []uint16, at time.Time) (sites []*nodecheckv1.Vantage, eyeball bool) {
	var d gpDetail
	if json.Unmarshal([]byte(detail), &d) != nil {
		return nil, false
	}
	for _, p := range d.Probes {
		v := &nodecheckv1.Vantage{City: reachText(p.City, 80), Asn: p.ASN, Org: reachText(p.Network, 120), Kind: "dc",
			Source: srcGlobalping, ControlOk: p.Valid, AtUnix: at.Unix()}
		if p.Eyeball {
			v.Kind, eyeball = "home", true
		}
		if p.Valid {
			for _, t := range p.TCP {
				vp := &nodecheckv1.VantagePort{Port: uint32(t.Port), Proto: "tcp", State: stTimeout}
				if t.OK {
					vp.State, vp.RttMs = stOpen, t.MS
				}
				v.Ports = append(v.Ports, vp)
			}
		} else {
			for _, port := range d.Ports {
				v.Ports = append(v.Ports, &nodecheckv1.VantagePort{Port: uint32(port), Proto: "tcp", State: stUnusable, Detail: "control_failed"})
			}
		}
		for _, port := range udp {
			v.Ports = append(v.Ports, &nodecheckv1.VantagePort{Port: uint32(port), Proto: "udp", State: stUnsupported})
		}
		sites = append(sites, v)
	}
	return sites, eyeball
}

// extSources reads the newest row of every external source of the node: the own probes give sites, the others only their time.
func (s *Service) extSources(ctx context.Context, nodeID string, results map[string]*srcResult) error {
	rows, err := s.st.NodeExtChecks(ctx, nodeID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		id := ""
		for _, src := range reachSources {
			if slices.Contains(src.ext, row.Source) {
				id = src.id
			}
		}
		if id == "" { // the block lists and the kl!ck reports are not sources of this matrix
			continue
		}
		r := results[id]
		r.at = laterOf(r.at, row.At)
		live := countryreach.Live{Source: row.Source, Verdict: row.Verdict, At: row.At}
		if info, ok := countryreach.Info(row.Source); ok {
			live.Path, live.Eyeball = info.Path, info.Eyeball
		}
		if id == srcOwnProbe {
			r.sites = probeVantages(row.DetailJSON, row.At)
			live.Eyeball = slices.ContainsFunc(r.sites, func(v *nodecheckv1.Vantage) bool { return v.Kind == "home" || v.Kind == "mobile" })
		}
		r.live = append(r.live, live)
	}
	return nil
}

// probeVantages reads the own probes' points of a row (countryreach.ExtDetail). A point is one state for the node, not one per
// port, so the matrix places it on one port afterwards (placeProbePorts). The mapping of the states:
//
//	reach (TCP and TLS passed)          open, with the handshake time
//	dark, TCP connected (TLS cut)       dpi_cut, detail = why (tls_reset, tls_timeout, freeze)
//	dark, no TCP                        timeout, detail = why
//	whitelist                           timeout, detail = whitelist
//	uncertain, tcp_reset                refused
//	uncertain, any other                probe_unusable, detail = why (no_control, no_filter, ...)
func probeVantages(detail string, rowAt time.Time) []*nodecheckv1.Vantage {
	var d countryreach.ExtDetail
	if json.Unmarshal([]byte(detail), &d) != nil {
		return nil
	}
	var out []*nodecheckv1.Vantage
	for _, p := range d.Vantages {
		at := rowAt
		if p.At > 0 {
			at = time.Unix(p.At, 0)
		}
		v := &nodecheckv1.Vantage{City: reachText(p.Region, 80), Asn: asnNumber(p.ASN), Org: reachText(p.Network, 120), Kind: p.Kind, Source: srcOwnProbe,
			ControlOk: !(p.State == countryreach.VantageStateUncertain && p.Why == "no_control"), AtUnix: at.Unix()}
		switch v.Kind {
		case "home", "mobile", "dc":
		default:
			v.Kind = "unknown"
		}
		vp := &nodecheckv1.VantagePort{Port: uint32(p.Port), Proto: "tcp", RttMs: p.MS, Detail: reachText(p.Why, 40)}
		switch {
		case p.State == countryreach.VantageStateReach:
			vp.State, vp.Detail = stOpen, ""
		case p.State == countryreach.VantageStateDark && p.TCPOK:
			vp.State = stDPICut
		case p.State == countryreach.VantageStateDark:
			vp.State, vp.RttMs = stTimeout, 0
		case p.State == countryreach.VantageStateWhitelist:
			vp.State, vp.Detail, vp.RttMs = stTimeout, countryreach.VantageStateWhitelist, 0
		case p.State == countryreach.VantageStateUncertain && p.Why == "tcp_reset":
			vp.State, vp.RttMs = stRefused, 0
		default:
			vp.State, vp.RttMs = stUnusable, 0
		}
		v.Ports = []*nodecheckv1.VantagePort{vp}
		out = append(out, v)
	}
	return out
}

// placeProbePorts gives a point of an own probe the port it has no word of: the main port of the node.
func placeProbePorts(sites []*nodecheckv1.Vantage, main uint16) {
	for _, v := range sites {
		for _, vp := range v.Ports {
			if vp.Port == 0 {
				vp.Port = uint32(main)
			}
		}
		v.Ports = slices.DeleteFunc(v.Ports, func(vp *nodecheckv1.VantagePort) bool { return vp.Port == 0 })
	}
}

// tspuSource reads the newest row of every probe node that looked at this node (country_tspu_check; the vantage is the probe node).
// A port that was blocked is a dpi_cut: the SYN died at the TSPU (the plan's decision, one line here).
func (s *Service) tspuSource(ctx context.Context, nodeID string, r *srcResult) error {
	rows, err := s.st.RecentTSPUChecks(ctx, nodeID)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	probes, err := s.st.Nodes(ctx, true)
	if err != nil {
		return err
	}
	for _, row := range rows {
		r.at = laterOf(r.at, row.At)
		v := &nodecheckv1.Vantage{Kind: "dc", Source: srcTSPU, ControlOk: row.ControlOK, AtUnix: row.At.Unix()}
		if i := slices.IndexFunc(probes, func(n store.NodeRow) bool { return n.ID == row.Vantage }); i >= 0 {
			v.City, v.Org = reachText(probes[i].Location, 80), reachText(probes[i].Name, 120)
		}
		ports := countryreach.ParseTSPUDetail(row.DetailJSON)
		for _, p := range ports {
			v.Ports = append(v.Ports, tspuPort(p, row))
		}
		r.sites = append(r.sites, v)
		r.live = append(r.live, countryreach.Live{Source: countryreach.SourceTSPU, Verdict: countryreach.TSPUVerdict(row.Verdict, ports), At: row.At})
	}
	return nil
}

// tspuPort maps what the probe node saw on one TCP port: open, refused, timeout, and blocked = dpi_cut. A run whose control did not
// open leaves every port unusable.
func tspuPort(p countryreach.TSPUPort, row store.TSPUCheck) *nodecheckv1.VantagePort {
	vp := &nodecheckv1.VantagePort{Port: uint32(p.Port), Proto: "tcp"}
	switch {
	case !row.ControlOK:
		vp.State, vp.Detail = stUnusable, "control_failed"
	case p.Verdict == "open":
		vp.State = stOpen
	case p.Verdict == "refused":
		vp.State = stRefused
	case p.Verdict == "blocked":
		vp.State, vp.Detail = stDPICut, "syn_dropped"
		if row.DPIHop > 0 {
			vp.Detail += "_hop_" + strconv.Itoa(row.DPIHop)
		}
	default:
		vp.State = stTimeout
	}
	return vp
}

// ---------------------------------------------------------------------------------------------------
// The summary

// sortVantages puts the sites of people's networks first, then by source and place, so that the cut at maxVantages keeps what says
// most.
func sortVantages(sites []*nodecheckv1.Vantage) {
	rank := func(v *nodecheckv1.Vantage) int {
		switch v.Kind {
		case "home", "mobile":
			return 0
		case "dc":
			return 2
		}
		return 1
	}
	order := []string{srcGlobalping, srcTSPU, srcOwnProbe}
	slices.SortStableFunc(sites, func(a, b *nodecheckv1.Vantage) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(slices.Index(order, a.Source), slices.Index(order, b.Source)),
			strings.Compare(a.City, b.City), strings.Compare(a.Org, b.Org))
	})
}

// portSummaries counts the sites by port. M (answered) is the sites with a working control that gave an answer; the states
// probe_unusable, unsupported and not_tested are left out of it. UDP has no probe source: its row says so and counts nothing.
// confidence is the node's current one (countryreach.Combine) unless every site that answered is a data centre.
func portSummaries(sites []*nodecheckv1.Vantage, ports nodePortSet, confidence string) []*nodecheckv1.PortSummary {
	var out []*nodecheckv1.PortSummary
	for _, port := range tcpPortsOf(ports, sites) {
		sum := &nodecheckv1.PortSummary{Port: uint32(port), Proto: "tcp", Role: ports.tcp[port]}
		var dcOnly = true
		for _, v := range sites {
			for _, vp := range v.Ports {
				if vp.Proto != "tcp" || vp.Port != uint32(port) {
					continue
				}
				sum.Total++
				if !v.ControlOk {
					continue
				}
				switch vp.State {
				case stOpen:
					sum.Open++
				case stDPICut:
					sum.DpiCut++
				case stRefused:
					sum.Refused++
				case stTimeout:
					sum.Timeout++
				default:
					continue
				}
				sum.Answered++
				dcOnly = dcOnly && v.Kind == "dc"
			}
		}
		switch {
		case sum.Answered == 0:
			sum.Verdict, sum.Confidence = "unknown", "uncertain"
		default:
			sum.Pct = (sum.Open*100 + sum.Answered/2) / sum.Answered
			switch {
			case sum.Pct >= 80:
				sum.Verdict = "ok"
			case sum.Pct >= 50:
				sum.Verdict = "partial"
			default:
				sum.Verdict = "bad"
			}
			sum.Confidence = cmp.Or(confidence, "uncertain")
			if dcOnly {
				sum.Confidence = "dc_only"
			}
		}
		out = append(out, sum)
	}
	for _, port := range ports.udp {
		out = append(out, &nodecheckv1.PortSummary{Port: uint32(port), Proto: "udp", Role: ports.udpRole, Total: uint32(len(sites)),
			Verdict: "unknown", Confidence: "uncertain", Note: "no_udp_probe_sources"})
	}
	return out
}
