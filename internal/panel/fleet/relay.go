package fleet

import (
	"context"
	"slices"
	"sort"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The relays of a node as its desired state carries them (agent.proto "RELAY FORWARDS"): the node is the entry, and
// forwards the port of each switched-on relay to the server it leads to.

// relayForwards lists the forwards of the entry node n, sorted by relay id. A relay is in it when it is switched on and
// store.RelayLink.Live holds (the exit's server is on, not failed, on an enrolled node); the target is the exit node's
// address and the server's own port (a hop range is not forwarded). A relay that stands in the reverse way, between two agents that
// list "relay-reverse/1" and with a bridge path on the entry, carries its mode and the exit it is bridged to (reverseCarried); every other
// one is the plain forward. A server whose spec does not build leaves the list: it
// is reported on its own, and the forward would point nowhere. A plain forward on an IPv6 leg points at the exit's IPv6 address
// with to_family "6", for an agent that lists "relay-forward/2" (relayWithheld otherwise).
func (f *Fleet) relayForwards(ctx context.Context, n store.NodeRow, caps []string) ([]plugin.RelayForward, error) {
	links, err := f.st.RelayLinks(ctx, store.RelayFilter{ViaNodeID: n.ID, EnabledOnly: true})
	if err != nil || len(links) == 0 {
		return nil, err
	}
	// The exits and their servers are read once for all the relays (not once per relay); indexes, not maps of the rows, see RelayExitNodes.
	exits, err := f.st.RelayExitNodes(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	rows, err := f.st.RelayExitInbounds(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	var out []plugin.RelayForward
	var doctors map[string]store.IPv6Doctor // read for the first relay on an IPv6 leg
	for _, l := range links {
		if !l.Live() {
			continue
		}
		xi := slices.IndexFunc(exits, func(x store.NodeRow) bool { return x.ID == l.ExitNodeID })
		ri := slices.IndexFunc(rows, func(r store.FleetInboundRow) bool { return r.ID == l.InboundID })
		if xi < 0 || ri < 0 {
			return nil, store.ErrNotFound
		}
		exit, row := exits[xi], rows[ri]
		spec, err := f.buildSpec(exit, row)
		if err != nil {
			f.log.Warn("relay: the server's spec does not build, the forward is left out", "relay", l.ID, "inbound", l.InboundID, "err", err)
			continue
		}
		to := row.RelayExit(exit.Address, spec.Listen.Port)
		fwd := plugin.RelayForward{ID: l.ID, Network: l.Network, Port: l.Port, ToHost: to.Host, ToPort: to.Port}
		switch {
		case bridgePathValid(n.BridgePath) && bridgePortValid(n.BridgePort) && reverseCarried(l, n.ID, caps): // A bad endpoint cannot be carried as a reverse forward.
			// The exit dials the entry over the leg's family (bridgeDesired); the entry never dials to_host.
			fwd.Mode, fwd.ExitNodeID = store.RelayModeReverse, l.ExitNodeID
		case l.ActiveFamily() == store.RelayFamily6:
			if !slices.Contains(caps, agentcap.RelayForwardV6) {
				f.relayWithheld(ctx, n.ID, l, "agent_old")
				continue
			}
			if doctors == nil {
				if doctors, err = f.st.IPv6Doctors(ctx); err != nil {
					return nil, err
				}
			}
			host, ok := exit.Addrs(doctors).LegHost(store.RelayFamily6)
			if !ok {
				f.relayWithheld(ctx, n.ID, l, "no_ipv6_address")
				continue
			}
			fwd.ToHost, fwd.ToFamily = host, store.RelayFamily6
		}
		out = append(out, fwd)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// relayWithheld is a forward left out of the entry's desired state: its row says why (failed, the code as its error), or it would
// go on showing what the agent reported for the forward it had before, and no subscription offers a relay that is not active. The
// agent's next report of the forward, once it is sent one, replaces the row; a row changed since this build read it is left
// alone (a build that raced the owner's change must not undo it).
func (f *Fleet) relayWithheld(ctx context.Context, entryID string, l store.RelayLink, code string) {
	if l.State == "failed" && l.LastError == code {
		return
	}
	f.log.Warn("relay: the forward is left out", "code", "relay_forward_withheld", "relay", l.ID, "reason", code)
	if err := f.st.RelayWithheld(ctx, l.ID, entryID, code, l.UpdatedAt, f.now()); err != nil {
		f.log.Warn("relay: record a forward left out", "code", "relay_withheld_store_failed", "relay", l.ID, "err", err)
	}
}

// relaysApplied keeps what the entry reported for its forwards (RelayResult), and, when the node's inbounds were reported,
// tells the other nodes to look again: a relay leading to one of them is forwarded only while that server is usable, which
// the report may have changed.
func inboundRunStateChanged(previous []store.FleetInboundRow, applied []store.InboundApplied) bool {
	before := make(map[string]string, len(previous))
	for _, inbound := range previous {
		before[inbound.ID] = inbound.State
	}
	for _, inbound := range applied {
		if old, ok := before[inbound.ID]; ok && old != inbound.State {
			return true
		}
	}
	return false
}

// relaysHealed tells the entries that servers of the node run again (IngestStats): their forwards were held back.
func (c *SessionCore) relaysHealed(ctx context.Context, nodeID string) {
	if has, err := c.f.st.HasRelaysOnNode(ctx, nodeID); err != nil {
		c.f.log.Warn("read relays of a healed node", "code", "heal_relays_read_failed", "node", nodeID, "err", err)
		c.f.StateChanged() // the row will not be healed twice
	} else if has {
		c.f.StateChanged()
	}
}

func (c *SessionCore) relaysApplied(ctx context.Context, nodeID string, r *agentv1.ApplyResult, current, inboundsReported, inboundStateChanged bool, now time.Time) {
	if current && len(r.Relays) > 0 {
		rs := make([]store.RelayApplied, 0, len(r.Relays))
		for _, x := range r.Relays {
			rs = append(rs, store.RelayApplied{ID: x.RelayId, OK: x.Ok, Error: x.Error, ToIP: x.ToIp})
		}
		if err := c.f.st.RelaysApplied(ctx, nodeID, rs, now); err != nil {
			c.f.log.Warn("record relay results", "node", nodeID, "err", err)
		}
	}
	if !inboundsReported || !inboundStateChanged {
		return
	}
	if has, err := c.f.st.HasRelaysOnNode(ctx, nodeID); err != nil {
		c.f.log.Warn("read relays of node", "node", nodeID, "err", err)
	} else if has {
		c.f.StateChanged()
	}
}
