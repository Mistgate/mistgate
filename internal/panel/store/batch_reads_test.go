//go:build !js

package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"
)

// The batched reads answer what the one-by-one reads answer: the same rows for the relays that are switched on, nothing for the
// ones that are off or belong to another entry.
func TestBatchedRelayExitReadsMatchTheSingleReads(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	entry, _ := fixtureInbound(t, s, "entry")
	other, _ := fixtureInbound(t, s, "other")
	var nodeIDs, inboundIDs []string
	for _, suffix := range []string{"a", "b", "c"} {
		n, i := fixtureInbound(t, s, suffix)
		nodeIDs, inboundIDs = append(nodeIDs, n), append(inboundIDs, i)
	}
	on := true
	for k, via := range []string{entry, entry, entry, other} {
		inbound := inboundIDs[min(k, 2)]
		if k == 3 {
			inbound = inboundIDs[0] // another entry's relay to the same server
		}
		id := "rly_" + string(rune('a'+k))
		if err := s.CreateRelay(ctx, Relay{ID: id, InboundID: inbound, ViaNodeID: via, Network: "udp", Port: uint16(8000 + k)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if k != 2 { // the third relay of the entry stays off
			if err := s.UpdateRelay(ctx, id, RelayPatch{Enabled: &on}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}

	nodes, err := s.RelayExitNodes(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	inbounds, err := s.RelayExitInbounds(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 || len(inbounds) != 2 {
		t.Fatalf("read %d nodes and %d inbounds, want the two exits of the relays that are on", len(nodes), len(inbounds))
	}
	for k := 0; k < 2; k++ {
		one, err := s.Node(ctx, nodeIDs[k])
		if i := slices.IndexFunc(nodes, func(n NodeRow) bool { return n.ID == nodeIDs[k] }); i < 0 || err != nil || !reflect.DeepEqual(nodes[i], one) {
			t.Errorf("node %s: batch %+v, single %+v (%v)", nodeIDs[k], nodes, one, err)
		}
		row, err := s.FleetInbound(ctx, inboundIDs[k])
		if i := slices.IndexFunc(inbounds, func(r FleetInboundRow) bool { return r.ID == inboundIDs[k] }); i < 0 || err != nil || !reflect.DeepEqual(inbounds[i], row) {
			t.Errorf("inbound %s: batch %+v, single %+v (%v)", inboundIDs[k], inbounds, row, err)
		}
	}
}

// InboundsFullByIDs reads what Inbound, Profile and Node read one by one, a retired node included, and has no row for an unknown id.
func TestInboundsFullByIDsMatchesTheSingleReads(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	var nodeIDs, inboundIDs []string
	for _, suffix := range []string{"a", "b", "c"} {
		n, i := fixtureInbound(t, s, suffix)
		nodeIDs, inboundIDs = append(nodeIDs, n), append(inboundIDs, i)
	}
	execT(t, s, `UPDATE node SET state = 'retired' WHERE id = ?`, nodeIDs[2])
	fulls, err := s.Access().InboundsFullByIDs(ctx, append([]string{"inb_missing"}, inboundIDs...))
	if err != nil {
		t.Fatal(err)
	}
	if len(fulls) != 3 {
		t.Fatalf("read %d full inbounds, want 3", len(fulls))
	}
	for k, id := range inboundIDs {
		f := fulls[id]
		in, _ := s.Access().Inbound(ctx, id)
		node, _ := s.Access().Node(ctx, nodeIDs[k])
		if !reflect.DeepEqual(f.Inbound, in) || !reflect.DeepEqual(f.Node, node) || f.Profile.ID != in.ProfileID {
			t.Errorf("full inbound %s: batch %+v, single inbound %+v node %+v", id, f, in, node)
		}
	}
	if got, err := s.Access().InboundsFullByIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no ids: %v %v", got, err)
	}
	many := make([]string, 5000) // far past the 999 parameters of SQLite: the ids go in as one JSON parameter
	for i := range many {
		many[i] = "inb_x" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))
	}
	if got, err := s.Access().InboundsFullByIDs(ctx, append(many, inboundIDs...)); err != nil || len(got) != 3 {
		t.Errorf("5003 ids: %d inbounds, err %v; want 3", len(got), err)
	}
}
