//go:build !js

package mcp

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// routerWorld answers the two calls of RouterService the tools make.
type routerWorld struct {
	adminv1connect.UnimplementedRouterServiceHandler
	w *world
}

func (r routerWorld) GetRouter(_ context.Context, req *connect.Request[adminv1.GetRouterRequest]) (*connect.Response[adminv1.GetRouterResponse], error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if req.Msg.DeviceId != "dev_1" || r.w.router == nil {
		return connect.NewResponse(&adminv1.GetRouterResponse{}), nil
	}
	return connect.NewResponse(proto.CloneOf(r.w.router)), nil
}

func (r routerWorld) SendRouterCommand(_ context.Context, req *connect.Request[adminv1.SendRouterCommandRequest]) (*connect.Response[adminv1.SendRouterCommandResponse], error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	r.w.routerCommands = append(r.w.routerCommands, req.Msg)
	return connect.NewResponse(&adminv1.SendRouterCommandResponse{Command: &adminv1.RouterCommand{Id: "rcm_1", Act: req.Msg.Act, State: "queued"}}), nil
}

func TestRouterStatusAndRefresh(t *testing.T) {
	e := newTestEnv(t)
	_, readonly := e.token(ProfileReadonly)
	_, operator := e.token(ProfileOperator)
	r, s := e.session(readonly), e.session(operator)
	args := map[string]any{"user_id": "usr_alice", "device_id": "dev_1"}
	set := func(m *adminv1.RouterStatus, commands ...*adminv1.RouterCommand) {
		e.w.mu.Lock()
		defer e.w.mu.Unlock()
		e.w.router = &adminv1.GetRouterResponse{Router: m, Commands: commands}
	}

	if out := mustOK(t, r, "router_status", map[string]any{"device_id": "dev_1"}); !strings.Contains(out, `"linked":false`) {
		t.Errorf("no router: %s", out)
	}
	if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "not a router") {
		t.Errorf("no router: %s", got)
	}
	// Linked and not heard from: what it would allow is not known, so neither is said.
	set(&adminv1.RouterStatus{Level: "unset"})
	if out := mustOK(t, r, "router_status", map[string]any{"device_id": "dev_1"}); strings.Contains(out, `"level"`) || strings.Contains(out, `"trusted"`) {
		t.Errorf("no poll yet: %s", out)
	}
	set(&adminv1.RouterStatus{Level: "full", SeenUnix: 1700000000, State: &adminv1.RouterState{Vpn: "off", KillSwitch: proto.Bool(true), NetClosed: proto.Bool(false)}})
	if out := mustOK(t, r, "router_status", map[string]any{"device_id": "dev_1"}); !strings.Contains(out, `"kill_switch":true`) || !strings.Contains(out, `"net_closed":false`) {
		t.Errorf("the setting and what is in force: %s", out)
	}
	if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "trust") {
		t.Errorf("untrusted: %s", got)
	}
	for _, level := range []string{"subscription", "unset"} {
		set(&adminv1.RouterStatus{Trusted: true, Level: level, SeenUnix: 1700000000})
		if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "does not allow") {
			t.Errorf("%s: %s", level, got)
		}
	}
	set(&adminv1.RouterStatus{Trusted: true, Level: "unset"})
	if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "not a router") {
		t.Errorf("no poll yet: %s", got)
	}
	set(&adminv1.RouterStatus{Trusted: true, Level: "full", SeenUnix: 1700000000, State: &adminv1.RouterState{Acts: []string{"login.open"}}})
	if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "does not know") {
		t.Errorf("an old version: %s", got)
	}
	set(&adminv1.RouterStatus{Trusted: true, Level: "full", SeenUnix: 1700000000}, &adminv1.RouterCommand{Id: "rcm_0", Act: "subs.refresh", State: "given"})
	if got := mustFail(t, s, "router_refresh_plan", args); !strings.Contains(got, "already on its way") {
		t.Errorf("the same command is open: %s", got)
	}

	set(&adminv1.RouterStatus{Trusted: true, Online: true, Level: "consent", SeenUnix: 1700000000, State: &adminv1.RouterState{Model: "KN-1012", Cpu: proto.Int32(0), Vpn: "connected"}},
		&adminv1.RouterCommand{Id: "rcm_0", Act: "subs.refresh", State: "failed", Code: "panel_unreachable", CreatedUnix: 1700000000, ClosedUnix: 1700000100})
	out := mustOK(t, r, "router_status", map[string]any{"device_id": "dev_1"})
	for _, want := range []string{`"linked":true`, `"KN-1012"`, `"cpu_percent":0`, `"consent"`, `"panel_unreachable"`} {
		if !strings.Contains(out, want) {
			t.Errorf("router_status lacks %s: %s", want, out)
		}
	}
	mustFail(t, s, "router_refresh_plan", map[string]any{"user_id": "usr_alice", "device_id": "dev_9"}) // not this person's

	p := planOf(t, s, "router_refresh", args)
	if p.NeedsApproval || factOf(t, p, "effect").Code != "router_refresh" || !factOf(t, p, "device").Untrusted {
		t.Fatalf("plan: %+v", p)
	}
	if len(e.w.routerCommands) != 0 {
		t.Fatal("the plan sent a command")
	}
	applyOf(t, s, "router_refresh", p.ConfirmToken)
	applyOf(t, s, "router_refresh", p.ConfirmToken)
	if len(e.w.routerCommands) != 1 || e.w.routerCommands[0].DeviceId != "dev_1" || e.w.routerCommands[0].Act != "subs.refresh" {
		t.Errorf("commands: %v", e.w.routerCommands)
	}
}
