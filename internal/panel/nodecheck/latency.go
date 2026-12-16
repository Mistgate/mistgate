//go:build !js

package nodecheck

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	defaultLatencyHours = 24
	maxLatencyHours     = 720
	// latencyStale: the newest point older than this makes the map stale (spec 6.3).
	latencyStale = 24 * time.Hour
	// lossyPct and lossyRTTFactor: a point is lossy above 2 % loss, or with an RTT over twice its group's median (spec 6.1).
	lossyPct       = 2.0
	lossyRTTFactor = 2
	// latencyMaxRounds bounds the Globalping rounds read for a window: the source keeps a week, 1000 rounds are ten days at the
	// shortest interval.
	latencyMaxRounds  = 1000
	latencyMaxItems   = 20  // points listed per group
	latencyPathProbes = 500 // path probes read for a window
)

// GetLatencyMap is spec 6: the round trip time and the loss to the node, by group of country, from the data the panel already has.
// A point is one place that measured the node: a Globalping probe, an own probe, another node of the fleet (path probes to it and
// the UDP loss from it). A group with no point says so; it is never "no loss".
func (s *Service) GetLatencyMap(ctx context.Context, req *connect.Request[nodecheckv1.GetLatencyMapRequest]) (*connect.Response[nodecheckv1.GetLatencyMapResponse], error) {
	family, err := reachFamily(req.Msg.GetFamily())
	if err != nil {
		return nil, err
	}
	hours := int(req.Msg.GetHours())
	switch {
	case hours == 0:
		hours = defaultLatencyHours
	case hours > maxLatencyHours:
		hours = maxLatencyHours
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
	now := s.now()
	since := now.Add(-time.Duration(hours) * time.Hour)
	points, err := s.latencyPoints(ctx, node.ID, family, cfg, since)
	if err != nil {
		return nil, s.readFailed(ctx, "read the latency points", err)
	}

	out := &nodecheckv1.GetLatencyMapResponse{NodeId: node.ID, NodeName: reachText(node.Name, 200), WindowHours: uint32(hours)}
	var newest time.Time
	byGroup := map[string][]latPoint{}
	for _, p := range points {
		byGroup[p.group] = append(byGroup[p.group], p)
		newest = laterOf(newest, p.at)
	}
	empty := 0
	for _, g := range latencyGroups {
		lg := latencyGroup(g, byGroup[g])
		if lg.NoPoints {
			empty++
		}
		out.Groups = append(out.Groups, lg)
	}
	head := &nodecheckv1.CheckState{Check: "ping_map", Family: uint32(family), Trigger: "schedule"}
	if !newest.IsZero() {
		head.FinishedUnix = newest.Unix()
	}
	switch {
	case !online:
		head.State = "node_offline"
	case len(points) == 0:
		head.State = "never_run"
	case now.Sub(newest) > latencyStale:
		head.State = "stale"
	case empty > 0: // a group without a point is the normal state of a young or small fleet
		head.State = "partial"
	default:
		head.State = "done"
	}
	out.Head = head
	return connect.NewResponse(out), nil
}

// latPoint is a point with the group it belongs to and the time of its newest sample.
type latPoint struct {
	*nodecheckv1.LatencyPoint
	group string
	at    time.Time
}

// latencyAcc adds up the samples of one place.
type latencyAcc struct {
	name, country, kind, metric string
	rttSum, rttN, fails, total  uint32
	at                          time.Time
}

func (a *latencyAcc) point() latPoint {
	p := &nodecheckv1.LatencyPoint{Name: a.name, Country: a.country, Kind: a.kind, Metric: a.metric, Samples: a.total}
	if a.rttN > 0 {
		p.RttMs = a.rttSum / a.rttN
	}
	if a.total > 0 {
		p.LossPct = float32(a.fails) * 100 / float32(a.total)
	}
	return latPoint{LatencyPoint: p, group: countryGroup(a.country), at: a.at}
}

func (s *Service) latencyPoints(ctx context.Context, nodeID string, family int, cfg reachConfig, since time.Time) ([]latPoint, error) {
	var out []latPoint

	// Globalping: every probe of the rounds of the window, TCP when the node has TCP ports, else ICMP.
	if cfg.enabled[srcGlobalping] {
		rounds, err := s.st.NodeCountryChecks(ctx, nodeID, cfg.country, family, since, latencyMaxRounds)
		if err != nil {
			return nil, err
		}
		accs := map[string]*latencyAcc{}
		for _, round := range rounds {
			var d gpDetail
			if json.Unmarshal([]byte(round.Detail), &d) != nil {
				continue
			}
			for _, p := range d.Probes {
				if !p.Valid {
					continue
				}
				key := p.Network + "\x00" + p.City
				a := accs[key]
				if a == nil {
					name := reachText(p.Network, 120)
					if city := reachText(p.City, 80); city != "" {
						name += " · " + city
					}
					a = &latencyAcc{name: name, country: cfg.country, kind: srcGlobalping, metric: "tcp_rtt"}
					accs[key] = a
				}
				a.at = laterOf(a.at, round.At)
				if len(p.TCP) == 0 {
					a.metric = "icmp_rtt"
					a.addSample(p.ICMPOK, p.ICMPMs)
					continue
				}
				for _, t := range p.TCP {
					a.addSample(t.OK, t.MS)
				}
			}
		}
		for _, a := range accs {
			out = append(out, a.point())
		}
	}

	if family == 4 {
		// Own probes: one point per probe, from the newest row (the row keeps each probe's latest point).
		if cfg.enabled[srcOwnProbe] {
			rows, err := s.st.NodeExtChecks(ctx, nodeID)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				if row.Source == countryreach.SourceProbes {
					out = append(out, ownProbePoints(row.DetailJSON, row.At, since, cfg.country)...)
				}
			}
		}
		// UDP loss from the other nodes of the fleet: the paths that lost packets to this node.
		losses, err := s.st.UDPPathLosses(ctx, since)
		if err != nil {
			return nil, err
		}
		for _, l := range losses {
			if l.TargetID != nodeID || l.SenderID == nodeID || l.Sent == 0 {
				continue
			}
			out = append(out, latPoint{group: countryGroup(l.SenderCountry), at: l.CheckedAt, LatencyPoint: &nodecheckv1.LatencyPoint{
				Name: reachText(l.SenderName, 200), Country: strings.ToUpper(l.SenderCountry), Kind: "fleet-node", Metric: "udp_loss",
				LossPct: float32(l.Sent-min(l.Got, l.Sent)) * 100 / float32(l.Sent), Samples: l.Sent}})
		}
	}

	// TCP and TLS path probes from the other nodes of the fleet to this one.
	fleetPoints, err := s.pathProbePoints(ctx, nodeID, family, since)
	if err != nil {
		return nil, err
	}
	out = append(out, fleetPoints...)
	return slices.DeleteFunc(out, func(p latPoint) bool { return p.group == "" }), nil
}

func (a *latencyAcc) addSample(ok bool, ms uint32) {
	a.total++
	switch {
	case !ok:
		a.fails++
	case ms > 0:
		a.rttSum += ms
		a.rttN++
	}
}

// ownProbePoints reads the own probes' points of a row that are not older than the window: the handshake time, and a loss of 100 %
// for a probe whose connection timed out or was cut. A point that says nothing (uncertain, no control) is left out.
func ownProbePoints(detail string, rowAt, since time.Time, country string) []latPoint {
	var d countryreach.ExtDetail
	if json.Unmarshal([]byte(detail), &d) != nil {
		return nil
	}
	var out []latPoint
	for _, v := range d.Vantages {
		at := rowAt
		if v.At > 0 {
			at = time.Unix(v.At, 0)
		}
		if at.Before(since) || v.State != countryreach.VantageStateReach && v.State != countryreach.VantageStateDark {
			continue
		}
		kind := "ownprobe"
		if v.Kind == "home" || v.Kind == "mobile" || v.Kind == "dc" {
			kind += "-" + v.Kind
		}
		name := reachText(v.ProbeName, 120)
		if name == "" {
			name = reachText(v.Network, 120)
		}
		p := &nodecheckv1.LatencyPoint{Name: name, Country: country, Kind: kind, Metric: "tcp_rtt", RttMs: v.MS, Samples: 1}
		if v.State == countryreach.VantageStateDark {
			p.LossPct = 100
		}
		out = append(out, latPoint{LatencyPoint: p, group: countryGroup(country), at: at})
	}
	return out
}

// pathProbeStored is the stored JSON of a path probe (fleet.pathProbeResult): only the family and the ports are read.
type pathProbeStored struct {
	Family string `json:"family"`
	Ports  []struct {
		Verdict string `json:"verdict"`
		MS      uint32 `json:"ms"`
	} `json:"ports"`
}

// pathProbePoints: the TCP and TLS probes other nodes ran to this one. A port that timed out is a loss; any other verdict with a
// time is a round trip. The group of a point is the country of the sender.
func (s *Service) pathProbePoints(ctx context.Context, nodeID string, family int, since time.Time) ([]latPoint, error) {
	probes, err := s.st.PathProbes(ctx, since, nodeID, latencyPathProbes)
	if err != nil {
		return nil, err
	}
	nodes, err := s.st.Nodes(ctx, true)
	if err != nil {
		return nil, err
	}
	accs := map[string]*latencyAcc{}
	for _, pr := range probes {
		if pr.ToID != nodeID || pr.FromID == nodeID || pr.Kind != "tcp" && pr.Kind != "tls" {
			continue
		}
		var res pathProbeStored
		if json.Unmarshal([]byte(pr.ResultJSON), &res) != nil || (res.Family == "6") != (family == 6) {
			continue
		}
		i := slices.IndexFunc(nodes, func(n store.NodeRow) bool { return n.ID == pr.FromID })
		if i < 0 {
			continue
		}
		a := accs[pr.FromID]
		if a == nil {
			a = &latencyAcc{name: reachText(nodes[i].Name, 200), country: strings.ToUpper(nodes[i].CountryCode), kind: "fleet-node", metric: "tcp_rtt"}
			accs[pr.FromID] = a
		}
		a.at = laterOf(a.at, pr.At)
		for _, port := range res.Ports {
			a.addSample(port.Verdict != "timeout", port.MS)
		}
	}
	var out []latPoint
	for _, a := range accs {
		out = append(out, a.point())
	}
	return out, nil
}

// latencyGroup is the statistics of one group: the round trips of its points (those that have one), the loss weighted by the samples,
// the points that are lossy, the worst, and the points themselves, the worst first.
func latencyGroup(id string, points []latPoint) *nodecheckv1.LatencyGroup {
	g := &nodecheckv1.LatencyGroup{Id: id, Points: uint32(len(points)), NoPoints: len(points) == 0}
	if len(points) == 0 {
		return g
	}
	var rtts []uint32
	var lossSum, samples float64
	for _, p := range points {
		if p.RttMs > 0 {
			rtts = append(rtts, p.RttMs)
		}
		lossSum += float64(p.LossPct) * float64(p.Samples)
		samples += float64(p.Samples)
	}
	var median uint32
	if len(rtts) > 0 {
		slices.Sort(rtts)
		median = rtts[len(rtts)/2]
		var sum uint64
		for _, r := range rtts {
			sum += uint64(r)
		}
		g.RttMinMs, g.RttMaxMs, g.RttAvgMs = rtts[0], rtts[len(rtts)-1], uint32(sum/uint64(len(rtts)))
	}
	if samples > 0 {
		g.LossPct = float32(lossSum / samples)
	}
	for _, p := range points {
		if float64(p.LossPct) > lossyPct || median > 0 && p.RttMs > lossyRTTFactor*median {
			g.LossyPoints++
		}
	}
	slices.SortStableFunc(points, func(a, b latPoint) int {
		return cmp.Or(cmp.Compare(b.LossPct, a.LossPct), cmp.Compare(b.RttMs, a.RttMs), strings.Compare(a.Name, b.Name))
	})
	g.Worst = points[0].LatencyPoint
	for _, p := range points[:min(len(points), latencyMaxItems)] {
		g.Items = append(g.Items, p.LatencyPoint)
	}
	return g
}
