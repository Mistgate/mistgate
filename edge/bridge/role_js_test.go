//go:build js && wasm

package bridge

import (
	"context"
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/fleet/firewallrpc"
	"github.com/mistgate/mistgate/internal/panel/mirror/mirrorrpc"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/routergate/routergaterpc"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
	"time"
)

var testTicks []func(*app.Panel, context.Context, time.Time) error

// The tests run the role with every operation, as cmd/mistgate-edge does: the whole panel (with the ProposalService plugged in,
// as that command does), creating the instance, with the SSH client of the Provisioner. (Run sets the role in a real wasm; a
// test has no Run.)
func init() {
	active = Role{Name: "all", Build: func(c app.Config) (*app.Panel, error) {
		c.ProposalAPI = proposalrpc.Handler
		c.UserNotifyAPI = usernotifyrpc.Handler
		c.FirewallAPI = firewallrpc.Handler
		c.SubMirrorAPI = mirrorrpc.Handler
		c.RouterGateAPI = routergaterpc.Handler
		return app.Build(c)
	}, Auth: true, CreatesInstance: true}
	testTicks = []func(*app.Panel, context.Context, time.Time) error{(*app.Panel).EdgeTick, (*app.Panel).PeopleTick}
	provisioner = sshProvisioner
}
