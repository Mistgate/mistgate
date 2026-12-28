//go:build !js

package mcp

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
)

const oldPanelKeyFingerprint = "SHA256:Vo3wK7ZGgCw1JmQxMZzh3H6pBvO3xuB2Dn8WqzZQyU8"

func panelKeyFacts(p PlanOut) map[string]string {
	out := map[string]string{}
	for _, f := range p.Facts {
		out[f.Key] = f.Value
		if f.Code != "" {
			out[f.Key] = f.Code
		}
	}
	return out
}

func approveAndApply(t *testing.T, e *testEnv, s *sdk.ClientSession, tool string, p PlanOut) {
	t.Helper()
	if !p.NeedsApproval || !slices.Contains(p.Danger, dangerStepUp) {
		t.Fatalf("%s does not wait for the owner: %+v", tool, p)
	}
	if len(e.w.panelKeyRotationReq) != 0 {
		t.Fatalf("the plan changed something: %v", e.w.panelKeyRotationReq)
	}
	if err := e.plans.decide(p.PlanID, true); err != nil {
		t.Fatal(err)
	}
	if a := applyOf(t, s, tool, p.ConfirmToken); a.Status != StatusApplied {
		t.Fatalf("apply: %+v", a)
	}
}

func wantRotationCall(t *testing.T, e *testEnv, want proto.Message) {
	t.Helper()
	got := e.w.panelKeyRotationReq
	if len(got) != 1 || reflect.TypeOf(got[0]) != reflect.TypeOf(want) || !proto.Equal(got[0].(proto.Message), want) {
		t.Fatalf("calls = %v, want one %T %v", got, want, want)
	}
}

func TestPanelKeyRotateStartsAfterTheApproval(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	e.w.serverAccess = []*adminv1.NodeServerAccess{
		{NodeId: nodeA, NodeName: "de1", PanelKeyFingerprint: testPanelKeyFingerprint},
		{NodeId: nodeB, NodeName: "nl1", PanelKeyFingerprint: testPanelKeyFingerprint},
		{NodeId: nodeC, NodeName: "fi1", PasswordSaved: true},
		{NodeId: nodeD, NodeName: "est1", PanelKeyFingerprint: oldPanelKeyFingerprint, PanelKeyLost: true},
		{NodeId: nodeRetired, NodeName: "sg1", PanelKeyFingerprint: testPanelKeyFingerprint, NodeRetired: true},
	}
	p := planOf(t, s, "panel_ssh_key_rotate", map[string]any{})
	want := map[string]string{"nodes": "de1, nl1", "nodes_without_panel_key": "fi1, est1", "retired_nodes": "sg1", "current_key": "SHA256:[key]",
		"effect": "panel_key_replace", "recovery": "panel_key_unreachable", "hoster_key": "panel_key_hoster"}
	if got := panelKeyFacts(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("facts = %v\nwant %v", got, want)
	}
	if want := []string{dangerStepUp, dangerSSHKeyRotate, dangerBulk}; !slices.Equal(p.Danger, want) {
		t.Fatalf("danger = %v, want %v", p.Danger, want)
	}
	if !strings.Contains(e.plans.only().FactsJSON, testPanelKeyFingerprint) {
		t.Fatal("the owner does not see the whole fingerprint")
	}
	approveAndApply(t, e, s, "panel_ssh_key_rotate", p)
	wantRotationCall(t, e, &adminv1.StartPanelSSHKeyRotationRequest{Confirm: true, Fingerprint: testPanelKeyFingerprint, NodeIds: []string{nodeA, nodeB}})
	if calls := e.w.calls("/mistgate.admin.v1.ProvisioningService/StartPanelSSHKeyRotation"); len(calls) != 1 || calls[0].Approved != p.PlanID {
		t.Fatalf("the start did not run under the plan's grant: %+v", calls)
	}
}

// The owner approved the nodes of the list, not one that got the key since.
func TestPanelKeyRotateRefusesOtherNodesThanPlanned(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	e.w.serverAccess = []*adminv1.NodeServerAccess{{NodeId: nodeA, NodeName: "de1", PanelKeyFingerprint: testPanelKeyFingerprint}}
	p := planOf(t, s, "panel_ssh_key_rotate", map[string]any{})
	e.w.serverAccess = append(e.w.serverAccess, &adminv1.NodeServerAccess{NodeId: nodeB, NodeName: "nl1", PanelKeyFingerprint: testPanelKeyFingerprint})
	if err := e.plans.decide(p.PlanID, true); err != nil {
		t.Fatal(err)
	}
	text, failed := callTool(t, s, "panel_ssh_key_rotate_apply", map[string]any{"confirm_token": p.ConfirmToken})
	if !failed || storedPlan(t, e, p.PlanID).OutcomeCode != "changed_since_plan" || len(e.w.panelKeyRotationReq) != 0 {
		t.Fatalf("applied to a node that was not in the plan: %s, %v", text, e.w.panelKeyRotationReq)
	}
}

func runningPanelKeyRotation(state string) *adminv1.PanelSSHKeyRotation {
	return &adminv1.PanelSSHKeyRotation{State: state, Fingerprint: testPanelKeyFingerprint, OldFingerprint: oldPanelKeyFingerprint, StartedUnix: 1_800_000_000,
		Nodes: []*adminv1.PanelSSHKeyRotationNode{
			{NodeId: nodeA, NodeName: "de1", State: "waiting", ErrorCode: "ssh_connection_timeout", Attempts: 2, NextUnix: 1_800_001_200},
			{NodeId: nodeB, NodeName: "nl1", State: "done", Attempts: 1},
			{NodeId: nodeC, NodeName: "fi1", State: "cleaning", ErrorCode: "panel_ssh_key_old_still_accepted", Attempts: 1},
			{NodeId: nodeRetired, NodeName: "sg1", State: "retired"},
		}}
}

func TestPanelKeyRotateGoesOnWithAHeldOne(t *testing.T) {
	for _, state := range []string{"held", "running"} {
		e := newTestEnv(t)
		_, secret := e.token(ProfileAdmin)
		s := e.session(secret)
		e.w.panelKeyRotation = runningPanelKeyRotation(state)
		e.w.serverAccess = []*adminv1.NodeServerAccess{{NodeId: nodeB, NodeName: "nl1", PanelKeyFingerprint: testPanelKeyFingerprint}}
		p := planOf(t, s, "panel_ssh_key_rotate", map[string]any{})
		if got := panelKeyFacts(p); got["nodes"] != "de1, fi1" || got["effect"] != "panel_key_resume" || (got["state"] == "panel_key_held") != (state == "held") {
			t.Fatalf("facts = %v", got)
		}
		approveAndApply(t, e, s, "panel_ssh_key_rotate", p)
		wantRotationCall(t, e, &adminv1.RetryPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: oldPanelKeyFingerprint})
	}
}

func TestPanelKeyRotateFinishNamesWhatIsLost(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	if out := mustFail(t, s, "panel_ssh_key_rotate_finish_plan", map[string]any{}); !strings.Contains(out, "no replacement") {
		t.Fatalf("finish of nothing: %s", out)
	}
	e.w.panelKeyRotation = runningPanelKeyRotation("running")
	p := planOf(t, s, "panel_ssh_key_rotate_finish", map[string]any{})
	if got, want := panelKeyFacts(p), map[string]string{"login_lost": "de1", "old_key_left": "fi1", "effect": "panel_key_finish"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("facts = %v, want %v", got, want)
	}
	if !slices.Contains(p.Danger, dangerIrreversible) {
		t.Fatalf("danger = %v", p.Danger)
	}
	approveAndApply(t, e, s, "panel_ssh_key_rotate_finish", p)
	wantRotationCall(t, e, &adminv1.FinishPanelSSHKeyRotationRequest{Confirm: true, OldFingerprint: oldPanelKeyFingerprint, NodeIds: []string{nodeA, nodeC}})

	e.w.panelKeyRotation.Nodes[0].Attempts = 0
	if out := mustFail(t, s, "panel_ssh_key_rotate_finish_plan", map[string]any{}); !strings.Contains(out, "not tried yet") {
		t.Fatalf("finish before the first attempt: %s", out)
	}
	e.w.panelKeyRotation.Nodes = e.w.panelKeyRotation.Nodes[1:2]
	if out := mustFail(t, s, "panel_ssh_key_rotate_finish_plan", map[string]any{}); !strings.Contains(out, "finishes by itself") {
		t.Fatalf("finish with every node done: %s", out)
	}
}

func TestPanelKeyRotationGetShowsNoKey(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileAdmin)
	s := e.session(secret)
	e.w.panelKeyRotation = runningPanelKeyRotation("running")
	out := mustOK(t, s, "panel_ssh_key_rotation_get", map[string]any{})
	for _, want := range []string{`"state":"running"`, `"key_id":"` + serverKeyID(testPanelKeyFingerprint) + `"`, `"old_key_id":"` + serverKeyID(oldPanelKeyFingerprint) + `"`,
		`"name":"de1"`, `"error_code":"ssh_connection_timeout"`, `"next_attempt_unix":1800001200`, `"state":"retired"`} {
		if !strings.Contains(out, want) {
			t.Errorf("%s is missing in %s", want, out)
		}
	}
	if strings.Contains(out, testPanelKeyFingerprint) || strings.Contains(out, "SHA256") {
		t.Errorf("a whole fingerprint: %s", out)
	}
}
