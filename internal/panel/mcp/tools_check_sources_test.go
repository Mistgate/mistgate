//go:build !js

package mcp

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
)

// The fake panel keeps the switches of the checks: a short list with the collision that matters (netflix is a flag of the IP region
// check and a site of the site check), the canary, an opt-in source and a control.
var (
	switchMu  sync.Mutex
	switchOn  map[string]bool
	switchSet []*nodecheckv1.SetCheckSourceRequest
)

func switchKey(check, id string) string { return check + "/" + id }

func useCheckSources(t *testing.T) {
	t.Helper()
	useFakeNodeCheck(t)
	switchMu.Lock()
	switchOn = map[string]bool{}
	switchSet = nil
	switchMu.Unlock()
}

func switchList() []*nodecheckv1.CheckSource {
	items := []*nodecheckv1.CheckSource{
		{Check: "ip_region", Id: "cloudflare", Group: "geo_db", Host: "cloudflare.com", Canary: true, V6: true, Plain: true},
		{Check: "ip_region", Id: "ipinfo", Group: "geo_db", Host: "ipinfo.io", V6: true},
		{Check: "ip_region", Id: "ip2location", Group: "geo_db", Host: "api.ip2location.io", OptIn: true},
		{Check: "ip_region", Id: "netflix", Group: "flags", Host: "netflix.com"},
		{Check: "site_reach", Id: "netflix", Group: "geo_restricted", Host: "www.netflix.com"},
		{Check: "site_reach", Id: "control_one", Group: "controls", Host: "example.com"},
	}
	for _, s := range items {
		on, set := switchOn[switchKey(s.Check, s.Id)]
		s.Enabled = !s.OptIn
		if set {
			s.Enabled = on
		}
	}
	return items
}

func (f *fakeNodeCheck) GetCheckSources(context.Context, *connect.Request[nodecheckv1.GetCheckSourcesRequest]) (*connect.Response[nodecheckv1.GetCheckSourcesResponse], error) {
	switchMu.Lock()
	defer switchMu.Unlock()
	return connect.NewResponse(&nodecheckv1.GetCheckSourcesResponse{Sources: switchList()}), nil
}

func (f *fakeNodeCheck) SetCheckSource(_ context.Context, r *connect.Request[nodecheckv1.SetCheckSourceRequest]) (*connect.Response[nodecheckv1.SetCheckSourceResponse], error) {
	switchMu.Lock()
	defer switchMu.Unlock()
	switchSet = append(switchSet, r.Msg)
	switchOn[switchKey(r.Msg.GetCheck(), r.Msg.GetId())] = r.Msg.GetEnabled()
	for _, s := range switchList() {
		if s.Check == r.Msg.GetCheck() && s.Id == r.Msg.GetId() {
			return connect.NewResponse(&nodecheckv1.SetCheckSourceResponse{Source: s}), nil
		}
	}
	return nil, connect.NewError(connect.CodeInvalidArgument, nil)
}

func switchCalls() []*nodecheckv1.SetCheckSourceRequest {
	switchMu.Lock()
	defer switchMu.Unlock()
	return slices.Clone(switchSet)
}

func TestNodeCheckSourcesIsReadOnlyAndOpenToEveryProfile(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	for _, p := range []Profile{ProfileReadonly, ProfileOperator, ProfileAdmin} {
		_, secret := e.token(p)
		s := e.session(secret)
		names := toolNames(t, s)
		if !slices.Contains(names, "node_check_sources") {
			t.Errorf("the %s profile does not see node_check_sources", p)
		}
		if slices.Contains(names, "node_check_source_plan") != (p == ProfileAdmin) {
			t.Errorf("the %s profile and node_check_source_plan: %v", p, names)
		}
		for tool := range s.Tools(context.Background(), nil) {
			if tool.Name != "node_check_sources" {
				continue
			}
			if a := tool.Annotations; a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
				t.Errorf("annotations = %+v: want read-only and closed world", a)
			}
			if !strings.Contains(tool.Description, "starts nothing") {
				t.Errorf("description = %q", tool.Description)
			}
		}
	}
}

func TestNodeCheckSourcesListsTheSwitchesAndCountsWhatIsOff(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)

	out := mustOK(t, s, "node_check_sources", map[string]any{})
	noCanary(t, "node_check_sources", out)
	v := decode[CheckSourcesV](t, out)
	if len(v.Sources) != 6 || v.Off != 1 || !strings.Contains(v.Note, "canary") {
		t.Fatalf("result = %+v", v)
	}
	by := map[string]checkSourceV{}
	for _, x := range v.Sources {
		by[x.Check+"/"+x.ID] = x
	}
	if c := by["ip_region/cloudflare"]; !c.Canary || !c.Enabled || c.Host != "cloudflare.com" {
		t.Errorf("canary = %+v", c)
	}
	if o := by["ip_region/ip2location"]; !o.OptIn || o.Enabled {
		t.Errorf("opt-in = %+v", o)
	}
	if by["ip_region/netflix"].Group != "flags" || by["site_reach/netflix"].Group != "geo_restricted" {
		t.Errorf("netflix is two switches: %+v / %+v", by["ip_region/netflix"], by["site_reach/netflix"])
	}

	// one check only
	v = decode[CheckSourcesV](t, mustOK(t, s, "node_check_sources", map[string]any{"check": "site_reach"}))
	if len(v.Sources) != 2 || v.Sources[0].Check != "site_reach" || v.Off != 0 {
		t.Errorf("site_reach only: %+v", v)
	}
	mustFail(t, s, "node_check_sources", map[string]any{"check": "tspu_reach"})
}

func TestNodeCheckSourceChangeWaitsForTheOwnerAndSwitchesOne(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)

	p := planOf(t, s, "node_check_source", map[string]any{"check": "site_reach", "id": "netflix", "enabled": false})
	if !p.NeedsApproval || len(p.Danger) != 1 || p.Danger[0] != dangerFleet {
		t.Fatalf("plan = %+v", p)
	}
	if f := factOf(t, p, "check"); f.Value != "site_reach" {
		t.Errorf("check = %+v", f)
	}
	if f := factOf(t, p, "name"); f.Value != "netflix" {
		t.Errorf("name = %+v", f)
	}
	from, to := factOf(t, p, "from"), factOf(t, p, "to")
	if from.Code != "boolean" || from.Params["value"] != "true" || to.Code != "boolean" || to.Params["value"] != "false" {
		t.Errorf("from %+v to %+v", from, to)
	}
	if len(switchCalls()) != 0 {
		t.Fatal("planning switched something")
	}

	e.plans.decide(p.PlanID, true)
	applyOf(t, s, "node_check_source", p.ConfirmToken)
	if got := switchCalls(); len(got) != 1 || got[0].GetCheck() != "site_reach" || got[0].GetId() != "netflix" || got[0].GetEnabled() {
		t.Fatalf("SetCheckSource calls: %+v", got)
	}
	if c := e.w.calls("/mistgate.nodecheck.v1.NodeCheckService/SetCheckSource"); len(c) != 1 || c[0].Approved != p.PlanID || c[0].Planning {
		t.Errorf("approval grant: %+v", c)
	}
	if pl := storedPlan(t, e, p.PlanID); pl.OutcomeCode != "node_check_source_changed" || pl.OutcomeParams != `{"check":"site_reach","enabled":"false","name":"netflix"}` {
		t.Errorf("outcome: %q %q", pl.OutcomeCode, pl.OutcomeParams)
	}
	// the flag of the same name is the other switch and was not touched
	rs := e.session(secret)
	v := decode[CheckSourcesV](t, mustOK(t, rs, "node_check_sources", map[string]any{}))
	for _, x := range v.Sources {
		if x.Check == "ip_region" && x.ID == "netflix" && !x.Enabled {
			t.Error("the flag was switched off with the site")
		}
		if x.Check == "site_reach" && x.ID == "netflix" && x.Enabled {
			t.Error("the site is still on")
		}
	}
}

func TestNodeCheckSourcePlanRefusesWhatItCannotDescribe(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	for name, args := range map[string]map[string]any{
		"no check":             {"id": "ipinfo", "enabled": false},
		"another check":        {"check": "tspu_reach", "id": "ipinfo", "enabled": false},
		"an unknown id":        {"check": "ip_region", "id": "from_the_future", "enabled": false},
		"a site of the other":  {"check": "ip_region", "id": "control_one", "enabled": false},
		"already off":          {"check": "ip_region", "id": "ip2location", "enabled": false},
		"already on":           {"check": "ip_region", "id": "ipinfo", "enabled": true},
		"an address for an id": {"check": "ip_region", "id": "203.0.113.7", "enabled": false},
	} {
		got := mustFail(t, s, "node_check_source_plan", args)
		noCanary(t, name, got)
	}
	if len(switchCalls()) != 0 {
		t.Error("a refused plan switched something")
	}
}

func TestSwitchingOffTheCanaryIsSaidInThePlan(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	p := planOf(t, s, "node_check_source", map[string]any{"check": "ip_region", "id": "cloudflare", "enabled": false})
	if !strings.Contains(p.Summary, "canary") || !strings.Contains(p.Summary, "no node runs") {
		t.Errorf("summary = %q", p.Summary)
	}
	if q := planOf(t, s, "node_check_source", map[string]any{"check": "ip_region", "id": "ipinfo", "enabled": false}); strings.Contains(q.Summary, "canary") {
		t.Errorf("an ordinary source is called the canary: %q", q.Summary)
	}
}

// No token reaches SetCheckSource directly, whatever its profile: only a plan the owner approved does.
func TestNodeCheckSourceIsNotOpenToATokenWithoutAPlan(t *testing.T) {
	useCheckSources(t)
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	p := planOf(t, s, "node_check_source", map[string]any{"check": "ip_region", "id": "ipinfo", "enabled": false})
	// not decided by the owner: the apply must not switch
	mustFail(t, s, "node_check_source_apply", map[string]any{"confirm_token": p.ConfirmToken})
	if len(switchCalls()) != 0 {
		t.Error("an undecided plan switched")
	}
}
