//go:build !js

package mcp

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

func (w *world) ruleVersion() string { return "v" + strconv.Itoa(len(w.ruleSaves)) }

func (w *world) GetResolverRules(context.Context, *connect.Request[adminv1.GetResolverRulesRequest]) (*connect.Response[adminv1.GetResolverRulesResponse], error) {
	return connect.NewResponse(&adminv1.GetResolverRulesResponse{
		Rules: &adminv1.ResolverRules{Block: slices.Clone(w.ruleBlock), Allow: slices.Clone(w.ruleAllow)}, Version: w.ruleVersion(), Supported: !w.noBlocking,
	}), nil
}

func (w *world) SetResolverRules(_ context.Context, r *connect.Request[adminv1.SetResolverRulesRequest]) (*connect.Response[adminv1.SetResolverRulesResponse], error) {
	if r.Msg.GetVersion() != w.ruleVersion() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("resolver_rules_stale"))
	}
	w.ruleSaves = append(w.ruleSaves, r.Msg)
	w.ruleBlock, w.ruleAllow = r.Msg.GetRules().GetBlock(), r.Msg.GetRules().GetAllow()
	return connect.NewResponse(&adminv1.SetResolverRulesResponse{Rules: r.Msg.GetRules(), Version: w.ruleVersion()}), nil
}

func TestResolverRulesPlanAndApply(t *testing.T) {
	e := newTestEnv(t)
	e.w.ruleAllow = []string{"kept.example"}
	e.w.ruleBlock = []string{"tracker.example"}
	_, admin := e.token(ProfileAdmin)
	s := e.session(admin)

	// "Unblock example.com" is one step, in whatever form the address comes.
	p := planOf(t, s, "resolver_rules_set", map[string]any{"allow_add": []any{"https://Example.COM/page"}})
	if !p.NeedsApproval || !slices.Equal(p.Danger, []string{dangerFleet}) || factIn(t, p.Facts, "allow_rules").Value != "+ example.com" || !factIn(t, p.Facts, "allow_rules").Untrusted || len(p.Facts) != 1 {
		t.Fatalf("plan: %+v", p)
	}
	if out := applyError(t, s, "resolver_rules_set", p.ConfirmToken); !strings.Contains(out, "waiting for the owner") || len(e.w.ruleSaves) != 0 {
		t.Fatalf("applied without the owner: %s", out)
	}
	// What somebody else saved in between stays.
	e.w.ruleBlock = []string{"later.example", "tracker.example"}
	approvePlan(t, e, p)
	applyOf(t, s, "resolver_rules_set", p.ConfirmToken)
	if !slices.Equal(e.w.ruleAllow, []string{"kept.example", "example.com"}) || !slices.Equal(e.w.ruleBlock, []string{"later.example", "tracker.example"}) || len(e.w.ruleSaves) != 1 {
		t.Fatalf("saved block %q allow %q", e.w.ruleBlock, e.w.ruleAllow)
	}
	if got := e.w.calls(adminv1connect.DnsServiceSetResolverRulesProcedure); len(got) != 1 || got[0].Approved != p.PlanID {
		t.Fatalf("the save did not run under the owner's grant: %+v", got)
	}

	p = planOf(t, s, "resolver_rules_set", map[string]any{"block_remove": []any{"tracker.example"}, "block_add": []any{"ads.example", "ads.example"}})
	if v := factIn(t, p.Facts, "block_rules").Value; v != "+ ads.example, - tracker.example" {
		t.Fatalf("card: %q", v)
	}
	approvePlan(t, e, p)
	applyOf(t, s, "resolver_rules_set", p.ConfirmToken)
	if !slices.Equal(e.w.ruleBlock, []string{"later.example", "ads.example"}) {
		t.Fatalf("saved block %q", e.w.ruleBlock)
	}

	// A name in another script is on the card both ways, and the list gives the reading next to the name.
	p = planOf(t, s, "resolver_rules_set", map[string]any{"block_add": []any{"https://www.Реклама.РФ/x"}})
	if v := factIn(t, p.Facts, "block_rules").Value; v != "+ реклама.рф (xn--80aanufhx.xn--p1ai)" {
		t.Fatalf("card: %q", v)
	}
	approvePlan(t, e, p)
	applyOf(t, s, "resolver_rules_set", p.ConfirmToken)
	got := decode[resolverRulesV](t, mustOK(t, s, "resolver_rules_get", map[string]any{}))
	if !slices.Contains(got.Block, "xn--80aanufhx.xn--p1ai") || !maps.Equal(got.UnicodeNames, map[string]string{"xn--80aanufhx.xn--p1ai": "реклама.рф"}) {
		t.Fatalf("list: %+v", got)
	}

	for what, c := range map[string]struct {
		args map[string]any
		want string
	}{
		"a whole zone":    {map[string]any{"allow_add": []any{"co.uk"}}, `"co.uk" is not a site name`},
		"an address":      {map[string]any{"block_add": []any{"192.0.2.1"}}, "is not a site name"},
		"not on the list": {map[string]any{"allow_remove": []any{"sub.example.com"}}, "is not on that list"},
		"already there":   {map[string]any{"allow_add": []any{"EXAMPLE.com"}}, "nothing to change"},
		"nothing at all":  {map[string]any{}, "nothing to change"},
	} {
		if out := mustFail(t, s, "resolver_rules_set_plan", c.args); !strings.Contains(out, c.want) {
			t.Errorf("%s: %s", what, out)
		}
	}

	e.w.noBlocking = true
	if out := mustFail(t, s, "resolver_rules_set_plan", map[string]any{"allow_add": []any{"new.example"}}); !strings.Contains(out, "no blocking") {
		t.Errorf("without blocking: %s", out)
	}
}

func TestResolverRulesGet(t *testing.T) {
	e := newTestEnv(t)
	for i := range maxListLimit + 1 {
		e.w.ruleBlock = append(e.w.ruleBlock, "n"+strconv.Itoa(i)+".example")
	}
	e.w.ruleAllow = []string{"ok.example"}
	_, ro := e.token(ProfileReadonly)
	s := e.session(ro)
	first := decode[resolverRulesV](t, mustOK(t, s, "resolver_rules_get", map[string]any{}))
	if len(first.Block) != maxListLimit || first.BlockTotal != maxListLimit+1 || first.AllowTotal != 1 || !slices.Equal(first.Allow, []string{"ok.example"}) || first.NextOffset != maxListLimit || !first.Supported {
		t.Fatalf("first page: %+v", first)
	}
	rest := decode[resolverRulesV](t, mustOK(t, s, "resolver_rules_get", map[string]any{"offset": first.NextOffset}))
	if !slices.Equal(rest.Block, []string{"n100.example"}) || len(rest.Allow) != 0 || rest.NextOffset != 0 {
		t.Fatalf("second page: %+v", rest)
	}
	past := decode[resolverRulesV](t, mustOK(t, s, "resolver_rules_get", map[string]any{"offset": 1 << 40}))
	if len(past.Block)+len(past.Allow) != 0 || past.NextOffset != 0 || past.BlockTotal != maxListLimit+1 {
		t.Fatalf("past the end: %+v", past)
	}
	if out := mustFail(t, s, "resolver_rules_get", map[string]any{"offset": -1}); !strings.Contains(out, "negative") {
		t.Errorf("a negative offset: %s", out)
	}
	// The largest int, which the transport may or may not carry unchanged: neither way may the page overflow.
	callTool(t, s, "resolver_rules_get", map[string]any{"offset": math.MaxInt})
	v := &resolverRulesV{BlockTotal: 1, all: &adminv1.ResolverRules{Block: []string{"a.example"}}}
	v.page(math.MaxInt, maxListLimit)
	if len(v.Block) != 0 || v.NextOffset != 0 {
		t.Errorf("the largest offset: %+v", v)
	}
}
