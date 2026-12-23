//go:build !js

package mcp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/plugin"
)

// nodePortArg is the port of one profile on one node (Inbound.port_override).
type nodePortArg struct {
	InboundID string `json:"inbound_id" jsonschema:"inbound id from node_get"`
	Port      uint32 `json:"port" jsonschema:"the port this profile listens on here, 1 to 65535; 0 = back to the profile's own port"`
}

// maxPortChanges bounds one plan: the panel may take 10 seconds to check the delivery of UDP to each new port, and an apply has 90.
const maxPortChanges = 6

func inboundByID(inbounds []*adminv1.Inbound, id string) *adminv1.Inbound {
	for _, in := range inbounds {
		if in.GetId() == id {
			return in
		}
	}
	return nil
}

// prepareNodePorts keeps the ports that differ from what the node has. Whether a port is free, allowed and loses no packets is the
// panel's to judge: the plan asks it.
func prepareNodePorts(items []nodePortArg, inbounds []*adminv1.Inbound) ([]nodePortArg, error) {
	if len(items) > maxPortChanges {
		return nil, fmt.Errorf("port: at most %d servers in one plan", maxPortChanges)
	}
	seen := map[string]bool{}
	var changed []nodePortArg
	for _, item := range items {
		if err := validID("inbound_id", item.InboundID); err != nil {
			return nil, err
		}
		if item.Port > 65535 {
			return nil, errors.New("port must be 1 to 65535, or 0 for the profile's own port")
		}
		if seen[item.InboundID] {
			return nil, errors.New("port names an inbound twice")
		}
		seen[item.InboundID] = true
		in := inboundByID(inbounds, item.InboundID)
		if in == nil {
			return nil, errors.New("inbound_id is not an inbound on this node")
		}
		// The effective port counts, not only the override: writing the same port as an override restarts the server and makes
		// AmneziaWG keys outdated for nothing.
		if item.Port == in.GetPortOverride() || item.Port == in.GetPort() {
			continue
		}
		// The panel checks no port of a server that is off, and nothing restarts: the plan could promise neither.
		if !in.GetEnabled() {
			return nil, errors.New("this server is switched off on the node: its port is changed in the panel, or here after it is switched on")
		}
		// People reach these by a port kept elsewhere: a new listener alone cuts them off, and no refresh of theirs helps.
		if in.GetPublicPort() != 0 {
			return nil, fmt.Errorf("people reach this server on its public port %d, which the owner forwards to port %d: the port and the forwarding are changed together, by the owner in the panel", in.GetPublicPort(), in.GetPort())
		}
		if in.GetCdn() {
			return nil, errors.New("people reach this server through a CDN, which keeps its port as the origin: both are changed together, by the owner in the panel")
		}
		changed = append(changed, item)
	}
	return changed, nil
}

// restartedNeighbour is the server the node starts again because in comes to the port or leaves it: the only other one there ("" = none).
// Two or more stay behind the front they share already; when they cannot, the panel warns (share_default_lost).
func restartedNeighbour(in *adminv1.Inbound, port uint32, inbounds []*adminv1.Inbound) string {
	name, n := "", 0
	for _, other := range inbounds {
		if other.GetId() != in.GetId() && other.GetEnabled() && other.GetPort() == port && plugin.SharesTCPPort(other.GetProtocol()) {
			name, n = other.GetProfileName(), n+1
		}
	}
	if n != 1 || !plugin.SharesTCPPort(in.GetProtocol()) {
		return ""
	}
	return name
}

// planNodePorts asks the panel about every new port and gives the facts of the owner's card.
func planNodePorts(c *call, node string, items []nodePortArg, allowLossy bool, inbounds []*adminv1.Inbound) ([]Fact, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var facts []Fact
	taken, shared := map[uint32]bool{}, map[uint32]bool{}
	awg, wg, other, relayed := false, false, false, false
	relays, err := c.cl.Relay.ListRelays(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.ListRelaysRequest{NodeId: node}))
	if err != nil {
		return nil, apiError(err)
	}
	for _, item := range items {
		port := item.Port
		r, err := c.cl.Profile.UpdateInbound(c.e.cfg.Auth.WithPlanning(c.ctx), connect.NewRequest(&adminv1.UpdateInboundRequest{
			InboundId: item.InboundID, PortOverride: &port, AllowLossyPort: allowLossy, ValidateOnly: true}))
		if err != nil {
			return nil, nodePortError(err)
		}
		now, after := inboundByID(inbounds, item.InboundID), r.Msg.GetInbound().GetPort()
		if after == now.GetPort() { // 0, and the profile's own port is the one the override holds
			return nil, fmt.Errorf("the server already listens on port %d", after)
		}
		// Each port was checked against the node as it is now, not against the other changes of this plan.
		if taken[after] {
			return nil, fmt.Errorf("two servers of this plan get port %d: change them in separate plans", after)
		}
		taken[after] = true
		if plugin.SharesTCPPort(now.GetProtocol()) {
			for _, port := range []uint32{now.GetPort(), after} {
				if shared[port] {
					return nil, fmt.Errorf("two servers of this plan stand on TCP port %d now or after it, and what happens to the others there depends on both: change them in separate plans", port)
				}
				shared[port] = true
			}
		}
		from, to := strconv.FormatUint(uint64(now.GetPort()), 10), strconv.FormatUint(uint64(after), 10)
		facts = append(facts, Fact{Key: "profile_name", Value: nm(now.GetProfileName()), Untrusted: true}, changeFact("port", from+" -> "+to, from, to))
		if w := profileWarnings(r.Msg.GetWarnings()); len(w) > 0 {
			facts = append(facts, Fact{Key: "warnings", Value: warningText(w)})
		}
		for _, port := range []uint32{now.GetPort(), after} {
			if name := restartedNeighbour(now, port, inbounds); name != "" {
				facts = append(facts, Fact{Key: "port_neighbour", Value: nm(name), Untrusted: true})
			}
		}
		relayed = relayed || slices.ContainsFunc(relays.Msg.GetRelays(), func(r *adminv1.Relay) bool { return r.GetEnabled() && r.GetInboundId() == item.InboundID })
		switch {
		case now.GetAwgVersion() == "wg":
			wg = true
		case now.GetProtocol() == "awg":
			awg = true
		default:
			other = true
		}
	}
	if other {
		facts = append(facts, codedFact("port_effect", "the server restarts; apps with a subscription connect through it again once they refresh it, until then they cannot; whoever added the server by a link or a QR code has to take it again from their page", "port_effect_link"))
	}
	if awg {
		facts = append(facts, codedFact("port_effect", "the server restarts; an AmneziaWG key connects to this node again only after it is downloaded again and added to the app; the panel marks every key of the profile as outdated, on its other nodes too: there the old keys keep working, but the person's page and the notices ask for a new one; apps with a subscription need only a refresh", "port_effect_awg"))
	}
	if wg {
		facts = append(facts, codedFact("port_effect", "the server restarts; devices with plain WireGuard connect to this node again only after a new file is put on them: it is on the person's card in the panel; the files for the other nodes keep working", "port_effect_wg"))
	}
	if relayed { // the check of a relay is of the exit's port: with a new one it counts as unchecked
		facts = append(facts, codedFact("port_effect", "the relays to this server leave the subscriptions until they are checked again; the panel does it itself within minutes, except for TrustTunnel and Mist: run relay_check for those; a relay that is in an app already keeps working", "port_effect_relay"))
	}
	if allowLossy { // the panel may run the check only when the port is saved, after this card
		facts = append(facts, codedFact("warning", "the port is saved even if the check finds that it loses UDP packets", "port_lossy_allowed"))
	}
	return facts, nil
}

// applyNodePorts sets the ports one by one and says how many it saved: the panel runs the UDP check of a port only now, so a later one
// may be refused after an earlier one is saved. warned is what the panel said about the saved ones (port_unchecked: the check could not run).
// inbounds is the node as the plan saw it: the checks of the earlier ports take time, so a later server is looked at again.
func applyNodePorts(c *call, node string, items []nodePortArg, allowLossy bool, inbounds []*adminv1.Inbound) (saved int, warned []profileWarningV, err error) {
	for i, item := range items {
		if i > 0 {
			r, err := c.cl.Node.GetNode(c.ctx, connect.NewRequest(&adminv1.GetNodeRequest{NodeId: node}))
			if err != nil {
				return saved, warned, apiError(err)
			}
			if inboundReach(inboundByID(r.Msg.GetInbounds(), item.InboundID)) != inboundReach(inboundByID(inbounds, item.InboundID)) {
				return saved, warned, failure("changed_since_plan", "a server changed while the plan was applied; make a new plan")
			}
		}
		port := item.Port
		r, err := c.cl.Profile.UpdateInbound(c.ctx, connect.NewRequest(&adminv1.UpdateInboundRequest{InboundId: item.InboundID, PortOverride: &port, AllowLossyPort: allowLossy}))
		if err != nil {
			if connect.CodeOf(err) == connect.CodeAborted {
				return saved, warned, inboundApplyError(err)
			}
			return saved, warned, nodePortError(err)
		}
		saved++
		warned = append(warned, profileWarnings(r.Msg.GetWarnings())...)
	}
	return saved, warned, nil
}

// nodePortError is a refusal of a port in words an agent can act on; the panel's code and values stay for the owner's screen.
func nodePortError(err error) error {
	err = apiError(err)
	out := outcomeOfError(err)
	hint := ""
	switch out.Code {
	case "port_taken":
		hint = "; the port is taken on this node"
	case "port_lossy":
		hint = "; the check found that this port loses UDP packets, allow_lossy_port saves it anyway"
	}
	if free := out.Params["free"]; free != "" && free != "0" {
		hint += "; port " + free + " is free here"
	}
	if hint == "" {
		return err
	}
	return &outcomeError{msg: err.Error() + hint, out: out}
}

// inboundReach is where and whether a server is reached: what a plan of its port rests on. The port in force counts too, as it moves
// with the profile's own.
func inboundReach(in *adminv1.Inbound) string {
	return fmt.Sprint(in.GetPortOverride(), in.GetPort(), in.GetPublicPort(), in.GetEnabled(), in.GetCdn())
}

// afterSavedPorts makes a failure of an apply say that ports are saved already.
func afterSavedPorts(err error, saved int) error {
	if saved == 0 {
		return err
	}
	return failure("node_ports_partial", err.Error()+"; already saved from this plan: "+plural(saved, "port", "ports"))
}
