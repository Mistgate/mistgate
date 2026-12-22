package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Queries of the health module (internal/panel/health): alerts, doctor results, the probe credential,
// synthetic check samples and the retention sweeps. Tables: migration 00012.

// NodeHealthSummary is the compact synthetic-check and doctor status copied to the edge admin role through a setting.
type NodeHealthSummary struct {
	NoTraffic  bool   `json:"no_traffic"`
	Failed     int    `json:"failed"`
	Total      int    `json:"total"`
	DoctorFail string `json:"doctor_fail"`
}

func jsonMap(m map[string]string) string {
	if len(m) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func parseMap(s string) map[string]string {
	var m map[string]string
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

// ---------------------------------------------------------------------------------------------------
// Alerts

// HealthAlert is one health_alert row. Kind is the lower-case name of the alert kind ("no_traffic").
type HealthAlert struct {
	ID, Kind            string
	Severity            int // 1 info, 2 warning, 3 critical
	NodeID, Subject     string
	Params              map[string]string
	TitleKey, WhyKey    string
	FirstSeen, LastSeen time.Time
	OpenedAt            time.Time // start of the current episode: FirstSeen until the alert is re-opened, then the re-open
	ResolvedAt          time.Time // zero = active
	Resolution          string
	MutedUntil          time.Time // zero = not muted
	CreatedAt           time.Time
}

const alertCols = `id, kind, severity, node_id, subject, params_json, title_key, why_key, first_seen, last_seen,
	resolved_at, resolution, muted_until, created_at, opened_at`

func scanAlert(r rowScanner) (HealthAlert, error) {
	var a HealthAlert
	var params string
	var first, last, res, mute, created, opened int64
	err := r.Scan(&a.ID, &a.Kind, &a.Severity, &a.NodeID, &a.Subject, &params, &a.TitleKey, &a.WhyKey,
		&first, &last, &res, &a.Resolution, &mute, &created, &opened)
	if errors.Is(err, sql.ErrNoRows) {
		return HealthAlert{}, ErrNotFound
	}
	if err != nil {
		return HealthAlert{}, err
	}
	a.Params = parseMap(params)
	a.FirstSeen, a.LastSeen, a.ResolvedAt, a.MutedUntil, a.CreatedAt = fleetTime(first), fleetTime(last), fleetTime(res), fleetTime(mute), fleetTime(created)
	a.OpenedAt = fleetTime(opened)
	return a, nil
}

func (s *Store) alerts(ctx context.Context, where string, args ...any) ([]HealthAlert, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+alertCols+` FROM health_alert WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HealthAlert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// HealthAlert returns one alert or ErrNotFound.
func (s *Store) HealthAlert(ctx context.Context, id string) (HealthAlert, error) {
	return scanAlert(s.R.QueryRowContext(ctx, `SELECT `+alertCols+` FROM health_alert WHERE id = ?`, id))
}

// ActiveAlerts returns every unresolved alert.
func (s *Store) ActiveAlerts(ctx context.Context) ([]HealthAlert, error) {
	return s.alerts(ctx, `resolved_at = 0 ORDER BY first_seen DESC, id`)
}

// AlertHistory returns alerts resolved since `since`, newest resolution first; nodeID "" = all.
func (s *Store) AlertHistory(ctx context.Context, since time.Time, nodeID string, limit int) ([]HealthAlert, error) {
	return s.alerts(ctx, `resolved_at >= ? AND resolved_at > 0 AND (? = '' OR node_id = ?) ORDER BY resolved_at DESC, id LIMIT ?`,
		unix(since), nodeID, nodeID, limit)
}

// OpenAlert records that the condition of a holds. A resolved alert of the same key that ended less than
// reopenWithin ago is re-opened (id and first_seen stay, so flapping does not fill the history; opened_at moves to
// now, the start of the new episode); otherwise a row is inserted. The active-alert unique index makes concurrent
// opens update the same row instead of duplicating it.
//
// An alert an admin closed (resolution "dismissed") stays closed while its condition continues: when the latest
// dismissed row of the key was last seen within reopenWithin, at the same or a higher severity than a, and no alert
// of the key is active, only that row's last_seen moves and it is returned still resolved (the caller must not notify).
// A gap longer than reopenWithin, or a higher severity, opens a new alert; a dismissed row is never re-opened in place.
func (s *Store) OpenAlert(ctx context.Context, a HealthAlert, reopenWithin time.Duration, now time.Time) (out HealthAlert, reopened bool, err error) {
	a.ID, a.FirstSeen, a.CreatedAt = NewID("alt_"), now, now
	held, err := s.batch(ctx, Stmt{Query: `UPDATE health_alert SET last_seen = ?
		WHERE id = (SELECT id FROM health_alert WHERE kind = ? AND node_id = ? AND subject = ?
			AND resolved_at > 0 AND resolution = 'dismissed' AND last_seen >= ? AND severity >= ?
			ORDER BY last_seen DESC, resolved_at DESC LIMIT 1)
		AND NOT EXISTS (SELECT 1 FROM health_alert WHERE kind = ? AND node_id = ? AND subject = ? AND resolved_at = 0)
		RETURNING ` + alertCols,
		Args: []any{unix(now), a.Kind, a.NodeID, a.Subject, unix(now.Add(-reopenWithin)), int64(a.Severity),
			a.Kind, a.NodeID, a.Subject}, Returning: true})
	if err != nil {
		return HealthAlert{}, false, err
	}
	if len(held) == 1 && len(held[0].Rows) == 1 {
		out, err = scanAlert(batchRow(held[0].Rows[0]))
		return out, false, err
	}
	results, err := s.batch(ctx,
		Stmt{Query: `UPDATE health_alert SET resolved_at = 0, resolution = '', severity = ?, params_json = ?,
			title_key = ?, why_key = ?, last_seen = ?, opened_at = ?
			WHERE id = (SELECT id FROM health_alert WHERE kind = ? AND node_id = ? AND subject = ?
				AND resolved_at >= ? AND resolved_at > 0 AND resolution != 'dismissed' ORDER BY resolved_at DESC LIMIT 1)
			AND NOT EXISTS (SELECT 1 FROM health_alert WHERE kind = ? AND node_id = ? AND subject = ? AND resolved_at = 0)
			RETURNING ` + alertCols,
			Args: []any{int64(a.Severity), jsonMap(a.Params), a.TitleKey, a.WhyKey, unix(now), unix(now),
				a.Kind, a.NodeID, a.Subject, unix(now.Add(-reopenWithin)), a.Kind, a.NodeID, a.Subject}, Returning: true},
		Stmt{Query: `INSERT INTO health_alert (` + alertCols + `) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '', 0, ?, ?)
			ON CONFLICT (kind, node_id, subject) WHERE resolved_at = 0 DO UPDATE SET
				resolved_at = 0, resolution = '', severity = excluded.severity, params_json = excluded.params_json,
				title_key = excluded.title_key, why_key = excluded.why_key, last_seen = excluded.last_seen
			RETURNING ` + alertCols,
			Args: []any{a.ID, a.Kind, int64(a.Severity), a.NodeID, a.Subject, jsonMap(a.Params), a.TitleKey, a.WhyKey,
				unix(now), unix(now), unix(now), unix(now)}, Returning: true},
	)
	if err != nil {
		return HealthAlert{}, false, err
	}
	if len(results[1].Rows) != 1 {
		return HealthAlert{}, false, errors.New("store: alert upsert returned no row")
	}
	out, err = scanAlert(batchRow(results[1].Rows[0]))
	if err != nil {
		return HealthAlert{}, false, err
	}
	return out, results[0].RowsAffected == 1, nil
}

// TouchAlert records that the condition of an active alert still holds and refreshes what may change with
// the diagnosis (severity, texts, params). A mute ends when the severity rises: it was muted at the milder level.
func (s *Store) TouchAlert(ctx context.Context, a HealthAlert, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `UPDATE health_alert SET last_seen = ?, muted_until = CASE WHEN ? > severity THEN 0 ELSE muted_until END,
		severity = ?, title_key = ?, why_key = ?, params_json = ?
		WHERE id = ? AND resolved_at = 0`, unix(now), a.Severity, a.Severity, a.TitleKey, a.WhyKey, jsonMap(a.Params), a.ID)
	return err
}

// ResolveAlert ends an active alert. It reports false when the alert was not active any more.
func (s *Store) ResolveAlert(ctx context.Context, id, resolution string, now time.Time) (bool, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE health_alert SET resolved_at = ?, resolution = ? WHERE id = ? AND resolved_at = 0`,
		max(unix(now), 1), resolution, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// InsertResolvedAlert writes a history-only record (HOST_BLIP): an alert that never was active.
func (s *Store) InsertResolvedAlert(ctx context.Context, a HealthAlert) error {
	a.ID = NewID("alt_")
	_, err := s.W.ExecContext(ctx, `INSERT INTO health_alert (`+alertCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		a.ID, a.Kind, a.Severity, a.NodeID, a.Subject, jsonMap(a.Params), a.TitleKey, a.WhyKey,
		unix(a.FirstSeen), unix(a.LastSeen), max(unix(a.ResolvedAt), 1), a.Resolution, unix(a.CreatedAt), unix(a.FirstSeen))
	return err
}

// MuteAlert sets (or, with a zero until, clears) the mute of an active alert and returns it. ErrNotFound when
// the alert does not exist, ErrConflict when it is already resolved.
func (s *Store) MuteAlert(ctx context.Context, id string, until time.Time) (HealthAlert, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE health_alert SET muted_until = ? WHERE id = ? AND resolved_at = 0`, fleetUnix(until), id)
	if err != nil {
		return HealthAlert{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.HealthAlert(ctx, id); err != nil {
			return HealthAlert{}, err
		}
		return HealthAlert{}, ErrConflict
	}
	return s.HealthAlert(ctx, id)
}

// DismissAlert closes an active alert as resolved with resolution "dismissed" (an admin's Close) and clears its mute.
// OpenAlert keeps it closed while the condition continues. ErrNotFound when the alert does not exist, ErrConflict
// when it is already resolved.
func (s *Store) DismissAlert(ctx context.Context, id string, now time.Time) (HealthAlert, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE health_alert SET resolved_at = ?, resolution = 'dismissed', muted_until = 0
		WHERE id = ? AND resolved_at = 0`, max(unix(now), 1), id)
	if err != nil {
		return HealthAlert{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.HealthAlert(ctx, id); err != nil {
			return HealthAlert{}, err
		}
		return HealthAlert{}, ErrConflict
	}
	return s.HealthAlert(ctx, id)
}

// ReopenDismissedAlert undoes DismissAlert: the alert becomes active again. ErrNotFound when it does not exist,
// ErrConflict when it was not closed by an admin or another alert of the same key is active by now.
func (s *Store) ReopenDismissedAlert(ctx context.Context, id string, now time.Time) (HealthAlert, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE health_alert SET resolved_at = 0, resolution = '', last_seen = ?
		WHERE id = ? AND resolved_at > 0 AND resolution = 'dismissed'
		AND NOT EXISTS (SELECT 1 FROM health_alert o WHERE o.kind = health_alert.kind AND o.node_id = health_alert.node_id
			AND o.subject = health_alert.subject AND o.resolved_at = 0)`, unix(now), id)
	if err != nil {
		return HealthAlert{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.HealthAlert(ctx, id); err != nil {
			return HealthAlert{}, err
		}
		return HealthAlert{}, ErrConflict
	}
	return s.HealthAlert(ctx, id)
}

// AlertCounts counts the active alerts that feed the badge: not muted, severity warning or critical. Alerts about
// people (access_ended, user_connection, torrent, device_limit) are not problems of a node and have their own list on
// Health, so they are left out: the badge is the number of problems of the fleet.
func (s *Store) AlertCounts(ctx context.Context, now time.Time) (active, critical int, err error) {
	err = s.R.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(severity = 3), 0) FROM health_alert
		WHERE resolved_at = 0 AND severity >= 2 AND muted_until <= ? AND kind NOT IN ('access_ended', 'user_connection', 'torrent', 'device_limit')`, unix(now)).Scan(&active, &critical)
	return active, critical, err
}

// ---------------------------------------------------------------------------------------------------
// Doctor

// DoctorRow is one stored DoctorResult.
type DoctorRow struct {
	NodeID, CheckID  string
	Status           int // agent.proto DoctorStatus: 1 ok, 2 warn, 3 fail, 4 skip
	TitleKey, Detail string
	DetailCode       string // agent.proto DoctorResult.detail_code; "" from an agent that predates it
	Params           map[string]string
	FixID            string
	Measured         time.Time
	Received         time.Time
}

// PutDoctor stores results of one node: replace drops the node's other rows first (a full report), otherwise
// the rows are merged by check id (a partial one). Received is set on every row.
func (s *Store) PutDoctor(ctx context.Context, nodeID string, rows []DoctorRow, replace bool, now time.Time) error {
	stmts := make([]Stmt, 0, len(rows)+1)
	if replace {
		stmts = append(stmts, Stmt{Query: `DELETE FROM doctor_result WHERE node_id = ?`, Args: []any{nodeID}})
	}
	for _, r := range rows {
		stmts = append(stmts, Stmt{Query: `INSERT INTO doctor_result (node_id, check_id, status, title_key, detail, detail_code, params_json, fix_id, measured_unix, received_unix)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (node_id, check_id) DO UPDATE SET status = excluded.status, title_key = excluded.title_key, detail = excluded.detail,
				detail_code = excluded.detail_code, params_json = excluded.params_json, fix_id = excluded.fix_id, measured_unix = excluded.measured_unix,
				received_unix = excluded.received_unix`,
			Args: []any{nodeID, r.CheckID, int64(r.Status), r.TitleKey, r.Detail, r.DetailCode, jsonMap(r.Params), r.FixID, fleetUnix(r.Measured), unix(now)}})
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// DoctorResults returns the stored results of one node, or of every node for "" (ordered by node, check).
func (s *Store) DoctorResults(ctx context.Context, nodeID string) ([]DoctorRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT node_id, check_id, status, title_key, detail, detail_code, params_json, fix_id, measured_unix, received_unix
		FROM doctor_result WHERE (? = '' OR node_id = ?) ORDER BY node_id, check_id`, nodeID, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DoctorRow
	for rows.Next() {
		var r DoctorRow
		var params string
		var meas, recv int64
		if err := rows.Scan(&r.NodeID, &r.CheckID, &r.Status, &r.TitleKey, &r.Detail, &r.DetailCode, &params, &r.FixID, &meas, &recv); err != nil {
			return nil, err
		}
		r.Params, r.Measured, r.Received = parseMap(params), fleetTime(meas), fleetTime(recv)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------------------------------
// Probe credential

// ProbeCredRow is the system credential of one inbound. AWGIdx is the peer index of the credential's tunnel address
// in the profile's client network (migration 00020); 0 for a protocol without an address (hysteria2).
type ProbeCredRow struct {
	InboundID, CredID string
	SecretEnc         []byte
	DataJSON          string
	AWGIdx            int
}

// ProbeCred returns the credential of an inbound or ErrNotFound.
func (s *Store) ProbeCred(ctx context.Context, inboundID string) (ProbeCredRow, error) {
	var r ProbeCredRow
	err := s.R.QueryRowContext(ctx, `SELECT inbound_id, cred_id, secret_enc, data_json, awg_idx FROM health_probe_cred WHERE inbound_id = ?`, inboundID).
		Scan(&r.InboundID, &r.CredID, &r.SecretEnc, &r.DataJSON, &r.AWGIdx)
	if errors.Is(err, sql.ErrNoRows) {
		return ProbeCredRow{}, ErrNotFound
	}
	return r, err
}

// ProbeCredIssue makes the credential of an inbound once its peer index is known: it fills CredID, SecretEnc and
// DataJSON (the store sets InboundID and AWGIdx). It runs once per attempt between the candidate read and guarded write,
// so it must not access the database. Treat its result as provisional: do not keep it; only credentials returned by the
// store after commit or read back from the store are real.
type ProbeCredIssue func(idx int) (ProbeCredRow, error)

// InsertProbeCredIdx stores the credential of an inbound whose credential holds a tunnel address (AWG): the peer index
// comes from the profile's allocator, the same one the devices use. A guarded batch protects the index and credential
// together, so a device added at the same moment cannot get the same address. An inbound that has a credential already
// keeps it (two callers racing: the first wins, both then read the same row back with ProbeCred). ErrNotFound when the
// inbound does not exist, ErrAccessSubnetFull when the network has no free index.
func (s *Store) InsertProbeCredIdx(ctx context.Context, inboundID, profileID string, maxIdx int, now time.Time, issue ProbeCredIssue) error {
	cutoff := unix(now.Add(-awgQuarantine))
	_, err := s.retryGuarded(ctx, func() ([]Stmt, error) {
		var one int
		switch err := s.R.QueryRowContext(ctx, `SELECT 1 FROM health_probe_cred WHERE inbound_id = ?`, inboundID).Scan(&one); {
		case err == nil:
			return nil, nil
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}

		var storedProfile string
		err := s.R.QueryRowContext(ctx, `SELECT profile_id FROM inbound WHERE id = ?`, inboundID).Scan(&storedProfile)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		if storedProfile != profileID {
			return nil, ErrNotFound
		}
		idx, err := s.Access().awgAllocIdxRead(ctx, profileID, "", maxIdx, cutoff)
		if err != nil {
			return nil, err
		}
		r, err := issue(idx)
		if err != nil {
			return nil, err
		}
		r.InboundID, r.AWGIdx = inboundID, idx
		stmts := []Stmt{
			guard(`
				EXISTS (SELECT 1 FROM inbound WHERE id = ?4 AND profile_id = ?1)
				AND NOT EXISTS (SELECT 1 FROM health_probe_cred WHERE inbound_id = ?4)
				AND ?3 NOT IN (`+awgTakenSQL(`''`)+`)`,
				profileID, cutoff, int64(idx), inboundID),
			awgPurgeExpiredStmt(profileID, cutoff),
			{Query: `INSERT INTO health_probe_cred (inbound_id, cred_id, secret_enc, data_json, created_at, awg_idx) VALUES (?, ?, ?, ?, ?, ?)`,
				Args: []any{r.InboundID, r.CredID, r.SecretEnc, r.DataJSON, unix(now), int64(r.AWGIdx)}},
		}
		return stmts, nil
	})
	if accIsFK(err) {
		return ErrNotFound
	}
	return err
}

// InsertProbeCred stores a credential unless the inbound already has one (two callers racing: the first wins,
// both then read the same row back with ProbeCred). ErrNotFound when the inbound does not exist.
func (s *Store) InsertProbeCred(ctx context.Context, r ProbeCredRow, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `INSERT OR IGNORE INTO health_probe_cred (inbound_id, cred_id, secret_enc, data_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		r.InboundID, r.CredID, r.SecretEnc, r.DataJSON, unix(now))
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return ErrNotFound
	}
	return err
}

// ---------------------------------------------------------------------------------------------------
// Check samples

// CheckSample is one finished round of the synthetic checker. Status: 1 ok, 2 degraded, 3 failed.
type CheckSample struct {
	InboundID                                   string
	At                                          time.Time
	Status                                      int
	LatencyMS                                   uint32
	ConnectMS, ResponseMS                       uint32 // migration 00065; 0 = not measured
	UDPSent, UDPLost                            uint32 // migration 00080: the Hysteria2 check's QUIC packets; 0 = none
	ExitIP, ExitCountry, ErrorCode, ErrorDetail string
}

// InsertSample stores a round. A second round of the same inbound in the same second replaces the first.
func (s *Store) InsertSample(ctx context.Context, c CheckSample) error {
	_, err := s.W.ExecContext(ctx, `INSERT OR REPLACE INTO health_check_sample (inbound_id, at, status, latency_ms, connect_ms, response_ms, udp_sent, udp_lost, exit_ip, exit_country, error_code, error_detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.InboundID, unix(c.At), c.Status, c.LatencyMS, c.ConnectMS, c.ResponseMS, c.UDPSent, c.UDPLost, c.ExitIP, c.ExitCountry, c.ErrorCode, c.ErrorDetail)
	if err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		return ErrNotFound // the inbound was deleted while the round ran
	}
	return err
}

// SamplesSince returns every stored round at or after since, oldest first, per inbound.
func (s *Store) SamplesSince(ctx context.Context, since time.Time) ([]CheckSample, error) {
	return s.samples(ctx, `SELECT inbound_id, at, status, latency_ms, connect_ms, response_ms, udp_sent, udp_lost, exit_ip, exit_country, error_code, error_detail
		FROM health_check_sample WHERE at >= ? ORDER BY inbound_id, at`, unix(since))
}

// RecentSamples returns the newest n rounds of an inbound, newest first (to rebuild the fail streak after a restart).
func (s *Store) RecentSamples(ctx context.Context, inboundID string, n int) ([]CheckSample, error) {
	return s.samples(ctx, `SELECT inbound_id, at, status, latency_ms, connect_ms, response_ms, udp_sent, udp_lost, exit_ip, exit_country, error_code, error_detail
		FROM health_check_sample WHERE inbound_id = ? ORDER BY at DESC LIMIT ?`, inboundID, n)
}

// LatestProbeSamples returns the newest stored health-check result for each current inbound. An empty nodeID means all
// inbounds; callers use it to compare the panel's protocol probe with the latest UDP port check without running probes.
func (s *Store) LatestProbeSamples(ctx context.Context, nodeID string) ([]CheckSample, error) {
	q := `SELECT c.inbound_id, c.at, c.status FROM health_check_sample c
		JOIN inbound i ON i.id = c.inbound_id
		WHERE c.at = (SELECT MAX(latest.at) FROM health_check_sample latest WHERE latest.inbound_id = c.inbound_id)`
	args := []any{}
	if nodeID != "" {
		q += ` AND i.node_id = ?`
		args = append(args, nodeID)
	}
	q += ` ORDER BY c.inbound_id`
	rows, err := s.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckSample
	for rows.Next() {
		var sample CheckSample
		var at int64
		if err := rows.Scan(&sample.InboundID, &at, &sample.Status); err != nil {
			return nil, err
		}
		sample.At = fromUnix(at)
		out = append(out, sample)
	}
	return out, rows.Err()
}

func (s *Store) samples(ctx context.Context, q string, args ...any) ([]CheckSample, error) {
	rows, err := s.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckSample
	for rows.Next() {
		var c CheckSample
		var at, lat, conn, resp, sent, lost int64
		if err := rows.Scan(&c.InboundID, &at, &c.Status, &lat, &conn, &resp, &sent, &lost, &c.ExitIP, &c.ExitCountry, &c.ErrorCode, &c.ErrorDetail); err != nil {
			return nil, err
		}
		c.At, c.LatencyMS, c.ConnectMS, c.ResponseMS = fromUnix(at), uint32(max(lat, 0)), uint32(max(conn, 0)), uint32(max(resp, 0))
		c.UDPSent, c.UDPLost = uint32(max(sent, 0)), uint32(max(lost, 0))
		out = append(out, c)
	}
	return out, rows.Err()
}

// DailyRow is one health_check_daily row. The connect and response percentiles and the jitter are 0 for a day rolled up
// before migration 00105.
type DailyRow struct {
	InboundID                    string
	Day                          time.Time // 00:00 UTC
	OK, Failed, Degraded         int
	P50MS, P95MS                 uint32 // latency_ms: the cold time of the whole round
	ConnectP50MS, ConnectP95MS   uint32
	ResponseP50MS, ResponseP95MS uint32
	JitterMS                     uint32 // standard deviation of response_ms
}

const dailyColumns = `inbound_id, day, ok, failed, degraded, p50_ms, p95_ms, connect_p50_ms, connect_p95_ms, response_p50_ms, response_p95_ms, jitter_ms`

func scanDaily(rows *sql.Rows) ([]DailyRow, error) {
	var out []DailyRow
	for rows.Next() {
		var r DailyRow
		var day, p50, p95, c50, c95, r50, r95, jit int64
		if err := rows.Scan(&r.InboundID, &day, &r.OK, &r.Failed, &r.Degraded, &p50, &p95, &c50, &c95, &r50, &r95, &jit); err != nil {
			return nil, err
		}
		r.Day, r.P50MS, r.P95MS = fromUnix(day), uint32(max(p50, 0)), uint32(max(p95, 0))
		r.ConnectP50MS, r.ConnectP95MS = uint32(max(c50, 0)), uint32(max(c95, 0))
		r.ResponseP50MS, r.ResponseP95MS, r.JitterMS = uint32(max(r50, 0)), uint32(max(r95, 0)), uint32(max(jit, 0))
		out = append(out, r)
	}
	return out, rows.Err()
}

// DailyRows returns the aggregates of an inbound (all when inboundID is empty), oldest day first.
func (s *Store) DailyRows(ctx context.Context, inboundID string) ([]DailyRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+dailyColumns+` FROM health_check_daily
		WHERE (? = '' OR inbound_id = ?) ORDER BY day, inbound_id`, inboundID, inboundID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDaily(rows)
}

// DailyRowsSince returns the aggregates of every inbound for the days at or after since, oldest day first.
func (s *Store) DailyRowsSince(ctx context.Context, since time.Time) ([]DailyRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+dailyColumns+` FROM health_check_daily
		WHERE day >= ? ORDER BY day, inbound_id`, unix(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDaily(rows)
}

// RollupDaily aggregates the stored rounds of every UTC day that has ended before now into health_check_daily.
// A day that already has a row is left alone, so it runs safely every hour. The raw rounds live 25 h, which
// covers a whole finished day for an hour after midnight.
// A panel that was down for more than an hour after midnight loses that day's aggregate for the
// hours already pruned (it is computed from what is left).
// Percentiles are nearest-rank over the rounds that measured the value (status != failed and the value > 0); jitter is the
// population standard deviation of response_ms over the same kind of rounds.
func (s *Store) RollupDaily(ctx context.Context, now time.Time) error {
	today := unix(now) - unix(now)%86400
	_, err := s.batch(ctx, Stmt{Query: `WITH daily_sample AS (
			SELECT inbound_id, at - (at % 86400) AS day, status, latency_ms, connect_ms, response_ms
			FROM health_check_sample WHERE at < ?
		), counts AS (
			SELECT inbound_id, day,
				SUM(CASE WHEN status = 1 THEN 1 ELSE 0 END) AS ok,
				SUM(CASE WHEN status = 2 THEN 1 ELSE 0 END) AS degraded,
				SUM(CASE WHEN status NOT IN (1, 2) THEN 1 ELSE 0 END) AS failed
			FROM daily_sample GROUP BY inbound_id, day
		), ranked_latency AS (
			SELECT inbound_id, day, latency_ms,
				ROW_NUMBER() OVER (PARTITION BY inbound_id, day ORDER BY latency_ms) AS rank,
				COUNT(*) OVER (PARTITION BY inbound_id, day) AS total
			FROM daily_sample WHERE status != 3 AND latency_ms > 0
		), percentiles AS (
			SELECT inbound_id, day,
				MAX(CASE WHEN rank = (total * 50 + 99) / 100 THEN latency_ms ELSE 0 END) AS p50_ms,
				MAX(CASE WHEN rank = (total * 95 + 99) / 100 THEN latency_ms ELSE 0 END) AS p95_ms
			FROM ranked_latency GROUP BY inbound_id, day
		), ranked_connect AS (
			SELECT inbound_id, day, connect_ms,
				ROW_NUMBER() OVER (PARTITION BY inbound_id, day ORDER BY connect_ms) AS rank,
				COUNT(*) OVER (PARTITION BY inbound_id, day) AS total
			FROM daily_sample WHERE status != 3 AND connect_ms > 0
		), connect_pct AS (
			SELECT inbound_id, day,
				MAX(CASE WHEN rank = (total * 50 + 99) / 100 THEN connect_ms ELSE 0 END) AS p50_ms,
				MAX(CASE WHEN rank = (total * 95 + 99) / 100 THEN connect_ms ELSE 0 END) AS p95_ms
			FROM ranked_connect GROUP BY inbound_id, day
		), ranked_response AS (
			SELECT inbound_id, day, response_ms,
				ROW_NUMBER() OVER (PARTITION BY inbound_id, day ORDER BY response_ms) AS rank,
				COUNT(*) OVER (PARTITION BY inbound_id, day) AS total
			FROM daily_sample WHERE status != 3 AND response_ms > 0
		), response_pct AS (
			SELECT inbound_id, day,
				MAX(CASE WHEN rank = (total * 50 + 99) / 100 THEN response_ms ELSE 0 END) AS p50_ms,
				MAX(CASE WHEN rank = (total * 95 + 99) / 100 THEN response_ms ELSE 0 END) AS p95_ms
			FROM ranked_response GROUP BY inbound_id, day
		), jitter AS (
			SELECT inbound_id, day,
				AVG(CAST(response_ms AS REAL) * response_ms) AS mean_sq, AVG(CAST(response_ms AS REAL)) AS mean
			FROM daily_sample WHERE status != 3 AND response_ms > 0 GROUP BY inbound_id, day
		)
		INSERT OR IGNORE INTO health_check_daily (inbound_id, day, ok, failed, degraded, p50_ms, p95_ms,
			connect_p50_ms, connect_p95_ms, response_p50_ms, response_p95_ms, jitter_ms)
		SELECT c.inbound_id, c.day, c.ok, c.failed, c.degraded, COALESCE(p.p50_ms, 0), COALESCE(p.p95_ms, 0),
			COALESCE(cp.p50_ms, 0), COALESCE(cp.p95_ms, 0), COALESCE(rp.p50_ms, 0), COALESCE(rp.p95_ms, 0),
			COALESCE(CAST(ROUND(SQRT(MAX(j.mean_sq - j.mean * j.mean, 0.0))) AS INTEGER), 0)
		FROM counts c LEFT JOIN percentiles p ON p.inbound_id = c.inbound_id AND p.day = c.day
		LEFT JOIN connect_pct cp ON cp.inbound_id = c.inbound_id AND cp.day = c.day
		LEFT JOIN response_pct rp ON rp.inbound_id = c.inbound_id AND rp.day = c.day
		LEFT JOIN jitter j ON j.inbound_id = c.inbound_id AND j.day = c.day`, Args: []any{today}})
	return err
}

// ---------------------------------------------------------------------------------------------------
// Retention

// PruneHealth deletes check rounds older than samples, aggregates older than daily and alerts resolved longer ago
// than alerts. It returns the number of rows removed.
func (s *Store) PruneHealth(ctx context.Context, now time.Time, samples, daily, alerts time.Duration) (int64, error) {
	var total int64
	for _, q := range []struct {
		sql string
		cut int64
	}{
		{`DELETE FROM health_check_sample WHERE at < ?`, unix(now.Add(-samples))},
		{`DELETE FROM health_check_daily WHERE day < ?`, unix(now.Add(-daily))},
		{`DELETE FROM health_alert WHERE resolved_at > 0 AND resolved_at < ?`, unix(now.Add(-alerts))},
	} {
		res, err := s.W.ExecContext(ctx, q.sql, q.cut)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// PruneEvents deletes events older than info (severity 1) and older than other (severity 2 and 3), in batches
// so the single writer is never held for long. It returns the number of rows removed.
func (s *Store) PruneEvents(ctx context.Context, now time.Time, info, other time.Duration, batch int) (int64, error) {
	var total int64
	for _, q := range []struct {
		where string
		cut   int64
	}{
		{`severity = 1 AND ts < ?`, unix(now.Add(-info))},
		{`severity IN (2, 3) AND ts < ?`, unix(now.Add(-other))},
	} {
		for {
			res, err := s.W.ExecContext(ctx, `DELETE FROM event WHERE id IN (SELECT id FROM event WHERE `+q.where+` LIMIT ?)`, q.cut, batch)
			if err != nil {
				return total, err
			}
			n, _ := res.RowsAffected()
			total += n
			if n < int64(batch) {
				break
			}
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(20 * time.Millisecond): // let the stats writer in between batches
			}
		}
	}
	return total, nil
}
