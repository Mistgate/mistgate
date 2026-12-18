//go:build !js

package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

// The batched reads answer what the one-by-one reads answer: the same rows, nothing for a missing id, and no bound on the number
// of ids (they go in as one JSON parameter).
func TestBatchedNodeAndInboundReadsMatchTheSingleReads(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	var nodeIDs, inboundIDs []string
	for _, suffix := range []string{"a", "b", "c"} {
		n, i := fixtureInbound(t, s, suffix)
		nodeIDs, inboundIDs = append(nodeIDs, n), append(inboundIDs, i)
	}
	execT(t, s, `UPDATE node SET state = 'retired' WHERE id = ?`, nodeIDs[2]) // a retired node is read like Node reads it

	nodes, err := s.NodesByIDs(ctx, append([]string{"nod_missing"}, nodeIDs...))
	if err != nil {
		t.Fatal(err)
	}
	inbounds, err := s.FleetInboundsByIDs(ctx, append([]string{"inb_missing"}, inboundIDs...))
	if err != nil {
		t.Fatal(err)
	}
	fulls, err := s.Access().InboundsFullByIDs(ctx, append([]string{"inb_missing"}, inboundIDs...))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 3 || len(inbounds) != 3 || len(fulls) != 3 {
		t.Fatalf("read %d nodes, %d inbounds, %d full inbounds, want 3 of each", len(nodes), len(inbounds), len(fulls))
	}
	for k, id := range nodeIDs {
		one, err := s.Node(ctx, id)
		if err != nil || !reflect.DeepEqual(nodes[id], one) {
			t.Errorf("node %s: batch %+v, single %+v (%v)", id, nodes[id], one, err)
		}
		row, err := s.FleetInbound(ctx, inboundIDs[k])
		if err != nil || !reflect.DeepEqual(inbounds[inboundIDs[k]], row) {
			t.Errorf("inbound %s: batch %+v, single %+v (%v)", inboundIDs[k], inbounds[inboundIDs[k]], row, err)
		}
		f := fulls[inboundIDs[k]]
		in, _ := s.Access().Inbound(ctx, inboundIDs[k])
		node, _ := s.Access().Node(ctx, id)
		if !reflect.DeepEqual(f.Inbound, in) || !reflect.DeepEqual(f.Node, node) || f.Profile.ID != "prf_"+string(id[len("nod_"):]) {
			t.Errorf("full inbound %s: batch %+v, single inbound %+v node %+v", inboundIDs[k], f, in, node)
		}
	}

	if got, err := s.NodesByIDs(ctx, nil); err != nil || len(got) != 0 {
		t.Errorf("no ids: %v %v", got, err)
	}
	many := make([]string, 5000) // far past the 999/100 parameters a placeholder per id would allow
	for i := range many {
		many[i] = fmt.Sprintf("nod_x%d", i)
	}
	many = append(many, nodeIDs...)
	if got, err := s.NodesByIDs(ctx, many); err != nil || len(got) != 3 {
		t.Errorf("5003 ids: %d nodes, err %v; want 3", len(got), err)
	}
}
