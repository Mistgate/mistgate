//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// siteEnv is a region env whose node runs the site access check: the fake agent answers every site of the command with a 200 unless
// the test says otherwise (over: site id -> the fields of its entry to change).
type siteEnv struct {
	*regionEnv
	over map[string]map[string]any
}

func newSiteEnv(t *testing.T) *siteEnv {
	t.Helper()
	e := &siteEnv{regionEnv: newRegionEnv(t), over: map[string]map[string]any{}}
	e.setLive("nod_1", true, agentcap.SiteReach)
	e.link.handler = e.siteAgent
	return e
}

// siteAgent answers a site_reach command: what the agent would, in its JSON.
func (e *siteEnv) siteAgent(_ string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
	var out struct {
		Sites []map[string]any `json:"sites"`
	}
	for _, s := range req.Sites {
		m := map[string]any{"id": s.Id, "layer": "ok", "http": 200, "ms": 100, "marker": -1, "rule": "", "challenge": false}
		for k, v := range e.over[s.Id] {
			m[k] = v
		}
		out.Sites = append(out.Sites, m)
	}
	b, _ := json.Marshal(out)
	return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}}, nil
}

func (e *siteEnv) runSites(id, trigger string) {
	e.t.Helper()
	e.svc.runNode(e.ctx, kinds[kindSiteReach], kindSiteReach, e.node(id), e.asRun(id, kindSiteReach, trigger))
}

func (e *siteEnv) siteRow(id string, family int64) store.NodeCheckRow {
	e.t.Helper()
	for _, r := range mustRows(e.t, e.regionEnv, id) {
		if r.Kind == kindSiteReach && r.Family == family {
			return r
		}
	}
	e.t.Fatalf("no site_reach row of family %d for %s", family, id)
	return store.NodeCheckRow{}
}

func (e *siteEnv) rowRec(id string, family int64) siteRecord {
	r := e.siteRow(id, family)
	return decodeSiteRecord(&r)
}

func (e *siteEnv) get(id string) *nodecheckv1.GetSiteAccessResponse {
	e.t.Helper()
	r, err := e.svc.GetSiteAccess(e.ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{NodeId: id}))
	if err != nil {
		e.t.Fatal(err)
	}
	return r.Msg
}

func groupOf(r *nodecheckv1.SiteReachResult, id string) *nodecheckv1.SiteGroup {
	for _, g := range r.GetGroups() {
		if g.GetId() == id {
			return g
		}
	}
	return nil
}

func resultOfSite(g *nodecheckv1.SiteGroup, id string) *nodecheckv1.SiteResult {
	for _, s := range g.GetSites() {
		if s.GetId() == id {
			return s
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// the list and the table of rules

func TestSiteListIsWhatTheAgentRuns(t *testing.T) {
	var controls, geo, ru int
	seen := map[string]bool{}
	for _, d := range siteList {
		if seen[d.ID] {
			t.Errorf("%s twice", d.ID)
		}
		seen[d.ID] = true
		switch {
		case d.Control:
			controls++
			if d.Group != "" || len(d.Markers) != 0 {
				t.Errorf("control %s has a group or markers", d.ID)
			}
		case d.Group == siteGroupGeo:
			geo++
		case d.Group == siteGroupRU:
			ru++
		default:
			t.Errorf("%s is in no group", d.ID)
		}
	}
	if controls < 2 || geo == 0 || ru == 0 {
		t.Errorf("%d controls, %d + %d sites", controls, geo, ru)
	}
	// the agent takes the very command the panel builds, for both families
	e := newSiteEnv(t)
	for _, fam := range []int{4, 6} {
		req := e.svc.siteReachRequest(e.ctx, &job{node: e.node("nod_1"), family: fam})
		if req.Check != "site_reach" || req.Family != uint32(fam) || len(req.Sites) != len(siteList) {
			t.Fatalf("family %d: %+v", fam, req)
		}
		sites := make([]nodecheck.Site, 0, len(req.Sites))
		for i, s := range req.Sites {
			if i < controls != s.Control {
				t.Errorf("%s is out of order: the controls go first", s.Id)
			}
			sites = append(sites, nodecheck.Site{ID: s.Id, Host: s.Host, Path: s.Path, Control: s.Control, Markers: s.Markers})
		}
		if !nodecheck.ValidSites(sites) {
			t.Errorf("the agent refuses the panel's own list")
		}
	}
}

func TestSiteVerdictTable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		layer     string
		status    int
		marker    int
		rule      string
		challenge bool
		want      string
		wantLayer string
	}{
		{"dns", nodecheck.LayerDNSFail, 0, -1, "", false, verdictBlockedNetwork, "dns_fail"},
		{"a stub", nodecheck.LayerDNSStub, 0, -1, "", false, verdictBlockedNetwork, "dns_stub"},
		{"refused", nodecheck.LayerTCPRefused, 0, -1, "", false, verdictBlockedNetwork, "tcp_refused"},
		{"timeout", nodecheck.LayerTCPTimeout, 0, -1, "", false, verdictBlockedNetwork, "tcp_timeout"},
		{"reset", nodecheck.LayerTLSReset, 0, -1, "", false, verdictBlockedNetwork, "tls_reset"},
		{"cert", nodecheck.LayerTLSCert, 0, -1, "", false, verdictBlockedNetwork, "tls_cert"},
		{"451", nodecheck.LayerHTTPStatus, 451, -1, "", false, verdictGeoBlocked, "http_status"},
		{"a marker in the page", nodecheck.LayerBodyMarker, 200, 0, "", false, verdictGeoBlocked, "body_marker"},
		{"a marker in the redirect", nodecheck.LayerRedirectRegion, 302, 1, "", false, verdictGeoBlocked, "redirect_region"},
		{"a rule of a block page", nodecheck.LayerHTTPStatus, 403, -1, "cloudflare_error", false, verdictGeoBlocked, "http_status"},
		{"a marker beats the status", nodecheck.LayerBodyMarker, 503, 0, "", false, verdictGeoBlocked, "body_marker"},
		{"a challenge", nodecheck.LayerHTTPStatus, 403, -1, "", true, verdictChallenge, "http_status"},
		{"a 200", nodecheck.LayerOK, 200, -1, "", false, verdictAvailable, "ok"},
		{"a redirect is no block", nodecheck.LayerOK, 302, -1, "", false, verdictAvailable, "ok"},
		{"a bare 403 is not a block", nodecheck.LayerHTTPStatus, 403, -1, "", false, verdictUnknown, "http_status"},
		{"a 404", nodecheck.LayerHTTPStatus, 404, -1, "", false, verdictUnknown, "http_status"},
		{"a 429", nodecheck.LayerHTTPStatus, 429, -1, "", false, verdictUnknown, "http_status"},
		{"a 503", nodecheck.LayerHTTPStatus, 503, -1, "", false, verdictUnknown, "http_status"},
		{"no answer after the handshake", nodecheck.LayerHTTPStatus, 0, -1, "", false, verdictUnknown, "http_status"},
		{"ok with no status", nodecheck.LayerOK, 0, -1, "", false, verdictUnknown, "http_status"},
	} {
		if v, l := siteVerdict(tc.layer, tc.status, tc.marker, tc.rule, tc.challenge); v != tc.want || l != tc.wantLayer {
			t.Errorf("%s: %q %q, want %q %q", tc.name, v, l, tc.want, tc.wantLayer)
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// a run

func TestRunStoresVerdictsAndCountsTheGroups(t *testing.T) {
	e := newSiteEnv(t)
	e.over["netflix"] = map[string]any{"layer": "body_marker", "marker": 0}
	e.over["disneyplus"] = map[string]any{"layer": "http_status", "http": 451}
	e.over["spotify"] = map[string]any{"layer": "tls_reset", "http": 0}
	e.over["patreon"] = map[string]any{"layer": "http_status", "http": 403, "challenge": true}
	e.over["hulu"] = map[string]any{"layer": "http_status", "http": 503}
	e.over["youtube"] = map[string]any{"layer": "dns_fail", "http": 0}
	e.over["discord"] = map[string]any{"layer": "ok", "http": 302}
	e.runSites("nod_1", "schedule")

	for _, fam := range []int64{4, 6} {
		if r := e.siteRow("nod_1", fam); r.State != "partial" || r.Kind != kindSiteReach || r.Trigger != "schedule" || r.AddrTag != addrTag(nodeAddr) {
			t.Errorf("family %d row = %+v", fam, r)
		}
	}
	got := e.get("nod_1")
	r := got.Results[0]
	if r.Head.State != "partial" || r.Head.Check != "site_reach" || r.Head.Family != 4 || r.Head.AgentCap != "site-reach/1" || !r.ControlOk {
		t.Errorf("head = %+v", r.Head)
	}
	geo, ru := groupOf(r, "geo_restricted"), groupOf(r, "blocked_in_ru")
	if geo == nil || ru == nil || len(r.Groups) != 2 {
		t.Fatalf("groups = %+v", r.Groups)
	}
	// 12 sites; netflix and disneyplus geo-blocked, spotify cut on the network, patreon a challenge, hulu unknown, the rest open
	if geo.Total != 12 || geo.Available != 7 || geo.GeoBlocked != 2 || geo.BlockedNetwork != 1 || geo.Answered != 10 || len(geo.Sites) != 12 {
		t.Errorf("geo = total %d available %d geo %d net %d answered %d", geo.Total, geo.Available, geo.GeoBlocked, geo.BlockedNetwork, geo.Answered)
	}
	if ru.Total != 12 || ru.Available != 11 || ru.BlockedNetwork != 1 || ru.GeoBlocked != 0 || ru.Answered != 12 {
		t.Errorf("ru = total %d available %d net %d answered %d", ru.Total, ru.Available, ru.BlockedNetwork, ru.Answered)
	}
	for id, want := range map[string][2]string{"netflix": {"geo_blocked", "body_marker"}, "disneyplus": {"geo_blocked", "http_status"}, "spotify": {"blocked_network", "tls_reset"},
		"patreon": {"challenge", "http_status"}, "hulu": {"unknown", "http_status"}, "chatgpt": {"available", "ok"}} {
		if s := resultOfSite(geo, id); s == nil || s.Verdict != want[0] || s.Layer != want[1] {
			t.Errorf("%s = %+v, want %v", id, s, want)
		}
	}
	if s := resultOfSite(geo, "disneyplus"); s.Http != 451 {
		t.Errorf("disneyplus http = %d", s.Http)
	}
	if s := resultOfSite(ru, "discord"); s.Verdict != "available" || s.Http != 302 {
		t.Errorf("a redirect is no block: %+v", s)
	}
	for _, d := range siteList { // controls are never shown
		if d.Control && (resultOfSite(geo, d.ID) != nil || resultOfSite(ru, d.ID) != nil) {
			t.Errorf("control %s is shown", d.ID)
		}
	}
	// the families are rows of their own, asked in order with the same list
	asked := e.link.asked()
	if len(asked) != 2 || asked[0].Family != 4 || asked[1].Family != 6 || len(asked[0].Sites) != len(siteList) || !asked[0].Sites[0].Control {
		t.Fatalf("commands = %d", len(asked))
	}
	if got.Results[1].Head.Family != 6 || got.Results[1].Head.State != "partial" {
		t.Errorf("family 6 head = %+v", got.Results[1].Head)
	}
}

func TestAllSitesOpenIsDone(t *testing.T) {
	e := newSiteEnv(t)
	e.over["patreon"] = map[string]any{"layer": "http_status", "http": 403, "challenge": true} // a challenge is no reason for a partial run
	e.runSites("nod_1", "schedule")
	if r := e.siteRow("nod_1", 4); r.State != "done" {
		t.Errorf("row = %+v", r)
	}
	g := groupOf(e.get("nod_1").Results[0], "geo_restricted")
	if g.Total != 12 || g.Answered != 11 || g.Available != 11 { // a challenge is in the total and not in the answered
		t.Errorf("geo = %+v", g)
	}
}

// A site that is asked and is not in the answer was not finished (the run's time ran out on the node): it is unknown and the run is
// partial; the sites that are there are kept.
func TestSitesMissingFromTheAnswerAreUnknown(t *testing.T) {
	e := newSiteEnv(t)
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		res, _ := e.siteAgent(id, req)
		var out struct {
			Sites []map[string]any `json:"sites"`
		}
		_ = json.Unmarshal([]byte(res.Params["result"]), &out)
		var keep []map[string]any
		for _, s := range out.Sites {
			if s["id"] != "netflix" && s["id"] != "youtube" {
				keep = append(keep, s)
			}
		}
		b, _ := json.Marshal(map[string]any{"sites": keep})
		return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}}, nil
	}
	e.runSites("nod_1", "schedule")
	r := e.get("nod_1").Results[0]
	if r.Head.State != "partial" {
		t.Errorf("state = %q", r.Head.State)
	}
	if s := resultOfSite(groupOf(r, "geo_restricted"), "netflix"); s.Verdict != "unknown" || s.Layer != "" {
		t.Errorf("netflix = %+v", s)
	}
	if g := groupOf(r, "geo_restricted"); g.Total != 12 || g.Answered != 11 || g.Available != 11 {
		t.Errorf("geo = %+v", g)
	}
	if g := groupOf(r, "blocked_in_ru"); g.Total != 12 || g.Answered != 11 {
		t.Errorf("ru = %+v", g)
	}
}

func TestSiteAnAnswerIsReadStrictly(t *testing.T) {
	good := `{"id":"spotify","layer":"ok","http":200,"ms":50,"marker":-1,"rule":"","challenge":false}`
	req := newSiteEnv(t).svc.siteReachRequest(context.Background(), &job{family: 4})
	for name, raw := range map[string]string{
		"an id that was not asked":       `{"sites":[{"id":"nope","layer":"ok","http":200,"marker":-1}]}`,
		"a layer from nowhere":           `{"sites":[{"id":"spotify","layer":"blocked","http":200,"marker":-1}]}`,
		"a status that is not one":       `{"sites":[{"id":"spotify","layer":"ok","http":999,"marker":-1}]}`,
		"a low status":                   `{"sites":[{"id":"spotify","layer":"ok","http":42,"marker":-1}]}`,
		"a marker that is not the sites": `{"sites":[{"id":"spotify","layer":"body_marker","http":200,"marker":0}]}`,
		"a marker below -1":              `{"sites":[{"id":"spotify","layer":"ok","http":200,"marker":-2}]}`,
		"a rule nobody has":              `{"sites":[{"id":"spotify","layer":"http_status","http":403,"marker":-1,"rule":"203.0.113.77"}]}`,
	} {
		got, err := parseSiteResult(raw, req)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: %+v, %v: the entry must be dropped", name, got, err)
		}
	}
	got, err := parseSiteResult(`{"sites":[`+good+`,`+good+`,{"id":"netflix","layer":"body_marker","http":200,"marker":1,"extra":"x"}],"also":"dropped"}`, req)
	if err != nil || len(got) != 2 || got["spotify"].status != 200 || got["netflix"].marker != 1 {
		t.Errorf("a good answer: %+v, %v", got, err)
	}
	// ms is clamped; a repeated id is read once
	got, _ = parseSiteResult(`{"sites":[{"id":"spotify","layer":"ok","http":200,"ms":9999999,"marker":-1},{"id":"spotify","layer":"dns_fail","marker":-1}]}`, req)
	if got["spotify"].ms != maxMS || got["spotify"].layer != "ok" {
		t.Errorf("clamp and repeat: %+v", got["spotify"])
	}
	for _, raw := range []string{"", "not json", `[]`, strings.Repeat("x", 70<<10)} {
		if _, err := parseSiteResult(raw, req); err == nil {
			t.Errorf("%.20q was read", raw)
		}
	}
}

func TestSiteAnAnswerThatIsNotTheChecksFailsTheRunAndKeepsTheRecord(t *testing.T) {
	e := newSiteEnv(t)
	e.runSites("nod_1", "schedule")
	before := e.siteRow("nod_1", 4)
	e.advance(25 * time.Hour)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": strings.Repeat("x", 70<<10)}}, nil
	}
	e.runSites("nod_1", "schedule")
	after := e.siteRow("nod_1", 4)
	rec := e.rowRec("nod_1", 4)
	if after.State != "error" || after.AtUnix <= before.AtUnix || rec.Error != "failed" || len(rec.Sites) != 24 {
		t.Fatalf("row = %+v, record = %+v", after, rec)
	}
	if h := e.get("nod_1").Results[0].Head; h.State != "error" || h.Error != "failed" {
		t.Errorf("head = %+v", h)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the controls and the other words of an agent

func TestControlFailedIsAnErrorAndKeepsThePastResult(t *testing.T) {
	e := newSiteEnv(t)
	e.over["netflix"] = map[string]any{"layer": "body_marker", "marker": 0}
	e.runSites("nod_1", "schedule")
	e.advance(25 * time.Hour)
	refusals := 0
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		refusals++
		return &agentv1.CommandResult{Error: "control_failed"}, nil
	}
	e.runSites("nod_1", "schedule")
	if refusals != 2 {
		t.Fatalf("the agent was asked %d times, want 2 (one per family): the run did not reach the judge", refusals)
	}
	for _, fam := range []int64{4, 6} {
		if r := e.siteRow("nod_1", fam); r.State != "error" {
			t.Errorf("family %d = %+v", fam, r)
		}
	}
	rec := e.rowRec("nod_1", 4)
	if rec.Error != "control_failed" || len(rec.Sites) != 24 || rec.ControlOK != true {
		t.Errorf("the failure must keep what was known: %+v", rec)
	}
	h := e.get("nod_1").Results[0]
	if h.Head.State != "error" || h.Head.Error != "control_failed" {
		t.Errorf("head = %+v", h.Head)
	}
	if s := resultOfSite(groupOf(h, "geo_restricted"), "netflix"); s == nil || s.Verdict != "geo_blocked" {
		t.Errorf("the earlier result is not shown: %+v", s)
	}

	// an answer in which no control opened is the same refusal, whatever the sites say
	closed := 0
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		for _, s := range req.Sites {
			if s.Control {
				e.over[s.Id] = map[string]any{"layer": "dns_fail", "http": 0}
			}
		}
		closed++
		return e.siteAgent(id, req)
	}
	e.advance(time.Hour)
	e.runSites("nod_1", "schedule")
	if closed != 2 {
		t.Fatalf("the agent was asked %d times, want 2: the run did not reach the judge", closed)
	}
	if r := e.siteRow("nod_1", 4); r.State != "error" || e.rowRec("nod_1", 4).Error != "control_failed" {
		t.Errorf("no open control: %+v", r)
	}
}

func TestSiteAgentErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer *agentv1.CommandResult
		err4   string
	}{
		{"no network", &agentv1.CommandResult{Error: "no_network"}, "no_network"},
		{"control failed", &agentv1.CommandResult{Error: "control_failed"}, "control_failed"},
		{"a failure", &agentv1.CommandResult{Error: "failed"}, "failed"},
		{"bad params", &agentv1.CommandResult{Error: "bad_params"}, "failed"},
		{"a word nobody knows", &agentv1.CommandResult{Error: "something_new"}, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSiteEnv(t)
			e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) { return tc.answer, nil }
			e.runSites("nod_1", "schedule")
			if r := e.siteRow("nod_1", 4); r.State != "error" || e.rowRec("nod_1", 4).Error != tc.err4 {
				t.Errorf("row = %+v, record = %+v", r, e.rowRec("nod_1", 4))
			}
		})
	}
}

func TestNoIPv6IsItsOwnState(t *testing.T) {
	e := newSiteEnv(t)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		if req.Family == 6 {
			return &agentv1.CommandResult{Error: "no_ipv6"}, nil
		}
		return inner(id, req)
	}
	e.runSites("nod_1", "schedule")
	got := e.get("nod_1")
	if got.Results[1].Head.State != "no_ipv6" || got.Results[0].Head.State != "done" || len(got.Results[1].Groups) != 0 {
		t.Errorf("states = %q %q", got.Results[0].Head.State, got.Results[1].Head.State)
	}
	e.advance(40 * time.Hour)
	if got := e.get("nod_1").Results[1].Head.State; got != "no_ipv6" {
		t.Errorf("no IPv6 does not go stale: %q", got)
	}
}

// Sources fail alone: a run that is not answered ends the node's run (the other family would not be either) and stores nothing;
// a run that is cancelled leaves no row and no failure in the log.
func TestNoAnswerAndCancel(t *testing.T) {
	e := newSiteEnv(t)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) { return nil, errors.New("link lost") }
	e.runSites("nod_1", "schedule")
	if rows := mustRows(t, e.regionEnv, "nod_1"); len(rows) != 0 || len(e.link.asked()) != 1 {
		t.Fatalf("rows = %+v after %d commands", rows, len(e.link.asked()))
	}
	if !e.svc.heldOrWaiting("nod_1", kindSiteReach, e.clock().Add(30*time.Minute)) || e.svc.heldOrWaiting("nod_1", kindSiteReach, e.clock().Add(61*time.Minute)) {
		t.Error("the node is not put off for an hour after no answer")
	}

	e = newSiteEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	started := make(chan struct{})
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan struct{})
	go func() {
		e.svc.runNode(ctx, kinds[kindSiteReach], kindSiteReach, e.node("nod_1"), "schedule")
		close(done)
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not end on cancel")
	}
	if rows := mustRows(t, e.regionEnv, "nod_1"); len(rows) != 0 {
		t.Errorf("a cancelled run stored %+v", rows)
	}
	if strings.Contains(e.logs.String(), "no answer") {
		t.Errorf("a cancel is logged as a failure: %s", e.logs.String())
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the schedule, the button and the states a reader sees

func TestTickRunsTheSiteCheckOfADueNodeAndARestartDoesNotRunItAgain(t *testing.T) {
	e := newSiteEnv(t)
	e.svc.link = e.link
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 2 || e.link.asked()[0].Check != "site_reach" {
		t.Fatalf("%d commands, the first %+v", n, e.link.asked()[0].Check)
	}
	e.svc = e.newService() // the panel restarts
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 2 {
		t.Errorf("a restart ran the check again: %d commands", n)
	}
	e.advance(25 * time.Hour) // the next day: due again
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 4 {
		t.Errorf("the next day: %d commands", n)
	}
	// a node whose agent has no site-reach/1 is not asked
	e.advance(25 * time.Hour)
	e.setLive("nod_1", true, agentcap.IPRegion)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	for _, c := range e.link.asked()[4:] {
		if c.Check == "site_reach" {
			t.Error("a site check went to an agent without the capability")
		}
	}
}

func TestButtonRunsTheSiteCheckAndPausesItFor30MinutesAcrossARestart(t *testing.T) {
	e := newSiteEnv(t)
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.State != "queued" || got.Error != "" {
		t.Fatalf("answer = %+v", got)
	}
	e.svc.Wait()
	if r := e.siteRow("nod_1", 4); r.Trigger != "button" || r.State != "done" {
		t.Fatalf("row = %+v", r)
	}
	e.advance(10 * time.Minute)
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != "too_soon" || got.RetryAfterS != 20*60 {
		t.Errorf("a repeat after 10 minutes: %+v", got)
	}
	if h := e.get("nod_1").Results[0].Head; h.RetryAfterS != 20*60 {
		t.Errorf("the head does not tell the pause: %+v", h)
	}
	e.svc = e.newService() // the pause is in the database
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != "too_soon" || got.RetryAfterS != 20*60 {
		t.Errorf("after a restart: %+v", got)
	}
	// the IP region check has its own pause: it is not held by the site check's
	e.setLive("nod_1", true, agentcap.IPRegion, agentcap.SiteReach)
	if got := run(e.regionEnv, "nod_1", "ip_region"); got.State != "queued" {
		t.Errorf("another check: %+v", got)
	}
	e.svc.Wait()
	e.advance(31 * time.Minute)
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.State != "queued" {
		t.Errorf("after the pause: %+v", got)
	}
	e.svc.Wait()
}

func TestButtonRefusalsOfTheSiteCheckSendNothing(t *testing.T) {
	e := newSiteEnv(t)
	e.setLive("nod_1", false, agentcap.SiteReach)
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != "node_offline" || got.State != "" {
		t.Errorf("offline: %+v", got)
	}
	e.setLive("nod_1", true, agentcap.IPRegion) // an agent from before the check
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != "agent_too_old" {
		t.Errorf("an old agent: %+v", got)
	}
	if n := len(e.link.asked()); n != 0 {
		t.Errorf("%d commands were sent by refused requests", n)
	}
	e.setLive("nod_1", true, agentcap.SiteReach)
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		started <- struct{}{}
		<-release
		return inner(id, req)
	}
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.State != "queued" {
		t.Fatalf("answer = %+v", got)
	}
	<-started
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != "busy" {
		t.Errorf("a second press while running: %+v", got)
	}
	if h := e.get("nod_1").Results[0].Head; h.State != "running" {
		t.Errorf("head = %+v", h)
	}
	close(release)
	e.svc.Wait()
	rows, err := e.st.ListAudit(e.ctx, "", 0, 10)
	if err != nil || len(rows) != 1 || rows[0].Action != "node.check_run" {
		t.Fatalf("audit = %+v %v", rows, err)
	}
	var params map[string]string
	if err := json.Unmarshal([]byte(rows[0].Params), &params); err != nil || len(params) != 2 || params["node"] != "nod_1" || params["check"] != "site_reach" {
		t.Errorf("params = %q", rows[0].Params)
	}
}

func TestStatesAReaderSees(t *testing.T) {
	e := newSiteEnv(t)
	if got := e.get("nod_1").Results[0]; got.Head.State != "never_run" || len(got.Groups) != 0 {
		t.Errorf("no row: %+v", got)
	}
	e.runSites("nod_1", "schedule")
	e.advance(37 * time.Hour)
	if got := e.get("nod_1").Results[0].Head.State; got != "stale" {
		t.Errorf("a result of 37 hours: %q", got)
	}
	e.setLive("nod_1", true, agentcap.IPRegion)
	if got := e.get("nod_1").Results[0].Head.State; got != "unsupported" {
		t.Errorf("an agent without the capability: %q", got)
	}
	e.setLive("nod_1", false, agentcap.SiteReach)
	if got := e.get("nod_1").Results[0].Head.State; got != "node_offline" {
		t.Errorf("offline: %q", got)
	}
	e.setLive("nod_1", true, agentcap.SiteReach)
	if _, err := e.svc.GetSiteAccess(e.ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{NodeId: "nod_none"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown node: %v", err)
	}
	if _, err := e.svc.GetSiteAccess(e.ctx, connect.NewRequest(&nodecheckv1.GetSiteAccessRequest{})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("no node: %v", err)
	}
	// an old error is still an error, not stale
	e.advance(time.Hour)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Error: "control_failed"}, nil
	}
	e.runSites("nod_1", "schedule")
	e.advance(40 * time.Hour)
	if h := e.get("nod_1").Results[0].Head; h.State != "error" || h.Error != "control_failed" {
		t.Errorf("head = %+v", h)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the node's address

// Neither the address of the node nor the address it goes out from is in any answer, any log line, any audit row, any record or any
// command the panel sends: the site check never has one. An agent that puts one into its answer is not believed: every word of the
// answer is read from a list.
func TestSiteNoAddressInAnyAnswerLogOrRecord(t *testing.T) {
	e := newSiteEnv(t)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		res, _ := inner(id, req)
		var out map[string]any
		_ = json.Unmarshal([]byte(res.Params["result"]), &out)
		out["egress"] = egressAddr // not in the contract: dropped
		out["sites"] = append(out["sites"].([]any), map[string]any{"id": nodeAddr, "layer": egressAddr, "http": 200, "marker": -1, "rule": nodeAddr},
			map[string]any{"id": "spotify", "layer": "ok", "http": 200, "marker": -1, "rule": egressAddr}) // a rule that is no rule: this entry is dropped
		b, _ := json.Marshal(out)
		return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}}, nil
	}
	e.over["netflix"] = map[string]any{"layer": "body_marker", "marker": 0}
	e.runSites("nod_1", "schedule")
	e.advance(time.Hour)
	e.runSites("nod_1", "ip_changed")
	e.advance(time.Hour)
	run(e.regionEnv, "nod_1", "site_reach")
	e.svc.Wait()
	refused, lost := 0, 0
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		refused++
		return &agentv1.CommandResult{Error: "control_failed"}, nil
	}
	e.advance(time.Hour)
	e.runSites("nod_1", "schedule")
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		lost++
		return nil, errors.New("link lost")
	}
	e.runSites("nod_1", "schedule")
	if refused == 0 || lost == 0 {
		t.Fatalf("the control_failed answer was given %d times and the lost link %d: a path of the test did not run", refused, lost)
	}
	run(e.regionEnv, "nod_1", "site_reach")
	e.svc.Wait()

	var all strings.Builder
	resp := e.get("nod_1")
	b, err := protojson.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	all.Write(b)
	all.WriteString(resp.String())
	for _, r := range []*nodecheckv1.RunNodeCheckResponse{run(e.regionEnv, "nod_1", "site_reach"), run(e.regionEnv, "nod_1", "nonsense")} {
		all.WriteString(protojson.Format(r))
	}
	for _, r := range mustRows(t, e.regionEnv, "nod_1") {
		j, _ := json.Marshal(r)
		all.Write(j)
	}
	rows, err := e.st.R.QueryContext(e.ctx, `SELECT actor, action, params, result, source, ip FROM audit`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var a, b, c, d, f, g string
		if err := rows.Scan(&a, &b, &c, &d, &f, &g); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&all, "%s|%s|%s|%s|%s|%s\n", a, b, c, d, f, g)
		n++
	}
	if n == 0 {
		t.Fatal("no audit rows: the test does not look at them")
	}
	all.WriteString(e.logs.String())
	for _, c := range e.link.asked() {
		all.WriteString(c.String())
		if c.Check != "site_reach" {
			t.Errorf("a command of another check: %s", c.Check)
		}
	}
	out := all.String()
	if len(out) < 4000 {
		t.Fatalf("the test looked at only %d bytes", len(out))
	}
	for _, secret := range []string{nodeAddr, egressAddr, "2001:db8::77", "203.0.113"} {
		if i := strings.Index(out, secret); i >= 0 {
			t.Errorf("%q is in the output: ...%s...", secret, out[max(0, i-60):min(len(out), i+60)])
		}
	}
	if !strings.Contains(e.logs.String(), "node check") {
		t.Error("the test's log is empty: it proves nothing")
	}
	// the dropped entry did not make a site unknown that the agent had answered well
	if s := resultOfSite(groupOf(e.get("nod_1").Results[0], "geo_restricted"), "spotify"); s == nil || s.Verdict != "available" {
		t.Errorf("spotify = %+v", s)
	}
}
