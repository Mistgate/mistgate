package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
)

// SettingSilentPorts is the setting that carries the silent-port detector's result from the evaluator (jobs on the edge) to the
// readers (admin): one JSON row for the whole fleet, written only when it changes (health.node_summary is carried the same way).
const SettingSilentPorts = "health.silent_ports"

// SilentMaxFindings is how many findings the setting holds; over it the quietest states go first (not_judged, then suspect).
const SilentMaxFindings = 2000

// SilentEvidence is one stored check or report that speaks for or against a finding. No address is in it.
type SilentEvidence struct {
	Source  string `json:"source"`          // panel_check | port_check | tcp_check | path_probe | own_probe | client_report | country_check
	Verdict string `json:"verdict"`         // open | closed | other; client_report: no_answer | tcp_blocked | handshake_failed | ok
	By      string `json:"by,omitempty"`    // the sending node or probe name
	At      int64  `json:"at,omitempty"`    // unix seconds
	Count   uint32 `json:"count,omitempty"` // reports behind it
}

// SilentFinding is one server (or the whole address of a node) the detector found quiet. Only states other than "ok" are kept.
// No node address, IPv6 entry or client address is in it.
type SilentFinding struct {
	InboundID    string           `json:"inbound,omitempty"` // "" = the node's whole address
	Profile      string           `json:"profile,omitempty"`
	Protocol     string           `json:"protocol,omitempty"`
	Network      string           `json:"network,omitempty"` // tcp | udp
	Port         uint16           `json:"port,omitempty"`
	State        string           `json:"state"`              // not_judged | suspect | silent
	Reason       string           `json:"reason,omitempty"`   // agent_old, agent_reconnected, stats_gap, warming_up, few_devices, few_moved, ...
	Variant      string           `json:"variant,omitempty"`  // nothing_arrives | handshakes_fail | ""
	Confirm      string           `json:"confirm,omitempty"`  // confirmed | refuted | ""
	Since        int64            `json:"since,omitempty"`    // the hour the server went quiet
	Baseline     uint32           `json:"baseline,omitempty"` // devices that used the server before
	Moved        uint32           `json:"moved,omitempty"`    // of them, served by something else now
	MovedPeople  uint32           `json:"moved_people,omitempty"`
	Stayed       uint32           `json:"stayed,omitempty"` // of them, still served by this server
	Evidence     []SilentEvidence `json:"evidence,omitempty"`
	Ports        []uint16         `json:"ports,omitempty"`      // the whole-address finding: the silent ports
	IPv6Entry    bool             `json:"ipv6_entry,omitempty"` // the node has an IPv6 entry; the address itself is never stored
	IPv6Verdict  string           `json:"ipv6_verdict,omitempty"`
	RelayEntries []string         `json:"relay_entries,omitempty"` // names of the entry nodes of relays that exit here
}

// SilentPorts is the stored result: the findings by node id, the hour (h2) of the last full count and the time the evidence was
// last gathered.
type SilentPorts struct {
	Hour  int64                      `json:"hour"`
	At    int64                      `json:"at"`
	Nodes map[string][]SilentFinding `json:"nodes,omitempty"`
}

// SilentPorts reads the stored result; none stored yet is the zero value, not an error.
func (s *Store) SilentPorts(ctx context.Context) (SilentPorts, error) {
	v, err := s.Setting(ctx, SettingSilentPorts)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return SilentPorts{}, err
	}
	return ParseSilentPorts(v)
}

// ParseSilentPorts reads a stored result from the value of its setting ("" = none stored: the zero value). It is for a caller that
// got the value together with others in one read (SettingValues).
func ParseSilentPorts(raw string) (SilentPorts, error) {
	if raw == "" {
		return SilentPorts{}, nil
	}
	var out SilentPorts
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return SilentPorts{}, err
	}
	return out, nil
}

// EncodeSilentPorts is the value of the setting for a result, cut to SilentMaxFindings. The JSON of equal results is equal (map
// keys sort), so a caller that holds the value it read can tell that a result did not change and store nothing.
func EncodeSilentPorts(v SilentPorts) (string, error) {
	data, err := json.Marshal(capSilent(v))
	return string(data), err
}

// SetSilentPorts stores the result. An unchanged result writes nothing new (SetSettingIfChanged), though it still costs the call.
func (s *Store) SetSilentPorts(ctx context.Context, v SilentPorts) error {
	data, err := EncodeSilentPorts(v)
	if err != nil {
		return err
	}
	return s.SetSettingIfChanged(ctx, SettingSilentPorts, data)
}

// capSilent keeps the first SilentMaxFindings findings by state (silent, suspect, not_judged), then node id, then order.
func capSilent(v SilentPorts) SilentPorts {
	type item struct {
		node string
		f    SilentFinding
	}
	var all []item
	for node, fs := range v.Nodes {
		for _, f := range fs {
			all = append(all, item{node, f})
		}
	}
	if len(all) <= SilentMaxFindings {
		return v
	}
	rank := func(state string) int {
		switch state {
		case "silent":
			return 0
		case "suspect":
			return 1
		}
		return 2
	}
	sort.SliceStable(all, func(i, j int) bool {
		if ri, rj := rank(all[i].f.State), rank(all[j].f.State); ri != rj {
			return ri < rj
		}
		return all[i].node < all[j].node
	})
	v.Nodes = make(map[string][]SilentFinding)
	for _, it := range all[:SilentMaxFindings] {
		v.Nodes[it.node] = append(v.Nodes[it.node], it.f)
	}
	return v
}

// SilentDevice is one device on one server over the detector's window: the newest hour before h1 it was served in, the first hour
// before h1 it was served in (FirstBefore, 0 = never), in how many different hours before h1 it was served (Hours), and
// whether it was in h1 and in h2. Hours and FirstBefore are counted over the whole read window, with no cut at the server's since:
// LastBefore >= since already shows the device reached the server after its last change, hours on the old port are hours of the
// same server and tell how usual it is, and a cut would need a join with inbound on every row (two to three times the rows on D1).
// Direct is its own key on the server, the IPv6 path key included (the same server by another address), not a relay path key. "Served" is connects + online_s > 0 on a key row.
type SilentDevice struct {
	NodeID, InboundID, DeviceID, UserID string
	Direct                              bool
	LastBefore, FirstBefore, Hours      int64
	InH1, InH2                          bool
}

// SilentTries is the connection attempts one server saw over h1..h2 (hellos without the foreign ones and the panel's probe, plus
// stalls and initiations) and the panel probe's own handshakes. The other sums say how the attempts ended, each where its engine
// counts it (the detector picks by protocol): HsUnfinished (Hysteria2 and VLESS links/3: the node answered a hello and the
// handshake timed out), Foreign (hellos for another server name: scanners, whose unfinished handshakes are not a cut path),
// Connects (devices' accepted connections, not the probe's: AmneziaWG on the kernel backend shows its attempts only this way), Stalls (AmneziaWG rounds
// with no handshake), Initiations, Responses and Unmatched (AmneziaWG, userspace backend).
type SilentTries struct {
	NodeID, InboundID                 string
	Tries, Probe                      int64
	HsUnfinished, Foreign, Connects   int64
	Stalls                            int64
	Initiations, Responses, Unmatched int64
}

// SilentSamples is how many host-metric batches a node reported in h1 and in h2: the guard that statistics were flowing.
type SilentSamples struct {
	NodeID string
	H1, H2 int64
}

// SilentSince is the newest of an enabled server's creation, last change and its node's share change: nothing before it says
// anything about the server as it is now.
type SilentSince struct {
	NodeID, InboundID string
	Since             int64
}

// SilentInput is what one count reads, in one read batch.
type SilentInput struct {
	Devices []SilentDevice
	Tries   []SilentTries
	Samples []SilentSamples
	Since   []SilentSince
}

// SilentPortInput reads the detector's input: from is the first hour of the baseline, h1 and h2 the two closed hours of the window
// (unix seconds, hour starts). Every number is bound as an INTEGER because D1 hands numbers over as REAL.
func (s *Store) SilentPortInput(ctx context.Context, from, h1, h2 int64) (SilentInput, error) {
	var out SilentInput
	var r reads
	r.add(appendRows(&out.Devices, scanSilentDevice), `
		SELECT l.node_id AS node_id, l.inbound_id AS inbound_id, c.device_id AS device_id, c.user_id AS user_id, c.path IN ('', 'ipv6') AS direct,
		       MAX(CASE WHEN l.hour_start < CAST(? AS INTEGER) THEN l.hour_start ELSE 0 END) AS last_before,
		       COUNT(DISTINCT CASE WHEN l.hour_start < CAST(? AS INTEGER) THEN l.hour_start END) AS hours,
		       COALESCE(MIN(CASE WHEN l.hour_start < CAST(? AS INTEGER) THEN l.hour_start END), 0) AS first_before,
		       MAX(l.hour_start = CAST(? AS INTEGER)) AS in_h1, MAX(l.hour_start = CAST(? AS INTEGER)) AS in_h2
		FROM link_hour l JOIN device_credential c ON c.id = l.cred_id
		WHERE l.hour_start >= CAST(? AS INTEGER) AND l.hour_start <= CAST(? AS INTEGER) AND l.cred_id <> '' AND l.connects + l.online_s > 0
		GROUP BY l.node_id, l.inbound_id, c.device_id, c.path IN ('', 'ipv6')`, h1, h1, h1, h1, h2, from, h2)
	r.add(appendRows(&out.Tries, scanSilentTries), `
		SELECT node_id, inbound_id,
		       MAX(0, SUM(hellos) - SUM(hellos_foreign) - SUM(probe_handshakes)) + SUM(dev * stalls) + SUM(dev * initiations) AS tries,
		       SUM(probe_handshakes) AS probe,
		       SUM(hs_unfinished) AS hs_unfinished, SUM(hellos_foreign) AS foreign_hellos, SUM(dev * (cred_id <> '') * connects) AS connects,
		       SUM(dev * stalls) AS stalls, SUM(dev * initiations) AS initiations, SUM(dev * responses) AS responses,
		       SUM(dev * responses_unmatched) AS unmatched
		FROM (SELECT *, cred_id NOT IN (SELECT cred_id FROM health_probe_cred) AS dev FROM link_hour
		      WHERE hour_start >= CAST(? AS INTEGER) AND hour_start <= CAST(? AS INTEGER)) GROUP BY node_id, inbound_id`, h1, h2)
	r.add(appendRows(&out.Samples, scanSilentSamples), `
		SELECT node_id,
		       SUM(CASE WHEN hour_start = CAST(? AS INTEGER) THEN samples ELSE 0 END) AS s1,
		       SUM(CASE WHEN hour_start = CAST(? AS INTEGER) THEN samples ELSE 0 END) AS s2
		FROM node_host_hour WHERE hour_start IN (CAST(? AS INTEGER), CAST(? AS INTEGER)) GROUP BY node_id`, h1, h2, h1, h2)
	r.add(appendRows(&out.Since, scanSilentSince), `
		SELECT i.node_id AS node_id, i.id AS inbound_id, MAX(i.created_at, i.updated_at, n.share_changed_at) AS since
		FROM inbound i JOIN node n ON n.id = i.node_id WHERE i.enabled = 1 AND n.state = 'active'`)
	if err := r.run(ctx, s); err != nil {
		return SilentInput{}, err
	}
	return out, nil
}

func scanSilentDevice(r rowScanner) (SilentDevice, error) {
	var d SilentDevice
	err := r.Scan(&d.NodeID, &d.InboundID, &d.DeviceID, &d.UserID, &d.Direct, &d.LastBefore, &d.Hours, &d.FirstBefore, &d.InH1, &d.InH2)
	return d, err
}

func scanSilentTries(r rowScanner) (SilentTries, error) {
	var t SilentTries
	err := r.Scan(&t.NodeID, &t.InboundID, &t.Tries, &t.Probe, &t.HsUnfinished, &t.Foreign, &t.Connects, &t.Stalls, &t.Initiations, &t.Responses, &t.Unmatched)
	return t, err
}

func scanSilentSamples(r rowScanner) (SilentSamples, error) {
	var x SilentSamples
	err := r.Scan(&x.NodeID, &x.H1, &x.H2)
	return x, err
}

func scanSilentSince(r rowScanner) (SilentSince, error) {
	var x SilentSince
	err := r.Scan(&x.NodeID, &x.InboundID, &x.Since)
	return x, err
}
