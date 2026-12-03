//go:build js && wasm

package bridge

import (
	"github.com/mistgate/mistgate/internal/panel/app"
	"github.com/mistgate/mistgate/internal/panel/proposal/proposalrpc"
	"github.com/mistgate/mistgate/internal/panel/telegram/usernotifyrpc"
)

// The tests run the role with every operation, as cmd/mistgate-edge does: the whole panel (with the ProposalService plugged in,
// as that command does), creating the instance, with the SSH client of the Provisioner. (Run sets the role in a real wasm; a
// test has no Run.)
func init() {
	active = Role{Name: "all", Build: func(c app.Config) (*app.Panel, error) {
		c.ProposalAPI = proposalrpc.Handler
		c.UserNotifyAPI = usernotifyrpc.Handler
		return app.Build(c)
	}, Auth: true, CreatesInstance: true}
	provisioner = sshProvisioner
}
