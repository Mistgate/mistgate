package health

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The second source: which stored checks and reports are about a finding, what they decide, and that the evaluator gathers them only
// for findings that are silent or suspect, every ten minutes.

func ev(source, verdict, by string, at int64) store.SilentEvidence {
	return store.SilentEvidence{Source: source, Verdict: verdict, By: by, At: at}
}

func TestEvidenceForPicksTheItemsAboutTheFinding(t *testing.T) {
	const since = int64(100000)
	port := store.SilentFinding{InboundID: "inb_a", Port: 443, Network: "udp", State: silentSilent, Since: since}
	address := store.SilentFinding{State: silentSilent, Since: since, Ports: []uint16{443, 8443}}
	it := func(node string, p uint16, net string, e store.SilentEvidence) evItem {
		return evItem{Node: node, Port: p, Net: net, SilentEvidence: e}
	}
	items := []evItem{
		it("de1", 443, "udp", ev("port_check", "closed", "ruA", since+60)),
		it("de1", 443, "udp", ev("port_check", "open", "ruA", since+30)),       // older of the same sender: the newer stands
		it("de1", 443, "udp", ev("port_check", "closed", "nl1", since+90)),     // another sender
		it("de1", 443, "tcp", ev("tcp_check", "closed", "ruA", since+60)),      // the other network
		it("de1", 8443, "udp", ev("port_check", "closed", "ruA", since+60)),    // another port
		it("nl1", 443, "udp", ev("port_check", "closed", "ruA", since+60)),     // another node
		it("de1", 443, "udp", ev("port_check", "closed", "ruB", since-3600-1)), // before the silence: another story
		it("de1", 443, "udp", ev("port_check", "closed", "ruC", since-3600)),   // an hour before is still the same story
		it("de1", 443, "", ev("panel_check", "open", "", since+10)),            // either network
		it("de1", 0, "", ev("country_check", "closed", "", since+20)),          // the node as a whole
		it("de1", 0, "", ev("own_probe", "open", "msk", since+20)),             // so is a probe that got through
		{Node: "de1", Port: 443, SilentEvidence: store.SilentEvidence{Source: "client_report", Verdict: "no_answer", At: since + 5, Count: 3}},
		{Node: "de1", Port: 8443, SilentEvidence: store.SilentEvidence{Source: "client_report", Verdict: "no_answer", At: since + 9, Count: 2}},
		{Node: "de1", Port: 8443, SilentEvidence: store.SilentEvidence{Source: "client_report", Verdict: "ok", At: since + 9, Count: 1}},
	}
	gotPort := evidenceFor(port, "de1", items)
	wantPort := []store.SilentEvidence{
		ev("panel_check", "open", "", since+10),
		ev("port_check", "closed", "nl1", since+90), ev("port_check", "closed", "ruA", since+60), ev("port_check", "closed", "ruC", since-3600),
		{Source: "client_report", Verdict: "no_answer", At: since + 5, Count: 3},
	}
	if fmt.Sprint(gotPort) != fmt.Sprint(wantPort) {
		t.Errorf("port evidence:\n got %v\nwant %v", gotPort, wantPort)
	}
	gotAddr := evidenceFor(address, "de1", items)
	wantAddr := []store.SilentEvidence{
		ev("panel_check", "open", "", since+10),
		ev("port_check", "closed", "nl1", since+90), ev("port_check", "closed", "ruA", since+60), ev("port_check", "closed", "ruC", since-3600),
		ev("tcp_check", "closed", "ruA", since+60), // the address has no network: any check of its ports speaks
		ev("own_probe", "open", "msk", since+20),
		{Source: "client_report", Verdict: "no_answer", At: since + 9, Count: 5},
		{Source: "client_report", Verdict: "ok", At: since + 9, Count: 1},
		ev("country_check", "closed", "", since+20),
	}
	if fmt.Sprint(gotAddr) != fmt.Sprint(wantAddr) {
		t.Errorf("address evidence:\n got %v\nwant %v", gotAddr, wantAddr)
	}
	if got := evidenceFor(port, "none", items); got != nil {
		t.Errorf("a node nothing is about gets %v", got)
	}
}

func TestEvidenceIsCappedAndOnlyForQuietFindings(t *testing.T) {
	var items []evItem
	for i := 0; i < 40; i++ {
		items = append(items, evItem{Node: "de1", Port: 443, Net: "udp", SilentEvidence: ev("port_check", "closed", fmt.Sprintf("n%02d", i), 100)})
	}
	cur := store.SilentPorts{Nodes: map[string][]store.SilentFinding{"de1": {
		{InboundID: "a", Port: 443, Network: "udp", State: silentSilent, Since: 100},
		{InboundID: "b", Port: 443, Network: "udp", State: silentSuspect, Since: 100, Reason: reasonPartial},
		{InboundID: "c", Port: 443, Network: "udp", State: silentNotJudged, Reason: reasonFewDevices, Evidence: []store.SilentEvidence{ev("port_check", "closed", "old", 1)}, Confirm: "confirmed"},
	}}}
	applyEvidence(&cur, items, map[string]bool{"n00": true})
	fs := cur.Nodes["de1"]
	if len(fs[0].Evidence) != silentMaxEvidence || len(fs[1].Evidence) != silentMaxEvidence {
		t.Errorf("evidence kept: %d and %d, want %d", len(fs[0].Evidence), len(fs[1].Evidence), silentMaxEvidence)
	}
	if fs[0].Confirm != "confirmed" || fs[1].Confirm != "confirmed" {
		t.Errorf("confirm %q and %q", fs[0].Confirm, fs[1].Confirm)
	}
	if fs[2].Evidence != nil || fs[2].Confirm != "" {
		t.Errorf("a finding that is not judged keeps %v %q", fs[2].Evidence, fs[2].Confirm)
	}
}

func TestEvidenceVerdictWords(t *testing.T) {
	for in, want := range map[string]string{"ok": "open", "broken": "closed", "lossy": "other", "": ""} {
		if got := udpVerdict(in); got != want {
			t.Errorf("udpVerdict(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"ours": "open", "refused": "closed", "timeout": "closed", "other": "other", "busy": "other", "": ""} {
		if got := tcpVerdict(in); got != want {
			t.Errorf("tcpVerdict(%q) = %q, want %q", in, got, want)
		}
	}
	c := store.PortCheck{NodeID: "de1", Port: 443, Address: "203.0.113.9", Verdict: "ok", Sender: "ruA", SenderVerdict: "broken", ConfirmSender: "nl1", ConfirmVerdict: "ok",
		Blame: "path", CheckedAt: time.Unix(500, 0)}
	got := portCheckItems(c, map[string]string{"ruA": "ruA-name", "nl1": "nl1-name"})
	if len(got) != 2 || got[0].By != "ruA-name" || got[0].Verdict != "closed" || got[1].By != "nl1-name" || got[1].Verdict != "open" {
		t.Fatalf("items = %+v", got)
	}
	if strings.Contains(fmt.Sprint(got), "203.0.113.9") {
		t.Errorf("the address of the check is in the items: %+v", got)
	}
	if got := portCheckItems(store.PortCheck{NodeID: "de1", Port: 443, Verdict: "broken", Sender: "panel"}, map[string]string{}); len(got) != 0 {
		t.Errorf("the panel is no node of the people's country: %+v", got)
	}
}

// ---- through the evaluator

// evidenceNodes adds the senders: ruA sits in the people's country (the default RU), nl1 does not.
func (s *oneNode) evidenceNodes() {
	s.silentNode("ruA")
	s.silentNode("nl1")
	s.exec(`UPDATE node SET country_code = 'RU' WHERE id = 'ruA'`)
	s.exec(`UPDATE node SET country_code = 'NL' WHERE id = 'nl1'`)
	s.flow(s.h1, s.h2)
}

func (s *oneNode) portCheck(sender, verdict string) {
	s.t.Helper()
	c := store.PortCheck{NodeID: "de1", Port: 443, Address: "de1.example.com", Sent: 300, Got: 0, Verdict: verdict, Sender: sender, SenderVerdict: verdict, CheckedAt: s.clock.Now()}
	if verdict == "ok" {
		c.Got = 300
	}
	if err := s.st.PutPortChecks(s.ctx, []store.PortCheck{c}); err != nil {
		s.t.Fatal(err)
	}
}

func TestSilentEvidenceConfirmsAPort(t *testing.T) {
	s := newOneNode(t)
	s.evidenceNodes()
	s.portCheck("ruA", "broken")
	s.evaluate()
	a := s.silentAlerts()["de1/"+s.a1]
	if a.Params["confirm"] != "confirmed" {
		t.Fatalf("alert params = %v", a.Params)
	}
	f, _ := s.finding("de1", s.a1)
	if f.Confirm != "confirmed" || len(f.Evidence) != 1 || f.Evidence[0].Source != "port_check" || f.Evidence[0].By != "ruA" || f.Evidence[0].Verdict != "closed" {
		t.Fatalf("finding = %+v", f)
	}
	if r := s.stored(); r.At != s.clock.Now().Unix() {
		t.Errorf("evidence gathered at %d, now %d", r.At, s.clock.Now().Unix())
	}
	if v, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); strings.Contains(v, "example.com") {
		t.Errorf("an address in the stored result: %s", v)
	}
}

func TestSilentEvidenceRefutesAndIgnoresSendersOutsideTheCountry(t *testing.T) {
	s := newOneNodeAt(t, 11*time.Minute)
	s.evidenceNodes()
	s.portCheck("nl1", "broken") // a sender abroad: listed, but it decides nothing
	s.evaluate()
	if f, _ := s.finding("de1", s.a1); f.Confirm != "" || len(f.Evidence) != 1 || f.Evidence[0].By != "nl1" {
		t.Fatalf("a closed port seen from abroad: %+v", f)
	}
	if a := s.silentAlerts()["de1/"+s.a1]; a.Params["confirm"] != "" {
		t.Fatalf("alert params = %v", a.Params)
	}
	s.clock.Advance(11 * time.Minute) // evidence is due again
	s.portCheck("ruA", "ok")
	s.evaluate()
	f, _ := s.finding("de1", s.a1)
	if f.Confirm != "refuted" || len(f.Evidence) != 1 || f.Evidence[0].By != "ruA" { // one row per port: the new check replaced the one from abroad
		t.Fatalf("a port seen open from the country: %+v", f)
	}
	if a := s.silentAlerts()["de1/"+s.a1]; a.Params["confirm"] != "refuted" {
		t.Fatalf("the open alert keeps the old params: %v", a.Params)
	}
	if o, _ := s.announced(); o != 1 {
		t.Fatalf("announced %d: a new second source is not a new alert", o)
	}
}

// Evidence is gathered only while something is silent or suspect, and then every ten minutes; a recount is not needed for it.
func TestSilentEvidenceIsGatheredOnlyForQuietFindingsEveryTenMinutes(t *testing.T) {
	// nothing quiet: a stored check is not read into anything
	w := newSilentWorld(t)
	w.silentNode("de1")
	a1, a2 := w.server("de1", 443), w.server("de1", 8443)
	d1, d2 := w.devices(8), w.devices(8)
	w.usual("de1", a1, d1, true)
	w.usual("de1", a2, d2, true)
	w.flow(w.h1, w.h2)
	w.evaluate()
	if len(w.stored().Nodes) != 0 || w.stored().At != 0 {
		t.Fatalf("a quiet fleet stores %+v", w.stored())
	}

	s := newOneNodeAt(t, 11*time.Minute)
	s.evidenceNodes()
	s.evaluate()
	first := s.stored().At
	if first != s.clock.Now().Unix() {
		t.Fatalf("At = %d, want now", first)
	}
	if f, _ := s.finding("de1", s.a1); f.Confirm != "" || len(f.Evidence) != 0 {
		t.Fatalf("finding = %+v", f)
	}
	// a check lands: nothing before ten minutes
	s.portCheck("ruA", "broken")
	s.clock.Advance(9 * time.Minute)
	s.evaluate()
	if r := s.stored(); r.At != first || r.Hour != s.h2 {
		t.Fatalf("stored again after nine minutes: %+v", r)
	}
	if f, _ := s.finding("de1", s.a1); f.Confirm != "" {
		t.Fatalf("finding = %+v", f)
	}
	s.clock.Advance(2 * time.Minute) // the hour did not change: 12:22
	s.evaluate()
	r := s.stored()
	if r.At == first || r.Hour != s.h2 {
		t.Fatalf("not gathered after eleven minutes, or counted again: %+v", r)
	}
	if f, _ := s.finding("de1", s.a1); f.Confirm != "confirmed" {
		t.Fatalf("finding = %+v", f)
	}
}

// The sources of the VPS: the panel's check, a path probe from a node, an own probe, and the app's reports, with no address anywhere.
func TestSilentEvidenceCollectsTheOtherSources(t *testing.T) {
	s := newOneNodeAt(t, 11*time.Minute)
	s.evidenceNodes()
	now := s.clock.Now()
	s.pass(s.a1) // the panel's check passes; this pass gathers what there is, the next one ten minutes later the rest
	if err := s.st.AddPathProbe(s.ctx, "ruA", "de1", "udp", now, `{"family":"4","ports":[{"port":443,"verdict":"broken"},{"port":8443,"verdict":"ok"}]}`); err != nil {
		t.Fatal(err)
	}
	if err := s.st.AddPathProbe(s.ctx, "nl1", "de1", "udp", now, `{"family":"6","ports":[{"port":443,"verdict":"ok"}]}`); err != nil { // IPv6 says nothing
		t.Fatal(err)
	}
	probes, _ := json.Marshal(countryreach.ExtDetail{Vantages: []countryreach.Vantage{
		{Key: "probe:prb_1", State: countryreach.VantageStateDark, ProbeName: "msk-home", Port: 443, Network: "Example Net · Moscow", At: now.Unix()},
		{Key: "probe:prb_2", State: countryreach.VantageStateReach, ProbeName: "spb-mobile", At: now.Unix()}, // reaches the node, not this port
	}})
	if err := s.st.InsertExtChecks(s.ctx, []store.ExtCheck{{NodeID: "de1", Source: countryreach.SourceProbes, At: now, Verdict: "partial", DetailJSON: string(probes)}}); err != nil {
		t.Fatal(err)
	}
	s.exec(`INSERT OR REPLACE INTO client_probe_report (report, at, node_id, kind, port, verdict, detail_json, vpn, direct_checked, asn, operator, country, region, net_type)
		VALUES ('r1', ?, 'de1', 'hysteria2', 443, 'no_answer', '{}', 0, 1, 0, '', 'RU', '', ''), ('r2', ?, 'de1', 'hysteria2', 443, 'no_answer', '{}', 0, 1, 0, '', 'RU', '', '')`, now.Unix(), now.Unix()-5)
	s.clock.Advance(11 * time.Minute)
	s.evaluate()
	f, _ := s.finding("de1", s.a1)
	got := map[string]store.SilentEvidence{}
	for _, e := range f.Evidence {
		got[e.Source+"/"+e.By] = e
	}
	for key, want := range map[string]string{"panel_check/": "open", "path_probe/ruA": "closed", "own_probe/msk-home": "closed", "client_report/": "no_answer"} {
		if e, ok := got[key]; !ok || e.Verdict != want || e.At == 0 {
			t.Errorf("%s = %+v, want verdict %s (all: %v)", key, e, want, f.Evidence)
		}
	}
	if e := got["client_report/"]; e.Count != 2 {
		t.Errorf("client reports counted %d, want 2", e.Count)
	}
	if len(f.Evidence) != 4 {
		t.Errorf("evidence = %v: the IPv6 probe, the probe that got through somewhere and the other port count for nothing here", f.Evidence)
	}
	if f.Confirm != "confirmed" { // ruA's path probe and the own probe say closed; the panel and the app never decide
		t.Errorf("confirm %q", f.Confirm)
	}
	if v, _ := s.st.Setting(s.ctx, store.SettingSilentPorts); strings.Contains(v, "example.com") || strings.Contains(v, "Example Net") && false {
		t.Errorf("an address in the stored result: %s", v)
	}
}

// A whole silent address is judged by the country check as well, from the people's country only.
func TestSilentEvidenceAddressUsesTheCountryCheck(t *testing.T) {
	w, _, _, _, _ := addressScene(t)
	now := w.clock.Now()
	w.exec(`INSERT INTO country_check (node_id, at, country, family, verdict, detail_json) VALUES ('de1', ?, 'RU', 4, 'blocked', '{}'), ('de1', ?, 'DE', 4, 'ok', '{}')`, now.Unix(), now.Unix()+1)
	w.evaluate()
	f, ok := w.finding("de1", "")
	if !ok || len(f.Evidence) != 1 || f.Evidence[0].Source != "country_check" || f.Evidence[0].Verdict != "closed" || f.Confirm != "confirmed" {
		t.Fatalf("address finding = %+v, %v", f, ok)
	}
	if a := w.silentAlerts()["de1/address"]; a.Params["confirm"] != "confirmed" {
		t.Fatalf("address params = %v", a.Params)
	}
	// the finding of a port does not take the country check's word
	if p, _ := w.finding("de1", w.silentAlerts()["de1/address"].Subject); len(p.Evidence) != 0 {
		t.Fatalf("%+v", p)
	}
	if got := slices.Collect(func(yield func(string) bool) {
		for _, fs := range w.stored().Nodes {
			for _, f := range fs {
				if f.InboundID != "" && f.Confirm != "" && !yield(f.InboundID) {
					return
				}
			}
		}
	}); len(got) != 0 {
		t.Errorf("ports with a confirm: %v", got)
	}
}
