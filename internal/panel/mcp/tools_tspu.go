//go:build !js

package mcp

import (
	"errors"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
	"github.com/mistgate/mistgate/internal/logscrub"
)

// The reach checks of the node checks: how the ports of a node look from Russia, the latency and loss to it, and one row per node
// for the whole fleet. They read what the panel already stored; nothing is measured by a call, and no answer has an address (the
// sources' own documents hold the addresses of their targets and are copied field by field in the panel).

// reachClean and reachName are clean and nm with the addresses taken out first: the panel already leaves none in these answers, and this
// is the second wall (spec: the node address never reaches an MCP result).
func reachClean(s string, max int) string { return clean(logscrub.Addrs(s), max) }
func reachName(s string) string           { return reachClean(s, maxName) }

func tspuTools() []toolDef {
	return []toolDef{
		readTool("node_tspu_matrix", ProfileReadonly, procs(adminv1connect.NodeServiceListNodesProcedure, nodecheckv1connect.NodeCheckServiceGetTspuMatrixProcedure),
			"How the ports of a node look from the country the panel looks from (Russia unless the owner changed it), from the newest round of each source: Globalping, the TSPU probe, the own probes, cheburcheck. "+
				"ports: per port and protocol how many sites see it (open of answered, pct), the sites cut after the handshake (dpi_cut), refused and silent (timeout), a verdict ok (80 % or more) / partial (50 to 79) / bad / unknown, and the confidence (eyeball = people's networks, dc_only = data centres only, uncertain). "+
				"UDP ports (Hysteria2, AmneziaWG) are always unknown/uncertain: no source can probe UDP from Russia. "+
				"sites: at most 30, each with city, network, kind (home, mobile, dc, unknown), source, control_ok and per port a state (open, dpi_cut, refused, timeout, probe_unusable = the site's control failed so it is not counted, unsupported) with the round trip in ms (0 = unknown). "+
				"sources: whether each source is on, whether it is given the node's address (address_shared: Globalping and cheburcheck are), when it last ran for this node and its state (done, stale, never_run, disabled, unsupported). "+
				"state is the whole check: done, partial (some source is late), stale, never_run, node_offline (the last result is shown with its age), no_ipv6 or error (control_failed). "+
				"For a node in that country the answer also has outbound: what its own TSPU probe sees of the rest of the fleet (target, port, verdict open/blocked/refused/timeout, the hop where the TSPU sits). "+
				"family 4 (default) or 6; only Globalping has IPv6 rounds. Node names only, never addresses.",
			func(c *call, in tspuArg) (any, error) { return c.tspuMatrix(in) }),

		readTool("node_latency_map", ProfileReadonly, procs(adminv1connect.NodeServiceListNodesProcedure, nodecheckv1connect.NodeCheckServiceGetLatencyMapProcedure),
			"The round trip time and the loss to a node, by group of country: ru, neighbors (BY UA MD KZ KG TJ TM UZ AM AZ GE TR MN), europe and world, from points the panel already has: Globalping probes and own probes in Russia, and the other nodes of the fleet (path probes to this node, UDP loss from them). "+
				"Per group: points, rtt_min_ms / rtt_avg_ms / rtt_max_ms, loss_pct, lossy_points (loss over 2 % or a round trip over twice the group's median), the worst point and the points. A group with no_points true has no measurement: it is not a clean one. "+
				"hours is the window (1 to 720, default 24); state is done, partial (some group has no point), stale (the newest point is over 24 h old), never_run or node_offline. "+
				"Nothing is measured by this call; the fleet's path probes run on demand, so groups outside Russia are often empty. Node names only, never addresses.",
			func(c *call, in latencyArg) (any, error) { return c.latencyMap(in) }),

		readTool("fleet_checks_summary", ProfileReadonly, procs(nodecheckv1connect.NodeCheckServiceGetFleetChecksProcedure),
			"One row per active node, to see which node differs from the rest: the declared country and the country the databases agree on (geo_votes of geo_answered, v4_v6_split), the service flags, "+
				"the sites it reaches (geo_sites and ru_sites: available of answered), how many sites see its main port from Russia (tspu_open of tspu_answered, tspu_verdict, dpi_cuts), the worst loss group of the last 24 h, and the state of every check with the time it finished. "+
				"A check that was never run, or is not built yet, says never_run. speed_down_mbit_s, speed_up_mbit_s, speed_ping_ms, speed_at_unix and speed_target (a node name) are the last good speed run to the fleet's node in Russia; the node_speed tool has the history. Node names only, never addresses.",
			func(c *call, _ noArgs) (any, error) { return c.fleetChecks() }),
	}
}

type tspuArg struct {
	Node   string `json:"node" jsonschema:"node id or its exact name"`
	Family int    `json:"family,omitempty" jsonschema:"4 (default) or 6"`
}

type latencyArg struct {
	Node  string `json:"node" jsonschema:"node id or its exact name"`
	Hours int    `json:"hours,omitempty" jsonschema:"window in hours back from now, 1 to 720; empty = 24"`
}

// reachStateV is the common head of a check.
type reachStateV struct {
	Check        string `json:"check"`
	Family       uint32 `json:"family,omitempty"`
	State        string `json:"state"`
	Error        string `json:"error,omitempty"`
	FinishedUnix int64  `json:"finished_unix,omitempty"`
}

func reachStateView(s *nodecheckv1.CheckState) reachStateV {
	return reachStateV{Check: reachClean(s.GetCheck(), 20), Family: s.GetFamily(), State: reachClean(s.GetState(), 20), Error: reachClean(s.GetError(), 20), FinishedUnix: s.GetFinishedUnix()}
}

// ---------------------------------------------------------------------------------------------------------------------
// node_tspu_matrix

type reachPortV struct {
	Port       uint32 `json:"port"`
	Proto      string `json:"proto"`
	Role       string `json:"role,omitempty"`
	Open       uint32 `json:"open"`
	Answered   uint32 `json:"answered"`
	Total      uint32 `json:"total"`
	Pct        uint32 `json:"pct,omitempty"`
	DPICut     uint32 `json:"dpi_cut"`
	Refused    uint32 `json:"refused"`
	Timeout    uint32 `json:"timeout"`
	Verdict    string `json:"verdict"`
	Confidence string `json:"confidence"`
	Note       string `json:"note,omitempty"`
}

type reachSitePortV struct {
	Port   uint32 `json:"port"`
	Proto  string `json:"proto"`
	State  string `json:"state"`
	RttMS  uint32 `json:"rtt_ms,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type reachSiteV struct {
	City      string           `json:"city,omitempty"`
	Region    string           `json:"region,omitempty"`
	ASN       uint32           `json:"asn,omitempty"`
	Org       string           `json:"network,omitempty"`
	Kind      string           `json:"kind"`
	Source    string           `json:"source"`
	ControlOK bool             `json:"control_ok"`
	AtUnix    int64            `json:"at_unix,omitempty"`
	Ports     []reachSitePortV `json:"ports"`
}

type reachSourceV struct {
	ID            string `json:"id"`
	Enabled       bool   `json:"enabled"`
	AddressShared bool   `json:"address_shared"`
	LastRunUnix   int64  `json:"last_run_unix,omitempty"`
	State         string `json:"state"`
}

type reachDPITargetV struct {
	Node    string `json:"node"`
	Port    uint32 `json:"port"`
	Proto   string `json:"proto"`
	Verdict string `json:"verdict"`
	DPIHop  uint32 `json:"dpi_hop,omitempty"`
	Note    string `json:"note,omitempty"`
}

type reachOutboundV struct {
	State            string            `json:"state"`
	Error            string            `json:"error,omitempty"`
	FinishedUnix     int64             `json:"finished_unix,omitempty"`
	ReferenceBlocked string            `json:"reference_blocked,omitempty"`
	ReferenceOpen    string            `json:"reference_open,omitempty"`
	Targets          []reachDPITargetV `json:"targets"`
}

// TspuMatrixV is the node_tspu_matrix result.
type TspuMatrixV struct {
	Node        string          `json:"node"`
	NodeID      string          `json:"node_id"`
	Family      uint32          `json:"family"`
	State       string          `json:"state"`
	Error       string          `json:"error,omitempty"`
	UpdatedUnix int64           `json:"updated_unix,omitempty"`
	Ports       []reachPortV    `json:"ports"`
	Sites       []reachSiteV    `json:"sites"`
	Sources     []reachSourceV  `json:"sources"`
	Outbound    *reachOutboundV `json:"outbound,omitempty"`
	Truncated   bool            `json:"truncated,omitempty"`
}

func (v *TspuMatrixV) shrink() bool {
	v.Truncated = true
	if v.Outbound != nil && cut(&v.Outbound.Targets) {
		return true
	}
	return cut(&v.Sites)
}

func (c *call) tspuMatrix(in tspuArg) (any, error) {
	if in.Family != 0 && in.Family != 4 && in.Family != 6 {
		return nil, errors.New("family must be 4 or 6")
	}
	id, _, err := c.nodeRef(in.Node)
	if err != nil {
		return nil, err
	}
	r, err := c.cl.NodeCheck.GetTspuMatrix(c.ctx, connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: id, Family: uint32(in.Family)}))
	if err != nil {
		return nil, apiError(err)
	}
	return tspuMatrixView(r.Msg), nil
}

func tspuMatrixView(m *nodecheckv1.GetTspuMatrixResponse) *TspuMatrixV {
	v := &TspuMatrixV{Node: reachName(m.GetNodeName()), NodeID: reachClean(m.GetNodeId(), 80), Family: m.GetHead().GetFamily(), State: reachClean(m.GetHead().GetState(), 20),
		Error: reachClean(m.GetHead().GetError(), 20), UpdatedUnix: m.GetUpdatedUnix(), Ports: []reachPortV{}, Sites: []reachSiteV{}, Sources: []reachSourceV{}}
	for _, p := range m.GetSummary() {
		v.Ports = append(v.Ports, reachPortV{Port: p.GetPort(), Proto: reachClean(p.GetProto(), 8), Role: reachClean(p.GetRole(), 20), Open: p.GetOpen(), Answered: p.GetAnswered(),
			Total: p.GetTotal(), Pct: p.GetPct(), DPICut: p.GetDpiCut(), Refused: p.GetRefused(), Timeout: p.GetTimeout(), Verdict: reachClean(p.GetVerdict(), 12),
			Confidence: reachClean(p.GetConfidence(), 12), Note: reachClean(p.GetNote(), 40)})
	}
	for _, s := range m.GetSites() {
		sv := reachSiteV{City: reachClean(s.GetCity(), 80), Region: reachClean(s.GetRegion(), 40), ASN: s.GetAsn(), Org: reachClean(s.GetOrg(), 120), Kind: reachClean(s.GetKind(), 12),
			Source: reachClean(s.GetSource(), 16), ControlOK: s.GetControlOk(), AtUnix: s.GetAtUnix(), Ports: []reachSitePortV{}}
		for _, p := range s.GetPorts() {
			sv.Ports = append(sv.Ports, reachSitePortV{Port: p.GetPort(), Proto: reachClean(p.GetProto(), 8), State: reachClean(p.GetState(), 20), RttMS: p.GetRttMs(), Detail: reachClean(p.GetDetail(), 60)})
		}
		v.Sites = append(v.Sites, sv)
	}
	for _, s := range m.GetSources() {
		v.Sources = append(v.Sources, reachSourceV{ID: reachClean(s.GetId(), 20), Enabled: s.GetEnabled(), AddressShared: s.GetAddressShared(), LastRunUnix: s.GetLastRunUnix(), State: reachClean(s.GetState(), 20)})
	}
	if o := m.GetOutbound(); o != nil {
		ov := &reachOutboundV{State: reachClean(o.GetHead().GetState(), 20), Error: reachClean(o.GetHead().GetError(), 20), FinishedUnix: o.GetHead().GetFinishedUnix(),
			ReferenceBlocked: reachClean(o.GetReferenceBlocked(), 20), ReferenceOpen: reachClean(o.GetReferenceOpen(), 20), Targets: []reachDPITargetV{}}
		for _, t := range o.GetTargets() {
			ov.Targets = append(ov.Targets, reachDPITargetV{Node: reachName(t.GetNodeName()), Port: t.GetPort(), Proto: reachClean(t.GetProto(), 8), Verdict: reachClean(t.GetVerdict(), 12),
				DPIHop: t.GetDpiHop(), Note: reachClean(t.GetNote(), 60)})
		}
		v.Outbound = ov
	}
	return v
}

// ---------------------------------------------------------------------------------------------------------------------
// node_latency_map

type reachLatencyPointV struct {
	Name    string  `json:"name"`
	Country string  `json:"country,omitempty"`
	Kind    string  `json:"kind"`
	Metric  string  `json:"metric"`
	RttMS   uint32  `json:"rtt_ms,omitempty"`
	LossPct float32 `json:"loss_pct"`
	Samples uint32  `json:"samples"`
}

type reachLatencyGroupV struct {
	ID          string               `json:"id"`
	Points      uint32               `json:"points"`
	NoPoints    bool                 `json:"no_points,omitempty"`
	RttMinMS    uint32               `json:"rtt_min_ms,omitempty"`
	RttAvgMS    uint32               `json:"rtt_avg_ms,omitempty"`
	RttMaxMS    uint32               `json:"rtt_max_ms,omitempty"`
	LossPct     float32              `json:"loss_pct"`
	LossyPoints uint32               `json:"lossy_points"`
	Worst       *reachLatencyPointV  `json:"worst,omitempty"`
	Items       []reachLatencyPointV `json:"items"`
}

// LatencyMapV is the node_latency_map result.
type LatencyMapV struct {
	Node         string               `json:"node"`
	NodeID       string               `json:"node_id"`
	State        string               `json:"state"`
	FinishedUnix int64                `json:"finished_unix,omitempty"`
	WindowHours  uint32               `json:"window_hours"`
	Groups       []reachLatencyGroupV `json:"groups"`
	Truncated    bool                 `json:"truncated,omitempty"`
}

func (v *LatencyMapV) shrink() bool {
	v.Truncated = true
	for i := range v.Groups {
		if cut(&v.Groups[i].Items) {
			return true
		}
	}
	return false
}

func (c *call) latencyMap(in latencyArg) (any, error) {
	id, _, err := c.nodeRef(in.Node)
	if err != nil {
		return nil, err
	}
	r, err := c.cl.NodeCheck.GetLatencyMap(c.ctx, connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: id, Hours: hostHours(in.Hours)}))
	if err != nil {
		return nil, apiError(err)
	}
	m := r.Msg
	v := &LatencyMapV{Node: reachName(m.GetNodeName()), NodeID: reachClean(m.GetNodeId(), 80), State: reachClean(m.GetHead().GetState(), 20), FinishedUnix: m.GetHead().GetFinishedUnix(),
		WindowHours: m.GetWindowHours(), Groups: []reachLatencyGroupV{}}
	point := func(p *nodecheckv1.LatencyPoint) reachLatencyPointV {
		return reachLatencyPointV{Name: reachName(p.GetName()), Country: reachClean(p.GetCountry(), 2), Kind: reachClean(p.GetKind(), 20), Metric: reachClean(p.GetMetric(), 12), RttMS: p.GetRttMs(),
			LossPct: p.GetLossPct(), Samples: p.GetSamples()}
	}
	for _, g := range m.GetGroups() {
		gv := reachLatencyGroupV{ID: reachClean(g.GetId(), 12), Points: g.GetPoints(), NoPoints: g.GetNoPoints(), RttMinMS: g.GetRttMinMs(), RttAvgMS: g.GetRttAvgMs(), RttMaxMS: g.GetRttMaxMs(),
			LossPct: g.GetLossPct(), LossyPoints: g.GetLossyPoints(), Items: []reachLatencyPointV{}}
		if g.GetWorst() != nil {
			w := point(g.GetWorst())
			gv.Worst = &w
		}
		for _, p := range g.GetItems() {
			gv.Items = append(gv.Items, point(p))
		}
		v.Groups = append(v.Groups, gv)
	}
	return v, nil
}

// ---------------------------------------------------------------------------------------------------------------------
// fleet_checks_summary

type reachFlagV struct {
	ID    string `json:"id"`
	Value string `json:"value,omitempty"`
	Good  string `json:"good,omitempty"`
}

type reachFleetRowV struct {
	Node              string        `json:"node"`
	NodeID            string        `json:"node_id"`
	DeclaredCountry   string        `json:"declared_country,omitempty"`
	ConsensusCountry  string        `json:"consensus_country,omitempty"`
	GeoVotes          uint32        `json:"geo_votes"`
	GeoAnswered       uint32        `json:"geo_answered"`
	V4V6Split         uint32        `json:"v4_v6_split"`
	Flags             []reachFlagV  `json:"flags"`
	GeoSitesAvailable uint32        `json:"geo_sites_available"`
	GeoSitesAnswered  uint32        `json:"geo_sites_answered"`
	RuSitesAvailable  uint32        `json:"ru_sites_available"`
	RuSitesAnswered   uint32        `json:"ru_sites_answered"`
	TspuOpen          uint32        `json:"tspu_open"`
	TspuAnswered      uint32        `json:"tspu_answered"`
	TspuVerdict       string        `json:"tspu_verdict,omitempty"`
	DPICuts           uint32        `json:"dpi_cuts"`
	WorstLossGroup    string        `json:"worst_loss_group,omitempty"`
	WorstLossPct      float32       `json:"worst_loss_pct,omitempty"`
	SpeedDownMbitS    float64       `json:"speed_down_mbit_s,omitempty"`
	SpeedUpMbitS      float64       `json:"speed_up_mbit_s,omitempty"`
	SpeedPingMS       float64       `json:"speed_ping_ms,omitempty"`
	SpeedAtUnix       int64         `json:"speed_at_unix,omitempty"`
	SpeedTarget       string        `json:"speed_target,omitempty"`
	States            []reachStateV `json:"states"`
}

// FleetChecksV is the fleet_checks_summary result.
type FleetChecksV struct {
	Rows      []reachFleetRowV `json:"rows"`
	Truncated bool             `json:"truncated,omitempty"`
}

func (v *FleetChecksV) shrink() bool {
	v.Truncated = true
	return cut(&v.Rows)
}

func (c *call) fleetChecks() (any, error) {
	r, err := c.cl.NodeCheck.GetFleetChecks(c.ctx, connect.NewRequest(&nodecheckv1.GetFleetChecksRequest{}))
	if err != nil {
		return nil, apiError(err)
	}
	v := &FleetChecksV{Rows: []reachFleetRowV{}}
	for _, row := range r.Msg.GetRows() {
		rv := reachFleetRowV{Node: reachName(row.GetNodeName()), NodeID: reachClean(row.GetNodeId(), 80), DeclaredCountry: reachClean(row.GetDeclaredCountry(), 2),
			ConsensusCountry: reachClean(row.GetConsensusCountry(), 2), GeoVotes: row.GetGeoVotes(), GeoAnswered: row.GetGeoAnswered(), V4V6Split: row.GetV4V6Split(),
			Flags: []reachFlagV{}, GeoSitesAvailable: row.GetGeoSitesAvailable(), GeoSitesAnswered: row.GetGeoSitesAnswered(), RuSitesAvailable: row.GetRuSitesAvailable(),
			RuSitesAnswered: row.GetRuSitesAnswered(), TspuOpen: row.GetTspuOpen(), TspuAnswered: row.GetTspuAnswered(), TspuVerdict: reachClean(row.GetTspuVerdict(), 12),
			DPICuts: row.GetDpiCuts(), WorstLossGroup: reachClean(row.GetWorstLossGroup(), 12), WorstLossPct: row.GetWorstLossPct(), States: []reachStateV{},
			SpeedDownMbitS: tenth(row.GetSpeedDownMbitS()), SpeedUpMbitS: tenth(row.GetSpeedUpMbitS()), SpeedPingMS: tenth(row.GetSpeedPingMs()),
			SpeedAtUnix: row.GetSpeedAtUnix(), SpeedTarget: reachName(row.GetSpeedTarget())}
		for _, f := range row.GetFlags() {
			rv.Flags = append(rv.Flags, reachFlagV{ID: reachClean(f.GetId(), 32), Value: reachClean(f.GetValue(), 16), Good: reachClean(f.GetGood(), 8)})
		}
		for _, s := range row.GetStates() {
			rv.States = append(rv.States, reachStateView(s))
		}
		v.Rows = append(v.Rows, rv)
	}
	return v, nil
}
