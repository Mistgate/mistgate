package fleet

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// GetNode carries the silent-port findings of its own node, as stored, and not one address: neither of the node, nor of its IPv6
// entry, nor the one of a stored port check.
func TestGetNodeSilentPortsCarryTheStoredFindingsAndNoAddress(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nodea")
	ids := e.fixture(a.nodeID)
	node := nodeService{e.f}
	get := func(id string) *adminv1.GetNodeResponse {
		t.Helper()
		r, err := node.GetNode(e.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	if got := get(a.nodeID).SilentPorts; len(got) != 0 {
		t.Fatalf("nothing stored yet, got %v", got)
	}

	const secretV6 = "2001:db8::77"
	e.exec(`UPDATE node SET ipv6_entry = ? WHERE id = ?`, secretV6, a.nodeID)
	if err := e.st.PutPortChecks(e.ctx, []store.PortCheck{{NodeID: a.nodeID, Port: 443, Address: "nodea.example.com", Sent: 300, Got: 0, Verdict: "broken",
		Sender: ids.nodeB, SenderVerdict: "broken", CheckedAt: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	err := e.st.SetSilentPorts(e.ctx, store.SilentPorts{Hour: 1790766000, At: 1790770000, Nodes: map[string][]store.SilentFinding{
		a.nodeID: {
			{InboundID: ids.i1, Profile: "p1", Protocol: "fakehy", Network: "udp", Port: 443, State: "silent", Variant: "nothing_arrives", Confirm: "confirmed",
				Since: 1790755200, Baseline: 19, Moved: 7, MovedPeople: 4, Stayed: 1,
				Evidence: []store.SilentEvidence{{Source: "port_check", Verdict: "closed", By: "nodeb", At: 1790769900}, {Source: "client_report", Verdict: "no_answer", At: 1790769000, Count: 3}}},
			{State: "silent", Since: 1790755200, Baseline: 20, Moved: 16, MovedPeople: 8, Ports: []uint16{443, 8443}, IPv6Entry: true, IPv6Verdict: "blocked", RelayEntries: []string{"nodeb"}},
			{InboundID: ids.i2, Profile: "p2", State: "not_judged", Reason: "few_devices", Baseline: 3},
		},
		ids.nodeB: {{InboundID: ids.i3, Profile: "p1", State: "suspect", Reason: "partial"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	got := get(a.nodeID).SilentPorts
	if len(got) != 3 {
		t.Fatalf("silent ports = %v, want the three of this node and none of nodeb's", got)
	}
	p := got[0]
	if p.InboundId != ids.i1 || p.ProfileName != "p1" || p.Protocol != "fakehy" || p.Port != 443 || p.Network != "udp" || p.State != "silent" || p.Variant != "nothing_arrives" ||
		p.Confirm != "confirmed" || p.SinceUnix != 1790755200 || p.BaselineDevices != 19 || p.MovedDevices != 7 || p.MovedPeople != 4 || p.StayedDevices != 1 ||
		p.JudgedUnix != 1790766000+3600 || len(p.Evidence) != 2 || p.Evidence[0].By != "nodeb" || p.Evidence[1].Count != 3 {
		t.Errorf("port finding = %v", p)
	}
	addr := got[1]
	if addr.InboundId != "" || len(addr.Ports) != 2 || addr.Ports[1] != 8443 || !addr.Ipv6Entry || addr.Ipv6Verdict != "blocked" || len(addr.RelayEntries) != 1 || addr.RelayEntries[0] != "nodeb" {
		t.Errorf("address finding = %v", addr)
	}
	if got[2].State != "not_judged" || got[2].Reason != "few_devices" {
		t.Errorf("not judged = %v", got[2])
	}

	// the JSON of the findings: no address, whoever the reader is
	for _, m := range get(a.nodeID).SilentPorts {
		b, err := protojson.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"nodea.example.com", "b.example.com", secretV6, "2001:db8"} {
			if strings.Contains(string(b), secret) {
				t.Errorf("%q in %s", secret, b)
			}
		}
	}
}
