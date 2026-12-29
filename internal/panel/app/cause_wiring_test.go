//go:build !js

package app

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The panel plugs every source of GetUserCause in: none of them is "unavailable" on a panel that works.
func TestUserCauseHasItsSources(t *testing.T) {
	k := integrationsCore(t)
	ctx := context.Background()
	g, err := k.acc.CreateGroup(ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "empty"}))
	if err != nil {
		t.Fatal(err)
	}
	made, err := k.acc.CreateUser(ctx, connect.NewRequest(&adminv1.CreateUserRequest{Name: "alice", GroupId: g.Msg.Group.Id}))
	if err != nil {
		t.Fatal(err)
	}
	r, err := k.acc.GetUserCause(ctx, connect.NewRequest(&adminv1.GetUserCauseRequest{UserId: made.Msg.User.Id}))
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range r.Msg.NotChecked {
		if g.NodeId == "" {
			t.Errorf("%s: %s", g.What, g.Reason)
		}
	}
	if r.Msg.Cause.GetCode() != "no_profiles" || !r.Msg.Certain {
		t.Errorf("a person with nothing: %+v", r.Msg)
	}
}
