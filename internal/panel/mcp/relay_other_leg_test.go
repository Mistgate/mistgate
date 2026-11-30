//go:build !js

package mcp

import (
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The probe of the leg over the family not in use, as the tools show and ask for it: the family and the stage, never an address.

func TestRelayViewsShowTheOtherLegAndNoAddress(t *testing.T) {
	e := newTestEnv(t)
	rly := e.w.relay.find("rly_1")
	rly.ActiveLeg, rly.Leg = "4", "auto"
	rly.Check.To = "[" + canaryAddr6 + "]:443" // what the panel keeps and the views must not copy
	rly.OtherLeg = &adminv1.RelayStage{Status: "fail", Code: "timeout", SenderName: "nl1", Family: "6", AtUnix: 1790842000}
	rly.OtherReverseReach = &adminv1.RelayStage{Status: "ok", SenderName: "de1", Verdict: "ours", Family: "6", AtUnix: 1790842001}
	e.w.relay.cands[0].LegV4 = &adminv1.RelayReachHint{Verdict: "reach", Source: "relay_check", AtUnix: 1790842000}
	e.w.relay.cands[0].LegV6 = &adminv1.RelayReachHint{Verdict: "no_address", Source: "relay_check"}

	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	out := mustOK(t, s, "relays_list", map[string]any{})
	noCanary(t, "relays_list", out)
	if strings.Contains(out, `"to"`) || strings.Contains(out, "2001:db8") {
		t.Errorf("relays_list names a target: %s", out)
	}
	list := decode[RelaysV](t, out)
	var got relayV
	for _, r := range list.Relays {
		if r.ID == "rly_1" {
			got = r
		}
	}
	if got.OtherLeg == nil || got.OtherLeg.Status != "fail" || got.OtherLeg.Code != "timeout" || got.OtherLeg.Family != "6" || got.OtherLeg.Sender != "nl1" ||
		got.OtherReverseReach == nil || got.OtherReverseReach.Status != "ok" || got.OtherReverseReach.Family != "6" {
		t.Fatalf("other leg = %+v, reverse %+v", got.OtherLeg, got.OtherReverseReach)
	}
	for _, r := range list.Relays {
		if r.ID != "rly_1" && (r.OtherLeg != nil || r.OtherReverseReach != nil) {
			t.Errorf("%s shows a probe it never had", r.ID)
		}
	}

	out = mustOK(t, s, "relay_candidates", map[string]any{"node": "nl1"})
	noCanary(t, "relay_candidates", out)
	if strings.Contains(out, `"to"`) || strings.Contains(out, "2001:db8") {
		t.Errorf("relay_candidates names a target: %s", out)
	}
	cands := decode[RelayCandidatesV](t, out)
	if c := cands.Candidates[0]; c.LegV4 == nil || c.LegV4.Verdict != "reach" || c.LegV4.Source != "relay_check" || c.LegV6 == nil || c.LegV6.Verdict != "no_address" {
		t.Errorf("leg hints = %+v / %+v", c.LegV4, c.LegV6)
	}
	if c := cands.Candidates[1]; c.LegV4 != nil || c.LegV6 != nil {
		t.Errorf("a server with no relay has leg hints: %+v / %+v", c.LegV4, c.LegV6)
	}
}

func TestRelayCheckAsksForTheOtherLegOnlyWhenToldTo(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	mustOK(t, s, "relay_check", map[string]any{"relay_id": "rly_2"})
	mustOK(t, s, "relay_check", map[string]any{"relay_id": "rly_2", "other_leg": true})
	f := &e.w.relay
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.checks) != 2 || f.checks[0].GetOtherLeg() || !f.checks[1].GetOtherLeg() || f.checks[1].GetReverseReach() {
		t.Fatalf("check requests = %+v", f.checks)
	}
}

func TestRelayLegPlanSaysWhatTheOtherFamilyFound(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	rly := e.w.relay.find("rly_1")
	rly.ActiveLeg, rly.Leg = "4", "ipv4"

	p := planOf(t, s, "relay", map[string]any{"action": "leg", "relay_id": "rly_1", "leg": "ipv6"})
	if f := factOf(t, p, "other_leg"); !strings.HasPrefix(f.Value, "IPv6: not probed") {
		t.Errorf("before any probe: %+v", f)
	}
	rly.OtherLeg = &adminv1.RelayStage{Status: "ok", SenderName: "nl1", Family: "6", AtUnix: 1790842000}
	p = planOf(t, s, "relay", map[string]any{"action": "leg", "relay_id": "rly_1", "leg": "ipv6"})
	if f := factOf(t, p, "other_leg"); !strings.HasPrefix(f.Value, "IPv6: ok at ") {
		t.Errorf("after a passing probe: %+v", f)
	}
	rly.ActiveLeg = "6"
	rly.Leg = "ipv6"
	p = planOf(t, s, "relay", map[string]any{"action": "leg", "relay_id": "rly_1", "leg": "ipv4"})
	if f := factOf(t, p, "other_leg"); !strings.HasPrefix(f.Value, "IPv4: ") {
		t.Errorf("a relay on IPv6 names IPv4 as the other family: %+v", f)
	}
}
