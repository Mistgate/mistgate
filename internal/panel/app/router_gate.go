package app

import (
	"context"
	"errors"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// errNoRouterGateAPI is errNoProposalAPI for Config.RouterGateAPI.
var errNoRouterGateAPI = errors.New("panel app: Config.RouterGateAPI is required (routergaterpc.Handler)")

// routerGateRole is fleet.Config.RouterGateRole. Only wireCore sets it, as subMirrorRole: the public Worker asks no node's
// desired state.
func (b base) routerGateRole(ctx context.Context, n store.NodeRow) (*agentv1.RouterGateRole, []string, error) {
	return routergate.NewKeys(b.vlt.Derive).NodeRole(ctx, b.st, n.ID, b.c.Clock())
}

// addRouterGate mounts the RouterGateService behind the session.
func (k *core) addRouterGate(cfg *httpserver.Config) {
	a := routergate.Admin{Store: k.st, Keys: routergate.NewKeys(k.vlt.Derive), StepUp: k.authSvc.RequireStepUp,
		PanelNames: func() []string {
			return []string{k.in.PublicURL, k.addr.PublicURL(), k.in.AdminHost, k.in.AgentSNI, k.c.PanelAddr, linkURL(k.in), k.linkURLNow(), k.subBaseNow()}
		},
		OwnHosts: k.acc.OwnHosts, Specs: k.fl.InboundSpecs, Live: k.fl.Live, Changed: k.fl.StateChanged, Now: k.c.Clock, Log: k.log}
	k.routerGateEdition(&a)
	k.authSvc.SetRouterLoginsEnded(a.Changed)
	path, handler := k.c.RouterGateAPI(a)
	cfg.AdminHandlers = append(cfg.AdminHandlers, httpserver.AdminHandler{Path: path, Handler: handler})
}
