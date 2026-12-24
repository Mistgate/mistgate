//go:build !js

package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// In the assembled panel an address that would stop the node's mirror is refused, and nothing is written.
func TestMirrorNodeKeepsAnAddressItsServersNeed(t *testing.T) {
	p := buildEdgeTickPanel(t, &edgeTickRemote{})
	nodeID := addSilentNodeA(t, p, time.Now().UTC())
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_test", Role: store.RoleOwner})
	_, h := p.Fleet.NodeHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithAdmin(r.Context(), store.Admin{ID: "adm_test", Role: store.RoleOwner})))
	}))
	defer srv.Close()
	move := func(address string) error {
		_, err := adminv1connect.NewNodeServiceClient(srv.Client(), srv.URL).UpdateNode(ctx, connect.NewRequest(&adminv1.UpdateNodeRequest{NodeId: nodeID, Address: &address}))
		return err
	}
	if err := move("a.example.com"); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"vless", `{}`}, {"hysteria2", `{"tls_mode":"self_signed"}`}} { // the site of the second waits behind the first on 443
		made, err := p.Access.CreateProfile(ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: c[0], Name: c[0], SettingsJson: c[1]}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Access.CreateInbound(ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: made.Msg.Profile.Id, NodeId: nodeID})); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Store.SetSubMirror(ctx, nodeID, "m1.example.com", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := move("203.0.113.9"); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "sub_mirror_inbound_unfit") {
		t.Fatalf("an IP address: %v", err)
	}
	if n, _ := p.Store.Node(ctx, nodeID); n.Address != "a.example.com" {
		t.Fatalf("stored address = %q", n.Address)
	}
}
