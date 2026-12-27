package fleet

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The routers' gate on the fleet's side (agent.proto "ROUTER GATE"): the role of the chosen node, the confirmation that it runs a
// sign-in, and what it reports. The role is made by Config.RouterGateRole.

// routerGateSettings adds the gate's role to the settings of its node and returns the sign-ins in it that wait for this node to
// confirm them. The role is read from the database: an error must fail the step, settings without it would switch the gate off.
func (f *Fleet) routerGateSettings(ctx context.Context, s *agentv1.NodeSettings, n store.NodeRow, caps []string) (waiting []string, err error) {
	if f.cfg.RouterGateRole == nil || n.RouterGateDomain == "" || !store.CapabilityPresent(caps, agentcap.RouterGate) {
		return nil, nil
	}
	s.RouterGate, waiting, err = f.cfg.RouterGateRole(ctx, n)
	return waiting, err
}

// unsentLogin says whether a sign-in waits that no DesiredState of this session has carried: settings that arrived in a HelloAck,
// or in a session before, are never confirmed, so it must be sent again.
func unsentLogin(waiting, sent []string) bool {
	return slices.ContainsFunc(waiting, func(id string) bool { return !slices.Contains(sent, id) })
}

// confirmRouterLogins is the node's word that it runs the settings last sent. A failed write forgets what was sent and asks
// for a new step, which sends it, and is confirmed, again.
func (c *SessionCore) confirmRouterLogins(ctx context.Context, state *SessionState, now time.Time) {
	if len(state.SentLogins) == 0 {
		return
	}
	if err := c.f.st.ConfirmRouterLogins(ctx, state.NodeID, state.SentLogins, now); err != nil {
		c.f.log.Warn("confirm router sign-ins", "code", "store_failed", "node", state.NodeID, "err", err)
		state.SentLogins, state.PrepareRetryAt = nil, now.Add(prepareRetryDelay)
	}
}

// routerGateStats keeps what a gate reports of itself, at the pace of the mirror's report.
func (c *SessionCore) routerGateStats(ctx context.Context, state *SessionState, st *agentv1.StatsBatch, now time.Time) {
	g := st.RouterGate
	if g == nil || !store.CapabilityPresent(state.AgentCaps, agentcap.RouterGate) || now.Sub(time.Unix(st.IntervalEndUnix, 0)) > store.RouterGateStatusTTL {
		return
	}
	name, code, pin := clipText(g.Name, 253), clipText(g.Error, 64), g.PinSha256
	if b, err := hex.DecodeString(pin); err != nil || len(b) != 32 || pin != strings.ToLower(pin) {
		pin = ""
	}
	memo := state.L3.RouterGate
	if !memo.due(l3ReportHash(&agentv1.RouterGateStatus{Name: name, Error: code, PinSha256: pin}), now, false) {
		return
	}
	if err := c.f.st.SetRouterGateStatus(ctx, state.NodeID, name, code, pin, g.Routers, g.Browsers, now); err != nil {
		c.f.log.Warn("store router gate status", "code", "store_failed", "node", state.NodeID, "err", err)
		return
	}
	state.L3.RouterGate = memo
}

// gateDomainRefusal refuses the address of a node under the domain of the routers' gate: the DNS leads the names there to the gate,
// and a CAA record there keeps the node from getting a certificate.
func (f *Fleet) gateDomainRefusal(ctx context.Context, address string) error {
	g, err := f.st.RouterGate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return internalErr(f.log.Error, "read the router gate", err)
	}
	if plugin.NameUnder(address, g.Domain) {
		return connect.NewError(connect.CodeAlreadyExists, errors.New("router_gate_address_taken"))
	}
	return nil
}
