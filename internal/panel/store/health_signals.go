package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// HealthUserSignal holds the stored activity timestamps used by user alerts.
type HealthUserSignal struct {
	ID, Name, Status                   string
	LastTrafficAt, SubscriptionFetchAt time.Time
	AccessEndedAt                      time.Time // expiry time, or the last traffic time for a quota limit
}

// HealthAWGSignal holds the live device data used by never_connected and stale_key.
type HealthAWGSignal struct {
	DeviceID, UserID, UserName, Status string
	CreatedAt, LastHandshakeAt         time.Time
	ConfigEpoch, CriticalEpoch         int64
	WireGuard                          bool // a key of a plain WireGuard profile
}

// HealthNodeHourSignal is one peak_users value for the current hour or the same hour on a prior day.
type HealthNodeHourSignal struct {
	NodeID, Protocol string
	Hour             int64
	PeakUsers        uint64
}

// HealthTorrentSignal is the torrent_attempt events of one user on one node in the last 24 hours: how many, when the
// last was, what the last one matched (Evidence, "" from an older agent) and the distinct destination ports seen.
type HealthTorrentSignal struct {
	UserID, NodeID string
	Count          int
	LastAt         time.Time
	Evidence       string
	DstPorts       []string
}

// HealthDeviceLimitSignal is the device_limit_reached events of one user in the last 24 hours that turned an app away
// (params refused = 1): how many, when the last was, and the count and limit it saw.
type HealthDeviceLimitSignal struct {
	UserID      string
	Count       int
	LastAt      time.Time
	Used, Limit int
}

// HealthNodeFlapSignal is how often a node lost its link (node_blip) or got a new agent process soon after the last connect
// (agent_restarted) in the last hour.
type HealthNodeFlapSignal struct {
	NodeID string
	Count  int
}

// HealthCrashSignal is how many crash restarts (agent_started with params crash = 1) a node's agent made in the last
// 30 minutes, and when the last was.
type HealthCrashSignal struct {
	NodeID string
	Count  int
	LastAt time.Time
}

// HealthSignalBatch contains the stored inputs for user and fleet impact alerts.
type HealthSignalBatch struct {
	Users      []HealthUserSignal
	AWGDevices []HealthAWGSignal
	NodeHours  []HealthNodeHourSignal
	Torrents   []HealthTorrentSignal
	// DeviceLimits are the people refused at their device limit; the sightings TRACK writes are history only and are not here.
	DeviceLimits []HealthDeviceLimitSignal
	NodeFlaps    []HealthNodeFlapSignal
	CrashLoops   []HealthCrashSignal
	// RelayLinks are the enabled relays with their latest client-eye result; read here so the evaluator costs no extra D1 call.
	RelayLinks []RelayLink
}

func scanHealthUserSignal(r rowScanner) (HealthUserSignal, error) {
	var signal HealthUserSignal
	var trafficAt, fetchAt, endedAt int64
	err := r.Scan(&signal.ID, &signal.Name, &signal.Status, &trafficAt, &fetchAt, &endedAt)
	if err != nil {
		return HealthUserSignal{}, err
	}
	signal.LastTrafficAt = fleetTime(trafficAt)
	signal.SubscriptionFetchAt = fleetTime(fetchAt)
	signal.AccessEndedAt = fleetTime(endedAt)
	return signal, nil
}

func scanHealthAWGSignal(r rowScanner) (HealthAWGSignal, error) {
	var signal HealthAWGSignal
	var createdAt, handshakeAt int64
	err := r.Scan(&signal.DeviceID, &signal.UserID, &signal.UserName, &signal.Status,
		&createdAt, &handshakeAt, &signal.ConfigEpoch, &signal.CriticalEpoch, &signal.WireGuard)
	if err != nil {
		return HealthAWGSignal{}, err
	}
	signal.CreatedAt = fleetTime(createdAt)
	signal.LastHandshakeAt = fleetTime(handshakeAt)
	return signal, nil
}

func scanHealthNodeHour(r rowScanner) (HealthNodeHourSignal, error) {
	var signal HealthNodeHourSignal
	var peak int64
	err := r.Scan(&signal.NodeID, &signal.Protocol, &signal.Hour, &peak)
	if err != nil {
		return HealthNodeHourSignal{}, err
	}
	if peak < 0 {
		return HealthNodeHourSignal{}, errors.New("store: negative health node-hour peak")
	}
	signal.PeakUsers = uint64(peak)
	return signal, nil
}

func scanHealthTorrent(r rowScanner) (HealthTorrentSignal, error) {
	var signal HealthTorrentSignal
	var lastAt int64
	var ports string
	err := r.Scan(&signal.UserID, &signal.NodeID, &signal.Count, &lastAt, &signal.Evidence, &ports)
	if err != nil {
		return HealthTorrentSignal{}, err
	}
	signal.LastAt = fleetTime(lastAt)
	if ports != "" {
		signal.DstPorts = strings.Split(ports, ",")
	}
	return signal, nil
}

// healthTorrentSQL reads the last day of torrent_attempt events, one row per user and node. It is served by
// event_retention (severity, ts): the guard writes warnings, so only the last day of severity 2 and 3 is read, not the
// whole table (TestHealthSignalsTorrentQueryUsesTheSeverityTimeIndex holds the plan). The user and evidence are in
// params_json (the event's user_id column stays empty for the guard); events without a user or non-empty evidence are
// skipped so an older agent cannot name a person. With a single max(), SQLite takes the bare evidence column from the
// row that holds the maximum: the last attempt.
const healthTorrentSQL = `
	SELECT json_extract(params_json, '$.user_id') AS user_id, node_id AS node_id, count(*) AS attempts, max(ts) AS last_at,
	       coalesce(json_extract(params_json, '$.evidence'), '') AS evidence,
	       coalesce(group_concat(DISTINCT json_extract(params_json, '$.dst_port')), '') AS dst_ports
	FROM event
	WHERE severity IN (2, 3) AND ts >= ? AND code = 'torrent_attempt' AND node_id IS NOT NULL
	  AND coalesce(json_extract(params_json, '$.user_id'), '') <> ''
	  AND coalesce(json_extract(params_json, '$.evidence'), '') <> ''
	GROUP BY 1, 2`

func scanHealthNodeFlap(r rowScanner) (HealthNodeFlapSignal, error) {
	var signal HealthNodeFlapSignal
	err := r.Scan(&signal.NodeID, &signal.Count)
	return signal, err
}

// healthNodeFlapSQL counts the last hour's node_blip and agent_restarted events per node. It is served by event_retention
// (severity, ts): both codes are severity 1 or 2 (TestHealthSignalsNodeFlapQueryUsesTheSeverityTimeIndex holds the plan).
const healthNodeFlapSQL = `
	SELECT node_id AS node_id, count(*) AS events
	FROM event
	WHERE severity IN (1, 2) AND ts >= ? AND code IN ('node_blip', 'agent_restarted') AND node_id IS NOT NULL
	GROUP BY 1`

func scanHealthCrash(r rowScanner) (HealthCrashSignal, error) {
	var signal HealthCrashSignal
	var last int64
	if err := r.Scan(&signal.NodeID, &signal.Count, &last); err != nil {
		return HealthCrashSignal{}, err
	}
	signal.LastAt = fleetTime(last)
	return signal, nil
}

// healthCrashSQL counts the last 30 minutes' agent_started events that say the previous run crashed, per node. agent_started is
// severity 1, so the (severity, ts) index of event_retention serves it like the flap query.
const healthCrashSQL = `
	SELECT node_id AS node_id, count(*) AS crashes, max(ts) AS last_at
	FROM event
	WHERE severity IN (1, 2) AND ts >= ? AND code = 'agent_started' AND node_id IS NOT NULL
		AND json_extract(params_json, '$.crash') = '1'
	GROUP BY 1`

func scanHealthDeviceLimit(r rowScanner) (HealthDeviceLimitSignal, error) {
	var signal HealthDeviceLimitSignal
	var lastAt int64
	if err := r.Scan(&signal.UserID, &signal.Count, &lastAt, &signal.Used, &signal.Limit); err != nil {
		return HealthDeviceLimitSignal{}, err
	}
	signal.LastAt = fleetTime(lastAt)
	return signal, nil
}

// healthDeviceLimitSQL reads the last day of device_limit_reached events that refused an app, one row per user. It is served by
// the partial index event_device_limit (ts) (TestHealthSignalsDeviceLimitQueryUsesItsIndex holds the plan). The events of TRACK
// (refused = 0) and the ones an older version wrote without the param are left out; an event without a user groups under "", which
// the alert ignores. With a single max(), SQLite takes the bare
// columns from the row that holds the maximum: the last refusal.
const healthDeviceLimitSQL = `
	SELECT coalesce(user_id, '') AS user_id, count(*) AS refusals, max(ts) AS last_at,
	       coalesce(CAST(json_extract(params_json, '$.used') AS INTEGER), 0) AS used,
	       coalesce(CAST(json_extract(params_json, '$.limit') AS INTEGER), 0) AS device_limit
	FROM event
	WHERE code = 'device_limit_reached' AND ts >= ? AND json_extract(params_json, '$.refused') = '1'
	GROUP BY 1`

// HealthSignals reads the user, AWG, hourly fleet, torrent, device-limit, node-flap and relay inputs in one read batch.
func (s *Store) HealthSignals(ctx context.Context, now time.Time) (HealthSignalBatch, error) {
	var out HealthSignalBatch
	currentHour := now.UTC().Truncate(time.Hour).Unix()
	daySeconds := int64((24 * time.Hour) / time.Second)
	hourStarts := make([]any, 0, 8)
	for daysAgo := int64(0); daysAgo <= 7; daysAgo++ {
		hourStarts = append(hourStarts, currentHour-daysAgo*daySeconds)
	}
	var reads reads
	reads.add(appendRows(&out.Users, scanHealthUserSignal), `
		SELECT u.id AS user_id, u.name AS user_name, u.status AS user_status,
		       u.last_seen_at AS last_traffic_at,
		       COALESCE((SELECT max(max(d.last_seen_at, d.last_try_at)) FROM device d WHERE d.user_id = u.id AND d.kind = 'link' AND d.revoked_at IS NULL), 0) AS subscription_fetch_at,
		       CASE WHEN u.status = 'expired' THEN COALESCE(u.expires_at, 0) ELSE u.last_seen_at END AS access_ended_at
		FROM user u
		WHERE u.status IN ('active', 'expired', 'limited')`)
	reads.add(appendRows(&out.AWGDevices, scanHealthAWGSignal), `
		SELECT d.id AS device_id, u.id AS user_id, u.name AS user_name, u.status AS user_status,
		       d.created_at AS created_at, d.last_seen_at AS last_handshake_at,
		       c.config_epoch AS config_epoch, p.critical_epoch AS critical_epoch, json_extract(p.settings_json, '$.version') IS 'wg' AS wireguard
		FROM device d
		JOIN user u ON u.id = d.user_id
		JOIN device_credential c ON c.device_id = d.id AND c.protocol = 'awg' AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
		JOIN profile p ON p.id = c.profile_id
		JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
		WHERE d.revoked_at IS NULL AND d.kind = 'key'`)
	reads.add(appendRows(&out.NodeHours, scanHealthNodeHour), `
		SELECT node_id AS node_id, protocol AS protocol, hour_start AS hour_start, peak_users AS peak_users
		FROM node_traffic_hour
		WHERE hour_start IN (?, ?, ?, ?, ?, ?, ?, ?)`, hourStarts...)
	reads.add(appendRows(&out.Torrents, scanHealthTorrent), healthTorrentSQL, now.Add(-24*time.Hour).Unix())
	reads.add(appendRows(&out.DeviceLimits, scanHealthDeviceLimit), healthDeviceLimitSQL, now.Add(-24*time.Hour).Unix())
	reads.add(appendRows(&out.NodeFlaps, scanHealthNodeFlap), healthNodeFlapSQL, now.Add(-time.Hour).Unix())
	reads.add(appendRows(&out.CrashLoops, scanHealthCrash), healthCrashSQL, now.Add(-30*time.Minute).Unix())
	reads.add(appendRows(&out.RelayLinks, scanRelayLink), relayEnabledQuery)
	if err := reads.run(ctx, s); err != nil {
		return HealthSignalBatch{}, err
	}
	return out, nil
}
