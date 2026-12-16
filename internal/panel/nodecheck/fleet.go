//go:build !js

package nodecheck

import (
	"context"
	"slices"
	"strings"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
)

// checkReader is what the fleet summary reads of a node: the five read methods of the service itself, so the checks that are
// built later (IP region, sites) show in the summary the day their method answers, with no change here, and a method that still
// answers Unimplemented reads as never_run.
type checkReader interface {
	GetIpRegion(context.Context, *connect.Request[nodecheckv1.GetIpRegionRequest]) (*connect.Response[nodecheckv1.GetIpRegionResponse], error)
	GetSiteAccess(context.Context, *connect.Request[nodecheckv1.GetSiteAccessRequest]) (*connect.Response[nodecheckv1.GetSiteAccessResponse], error)
	GetTspuMatrix(context.Context, *connect.Request[nodecheckv1.GetTspuMatrixRequest]) (*connect.Response[nodecheckv1.GetTspuMatrixResponse], error)
	GetLatencyMap(context.Context, *connect.Request[nodecheckv1.GetLatencyMapRequest]) (*connect.Response[nodecheckv1.GetLatencyMapResponse], error)
	GetNodeSpeed(context.Context, *connect.Request[nodecheckv1.GetNodeSpeedRequest]) (*connect.Response[nodecheckv1.GetNodeSpeedResponse], error)
}

// The flags of the IP region check that the summary shows (spec 7), in this order.
var fleetFlags = []string{"youtube_premium", "netflix", "chatgpt", "search_captcha"}

// GetFleetChecks is spec 7: one row per active node, from the other read methods, with the newest speed to the node in Russia.
func (s *Service) GetFleetChecks(ctx context.Context, _ *connect.Request[nodecheckv1.GetFleetChecksRequest]) (*connect.Response[nodecheckv1.GetFleetChecksResponse], error) {
	out, err := s.fleetChecks(ctx, s)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

// fleetChecks walks the nodes one after another: a fleet of a hundred is a hundred cheap reads of the store.
// ponytail: sequential; fan out with a small worker pool if a fleet grows past a few hundred nodes.
func (s *Service) fleetChecks(ctx context.Context, r checkReader) (*nodecheckv1.GetFleetChecksResponse, error) {
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		return nil, s.readFailed(ctx, "list the nodes", err)
	}
	out := &nodecheckv1.GetFleetChecksResponse{}
	for _, n := range nodes {
		if n.State != "active" {
			continue
		}
		row := &nodecheckv1.FleetCheckRow{NodeId: n.ID, NodeName: reachText(n.Name, 200), DeclaredCountry: strings.ToUpper(n.CountryCode)}
		if err := s.fleetRow(ctx, r, row); err != nil {
			return nil, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// fleetRead is the state a check shows when the read of it did not give a result: never_run for a method not built yet, error
// for a read that failed. A cancelled request ends the whole summary.
func (s *Service) fleetRead(ctx context.Context, row *nodecheckv1.FleetCheckRow, check string, family uint32, err error) error {
	if ctx.Err() != nil {
		return connect.NewError(connect.CodeCanceled, ctx.Err())
	}
	state := &nodecheckv1.CheckState{Check: check, Family: family, State: "never_run"}
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		s.log.Warn("nodecheck: read a check for the fleet summary", "node", row.NodeId, "check", check, "code", "nodecheck_fleet_read_failed", "rpc_code", connect.CodeOf(err).String())
		state.State, state.Error = "error", "failed"
	}
	row.States = append(row.States, state)
	return nil
}

func (s *Service) fleetRow(ctx context.Context, r checkReader, row *nodecheckv1.FleetCheckRow) error {
	id := row.NodeId

	if ip, err := r.GetIpRegion(ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: id})); err != nil {
		if err := s.fleetRead(ctx, row, "ip_region", 4, err); err != nil {
			return err
		}
	} else {
		row.V4V6Split = ip.Msg.GetV4V6Split()
		for _, res := range ip.Msg.GetResults() {
			row.States = append(row.States, res.GetHead())
			if res.GetHead().GetFamily() != 4 {
				continue
			}
			row.ConsensusCountry, row.GeoVotes, row.GeoAnswered = res.GetGeoDb().GetConsensus(), res.GetGeoDb().GetVotes(), res.GetGeoDb().GetAnswered()
			for _, flag := range fleetFlags {
				if i := slices.IndexFunc(res.GetFlags(), func(f *nodecheckv1.RegionFlag) bool { return f.GetId() == flag }); i >= 0 {
					row.Flags = append(row.Flags, res.GetFlags()[i])
				}
			}
		}
	}

	if sites, err := r.GetSiteAccess(ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{NodeId: id})); err != nil {
		if err := s.fleetRead(ctx, row, "site_reach", 4, err); err != nil {
			return err
		}
	} else {
		for _, res := range sites.Msg.GetResults() {
			row.States = append(row.States, res.GetHead())
			if res.GetHead().GetFamily() != 4 {
				continue
			}
			for _, g := range res.GetGroups() {
				switch g.GetId() {
				case "geo_restricted":
					row.GeoSitesAvailable, row.GeoSitesAnswered = g.GetAvailable(), g.GetAnswered()
				case "blocked_in_ru":
					row.RuSitesAvailable, row.RuSitesAnswered = g.GetAvailable(), g.GetAnswered()
				}
			}
		}
	}

	if tspu, err := r.GetTspuMatrix(ctx, connect.NewRequest(&nodecheckv1.GetTspuMatrixRequest{NodeId: id, Family: 4})); err != nil {
		if err := s.fleetRead(ctx, row, "tspu_reach", 4, err); err != nil {
			return err
		}
	} else {
		row.States = append(row.States, tspu.Msg.GetHead())
		if main := mainPort(tspu.Msg.GetSummary()); main != nil {
			row.TspuOpen, row.TspuAnswered, row.TspuVerdict, row.DpiCuts = main.Open, main.Answered, main.Verdict, main.DpiCut
		}
	}

	if lat, err := r.GetLatencyMap(ctx, connect.NewRequest(&nodecheckv1.GetLatencyMapRequest{NodeId: id, Hours: 24, Family: 4})); err != nil {
		if err := s.fleetRead(ctx, row, "ping_map", 4, err); err != nil {
			return err
		}
	} else {
		row.States = append(row.States, lat.Msg.GetHead())
		for _, g := range lat.Msg.GetGroups() {
			if !g.GetNoPoints() && g.GetLossPct() > row.WorstLossPct {
				row.WorstLossGroup, row.WorstLossPct = g.GetId(), g.GetLossPct()
			}
		}
	}

	if speed, err := r.GetNodeSpeed(ctx, connect.NewRequest(&nodecheckv1.GetNodeSpeedRequest{NodeId: id, Weeks: 1})); err != nil {
		if err := s.fleetRead(ctx, row, kindNodeSpeed, 0, err); err != nil {
			return err
		}
	} else {
		row.States = append(row.States, speed.Msg.GetHead())
		if last := speed.Msg.GetLast(); last != nil {
			row.SpeedDownMbitS, row.SpeedUpMbitS, row.SpeedPingMs, row.SpeedAtUnix, row.SpeedTarget = last.GetDownMbitS(), last.GetUpMbitS(), last.GetPingMs(), last.GetAtUnix(), last.GetTargetName()
		}
	}
	return nil
}

// mainPort is the row of the TSPU summary the fleet shows: TCP 443, else the first TCP port; nil when the node has none.
func mainPort(summary []*nodecheckv1.PortSummary) *nodecheckv1.PortSummary {
	var first *nodecheckv1.PortSummary
	for _, p := range summary {
		if p.GetProto() != "tcp" {
			continue
		}
		if p.GetPort() == 443 {
			return p
		}
		if first == nil {
			first = p
		}
	}
	return first
}
