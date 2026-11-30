package store

import (
	"slices"

	"github.com/mistgate/mistgate/internal/agentcap"
)

// The address family of a relay's leg, the hop between the entry and the exit (relay.proto Relay.leg, migration 00161). People
// always reach the entry the way they did; only this hop may change its family. The kernel cannot DNAT a packet from one family
// into the other, so the entry carries an IPv6 leg of the direct way in userspace (agentcap.RelayForwardV6); the bridge needs no
// agent update, its site listens on both families.

// The owner's choice of the leg family (relay.proto Relay.leg) and the family it gives (Relay.active_leg).
const (
	RelayLegAuto = "auto"
	RelayLegIPv4 = "ipv4"
	RelayLegIPv6 = "ipv6"

	RelayFamily4 = "4"
	RelayFamily6 = "6"
)

// ValidRelayLeg says whether s is one of the owner's words for the leg family; "" is allowed and means "auto".
func ValidRelayLeg(s string) bool {
	return s == "" || s == RelayLegAuto || s == RelayLegIPv4 || s == RelayLegIPv6
}

// ActiveFamily is the family of the relay's leg: "6" when the owner pinned IPv6, else "4". "auto" is IPv4 until the panel can
// move a leg by itself; the active_leg column is written with the same value for whoever reads the table.
func (r Relay) ActiveFamily() string {
	if r.Leg == RelayLegIPv6 {
		return RelayFamily6
	}
	return RelayFamily4
}

// NeedsForwarderV6 says the entry's agent must carry the leg in userspace (agentcap.RelayForwardV6): an IPv6 leg that may stand
// in the direct way. Only a TCP relay pinned to the bridge never does.
func (r Relay) NeedsForwarderV6() bool {
	return r.ActiveFamily() == RelayFamily6 && (r.Mode != RelayModeReverse || r.Network != "tcp")
}

// LegAgentOld says the entry's agent cannot carry this relay's leg.
func (l RelayLink) LegAgentOld() bool {
	return l.NeedsForwarderV6() && !slices.Contains(l.ViaNodeCaps, agentcap.RelayForwardV6)
}

// BridgeShared says the relay may use the bridge of its pair of nodes. The bridge is one transport per pair, so these relays of
// one pair have one leg family (the access module refuses a change that would mix them).
func (r Relay) BridgeShared() bool { return r.Network == "tcp" && r.Mode != RelayModeDNAT }

// NodeAddrs is what the panel knows of a node's addresses for a relay leg: its own address (a name or an IPv4 literal), its IPv6
// entry (nodes.ipv6_entry, "" = off) and the doctor's view of its IPv6 uplink.
type NodeAddrs struct {
	Address, IPv6Entry string
	IPv6               IPv6Doctor
}

// Addrs is the node's addresses for a relay leg.
func (n AccessNode) Addrs() NodeAddrs {
	return NodeAddrs{Address: n.Address, IPv6Entry: n.IPv6Entry, IPv6: n.IPv6}
}

// Addrs is the node's addresses for a relay leg, with its doctor's IPv6 facts from doctors (Store.IPv6Doctors; nil is enough
// for an IPv4 leg).
func (n NodeRow) Addrs(doctors map[string]IPv6Doctor) NodeAddrs {
	return NodeAddrs{Address: n.Address, IPv6Entry: n.IPv6Entry, IPv6: doctors[n.ID]}
}

// LegHost is the node's address on a leg of this family: its own address for IPv4; for IPv6 its IPv6 entry when it is on (it
// passed a check from outside), else the first stable address the doctor names for its uplink. ok is false when the node has no
// such address: the caller must not invent one, and the leg check fails with no_ipv6_address.
func (a NodeAddrs) LegHost(family string) (host string, ok bool) {
	if family != RelayFamily6 {
		return a.Address, a.Address != ""
	}
	if v6, good := UsableIPv6(a.IPv6Entry); good {
		return v6, true
	}
	v6 := a.IPv6.FirstAddr()
	return v6, v6 != ""
}

// ForExit is ForInbound at the exit's address on the relay's leg. When the exit has no address of that family the view keeps no
// evidence of a target, the key is "" and ok is false: the relay cannot be used until the exit has one.
func (l RelayLink) ForExit(in FleetInboundRow, exit NodeAddrs, listen uint16) (view RelayLink, key string, ok bool) {
	host, ok := exit.LegHost(l.ActiveFamily())
	if !ok {
		return l.ForTarget("", ""), "", false
	}
	view, key = l.ForInbound(in, host, listen)
	return view, key, true
}
