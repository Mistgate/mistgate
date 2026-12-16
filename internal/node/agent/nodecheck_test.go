package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
)

// ip-region/1: NodeCheck (agent.proto "NODE CHECKS"). The sources and their parsers are tested in internal/node/nodecheck; here the
// command: the capability, the answer, the refusals, and that a run lives and dies with the session.

func nodeCheckMessage(id, check string, family uint32, sources ...string) *pb.ConnectResponse {
	return &pb.ConnectResponse{Message: &pb.ConnectResponse_NodeCheck{NodeCheck: &pb.NodeCheck{RequestId: id, Check: check, Family: family, Sources: sources}}}
}

func askNodeCheck(h *harness, id, check string, family uint32, sources ...string) *pb.CommandResult {
	h.t.Helper()
	h.panel.send(nodeCheckMessage(id, check, family, sources...))
	r := h.panel.nextCmd()
	if r.RequestId != id {
		h.t.Fatalf("answer to %q, asked %q", r.RequestId, id)
	}
	return r
}

func TestNodeCheckCapabilityIsAdvertised(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	got := (<-h.panel.hellos).Capabilities
	if !contains(got, "ip-region/1") {
		t.Fatalf("capabilities %v do not list ip-region/1", got)
	}
	if !contains(got, "site-reach/1") {
		t.Fatalf("capabilities %v do not list site-reach/1", got)
	}
}

func TestNodeCheckAnswersWithTheResultJSON(t *testing.T) {
	logs := &lockedLogBuffer{}
	h := newHarness(t, harnessOpts{cfg: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(logs, nil)) }})
	h.waitConnected()
	var got nodecheck.Options
	h.a.nodeCheck.ipRegion = func(_ context.Context, o nodecheck.Options) (nodecheck.Result, error) {
		got = o
		return nodecheck.Result{Egress: "203.0.113.77", Sources: []nodecheck.Entry{
			{ID: "cloudflare", Country: "NL", Reason: "ok", MS: 180}, {ID: "ipinfo", Reason: "limited"}}}, nil
	}
	r := askNodeCheck(h, "run", "ip_region", 6, "cloudflare", "ipinfo")
	if !r.Ok || got.Family != 6 || len(got.Sources) != 2 {
		t.Fatalf("answer %+v, options %+v", r, got)
	}
	var res nodecheck.Result
	if err := json.Unmarshal([]byte(r.Params["result"]), &res); err != nil || res.Egress != "203.0.113.77" || len(res.Sources) != 2 || res.Sources[0].Country != "NL" {
		t.Fatalf("result %q: %v", r.Params["result"], err)
	}
	if len(r.Params) != 1 {
		t.Errorf("params %v", r.Params)
	}
	// the log has counts only: not the address the node goes out from, not a country
	if l := logs.String(); !strings.Contains(l, "answered=1") || strings.Contains(l, "203.0.113") || strings.Contains(l, "NL") {
		t.Errorf("log %q", l)
	}
}

func TestNodeCheckRefusals(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.a.nodeCheck.ipRegion = func(context.Context, nodecheck.Options) (nodecheck.Result, error) {
		t.Error("a bad request reached the check")
		return nodecheck.Result{}, nil
	}
	for _, tc := range []struct {
		check  string
		family uint32
	}{{"", 4}, {"site_reach", 0}, {"site_reach", 5}, {"tspu", 4}, {"ip_region", 0}, {"ip_region", 5}} {
		if r := askNodeCheck(h, "bad", tc.check, tc.family); r.Ok || r.Error != "bad_params" {
			t.Errorf("%+v: %+v, want bad_params", tc, r)
		}
	}
	for want, err := range map[string]error{"no_network": nodecheck.ErrNoNetwork, "no_ipv6": nodecheck.ErrNoIPv6, "bad_params": nodecheck.ErrBadParams, "failed": errors.New("some\nerror 203.0.113.77")} {
		h.a.nodeCheck.ipRegion = func(context.Context, nodecheck.Options) (nodecheck.Result, error) { return nodecheck.Result{}, err }
		if r := askNodeCheck(h, "err", "ip_region", 4); r.Ok || r.Error != want {
			t.Errorf("error %v: %+v, want %q", err, r, want)
		}
	}
}

func TestNodeCheckIsOneAtATimeAndNotDuringASpeedTest(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	entered, release := make(chan struct{}), make(chan struct{})
	h.a.nodeCheck.ipRegion = func(context.Context, nodecheck.Options) (nodecheck.Result, error) {
		close(entered)
		<-release
		return nodecheck.Result{}, nil
	}
	h.panel.send(nodeCheckMessage("first", "ip_region", 4))
	<-entered
	if r := askNodeCheck(h, "second", "ip_region", 6); r.Ok || r.Error != "busy" {
		t.Fatalf("a second run: %+v", r)
	}
	close(release)
	if r := h.panel.nextCmd(); r.RequestId != "first" || !r.Ok {
		t.Fatalf("the first run: %+v", r)
	}

	h.a.measuring.Store(true)
	h.a.nodeCheck.ipRegion = func(context.Context, nodecheck.Options) (nodecheck.Result, error) {
		t.Error("ran during a bandwidth test")
		return nodecheck.Result{}, nil
	}
	if r := askNodeCheck(h, "during", "ip_region", 4); r.Ok || r.Error != "busy" {
		t.Fatalf("a run during a test: %+v", r)
	}
	h.a.measuring.Store(false)
}

func TestNodeCheckEndsWithTheStreamAndSendsNothing(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	entered, ended := make(chan struct{}), make(chan error, 1)
	h.a.nodeCheck.ipRegion = func(ctx context.Context, _ nodecheck.Options) (nodecheck.Result, error) {
		close(entered)
		<-ctx.Done()
		ended <- ctx.Err()
		return nodecheck.Result{}, ctx.Err()
	}
	h.panel.send(nodeCheckMessage("cut", "ip_region", 4))
	<-entered
	h.panel.dropConn()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the run ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run outlived the stream")
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.a.nodeCheck.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the run is still marked as running")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// site-reach/1: the same command carries the sites; the answer is the JSON of the run and the log holds counts only.

func askSiteReach(h *harness, id string, family uint32, sites ...*pb.NodeCheckSite) *pb.CommandResult {
	h.t.Helper()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_NodeCheck{NodeCheck: &pb.NodeCheck{RequestId: id, Check: "site_reach", Family: family, Sites: sites}}})
	r := h.panel.nextCmd()
	if r.RequestId != id {
		h.t.Fatalf("answer to %q, asked %q", r.RequestId, id)
	}
	return r
}

var siteCmd = []*pb.NodeCheckSite{
	{Id: "ctl", Host: "ctl.example.com", Path: "/", Control: true},
	{Id: "geo", Host: "geo.example.com", Path: "/x", Markers: []string{"not here"}},
}

func TestSiteReachAnswersWithTheResultJSON(t *testing.T) {
	logs := &lockedLogBuffer{}
	h := newHarness(t, harnessOpts{cfg: func(c *Config) { c.Log = slog.New(slog.NewTextHandler(logs, nil)) }})
	h.waitConnected()
	var got nodecheck.SiteOptions
	h.a.nodeCheck.siteReach = func(_ context.Context, o nodecheck.SiteOptions) (nodecheck.SiteResult, error) {
		got = o
		return nodecheck.SiteResult{Sites: []nodecheck.SiteEntry{
			{ID: "ctl", Layer: "ok", HTTP: 200, MS: 120, Marker: -1},
			{ID: "geo", Layer: "body_marker", HTTP: 200, MS: 310, Marker: 0}}}, nil
	}
	r := askSiteReach(h, "run", 6, siteCmd...)
	if !r.Ok || got.Family != 6 || len(got.Sites) != 2 || !got.Sites[0].Control || got.Sites[1].Host != "geo.example.com" || got.Sites[1].Path != "/x" || got.Sites[1].Markers[0] != "not here" {
		t.Fatalf("answer %+v, options %+v", r, got)
	}
	var res nodecheck.SiteResult
	if err := json.Unmarshal([]byte(r.Params["result"]), &res); err != nil || len(res.Sites) != 2 || res.Sites[1].Layer != "body_marker" || len(r.Params) != 1 {
		t.Fatalf("result %q: %v", r.Params["result"], err)
	}
	// the log has counts and the word of the check: no host, no marker, no address
	if l := logs.String(); !strings.Contains(l, "answered=2") || !strings.Contains(l, "asked=2") || strings.Contains(l, "example.com") || strings.Contains(l, "not here") || strings.Contains(l, "203.0.113") {
		t.Errorf("log %q", l)
	}
}

func TestSiteReachErrorsAreWords(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	for want, err := range map[string]error{"control_failed": nodecheck.ErrControlFailed, "no_ipv6": nodecheck.ErrNoIPv6, "bad_params": nodecheck.ErrBadParams, "failed": errors.New("some\nerror 203.0.113.77")} {
		h.a.nodeCheck.siteReach = func(context.Context, nodecheck.SiteOptions) (nodecheck.SiteResult, error) {
			return nodecheck.SiteResult{}, err
		}
		if r := askSiteReach(h, "err", 4, siteCmd...); r.Ok || r.Error != want {
			t.Errorf("error %v: %+v, want %q", err, r, want)
		}
	}
	// a command the check refuses is bad_params, with the real check
	h.a.nodeCheck.siteReach = nil
	if r := askSiteReach(h, "none", 4); r.Ok || r.Error != "bad_params" {
		t.Errorf("no sites: %+v", r)
	}
	if r := askSiteReach(h, "ip", 4, &pb.NodeCheckSite{Id: "ctl", Host: "203.0.113.5", Path: "/", Control: true}); r.Ok || r.Error != "bad_params" {
		t.Errorf("an address as a host: %+v", r)
	}
}

// One check at a time on the node, whichever it is; and a site run ends with the session and sends nothing.
func TestSiteReachSharesTheNodesOneRunAndEndsWithTheStream(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	entered, ended := make(chan struct{}), make(chan error, 1)
	h.a.nodeCheck.siteReach = func(ctx context.Context, _ nodecheck.SiteOptions) (nodecheck.SiteResult, error) {
		close(entered)
		<-ctx.Done()
		ended <- ctx.Err()
		return nodecheck.SiteResult{}, ctx.Err()
	}
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_NodeCheck{NodeCheck: &pb.NodeCheck{RequestId: "first", Check: "site_reach", Family: 4, Sites: siteCmd}}})
	<-entered
	if r := askNodeCheck(h, "second", "ip_region", 4); r.Ok || r.Error != "busy" {
		t.Fatalf("an IP region run during a site run: %+v", r)
	}
	h.panel.dropConn()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the run ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the run outlived the stream")
	}
	deadline := time.Now().Add(5 * time.Second)
	for h.a.nodeCheck.running.Load() {
		if time.Now().After(deadline) {
			t.Fatal("the run is still marked as running")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
