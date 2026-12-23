//go:build !js

package mcp

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func portArgs(kv ...any) map[string]any {
	var list []any
	for i := 0; i+1 < len(kv); i += 2 {
		list = append(list, map[string]any{"inbound_id": kv[i], "port": kv[i+1]})
	}
	return map[string]any{"node": nodeA, "port": list}
}

func hasFact(facts []Fact, code string) bool {
	return slices.ContainsFunc(facts, func(f Fact) bool { return f.Code == code })
}

// The port of a profile that is on the node: the plan only asks the panel and shows the port now and after, the owner approves, the
// apply writes that one server; 0 goes back to the profile's own port.
func TestNodeUpdateMovesAServerToAnotherPort(t *testing.T) {
	e := newTestEnv(t)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)

	p := planOf(t, s, "node_update", portArgs("inb_1", 2053))
	if !p.NeedsApproval || !slices.Contains(p.Danger, dangerFleet) || !slices.Contains(p.Danger, dangerPage) {
		t.Fatalf("plan danger %+v", p.Danger)
	}
	if f := factIn(t, p.Facts, "port"); f.Code != "change" || f.Params["from"] != "443" || f.Params["to"] != "2053" {
		t.Errorf("port: %+v", f)
	}
	if f := factIn(t, p.Facts, "profile_name"); !f.Untrusted || f.Value != "Main" {
		t.Errorf("profile: %+v", f)
	}
	if !hasFact(p.Facts, "port_effect_link") || hasFact(p.Facts, "port_effect_awg") || hasFact(p.Facts, "port_lossy_allowed") {
		t.Errorf("effects: %+v", p.Facts)
	}
	if len(e.w.inboundUpdateReq) != 1 || !e.w.inboundUpdateReq[0].GetValidateOnly() || e.w.inboundUpdateReq[0].GetPortOverride() != 2053 || e.w.inboundUpdateReq[0].GetAllowLossyPort() || e.w.inboundPorts["inb_1"] != 0 {
		t.Fatalf("the plan wrote or sent %+v", e.w.inboundUpdateReq)
	}
	if !hasFact(p.Facts, "port_effect_relay") { // rly_1 goes to inb_1
		t.Errorf("the card is silent about the relay to the server: %+v", p.Facts)
	}
	approvePlan(t, e, p)
	applyOf(t, s, "node_update", p.ConfirmToken)
	last := e.w.inboundUpdateReq[len(e.w.inboundUpdateReq)-1]
	if e.w.inboundPorts["inb_1"] != 2053 || last.GetValidateOnly() || last.GetInboundId() != "inb_1" || last.DirectInSubscriptions != nil || last.Enabled != nil || last.TlsServerNameOverride != nil || last.PublicPort != nil {
		t.Fatalf("applied %+v, port %d", last, e.w.inboundPorts["inb_1"])
	}

	back := planOf(t, s, "node_update", portArgs("inb_1", 0))
	if f := factIn(t, back.Facts, "port"); f.Params["from"] != "2053" || f.Params["to"] != "443" {
		t.Errorf("back to the profile's port: %+v", f)
	}
	approvePlan(t, e, back)
	applyOf(t, s, "node_update", back.ConfirmToken)
	if last := e.w.inboundUpdateReq[len(e.w.inboundUpdateReq)-1]; last.PortOverride == nil || e.w.inboundPorts["inb_1"] != 0 {
		t.Fatalf("0 did not clear the override: %+v", last)
	}
}

// Somebody moves the server between the plan and the apply: the plan does not go over it.
func TestNodeUpdatePortPlanIsStaleAfterAnotherPortChange(t *testing.T) {
	e := newTestEnv(t)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	for name, plan := range map[string]map[string]any{"a port plan": portArgs("inb_1", 2053), "a plan of the name": {"node": nodeA, "name": "de9"}} {
		p := planOf(t, s, "node_update", plan)
		approvePlan(t, e, p)
		e.w.inboundPorts["inb_1"] = 8443
		if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "make a new plan") {
			t.Fatalf("%s: %s", name, got)
		}
		if e.w.inboundPorts["inb_1"] != 8443 || len(e.w.nodeUpdateReq) != 0 {
			t.Fatalf("%s wrote over the change", name)
		}
		e.w.inboundPorts["inb_1"] = 0
	}
	// the profile's own port moves with the profile, no override says it
	p := planOf(t, s, "node_update", portArgs("inb_1", 2053))
	approvePlan(t, e, p)
	e.w.profilePort = 9000
	if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "make a new plan") {
		t.Errorf("the profile's port after the plan: %s", got)
	}
	e.w.profilePort = 0
	p = planOf(t, s, "node_update", portArgs("inb_1", 2053))
	approvePlan(t, e, p)
	e.w.inboundPorts["inb_1"] = 443 // the same port, now held by the server itself
	if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "make a new plan") {
		t.Errorf("an override of the same port after the plan: %s", got)
	}
	e.w.inboundPorts["inb_1"] = 0
	// each of these would have refused the plan, or changes what it said
	for name, change := range map[string]func(on bool){
		"switched off": func(on bool) { e.w.inboundOff["inb_1"] = on },
		"public port":  func(on bool) { e.w.inboundPublic = map[bool]uint32{true: 443}[on] },
		"CDN":          func(on bool) { e.w.inboundCDN = on },
	} {
		p := planOf(t, s, "node_update", portArgs("inb_1", 2053))
		approvePlan(t, e, p)
		change(true)
		if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "make a new plan") || e.w.inboundPorts["inb_1"] != 0 {
			t.Errorf("%s after the plan: %s", name, got)
		}
		change(false)
	}
}

// The check of the first port takes time: a second server moved by somebody meanwhile is not written over, and the owner's screen gets
// the code that says a part is saved.
func TestNodeUpdatePortStopsAtAServerChangedMeanwhile(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality = true
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	p := planOf(t, s, "node_update", portArgs("inb_1", 2053, "inb_vl", 2083))
	approvePlan(t, e, p)
	e.w.onPortSaved = func(id string) {
		if id == "inb_1" {
			e.w.inboundPorts["inb_vl"] = 8443
		}
	}
	got := applyError(t, s, "node_update", p.ConfirmToken)
	if !strings.Contains(got, "changed while the plan was applied") || !strings.Contains(got, "already saved from this plan: 1 port") || e.w.inboundPorts["inb_vl"] != 8443 {
		t.Fatalf("apply: %s, ports %v", got, e.w.inboundPorts)
	}
	if out := storedPlan(t, e, p.PlanID).OutcomeCode; out != "node_ports_partial" {
		t.Errorf("the owner's screen gets %+v", out)
	}
}

// Services that share a TCP port: the one that stood there alone, and the one that stays alone, are started again by the node.
func TestRestartedNeighbour(t *testing.T) {
	in := func(id, protocol string, port uint32, on bool) *adminv1.Inbound {
		return &adminv1.Inbound{Id: id, ProfileName: id, Protocol: protocol, Port: port, Enabled: on}
	}
	moved := in("moved", "vless", 443, true)
	for name, c := range map[string]struct {
		moved  *adminv1.Inbound
		others []*adminv1.Inbound
		want   string
	}{
		"alone":           {moved, nil, ""},
		"one stays":       {moved, []*adminv1.Inbound{in("tt", "trusttunnel", 443, true)}, "tt"},
		"two stay":        {moved, []*adminv1.Inbound{in("tt", "trusttunnel", 443, true), in("mt", "mtproto", 443, true)}, ""},
		"another is off":  {moved, []*adminv1.Inbound{in("tt", "trusttunnel", 443, false)}, ""},
		"another port":    {moved, []*adminv1.Inbound{in("tt", "trusttunnel", 8443, true)}, ""},
		"UDP beside it":   {moved, []*adminv1.Inbound{in("hy", "hysteria2", 443, true)}, ""},
		"UDP itself":      {in("hy", "hysteria2", 443, true), []*adminv1.Inbound{in("tt", "trusttunnel", 443, true)}, ""},
		"one of two left": {moved, []*adminv1.Inbound{in("tt", "trusttunnel", 443, true), in("mt", "mtproto", 443, false)}, "tt"},
	} {
		if got := restartedNeighbour(c.moved, 443, append(c.others, c.moved)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// AmneziaWG: the keys of the profile go outdated on every node, and the card says so; beside another protocol both effects are told once.
func TestNodeUpdatePortNamesTheNeighbourThatRestarts(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality, e.w.sharedTCP = true, true
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	if f := factIn(t, planOf(t, s, "node_update", portArgs("inb_vl", 2053)).Facts, "port_neighbour"); f.Value != "Tunnel" || !f.Untrusted {
		t.Errorf("leaving the shared port: %+v", f)
	}
	e.w.inboundPorts["inb_vl"] = 2053
	if f := factIn(t, planOf(t, s, "node_update", portArgs("inb_vl", 443)).Facts, "port_neighbour"); f.Value != "Tunnel" {
		t.Errorf("coming to the port: %+v", f)
	}
}

func TestNodeUpdatePortTellsWhatHappensToAWGKeys(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality = true
	e.w.awgStatus = map[string]*adminv1.AwgInboundStatus{nodeA: {}}
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	p := planOf(t, s, "node_update", portArgs("inb_awg", 51999))
	if !hasFact(p.Facts, "port_effect_awg") || hasFact(p.Facts, "port_effect_link") || hasFact(p.Facts, "port_effect_relay") {
		t.Fatalf("effects of an AmneziaWG port: %+v", p.Facts)
	}
	e.w.awgVersion = "wg" // nobody can take such a key on their page: the owner puts the new file on the device
	p = planOf(t, s, "node_update", portArgs("inb_awg", 51999))
	if !hasFact(p.Facts, "port_effect_wg") || hasFact(p.Facts, "port_effect_awg") || hasFact(p.Facts, "port_effect_link") {
		t.Fatalf("effects of a plain WireGuard port: %+v", p.Facts)
	}
	e.w.awgVersion = "3.1"
	p = planOf(t, s, "node_update", portArgs("inb_1", 2053, "inb_vl", 2083, "inb_awg", 51999))
	count := map[string]int{}
	for _, f := range p.Facts {
		count[f.Key+":"+f.Code]++
	}
	if count["port_effect:port_effect_awg"] != 1 || count["port_effect:port_effect_link"] != 1 || count["port:change"] != 3 || count["profile_name:"] != 3 {
		t.Fatalf("facts of three ports: %+v", p.Facts)
	}
}

func TestNodeUpdatePortRefusals(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality = true
	e.w.inboundOff["inb_vl"] = true
	e.w.portRefusals = map[uint32]error{
		8443: connect.NewError(connect.CodeAlreadyExists, errors.New("port_taken: free=2053&node=de1&port=8443&profile=Other")),
		9443: connect.NewError(connect.CodeFailedPrecondition, errors.New("port_lossy: free=2087&got=80&node=de1&port=9443&sent=150")),
		9444: connect.NewError(connect.CodeFailedPrecondition, errors.New("port_lossy: free=0&got=80&node=de1&port=9444&sent=150")),
		2:    connect.NewError(connect.CodeInvalidArgument, errors.New("port is not allowed")),
	}
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	for name, c := range map[string]struct {
		args      map[string]any
		want, not string
	}{
		"taken":            {portArgs("inb_1", 8443), "the port is taken on this node; port 2053 is free here", ""},
		"lossy":            {portArgs("inb_1", 9443), "allow_lossy_port saves it anyway; port 2087 is free here", ""},
		"lossy, none free": {portArgs("inb_1", 9444), "allow_lossy_port", "is free here"},
		"not allowed":      {portArgs("inb_1", 2), "port is not allowed", ""},
		"the port it has":  {portArgs("inb_1", 443), "nothing to change", ""},
		"the own port":     {portArgs("inb_1", 0), "nothing to change", ""},
		"too big":          {portArgs("inb_1", 65536), "1 to 65535", ""},
		"another node's":   {portArgs("inb_nope", 2053), "not an inbound on this node", ""},
		"twice":            {portArgs("inb_1", 2053, "inb_1", 2083), "twice", ""},
		"switched off":     {portArgs("inb_vl", 2053), "switched off", ""},
		"lossy alone":      {map[string]any{"node": nodeA, "name": "de9", "allow_lossy_port": true}, "requires port", ""},
	} {
		out := mustFail(t, s, "node_update_plan", c.args)
		if !strings.Contains(out, c.want) || c.not != "" && strings.Contains(out, c.not) {
			t.Errorf("%s: %s", name, out)
		}
	}
	e.w.inboundOff["inb_vl"] = false
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_1", 2053, "inb_vl", 2053)); !strings.Contains(out, "separate plans") {
		t.Errorf("two servers on one port: %s", out)
	}
	// the override holds the profile's own port already: clearing it would restart the server for nothing
	e.w.inboundPorts["inb_1"] = 443
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_1", 0)); !strings.Contains(out, "already listens on port 443") {
		t.Errorf("clearing an override of the same port: %s", out)
	}
	e.w.inboundPorts["inb_1"], e.w.inboundPublic = 0, 443
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_1", 2053)); !strings.Contains(out, "public port 443") {
		t.Errorf("a server with a public port: %s", out)
	}
	e.w.inboundPublic, e.w.inboundCDN = 0, true
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_1", 2053)); !strings.Contains(out, "through a CDN") {
		t.Errorf("a server behind a CDN: %s", out)
	}
	if len(e.plans.byID) != 0 {
		t.Fatal("a refused port made a plan")
	}
	// profile_deploy names the tool that can do it
	seedProfile(e, "prf_test", &adminv1.Inbound{Id: "inb_1", NodeId: nodeA, NodeName: "de1", Protocol: "hysteria2", Port: 443})
	if out := mustFail(t, s, "profile_deploy_plan", map[string]any{"profile_id": "prf_test", "add_node_ids": []any{nodeA}, "port_overrides": map[string]any{nodeA: 2053}}); !strings.Contains(out, "node_update") {
		t.Errorf("profile_deploy on a node that has the profile: %s", out)
	}
}

// The panel runs the UDP check when a port is saved: a port refused only then stops the apply before the other settings are written,
// and the answer says how many ports are saved. allow_lossy_port saves it, and the card says so.
func TestNodeUpdatePortRefusedOnSave(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality = true
	e.w.portSaveRefusals = map[uint32]error{9443: connect.NewError(connect.CodeFailedPrecondition, errors.New("port_lossy: free=2087&got=80&node=de1&port=9443&sent=150"))}
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)

	args := portArgs("inb_1", 2053, "inb_vl", 9443)
	args["name"] = "de9"
	p := planOf(t, s, "node_update", args)
	if n := factIn(t, p.Facts, "profile_name"); n.Value != "Main" {
		t.Errorf("the first server: %+v", n)
	}
	approvePlan(t, e, p)
	got := applyError(t, s, "node_update", p.ConfirmToken)
	if !strings.Contains(got, "port 2087 is free here") || !strings.Contains(got, "already saved from this plan: 1 port") {
		t.Fatalf("apply: %s", got)
	}
	if len(e.w.nodeUpdateReq) != 0 || e.w.inboundPorts["inb_1"] != 2053 || e.w.inboundPorts["inb_vl"] != 0 {
		t.Fatalf("written: %+v %+v", e.w.nodeUpdateReq, e.w.inboundPorts)
	}

	args = portArgs("inb_vl", 9443)
	args["allow_lossy_port"] = true
	e.w.inboundWarnings = []*adminv1.StatusReason{{Code: "port_lossy", Params: map[string]string{"port": "9443"}}}
	p = planOf(t, s, "node_update", args)
	if asked := e.w.inboundUpdateReq[len(e.w.inboundUpdateReq)-1]; !asked.GetValidateOnly() || !asked.GetAllowLossyPort() {
		t.Fatalf("the plan asked without allow_lossy_port: %+v", asked)
	}
	if !hasFact(p.Facts, "port_lossy_allowed") || factIn(t, p.Facts, "warnings").Value != "port_lossy" {
		t.Fatalf("the card of a lossy port: %+v", p.Facts)
	}
	approvePlan(t, e, p)
	if out := applyOf(t, s, "node_update", p.ConfirmToken); !strings.Contains(out.Result, "port_lossy") {
		t.Errorf("the apply is silent about the warning: %+v", out)
	}
	if last := e.w.inboundUpdateReq[len(e.w.inboundUpdateReq)-1]; !last.GetAllowLossyPort() || e.w.inboundPorts["inb_vl"] != 9443 {
		t.Fatalf("lossy apply: %+v", last)
	}

	// edited by somebody at the very moment of the save
	p = planOf(t, s, "node_update", portArgs("inb_vl", 2083))
	approvePlan(t, e, p)
	e.w.inboundStale = true
	if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "make a new plan") {
		t.Errorf("a stale save: %s", got)
	}
	e.w.inboundStale = false

	// the check could not run: saved, and the owner's screen says so
	e.w.inboundWarnings = []*adminv1.StatusReason{{Code: "port_unchecked"}}
	e.w.onPortSaved = func(id string) {
		if id == "inb_1" { // the second one: only the first is warned about
			e.w.inboundWarnings = nil
		}
	}
	p = planOf(t, s, "node_update", portArgs("inb_vl", 2083, "inb_1", 2087))
	approvePlan(t, e, p)
	applyOf(t, s, "node_update", p.ConfirmToken)
	if out := storedPlan(t, e, p.PlanID).OutcomeCode; out != "node_updated_port_unchecked" {
		t.Errorf("an unchecked port: %+v", out)
	}
}

// The ports are saved, then another write of the plan fails: the answer and the owner's screen say a part is in place.
func TestNodeUpdateSaysPortsAreSavedWhenALaterStepFails(t *testing.T) {
	for step, extra := range map[string]map[string]any{
		"name":    {"name": "de9"},
		"direct":  {"direct_in_subscriptions": []any{map[string]any{"inbound_id": "inb_1", "included": true}}},
		"reality": {"reality_target": []any{map[string]any{"inbound_id": "inb_vl", "target": "site.example.com:443"}}},
	} {
		e := newTestEnv(t)
		e.w.reality = true
		_, admin := e.token(ProfileAdmin)
		s := e.session(admin)
		args := portArgs("inb_1", 2053)
		for k, v := range extra {
			args[k] = v
		}
		p := planOf(t, s, "node_update", args)
		approvePlan(t, e, p)
		e.w.nodeUpdateErr = connect.NewError(connect.CodeUnavailable, errors.New("busy"))
		e.w.onPortSaved = func(string) { e.w.inboundStale = true }
		got := applyError(t, s, "node_update", p.ConfirmToken)
		if out := storedPlan(t, e, p.PlanID).OutcomeCode; out != "node_ports_partial" || !strings.Contains(got, "already saved from this plan: 1 port") {
			t.Errorf("%s: %s, %s", step, out, got)
		}
	}
}

func TestNodeUpdatePortLimitsAndSharedPorts(t *testing.T) {
	e := newTestEnv(t)
	e.w.reality, e.w.sharedTCP = true, true
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	var many []any
	for i := range maxPortChanges + 1 {
		many = append(many, "inb_1", 2053+i)
	}
	if out := mustFail(t, s, "node_update_plan", portArgs(many...)); !strings.Contains(out, "at most 6") {
		t.Errorf("too many: %s", out)
	}
	// both leave 443, or one comes to the port the other leaves: the panel judged each alone
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_vl", 2053, "inb_tt", 2083)); !strings.Contains(out, "TCP port 443") || !strings.Contains(out, "separate plans") {
		t.Errorf("both leave: %s", out)
	}
	e.w.inboundPorts["inb_tt"] = 8443
	for name, args := range map[string]map[string]any{"leaves, then comes": portArgs("inb_vl", 2053, "inb_tt", 443), "comes, then leaves": portArgs("inb_tt", 443, "inb_vl", 2053)} {
		if out := mustFail(t, s, "node_update_plan", args); !strings.Contains(out, "TCP port 443") {
			t.Errorf("%s: %s", name, out)
		}
	}
	delete(e.w.inboundPorts, "inb_tt")
	// UDP 443 and TCP 443 have nothing to do with each other; the relay of the first server is on the card too
	if p := planOf(t, s, "node_update", portArgs("inb_1", 2053, "inb_vl", 2083)); !hasFact(p.Facts, "port_effect_relay") {
		t.Errorf("the relay of the first of two: %+v", p.Facts)
	}

	e.w.portRefusals = map[uint32]error{8443: connect.NewError(connect.CodeFailedPrecondition, errors.New("sni_taken: free=2087&name=de1.example.com&node=de1&port=8443&profile=Other"))}
	if out := mustFail(t, s, "node_update_plan", portArgs("inb_vl", 8443)); !strings.Contains(out, "port 2087 is free here") {
		t.Errorf("a refusal of a shared port: %s", out)
	}
	e.w.relay.find("rly_1").Enabled = false
	if p := planOf(t, s, "node_update", portArgs("inb_1", 2053)); hasFact(p.Facts, "port_effect_relay") {
		t.Error("a relay that is off is on the card")
	}
}
