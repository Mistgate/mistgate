//go:build !js

package app

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The panel plugs every source of GetUserCause in, the whole panel and the admin Worker alike: none of them is "unavailable" on a
// panel that works.
func TestUserCauseHasItsSources(t *testing.T) {
	r, _ := buildEdgeRoles(t)
	for name, p := range map[string]*Panel{"whole": r.whole, "admin": r.admin} {
		ctx := context.Background()
		g, err := p.Access.CreateGroup(ctx, connect.NewRequest(&adminv1.CreateGroupRequest{Name: "empty " + name}))
		if err != nil {
			t.Fatal(err)
		}
		made, err := p.Access.CreateUser(ctx, connect.NewRequest(&adminv1.CreateUserRequest{Name: "alice " + name, GroupId: g.Msg.Group.Id}))
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.Access.GetUserCause(ctx, connect.NewRequest(&adminv1.GetUserCauseRequest{UserId: made.Msg.User.Id}))
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range r.Msg.NotChecked {
			if g.NodeId == "" {
				t.Errorf("%s: %s: %s", name, g.What, g.Reason)
			}
		}
		if r.Msg.Cause.GetCode() != "no_profiles" || !r.Msg.Certain {
			t.Errorf("%s: a person with nothing: %+v", name, r.Msg)
		}
	}
}
