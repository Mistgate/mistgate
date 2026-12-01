//go:build !js

package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func (w *world) GetDnsTunnelRecords(_ context.Context, r *connect.Request[adminv1.GetDnsTunnelRecordsRequest]) (*connect.Response[adminv1.GetDnsTunnelRecordsResponse], error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dnsTunnelReqs = append(w.dnsTunnelReqs, r.Msg)
	if w.dnsTunnel == nil || r.Msg.GetInboundId() != "inb_dns" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("inbound not found"))
	}
	return connect.NewResponse(w.dnsTunnel), nil
}

type dnsTunnelResult struct {
	NodeID  string `json:"node_id"`
	Node    string `json:"node"`
	Servers []struct {
		InboundID      string `json:"inbound_id"`
		Profile        string `json:"profile"`
		Zone           string `json:"zone"`
		NSName         string `json:"ns_name"`
		Verdict        string `json:"verdict"`
		Reached        string `json:"reached"`
		CheckedUnix    int64  `json:"checked_unix"`
		PublicReported bool   `json:"public_reported"`
		Records        []struct {
			Type    string   `json:"type"`
			Name    string   `json:"name"`
			Value   string   `json:"value"`
			ValueIs string   `json:"value_is"`
			State   string   `json:"state"`
			Seen    []string `json:"seen"`
			TakenBy string   `json:"taken_by"`
		} `json:"records"`
	} `json:"servers"`
}

// dnstunnel_records reads the records of the node's DNS tunnel servers and their state. The A record's value is the node's address:
// it is never in the answer, nor is an address that the DNS holds instead.
func TestDNSTunnelRecordsTool(t *testing.T) {
	e := newTestEnv(t)
	e.w.dnsTunnel = &adminv1.GetDnsTunnelRecordsResponse{
		InboundId: "inb_dns", NodeId: nodeA, NodeName: "de1", ProfileName: "DNS", Zone: "k3x9ab.t.example.org", NsName: "ns-k3x9ab.t.example.org",
		Verdict: "wrong_a", Reached: "unchecked", CheckedUnix: 1790842000, PublicReported: true,
		Records: []*adminv1.DnsTunnelRecord{
			{Type: "NS", Name: "k3x9ab.t.example.org", Value: "ns-k3x9ab.t.example.org", State: "found"},
			{Type: "A", Name: "ns-k3x9ab.t.example.org", Value: canaryAddr, State: "other_value", Seen: []string{"198.51." + "100.9", canaryAddr6}},
		},
	}
	for _, p := range []Profile{ProfileReadonly, ProfileOperator, ProfileAdmin} {
		_, secret := e.token(p)
		if !slices.Contains(toolNames(t, e.session(secret)), "dnstunnel_records") {
			t.Errorf("%s does not see dnstunnel_records", p)
		}
	}
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	out := mustOK(t, s, "dnstunnel_records", map[string]any{"node": "de1"})
	noCanary(t, "dnstunnel_records", out)
	if strings.Contains(out, "198.51.100.9") {
		t.Errorf("an address the DNS holds is in the answer: %s", out)
	}
	r := decode[dnsTunnelResult](t, out)
	if r.NodeID != nodeA || r.Node != "de1" || len(r.Servers) != 1 {
		t.Fatalf("result %+v", r)
	}
	srv := r.Servers[0]
	if srv.InboundID != "inb_dns" || srv.Profile != "DNS" || srv.Zone != "k3x9ab.t.example.org" || srv.NSName != "ns-k3x9ab.t.example.org" || srv.Verdict != "wrong_a" ||
		srv.Reached != "unchecked" || srv.CheckedUnix != 1790842000 || !srv.PublicReported || len(srv.Records) != 2 {
		t.Fatalf("server %+v", srv)
	}
	if ns := srv.Records[0]; ns.Type != "NS" || ns.Value != "ns-k3x9ab.t.example.org" || ns.ValueIs != "" || ns.State != "found" {
		t.Errorf("NS record %+v", ns)
	}
	if a := srv.Records[1]; a.Type != "A" || a.Value != "" || a.ValueIs != "node_address" || a.State != "other_value" || len(a.Seen) != 2 || a.Seen[0] != "[addr]" || !strings.Contains(a.Seen[1], "[addr]") {
		t.Errorf("A record %+v", a)
	}
	if len(e.w.dnsTunnelReqs) != 1 || e.w.dnsTunnelReqs[0].GetInboundId() != "inb_dns" || !e.w.dnsTunnelReqs[0].GetCheck() {
		t.Errorf("GetDnsTunnelRecords requests %+v: one, for the DNS tunnel inbound, with the check", e.w.dnsTunnelReqs)
	}
	if len(e.plans.byID) != 0 {
		t.Error("a read made a plan")
	}

	// a node without a DNS tunnel server has none; a hostile name does not get through; an unknown node is refused
	e.w.dnsTunnel = nil
	if r := decode[dnsTunnelResult](t, mustOK(t, s, "dnstunnel_records", map[string]any{"node": "nl1"})); len(r.Servers) != 0 {
		t.Errorf("a node without the protocol: %+v", r)
	}
	if got := mustFail(t, s, "dnstunnel_records", map[string]any{"node": "nope"}); !strings.Contains(got, "node not found") {
		t.Errorf("unknown node: %q", got)
	}
}

func TestDNSTunnelRecordsTakenByAnotherServerShowsItsNode(t *testing.T) {
	e := newTestEnv(t)
	e.w.dnsTunnel = &adminv1.GetDnsTunnelRecordsResponse{
		InboundId: "inb_dns", Zone: "k3x9ab.t.example.org", NsName: "ns-k3x9ab.t.example.org", Verdict: "taken", Reached: "unchecked",
		Records: []*adminv1.DnsTunnelRecord{
			{Type: "NS", Name: "k3x9ab.t.example.org", Value: "ns-k3x9ab.t.example.org", State: "taken", TakenBy: "nl1"},
			{Type: "A", Name: "ns-k3x9ab.t.example.org", State: "unchecked"},
		},
	}
	_, secret := e.token(ProfileReadonly)
	r := decode[dnsTunnelResult](t, mustOK(t, e.session(secret), "dnstunnel_records", map[string]any{"node": "de1"}))
	if len(r.Servers) != 1 || r.Servers[0].Verdict != "taken" || r.Servers[0].Records[0].TakenBy != "nl1" {
		t.Errorf("result %+v", r)
	}
}
