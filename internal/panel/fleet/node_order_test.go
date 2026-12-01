package fleet

import (
	"slices"
	"testing"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

func TestNodeOrderAdminListAndConflicts(t *testing.T) {
	e := newEnv(t)
	a, _, _ := e.createEnrollment("aa1", "203.0.113.10")
	b, _, _ := e.createEnrollment("bb1", "203.0.113.11")
	nodes, _ := e.adminClients()
	save := func(previous, ordered []string) error {
		_, err := nodes.SetNodeOrder(e.ctx, connect.NewRequest(&adminv1.SetNodeOrderRequest{PreviousNodeIds: previous, NodeIds: ordered}))
		return err
	}
	list := func(want []string) {
		t.Helper()
		r, err := nodes.ListNodes(e.ctx, connect.NewRequest(&adminv1.ListNodesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Msg.SavedNodeOrder; !slices.Equal(got, want) {
			t.Fatalf("saved order = %v, want %v", got, want)
		}
		if got := r.Msg.Nodes; len(got) != 2 || got[0].Id != a || got[1].Id != b {
			t.Fatalf("legacy nodes listing changed: %v", got)
		}
	}
	list(nil)
	if err := save(nil, []string{a, a}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("duplicate IDs: %v", err)
	}
	order := []string{b, a}
	if err := save(nil, order); err != nil {
		t.Fatal(err)
	}
	list(order)
	if err := save(nil, []string{a, b}); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("stale editor: %v", err)
	}
	list(order)
	if err := save(order, nil); err != nil {
		t.Fatal(err)
	}
	list(nil)
}
