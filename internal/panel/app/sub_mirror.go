package app

import (
	"context"
	"errors"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// errNoSubMirrorAPI is errNoProposalAPI for Config.SubMirrorAPI.
var errNoSubMirrorAPI = errors.New("panel app: Config.SubMirrorAPI is required (mirrorrpc.Handler)")

// subMirrorRole is fleet.Config.SubMirrorRole: what node n needs to serve its mirror (ADR 0020). nil while the panel has no
// address the mirror could pass requests on to. Only wireCore sets it, so the public Worker does not link it.
func (b base) subMirrorRole(ctx context.Context, n store.NodeRow) (*agentv1.SubMirrorRole, error) {
	base := b.subBaseNow()
	if !mirror.UsableBase(base) {
		return nil, nil
	}
	kv, err := b.st.SettingValues(ctx, []string{subsettings.Key})
	if err != nil {
		return nil, err
	}
	set := subsettings.Defaults()
	if v, ok := kv[subsettings.Key]; ok {
		if stored, err := subsettings.Parse(v); err == nil {
			set = stored
		} else { // the panel serves with the defaults then (subsettings.Cache); the node must not lose its session over it
			b.log.Warn("mirror role: subscription settings", "code", "subscription_settings_unreadable", "err", err)
		}
	}
	role := &agentv1.SubMirrorRole{Name: n.SubMirrorName, BaseUrl: base,
		PassSecret: mirror.PassSecret(b.vlt.Derive(mirror.PassKeyLabel), n.ID, n.SubMirrorAt)}
	for _, r := range set.Rules {
		role.Rules = append(role.Rules, &agentv1.SubMirrorRule{UaContains: r.UaContains, Format: uint32(r.Format)})
	}
	return role, nil
}

// addSubMirror mounts the SubscriptionMirrorService behind the session.
func (k *core) addSubMirror(cfg *httpserver.Config) {
	a := mirror.Admin{Store: k.st, StepUp: k.authSvc.RequireStepUp, Base: k.subBaseNow, OwnHosts: k.acc.OwnHosts,
		Specs: k.fl.InboundSpecs, Live: k.fl.Live, Changed: k.fl.StateChanged, Now: k.c.Clock, Log: k.log}
	k.subHostMirror(&a)
	path, handler := k.c.SubMirrorAPI(a)
	cfg.AdminHandlers = append(cfg.AdminHandlers, httpserver.AdminHandler{Path: path, Handler: handler})
}
