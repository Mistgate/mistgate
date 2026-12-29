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

// The Workers without the admin pages must not link the checks, the overview and the alerts for a method they do not serve
// (264 KiB of the Provisioner once): the sources are plugged in by adminConfig, not by wireCore.
func TestOnlyTheAdminRolesCarryTheSourcesOfUserCause(t *testing.T) {
	ctx := context.Background()
	k := integrationsCore(t) // wireCore alone, the common part of every role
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
	missing := map[string]bool{}
	for _, g := range r.Msg.NotChecked {
		missing[g.What] = g.Reason == "unavailable"
	}
	for _, what := range []string{"node_status", "checks", "alerts"} {
		if !missing[what] {
			t.Errorf("wireCore plugs %s in, so every Worker carries its code", what)
		}
	}
}
