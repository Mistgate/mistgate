//go:build !js

package mcp

import (
	"errors"
	"slices"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/routerlink"
)

type routerArg struct {
	DeviceID string `json:"device_id" jsonschema:"a device id from user_devices"`
}

// RouterStatusV is the router_status result. The text of the state is the router's own.
type RouterStatusV struct {
	DeviceID    string           `json:"device_id"`
	Linked      bool             `json:"linked"`
	Online      bool             `json:"online"`
	SeenUnix    int64            `json:"seen_unix"`
	Trusted     *bool            `json:"trusted,omitempty"` // absent, like level, before the router's first poll: not its word yet
	Level       string           `json:"level,omitempty"`
	RemoteLogin bool             `json:"remote_login"`
	StateUnix   int64            `json:"state_unix,omitempty"`
	State       *routerStateV    `json:"state,omitempty"`
	Commands    []routerCommandV `json:"commands"`
	Truncated   bool             `json:"truncated,omitempty"`
}

type routerStateV struct {
	Model         string        `json:"model,omitempty"`
	OS            string        `json:"os,omitempty"`
	App           string        `json:"app,omitempty"`
	StartedUnix   int64         `json:"started_unix,omitempty"`
	CPU           *int32        `json:"cpu_percent,omitempty"`
	MemMB         int32         `json:"mem_mb,omitempty"`
	MemFreeMB     int32         `json:"mem_free_mb,omitempty"`
	VPN           string        `json:"vpn,omitempty"`
	NodeID        string        `json:"node_id,omitempty"`
	Protocol      string        `json:"protocol,omitempty"`
	KillSwitch    *bool         `json:"kill_switch,omitempty"`
	NetClosed     *bool         `json:"net_closed,omitempty"`
	Via           string        `json:"via,omitempty"`
	RefreshedUnix int64         `json:"refreshed_unix,omitempty"`
	Check         *routerCheckV `json:"check,omitempty"`
}

type routerCheckV struct {
	OK     bool   `json:"ok"`
	Code   string `json:"code,omitempty"`
	AtUnix int64  `json:"at_unix"`
}

type routerCommandV struct {
	Act         string `json:"act"`
	State       string `json:"state"`
	Code        string `json:"code,omitempty"`
	CreatedUnix int64  `json:"created_unix"`
	ClosedUnix  int64  `json:"closed_unix,omitempty"`
}

func (v *RouterStatusV) shrink() bool {
	v.Truncated = true
	return cut(&v.Commands)
}

func routerStatusView(deviceID string, m *adminv1.GetRouterResponse) *RouterStatusV {
	r := m.GetRouter()
	v := &RouterStatusV{DeviceID: deviceID, Linked: r != nil, Online: r.GetOnline(), SeenUnix: r.GetSeenUnix(),
		RemoteLogin: r.GetRemoteLogin(), StateUnix: r.GetStateUnix(), Commands: []routerCommandV{}}
	if r.GetSeenUnix() != 0 {
		trusted := r.GetTrusted()
		v.Trusted, v.Level = &trusted, clean(r.GetLevel(), 40)
	}
	if s := r.GetState(); s != nil {
		v.State = &routerStateV{Model: nm(s.GetModel()), OS: nm(s.GetOs()), App: nm(s.GetApp()), StartedUnix: s.GetStartedUnix(), CPU: s.Cpu,
			MemMB: s.GetMemMb(), MemFreeMB: s.GetMemFreeMb(), VPN: clean(s.GetVpn(), 40), NodeID: s.GetNodeId(), Protocol: clean(s.GetProtocol(), 40),
			KillSwitch: s.KillSwitch, NetClosed: s.NetClosed, Via: clean(s.GetVia(), 40), RefreshedUnix: s.GetRefreshedUnix()}
		if c := s.GetCheck(); c != nil {
			v.State.Check = &routerCheckV{OK: c.GetOk(), Code: clean(c.GetCode(), 64), AtUnix: c.GetAtUnix()}
		}
	}
	for _, c := range m.GetCommands() {
		v.Commands = append(v.Commands, routerCommandV{Act: clean(c.GetAct(), 40), State: c.GetState(), Code: clean(c.GetCode(), 64),
			CreatedUnix: c.GetCreatedUnix(), ClosedUnix: c.GetClosedUnix()})
	}
	return v
}

func routerTools() []toolDef {
	return append([]toolDef{
		readTool("router_status", ProfileReadonly, procs(adminv1connect.RouterServiceGetRouterProcedure),
			"What a person's router with Mistgate last said of itself: linked (false: it has never talked to the panel this way), online, when it was seen, trusted (false: it waits for its owner to accept the panel's new key and takes no commands), "+
				"level (full, consent, subscription or unset: what its owner lets the panel do; only the router changes it), its state (model, firmware, Mistgate version, start time, CPU, memory, VPN, node, protocol, kill_switch (the setting only), net_closed (true: the devices that go through Mistgate have no internet now), last subscription refresh and connection check) "+
				"and its newest commands. A field that is absent was not told. While somebody asks, the router reports more often.",
			func(c *call, in routerArg) (any, error) {
				r, err := c.router(in.DeviceID)
				if err != nil {
					return nil, err
				}
				return routerStatusView(in.DeviceID, r), nil
			}),
	}, change(routerRefresh)...)
}

func (c *call) router(deviceID string) (*adminv1.GetRouterResponse, error) {
	if err := validID("device_id", deviceID); err != nil {
		return nil, err
	}
	r, err := c.cl.Router.GetRouter(c.ctx, connect.NewRequest(&adminv1.GetRouterRequest{DeviceId: deviceID}))
	if err != nil {
		return nil, apiError(err)
	}
	return r.Msg, nil
}

type routerRefreshArgs struct {
	ReasonField
	UserID   string `json:"user_id"`
	DeviceID string `json:"device_id" jsonschema:"the router's device id from user_devices"`
}

var routerRefresh = changeSpec[routerRefreshArgs]{
	name: "router_refresh", min: ProfileOperator,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.RouterServiceGetRouterProcedure, adminv1connect.RouterServiceSendRouterCommandProcedure),
	desc: "Ask a person's router with Mistgate to take its subscription now. The router gets the command with its next request (minutes) or drops it after 24 hours; router_status shows what came of it. " +
		"Refused when the router allows the panel less, does not know the command or has not finished the same one.",
	plan: func(c *call, a routerRefreshArgs) (*planned, error) {
		u, err := c.getUser(a.UserID)
		if err != nil {
			return nil, err
		}
		r, err := c.router(a.DeviceID)
		if err != nil {
			return nil, err
		}
		for _, d := range u.GetDevices() {
			if d.GetId() != a.DeviceID {
				continue
			}
			switch router := r.GetRouter(); {
			case router == nil || router.GetSeenUnix() == 0:
				return nil, errors.New("this device is not a router that has asked the panel for commands")
			case !router.GetTrusted():
				return nil, errors.New("the router does not trust the panel's key yet: its owner accepts it on the router")
			case router.GetLevel() != "full" && router.GetLevel() != "consent":
				return nil, errors.New("the router does not allow the panel to send commands")
			case len(router.GetState().GetActs()) > 0 && !slices.Contains(router.GetState().GetActs(), routerlink.ActSubsRefresh):
				return nil, errors.New("the version of Mistgate on this router does not know this command")
			case slices.ContainsFunc(r.GetCommands(), func(c *adminv1.RouterCommand) bool {
				return c.GetAct() == routerlink.ActSubsRefresh && c.GetClosedUnix() == 0
			}):
				return nil, errors.New("this command is already on its way: router_status shows what came of it")
			}
			return &planned{Summary: "Ask one router to take its subscription now.", Facts: []Fact{
				{Key: "user", Value: nm(u.GetUser().GetName()), Untrusted: true},
				{Key: "device", Value: nm(d.GetPlatform() + " " + d.GetModel()), Untrusted: true},
				timeFact("last_seen", r.GetRouter().GetSeenUnix()),
				codedFact("effect", "the router takes its subscription at its next request; nothing else changes on it", "router_refresh"),
			}}, nil
		}
		return nil, errors.New("this user has no such device")
	},
	apply: func(c *call, a routerRefreshArgs, _ Plan) (done, error) {
		if _, err := c.cl.Router.SendRouterCommand(c.ctx, connect.NewRequest(&adminv1.SendRouterCommandRequest{DeviceId: a.DeviceID, Act: routerlink.ActSubsRefresh})); err != nil {
			return done{}, apiError(err)
		}
		return doneWith("router_refresh_queued", "The command waits for the router. router_status shows what came of it."), nil
	},
}
