//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

func sourcesOfGroup(rec record, group string) map[string]srcRec {
	m := map[string]srcRec{}
	for _, s := range rec.Sources {
		if s.Group == group {
			m[s.ID] = s
		}
	}
	return m
}

func TestTally(t *testing.T) {
	src := func(group, country, reason string) srcRec {
		return srcRec{ID: country + reason, Group: group, Country: country, Reason: reason}
	}
	// a clear winner, one dissenter, one that did not answer, one that has no IPv6 (not asked, so not in the total)
	got := tally([]srcRec{
		src("geo_db", "NL", "ok"), src("geo_db", "NL", "ok"), src("geo_db", "DE", "ok"), src("geo_db", "", "no_answer"), src("geo_db", "", "unsupported_family"), src("services", "FR", "ok"),
	}, "geo_db")
	if got.consensus != "NL" || got.votes != 2 || got.answered != 3 || got.total != 4 || got.dissent["DE"] != 1 {
		t.Errorf("tally = %+v", got)
	}
	// a tie has no consensus and every country is a dissent
	tie := tally([]srcRec{src("geo_db", "NL", "ok"), src("geo_db", "DE", "ok")}, "geo_db")
	if tie.consensus != "" || tie.votes != 1 || tie.answered != 2 || len(tie.dissent) != 2 {
		t.Errorf("a tie: %+v", tie)
	}
	// nobody answered
	none := tally([]srcRec{src("geo_db", "", "limited")}, "geo_db")
	if none.consensus != "" || none.answered != 0 || none.total != 1 {
		t.Errorf("no answers: %+v", none)
	}
}

func TestRunStoresVotesOfSourcesAndOfThePanel(t *testing.T) {
	e := newRegionEnv(t)
	e.over["ipinfo"] = answer{Country: "DE"}
	e.over["geojs"] = answer{Country: "DE"}
	e.over["ip_api"] = answer{Country: "NL", Anon: "no", Type: "hosting"}
	e.over["ipapi_co"] = answer{Reason: "no_answer"}
	e.runBoth("nod_1", "schedule")

	row := e.row("nod_1", 4)
	if row.State != "partial" || row.Trigger != "schedule" || row.AtUnix != e.clock().Unix() || row.StartedUnix != e.clock().Unix() {
		t.Fatalf("row = %+v", row)
	}
	if row.AddrTag != addrTag(nodeAddr) || len(row.AddrTag) != 16 {
		t.Errorf("addr_tag = %q", row.AddrTag)
	}
	rec := e.rec("nod_1", 4)
	geo := sourcesOfGroup(rec, "geo_db")
	if geo["ipinfo"].Country != "DE" || geo["ipapi_co"].Reason != "no_answer" || geo[sourceIPtoASN].Country != "NL" || geo[sourceDBIP].Country != "NL" {
		t.Errorf("geo_db sources = %+v", geo)
	}
	if geo[sourceIPtoASN].Kind != "offline" || geo["cloudflare"].Kind != "online" {
		t.Errorf("kinds: %+v / %+v", geo[sourceIPtoASN], geo["cloudflare"])
	}
	if rec.ASN != 64500 || rec.Org != "Example Hosting Ltd" || rec.IPType != "hosting" || rec.Anon != "no" {
		t.Errorf("asn, org, type, anon = %d %q %q %q", rec.ASN, rec.Org, rec.IPType, rec.Anon)
	}
	if rec.NodeEgress {
		t.Error("the node goes out from another address than the panel lists, but node_egress is true")
	}

	resp := e.get("nod_1")
	r4 := resp.Results[0]
	// 9 online geo sources (ipapi_co silent) + 2 offline: NL by 8 of 10
	if g := r4.GeoDb; g.Consensus != "NL" || g.Votes != 8 || g.Answered != 10 || g.Total != 11 || g.Dissent["DE"] != 2 || g.MatchDeclared != "match" {
		t.Errorf("geo_db = %+v", g)
	}
	if r4.Head.State != "partial" || r4.Head.Check != "ip_region" || r4.Head.Family != 4 || r4.Head.AgentCap != agentcap.IPRegion {
		t.Errorf("head = %+v", r4.Head)
	}
	if r4.Asn.Number != 64500 || r4.Asn.IpType != "hosting" || r4.Reputation.Anonymizer != "no" {
		t.Errorf("asn, reputation = %+v %+v", r4.Asn, r4.Reputation)
	}
	if resp.DeclaredCountry != "NL" || resp.NodeName != "ams1" {
		t.Errorf("node = %q %q", resp.NodeName, resp.DeclaredCountry)
	}

	// the declared country is compared at read time
	e.setCountry("nod_1", "DE")
	if g := e.get("nod_1").Results[0].GeoDb; g.MatchDeclared != "mismatch" {
		t.Errorf("declared DE, seen NL: %q", g.MatchDeclared)
	}
	e.setCountry("nod_1", "")
	if g := e.get("nod_1").Results[0].GeoDb; g.MatchDeclared != "unknown" {
		t.Errorf("no declared country: %q", g.MatchDeclared)
	}
}

func TestEveryRequestedSourceIsInTheRecord(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	for _, fam := range []int64{4, 6} {
		rec := e.rec("nod_1", fam)
		seen := map[string]bool{}
		for _, s := range rec.Sources {
			seen[s.ID] = true
		}
		for _, f := range rec.Flags {
			seen[f.ID] = true
		}
		for _, in := range nodecheck.Sources() {
			if !seen[in.ID] {
				t.Errorf("family %d: source %s is neither answered nor explained", fam, in.ID)
			}
		}
	}
	// IPv6: a source without IPv6 is not asked and says why
	v6 := e.rec("nod_1", 6)
	for _, in := range nodecheck.Sources() {
		if in.V6 {
			continue
		}
		var reason string
		for _, s := range v6.Sources {
			if s.ID == in.ID {
				reason = s.Reason
			}
		}
		for _, f := range v6.Flags {
			if f.ID == in.ID {
				reason = f.Reason
			}
		}
		if reason != "unsupported_family" {
			t.Errorf("%s on IPv6: reason %q, want unsupported_family", in.ID, reason)
		}
	}
	for _, c := range e.link.asked() {
		if c.Family == 6 {
			for _, id := range c.Sources {
				if !knownSources()[id].V6 {
					t.Errorf("%s was asked on IPv6", id)
				}
			}
		}
	}
}

func TestAnAnswerIsReadStrictly(t *testing.T) {
	known := knownSources()
	asked := []string{"cloudflare", "ipinfo", "netflix", "google"}
	good := `{"egress":"203.0.113.77","sources":[{"id":"cloudflare","country":"NL","reason":"ok","ms":50}]}`
	if p, err := parseAgentResult(good, asked, known); err != nil || len(p.srcs) != 1 || p.srcs[0].Country != "NL" {
		t.Fatalf("a good answer: %+v %v", p, err)
	}
	for name, bad := range map[string]string{
		"over 64 KB": `{"egress":"","sources":[],"x":"` + strings.Repeat("a", 65<<10) + `"}`,
		"not JSON":   `<html>`,
		"empty":      ``,
	} {
		if _, err := parseAgentResult(bad, asked, known); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	p, err := parseAgentResult(`{"sources":[
		{"id":"unknown_source","country":"NL","reason":"ok"},
		{"id":"cloudflare","country":"NL","reason":"ok"},
		{"id":"cloudflare","country":"DE","reason":"ok"},
		{"id":"ipinfo","country":"nl","reason":"ok","ms":99999999},
		{"id":"geojs","country":"NL","reason":"ok"},
		{"id":"netflix","value":"maybe","reason":"ok"},
		{"id":"google","country":"NL","reason":"some new word"}
	]}`, asked, known)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]srcRec{}
	for _, s := range p.srcs {
		by[s.ID] = s
	}
	if _, ok := by["unknown_source"]; ok {
		t.Error("an unknown id was kept")
	}
	if _, ok := by["geojs"]; ok {
		t.Error("an id that was not asked was kept")
	}
	if by["cloudflare"].Country != "NL" {
		t.Errorf("a repeated id: the first answer must stay: %+v", by["cloudflare"])
	}
	if s := by["ipinfo"]; s.Reason != "parser_broken" || s.Country != "" || s.MS != maxMS {
		t.Errorf("a country that is not two capitals: %+v", s)
	}
	if _, ok := by["google"]; ok {
		t.Error("a reason that is not in the vocabulary was kept")
	}
	if len(p.flags) != 1 || p.flags[0].Reason != "parser_broken" || p.flags[0].Value != "" {
		t.Errorf("a flag value that is not one of the three: %+v", p.flags)
	}
}

func TestAnAnswerThatIsNotTheChecksFailsTheRunAndKeepsTheRecord(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	before := e.row("nod_1", 4)
	e.advance(25 * time.Hour)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": strings.Repeat("x", 70<<10)}}, nil
	}
	e.runBoth("nod_1", "schedule")
	after := e.row("nod_1", 4)
	if after.State != "error" || after.AtUnix <= before.AtUnix {
		t.Fatalf("row = %+v", after)
	}
	rec := e.rec("nod_1", 4)
	if rec.Error != "failed" || len(rec.Sources) == 0 || rec.ASN != 64500 {
		t.Errorf("the error row must keep the earlier data: %+v", rec)
	}
	if st := e.get("nod_1").Results[0].Head; st.State != "error" || st.Error != "failed" {
		t.Errorf("head = %+v", st)
	}
}

func TestAgentErrors(t *testing.T) {
	cases := []struct {
		name      string
		answer    *agentv1.CommandResult
		state4    string
		err4      string
		stored6   bool
		stateOf6  string
		wantCalls int
	}{
		{"no network", &agentv1.CommandResult{Error: "no_network"}, "error", "no_network", true, "error", 2},
		{"control failed", &agentv1.CommandResult{Error: "control_failed"}, "error", "control_failed", true, "error", 2},
		{"a failure", &agentv1.CommandResult{Error: "failed"}, "error", "failed", true, "error", 2},
		{"bad params", &agentv1.CommandResult{Error: "bad_params"}, "error", "failed", true, "error", 2},
		{"a word nobody knows", &agentv1.CommandResult{Error: "something_new"}, "error", "failed", true, "error", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRegionEnv(t)
			e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) { return tc.answer, nil }
			e.runBoth("nod_1", "schedule")
			r4, r6 := e.row("nod_1", 4), e.row("nod_1", 6)
			if r4.State != tc.state4 || e.rec("nod_1", 4).Error != tc.err4 || r6.State != tc.stateOf6 {
				t.Errorf("rows = %+v / %+v", r4, r6)
			}
			if n := len(e.link.asked()); n != tc.wantCalls {
				t.Errorf("%d commands", n)
			}
		})
	}
}

func TestNoIPv6IsStoredAsItsOwnState(t *testing.T) {
	e := newRegionEnv(t)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		if req.Family == 6 {
			return &agentv1.CommandResult{Error: "no_ipv6"}, nil
		}
		return inner(id, req)
	}
	e.runBoth("nod_1", "schedule")
	if r := e.row("nod_1", 6); r.State != "no_ipv6" {
		t.Fatalf("v6 row = %+v", r)
	}
	resp := e.get("nod_1")
	if resp.Results[1].Head.State != "no_ipv6" || resp.Results[0].Head.State != "done" {
		t.Errorf("states = %q %q", resp.Results[0].Head.State, resp.Results[1].Head.State)
	}
	// an IPv6 row that says no_ipv6 is a row: the node is not due again for it today
	if _, due := dueFor(e.node("nod_1"), mustRows(t, e, "nod_1"), e.clock(), 24*time.Hour); due {
		t.Error("a node with no IPv6 is due right after its run")
	}
}

func mustRows(t *testing.T, e *regionEnv, id string) []store.NodeCheckRow {
	t.Helper()
	rows, err := e.st.NodeChecks(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestNoAnswerStoresNothingAndRetriesLater(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) { return nil, errors.New("link lost") }
	e.runBoth("nod_1", "schedule")
	if rows := mustRows(t, e, "nod_1"); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
	if n := len(e.link.asked()); n != 1 {
		t.Errorf("an unanswered family must end the run: %d commands", n)
	}
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(30*time.Minute)) {
		t.Error("the node is not put off after no answer")
	}
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(61*time.Minute)) {
		t.Error("the node is put off for more than an hour")
	}
	// "busy" is retried sooner
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Error: "busy"}, nil
	}
	e.svc = e.newService()
	e.runBoth("nod_1", "schedule")
	if rows := mustRows(t, e, "nod_1"); len(rows) != 0 {
		t.Fatalf("busy stored rows: %+v", rows)
	}
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(11*time.Minute)) {
		t.Error("busy is put off for more than 10 minutes")
	}
}

func TestCancelEndsTheRunWithoutARow(t *testing.T) {
	e := newRegionEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	started := make(chan struct{})
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	done := make(chan struct{})
	go func() {
		e.svc.runNode(ctx, kinds[kindIPRegion], kindIPRegion, e.node("nod_1"), "schedule")
		close(done)
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not end on cancel")
	}
	if rows := mustRows(t, e, "nod_1"); len(rows) != 0 {
		t.Errorf("a cancelled run stored %+v", rows)
	}
	if strings.Contains(e.logs.String(), "no answer") {
		t.Errorf("a cancel is logged as a failure: %s", e.logs.String())
	}
}

func TestLimitedSourceIsPausedForADayAndSurvivesARestart(t *testing.T) {
	e := newRegionEnv(t)
	e.over["ipapi_co"] = answer{Reason: "limited"}
	e.runBoth("nod_1", "schedule")
	if got := e.rec("nod_1", 4).Pause["ipapi_co"]; got != e.clock().Add(24*time.Hour).Unix() {
		t.Fatalf("paused until %d", got)
	}
	// the next day's run (the day is almost over: the pause is, too) asks again after a restart
	e.svc = e.newService()
	e.advance(12 * time.Hour)
	e.link.calls = nil
	e.runBoth("nod_1", "schedule")
	if slices.Contains(e.link.asked()[0].Sources, "ipapi_co") {
		t.Error("a limited source was asked within 24 hours, after a restart")
	}
	rec := e.rec("nod_1", 4)
	if s := sourcesOfGroup(rec, "geo_db")["ipapi_co"]; s.Reason != "limited" {
		t.Errorf("the paused source must show why: %+v", s)
	}
	if rec.Pause["ipapi_co"] == 0 {
		t.Error("the pause was not carried over")
	}
	e.advance(13 * time.Hour)
	e.over["ipapi_co"] = answer{Country: "NL"}
	e.link.calls = nil
	e.runBoth("nod_1", "schedule")
	if !slices.Contains(e.link.asked()[0].Sources, "ipapi_co") {
		t.Error("the source is not asked again after the pause")
	}
	if rec := e.rec("nod_1", 4); rec.Pause["ipapi_co"] != 0 || sourcesOfGroup(rec, "geo_db")["ipapi_co"].Reason != "ok" {
		t.Errorf("the pause was not released: %+v", rec.Pause)
	}
}

func TestBrokenParserIsAskedOnceADay(t *testing.T) {
	e := newRegionEnv(t)
	e.over["geojs"] = answer{Reason: "parser_broken"}
	for i := 1; i <= 3; i++ {
		e.link.calls = nil
		e.runBoth("nod_1", "schedule")
		if !slices.Contains(e.link.asked()[0].Sources, "geojs") {
			t.Fatalf("run %d: a source that broke less than 3 times is not asked", i)
		}
		e.advance(time.Hour)
	}
	if e.rec("nod_1", 4).Fail["geojs"] != 3 {
		t.Fatalf("fail streak = %d", e.rec("nod_1", 4).Fail["geojs"])
	}
	e.link.calls = nil
	e.runBoth("nod_1", "button")
	if slices.Contains(e.link.asked()[0].Sources, "geojs") {
		t.Error("a source that broke 3 times in a row is asked again within the day")
	}
	if s := sourcesOfGroup(e.rec("nod_1", 4), "geo_db")["geojs"]; s.Reason != "parser_broken" {
		t.Errorf("a broken source must show it: %+v", s)
	}
	e.advance(24 * time.Hour)
	e.link.calls = nil
	e.over["geojs"] = answer{Country: "NL"}
	e.runBoth("nod_1", "schedule")
	if !slices.Contains(e.link.asked()[0].Sources, "geojs") {
		t.Error("a broken source is not asked after a day")
	}
	if e.rec("nod_1", 4).Fail["geojs"] != 0 {
		t.Error("a good answer must clear the fail streak")
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the alerts

func conds(e *regionEnv) map[string]map[string]string {
	e.t.Helper()
	out := map[string]map[string]string{}
	for _, c := range e.svc.Conditions(e.ctx) {
		out[c.Kind+"|"+c.NodeID+"|"+c.Subject] = c.Params
	}
	return out
}

func TestCountryMismatchOpensAfterTwoRunsAndClosesAfterTwoGood(t *testing.T) {
	e := newRegionEnv(t)
	e.setCountry("nod_1", "DE") // the node is set to DE; every source says NL
	step := func(want bool, why string) {
		t.Helper()
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
		c := conds(e)["ip_country_mismatch|nod_1|v4"]
		if (c != nil) != want {
			t.Fatalf("%s: alert open = %v, want %v (record: %+v)", why, c != nil, want, e.rec("nod_1", 4))
		}
	}
	step(false, "after one bad run")
	if g := e.get("nod_1").Results[0].GeoDb; g.MismatchStreak != 1 || g.AlertOpen || g.MatchDeclared != "mismatch" {
		t.Errorf("after one run: %+v", g)
	}
	step(true, "after two bad runs")
	if g := e.get("nod_1").Results[0].GeoDb; g.MismatchStreak != 2 || !g.AlertOpen {
		t.Errorf("after two runs: %+v", g)
	}
	c := conds(e)["ip_country_mismatch|nod_1|v4"]
	if c["seen"] != "NL" || c["declared"] != "DE" || c["family"] != "4" || c["votes"] != "11" || c["answered"] != "11" {
		t.Errorf("params = %v", c)
	}
	e.setCountry("nod_1", "NL")
	if g := e.get("nod_1").Results[0].GeoDb; g.MismatchStreak != 0 || !g.AlertOpen {
		t.Errorf("the streak is read against the declared country now: %+v", g)
	}
	step(true, "after one good run")
	step(false, "after two good runs")
	// a row older than 36 hours opens nothing, though the counters say so
	e.setCountry("nod_1", "DE")
	step(false, "after one bad run again")
	step(true, "after two bad runs again")
	e.advance(37 * time.Hour)
	if len(conds(e)) != 0 {
		t.Errorf("a stale row keeps an alert: %v", conds(e))
	}
}

func TestMismatchNeedsAConsensusAndADeclaredCountry(t *testing.T) {
	e := newRegionEnv(t)
	e.setCountry("nod_1", "")
	for i := 0; i < 3; i++ {
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
	}
	if len(conds(e)) != 0 {
		t.Errorf("a node with no declared country opened %v", conds(e))
	}
	e.setCountry("nod_1", "DE")
	// no consensus: a tie of the two panel votes against two sources, the rest silent
	for _, in := range nodecheck.Sources() {
		e.over[in.ID] = answer{Reason: "no_answer"}
	}
	e.over["cloudflare"], e.over["ipinfo"] = answer{Country: "FR"}, answer{Country: "FR"}
	e.asnCountry = "NL"
	for i := 0; i < 3; i++ {
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
	}
	if g := e.get("nod_1").Results[0].GeoDb; g.Consensus != "" {
		t.Fatalf("setup: expected a tie, got %+v", g)
	}
	if len(conds(e)) != 0 {
		t.Errorf("a tie opened %v", conds(e))
	}
}

func TestServiceFlagLost(t *testing.T) {
	e := newRegionEnv(t)
	run := func() { e.runBoth("nod_1", "schedule"); e.advance(time.Hour) }
	run() // netflix yes: it was good
	if len(conds(e)) != 0 {
		t.Fatalf("alerts after a good run: %v", conds(e))
	}
	e.over["netflix"] = answer{Value: "no"}
	run()
	if len(conds(e)) != 0 {
		t.Fatalf("one bad run opened %v", conds(e))
	}
	run()
	c := conds(e)["ip_service_flag_lost|nod_1|netflix/v4"]
	if c["flag"] != "netflix" || c["family"] != "4" {
		t.Fatalf("alerts = %v", conds(e))
	}
	// an answer that is not an answer does not count as the service coming back
	e.over["netflix"] = answer{Reason: "no_answer"}
	run()
	if conds(e)["ip_service_flag_lost|nod_1|netflix/v4"] == nil {
		t.Error("a silent source closed the alert")
	}
	e.over["netflix"] = answer{Value: "yes"}
	run()
	if len(conds(e)) != 0 {
		t.Errorf("the alert stays after the service came back: %v", conds(e))
	}
	// a flag that never worked is not "lost", and a captcha is bad news
	e2 := newRegionEnv(t)
	e2.over["chatgpt"] = answer{Value: "no"}
	for i := 0; i < 3; i++ {
		e2.runBoth("nod_1", "schedule")
		e2.advance(time.Hour)
	}
	if len(conds(e2)) != 0 {
		t.Errorf("a flag that never worked opened %v", conds(e2))
	}
	e3 := newRegionEnv(t)
	e3.runBoth("nod_1", "schedule") // search_captcha no = good
	e3.over["search_captcha"] = answer{Value: "yes"}
	for i := 0; i < 2; i++ {
		e3.advance(time.Hour)
		e3.runBoth("nod_1", "schedule")
	}
	if conds(e3)["ip_service_flag_lost|nod_1|search_captcha/v4"] == nil {
		t.Errorf("a captcha that appeared opened %v", conds(e3))
	}
}

func TestFlagPolarity(t *testing.T) {
	for _, tc := range []struct{ id, value, want string }{
		{"search_captcha", "no", "good"}, {"search_captcha", "yes", "bad"},
		{"netflix", "yes", "good"}, {"netflix", "originals_only", "bad"}, {"netflix", "no", "bad"},
		{"chatgpt", "yes", "good"}, {"chatgpt", "", ""}, {"unknown_flag", "yes", ""},
	} {
		if got := flagGood(tc.id, tc.value); got != tc.want {
			t.Errorf("flagGood(%s, %q) = %q, want %q", tc.id, tc.value, got, tc.want)
		}
	}
	// every flag of the agent's table has a polarity
	for _, in := range nodecheck.Sources() {
		if in.Group == nodecheck.Flags && goodValue[in.ID] == "" {
			t.Errorf("flag %s has no good value", in.ID)
		}
	}
}

func TestConsensusChangeIsRecordedAndPruned(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	if ch, _ := e.st.NodeCheckChanges(e.ctx, "nod_1", 0); len(ch) != 0 {
		t.Fatalf("the first result is not a change: %+v", ch)
	}
	e.advance(25 * time.Hour)
	e.country, e.asnCountry = "DE", "DE"
	e.runBoth("nod_1", "schedule")
	resp := e.get("nod_1")
	// a change of each family; the order is newest first
	byFamily := map[uint32]*nodecheckv1.CountryChange{}
	for _, c := range resp.Changes {
		byFamily[c.Family] = c
	}
	if len(resp.Changes) != 2 || byFamily[4] == nil || byFamily[4].OldCountry != "NL" || byFamily[4].NewCountry != "DE" || byFamily[4].AtUnix != e.clock().Unix() {
		t.Fatalf("changes = %+v", resp.Changes)
	}
	// no consensus in between is not a change; the same country again is not either
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if got := e.get("nod_1").Changes; len(got) != 2 {
		t.Errorf("changes = %+v", got)
	}
	// after 30 days the row is dropped by the daily prune
	e.advance(31 * 24 * time.Hour)
	e.svc.prune(e.ctx)
	if got, _ := e.st.NodeCheckChanges(e.ctx, "nod_1", 0); len(got) != 0 {
		t.Errorf("rows after the prune: %+v", got)
	}
}

func TestSplitBetweenFamilies(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	if got := e.get("nod_1").V4V6Split; got != 0 {
		t.Errorf("same country on both families: split = %d", got)
	}
	// the sources that have IPv6 see another country on it
	e.countryV6 = "FR"
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	r := e.get("nod_1")
	if r.Results[0].GeoDb.Consensus != "NL" || r.Results[1].GeoDb.Consensus != "FR" || r.V4V6Split < 2 {
		t.Errorf("v4 %q, v6 %q, split %d", r.Results[0].GeoDb.Consensus, r.Results[1].GeoDb.Consensus, r.V4V6Split)
	}
	// the count is the sources that answered on both and differ: the same sources answering FR on v6 and NL on v4
	both := 0
	v4 := map[string]bool{}
	for _, g := range []*nodecheckv1.VoteGroup{r.Results[0].GeoDb, r.Results[0].Services} {
		for _, s := range g.Sources {
			v4[s.Id] = s.Reason == "ok"
		}
	}
	for _, g := range []*nodecheckv1.VoteGroup{r.Results[1].GeoDb, r.Results[1].Services} {
		for _, s := range g.Sources {
			if s.Reason == "ok" && v4[s.Id] && s.Country == "FR" {
				both++
			}
		}
	}
	if int(r.V4V6Split) != both {
		t.Errorf("split = %d, sources that answered on both with another country = %d", r.V4V6Split, both)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the schedule

func TestSlotIsStablePerNodeAndOncePerDay(t *testing.T) {
	now := time.Unix(1_791_100_000, 0)
	a, b := slotStart("nod_1", now), slotStart("nod_2", now)
	if a == b {
		t.Error("two nodes have the same slot")
	}
	for _, id := range []string{"nod_1", "nod_2", "nod_3"} {
		s := slotStart(id, now)
		if s > now.Unix() || now.Unix()-s >= 86400 {
			t.Errorf("%s: slot %d is not within the last day of %d", id, s, now.Unix())
		}
		if got := slotStart(id, time.Unix(s, 0)); got != s {
			t.Errorf("%s: the start of a slot is in the next slot", id)
		}
		if got := slotStart(id, time.Unix(s-1, 0)); got != s-86400 {
			t.Errorf("%s: the second before a slot is not in the day before", id)
		}
	}
}

func TestDueFor(t *testing.T) {
	n := store.NodeRow{ID: "nod_1", Address: nodeAddr}
	now := time.Unix(1_791_100_000, 0)
	slot := slotStart("nod_1", now)
	row := func(fam, at int64, tag string) store.NodeCheckRow {
		return store.NodeCheckRow{NodeID: "nod_1", Kind: kindIPRegion, Family: fam, AtUnix: at, AddrTag: tag}
	}
	tag := addrTag(nodeAddr)
	fresh := []store.NodeCheckRow{row(4, slot+60, tag), row(6, slot+60, tag)}
	if _, due := dueFor(n, nil, now, 24*time.Hour); !due {
		t.Error("a node with no result is not due")
	}
	if _, due := dueFor(n, fresh, now, 24*time.Hour); due {
		t.Error("a node with results of today's slot is due")
	}
	if _, due := dueFor(n, []store.NodeCheckRow{row(4, slot+60, tag)}, now, 24*time.Hour); !due {
		t.Error("a node with one family is not due for the other")
	}
	old := []store.NodeCheckRow{row(4, slot-1, tag), row(6, slot+60, tag)}
	if trig, due := dueFor(n, old, now, 24*time.Hour); !due || trig != "schedule" {
		t.Errorf("a result from before the slot: %q %v", trig, due)
	}
	if trig, due := dueFor(n, []store.NodeCheckRow{row(4, slot+60, "0123456789abcdef"), row(6, slot+60, tag)}, now, 24*time.Hour); !due || trig != "ip_changed" {
		t.Errorf("a changed address: %q %v", trig, due)
	}
}

func TestTickStartsDueNodesAndARestartDoesNotRunAgain(t *testing.T) {
	e := newRegionEnv(t)
	e.addNode("nod_2", "fra1", "198.51.100.5", "DE")
	e.addNode("nod_off", "off", "198.51.100.6", "DE")
	e.setLive("nod_off", false)
	e.addNode("nod_old", "old", "198.51.100.7", "DE")
	e.setLive("nod_old", true) // connected, but the agent lists no capability
	if _, err := e.st.W.ExecContext(e.ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_pending', 'p', '198.51.100.8', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	e.svc.tick(e.ctx)
	e.svc.Wait()
	asked := map[string]bool{}
	for _, id := range []string{"nod_1", "nod_2", "nod_off", "nod_old", "nod_pending"} {
		rows := mustRows(t, e, id)
		asked[id] = len(rows) > 0
	}
	if !asked["nod_1"] || !asked["nod_2"] || asked["nod_off"] || asked["nod_old"] || asked["nod_pending"] {
		t.Fatalf("nodes that ran: %v", asked)
	}
	n := len(e.link.asked())

	// a panel that restarts inside the day does not start the checks again
	e.svc = e.newService()
	e.advance(10 * time.Minute)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n {
		t.Errorf("a restart started %d more commands", got-n)
	}
	// the next day it does
	e.advance(25 * time.Hour)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if got := len(e.link.asked()); got != n+4 {
		t.Errorf("the next day: %d more commands, want 4", got-n)
	}
	if r := e.row("nod_1", 4); r.Trigger != "schedule" {
		t.Errorf("trigger = %q", r.Trigger)
	}
}

func TestChangedAddressRunsAgainWithItsOwnTrigger(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.advance(time.Hour)
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 2 {
		t.Fatalf("the node ran again with no reason: %d commands", n)
	}
	e.setAddress("nod_1", "203.0.113.99")
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 4 {
		t.Fatalf("a changed address did not start a run: %d commands", n)
	}
	r := e.row("nod_1", 4)
	if r.Trigger != "ip_changed" || r.AddrTag != addrTag("203.0.113.99") {
		t.Errorf("row = %+v", r)
	}
}

func TestAtMostTwoRunsOfTheFleetAtOnce(t *testing.T) {
	e := newRegionEnv(t)
	for i := 2; i <= 5; i++ {
		e.addNode(fmt.Sprintf("nod_%d", i), fmt.Sprintf("n%d", i), fmt.Sprintf("198.51.100.%d", i), "NL")
	}
	release := make(chan struct{})
	running := make(chan string, 10)
	inner := e.link.handler
	var peak, now int
	var mu = e.link
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		mu.mu.Lock()
		now++
		peak = max(peak, now)
		mu.mu.Unlock()
		running <- id
		<-release
		mu.mu.Lock()
		now--
		mu.mu.Unlock()
		return inner(id, req)
	}
	e.svc.tick(e.ctx)
	<-running
	<-running
	select {
	case id := <-running:
		t.Fatalf("a third run started: %s", id)
	case <-time.After(300 * time.Millisecond):
	}
	// the node that waits for a place is queued; the two that run are running
	states := map[string]int{}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("nod_%d", i)
		states[e.get(id).Results[0].Head.State]++
	}
	if states["running"] != 2 || states["queued"] != 3 {
		t.Errorf("states = %v", states)
	}
	close(release)
	e.svc.Wait()
	if peak > maxFleetRuns {
		t.Errorf("%d runs at once", peak)
	}
	for i := 1; i <= 5; i++ {
		e.row(fmt.Sprintf("nod_%d", i), 4)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the button

func run(e *regionEnv, node, check string) *nodecheckv1.RunNodeCheckResponse {
	e.t.Helper()
	r, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: node, Check: check}))
	if err != nil {
		e.t.Fatalf("RunNodeCheck: %v", err)
	}
	return r.Msg
}

func TestButtonRefusalsComeInOrderAndSendNothing(t *testing.T) {
	e := newRegionEnv(t)
	if got := run(e, "nod_1", "nonsense"); got.Error != "unsupported_check" {
		t.Errorf("an unknown check: %+v", got)
	}
	e.setLive("nod_1", false, agentcap.IPRegion)
	if got := run(e, "nod_1", "ip_region"); got.Error != "node_offline" || got.State != "" {
		t.Errorf("offline: %+v", got)
	}
	e.setLive("nod_1", true)
	if got := run(e, "nod_1", "ip_region"); got.Error != "agent_too_old" {
		t.Errorf("an agent without the capability: %+v", got)
	}
	e.setLive("nod_1", false)
	if got := run(e, "nod_1", "ip_region"); got.Error != "node_offline" {
		t.Errorf("offline wins over an old agent: %+v", got)
	}
	if n := len(e.link.asked()); n != 0 {
		t.Errorf("%d commands were sent by refused requests", n)
	}
	if _, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: "nod_none", Check: "ip_region"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown node: %v", err)
	}
	if _, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{Check: "ip_region"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("no node: %v", err)
	}
	if rows, _ := e.st.ListAudit(e.ctx, "", 0, 10); len(rows) != 0 {
		t.Errorf("a refused request was audited: %+v", rows)
	}
}

func TestButtonStartsARunAndPausesItsRepeat(t *testing.T) {
	e := newRegionEnv(t)
	got := run(e, "nod_1", "ip_region")
	if got.State != "queued" || got.Error != "" {
		t.Fatalf("answer = %+v", got)
	}
	e.svc.Wait()
	r := e.row("nod_1", 4)
	if r.Trigger != "button" || r.State != "done" {
		t.Fatalf("row = %+v", r)
	}
	e.advance(3 * time.Minute)
	got = run(e, "nod_1", "ip_region")
	if got.Error != "too_soon" || got.RetryAfterS != 7*60 {
		t.Errorf("a repeat after 3 minutes: %+v", got)
	}
	if h := e.get("nod_1").Results[0].Head; h.RetryAfterS != 7*60 {
		t.Errorf("the head does not tell the pause: %+v", h)
	}
	// the pause is in the database: a restart keeps it
	e.svc = e.newService()
	if got := run(e, "nod_1", "ip_region"); got.Error != "too_soon" || got.RetryAfterS != 7*60 {
		t.Errorf("after a restart: %+v", got)
	}
	e.advance(7 * time.Minute)
	if got := run(e, "nod_1", "ip_region"); got.State != "queued" {
		t.Errorf("after the pause: %+v", got)
	}
	e.svc.Wait()
}

func TestButtonWhileRunningIsBusy(t *testing.T) {
	e := newRegionEnv(t)
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		started <- struct{}{}
		<-release
		return inner(id, req)
	}
	if got := run(e, "nod_1", "ip_region"); got.State != "queued" {
		t.Fatalf("answer = %+v", got)
	}
	<-started
	if got := run(e, "nod_1", "ip_region"); got.Error != "busy" {
		t.Errorf("a second press while running: %+v", got)
	}
	if h := e.get("nod_1").Results[0].Head; h.State != "running" {
		t.Errorf("head = %+v", h)
	}
	// the scheduler leaves a node that runs alone
	e.svc.tick(e.ctx)
	close(release)
	e.svc.Wait()
	if n := len(e.link.asked()); n != 2 {
		t.Errorf("%d commands for one node", n)
	}
}

func TestButtonIsAudited(t *testing.T) {
	e := newRegionEnv(t)
	run(e, "nod_1", "ip_region")
	e.svc.Wait()
	rows, err := e.st.ListAudit(e.ctx, "", 0, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("audit = %+v %v", rows, err)
	}
	if rows[0].Action != "node.check_run" || rows[0].Result != "ok" {
		t.Errorf("row = %+v", rows[0])
	}
	var params map[string]string
	if err := json.Unmarshal([]byte(rows[0].Params), &params); err != nil || len(params) != 2 || params["node"] != "nod_1" || params["check"] != "ip_region" {
		t.Errorf("params = %q", rows[0].Params)
	}
}

func TestNodeBecomesOfflineOrUnsupportedOnRead(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.advance(37 * time.Hour)
	if got := e.get("nod_1").Results[0].Head.State; got != "stale" {
		t.Errorf("a result of 37 hours: %q", got)
	}
	e.setLive("nod_1", true)
	if got := e.get("nod_1").Results[0].Head.State; got != "unsupported" {
		t.Errorf("agent without the capability: %q", got)
	}
	e.setLive("nod_1", false, agentcap.IPRegion)
	if got := e.get("nod_1").Results[0].Head.State; got != "node_offline" {
		t.Errorf("offline: %q", got)
	}
	e.setLive("nod_1", true, agentcap.IPRegion)
	if got := e.get("nod_1").Results[0].Head.State; got != "stale" {
		t.Errorf("online again: %q", got)
	}
	e2 := newRegionEnv(t)
	if got := e2.get("nod_1").Results[0].Head.State; got != "never_run" {
		t.Errorf("no row: %q", got)
	}
	if _, err := e2.svc.GetIpRegion(e2.ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: "nod_none"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown node: %v", err)
	}
}

func TestErrorOutranksStaleAndPartial(t *testing.T) {
	e := newRegionEnv(t)
	e.over["ipapi_co"] = answer{Reason: "no_answer"}
	e.runBoth("nod_1", "schedule")
	if got := e.get("nod_1").Results[0].Head.State; got != "partial" {
		t.Errorf("state = %q", got)
	}
	e.advance(25 * time.Hour)
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Error: "no_network"}, nil
	}
	e.runBoth("nod_1", "schedule")
	e.advance(37 * time.Hour)
	if h := e.get("nod_1").Results[0].Head; h.State != "error" || h.Error != "no_network" {
		t.Errorf("an old error is still an error: %+v", h)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the node's address

func TestEgressIsNodeAddress(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	if e.get("nod_1").Results[0].EgressIsNodeAddress {
		t.Error("the egress differs from the address, but egress_is_node_address is true")
	}
	e.setAddress("nod_1", egressAddr)
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if !e.get("nod_1").Results[0].EgressIsNodeAddress {
		t.Error("the egress is the node's address, but egress_is_node_address is false")
	}
	// a name is resolved, and an answer that cannot be got is "yes"
	e.setAddress("nod_1", "node.example.com")
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if !e.get("nod_1").Results[0].EgressIsNodeAddress {
		t.Error("a name that resolves to the egress")
	}
	e.setAddress("nod_1", "other.example.com")
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if !e.get("nod_1").Results[0].EgressIsNodeAddress {
		t.Error("a name that cannot be resolved must not claim a difference")
	}
	e.setAddress("nod_1", "[203.0.113.10]")
	e.advance(25 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if e.get("nod_1").Results[0].EgressIsNodeAddress {
		t.Error("a bracketed address that is not the egress")
	}
}

func TestNoAddressInAnyAnswerLogOrRecord(t *testing.T) {
	e := newRegionEnv(t)
	e.over["ip_api"] = answer{Country: "NL", Anon: "no", Type: "hosting"}
	e.asnCountry = "NL"
	// two runs of the schedule, one of the button, a failure, and the alerts
	e.setCountry("nod_1", "DE")
	e.runBoth("nod_1", "schedule")
	e.advance(time.Hour)
	e.runBoth("nod_1", "ip_changed")
	e.advance(time.Hour)
	run(e, "nod_1", "ip_region")
	e.svc.Wait()
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		return &agentv1.CommandResult{Error: "no_network"}, nil
	}
	e.advance(time.Hour)
	e.runBoth("nod_1", "schedule")
	e.link.handler = func(string, *agentv1.NodeCheck) (*agentv1.CommandResult, error) { return nil, errors.New("link lost") }
	e.runBoth("nod_1", "schedule")
	run(e, "nod_1", "ip_region")
	e.svc.Wait()

	var all strings.Builder
	// the RPC reply, in the wire's JSON and as a message
	resp := e.get("nod_1")
	b, err := protojson.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	all.Write(b)
	all.WriteString(resp.String())
	for _, r := range []*nodecheckv1.RunNodeCheckResponse{run(e, "nod_1", "ip_region"), run(e, "nod_1", "nonsense")} {
		all.WriteString(protojson.Format(r))
	}
	// the alerts
	cs, _ := json.Marshal(e.svc.Conditions(e.ctx))
	all.Write(cs)
	// what is stored
	for _, r := range mustRows(t, e, "nod_1") {
		j, _ := json.Marshal(r)
		all.Write(j)
	}
	changes, _ := e.st.NodeCheckChanges(e.ctx, "nod_1", 0)
	j, _ := json.Marshal(changes)
	all.Write(j)
	// the audit rows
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
	// the log
	all.WriteString(e.logs.String())
	// and what the agent was sent
	for _, c := range e.link.asked() {
		all.WriteString(c.String())
	}

	out := all.String()
	if len(out) < 2000 {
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
}

func TestOfflineVotesNeedData(t *testing.T) {
	e := newRegionEnv(t)
	e.asnCountry = ""
	e.dbip = dbipFileFor(map[string]string{"198.51.100.0": "FR"}, 5) // no row for the egress
	e.dir = t.TempDir()
	e.svc = e.newService()
	e.runBoth("nod_1", "schedule")
	geo := sourcesOfGroup(e.rec("nod_1", 4), "geo_db")
	if geo[sourceIPtoASN].Reason != "no_answer" || geo[sourceIPtoASN].Country != "" {
		t.Errorf("an AS with no country: %+v", geo[sourceIPtoASN])
	}
	if geo[sourceDBIP].Reason != "no_answer" {
		t.Errorf("an address that is in no row of DB-IP: %+v", geo[sourceDBIP])
	}
	if g := e.get("nod_1").Results[0].GeoDb; g.Answered != 9 || g.Total != 11 {
		t.Errorf("sources without data count as not answered: %+v", g)
	}
}

func TestReputation(t *testing.T) {
	e := newRegionEnv(t)
	e.tor = []byte("# a list\n198.51.100.1\n" + egressAddr + "\n")
	e.drop4 = []byte(`{"cidr":"203.0.113.0/24","sblid":"SBL9"}` + "\n" + `{"type":"metadata"}` + "\n")
	e.over["ip_api"] = answer{Country: "NL", Anon: "no", Type: "mobile"}
	e.svc = e.newService() // loads the lists above
	if _, err := e.st.W.ExecContext(e.ctx, `INSERT INTO country_blocklist_check (node_id, at, in_rkn, rkn_subnet, listed_by, cdn_provider, cdn_region, lists_at) VALUES ('nod_1', 5, 1, '', '', '', '', 0)`); err != nil {
		t.Fatal(err)
	}
	e.runBoth("nod_1", "schedule")
	r := e.get("nod_1")
	rep := r.Results[0].Reputation
	if rep.Anonymizer != "yes" || rep.ListsMatched != 2 || !slices.Equal(rep.ListNames, []string{"tor_exit", "spamhaus_drop"}) || rep.InRuBlocklists != "yes" {
		t.Errorf("reputation = %+v", rep)
	}
	if r.Results[0].Asn.IpType != "mobile" {
		t.Errorf("asn = %+v", r.Results[0].Asn)
	}
	if r.Results[1].Reputation.InRuBlocklists != "" {
		t.Errorf("the Russian lists are IPv4: %+v", r.Results[1].Reputation)
	}
	// with no list loaded the panel says nothing
	e2 := newRegionEnv(t)
	e2.runBoth("nod_1", "schedule")
	rep = e2.get("nod_1").Results[0].Reputation
	if rep.ListsMatched != 0 || rep.Anonymizer != "" || rep.InRuBlocklists != "" {
		t.Errorf("reputation with no data = %+v", rep)
	}
}

func TestOrgIsCleaned(t *testing.T) {
	if got := cleanText("  A\x00B\x1f\n"+strings.Repeat("é", 80), 64); strings.ContainsAny(got, "\x00\x1f\n") || len(got) > 64 || !strings.HasPrefix(got, "AB") {
		t.Errorf("cleanText = %q", got)
	}
}

func TestRunChecksAtStartAndStopsOnCancel(t *testing.T) {
	e := newRegionEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for len(mustRows(t, e, "nod_1")) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("the scheduler did not run the due node")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
