//go:build !js

package nodecheck

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// switchTo is the owner's switch of one source or site, written as the panel writes it.
func (e *regionEnv) switchTo(check, id string, on bool) {
	e.t.Helper()
	it, ok := findSwitch(check, id)
	if !ok {
		e.t.Fatalf("no switch %s/%s", check, id)
	}
	v := "0"
	if on {
		v = "1"
	}
	if err := e.st.SetSettingIfChanged(e.ctx, it.key(), v); err != nil {
		e.t.Fatal(err)
	}
}

// commandsOf are the commands of one check that the agent was sent.
func (e *regionEnv) commandsOf(check string) []*agentv1.NodeCheck {
	var out []*agentv1.NodeCheck
	for _, c := range e.link.asked() {
		if c.Check == check {
			out = append(out, c)
		}
	}
	return out
}

func (e *regionEnv) reasonOf(rec record, id string) string {
	for _, s := range rec.Sources {
		if s.ID == id {
			return s.Reason
		}
	}
	for _, f := range rec.Flags {
		if f.ID == id {
			return f.Reason
		}
	}
	return "(not in the record)"
}

// ---------------------------------------------------------------------------------------------------------------------
// what is switched off

func TestOffSetDefaults(t *testing.T) {
	// nothing stored: every source and every site is on, but the sources that are off until the owner turns them on
	optIns := map[string]bool{}
	for _, in := range nodecheck.Sources() {
		if in.OptIn {
			optIns[in.ID] = true
		}
	}
	if off := offSet(kindIPRegion, nil); !maps.Equal(off, optIns) {
		t.Errorf("ip_region with no settings: %v are off, want the opt-in sources %v", off, optIns)
	}
	if off := offSet(kindSiteReach, nil); len(off) != 0 {
		t.Errorf("site_reach with no settings: %v are off", off)
	}
	key := func(check, id string) string {
		it, ok := findSwitch(check, id)
		if !ok {
			t.Fatalf("no switch %s/%s", check, id)
		}
		return it.key()
	}
	kv := map[string]string{
		key(kindIPRegion, "ipinfo"):   "0",
		key(kindIPRegion, "geojs"):    "1",
		key(kindIPRegion, "google"):   "yes", // rubbish is the default, which is on
		key(kindIPRegion, "bing"):     "",
		key(kindSiteReach, "netflix"): "0", // the site of that name; the IP region flag of that name is another switch
		key(kindSiteReach, "spotify"): "0",
	}
	off := offSet(kindIPRegion, kv)
	if len(off) != 1+len(optIns) || !off["ipinfo"] {
		t.Errorf("ip_region off = %v, want ipinfo only (a site switch must not turn off a flag of the same name)", off)
	}
	sites := offSet(kindSiteReach, kv)
	if len(sites) != 2 || !sites["netflix"] || !sites["spotify"] {
		t.Errorf("site_reach off = %v, want netflix and spotify", sites)
	}
	if key(kindIPRegion, "netflix") == key(kindSiteReach, "netflix") {
		t.Error("the flag and the site of the same name share a key")
	}

	// an opt-in source is off until the owner turns it on, and rubbish does not turn it on
	optIn := switchItem{check: kindIPRegion, id: "newcomer", optIn: true}
	for stored, wantOff := range map[string]bool{"": true, "0": true, "1": false, "yes": true, "true": true} {
		kv := map[string]string{}
		if stored != "" {
			kv[optIn.key()] = stored
		}
		if got := optIn.off(kv); got != wantOff {
			t.Errorf("opt-in source stored %q: off = %v, want %v", stored, got, wantOff)
		}
	}

	// every switch is a source of the agent or a site of the panel's list, with a host, in a group
	ids := map[string]bool{}
	for _, it := range switchItems() {
		k := it.check + "/" + it.id
		if ids[k] {
			t.Errorf("%s listed twice", k)
		}
		ids[k] = true
		if it.host == "" || it.group == "" {
			t.Errorf("%s has no host or group: %+v", k, it)
		}
		if it.canary != (it.check == kindIPRegion && it.id == nodecheck.Canary) {
			t.Errorf("%s: canary = %v", k, it.canary)
		}
	}
}

func TestCheckOffNeedsTheCanaryAndAControlAndAnythingToAsk(t *testing.T) {
	all := func(check string, but ...string) map[string]bool {
		off := map[string]bool{}
		for _, it := range switchItems() {
			if it.check == check && !slices.Contains(but, it.id) {
				off[it.id] = true
			}
		}
		return off
	}
	for name, tc := range map[string]struct {
		check string
		off   map[string]bool
		want  bool
	}{
		"all on":                            {kindIPRegion, nil, false},
		"the canary off":                    {kindIPRegion, map[string]bool{nodecheck.Canary: true}, true},
		"only the canary left":              {kindIPRegion, all(kindIPRegion, nodecheck.Canary), false},
		"all but one source, canary off":    {kindIPRegion, all(kindIPRegion, "ipinfo"), true},
		"everything off":                    {kindIPRegion, all(kindIPRegion), true},
		"sites: all on":                     {kindSiteReach, nil, false},
		"sites: one control left":           {kindSiteReach, map[string]bool{"ctl_cloudflare": true, "ctl_wikipedia": true}, false},
		"sites: no control left":            {kindSiteReach, map[string]bool{"ctl_cloudflare": true, "ctl_wikipedia": true, "ctl_debian": true}, true},
		"sites: one site and one control":   {kindSiteReach, all(kindSiteReach, "spotify", "ctl_debian"), false},
		"sites: no site left, controls on":  {kindSiteReach, all(kindSiteReach, "ctl_debian", "ctl_wikipedia", "ctl_cloudflare"), true},
		"sites: a site left, no control on": {kindSiteReach, all(kindSiteReach, "spotify"), true},
	} {
		if got := checkOff(tc.check, tc.off); got != tc.want {
			t.Errorf("%s: checkOff = %v, want %v", name, got, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the IP region check

func TestDisabledSourceIsNotAsked(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, "ipinfo", false)
	e.switchTo(kindIPRegion, "chatgpt", false) // a flag
	e.runBoth("nod_1", "schedule")

	cmds := e.commandsOf(kindIPRegion)
	if len(cmds) != 2 {
		t.Fatalf("%d commands, want one per family", len(cmds))
	}
	for _, c := range cmds {
		if slices.Contains(c.Sources, "ipinfo") || slices.Contains(c.Sources, "chatgpt") {
			t.Errorf("family %d asked a source that is switched off: %v", c.Family, c.Sources)
		}
		if !slices.Contains(c.Sources, "geojs") || !slices.Contains(c.Sources, "netflix") {
			t.Errorf("family %d: sources that are on are missing: %v", c.Family, c.Sources)
		}
	}
	// on both families it is "disabled", never the family's or a pause's word
	for _, fam := range []int64{4, 6} {
		rec := e.rec("nod_1", fam)
		for _, id := range []string{"ipinfo", "chatgpt"} {
			if got := e.reasonOf(rec, id); got != reasonDisabled {
				t.Errorf("family %d: %s reads %q, want disabled", fam, id, got)
			}
		}
		for _, s := range rec.Sources {
			if s.ID == "ipinfo" && s.Country != "" {
				t.Errorf("a source that was not asked has a country: %+v", s)
			}
		}
	}
	if r := e.row("nod_1", 4); r.State != "done" { // (IPv6 is "partial" in these tests anyway: the offline votes have no IPv6 egress to read)
		t.Errorf("a switched-off source made the run %q", r.State)
	}
	// the sources that are on still say "no IPv6" where it is so: only the owner's switch is "disabled"
	if got := e.reasonOf(e.rec("nod_1", 6), "ipquery"); got != nodecheck.ReasonNoFamily {
		t.Errorf("ipquery on IPv6: %q", got)
	}

	// 8 online geo sources - ipinfo + 2 offline = 9, all of them answering NL
	g := e.get("nod_1").Results[0].GeoDb
	if g.Total != 9 || g.Answered != 9 || g.Votes != 9 || g.Consensus != "NL" {
		t.Errorf("geo_db = total %d, answered %d, votes %d, consensus %q; want 9, 9, 9, NL", g.Total, g.Answered, g.Votes, g.Consensus)
	}
	var shown bool
	for _, s := range g.Sources {
		if s.Id == "ipinfo" {
			shown = s.Reason == reasonDisabled && s.Country == ""
		}
	}
	if !shown {
		t.Errorf("the source that is off is not shown as disabled: %+v", g.Sources)
	}
}

// An agent cannot answer for a source it was not asked, and cannot say "disabled" about one it was.
func TestAgentCannotSpeakForADisabledSource(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, "ipinfo", false)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		res, err := inner(id, req)
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Params["result"]), &out); err != nil {
			t.Fatal(err)
		}
		srcs := out["sources"].([]any)
		for i, s := range srcs {
			if s.(map[string]any)["id"] == "geojs" {
				srcs[i] = map[string]any{"id": "geojs", "reason": "disabled"} // the panel's word, not the agent's
			}
		}
		out["sources"] = append(srcs, map[string]any{"id": "ipinfo", "reason": "ok", "country": "DE"}) // not asked
		b, _ := json.Marshal(out)
		return &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}}, err
	}
	e.runBoth("nod_1", "schedule")
	rec := e.rec("nod_1", 4)
	if got := e.reasonOf(rec, "ipinfo"); got != reasonDisabled {
		t.Errorf("ipinfo reads %q after an agent spoke for it", got)
	}
	for _, s := range rec.Sources {
		if s.ID == "ipinfo" && s.Country != "" {
			t.Errorf("an agent gave a country to a source that was not asked: %+v", s)
		}
	}
	if got := e.reasonOf(rec, "geojs"); got != nodecheck.ReasonNoAnswer {
		t.Errorf("an agent that says \"disabled\" for a source it was asked: reads %q, want no_answer", got)
	}
}

func TestCanaryOffStopsTheCheck(t *testing.T) {
	e := newRegionEnv(t)
	e.setCountry("nod_1", "DE")
	for i := 0; i < 2; i++ { // two runs that say NL for a node declared DE open the mismatch alert
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
	}
	if conds(e)["ip_country_mismatch|nod_1|v4"] == nil {
		t.Fatalf("setup: no alert: %v", conds(e))
	}
	before := len(e.link.asked())
	lastRun := e.row("nod_1", 4).AtUnix

	e.switchTo(kindIPRegion, nodecheck.Canary, false)
	if len(conds(e)) != 0 {
		t.Errorf("the check is off and still opens %v", conds(e))
	}
	e.advance(time.Hour)
	e.runBoth("nod_1", "schedule")
	if n := len(e.link.asked()) - before; n != 0 {
		t.Errorf("%d commands were sent while the canary was off: an old agent asks Cloudflare whatever the list says", n)
	}
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock()) {
		t.Error("no retry was put off: the scheduler would start the run again at the next tick")
	}
	if rows := mustRows(t, e, "nod_1"); len(rows) != 2 || rows[0].AtUnix != lastRun || rows[1].AtUnix != lastRun {
		t.Errorf("a run that did not happen stored a row: %+v", rows)
	}
	for _, r := range e.get("nod_1").Results {
		if r.Head.State != errSourcesOff || len(r.GeoDb.Sources) != 0 || r.GeoDb.Consensus != "" {
			t.Errorf("family %d reads %q with %d sources: the old data of a check that is off must not be shown", r.Head.Family, r.Head.State, len(r.GeoDb.Sources))
		}
	}
	if got := run(e, "nod_1", "ip_region"); got.Error != errSourcesOff || got.State != "" {
		t.Errorf("the button with the canary off: %+v", got)
	}
	if rows, _ := e.st.ListAudit(e.ctx, "", 0, 10); len(rows) != 0 {
		t.Errorf("a refused button was audited: %+v", rows)
	}
	if n := len(e.link.asked()) - before; n != 0 {
		t.Errorf("the button sent %d commands", n)
	}

	// on again: the check runs, and the alert (still open in the record) is back
	e.switchTo(kindIPRegion, nodecheck.Canary, true)
	if conds(e)["ip_country_mismatch|nod_1|v4"] == nil {
		t.Errorf("the alert did not come back with the canary: %v", conds(e))
	}
	e.advance(time.Hour)
	e.runBoth("nod_1", "schedule")
	if n := len(e.link.asked()) - before; n != 2 {
		t.Errorf("%d commands after the canary came back, want 2", n)
	}
}

// The panel never sends an empty list: an old agent would take it for "ask them all".
func TestEmptyListIsNeverSent(t *testing.T) {
	e := newRegionEnv(t)
	for _, in := range nodecheck.Sources() {
		e.over[in.ID] = answer{Reason: "limited"} // every source limits this address: all are paused for a day
	}
	e.runBoth("nod_1", "schedule")
	first := map[int64]store.NodeCheckRow{4: e.row("nod_1", 4), 6: e.row("nod_1", 6)}
	e.over = map[string]answer{}
	e.advance(time.Hour)
	before := len(e.link.asked())
	e.runBoth("nod_1", "schedule") // everything is on a pause: there is nothing to ask
	if n := len(e.link.asked()) - before; n != 0 {
		t.Errorf("%d commands were sent when everything is paused", n)
	}
	for _, c := range e.link.asked() {
		if len(c.Sources) == 0 {
			t.Errorf("a command with an empty list of sources was sent: %+v", c)
		}
	}
	// nothing is stored for a run that asked nothing: the last run's row stays as it was, with its ASN, its lists and the
	// egress verdict (an empty egress would read as "the node's own address"), and it is put off, not retried each hour
	for _, fam := range []int64{4, 6} {
		r := e.row("nod_1", fam)
		if r.AtUnix != first[fam].AtUnix || r.ResultJSON != first[fam].ResultJSON {
			t.Errorf("family %d: the run that asked nothing rewrote the row: %+v", fam, r)
		}
		rec := e.rec("nod_1", fam)
		if rec.NodeEgress || (fam == 4 && (rec.ASN != 64500 || rec.Org == "")) {
			t.Errorf("family %d: the previous record was not kept: egress %v, AS%d %q", fam, rec.NodeEgress, rec.ASN, rec.Org)
		}
	}
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock().Add(2*time.Hour)) {
		t.Error("a run that asked nothing was not put off: the node would be run again at once")
	}

	// the owner's switches alone leave the check with nothing: no command, no row
	e2 := newRegionEnv(t)
	for _, in := range nodecheck.Sources() {
		e2.switchTo(kindIPRegion, in.ID, false)
	}
	e2.runBoth("nod_1", "schedule")
	if n := len(e2.link.asked()); n != 0 {
		t.Errorf("everything is switched off and %d commands were sent", n)
	}
}

// What is judged is the command that was sent: a switch made while the run is out counts from the next run.
func TestSwitchDuringRunJudgesWhatWasSent(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, "geojs", false) // off when the command is made
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		e.switchTo(kindIPRegion, "ipinfo", false) // the owner switches while the agent works...
		e.switchTo(kindIPRegion, "geojs", true)
		return inner(id, req)
	}
	e.runBoth("nod_1", "schedule")

	cmd := e.commandsOf(kindIPRegion)[0]
	if cmd.Family != 4 || !slices.Contains(cmd.Sources, "ipinfo") || slices.Contains(cmd.Sources, "geojs") {
		t.Fatalf("setup: the first command is %+v", cmd)
	}
	rec := e.rec("nod_1", 4)
	for _, s := range rec.Sources {
		switch s.ID {
		case "ipinfo": // it was asked and answered: the answer is kept
			if s.Reason != nodecheck.ReasonOK || s.Country != "NL" {
				t.Errorf("ipinfo was asked and answered, and reads %+v", s)
			}
		case "geojs": // it was not asked: it is not a silent source either
			if s.Reason != reasonDisabled {
				t.Errorf("geojs was not asked, and reads %+v", s)
			}
		}
	}
	if r := e.row("nod_1", 4); r.State != "done" {
		t.Errorf("state %q: a switch during a run made it partial", r.State)
	}
	// the next run is made from the switches as they are now
	e.advance(time.Hour)
	e.runBoth("nod_1", "schedule")
	cmds := e.commandsOf(kindIPRegion)
	last := cmds[len(cmds)-2] // the v4 command of the second run
	if slices.Contains(last.Sources, "ipinfo") || !slices.Contains(last.Sources, "geojs") {
		t.Errorf("the next run did not take the new switches: %v", last.Sources)
	}
}

// A switch shows at once on what was stored: the country, the consensus and k of n change before any run.
func TestDisabledSourceShownAtOnce(t *testing.T) {
	e := newRegionEnv(t)
	for _, id := range []string{"ipinfo", "geojs", "country_is", "ipwho_is", "ipquery"} {
		e.over[id] = answer{Country: "DE"}
	}
	e.runBoth("nod_1", "schedule")
	g := e.get("nod_1").Results[0].GeoDb
	if g.Consensus != "" || g.Total != 10 || g.Answered != 10 || g.Dissent["DE"] != 5 {
		t.Fatalf("setup: five against five must be a tie: %+v", g)
	}
	if e.get("nod_1").V4V6Split != 0 {
		t.Fatalf("setup: split %d", e.get("nod_1").V4V6Split)
	}

	e.switchTo(kindIPRegion, "ipinfo", false) // no run in between
	r4 := e.get("nod_1").Results[0]
	g = r4.GeoDb
	if g.Consensus != "NL" || g.Votes != 5 || g.Total != 9 || g.Answered != 9 || g.Dissent["DE"] != 4 || g.MatchDeclared != "match" {
		t.Errorf("after a switch, with no run: consensus %q votes %d of %d answered %d, dissent %v, %s", g.Consensus, g.Votes, g.Total, g.Answered, g.Dissent, g.MatchDeclared)
	}
	for _, s := range g.Sources {
		if s.Id == "ipinfo" && (s.Reason != reasonDisabled || s.Country != "") {
			t.Errorf("ipinfo reads %+v", s)
		}
	}
	// the record holds what the run found: the switch is laid over it and writes nothing
	if got := e.reasonOf(e.rec("nod_1", 4), "ipinfo"); got != nodecheck.ReasonOK {
		t.Errorf("a read changed the stored record: ipinfo reads %q", got)
	}

	// a flag: the fleet summary reads the same
	e.switchTo(kindIPRegion, "netflix", false)
	var netflix *nodecheckv1.RegionFlag
	for _, f := range e.get("nod_1").Results[0].Flags {
		if f.Id == "netflix" {
			netflix = f
		}
	}
	if netflix == nil || netflix.Reason != reasonDisabled || netflix.Value != "" || netflix.Good != "" {
		t.Errorf("a flag that is off reads %+v", netflix)
	}

	// a run in which it is off stores "disabled"; once it is on again there is no row until a run asks it (no answer is made up)
	e.runBoth("nod_1", "schedule")
	if got := e.reasonOf(e.rec("nod_1", 4), "ipinfo"); got != reasonDisabled {
		t.Fatalf("setup: the run stored %q", got)
	}
	e.switchTo(kindIPRegion, "ipinfo", true)
	for _, s := range e.get("nod_1").Results[0].GeoDb.Sources {
		if s.Id == "ipinfo" {
			t.Errorf("a source that is on again is shown as %+v before it is asked", s)
		}
	}
	if g := e.get("nod_1").Results[0].GeoDb; g.Total != 9 {
		t.Errorf("a source that is not in the record is counted: total %d", g.Total)
	}
}

// The split between the families is made from the records with the switches laid over them.
func TestDisabledSourceIsLeftOutOfTheSplit(t *testing.T) {
	e := newRegionEnv(t)
	e.countryV6 = "DE"
	e.over["geojs"] = answer{Country: "NL"} // v4: NL by all; v6: DE by all but geojs, which says NL on both
	e.runBoth("nod_1", "schedule")
	// the geo_db sources cloudflare, ipwho_is, country_is and ipapi_co and the 6 services that have IPv6 name DE on IPv6, NL on IPv4
	if got := e.get("nod_1").V4V6Split; got != 10 {
		t.Fatalf("setup: split %d, want 10", got)
	}
	e.switchTo(kindIPRegion, "ipwho_is", false) // no run in between
	if got := e.get("nod_1").V4V6Split; got != 9 {
		t.Errorf("split %d after a source that disagrees was switched off, want 9", got)
	}
}

// A flag that is switched off is not "worse than it had been": its history is forgotten and its alert is closed.
func TestDisabledFlagClosesFlagLost(t *testing.T) {
	e := newRegionEnv(t)
	run := func() { e.runBoth("nod_1", "schedule"); e.advance(time.Hour) }
	run() // netflix yes: it was good
	e.over["netflix"] = answer{Value: "no"}
	run()
	run()
	if conds(e)["ip_service_flag_lost|nod_1|netflix/v4"] == nil {
		t.Fatalf("setup: no alert: %v", conds(e))
	}

	e.switchTo(kindIPRegion, "netflix", false)
	if len(conds(e)) != 0 {
		t.Errorf("a flag that is off keeps its alert open: %v", conds(e))
	}
	run()
	rec := e.rec("nod_1", 4)
	if _, ok := rec.Lost["netflix"]; ok || rec.WasGood["netflix"] {
		t.Errorf("the record keeps the history of a flag that is off: lost %v, was good %v", rec.Lost, rec.WasGood)
	}
	if got := e.reasonOf(rec, "netflix"); got != reasonDisabled {
		t.Errorf("netflix reads %q", got)
	}
	// on again with the service still bad: it never worked since, so it is not "lost" again
	e.switchTo(kindIPRegion, "netflix", true)
	run()
	run()
	run()
	if len(conds(e)) != 0 {
		t.Errorf("the alert came back for a flag whose history was forgotten: %v", conds(e))
	}
}

// A switch state that cannot be read is not "everything is on": nothing is asked.
func TestSettingsReadFailureSkipsRun(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.advance(time.Hour)
	before := len(e.link.asked())
	breakSettings := func(broken bool) {
		from, to := "setting", "setting_hidden"
		if !broken {
			from, to = to, from
		}
		if _, err := e.st.W.ExecContext(e.ctx, `ALTER TABLE `+from+` RENAME TO `+to); err != nil {
			t.Fatal(err)
		}
	}
	breakSettings(true)
	e.runBoth("nod_1", "schedule")
	if n := len(e.link.asked()) - before; n != 0 {
		t.Errorf("%d commands were sent on a state that could not be read", n)
	}
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock()) {
		t.Error("a retry was not put off")
	}
	if r := e.row("nod_1", 4); r.AtUnix == e.clock().Unix() {
		t.Errorf("a run that did not happen stored a row: %+v", r)
	}
	if _, err := e.svc.GetIpRegion(e.ctx, connect.NewRequest(&nodecheckv1.GetIpRegionRequest{NodeId: "nod_1"})); connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("a read that cannot know the switches: %v", err)
	}
	if _, err := e.svc.RunNodeCheck(e.ctx, connect.NewRequest(&nodecheckv1.RunNodeCheckRequest{NodeId: "nod_1", Check: "ip_region"})); connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("the button on a state that cannot be read: %v", err)
	}
	for _, c := range e.svc.Conditions(e.ctx) { // it neither raises an alert nor says one is over
		if !c.Hold {
			t.Errorf("an alert from a state that cannot be read: %+v", c)
		}
	}
	breakSettings(false)
	e.advance(2 * time.Hour)
	e.runBoth("nod_1", "schedule")
	if n := len(e.link.asked()) - before; n != 2 {
		t.Errorf("%d commands once the settings are back, want 2", n)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the site check

func (e *siteEnv) names(check string) []string {
	var out []string
	for _, c := range e.commandsOf(check) {
		for _, s := range c.Sites {
			out = append(out, s.Id)
		}
	}
	return out
}

func TestDisabledSiteIsNotAskedAndIsNotCounted(t *testing.T) {
	e := newSiteEnv(t)
	e.switchTo(kindSiteReach, "spotify", false)
	e.switchTo(kindSiteReach, "netflix", false)
	e.switchTo(kindSiteReach, "ctl_debian", false)
	e.runSites("nod_1", "schedule")
	cmds := e.commandsOf(kindSiteReach)
	if len(cmds) != 2 {
		t.Fatalf("%d commands", len(cmds))
	}
	for _, c := range cmds {
		for _, s := range c.Sites {
			if s.Id == "spotify" || s.Id == "netflix" || s.Id == "ctl_debian" {
				t.Errorf("family %d asked %s, which is switched off", c.Family, s.Id)
			}
		}
		if len(c.Sites) != len(siteList)-3 {
			t.Errorf("family %d: %d sites", c.Family, len(c.Sites))
		}
		sites := make([]nodecheck.Site, 0, len(c.Sites))
		for _, s := range c.Sites {
			sites = append(sites, nodecheck.Site{ID: s.Id, Host: s.Host, Path: s.Path, Control: s.Control, Markers: s.Markers})
		}
		if !nodecheck.ValidSites(sites) {
			t.Errorf("family %d: the agent refuses a list with sites switched off", c.Family)
		}
	}
	// the flag of the IP region check that has the site's name is another switch, and is on
	ip := newRegionEnv(t)
	ip.switchTo(kindSiteReach, "netflix", false)
	if req := ip.svc.ipRegionRequest(ip.ctx, &job{node: ip.node("nod_1"), family: 4}); req == nil || !slices.Contains(req.Sources, "netflix") {
		t.Errorf("a site switch took the flag of the same name away: %+v", req)
	}

	for _, fam := range []int64{4, 6} {
		if r := e.siteRow("nod_1", fam); r.State != "done" {
			t.Errorf("family %d: a site that is off made the run %q", fam, r.State)
		}
		verdict := map[string]string{}
		for _, s := range e.rowRec("nod_1", fam).Sites {
			verdict[s.ID] = s.Verdict
		}
		if verdict["spotify"] != verdictDisabled || verdict["netflix"] != verdictDisabled || verdict["twitch"] != verdictAvailable {
			t.Errorf("family %d verdicts: spotify %q, netflix %q, twitch %q", fam, verdict["spotify"], verdict["netflix"], verdict["twitch"])
		}
	}
	geo := groupOf(e.get("nod_1").Results[0], siteGroupGeo)
	var inGeo int
	for _, d := range siteList {
		if d.Group == siteGroupGeo {
			inGeo++
		}
	}
	if geo.Total != uint32(inGeo-2) || geo.Answered != uint32(inGeo-2) || geo.Available != uint32(inGeo-2) || len(geo.Sites) != inGeo {
		t.Errorf("geo group: total %d answered %d available %d, %d listed; want %d counted of %d listed", geo.Total, geo.Answered, geo.Available, len(geo.Sites), inGeo-2, inGeo)
	}
	if got := resultOfSite(geo, "spotify"); got == nil || got.Verdict != verdictDisabled {
		t.Errorf("spotify reads %+v", got)
	}
	// the fleet summary counts what is asked
	rows, err := e.svc.fleetChecks(e.ctx, e.svc)
	if err != nil || len(rows.Rows) != 1 || rows.Rows[0].GeoSitesAnswered != uint32(inGeo-2) {
		t.Errorf("fleet summary: %+v, %v", rows, err)
	}
}

func TestAllControlsOffStopsTheSiteCheck(t *testing.T) {
	e := newSiteEnv(t)
	e.runSites("nod_1", "schedule")
	e.advance(time.Hour)

	// one control left is enough: it is the command, the agent runs with it
	e.switchTo(kindSiteReach, "ctl_cloudflare", false)
	e.switchTo(kindSiteReach, "ctl_wikipedia", false)
	e.runSites("nod_1", "button")
	cmds := e.commandsOf(kindSiteReach)[2:] // the two of the first run are the whole list
	if len(cmds) != 2 {
		t.Fatalf("%d commands with one control left, want 2", len(cmds))
	}
	var controls []string
	for _, s := range cmds[0].Sites {
		if s.Control {
			controls = append(controls, s.Id)
		}
	}
	if len(controls) != 1 || controls[0] != "ctl_debian" || cmds[0].Sites[0].Id != "ctl_debian" {
		t.Errorf("controls %v: one must be left, and first", controls)
	}

	// none left: no command at all, and not a guess about "the site is shut" or "the node has no network"
	e.switchTo(kindSiteReach, "ctl_debian", false)
	e.advance(time.Hour)
	n := len(e.link.asked())
	e.runSites("nod_1", "schedule")
	if got := len(e.link.asked()) - n; got != 0 {
		t.Errorf("%d commands were sent with no control on", got)
	}
	if !e.svc.heldOrWaiting("nod_1", kindSiteReach, e.clock()) {
		t.Error("no retry was put off")
	}
	for _, r := range e.get("nod_1").Results {
		if r.Head.State != errSourcesOff || len(r.Groups) != 0 {
			t.Errorf("family %d reads %q with %d groups", r.Head.Family, r.Head.State, len(r.Groups))
		}
	}
	if got := run(e.regionEnv, "nod_1", "site_reach"); got.Error != errSourcesOff {
		t.Errorf("the button with no control on: %+v", got)
	}

	// the same when every site is off and the controls are on
	e2 := newSiteEnv(t)
	for _, d := range siteList {
		if !d.Control {
			e2.switchTo(kindSiteReach, d.ID, false)
		}
	}
	e2.runSites("nod_1", "schedule")
	if got := len(e2.link.asked()); got != 0 {
		t.Errorf("%d commands were sent with no site on", got)
	}
}

func TestSiteSwitchDuringRunJudgesWhatWasSent(t *testing.T) {
	e := newSiteEnv(t)
	e.switchTo(kindSiteReach, "twitch", false)
	inner := e.link.handler
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		e.switchTo(kindSiteReach, "spotify", false) // the owner switches while the agent works
		e.switchTo(kindSiteReach, "twitch", true)
		return inner(id, req)
	}
	e.runSites("nod_1", "schedule")
	verdict := map[string]string{}
	for _, s := range e.rowRec("nod_1", 4).Sites {
		verdict[s.ID] = s.Verdict
	}
	if verdict["spotify"] != verdictAvailable {
		t.Errorf("spotify was asked and answered, and reads %q", verdict["spotify"])
	}
	if verdict["twitch"] != verdictDisabled {
		t.Errorf("twitch was not asked, and reads %q (not \"unknown\": it did not fail)", verdict["twitch"])
	}
	if r := e.siteRow("nod_1", 4); r.State != "done" {
		t.Errorf("state %q", r.State)
	}
}

func TestDisabledSiteShownAtOnce(t *testing.T) {
	e := newSiteEnv(t)
	e.runSites("nod_1", "schedule")
	geo := groupOf(e.get("nod_1").Results[0], siteGroupGeo)
	total := geo.Total
	e.switchTo(kindSiteReach, "spotify", false)
	got := groupOf(e.get("nod_1").Results[0], siteGroupGeo)
	if got.Total != total-1 || got.Available != total-1 || got.Answered != total-1 {
		t.Errorf("after a switch, with no run: total %d available %d answered %d, want %d", got.Total, got.Available, got.Answered, total-1)
	}
	if s := resultOfSite(got, "spotify"); s == nil || s.Verdict != verdictDisabled || s.Layer != "" || s.Http != 0 {
		t.Errorf("spotify reads %+v", s)
	}
	// a whole group off is still listed, with nothing counted
	for _, d := range siteList {
		if d.Group == siteGroupRU {
			e.switchTo(kindSiteReach, d.ID, false)
		}
	}
	ru := groupOf(e.get("nod_1").Results[0], siteGroupRU)
	if ru == nil || ru.Total != 0 || ru.Answered != 0 || len(ru.Sites) == 0 {
		t.Errorf("a group with every site off: %+v", ru)
	}
	// the stored record is not rewritten by a read
	for _, s := range e.rowRec("nod_1", 4).Sites {
		if s.ID == "spotify" && s.Verdict != verdictAvailable {
			t.Errorf("a read changed the record: %+v", s)
		}
	}
}

// A node with an old agent that has no site check is "unsupported" before it is "off".
func TestSourcesOffComesAfterNodeStates(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, nodecheck.Canary, false)
	e.setLive("nod_1", false, agentcap.IPRegion)
	if got := e.get("nod_1").Results[0].Head.State; got != "node_offline" {
		t.Errorf("offline node: %q", got)
	}
	e.setLive("nod_1", true)
	if got := e.get("nod_1").Results[0].Head.State; got != "unsupported" {
		t.Errorf("an agent without the check: %q", got)
	}
	e.setLive("nod_1", true, agentcap.IPRegion)
	if got := e.get("nod_1").Results[0].Head.State; got != errSourcesOff {
		t.Errorf("a node that can run the check: %q", got)
	}
}

// An attempt that never reached the node (the check is off, or there is nothing to ask) is not a run: it does not start the
// button's pause, so the owner who switches the canary back on can run the check at once.
func TestAttemptThatNeverReachedTheNodeDoesNotPauseTheButton(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, nodecheck.Canary, false)
	e.svc.tick(e.ctx) // the scheduler tries: the check is off
	e.svc.Wait()
	e.advance(time.Hour)
	e.svc.tick(e.ctx) // and again after the hour of its retry
	e.svc.Wait()
	if n := len(e.link.asked()); n != 0 {
		t.Fatalf("setup: %d commands were sent with the canary off", n)
	}
	if _, err := e.setSource("ip_region", nodecheck.Canary, true); err != nil {
		t.Fatal(err)
	}
	got := run(e, "nod_1", "ip_region")
	if got.Error != "" || got.State != "queued" {
		t.Errorf("the button right after switching the canary on: %+v (an attempt that did not run paused it)", got)
	}
	e.svc.Wait()
	if n := len(e.link.asked()); n == 0 {
		t.Error("the run the button accepted sent nothing")
	}
	// a run that did reach the node does pause the button
	if got := run(e, "nod_1", "ip_region"); got.Error != errTooSoon {
		t.Errorf("the button right after a real run: %+v", got)
	}
}

// The alert follows the votes that are left: when the sources that put the node in another country are switched off and the rest
// agree with the declared one (or none is left), the alert closes at once, as does what the owner's view says of it.
func TestSwitchingOffTheSourcesThatDisagreeClosesTheMismatchAlert(t *testing.T) {
	e := newRegionEnv(t)
	e.setCountry("nod_1", "DE")
	e.asnCountry = "DE" // the panel's own AS table says DE
	nl := []string{"ipinfo", "ipwho_is", "country_is", "geojs", "ipquery", "ipapi_co", "ip_api"}
	for _, id := range nl {
		e.over[id] = answer{Reason: "ok", Country: "NL"}
	}
	for _, id := range []string{"cloudflare"} {
		e.over[id] = answer{Reason: "ok", Country: "DE"}
	}
	for i := 0; i < 2; i++ {
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
	}
	if c := conds(e)["ip_country_mismatch|nod_1|v4"]; c == nil || c["seen"] != "NL" {
		t.Fatalf("setup: the alert is %v", conds(e))
	}
	if g := e.get("nod_1").Results[0].GeoDb; !g.AlertOpen {
		t.Fatalf("setup: %+v", g)
	}

	for _, id := range nl {
		e.switchTo(kindIPRegion, id, false)
	}
	if c := conds(e)["ip_country_mismatch|nod_1|v4"]; c != nil {
		t.Errorf("the sources that said NL are off, the rest say DE, and the alert says %v", c)
	}
	if g := e.get("nod_1").Results[0].GeoDb; g.AlertOpen || g.MatchDeclared != "match" {
		t.Errorf("the owner's view of the same: %+v", g)
	}

}

// What a source said of the address (the type, the anonymizer) goes with it when it is switched off.
func TestSwitchedOffSourceTakesItsWordOnTheAddressWithIt(t *testing.T) {
	e := newRegionEnv(t)
	e.over["ip_api"] = answer{Reason: "ok", Country: "NL", Anon: "yes", Type: "hosting"}
	e.runBoth("nod_1", "schedule")
	r := e.get("nod_1").Results[0]
	if r.Reputation.Anonymizer != "yes" || r.Asn.IpType != "hosting" {
		t.Fatalf("setup: %+v / %+v", r.Reputation, r.Asn)
	}
	e.switchTo(kindIPRegion, "ipwho_is", false) // another source: nothing changes
	if r := e.get("nod_1").Results[0]; r.Reputation.Anonymizer != "yes" || r.Asn.IpType != "hosting" {
		t.Errorf("an unrelated switch took the word back: %+v / %+v", r.Reputation, r.Asn)
	}
	e.switchTo(kindIPRegion, "ip_api", false)
	r = e.get("nod_1").Results[0]
	if r.Reputation.Anonymizer != "" || r.Asn.IpType != "unknown" {
		t.Errorf("ip_api is off and its word stays: %+v / %+v", r.Reputation, r.Asn)
	}
	if r.Asn.Number != 64500 {
		t.Errorf("the AS comes from the panel's own table and stays: %+v", r.Asn)
	}
	e.switchTo(kindIPRegion, "ip_api", true)
	if r := e.get("nod_1").Results[0]; r.Reputation.Anonymizer != "yes" {
		t.Errorf("back on, the stored word is shown again: %+v", r.Reputation)
	}
}

// pauseFamily puts every source of a stored family on a pause until the given time, as a run that was limited by all would.
func (e *regionEnv) pauseFamily(id string, fam int64, until time.Time) {
	e.t.Helper()
	r := e.row(id, fam)
	rec := decodeRecord(&r)
	rec.Pause = map[string]int64{}
	for _, in := range nodecheck.Sources() {
		rec.Pause[in.ID] = until.Unix()
	}
	b, _ := json.Marshal(rec)
	r.ResultJSON = string(b)
	if err := e.st.PutNodeCheck(e.ctx, r); err != nil {
		e.t.Fatal(err)
	}
}

// atNextSlot moves the clock to half a minute into the node's next daily slot: its rows are older than the slot, so the scheduler finds
// the check due, and the next slot is a day away.
func (e *regionEnv) atNextSlot(id string) {
	e.t.Helper()
	now := e.clock()
	e.advance(time.Unix(slotStart(id, now)+dayInSeconds+30, 0).Sub(now))
}

// brokenFamily marks every source of a stored family broken (three runs in a row) and tried at the given time.
func (e *regionEnv) brokenFamily(id string, fam int64, tried time.Time) {
	e.t.Helper()
	r := e.row(id, fam)
	rec := decodeRecord(&r)
	rec.Pause, rec.Fail, rec.Tried = map[string]int64{}, map[string]int{}, map[string]int64{}
	for _, in := range nodecheck.Sources() {
		rec.Fail[in.ID], rec.Tried[in.ID] = brokenStreak, tried.Unix()
	}
	b, _ := json.Marshal(rec)
	r.ResultJSON = string(b)
	if err := e.st.PutNodeCheck(e.ctx, r); err != nil {
		e.t.Fatal(err)
	}
}

// ticksTo lets the scheduler work through the given time, a minute at a time, and says the commands it sent.
func (e *regionEnv) ticksTo(d time.Duration) []*agentv1.NodeCheck {
	e.t.Helper()
	before := len(e.link.asked())
	for left := d; left > 0; left -= time.Minute {
		e.advance(min(time.Minute, left))
		e.svc.tick(e.ctx)
		e.svc.Wait()
	}
	return e.link.asked()[before:]
}

func askedFamily(cmds []*agentv1.NodeCheck, fam uint32) int {
	n := 0
	for _, c := range cmds {
		if c.Family == fam && len(c.Sources) > 0 {
			n++
		}
	}
	return n
}

// A family with nothing to ask is passed over and the other one goes on; the node is put off until the family can be asked again:
// not for a whole day when its pause ends a few minutes after the slot.
func TestFamilyWithNothingToAskIsPassedOverAndComesBackWhenItsPauseEnds(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.pauseFamily("nod_1", 4, e.clock().Add(5*time.Minute)) // the pause ends just after the slot began
	v4 := e.row("nod_1", 4)
	before := len(e.link.asked())

	e.svc.tick(e.ctx) // the day's run: IPv4 is paused, IPv6 is not
	e.svc.Wait()
	cmds := e.link.asked()[before:]
	if len(cmds) != 1 || cmds[0].Family != 6 || len(cmds[0].Sources) == 0 {
		t.Fatalf("commands = %+v: IPv4 has nothing to ask, IPv6 must still be asked", cmds)
	}
	if r := e.row("nod_1", 6); r.AtUnix != e.clock().Unix() {
		t.Errorf("IPv6 was not stored: %+v", r)
	}
	if r := e.row("nod_1", 4); r.ResultJSON != v4.ResultJSON || r.AtUnix != v4.AtUnix {
		t.Errorf("IPv4 was passed over and its row changed: %+v", r)
	}
	if n := askedFamily(e.ticksTo(4*time.Minute), 4); n != 0 {
		t.Errorf("IPv4 was asked while its pause stood")
	}
	if n := askedFamily(e.ticksTo(3*time.Minute), 4); n == 0 {
		t.Error("IPv4 was not asked after its pause ended: the node was put off to the next slot, a day away")
	}
}

// The pause of a source that is switched off says nothing: it is never asked, so it is not what the node waits for.
func TestPauseOfASwitchedOffSourceDoesNotShortenTheWait(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.pauseFamily("nod_1", 4, e.clock().Add(3*time.Hour))
	r := e.row("nod_1", 4)
	rec := decodeRecord(&r)
	rec.Pause["ipinfo"] = e.clock().Add(10 * time.Minute).Unix() // the shortest pause, and of a source that is off
	b, _ := json.Marshal(rec)
	r.ResultJSON = string(b)
	if err := e.st.PutNodeCheck(e.ctx, r); err != nil {
		t.Fatal(err)
	}
	e.switchTo(kindIPRegion, "ipinfo", false)

	if n := askedFamily(e.ticksTo(time.Minute), 6); n != 1 {
		t.Fatalf("setup: IPv6 was asked %d times", n)
	}
	if cmds := e.ticksTo(2 * time.Hour); len(cmds) != 0 {
		t.Errorf("%d commands in the two hours the enabled sources are paused: the pause of the source that is off was waited for", len(cmds))
	}
	if n := askedFamily(e.ticksTo(time.Hour), 4); n == 0 {
		t.Error("IPv4 was not asked once the pause of the sources that are on was over")
	}
}

// A source that has been broken for runs is asked once a day: the node comes back when that day is over, not at the next slot.
func TestBrokenSourcesBringTheFamilyBackAtTheEndOfTheirWindow(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.brokenFamily("nod_1", 4, e.clock().Add(-brokenRetry+10*time.Minute)) // the window is over in ten minutes

	if n := askedFamily(e.ticksTo(time.Minute), 6); n != 1 {
		t.Fatalf("setup: IPv6 was asked %d times", n)
	}
	if n := askedFamily(e.ticksTo(5*time.Minute), 4); n != 0 {
		t.Error("IPv4 was asked inside the window of its broken sources")
	}
	if n := askedFamily(e.ticksTo(8*time.Minute), 4); n == 0 {
		t.Error("IPv4 was not asked when the window of its broken sources was over")
	}
}

// openMismatch is a node declared DE that the sources put in NL (seven online answers and the panel's own DB-IP, against Cloudflare
// and the AS table for DE) for two runs: the alert is open.
func openMismatch(t *testing.T) *regionEnv {
	t.Helper()
	e := newRegionEnv(t)
	e.setCountry("nod_1", "DE")
	e.asnCountry = "DE"
	for _, id := range []string{"ipinfo", "ipwho_is", "country_is", "geojs", "ipquery"} {
		e.over[id] = answer{Reason: "ok", Country: "NL"}
	}
	for _, id := range []string{"cloudflare", "ipapi_co", "ip_api"} {
		e.over[id] = answer{Reason: "ok", Country: "DE"}
	}
	for i := 0; i < 2; i++ {
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
	}
	if c := conds(e)["ip_country_mismatch|nod_1|v4"]; c == nil || c["seen"] != "NL" {
		t.Fatalf("setup: the alert is %v", conds(e))
	}
	return e
}

// A tie among the votes that are left closes nothing: only no votes, or votes for the declared country, do.
func TestSwitchesThatLeaveATieKeepTheMismatchAlert(t *testing.T) {
	e := openMismatch(t)
	e.switchTo(kindIPRegion, "ipinfo", false)
	e.switchTo(kindIPRegion, "ipwho_is", false) // NL: three online and DB-IP, DE: three online and the AS table: a tie
	if g := e.get("nod_1").Results[0].GeoDb; g.Consensus != "" {
		t.Fatalf("setup: no tie, the consensus is %q (%+v)", g.Consensus, g.Dissent)
	}
	if conds(e)["ip_country_mismatch|nod_1|v4"] == nil {
		t.Errorf("a tie closed the alert: %v", conds(e))
	}
	if g := e.get("nod_1").Results[0].GeoDb; !g.AlertOpen {
		t.Errorf("a tie closed the alert in the owner's view: %+v", g)
	}
	// one more off and DE wins: closed
	e.switchTo(kindIPRegion, "country_is", false)
	if conds(e)["ip_country_mismatch|nod_1|v4"] != nil {
		t.Errorf("the votes that are left say DE and the alert is still open: %v", conds(e))
	}
}

// Only a source that votes for the country counts: switching off a service of the "services" group, or a flag, does not close the
// alert that waits for two good runs after the declared country was put right.
func TestSwitchingOffAServiceDoesNotSkipTheHysteresis(t *testing.T) {
	e := openMismatch(t)
	e.setCountry("nod_1", "NL") // the declared country was put right: the alert closes after two good runs
	if conds(e)["ip_country_mismatch|nod_1|v4"] == nil {
		t.Fatalf("setup: the alert closed at once: %v", conds(e))
	}
	for _, id := range []string{"google", "bing", "netflix"} {
		e.switchTo(kindIPRegion, id, false)
	}
	if conds(e)["ip_country_mismatch|nod_1|v4"] == nil {
		t.Errorf("switching off a service closed the alert before its two good runs")
	}
	if g := e.get("nod_1").Results[0].GeoDb; !g.AlertOpen {
		t.Errorf("the owner's view: %+v", g)
	}
	// a source that votes does count: the votes left name NL, the declared country
	e.switchTo(kindIPRegion, "ipapi_co", false)
	if conds(e)["ip_country_mismatch|nod_1|v4"] != nil {
		t.Errorf("a vote was switched off and the alert, which the votes that are left no longer support, stays")
	}
}

// The owner's view and the alert say the same: whatever Conditions opens, alert_open is true for, and the other way round.
func TestAlertOpenInTheViewIsTheAlertItself(t *testing.T) {
	e := openMismatch(t)
	agree := func(when string) {
		t.Helper()
		open := conds(e)["ip_country_mismatch|nod_1|v4"] != nil
		if g := e.get("nod_1").Results[0].GeoDb; g.AlertOpen != open {
			t.Errorf("%s: the alert is %v and the view says alert_open=%v (%+v)", when, open, g.AlertOpen, g)
		}
	}
	agree("open")
	e.setCountry("nod_1", "NL")
	agree("declared put right")
	for _, id := range []string{"ipinfo", "ipwho_is", "country_is", "geojs", "ipquery"} {
		e.switchTo(kindIPRegion, id, false)
		agree("off " + id)
	}
	e.switchTo(kindIPRegion, "ipinfo", true)
	agree("one back on")
}

// Two families passed over wait for the nearer one: the family whose pause ends in five minutes is not kept for the three hours the
// other one is broken for.
func TestFamiliesPassedOverWaitForTheNearerOne(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.pauseFamily("nod_1", 4, e.clock().Add(5*time.Minute))
	e.pauseFamily("nod_1", 6, e.clock().Add(3*time.Hour))

	if cmds := e.ticksTo(4 * time.Minute); len(cmds) != 0 {
		t.Fatalf("%d commands while both families are on a pause", len(cmds))
	}
	cmds := e.ticksTo(3 * time.Minute)
	if askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 0 {
		t.Errorf("commands = %+v: IPv4 must come back when its pause ends, IPv6 must go on waiting", cmds)
	}
	if cmds := e.ticksTo(2 * time.Hour); len(cmds) != 0 {
		t.Errorf("%d commands before the pause of IPv6 is over, and IPv4 was answered", len(cmds))
	}
	if n := askedFamily(e.ticksTo(time.Hour), 6); n == 0 {
		t.Error("IPv6 was not asked when its pause was over")
	}
}

// A family that was answered in this slot is not asked again when the node comes back for the other one: it has its row of the day.
func TestFamilyAnsweredInTheSlotIsNotAskedAgainBeforeTheNext(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.pauseFamily("nod_1", 4, e.clock().Add(5*time.Minute))

	cmds := e.ticksTo(time.Minute)
	if askedFamily(cmds, 6) != 1 || askedFamily(cmds, 4) != 0 {
		t.Fatalf("commands = %+v: the slot asks IPv6 only", cmds)
	}
	cmds = e.ticksTo(10 * time.Minute)
	if askedFamily(cmds, 4) != 1 {
		t.Errorf("IPv4 was asked %d times when its pause ended", askedFamily(cmds, 4))
	}
	if askedFamily(cmds, 6) != 0 {
		t.Error("IPv6 was asked again in the slot it was answered in")
	}
	if cmds := e.ticksTo(5 * time.Hour); len(cmds) != 0 {
		t.Errorf("%d commands once both families were answered in the slot", len(cmds))
	}
}

// A source that is let go in the very second after the one the sources were told apart by is waited for (the minute at least), not
// forgotten until the next slot.
func TestSourceLetGoInTheNextSecondIsWaitedFor(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	at := e.clock()
	e.pauseFamily("nod_1", 4, at.Add(time.Second))
	r := e.row("nod_1", 4)
	e.advance(time.Second) // the clock has moved on to that second when the wait is counted
	n, err := e.st.Node(e.ctx, "nod_1")
	if err != nil {
		t.Fatal(err)
	}
	j := &job{node: n, family: 4, prev: &r, off: map[string]bool{}, at: at.Unix()}
	if got := e.svc.idleFor(kinds[kindIPRegion], kindIPRegion, j); got != time.Minute {
		t.Errorf("idleFor = %v, want a minute: the source is let go a second after the one it was left out in", got)
	}
}

// A run that ended in an error is asked again when the node comes back in the same slot, as the family that was not answered at all:
// only an answer is the day's row.
func TestErrorRowOfTheSlotIsAskedAgainWithTheFamilyThatGotNoAnswer(t *testing.T) {
	e := newRegionEnv(t)
	e.link.handler = func(id string, req *agentv1.NodeCheck) (*agentv1.CommandResult, error) {
		if req.Family == 4 {
			return &agentv1.CommandResult{Error: "control_failed"}, nil
		}
		return nil, errors.New("timeout")
	}
	cmds := e.ticksTo(time.Minute)
	if askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 1 {
		t.Fatalf("commands = %+v: both families are asked in the first run", cmds)
	}
	if r := e.row("nod_1", 4); r.State != "error" {
		t.Fatalf("setup: IPv4 = %+v", r)
	}
	cmds = e.ticksTo(time.Hour)
	if askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 1 {
		t.Errorf("commands = %+v: the retry must ask both families, the error of IPv4 is no answer for the day", cmds)
	}
}

// A new address of the node ends the wait of a family that had nothing to ask: its pause was the old address's, so the family is asked
// at once, and the node does not come back every minute for it afterwards.
func TestNewAddressEndsThePauseAndTheWaitOfTheFamily(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.pauseFamily("nod_1", 6, e.clock().Add(20*time.Hour))
	if cmds := e.ticksTo(time.Minute); askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 0 {
		t.Fatalf("setup: commands = %+v", cmds)
	}
	if cmds := e.ticksTo(3 * time.Minute); len(cmds) != 0 {
		t.Fatalf("%d commands while the node waits for the pause", len(cmds))
	}
	e.setAddress("nod_1", "203.0.113.99")
	cmds := e.ticksTo(10 * time.Minute)
	if askedFamily(cmds, 6) != 1 {
		t.Errorf("IPv6 was asked %d times in ten minutes after the address changed, want once: its pause was the old address's", askedFamily(cmds, 6))
	}
	cmds = append(cmds, e.ticksTo(time.Hour)...)
	if askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 1 {
		t.Errorf("in an hour after the change IPv4 was asked %d times and IPv6 %d, want once each", askedFamily(cmds, 4), askedFamily(cmds, 6))
	}
	for _, f := range []int64{4, 6} {
		if r := e.row("nod_1", f); r.AddrTag != addrTag("203.0.113.99") {
			t.Errorf("family %d has the row of the old address", f)
		}
	}
}

// A new address when the family still has nothing to ask (its sources are broken, and that is not the address's doing): the node looks
// at it once, then waits for the end of the window as it did, and does not come back every minute.
func TestNewAddressWithNothingToAskOpensTheWaitOnlyOnce(t *testing.T) {
	e := newRegionEnv(t)
	e.runBoth("nod_1", "schedule")
	e.atNextSlot("nod_1")
	e.brokenFamily("nod_1", 6, e.clock().Add(-brokenRetry+time.Hour)) // the window ends in an hour
	if cmds := e.ticksTo(time.Minute); askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 0 {
		t.Fatalf("setup: commands = %+v", cmds)
	}
	passed := strings.Count(e.logs.String(), "family passed over")
	e.setAddress("nod_1", "203.0.113.99")
	cmds := e.ticksTo(30 * time.Minute)
	if n := strings.Count(e.logs.String(), "family passed over") - passed; n != 1 {
		t.Errorf("IPv6 was looked at and passed over %d times in half an hour after the change, want once: the node comes back every minute", n)
	}
	if askedFamily(cmds, 4) != 1 || askedFamily(cmds, 6) != 0 {
		t.Errorf("in half an hour after the change IPv4 was asked %d times and IPv6 %d, want once and never: no run every minute", askedFamily(cmds, 4), askedFamily(cmds, 6))
	}
	cmds = e.ticksTo(2 * time.Hour)
	if askedFamily(cmds, 6) != 1 || askedFamily(cmds, 4) != 0 {
		t.Errorf("after the window IPv6 was asked %d times and IPv4 %d, want once and never again", askedFamily(cmds, 6), askedFamily(cmds, 4))
	}
}

// A source that is off by default (one the owner has not asked for: it is "disabled" in every record from the start) says nothing
// about the alert: the hysteresis of two good runs works with it as it does without. (The table of the agent has no such geo source
// yet; a switch that was set before the first run leaves the same record.)
func TestSourceThatWasOffFromTheStartDoesNotCloseTheMismatchAlert(t *testing.T) {
	e := newRegionEnv(t)
	e.switchTo(kindIPRegion, "ipapi_co", false)
	e.setCountry("nod_1", "DE") // every source says NL
	step := func(want bool, why string) {
		t.Helper()
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
		open := conds(e)["ip_country_mismatch|nod_1|v4"] != nil
		if open != want {
			t.Fatalf("%s: alert open = %v, want %v", why, open, want)
		}
		if g := e.get("nod_1").Results[0].GeoDb; g.AlertOpen != open {
			t.Fatalf("%s: the view says alert_open=%v, the alert is %v", why, g.AlertOpen, open)
		}
	}
	step(false, "after one bad run")
	step(true, "after two bad runs")
	if r := e.rec("nod_1", 4); sourcesOfGroup(r, "geo_db")["ipapi_co"].Reason != "disabled" {
		t.Fatalf("setup: the source was asked: %+v", sourcesOfGroup(r, "geo_db")["ipapi_co"])
	}
	e.setCountry("nod_1", "NL")
	step(true, "after one good run")
	step(false, "after two good runs")
}

// The alert that the owner's switches closed stays closed when the next run is judged: the run stores the sources that were switched
// off as "disabled", and nothing then says that they had voted. Without that the alert opened again (seen DE, declared DE) until two
// good runs had passed.
func TestMismatchAlertClosedBySwitchesStaysClosedAfterTheNextRun(t *testing.T) {
	e := openMismatch(t)
	for _, id := range []string{"ipinfo", "ipwho_is", "country_is", "geojs", "ipquery"} { // the sources that said NL
		e.switchTo(kindIPRegion, id, false)
	}
	closed := func(when string) {
		t.Helper()
		if c := conds(e)["ip_country_mismatch|nod_1|v4"]; c != nil {
			t.Errorf("%s: the alert is open: %v", when, c)
		}
		if g := e.get("nod_1").Results[0].GeoDb; g.AlertOpen {
			t.Errorf("%s: the view says alert_open: %+v", when, g)
		}
	}
	closed("at once")
	for i := 1; i <= 2; i++ {
		e.runBoth("nod_1", "schedule")
		e.advance(time.Hour)
		if r := e.rec("nod_1", 4); sourcesOfGroup(r, "geo_db")["ipinfo"].Reason != "disabled" {
			t.Fatalf("setup: the source was asked: %+v", sourcesOfGroup(r, "geo_db")["ipinfo"])
		}
		closed("after run " + string(rune('0'+i)))
	}
	// and the hysteresis starts from nothing: a mismatch that comes back opens the alert after two runs
	e.setCountry("nod_1", "NL")
	e.runBoth("nod_1", "schedule")
	e.advance(time.Hour)
	if conds(e)["ip_country_mismatch|nod_1|v4"] != nil {
		t.Error("one run of a mismatch opened the alert")
	}
}
