//go:build !js

package mcp

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// node_update switches the node resolver: the plan says now and after, says that nothing changes for people yet, warns for a node in
// Russia, and the apply sends the confirmation that the owner's approval of that plan stands for.
func TestNodeUpdateSwitchesTheNodeResolver(t *testing.T) {
	e := newTestEnv(t)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	codes := func(p PlanOut) string {
		var out []string
		for _, f := range p.Facts {
			out = append(out, f.Code)
		}
		return strings.Join(out, ",")
	}

	if got := mustFail(t, s, "node_update_plan", map[string]any{"node": nodeA, "node_resolver": false}); !strings.Contains(got, "nothing to change") {
		t.Fatalf("off on a node that has it off: %s", got)
	}
	e.w.noNodeResolver = true
	if got := mustFail(t, s, "node_update_plan", map[string]any{"node": nodeA, "node_resolver": true}); !strings.Contains(got, "agent too old") {
		t.Fatalf("on with an old agent: %s", got)
	}
	e.w.noNodeResolver = false

	p := planOf(t, s, "node_update", map[string]any{"node": nodeA, "node_resolver": true})
	change := factIn(t, p.Facts, "node_resolver")
	if !p.NeedsApproval || change.Value != "off -> on" || change.Params["from"] != "false" || change.Params["to"] != "true" ||
		!strings.Contains(codes(p), "node_resolver_unused") || strings.Contains(codes(p), "node_resolver_ru") {
		t.Fatalf("plan: %+v", p)
	}
	approvePlan(t, e, p)
	applyOf(t, s, "node_update", p.ConfirmToken)
	if len(e.w.nodeUpdateReq) != 1 || !e.w.nodeUpdateReq[0].GetNodeResolverEnabled() || e.w.nodeUpdateReq[0].GetNodeResolverCountryConfirmed() {
		t.Fatalf("UpdateNode requests: %+v", e.w.nodeUpdateReq) // no warning on the card: nothing was confirmed
	}
	moved := planOf(t, s, "node_update", map[string]any{"node": nodeA, "country_code": "ru"})
	if !strings.Contains(codes(moved), "node_resolver_ru") {
		t.Fatalf("no warning for a node that has the resolver on and moves into Russia: %+v", moved.Facts)
	}

	off := planOf(t, s, "node_update", map[string]any{"node": nodeA, "node_resolver": false})
	if f := factIn(t, off.Facts, "node_resolver"); f.Value != "on -> off" || strings.Contains(codes(off), "node_resolver_ru") {
		t.Fatalf("off plan: %+v", off)
	}
	// The switch moved after the plan: the plan is out of date.
	stale := planOf(t, s, "node_update", map[string]any{"node": nodeA, "node_resolver": false})
	approvePlan(t, e, stale)
	e.w.mu.Lock()
	e.w.nodePatches[nodeA].NodeResolverEnabled = new(bool)
	e.w.mu.Unlock()
	if got := applyError(t, s, "node_update", stale.ConfirmToken); !strings.Contains(got, "make a new plan") {
		t.Fatalf("apply over a changed switch: %s", got)
	}

	// The country this same plan sets counts for the warning, and the confirmation goes with the apply.
	ru := planOf(t, s, "node_update", map[string]any{"node": nodeA, "country_code": "ru", "node_resolver": true})
	if !strings.Contains(codes(ru), "node_resolver_ru") {
		t.Fatalf("no warning for Russia: %+v", ru.Facts)
	}
	approvePlan(t, e, ru)
	applyOf(t, s, "node_update", ru.ConfirmToken)
	last := e.w.nodeUpdateReq[len(e.w.nodeUpdateReq)-1]
	if !last.GetNodeResolverEnabled() || !last.GetNodeResolverCountryConfirmed() || last.GetCountryCode() != "RU" {
		t.Fatalf("UpdateNode request: %+v", last)
	}
}

func TestNodeUpdateRussiaOldAgentApply(t *testing.T) {
	e := newTestEnv(t)
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)
	ru := "RU"
	e.w.nodePatches[nodeA] = &adminv1.UpdateNodeRequest{CountryCode: &ru}
	p := planOf(t, s, "node_update", map[string]any{"node": nodeA, "node_resolver": true})
	approvePlan(t, e, p)
	e.w.updateNodeErr = connect.NewError(connect.CodeFailedPrecondition, errors.New("agent too old"))
	if got := applyError(t, s, "node_update", p.ConfirmToken); !strings.Contains(got, "agent too old") {
		t.Fatalf("old agent: %q", got)
	}
	if out := storedPlan(t, e, p.PlanID).OutcomeCode; out != "agent_too_old" {
		t.Fatalf("outcome of the plan: %q", out)
	}
}
