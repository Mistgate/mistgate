//go:build !js

package mcp

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
)

// fakeNodeCheck is the node check service of the fake world. It answers what the test sets, with addresses in the free texts as a
// hostile source would leave them, and remembers the requests.
type fakeNodeCheck struct {
	nodecheckv1connect.UnimplementedNodeCheckServiceHandler
	mu       sync.Mutex
	matrix   *nodecheckv1.GetTspuMatrixResponse
	latency  *nodecheckv1.GetLatencyMapResponse
	fleet    *nodecheckv1.GetFleetChecksResponse
	err      error
	matrixIn []*nodecheckv1.GetTspuMatrixRequest
	latIn    []*nodecheckv1.GetLatencyMapRequest
}

var fakeNC = &fakeNodeCheck{}

// nodeCheckHandler is the one line the fake world's API list needs.
func (w *world) nodeCheckHandler() (string, http.Handler) {
	return nodecheckv1connect.NewNodeCheckServiceHandler(fakeNC)
}

// reset forgets the answers and the requests of a test (the mutex stays).
func (f *fakeNodeCheck) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.matrix, f.latency, f.fleet, f.err, f.matrixIn, f.latIn = nil, nil, nil, nil, nil, nil
}

func useFakeNodeCheck(t *testing.T) *fakeNodeCheck {
	t.Helper()
	fakeNC.reset()
	t.Cleanup(fakeNC.reset)
	return fakeNC
}

func (f *fakeNodeCheck) GetTspuMatrix(_ context.Context, r *connect.Request[nodecheckv1.GetTspuMatrixRequest]) (*connect.Response[nodecheckv1.GetTspuMatrixResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.matrixIn = append(f.matrixIn, r.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.matrix), nil
}

func (f *fakeNodeCheck) GetLatencyMap(_ context.Context, r *connect.Request[nodecheckv1.GetLatencyMapRequest]) (*connect.Response[nodecheckv1.GetLatencyMapResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latIn = append(f.latIn, r.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.latency), nil
}

func (f *fakeNodeCheck) GetFleetChecks(context.Context, *connect.Request[nodecheckv1.GetFleetChecksRequest]) (*connect.Response[nodecheckv1.GetFleetChecksResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.fleet), nil
}

func hostile(s string) string { return s + " " + canaryAddr }

func TestNodeTspuMatrixView(t *testing.T) {
	f := useFakeNodeCheck(t)
	f.matrix = &nodecheckv1.GetTspuMatrixResponse{
		NodeId: nodeA, NodeName: hostile("de1"), UpdatedUnix: 1_800_000_000,
		Head:    &nodecheckv1.CheckState{Check: "tspu_reach", Family: 4, State: "partial"},
		Summary: []*nodecheckv1.PortSummary{{Port: 443, Proto: "tcp", Role: "vless", Open: 3, Answered: 9, Total: 11, Pct: 33, DpiCut: 2, Verdict: "bad", Confidence: "eyeball"}},
		Sites: []*nodecheckv1.Vantage{{City: hostile("Moscow"), Asn: 12389, Org: hostile("MTS"), Kind: "home", Source: "globalping", ControlOk: true, AtUnix: 1_799_999_000,
			Ports: []*nodecheckv1.VantagePort{{Port: 443, Proto: "tcp", State: "dpi_cut", RttMs: 40, Detail: hostile("syn_dropped_hop_7")}}}},
		Sources: []*nodecheckv1.SourceInfo{{Id: "globalping", Enabled: true, AddressShared: true, State: "done"}},
		Outbound: &nodecheckv1.DpiFromNode{Head: &nodecheckv1.CheckState{State: "done"}, ReferenceOpen: "ok", ReferenceBlocked: "ok",
			Targets: []*nodecheckv1.DpiTarget{{NodeName: hostile("nl1"), Port: 443, Proto: "tcp", Verdict: "blocked", DpiHop: 7}}},
	}
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "node_tspu_matrix", map[string]any{"node": "de1", "family": 6})
	noCanary(t, "node_tspu_matrix", out)
	v := decode[TspuMatrixV](t, out)
	if !strings.HasPrefix(v.Node, "de1") || v.NodeID != nodeA || v.State != "partial" || len(v.Ports) != 1 || v.Ports[0].DPICut != 2 || v.Ports[0].Verdict != "bad" ||
		len(v.Sites) != 1 || v.Sites[0].Ports[0].State != "dpi_cut" || v.Sites[0].Ports[0].RttMS != 40 || v.Sites[0].Org == "" || len(v.Sources) != 1 || !v.Sources[0].AddressShared ||
		v.Outbound == nil || v.Outbound.Targets[0].DPIHop != 7 || v.Outbound.ReferenceBlocked != "ok" {
		t.Errorf("result = %+v", v)
	}
	if len(f.matrixIn) != 1 || f.matrixIn[0].NodeId != nodeA || f.matrixIn[0].Family != 6 {
		t.Errorf("request = %v", f.matrixIn)
	}
	// By id too; the default family is sent as 0 (the service reads it as IPv4).
	mustOK(t, s, "node_tspu_matrix", map[string]any{"node": nodeA})
	if len(f.matrixIn) != 2 || f.matrixIn[1].Family != 0 {
		t.Errorf("request = %v", f.matrixIn)
	}
	for _, args := range []map[string]any{{"node": "de1", "family": 5}, {"node": "de1", "family": -4}, {"node": ""}, {"node": "nope"}} {
		noCanary(t, "error", mustFail(t, s, "node_tspu_matrix", args))
	}
	if len(f.matrixIn) != 2 {
		t.Errorf("a refused call reached the service: %d", len(f.matrixIn))
	}
	// A failing service is a tool error that says nothing of the cause.
	f.err = connect.NewError(connect.CodeInternal, fmt.Errorf("internal error"))
	noCanary(t, "service error", mustFail(t, s, "node_tspu_matrix", map[string]any{"node": "de1"}))
}

func TestNodeLatencyMapView(t *testing.T) {
	f := useFakeNodeCheck(t)
	pt := &nodecheckv1.LatencyPoint{Name: hostile("nl1"), Country: "NL", Kind: "fleet-node", Metric: "tcp_rtt", RttMs: 25, LossPct: 50, Samples: 2}
	f.latency = &nodecheckv1.GetLatencyMapResponse{NodeId: nodeA, NodeName: "de1", WindowHours: 24, Head: &nodecheckv1.CheckState{Check: "ping_map", State: "partial", FinishedUnix: 5},
		Groups: []*nodecheckv1.LatencyGroup{
			{Id: "ru", NoPoints: true},
			{Id: "europe", Points: 1, RttMinMs: 25, RttAvgMs: 25, RttMaxMs: 25, LossPct: 50, LossyPoints: 1, Worst: pt, Items: []*nodecheckv1.LatencyPoint{pt}},
		}}
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "node_latency_map", map[string]any{"node": "de1", "hours": 5000})
	noCanary(t, "node_latency_map", out)
	v := decode[LatencyMapV](t, out)
	if v.State != "partial" || v.WindowHours != 24 || len(v.Groups) != 2 || !v.Groups[0].NoPoints || v.Groups[1].Worst == nil || v.Groups[1].Worst.LossPct != 50 || len(v.Groups[1].Items) != 1 {
		t.Errorf("result = %+v", v)
	}
	if len(f.latIn) != 1 || f.latIn[0].NodeId != nodeA || f.latIn[0].Hours != 720 {
		t.Errorf("request = %v", f.latIn)
	}
	mustOK(t, s, "node_latency_map", map[string]any{"node": "de1"})
	if f.latIn[1].Hours != 0 {
		t.Errorf("default hours sent as %d", f.latIn[1].Hours)
	}
	noCanary(t, "error", mustFail(t, s, "node_latency_map", map[string]any{"node": "nope"}))
	f.err = connect.NewError(connect.CodeUnavailable, fmt.Errorf("internal error"))
	noCanary(t, "service error", mustFail(t, s, "node_latency_map", map[string]any{"node": "de1"}))
}

func TestFleetChecksSummaryView(t *testing.T) {
	f := useFakeNodeCheck(t)
	row := func(i int) *nodecheckv1.FleetCheckRow {
		r := &nodecheckv1.FleetCheckRow{NodeId: fmt.Sprintf("nod_%03d", i), NodeName: hostile(fmt.Sprintf("node%03d", i)), DeclaredCountry: "DE", ConsensusCountry: "DE", GeoVotes: 4, GeoAnswered: 5,
			Flags: []*nodecheckv1.RegionFlag{{Id: "netflix", Value: "yes", Good: "good", Reason: hostile("not shown")}}, TspuOpen: 3, TspuAnswered: 9, TspuVerdict: "bad", DpiCuts: 2,
			WorstLossGroup: "ru", WorstLossPct: 12.5}
		for _, c := range []string{"ip_region", "site_reach", "tspu_reach", "ping_map"} {
			r.States = append(r.States, &nodecheckv1.CheckState{Check: c, State: "never_run", FinishedUnix: 7})
		}
		return r
	}
	f.fleet = &nodecheckv1.GetFleetChecksResponse{Rows: []*nodecheckv1.FleetCheckRow{row(1), row(2)}}
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "fleet_checks_summary", map[string]any{})
	noCanary(t, "fleet_checks_summary", out)
	v := decode[FleetChecksV](t, out)
	if len(v.Rows) != 2 || v.Truncated || v.Rows[0].TspuOpen != 3 || v.Rows[0].DPICuts != 2 || v.Rows[0].WorstLossPct != 12.5 || len(v.Rows[0].States) != 4 || v.Rows[0].Flags[0].ID != "netflix" {
		t.Errorf("result = %+v", v)
	}
	if strings.Contains(out, "not shown") {
		t.Errorf("a field outside the view is in the answer: %s", out)
	}

	// An empty fleet is an empty list, not null.
	f.fleet = &nodecheckv1.GetFleetChecksResponse{}
	if out = mustOK(t, s, "fleet_checks_summary", map[string]any{}); !strings.Contains(out, `"rows":[]`) {
		t.Errorf("empty = %s", out)
	}

	// A big fleet is cut to fit, and says so.
	f.fleet = &nodecheckv1.GetFleetChecksResponse{}
	for i := 0; i < 400; i++ {
		f.fleet.Rows = append(f.fleet.Rows, row(i))
	}
	out = mustOK(t, s, "fleet_checks_summary", map[string]any{})
	if len(out) > maxResultBytes || !decode[FleetChecksV](t, out).Truncated {
		t.Errorf("a big fleet: %d bytes, truncated=%v", len(out), decode[FleetChecksV](t, out).Truncated)
	}
	f.err = connect.NewError(connect.CodeInternal, fmt.Errorf("internal error"))
	noCanary(t, "service error", mustFail(t, s, "fleet_checks_summary", map[string]any{}))
}

func TestReachToolsAreReadOnly(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	have := map[string]bool{}
	for _, n := range toolNames(t, s) {
		have[n] = true
	}
	for _, n := range []string{"node_tspu_matrix", "node_latency_map", "fleet_checks_summary"} {
		if !have[n] {
			t.Errorf("%s is not a read-only tool", n)
		}
	}
}
