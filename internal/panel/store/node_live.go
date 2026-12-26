package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// InboundFailingAfter is how long an inbound may be not running, by the node's statistics, before the panel says so, and how
// long it must run again before the panel forgets it.
const InboundFailingAfter = time.Minute

// InboundFailing is an inbound the node's statistics reported as failed not long ago: the "failing" list of live_json.
type InboundFailing struct {
	ID     string `json:"id"`
	Since  int64  `json:"since"`            // panel time it was first seen failed
	Up     int64  `json:"up,omitempty"`     // panel time it has been running again since; 0 = it is not running
	Detail string `json:"detail,omitempty"` // why it is not running
}

// Down says the inbound has not been running for long enough to be told about.
func (f InboundFailing) Down(now time.Time) bool {
	return f.Up == 0 && now.Unix()-f.Since >= int64(InboundFailingAfter/time.Second)
}

// NodeLiveRow is one node and its live projection, if it has one.
type NodeLiveRow struct {
	NodeID     string
	State      string
	LastSeenAt time.Time
	AgentCaps  []string
	Exists     bool
	Session    int64
	Drift      bool
	SampleAt   int64
	RxBps      int64
	TxBps      int64
	CPUPct     int64
	UsersJSON  string
	LiveJSON   string
	Connected  bool
	// Failing is read without view; with view it is in LiveJSON.
	Failing []InboundFailing
	// Resolver is the node's latest resolver report, read with view only. It outlives the link.
	Resolver NodeResolverReport
}

// FleetLive is one sanitized projection built from a StatsBatch and its resolved credentials.
type FleetLive struct {
	Apply     bool
	Drift     bool
	SampleAt  int64
	RxBps     uint64
	TxBps     uint64
	CPUPct    int64
	UsersJSON string
	// DevicesJSON is UsersJSON per device: device id -> the start of its newest session.
	DevicesJSON string
	LiveJSON    string
}

// NodeLive lists node live projections. An empty nodeID lists every node; view includes live_json and the resolver report
// (joined here, so that a list of cards costs no read of its own for it).
func (s *Store) NodeLive(ctx context.Context, now time.Time, nodeID string, view bool) ([]NodeLiveRow, error) {
	columns := `n.id AS node_id, n.state AS node_state, n.last_seen_at AS last_seen_at,
		n.liveness_timeout_s AS liveness_timeout_s, n.agent_caps AS agent_caps,
		l.node_id AS live_node_id, l.session AS session, l.drift AS drift, l.sample_at AS sample_at,
		l.rx_bps AS rx_bps, l.tx_bps AS tx_bps, l.cpu_pct AS cpu_pct, l.users AS users`
	from := `node AS n LEFT JOIN node_live AS l ON l.node_id = n.id`
	if view {
		columns += `, l.live_json AS live_json, r.report_json AS resolver_json, r.reported_at AS resolver_at,
			r.state_since AS resolver_since`
		from += ` LEFT JOIN node_resolver AS r ON r.node_id = n.id`
	} else {
		// live_json is up to 1.5 MB and this runs for every subscription: it is parsed only when it has the list
		columns += `, CASE WHEN instr(l.live_json, '"failing":') > 0 THEN json_extract(l.live_json, '$.failing') END AS failing`
	}
	results, err := s.read(ctx, Stmt{Query: `SELECT ` + columns + `
		FROM ` + from + `
		WHERE (? = '' OR n.id = ?) ORDER BY n.id`, Args: []any{nodeID, nodeID}, Returning: true})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, errors.New("store: unexpected NodeLive read result count")
	}

	rows := make([]NodeLiveRow, 0, len(results[0].Rows))
	nowUnix := unix(now)
	for _, values := range results[0].Rows {
		var row NodeLiveRow
		var seenAt, timeout int64
		var caps sql.NullString
		var liveNodeID sql.NullString
		var session, drift, sampleAt, rx, tx, cpu sql.NullInt64
		var users sql.NullString
		var liveJSON, report, failing sql.NullString
		var reportedAt, stateSince sql.NullInt64
		dest := []any{&row.NodeID, &row.State, &seenAt, &timeout, &caps, &liveNodeID, &session, &drift, &sampleAt, &rx, &tx, &cpu, &users}
		if view {
			dest = append(dest, &liveJSON, &report, &reportedAt, &stateSince)
		} else {
			dest = append(dest, &failing)
		}
		if err := batchRow(values).Scan(dest...); err != nil {
			return nil, err
		}
		if seenAt > 0 {
			row.LastSeenAt = fromUnix(seenAt)
		}
		row.AgentCaps = strings.Fields(caps.String)
		row.Exists = liveNodeID.Valid
		row.Session = session.Int64
		row.Drift = drift.Int64 != 0
		row.SampleAt = sampleAt.Int64
		row.RxBps = rx.Int64
		row.TxBps = tx.Int64
		row.CPUPct = cpu.Int64
		row.UsersJSON = users.String
		row.LiveJSON = liveJSON.String
		if failing.Valid {
			_ = json.Unmarshal([]byte(failing.String), &row.Failing)
		}
		if report.Valid {
			row.Resolver = NodeResolverReport{JSON: report.String, ReportedAt: fromUnix(reportedAt.Int64), StateSince: fromUnix(stateSince.Int64)}
		}
		row.Connected = row.Exists && row.State == "active" && seenAt >= nowUnix-int64(timeout)
		rows = append(rows, row)
	}
	return rows, nil
}

// OnlineDevices lists the devices that have a session on a connected node as (device id, node id) pairs, in node order. It
// reads node_live.devices only, not the live_json of the view.
func (s *Store) OnlineDevices(ctx context.Context, now time.Time) ([][2]string, error) {
	results, err := s.read(ctx, Stmt{Query: `SELECT j.key AS device_id, l.node_id AS node_id
		FROM node AS n JOIN node_live AS l ON l.node_id = n.id, json_each(l.devices) AS j
		WHERE n.state = 'active' AND n.last_seen_at >= ? - n.liveness_timeout_s ORDER BY n.id, j.key`,
		Args: []any{unix(now)}, Returning: true})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, errors.New("store: unexpected OnlineDevices read result count")
	}
	out := make([][2]string, 0, len(results[0].Rows))
	for _, values := range results[0].Rows {
		var device, node string
		if err := batchRow(values).Scan(&device, &node); err != nil {
			return nil, err
		}
		out = append(out, [2]string{device, node})
	}
	return out, nil
}

func nodeSessionValue(session uint64) (int64, error) {
	if session >= 1<<53 {
		return 0, errors.New("store: session id exceeds the D1 safe integer range")
	}
	return int64(session), nil
}

func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
