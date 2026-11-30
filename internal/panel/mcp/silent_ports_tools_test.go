//go:build !js

package mcp

import (
	"context"
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// node_get (and nodes_get, which carries the same view) shows what the silent-port detector found on the node: states, device counts
// and the second source by name. The tool says so, and no address is in any of it: not the node's, not the IPv6 entry's.
func TestNodeGetShowsSilentPortsWithoutAddresses(t *testing.T) {
	e := newTestEnv(t)
	_, secret := e.token(ProfileReadonly)
	s := e.session(secret)
	if n := decode[NodeGetV](t, mustOK(t, s, "node_get", map[string]any{"node": "de1"})); n.SilentPorts != nil {
		t.Fatalf("a node nothing was found on: %+v", n.SilentPorts)
	}

	e.w.mu.Lock()
	e.w.silentPorts = map[string][]*adminv1.SilentPort{nodeA: {
		{InboundId: "inb_1", ProfileName: "Main", Protocol: "hysteria2", Port: 443, Network: "udp", State: "silent", Variant: "nothing_arrives", Confirm: "confirmed",
			SinceUnix: 1790755200, BaselineDevices: 19, MovedDevices: 7, MovedPeople: 4, StayedDevices: 1, JudgedUnix: 1790769600,
			Evidence: []*adminv1.SilentEvidence{{Source: "port_check", Verdict: "closed", By: "nl1", AtUnix: 1790769000}, {Source: "client_report", Verdict: "no_answer", AtUnix: 1790769100, Count: 3}}},
		{State: "silent", SinceUnix: 1790755200, BaselineDevices: 20, MovedDevices: 16, MovedPeople: 8, Ports: []uint32{443, 8443}, Ipv6Entry: true, Ipv6Verdict: "blocked", RelayEntries: []string{"nl1"}},
		{InboundId: "inb_2", ProfileName: "Side", State: "not_judged", Reason: "few_devices", BaselineDevices: 3},
	}}
	e.w.mu.Unlock()

	out := mustOK(t, s, "node_get", map[string]any{"node": "de1"})
	noCanary(t, "node_get", out)
	n := decode[NodeGetV](t, out)
	if len(n.SilentPorts) != 3 {
		t.Fatalf("silent_ports = %+v", n.SilentPorts)
	}
	p := n.SilentPorts[0]
	if p.InboundID != "inb_1" || p.Profile != "Main" || p.Port != 443 || p.Network != "udp" || p.State != "silent" || p.Variant != "nothing_arrives" || p.Confirm != "confirmed" ||
		p.SinceUnix != 1790755200 || p.Baseline != 19 || p.Moved != 7 || p.MovedPeople != 4 || p.Stayed != 1 || len(p.Evidence) != 2 ||
		p.Evidence[0].Source != "port_check" || p.Evidence[0].By != "nl1" || p.Evidence[1].Count != 3 {
		t.Errorf("port finding = %+v", p)
	}
	a := n.SilentPorts[1]
	if a.InboundID != "" || len(a.Ports) != 2 || !a.IPv6Entry || a.IPv6Verdict != "blocked" || len(a.RelayEntries) != 1 {
		t.Errorf("address finding = %+v", a)
	}
	if got := n.SilentPorts[2]; got.State != "not_judged" || got.Reason != "few_devices" {
		t.Errorf("not judged = %+v", got)
	}
	if other := decode[NodeGetV](t, mustOK(t, s, "node_get", map[string]any{"node": "nl1"})); other.SilentPorts != nil {
		t.Errorf("another node's findings: %+v", other.SilentPorts)
	}
	batch := mustOK(t, s, "nodes_get", map[string]any{"nodes": []string{"de1"}})
	noCanary(t, "nodes_get", batch)
	if !strings.Contains(batch, `"silent_ports"`) {
		t.Errorf("nodes_get lost the findings: %s", batch)
	}

	for tool, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.Name == "node_get" && !strings.Contains(tool.Description, "silent_ports") {
			t.Errorf("node_get does not say it returns silent_ports: %s", tool.Description)
		}
	}
}
