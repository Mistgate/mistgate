//go:build js && wasm

// Command mistgate-edge-admin is the wasm of the admin Worker of the edge edition: the admin SPA and API, sign-in and setup. It alone creates the instance.
package main

import (
	"github.com/mistgate/mistgate/edge/bridge"
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
)

func main() {
	bridge.Run(bridge.Role{
		Name: "admin", Build: buildAdmin, Auth: true, CreatesInstance: true,
		Ops: []bridge.Op{bridge.OpFetch, bridge.CronOp((*app.Panel).PeopleTick)},
	})
}

// buildAdmin is app.BuildAdmin with the ProposalService plugged in (app.Config.ProposalAPI).
func buildAdmin(c app.Config) (*app.Panel, error) {
	c.ProposalAPI = proposalrpc.Handler
	c.UserNotifyAPI = usernotifyrpc.Handler
	c.FirewallAPI = firewallrpc.Handler
	c.SubMirrorAPI = mirrorrpc.Handler
	c.RouterGateAPI = routergaterpc.Handler
	return app.BuildAdmin(c)
}
