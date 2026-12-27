package fleet

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The resolvers the agent's engines use are the owner's call, like the address; a helper may send the stored list back.
func TestUpdateNodeResolversAreOwnerOnly(t *testing.T) {
	x, a := newL3Env(t)
	service := nodeService{x.f}
	helper := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_bob", Role: store.RoleHelper})
	owner := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_alice", Role: store.RoleOwner})
	update := func(role string, values ...string) error {
		ctx := helper
		if role == "owner" {
			ctx = owner
		}
		_, err := service.UpdateNode(ctx, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: a.nodeID, DnsResolvers: &adminv1.DnsResolvers{Values: values}}))
		return err
	}
	if err := update("helper", "203.0.113.9"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("a helper changed the resolvers: %v", err)
	}
	if n, _ := x.st.Node(x.ctx, a.nodeID); len(n.DNSResolvers) != 0 {
		t.Fatalf("stored resolvers = %v", n.DNSResolvers)
	}
	if err := update("owner", "203.0.113.9"); err != nil {
		t.Fatalf("owner: %v", err)
	}
	if err := update("helper", "203.0.113.9"); err != nil { // the same list: a form that saves all its fields
		t.Fatalf("a helper sending the stored list back: %v", err)
	}
	if err := update("helper", "203.0.113.9", "203.0.113.10"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("a helper changed the list: %v", err)
	}
	if n, _ := x.st.Node(x.ctx, a.nodeID); !slices.Equal(n.DNSResolvers, []string{"203.0.113.9"}) {
		t.Fatalf("stored resolvers = %v", n.DNSResolvers)
	}
}

// The address of a node cannot become the name of its own subscription mirror: its servers would answer to that name on TCP 443.
func TestUpdateNodeAddressIsNotItsMirrorsName(t *testing.T) {
	x, a := newL3Env(t)
	owner := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_alice", Role: store.RoleOwner})
	if err := x.st.SetSubMirror(x.ctx, a.nodeID, "m1.example.com", time.Now()); err != nil {
		t.Fatal(err)
	}
	was, _ := x.st.Node(x.ctx, a.nodeID)
	update := func(address string) error {
		_, err := nodeService{x.f}.UpdateNode(owner, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: a.nodeID, Address: &address}))
		return err
	}
	if err := update("M1.example.com"); code(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), "sub_mirror_name_taken") {
		t.Fatalf("the mirror's name as the address: %v", err)
	}
	if n, _ := x.st.Node(x.ctx, a.nodeID); n.Address != was.Address {
		t.Fatalf("stored address = %q", n.Address)
	}
	if err := update("de2.example.com"); err != nil {
		t.Fatalf("another address: %v", err)
	}
}

// Nor can it be a name under the routers' gate domain, on whatever node.
func TestUpdateNodeAddressIsNotUnderTheRouterGate(t *testing.T) {
	x, a := newL3Env(t)
	owner := auth.WithAdmin(x.ctx, store.Admin{ID: "adm_alice", Role: store.RoleOwner})
	if err := x.st.SetRouterGate(x.ctx, a.nodeID, "r.example.com", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	update := func(address string) error {
		_, err := nodeService{x.f}.UpdateNode(owner, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: a.nodeID, Address: &address}))
		return err
	}
	for _, name := range []string{"r.example.com", "Gate.R.example.com"} {
		if err := update(name); code(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), "router_gate_address_taken") {
			t.Fatalf("%s as the address: %v", name, err)
		}
	}
	if err := update("xr.example.com"); err != nil {
		t.Fatalf("another address: %v", err)
	}
}
