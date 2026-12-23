//go:build !js

package mcp

import (
	"strings"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// The relay views. The raw Relay carries the address the exit was resolved to (to_ip) and RelayCheck the "address:port" a
// check was made for (to): neither is copied, and a node's own error text (last_error) is cut to its code, the word before
// the first colon, because the detail after it may name an address.

type relayStageV struct {
	Status      string  `json:"status,omitempty"` // ok, fail, skipped; empty: did not run
	Code        string  `json:"code,omitempty"`
	Sender      string  `json:"sender,omitempty"` // the node that sent the probe, or "panel"
	Verdict     string  `json:"verdict,omitempty"`
	Sent        uint32  `json:"sent,omitempty"`
	Got         uint32  `json:"got,omitempty"`
	AtUnix      int64   `json:"at_unix,omitempty"`
	MB          uint32  `json:"mb,omitempty"`
	MbitS       float64 `json:"mbit_s,omitempty"`
	Bytes       uint64  `json:"bytes,omitempty"`
	ConnectMS   uint32  `json:"connect_ms,omitempty"`
	FirstByteMS uint32  `json:"first_byte_ms,omitempty"`
	DurationMS  uint32  `json:"duration_ms,omitempty"`
	Family      string  `json:"family,omitempty"` // "4" or "6": the address family the stage ran over
}

type relayCheckV struct {
	AtUnix       int64        `json:"at_unix"`
	Network      string       `json:"network"`
	Port         uint32       `json:"port"`
	OK           bool         `json:"ok"`
	Stage        string       `json:"failed_stage,omitempty"` // leg or path
	Verified     bool         `json:"verified"`               // both stages ran and passed: it works from outside
	Leg          *relayStageV `json:"leg,omitempty"`
	Path         *relayStageV `json:"path,omitempty"`
	ReverseReach *relayStageV `json:"reverse_reach,omitempty"`
	ReverseSpeed *relayStageV `json:"reverse_speed,omitempty"`
	Bridge       *relayStageV `json:"bridge,omitempty"`
}

type relayBridgeV struct {
	Connected bool   `json:"connected"`
	Conns     uint32 `json:"conns"`
	RTTMS     uint32 `json:"rtt_ms,omitempty"`
	SinceUnix int64  `json:"since_unix,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
	// How full the bridge is: the people it carries now, the connections the exit holds (2 or 4), what that pool carries at most,
	// and whether it is at 80 % of that. A hint for the screen, never an alert.
	Clients  uint32 `json:"clients"`
	Pool     uint32 `json:"pool,omitempty"`
	Capacity uint32 `json:"capacity,omitempty"`
	NearFull bool   `json:"near_full,omitempty"`
}

type relayV struct {
	ID             string        `json:"id"`
	EntryNodeID    string        `json:"entry_node_id"`
	EntryNode      string        `json:"entry_node"`
	ExitNodeID     string        `json:"exit_node_id"`
	ExitNode       string        `json:"exit_node"`
	InboundID      string        `json:"inbound_id"`
	ProfileID      string        `json:"profile_id"`
	Profile        string        `json:"profile"`
	Protocol       string        `json:"protocol"`
	AwgVersion     string        `json:"awg_version,omitempty"` // of an "awg" profile: "3.1", "2.0", or "wg" for plain WireGuard
	Network        string        `json:"network"`
	Port           uint32        `json:"port"`      // on the entry
	ExitPort       uint32        `json:"exit_port"` // of the server on the exit
	Enabled        bool          `json:"enabled"`
	State          string        `json:"state"` // what the entry's agent reported: pending, active, failed
	LastErrorCode  string        `json:"last_error_code,omitempty"`
	ExitLive       bool          `json:"exit_live"`       // the exit's server is usable now
	AgentSupported bool          `json:"agent_supported"` // the entry's agent can take the forward
	Mode           string        `json:"mode"`
	ActiveMode     string        `json:"active_mode"`
	ModeReason     string        `json:"mode_reason,omitempty"`
	Leg            string        `json:"leg"`        // auto, ipv4 or ipv6: the owner's choice of the hop between the nodes
	ActiveLeg      string        `json:"active_leg"` // "4" or "6": the family in use now
	LegReturn      bool          `json:"leg_return"` // the owner lets the panel move an "auto" relay back to IPv4
	IPv6LegOK      bool          `json:"ipv6_leg_supported"`
	ReverseBlocked string        `json:"reverse_blocked,omitempty"`
	Bridge         *relayBridgeV `json:"bridge,omitempty"`
	CreatedUnix    int64         `json:"created_unix"`
	AppliedUnix    int64         `json:"applied_unix,omitempty"`
	Check          *relayCheckV  `json:"last_check,omitempty"`
	// OtherLeg is the last probe of the leg over the family not in use (relay_check other_leg=true); absent when there is none or
	// the exit's address or port changed since. OtherReverseReach is the reverse reach over it, for a relay that can use the bridge.
	OtherLeg          *relayStageV `json:"other_leg,omitempty"`
	OtherReverseReach *relayStageV `json:"other_reverse_reach,omitempty"`
}

func relayStageView(s *adminv1.RelayStage) *relayStageV {
	if s == nil || s.GetStatus() == "" {
		return nil
	}
	return &relayStageV{Status: clean(s.GetStatus(), 12), Code: clean(s.GetCode(), 40), Sender: nm(s.GetSenderName()),
		Verdict: clean(s.GetVerdict(), 12), Sent: s.GetSent(), Got: s.GetGot(), AtUnix: s.GetAtUnix(), MB: s.GetMb(), MbitS: s.GetMbitS(),
		Bytes: s.GetBytes(), ConnectMS: s.GetConnectMs(), FirstByteMS: s.GetFirstByteMs(), DurationMS: s.GetDurationMs(),
		Family: clean(s.GetFamily(), 1)}
}

func relayView(r *adminv1.Relay) relayV {
	v := relayV{
		ID: clean(r.GetId(), 80), EntryNodeID: clean(r.GetViaNodeId(), 80), EntryNode: nm(r.GetViaNodeName()),
		ExitNodeID: clean(r.GetExitNodeId(), 80), ExitNode: nm(r.GetExitNodeName()), InboundID: clean(r.GetInboundId(), 80),
		ProfileID: clean(r.GetProfileId(), 80), Profile: nm(r.GetProfileName()), Protocol: clean(r.GetProtocol(), 40), AwgVersion: clean(r.GetAwgVersion(), 20),
		Network: clean(r.GetNetwork(), 8), Port: r.GetPort(), ExitPort: r.GetExitPort(), Enabled: r.GetEnabled(),
		State:         enumName("INBOUND_STATE_", r.GetState().String()),
		ExitLive:      r.GetExitLive(),
		LastErrorCode: errorCode(r.GetLastError()), AgentSupported: r.GetAgentSupported(),
		CreatedUnix: r.GetCreatedUnix(), AppliedUnix: r.GetAppliedUnix(), Mode: clean(r.GetMode(), 12),
		ActiveMode: clean(r.GetActiveMode(), 12), ModeReason: clean(r.GetModeReason(), 32), ReverseBlocked: clean(r.GetReverseBlocked(), 32),
		Leg: clean(r.GetLeg(), 8), ActiveLeg: clean(r.GetActiveLeg(), 4), LegReturn: r.GetLegReturn(), IPv6LegOK: r.GetIpv6LegSupported(),
		OtherLeg: relayStageView(r.GetOtherLeg()), OtherReverseReach: relayStageView(r.GetOtherReverseReach()),
	}
	if b := r.GetBridge(); b != nil {
		v.Bridge = &relayBridgeV{Connected: b.GetConnected(), Conns: b.GetConns(), RTTMS: b.GetRttMs(), SinceUnix: b.GetSinceUnix(), ErrorCode: errorCode(b.GetError()),
			Clients: b.GetClients(), Pool: b.GetPool(), Capacity: b.GetCapacity(), NearFull: b.GetNearFull()}
	}
	if c := r.GetCheck(); c != nil && (c.GetAtUnix() != 0 || c.GetBridge() != nil) {
		v.Check = &relayCheckV{AtUnix: c.GetAtUnix(), Network: clean(c.GetNetwork(), 8), Port: c.GetPort(), OK: c.GetOk(),
			Stage: clean(c.GetStage(), 8), Verified: c.GetVerified(), Leg: relayStageView(c.GetLeg()), Path: relayStageView(c.GetPath()),
			ReverseReach: relayStageView(c.GetReverseReach()), ReverseSpeed: relayStageView(c.GetReverseSpeed()), Bridge: relayStageView(c.GetBridge())}
	}
	return v
}

// errorCode is the word an agent's error text starts with ("refused: dial 203.0.113.9" -> "refused").
func errorCode(s string) string {
	head, _, _ := strings.Cut(s, ":")
	return clean(head, 40)
}

// RelaysV is the relays_list result.
type RelaysV struct {
	Relays     []relayV `json:"relays"`
	Offset     int      `json:"offset"`
	Limit      int      `json:"limit"`
	Total      int      `json:"total"`
	NextOffset int      `json:"next_offset,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
}

func (v *RelaysV) shrink() bool {
	if cut(&v.Relays) {
		v.Truncated = true
		v.NextOffset = v.Offset + len(v.Relays)
		return true
	}
	return false
}

func relaysView(r *adminv1.ListRelaysResponse, offset, limit int) *RelaysV {
	all := make([]relayV, 0, len(r.GetRelays()))
	for _, x := range r.GetRelays() {
		if x != nil {
			all = append(all, relayView(x))
		}
	}
	total := len(all)
	offset = min(offset, total)
	end := offset + min(limit, total-offset)
	truncated := end < total
	var nextOffset int
	if truncated {
		nextOffset = end
	}
	return &RelaysV{Relays: all[offset:end], Offset: offset, Limit: limit, Total: total,
		NextOffset: nextOffset, Truncated: truncated}
}

type relayCountryV struct {
	Verdict string   `json:"verdict"` // ok, partial, blocked, listed or no_data
	Dark    []string `json:"dark_networks,omitempty"`
	AtUnix  int64    `json:"at_unix,omitempty"`
}

type relayReachV struct {
	Verdict string `json:"verdict"` // reach, partial, blocked or no_data
	Source  string `json:"source,omitempty"`
	AtUnix  int64  `json:"at_unix,omitempty"`
}

type relayCandidateV struct {
	InboundID   string         `json:"inbound_id"`
	ExitNodeID  string         `json:"exit_node_id"`
	ExitNode    string         `json:"exit_node"`
	ProfileID   string         `json:"profile_id"`
	Profile     string         `json:"profile"`
	Protocol    string         `json:"protocol"`
	AwgVersion  string         `json:"awg_version,omitempty"` // of an "awg" profile: "3.1", "2.0", or "wg" for plain WireGuard
	Network     string         `json:"network"`
	ExitPort    uint32         `json:"exit_port"`
	Unsupported string         `json:"unsupported,omitempty"` // empty: it can be relayed
	Hop         bool           `json:"hop,omitempty"`         // the server has a hop range; a relay passes one port
	RelayID     string         `json:"relay_id,omitempty"`    // this entry already relays it
	Country     *relayCountryV `json:"exit_country_check,omitempty"`
	Reach       *relayReachV   `json:"entry_reaches_exit,omitempty"`
	ExitReaches *relayReachV   `json:"exit_reaches_entry,omitempty"`
	// ReverseBlocked is why a reverse relay of this server through this entry is not possible (udp, entry_agent_old,
	// exit_agent_old); empty when it is. It beats exit_reaches_entry: a UDP server can show "reach" and still has no bridge.
	ReverseBlocked string `json:"reverse_blocked,omitempty"`
	// LegV4 and LegV6 are what this entry's relay of the server knows of the leg over each family (reach, partial, blocked, or
	// no_address for an exit with no IPv6 address): from its last check and its other_leg probe. Absent for a server this entry
	// does not relay yet, or when nothing is known.
	LegV4 *relayReachV `json:"leg_v4,omitempty"`
	LegV6 *relayReachV `json:"leg_v6,omitempty"`
}

// RelayCandidatesV is the relay_candidates result.
type RelayCandidatesV struct {
	EntryNodeID    string            `json:"entry_node_id"`
	EntryNode      string            `json:"entry_node"`
	AgentSupported bool              `json:"agent_supported"`
	EntryCountry   *relayCountryV    `json:"entry_country_check,omitempty"`
	Candidates     []relayCandidateV `json:"candidates"`
	Truncated      bool              `json:"truncated,omitempty"`
}

func (v *RelayCandidatesV) shrink() bool {
	if cut(&v.Candidates) {
		v.Truncated = true
		return true
	}
	return false
}

func relayCountryView(c *adminv1.RelayCountryHint) *relayCountryV {
	if c == nil {
		return nil
	}
	v := &relayCountryV{Verdict: clean(c.GetVerdict(), 12), AtUnix: c.GetAtUnix()}
	for i, d := range c.GetDark() {
		if i == 8 {
			break
		}
		v.Dark = append(v.Dark, nm(d))
	}
	return v
}

func relayCandidatesView(entryID, entryName string, r *adminv1.ListRelayCandidatesResponse) *RelayCandidatesV {
	v := &RelayCandidatesV{EntryNodeID: entryID, EntryNode: nm(entryName), AgentSupported: r.GetAgentSupported(),
		EntryCountry: relayCountryView(r.GetEntryCountry()), Candidates: []relayCandidateV{}}
	for _, c := range r.GetCandidates() {
		if c == nil {
			continue
		}
		row := relayCandidateV{
			InboundID: clean(c.GetInboundId(), 80), ExitNodeID: clean(c.GetNodeId(), 80), ExitNode: nm(c.GetNodeName()),
			ProfileID: clean(c.GetProfileId(), 80), Profile: nm(c.GetProfileName()), Protocol: clean(c.GetProtocol(), 40), AwgVersion: clean(c.GetAwgVersion(), 20),
			Network: clean(c.GetNetwork(), 8), ExitPort: c.GetPort(), Unsupported: clean(c.GetUnsupported(), 24), Hop: c.GetHop(),
			RelayID: clean(c.GetRelayId(), 80), Country: relayCountryView(c.GetCountry()), ReverseBlocked: clean(c.GetReverseBlocked(), 24),
		}
		if x := c.GetReach(); x != nil {
			row.Reach = &relayReachV{Verdict: clean(x.GetVerdict(), 12), Source: clean(x.GetSource(), 20), AtUnix: x.GetAtUnix()}
		}
		if x := c.GetExitReachesEntry(); x != nil {
			row.ExitReaches = &relayReachV{Verdict: clean(x.GetVerdict(), 12), Source: clean(x.GetSource(), 20), AtUnix: x.GetAtUnix()}
		}
		if x := c.GetLegV4(); x != nil {
			row.LegV4 = &relayReachV{Verdict: clean(x.GetVerdict(), 12), Source: clean(x.GetSource(), 20), AtUnix: x.GetAtUnix()}
		}
		if x := c.GetLegV6(); x != nil {
			row.LegV6 = &relayReachV{Verdict: clean(x.GetVerdict(), 12), Source: clean(x.GetSource(), 20), AtUnix: x.GetAtUnix()}
		}
		v.Candidates = append(v.Candidates, row)
	}
	return v
}
