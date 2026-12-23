//go:build !js

package mcp

import (
	"errors"
	"fmt"
	"strconv"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// nodePortArg is the port of one profile on one node (Inbound.port_override).
type nodePortArg struct {
	InboundID string `json:"inbound_id" jsonschema:"inbound id from node_get"`
	Port      uint32 `json:"port" jsonschema:"the port this profile listens on here, 1 to 65535; 0 = back to the profile's own port"`
}

// maxPortChanges bounds one plan: the panel may check the delivery of UDP to each new port for up to 8 seconds, and an apply has 90.
const maxPortChanges = 8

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
		changed = append(changed, item)
	}
	return changed, nil
}

// planNodePorts asks the panel about every new port and gives the facts of the owner's card.
func planNodePorts(c *call, items []nodePortArg, allowLossy bool, inbounds []*adminv1.Inbound) ([]Fact, error) {
	if len(items) == 0 {
		return nil, nil
	}
	var facts []Fact
	taken := map[uint32]bool{}
	awg, other := false, false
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
		from, to := strconv.FormatUint(uint64(now.GetPort()), 10), strconv.FormatUint(uint64(after), 10)
		facts = append(facts, Fact{Key: "profile_name", Value: nm(now.GetProfileName()), Untrusted: true}, changeFact("port", from+" -> "+to, from, to))
		if w := profileWarnings(r.Msg.GetWarnings()); len(w) > 0 {
			facts = append(facts, Fact{Key: "warnings", Value: warningText(w)})
		}
		if now.GetProtocol() == "awg" {
			awg = true
		} else {
			other = true
		}
	}
	if other {
		facts = append(facts, codedFact("port_effect", "the server restarts and people lose the connection through it; apps with a subscription connect again once they refresh it; whoever added the server by a link or a QR code has to take it again from their page", "port_effect_link"))
	}
	if awg {
		facts = append(facts, codedFact("port_effect", "the server restarts; an AmneziaWG key connects to this node again only after it is downloaded again and added to the app; the panel marks every key of the profile as outdated, on its other nodes too: there the old keys keep working, but the person's page and the notices ask for a new one; apps with a subscription need only a refresh", "port_effect_awg"))
	}
	if allowLossy { // the panel may run the check only when the port is saved, after this card
		facts = append(facts, codedFact("warning", "the port is saved even if the check finds that it loses UDP packets", "port_lossy_allowed"))
	}
	return facts, nil
}

// applyNodePorts sets the ports one by one and says how many it saved: the panel runs the UDP check of a port only now, so a later one
// may be refused after an earlier one is saved. warned is what the panel said about the saved ones (port_unchecked: the check could not run).
func applyNodePorts(c *call, items []nodePortArg, allowLossy bool) (saved int, warned []profileWarningV, err error) {
	for _, item := range items {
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
	default:
		return err
	}
	if free := out.Params["free"]; free != "" && free != "0" {
		hint += "; port " + free + " is free here"
	}
	return &outcomeError{msg: err.Error() + hint, out: out}
}

// afterSavedPorts adds to a failure of an apply that the ports are saved already.
func afterSavedPorts(err error, saved int) error {
	if saved == 0 {
		return err
	}
	return &outcomeError{msg: err.Error() + "; already saved from this plan: " + plural(saved, "port", "ports"), out: outcomeOfError(err)}
}
