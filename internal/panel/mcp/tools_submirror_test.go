//go:build !js

package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	submirrorv1 "github.com/mistgate/mistgate/gen/mistgate/submirror/v1"
	"github.com/mistgate/mistgate/gen/mistgate/submirror/v1/submirrorv1connect"
)

// fakeMirrors is the SubscriptionMirrorService of the test world. Unlike the panel it does tell the full address of a mirror: no
// tool may pass it on.
type fakeMirrors struct {
	submirrorv1connect.UnimplementedSubscriptionMirrorServiceHandler
	mu      sync.Mutex
	list    []*submirrorv1.SubscriptionMirror
	max     uint32
	check   *submirrorv1.CheckSubscriptionMirrorResponse
	refusal string // of the changing calls
	calls   []string
}

const mirrorSecretPath = "/c2VjcmV0LXN1YnMtcGF0aA/"

func (f *fakeMirrors) ListSubscriptionMirrors(context.Context, *connect.Request[submirrorv1.ListSubscriptionMirrorsRequest]) (*connect.Response[submirrorv1.ListSubscriptionMirrorsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&submirrorv1.ListSubscriptionMirrorsResponse{Mirrors: slices.Clone(f.list), Max: max(f.max, 1)}), nil
}

func (f *fakeMirrors) CheckSubscriptionMirror(_ context.Context, r *connect.Request[submirrorv1.CheckSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.CheckSubscriptionMirrorResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(r.Msg.GetName(), ".") {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("sub_mirror_name_invalid"))
	}
	if f.check == nil {
		return connect.NewResponse(&submirrorv1.CheckSubscriptionMirrorResponse{DnsChecked: true, DnsMatches: true}), nil
	}
	return connect.NewResponse(f.check), nil
}

func (f *fakeMirrors) SetSubscriptionMirror(_ context.Context, r *connect.Request[submirrorv1.SetSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.SetSubscriptionMirrorResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refusal != "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(f.refusal))
	}
	f.calls = append(f.calls, "set "+r.Msg.GetNodeId()+" "+r.Msg.GetName()+" "+strconv.FormatBool(r.Msg.GetSkipDns()))
	f.put(r.Msg.GetNodeId(), r.Msg.GetName())
	return connect.NewResponse(&submirrorv1.SetSubscriptionMirrorResponse{}), nil
}

func (f *fakeMirrors) RemoveSubscriptionMirror(_ context.Context, r *connect.Request[submirrorv1.RemoveSubscriptionMirrorRequest]) (*connect.Response[submirrorv1.RemoveSubscriptionMirrorResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "remove "+r.Msg.GetNodeId())
	f.put(r.Msg.GetNodeId(), "")
	return connect.NewResponse(&submirrorv1.RemoveSubscriptionMirrorResponse{}), nil
}

// put replaces the mirror of a node; an empty name removes it. The caller holds mu.
func (f *fakeMirrors) put(node, name string) {
	f.list = slices.DeleteFunc(f.list, func(m *submirrorv1.SubscriptionMirror) bool { return m.GetNodeId() == node })
	if name != "" {
		f.list = append(f.list, &submirrorv1.SubscriptionMirror{NodeId: node, NodeName: "de1", Name: name, Url: "https://" + name + mirrorSecretPath, NodeOnline: true, AgentSupported: true,
			Status: &submirrorv1.SubscriptionMirrorStatus{ReportedUnix: 5, Error: "front_down", CertError: "dns", Snapshots: 7, PassFailed: 3}})
	}
}

func (f *fakeMirrors) is(node, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.put(node, name)
}

// A node becomes a mirror, gets another name and stops being one: each through a plan the owner approved, and the list shows what
// the node reported but never the address.
func TestSubscriptionMirrorPlansWaitForTheOwner(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	f := &e.w.mirrors
	if out := mustOK(t, s, "subscription_mirrors_list", map[string]any{}); !strings.Contains(out, `"mirrors":[]`) {
		t.Fatalf("no mirrors: %s", out)
	}

	run := func(tool string, args map[string]any, call string, card ...string) {
		t.Helper()
		before := len(f.calls)
		p := planOf(t, s, tool, args)
		if !p.NeedsApproval || !slices.Equal(p.Danger, []string{dangerStepUp, dangerFleet}) {
			t.Fatalf("%s without the owner: %+v", tool, p)
		}
		stored := storedPlan(t, e, p.PlanID)
		for _, want := range card {
			if !strings.Contains(stored.FactsJSON, want) {
				t.Errorf("%s: the card lacks %q: %s", tool, want, stored.FactsJSON)
			}
		}
		if applyError(t, s, tool, p.ConfirmToken); len(f.calls) != before {
			t.Fatalf("%s ran before approval: %v", tool, f.calls)
		}
		approvePlan(t, e, p)
		a := applyOf(t, s, tool, p.ConfirmToken)
		if a.Status != StatusApplied || len(f.calls) != before+1 || f.calls[before] != call {
			t.Fatalf("%s: %+v %v, want %s", tool, a, f.calls, call)
		}
		if strings.Contains(stored.ParamsJSON+stored.FactsJSON+stored.Summary+a.Result, mirrorSecretPath) {
			t.Fatalf("%s shows the secret path", tool)
		}
	}
	run("subscription_mirror_set", map[string]any{"node_id": "de1", "name": " M1.Example.com. ", "skip_dns_check": true}, "set "+nodeA+" m1.example.com false",
		`"key":"node","value":"de1","untrusted":true`, `"key":"name","value":"m1.example.com","untrusted":true`, `"mirror_dns_ok"`, `"mirror_node_reads"`)
	out := mustOK(t, s, "subscription_mirrors_list", map[string]any{})
	for _, want := range []string{`"node_id":"` + nodeA + `"`, `"name":"m1.example.com"`, `"node_online":true`, `"agent_supported":true`, `"error":"front_down"`, `"cert_error":"dns"`, `"snapshots":7`, `"pass_failed":3`, `"max":1`} {
		if !strings.Contains(out, want) {
			t.Errorf("the list lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, mirrorSecretPath) || strings.Contains(out, "https://") {
		t.Fatalf("the list shows the address: %s", out)
	}
	if out := mustFail(t, s, "subscription_mirror_set_plan", map[string]any{"node_id": "de1", "name": "m1.example.com"}); !strings.Contains(out, "already") {
		t.Fatalf("nothing to change, planned: %s", out)
	}
	// the limit is 1: another node is refused, this one may take another name
	if out := mustFail(t, s, "subscription_mirror_set_plan", map[string]any{"node_id": nodeB, "name": "m2.example.com"}); !strings.Contains(out, "sub_mirror_limit: max=1") {
		t.Fatalf("over the limit: %s", out)
	}
	run("subscription_mirror_set", map[string]any{"node_id": "de1", "name": "m2.example.com"}, "set "+nodeA+" m2.example.com false",
		`"key":"from","value":"m1.example.com"`, `"mirror_node_reads"`, `"code":"mirror_links_stop","params":{"name":"m1.example.com"}`)
	run("subscription_mirror_remove", map[string]any{"node_id": "de1"}, "remove "+nodeA,
		`"key":"node","value":"de1"`, `"key":"name","value":"m2.example.com"`, `"mirror_leaves_port"`, `"code":"mirror_links_stop","params":{"name":"m2.example.com"}`)
	if out := mustFail(t, s, "subscription_mirror_remove_plan", map[string]any{"node_id": "de1"}); !strings.Contains(out, "no subscription mirror") {
		t.Fatalf("a node that is no mirror: %s", out)
	}
}

// The plan says what the check found: a refusal by its code, a warning on the owner's card.
func TestSubscriptionMirrorPlanTellsWhatTheCheckFound(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	f := &e.w.mirrors
	args := map[string]any{"node_id": "de1", "name": "m1.example.com"}
	for want, check := range map[string]*submirrorv1.CheckSubscriptionMirrorResponse{
		"sub_mirror_node_unfit: reason=relay_tcp_443": {Unfit: "relay_tcp_443", DnsChecked: true, DnsMatches: true},
		"sub_mirror_name_taken":                       {Unfit: "name_taken", DnsChecked: true, DnsMatches: true},
		"sub_mirror_dns_mismatch":                     {DnsChecked: true, DnsFound: []string{"192.0.2.9"}, DnsExpected: []string{"192.0.2.77"}},
	} {
		f.check = check
		if out := mustFail(t, s, "subscription_mirror_set_plan", args); !strings.Contains(out, want) || strings.Contains(out, "192.0.2.") {
			t.Errorf("want %s, got %s", want, out)
		}
	}
	if out := mustFail(t, s, "subscription_mirror_set_plan", map[string]any{"node_id": "de1", "name": "m1"}); !strings.Contains(out, "sub_mirror_name_invalid") {
		t.Errorf("a bad name: %s", out)
	}
	if len(e.plans.byID) != 0 {
		t.Fatal("a refusal left a plan")
	}

	// the facts of a plan's card in their order: the code, or the key of one without
	order := func(p PlanOut) string {
		t.Helper()
		var facts []Fact
		if err := json.Unmarshal([]byte(storedPlan(t, e, p.PlanID).FactsJSON), &facts); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range facts {
			out = append(out, cmp.Or(f.Code, f.Key))
		}
		return strings.Join(out, " ")
	}

	// the owner's card names the addresses, the agent's answer does not
	f.is(nodeA, "old.example.com")
	f.check = &submirrorv1.CheckSubscriptionMirrorResponse{DnsChecked: true, DnsFound: []string{"192.0.2.9", "2001:db8::9"}, DnsExpected: []string{"192.0.2.77"}, TakesOverPort: true, StrangersSeeMirror: true}
	args["skip_dns_check"] = true
	out := mustOK(t, s, "subscription_mirror_set_plan", args)
	p := decode[PlanOut](t, out)
	if strings.Contains(out, "192.0.2.") || strings.Contains(out, "2001:db8") || !strings.Contains(out, "mirror_dns_mismatch") {
		t.Errorf("the agent was told %s", out)
	}
	if card, want := storedPlan(t, e, p.PlanID).FactsJSON, `"code":"mirror_dns_mismatch","params":{"expected":"192.0.2.77","found":"192.0.2.9, 2001:db8::9"}`; !strings.Contains(card, want) {
		t.Errorf("the card lacks %s: %s", want, card)
	}
	if got, want := order(p), "node name from mirror_dns_mismatch mirror_node_reads mirror_takes_port mirror_seen_by_strangers mirror_links_stop"; got != want {
		t.Errorf("the card says %s, want %s", got, want)
	}
	approvePlan(t, e, p)
	if applyOf(t, s, "subscription_mirror_set", p.ConfirmToken); !slices.Equal(f.calls, []string{"set " + nodeA + " m1.example.com true"}) {
		t.Fatalf("calls %v", f.calls)
	}

	// a panel that cannot look the name up claims nothing about it; what the node can read is said all the same
	f.is(nodeA, "")
	f.check = &submirrorv1.CheckSubscriptionMirrorResponse{}
	delete(args, "skip_dns_check")
	if got, want := order(planOf(t, s, "subscription_mirror_set", args)), "node name mirror_node_reads"; got != want {
		t.Errorf("the card of an unchecked name says %s, want %s", got, want)
	}
}

// An approval is for what the owner saw: a mirror changed since is left alone. What the panel refuses at the end comes back by its
// code, without the node's address.
func TestSubscriptionMirrorApplyRefusals(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	f := &e.w.mirrors
	set := map[string]any{"node_id": "de1", "name": "m1.example.com"}
	for name, tc := range map[string]struct {
		tool        string
		args        map[string]any
		was, is     string // the node's mirror when planned and when applied
		refusal     string
		code, agent string
	}{
		"became a mirror":   {"subscription_mirror_set", set, "", "own.example.com", "", "changed_since_plan", "make a new plan"},
		"renamed":           {"subscription_mirror_set", set, "old.example.com", "own.example.com", "", "changed_since_plan", "make a new plan"},
		"renamed, removing": {"subscription_mirror_remove", map[string]any{"node_id": "de1"}, "old.example.com", "own.example.com", "", "changed_since_plan", "make a new plan"},
		"removed already":   {"subscription_mirror_remove", map[string]any{"node_id": "de1"}, "old.example.com", "", "", "changed_since_plan", "make a new plan"},
		"unfit":             {"subscription_mirror_set", set, "", "", "sub_mirror_node_unfit: reason=agent_too_old", "sub_mirror_node_unfit", "sub_mirror_node_unfit: reason=agent_too_old"},
		"no address":        {"subscription_mirror_set", set, "", "", "sub_mirror_no_public_address", "sub_mirror_no_public_address", "sub_mirror_no_public_address"},
		"DNS":               {"subscription_mirror_set", set, "", "", "sub_mirror_dns_mismatch: expected=192.0.2.77&found=192.0.2.9%2C2001%3Adb8%3A%3A9", "sub_mirror_dns_mismatch", mirrorDNSRefused},
	} {
		t.Run(name, func(t *testing.T) {
			f.refusal = ""
			f.is(nodeA, tc.was)
			p := planOf(t, s, tc.tool, tc.args)
			approvePlan(t, e, p)
			f.is(nodeA, tc.is)
			f.refusal = tc.refusal
			out := applyError(t, s, tc.tool, p.ConfirmToken)
			got := storedPlan(t, e, p.PlanID)
			if got.OutcomeCode != tc.code || !strings.Contains(out, tc.agent) || strings.Contains(out, "192.0.2.") || strings.Contains(out, "2001") {
				t.Errorf("code %q, the agent was told %s", got.OutcomeCode, out)
			}
			if len(f.calls) != 0 {
				t.Fatalf("calls %v", f.calls)
			}
		})
	}
}
