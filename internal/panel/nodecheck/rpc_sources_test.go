//go:build !js

package nodecheck

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
)

func (e *regionEnv) sources() map[string]*nodecheckv1.CheckSource {
	e.t.Helper()
	r, err := e.svc.GetCheckSources(e.ctx, connect.NewRequest(&nodecheckv1.GetCheckSourcesRequest{}))
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]*nodecheckv1.CheckSource{}
	for _, s := range r.Msg.Sources {
		k := s.Check + "/" + s.Id
		if out[k] != nil {
			e.t.Fatalf("%s listed twice", k)
		}
		out[k] = s
	}
	return out
}

func (e *regionEnv) setSource(check, id string, on bool) (*nodecheckv1.SetCheckSourceResponse, error) {
	e.t.Helper()
	r, err := e.svc.SetCheckSource(e.ctx, connect.NewRequest(&nodecheckv1.SetCheckSourceRequest{Check: check, Id: id, Enabled: on}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

// Every switch is on but a source that is off until the owner turns it on (OptIn).
func TestGetCheckSourcesListsEverySwitchOn(t *testing.T) {
	e := newRegionEnv(t)
	got := e.sources()
	if len(got) != len(switchItems()) {
		t.Fatalf("%d sources listed, want %d", len(got), len(switchItems()))
	}
	for _, in := range nodecheck.Sources() {
		s := got["ip_region/"+in.ID]
		if s == nil || s.Enabled == in.OptIn || s.Group != in.Group || s.Host != in.Host || s.V6 != in.V6 || s.Plain != in.Plain || s.OptIn != in.OptIn || s.Canary != (in.ID == nodecheck.Canary) {
			t.Errorf("ip_region/%s: %+v, agent says %+v", in.ID, s, in)
		}
	}
	for _, d := range siteList {
		s := got["site_reach/"+d.ID]
		wantGroup := d.Group
		if d.Control {
			wantGroup = siteGroupControl
		}
		if s == nil || !s.Enabled || s.Group != wantGroup || s.Host != d.Host || s.Canary {
			t.Errorf("site_reach/%s: %+v, list says %+v", d.ID, s, d)
		}
	}
	if !got["ip_region/netflix"].Enabled || !got["site_reach/netflix"].Enabled || got["ip_region/netflix"].Group != "flags" || got["site_reach/netflix"].Group != siteGroupGeo {
		t.Errorf("netflix is two switches: %+v / %+v", got["ip_region/netflix"], got["site_reach/netflix"])
	}
	// public names only: no node, no address
	b, _ := protojson.Marshal(&nodecheckv1.GetCheckSourcesResponse{Sources: func() (l []*nodecheckv1.CheckSource) {
		for _, s := range got {
			l = append(l, s)
		}
		return
	}()})
	for _, secret := range []string{nodeAddr, egressAddr, "nod_1", "ams1"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("the list holds %q", secret)
		}
	}
	// ip_region first, in the agent's order, then the sites, then the controls
	r, _ := e.svc.GetCheckSources(e.ctx, connect.NewRequest(&nodecheckv1.GetCheckSourcesRequest{}))
	if first := r.Msg.Sources[0]; first.Id != nodecheck.Canary || first.Check != "ip_region" || !first.Canary {
		t.Errorf("the first is %+v", first)
	}
	if last := r.Msg.Sources[len(r.Msg.Sources)-1]; last.Group != siteGroupControl {
		t.Errorf("the last is %+v", last)
	}
}

func TestSetCheckSource(t *testing.T) {
	e := newRegionEnv(t)

	r, err := e.setSource("ip_region", "ipinfo", false)
	if err != nil || r.Source.Id != "ipinfo" || r.Source.Enabled || r.Source.Check != "ip_region" || r.Source.Host != "ipinfo.io" {
		t.Fatalf("switch off: %+v, %v", r, err)
	}
	if got := e.sources(); got["ip_region/ipinfo"].Enabled || !got["ip_region/geojs"].Enabled || !got["site_reach/spotify"].Enabled {
		t.Errorf("only ipinfo is off: %+v", got["ip_region/ipinfo"])
	}
	if v, err := e.st.Setting(e.ctx, "nodecheck.source.ipinfo"); err != nil || v != "0" {
		t.Errorf("stored %q, %v", v, err)
	}
	// the same switch twice is the same state, and back on
	if r, err := e.setSource("ip_region", "ipinfo", false); err != nil || r.Source.Enabled {
		t.Errorf("again: %+v, %v", r, err)
	}
	if r, err := e.setSource("ip_region", "ipinfo", true); err != nil || !r.Source.Enabled {
		t.Errorf("back on: %+v, %v", r, err)
	}
	if got := e.sources(); !got["ip_region/ipinfo"].Enabled {
		t.Error("ipinfo is not on again")
	}

	// the flag and the site of the same name are two switches
	if _, err := e.setSource("site_reach", "netflix", false); err != nil {
		t.Fatal(err)
	}
	if got := e.sources(); got["site_reach/netflix"].Enabled || !got["ip_region/netflix"].Enabled {
		t.Errorf("netflix: site %v, flag %v", got["site_reach/netflix"].Enabled, got["ip_region/netflix"].Enabled)
	}
	if v, err := e.st.Setting(e.ctx, "nodecheck.site.netflix"); err != nil || v != "0" {
		t.Errorf("stored %q, %v", v, err)
	}

	// what is not a source of the check is refused, and nothing is written for it
	for name, tc := range map[string][2]string{
		"no check":              {"", "ipinfo"},
		"a check that is not":   {"tspu_reach", "ipinfo"},
		"no id":                 {"ip_region", ""},
		"an unknown id":         {"ip_region", "from_the_future"},
		"a site of the other":   {"ip_region", "spotify"},
		"a source of the other": {"site_reach", "ipinfo"},
		"an offline vote":       {"ip_region", "iptoasn"},
		"a key":                 {"ip_region", "../ipinfo"},
	} {
		if _, err := e.setSource(tc[0], tc[1], false); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid_argument", name, err)
		}
	}
	rows, err := e.st.SettingValues(e.ctx, []string{"nodecheck.source.", "nodecheck.source.spotify", "nodecheck.site.ipinfo", "nodecheck.source.iptoasn"})
	if err != nil || len(rows) != 0 {
		t.Errorf("a refused switch wrote %v, %v", rows, err)
	}
}

// Two switches made together both stay (one key to a source, one statement to a write).
func TestSwitchesMadeTogetherDoNotUndoEachOther(t *testing.T) {
	e := newRegionEnv(t)
	var wg sync.WaitGroup
	for _, in := range nodecheck.Sources() {
		if in.ID == nodecheck.Canary {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.setSource("ip_region", in.ID, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for k, s := range e.sources() {
		if s.Check == "ip_region" && s.Id != nodecheck.Canary && s.Enabled {
			t.Errorf("%s is on: a switch was lost", k)
		}
	}
	if !e.sources()["ip_region/cloudflare"].Enabled {
		t.Error("the canary was switched by the others")
	}
}

func TestSwitchIsAudited(t *testing.T) {
	e := newRegionEnv(t)
	if _, err := e.setSource("site_reach", "spotify", false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setSource("ip_region", "ipinfo", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.setSource("ip_region", "nope", true); err == nil {
		t.Fatal("setup")
	}
	rows, err := e.st.ListAudit(e.ctx, "", 0, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("audit = %+v %v: two switches are two rows, and a refused one is none", rows, err)
	}
	for _, r := range rows {
		if r.Action != "node.check_source" || r.Result != "ok" {
			t.Errorf("row = %+v", r)
		}
		for _, secret := range []string{nodeAddr, egressAddr, "nod_1"} {
			if strings.Contains(r.Params, secret) {
				t.Errorf("the audit row holds %q: %s", secret, r.Params)
			}
		}
	}
	var seen []string
	for _, r := range rows {
		var p map[string]any
		if err := json.Unmarshal([]byte(r.Params), &p); err != nil || len(p) != 3 {
			t.Fatalf("params = %q", r.Params)
		}
		seen = append(seen, fmt.Sprint(p["check"], "/", p["source"], "/", p["enabled"]))
	}
	slices.Sort(seen)
	if !slices.Equal(seen, []string{"ip_region/ipinfo/true", "site_reach/spotify/false"}) {
		t.Errorf("audited %v", seen)
	}
}

// What a check that was off put its nodes off for is not waited out when the owner switches again.
func TestSwitchBackOnDoesNotWaitOutTheRetry(t *testing.T) {
	e := newRegionEnv(t)
	if _, err := e.setSource("ip_region", nodecheck.Canary, false); err != nil {
		t.Fatal(err)
	}
	e.runBoth("nod_1", "schedule")
	if !e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock()) {
		t.Fatal("setup: no retry was put off")
	}
	e.svc.later("nod_1", kindSiteReach, time.Hour)
	if _, err := e.setSource("ip_region", nodecheck.Canary, true); err != nil {
		t.Fatal(err)
	}
	if e.svc.heldOrWaiting("nod_1", kindIPRegion, e.clock()) {
		t.Error("the check waits for its hour with the canary back on")
	}
	e.svc.tick(e.ctx)
	e.svc.Wait()
	if n := len(e.commandsOf(kindIPRegion)); n != 2 {
		t.Errorf("%d commands after the switch, want the run of both families", n)
	}
}
