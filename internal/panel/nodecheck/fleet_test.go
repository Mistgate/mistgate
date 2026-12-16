//go:build !js

package nodecheck

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
)

func TestFleetChecksReadEveryCheckOfARealService(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.node("off1", "NL", false)
	e.exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_gone', 'gone', ?, 'retired', 1)`, canary)
	e.set(map[string]string{"globalping.enabled": "1"})
	e.globalping(de, 4, e.now.Add(-time.Minute), gpProbeJSON("MTS", "Kazan", true, true, true, 20), gpProbeJSON("Hetzner", "Falkenstein", false, true, false, 0))

	r, err := e.svc.GetFleetChecks(context.Background(), connect.NewRequest(&nodecheckv1.GetFleetChecksRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	e.noAddress("fleet", r.Msg)
	if len(r.Msg.Rows) != 2 {
		t.Fatalf("rows = %v", r.Msg.Rows)
	}
	row := r.Msg.Rows[0]
	if row.NodeName != "de1" || row.DeclaredCountry != "DE" || len(row.States) != 7 {
		t.Fatalf("row = %v", row)
	}
	// the IP region and the site checks are built: their two families are read (the agent of this node lists no capability, so "unsupported")
	want := []string{"ip_region/unsupported", "ip_region/unsupported", "site_reach/unsupported", "site_reach/unsupported", "tspu_reach/done", "ping_map/partial", "node_speed/unsupported"}
	for i, s := range row.States {
		if got := s.Check + "/" + s.State; got != want[i] {
			t.Errorf("state %d = %s, want %s", i, got, want[i])
		}
	}
	// 1 open and 1 timeout of 2: half of the sites see the main port.
	if row.TspuOpen != 1 || row.TspuAnswered != 2 || row.TspuVerdict != "partial" || row.DpiCuts != 0 {
		t.Errorf("tspu = %v", row)
	}
	if r.Msg.Rows[1].States[4].State != "node_offline" {
		t.Errorf("an offline node: %v", r.Msg.Rows[1].States)
	}
}

// fakeReader answers the IP region and the sites like the finished checks will, and the others from the service.
type fakeReader struct {
	checkReader
	ip, site error
}

func (f fakeReader) GetIpRegion(context.Context, *connect.Request[nodecheckv1.GetIpRegionRequest]) (*connect.Response[nodecheckv1.GetIpRegionResponse], error) {
	if f.ip != nil {
		return nil, f.ip
	}
	flags := []*nodecheckv1.RegionFlag{{Id: "other"}, {Id: "netflix", Value: "yes", Good: "good"}, {Id: "chatgpt", Value: "no", Good: "bad"}}
	return connect.NewResponse(&nodecheckv1.GetIpRegionResponse{V4V6Split: 1, Results: []*nodecheckv1.IpRegionResult{
		{Head: &nodecheckv1.CheckState{Check: "ip_region", Family: 4, State: "done"}, GeoDb: &nodecheckv1.VoteGroup{Consensus: "DE", Votes: 4, Answered: 5}, Flags: flags},
		{Head: &nodecheckv1.CheckState{Check: "ip_region", Family: 6, State: "done"}, GeoDb: &nodecheckv1.VoteGroup{Consensus: "FR", Votes: 1, Answered: 1}},
	}}), nil
}

func (f fakeReader) GetSiteAccess(context.Context, *connect.Request[nodecheckv1.GetSiteAccessRequest]) (*connect.Response[nodecheckv1.GetSiteAccessResponse], error) {
	if f.site != nil {
		return nil, f.site
	}
	return connect.NewResponse(&nodecheckv1.GetSiteAccessResponse{Results: []*nodecheckv1.SiteReachResult{{
		Head:   &nodecheckv1.CheckState{Check: "site_reach", Family: 4, State: "done"},
		Groups: []*nodecheckv1.SiteGroup{{Id: "geo_restricted", Available: 7, Answered: 8}, {Id: "blocked_in_ru", Available: 3, Answered: 4}},
	}}}), nil
}

func TestFleetChecksRowFromTheOtherChecks(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.set(map[string]string{"globalping.enabled": "1"})
	// Two ports: 443 is the one the summary reads even though 80 is lower.
	e.globalping(de, 4, e.now.Add(-time.Minute), gpProbeJSON("MTS", "Kazan", true, true, true, 20), gpProbeJSON("Beeline", "Omsk", true, true, false, 0))
	e.ext(de, countryreach.SourceProbes, e.now, countryreach.Vantage{State: "dark", TCPOK: true, Kind: "home", Port: 443, At: e.now.Unix()}, countryreach.Vantage{State: "reach", TCPOK: true, Kind: "home", Port: 80, At: e.now.Unix()})
	e.set(map[string]string{"probes.enabled": "1"})

	out, err := e.svc.fleetChecks(context.Background(), fakeReader{checkReader: e.svc})
	if err != nil {
		t.Fatal(err)
	}
	row := out.Rows[0]
	if row.ConsensusCountry != "DE" || row.GeoVotes != 4 || row.GeoAnswered != 5 || row.V4V6Split != 1 {
		t.Errorf("ip = %v", row)
	}
	if len(row.Flags) != 2 || row.Flags[0].Id != "netflix" || row.Flags[1].Id != "chatgpt" {
		t.Errorf("flags = %v", row.Flags)
	}
	if row.GeoSitesAvailable != 7 || row.GeoSitesAnswered != 8 || row.RuSitesAvailable != 3 || row.RuSitesAnswered != 4 {
		t.Errorf("sites = %v", row)
	}
	// Port 443: 1 open and 1 timeout (Globalping), 1 cut (own probe). The loss is half: the four points are 0, 100, 100 and 0 %.
	if row.TspuOpen != 1 || row.TspuAnswered != 3 || row.DpiCuts != 1 {
		t.Errorf("tspu = %v", row)
	}
	if row.WorstLossGroup != "ru" || row.WorstLossPct != 50 {
		t.Errorf("loss = %s %v", row.WorstLossGroup, row.WorstLossPct)
	}
	if len(row.States) != 6 || row.States[0].State != "done" { // the IP region answers for both families, then the sites, the TSPU matrix, the map and the speed
		t.Errorf("states = %v", row.States)
	}
}

func TestFleetChecksErrorsAreStatesNotFailures(t *testing.T) {
	e := newEnv(t)
	e.node("de1", "DE", true)
	e.node("nl1", "NL", true)
	broken := errors.New("db path /var/lib/x " + canary)
	out, err := e.svc.fleetChecks(context.Background(), fakeReader{checkReader: e.svc, ip: connect.NewError(connect.CodeInternal, broken), site: connect.NewError(connect.CodeUnimplemented, nil)})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range out.Rows {
		if s := row.States[0]; s.Check != "ip_region" || s.State != "error" || s.Error != "failed" {
			t.Errorf("ip state = %v", s)
		}
		if s := row.States[1]; s.Check != "site_reach" || s.State != "never_run" {
			t.Errorf("site state = %v", s)
		}
	}
	e.noAddress("fleet", out)
	if strings.Contains(e.logs.String(), canary) || !strings.Contains(e.logs.String(), "fleet summary") {
		t.Errorf("log = %s", e.logs.String())
	}

	// A cancelled request ends the summary; no half answer.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.svc.fleetChecks(ctx, fakeReader{checkReader: e.svc}); connect.CodeOf(err) != connect.CodeCanceled {
		t.Errorf("cancelled: %v", err)
	}
	// An empty fleet is an empty list.
	e.exec(`DELETE FROM node_live`)
	e.exec(`UPDATE node SET state = 'retired'`)
	if out, err = e.svc.fleetChecks(context.Background(), e.svc); err != nil || len(out.Rows) != 0 {
		t.Errorf("empty: %v %v", out, err)
	}
}
