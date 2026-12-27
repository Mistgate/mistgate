//go:build js && wasm

// Command mistgate-edge is the wasm of the single edge Worker: every role of the panel in one program. The released bundle is
// still this one. The Workers of the split edition have a wasm each, cmd/mistgate-edge-{public,link,jobs,admin,provision}.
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
		Name: "all", Build: buildAll, Auth: true, CreatesInstance: true,
		Ops: []bridge.Op{bridge.OpFetch, bridge.CronOp((*app.Panel).EdgeTick, (*app.Panel).PeopleTick), bridge.OpLink, bridge.OpProvision},
	})
}

// buildAll is app.Build with the ProposalService plugged in: the roles that serve the admin API take it from the Config, so
// that the Workers that do not serve it never link it.
func buildAll(c app.Config) (*app.Panel, error) {
	c.ProposalAPI = proposalrpc.Handler
	c.UserNotifyAPI = usernotifyrpc.Handler
	c.FirewallAPI = firewallrpc.Handler
	c.SubMirrorAPI = mirrorrpc.Handler
	c.RouterGateAPI = routergaterpc.Handler
	return app.Build(c)
}
