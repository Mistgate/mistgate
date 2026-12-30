package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// AccessProfile is a protocol preset. SettingsJSON holds no secrets; SecretsEnc is the vault blob (AAD =
// ID) of the x-secret values.
type AccessProfile struct {
	ID, Protocol, Name, SettingsJSON string
	SecretsEnc                       []byte
	Version                          uint32
	CreatedAt, UpdatedAt             time.Time
}

const accProfileCols = `p.id AS profile_id, p.protocol AS profile_protocol, p.name AS profile_name, p.settings_json AS profile_settings_json,
	p.secrets_enc AS profile_secrets_enc, p.version AS profile_version, p.created_at AS profile_created_at, p.updated_at AS profile_updated_at`

func scanAccessProfile(r rowScanner) (AccessProfile, error) {
	var p AccessProfile
	var id, protocol, name, settings sql.NullString
	var version, created, updated sql.NullInt64
	err := r.Scan(&id, &protocol, &name, &settings, &p.SecretsEnc, &version, &created, &updated)
	p.ID, p.Protocol, p.Name, p.SettingsJSON = id.String, protocol.String, name.String, settings.String
	p.Version = uint32(version.Int64)
	p.CreatedAt, p.UpdatedAt = accTimeFromUnix(created), accTimeFromUnix(updated)
	return p, err
}

// CreateProfile inserts a profile; ErrAccessExists when the name is taken.
func (a Access) CreateProfile(ctx context.Context, p AccessProfile) error {
	_, err := a.s.W.ExecContext(ctx,
		`INSERT INTO profile (id, protocol, name, settings_json, secrets_enc, version, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?, ?)`,
		p.ID, p.Protocol, p.Name, p.SettingsJSON, p.SecretsEnc, unix(p.CreatedAt), unix(p.CreatedAt))
	if accIsUnique(err) {
		return ErrAccessExists
	}
	return err
}

// Profile returns one profile, or ErrNotFound.
func (a Access) Profile(ctx context.Context, id string) (AccessProfile, error) {
	p, err := scanAccessProfile(a.s.R.QueryRowContext(ctx, `SELECT `+accProfileCols+` FROM profile p WHERE p.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Profiles returns all profiles ordered by name.
func (a Access) Profiles(ctx context.Context) ([]AccessProfile, error) {
	rows, err := a.s.R.QueryContext(ctx, `SELECT `+accProfileCols+` FROM profile p ORDER BY p.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessProfile
	for rows.Next() {
		p, err := scanAccessProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProfileInboundChanges records the enabled inbounds on non-retired nodes used to plan a settings edit.
type ProfileInboundChanges struct {
	Versions map[string]uint64
	Changed  []string
}

// UpdateProfile writes name, settings and secrets of p (matched by ID) when its stored version equals
// expectedVersion, bumps the version and the spec_version of the listed changed inbounds. With
// bumpEpoch it also raises critical_epoch in the same transaction: every device that received its config before
// is then "stale" (an x-critical change of an AWG profile).
// ErrAccessVersion on mismatch, ErrAccessExists on a name clash. Returns the stored row.
func (a Access) UpdateProfile(ctx context.Context, p AccessProfile, expectedVersion uint32, changes *ProfileInboundChanges, bumpEpoch bool, now time.Time) (AccessProfile, error) {
	stmts := []Stmt{guard(`EXISTS (SELECT 1 FROM profile WHERE id = ? AND version = ?)`, p.ID, int64(expectedVersion))}
	if changes != nil {
		versions, err := json.Marshal(changes.Versions)
		if err != nil {
			return AccessProfile{}, err
		}
		// Check the same enabled set as InboundsFull; a concurrent edit must be planned again.
		stmts = append(stmts, guard(`(WITH live AS (
			SELECT i.id, i.spec_version FROM inbound i JOIN node n ON n.id = i.node_id
			WHERE i.profile_id = ? AND i.enabled = 1 AND n.state <> 'retired'
		), expected AS (SELECT key, value FROM json_each(?))
		SELECT (SELECT count(*) FROM live) = (SELECT count(*) FROM expected)
			AND NOT EXISTS (SELECT id, spec_version FROM live EXCEPT SELECT key, value FROM expected))`, p.ID, string(versions)))
	}
	stmts = append(stmts, Stmt{Query: `UPDATE profile SET name = ?, settings_json = ?, secrets_enc = ?, version = version + 1, updated_at = ? WHERE id = ?`,
		Args: []any{p.Name, p.SettingsJSON, p.SecretsEnc, unix(now), p.ID}})
	if changes != nil && len(changes.Changed) > 0 {
		stmts = append(stmts, Stmt{Query: `UPDATE inbound SET spec_version = spec_version + 1, updated_at = ?
			WHERE profile_id = ? AND id IN (SELECT value FROM json_each(?))`, Args: []any{unix(now), p.ID, accJSON(changes.Changed)}})
	}
	if bumpEpoch {
		stmts = append(stmts, Stmt{Query: `UPDATE profile SET critical_epoch = critical_epoch + 1 WHERE id = ?`, Args: []any{p.ID}})
	}
	_, err := a.s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		var version uint32
		readErr := a.s.R.QueryRowContext(ctx, `SELECT version FROM profile WHERE id = ?`, p.ID).Scan(&version)
		if errors.Is(readErr, sql.ErrNoRows) {
			return AccessProfile{}, ErrNotFound
		}
		if readErr != nil {
			return AccessProfile{}, readErr
		}
		return AccessProfile{}, ErrAccessVersion
	}
	if accIsUnique(err) {
		return AccessProfile{}, ErrAccessExists
	}
	if err != nil {
		return AccessProfile{}, err
	}
	return a.Profile(ctx, p.ID)
}

// DeleteProfile removes a profile that has no inbounds on a node that can apply them; ErrAccessInUse otherwise. Inbounds
// left on a retired node are not deployments: they are cleaned in the same transaction, with the tombstone DeleteInbound
// writes, so an old row cannot keep the profile alive. The AWG credentials and peers of the profile go with it (foreign
// keys); the explicit AWG devices that held them are revoked, so none stays behind as an empty shell.
func (a Access) DeleteProfile(ctx context.Context, id string, now time.Time) error {
	_, err := a.s.batch(ctx,
		append([]Stmt{guard(`EXISTS (SELECT 1 FROM profile WHERE id = ?)
			AND NOT EXISTS (SELECT 1 FROM inbound i JOIN node n ON n.id = i.node_id
				WHERE i.profile_id = ? AND n.state <> 'retired')`, id, id)}, deleteProfileStmts(id, now)...)...)
	if errors.Is(err, errGuard) {
		var inbounds int
		if readErr := a.s.R.QueryRowContext(ctx, `SELECT count(*) FROM inbound i JOIN node n ON n.id = i.node_id
			WHERE i.profile_id = ? AND n.state <> 'retired'`, id).Scan(&inbounds); readErr != nil {
			return readErr
		}
		if inbounds != 0 {
			return ErrAccessInUse
		}
		return ErrNotFound
	}
	return err
}

// deleteProfileStmts are the writes that remove a profile whose inbounds are already gone (or go in the same batch).
func deleteProfileStmts(id string, now time.Time) []Stmt {
	return []Stmt{
		{Query: `UPDATE device SET revoked_at = ? WHERE revoked_at IS NULL AND kind = 'key' AND id IN
		   (SELECT device_id FROM device_credential WHERE profile_id = ?)`, Args: []any{unix(now), id}},
		// An inbound on a retired node is not a deployment: the node cannot apply it, and it must not keep the profile alive.
		{Query: `INSERT OR REPLACE INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol)
			SELECT i.node_id, i.id, p.protocol FROM inbound i JOIN profile p ON p.id = i.profile_id
			JOIN node n ON n.id = i.node_id WHERE i.profile_id = ? AND n.state = 'retired'`, Args: []any{id}},
		{Query: `DELETE FROM inbound WHERE profile_id = ? AND node_id IN (SELECT id FROM node WHERE state = 'retired')`, Args: []any{id}},
		{Query: `DELETE FROM profile WHERE id = ?`, Args: []any{id}},
	}
}

// AccessBrief is a user id and name.
type AccessBrief struct{ ID, Name string }

// ProfileUsers lists users with a group (the main one or an extra one) that contains the profile and whose app toggles allow
// it, each once; mistgate is for a protocol that the Mistgate app takes without any other switch. Ordered by name.
func (a Access) ProfileUsers(ctx context.Context, profileID string, happ, amnezia, telegram, trustTunnel, mistgate bool) ([]AccessBrief, error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT u.id, u.name FROM user u
		 WHERE u.id IN (SELECT m.id FROM user_group_profile gp JOIN user m ON m.group_id = gp.group_id WHERE gp.profile_id = ?1
		                UNION SELECT x.user_id FROM user_group_profile gp JOIN user_extra_group x ON x.group_id = gp.group_id WHERE gp.profile_id = ?1)
		   AND ((?2 = 1 AND u.app_happ = 1) OR (?3 = 1 AND u.app_amnezia = 1) OR (?4 = 1 AND u.app_telegram = 1) OR (?5 = 1 AND u.app_trusttunnel = 1)
		        OR (?6 = 1 AND u.app_mistgate_off = 0))
		 ORDER BY u.name`, profileID, accBool(happ), accBool(amnezia), accBool(telegram), accBool(trustTunnel), accBool(mistgate))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessBrief
	for rows.Next() {
		var b AccessBrief
		if err := rows.Scan(&b.ID, &b.Name); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// AccessInbound is a profile deployed on a node. The fleet module updates State, LastError and the
// certificate fields from the node's results.
type AccessInbound struct {
	ID, ProfileID, NodeID string
	PortOverride          uint16 // 0 = none
	TLSServerNameOverride string
	// RealityTargetOverride is "host:port" of the site this node shows instead of the profile's REALITY target; "" = the profile's.
	RealityTargetOverride string
	PublicPort            uint16
	Enabled               bool
	DirectInSubscriptions bool
	SpecVersion           uint64
	State                 string // pending | active | failed | disabled
	LastError             string
	CertPinSHA256         string
	CertNotAfter          time.Time
	CreatedAt, UpdatedAt  time.Time
	// Plugin-neutral material of the inbound (AWG: the server key pair). PluginStateEnc is the vault blob (AAD =
	// inbound id) and nil for hysteria2; PluginPublicJSON is "{}" when there is none.
	PluginStateEnc   []byte
	PluginPublicJSON string
	// The last agent.v1.AwgHealth the node reported, as protojson ("" = never), and when.
	AwgHealthJSON string
	AwgHealthAt   time.Time
	DNSCheckJSON  string
}

const accInboundCols = `i.id AS inbound_id, i.profile_id AS inbound_profile_id, i.node_id AS inbound_node_id,
	i.port_override AS inbound_port_override, i.tls_server_name_override AS inbound_tls_server_name_override, i.reality_target_override AS inbound_reality_target_override, i.public_port AS inbound_public_port, i.enabled AS inbound_enabled,
	i.direct_in_subscriptions AS inbound_direct_in_subscriptions,
	i.spec_version AS inbound_spec_version, i.state AS inbound_state, i.last_error AS inbound_last_error,
	i.cert_pin_sha256 AS inbound_cert_pin_sha256, i.cert_not_after AS inbound_cert_not_after, i.created_at AS inbound_created_at,
	i.updated_at AS inbound_updated_at, i.plugin_state_enc AS inbound_plugin_state_enc, i.plugin_public_json AS inbound_plugin_public_json,
	i.awg_health_json AS inbound_awg_health_json, i.awg_health_at AS inbound_awg_health_at, i.dns_check_json AS inbound_dns_check_json`

func scanAccessInbound(r rowScanner) (AccessInbound, error) {
	var i AccessInbound
	var id, profileID, nodeID, tlsName, realityTarget, state, lastError, certPin, pluginPublic, healthJSON, dnsCheckJSON sql.NullString
	var port, publicPort, enabled, directInSubscriptions, specVersion, notAfter, created, updated, healthAt sql.NullInt64
	err := r.Scan(&id, &profileID, &nodeID, &port, &tlsName, &realityTarget, &publicPort, &enabled, &directInSubscriptions, &specVersion,
		&state, &lastError, &certPin, &notAfter, &created, &updated,
		&i.PluginStateEnc, &pluginPublic, &healthJSON, &healthAt, &dnsCheckJSON)
	i.PublicPort = uint16(publicPort.Int64)
	i.ID, i.ProfileID, i.NodeID = id.String, profileID.String, nodeID.String
	i.PortOverride, i.TLSServerNameOverride, i.RealityTargetOverride = uint16(port.Int64), tlsName.String, realityTarget.String
	i.Enabled, i.DirectInSubscriptions, i.SpecVersion = enabled.Int64 == 1, directInSubscriptions.Int64 == 1, uint64(specVersion.Int64)
	i.State, i.LastError, i.CertPinSHA256 = state.String, lastError.String, certPin.String
	i.PluginPublicJSON, i.AwgHealthJSON = pluginPublic.String, healthJSON.String
	i.DNSCheckJSON = dnsCheckJSON.String
	i.CreatedAt, i.UpdatedAt = accTimeFromUnix(created), accTimeFromUnix(updated)
	i.CertNotAfter = fleetTime(notAfter.Int64)
	if healthAt.Int64 != 0 {
		i.AwgHealthAt = fromUnix(healthAt.Int64)
	}
	return i, err
}

// SetInboundDNSCheck keeps the last check of a DNS tunnel inbound's records (JSON, read back by GetDnsTunnelRecords), so a reload
// shows it again. An inbound that is gone changes nothing.
func (a Access) SetInboundDNSCheck(ctx context.Context, inboundID, checkJSON string) error {
	_, err := a.s.W.ExecContext(ctx, `UPDATE inbound SET dns_check_json = ? WHERE id = ?`, checkJSON, inboundID)
	return err
}

func accNullPort(p uint16) any {
	if p == 0 {
		return nil
	}
	return int64(p)
}

// CreateInbound inserts an inbound; ErrAccessExists when the profile is already on the node, ErrNotFound
// when the profile or node does not exist.
//
// The inbound takes over the retained server key of its (profile, node), if there is one (RetainedKey): the row is
// deleted in the same transaction, so the key is never on both sides.
func (a Access) CreateInbound(ctx context.Context, i AccessInbound) error {
	_, err := a.s.batch(ctx,
		// A deploy can pass its checks and then lose the node to retirement before it writes. The guard is in the same
		// transaction as the insert, so a retired node never receives an inbound after RetireNode deleted its rows.
		guard(`EXISTS (SELECT 1 FROM node WHERE id = ? AND state <> 'retired')`, i.NodeID),
		Stmt{Query: `INSERT INTO inbound (id, profile_id, node_id, port_override, tls_server_name_override, public_port, reality_target_override, enabled, spec_version, state,
		   plugin_state_enc, plugin_public_json, created_at, updated_at, enabled_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, 'pending', ?, ?, ?, ?, ?)`,
			Args: []any{i.ID, i.ProfileID, i.NodeID, accNullPort(i.PortOverride), i.TLSServerNameOverride, i.PublicPort, i.RealityTargetOverride, int64(accBool(i.Enabled)),
				i.PluginStateEnc, accPublicJSON(i.PluginPublicJSON), unix(i.CreatedAt), unix(i.CreatedAt), unix(i.CreatedAt)}},
		Stmt{Query: `DELETE FROM awg_retained_key WHERE profile_id = ? AND node_id = ?`, Args: []any{i.ProfileID, i.NodeID}},
	)
	switch {
	case errors.Is(err, errGuard):
		return ErrNodeRetired
	case accIsUnique(err):
		return ErrAccessExists
	case accIsFK(err):
		return ErrNotFound
	}
	return err
}

// Inbound returns one inbound, or ErrNotFound.
func (a Access) Inbound(ctx context.Context, id string) (AccessInbound, error) {
	i, err := scanAccessInbound(a.s.R.QueryRowContext(ctx, `SELECT `+accInboundCols+` FROM inbound i WHERE i.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return i, ErrNotFound
	}
	return i, err
}

func (a Access) inbounds(ctx context.Context, where string, arg any) ([]AccessInbound, error) {
	rows, err := a.s.R.QueryContext(ctx, `SELECT `+accInboundCols+` FROM inbound i `+where+` ORDER BY i.created_at, i.id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessInbound
	for rows.Next() {
		i, err := scanAccessInbound(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// InboundsOfProfile returns the inbounds of a profile.
func (a Access) InboundsOfProfile(ctx context.Context, profileID string) ([]AccessInbound, error) {
	return a.inbounds(ctx, `WHERE i.profile_id = ?`, profileID)
}

// InboundsOfNode returns the inbounds of a node.
func (a Access) InboundsOfNode(ctx context.Context, nodeID string) ([]AccessInbound, error) {
	return a.inbounds(ctx, `WHERE i.node_id = ?`, nodeID)
}

// UpdateInbound writes the admin-editable fields and the spec version of i (matched by ID), provided the row still holds
// the fields of was, the row i was made from: two edits that read the same row must not overwrite each other's field.
// The fleet's own columns (state, certificate, health) are not compared, so a node's report never fails an edit.
// ErrAccessVersion when the row changed since it was read, ErrNotFound when it is gone. When resetState is set the
// state goes back to pending (enabled) or disabled, until the node reports again.
func (a Access) UpdateInbound(ctx context.Context, i, was AccessInbound, resetState bool, now time.Time) error {
	q := `UPDATE inbound SET port_override = ?, tls_server_name_override = ?, public_port = ?, reality_target_override = ?, enabled = ?, direct_in_subscriptions = ?, spec_version = ?, updated_at = ?`
	if resetState {
		q += `, state = CASE WHEN ? = 1 THEN 'pending' ELSE 'disabled' END, last_error = ''`
	}
	if i.Enabled && !was.Enabled {
		q += `, enabled_at = ?`
	}
	q += ` WHERE id = ? AND port_override IS ? AND tls_server_name_override = ? AND public_port = ? AND reality_target_override = ? AND enabled = ? AND direct_in_subscriptions = ? AND spec_version = ?`
	args := []any{accNullPort(i.PortOverride), i.TLSServerNameOverride, i.PublicPort, i.RealityTargetOverride, accBool(i.Enabled), accBool(i.DirectInSubscriptions), i.SpecVersion, unix(now)}
	if resetState {
		args = append(args, accBool(i.Enabled))
	}
	if i.Enabled && !was.Enabled {
		args = append(args, unix(now))
	}
	args = append(args, i.ID, accNullPort(was.PortOverride), was.TLSServerNameOverride, was.PublicPort, was.RealityTargetOverride, accBool(was.Enabled), accBool(was.DirectInSubscriptions), was.SpecVersion)
	res, err := a.s.W.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var one int
		err := a.s.W.QueryRowContext(ctx, `SELECT 1 FROM inbound WHERE id = ?`, i.ID).Scan(&one) // the writer: the row just read there
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return ErrAccessVersion
	}
	return nil
}

// SetInboundBuildError records that the inbound's desired spec could not be built (corrupt profile,
// unreadable secrets) so the node page shows it: state failed and last_error text. It writes only when
// that is news, because the desired state is recomputed on every change and stats tick.
func (a Access) SetInboundBuildError(ctx context.Context, id, msg string, now time.Time) error {
	msg = Clip(msg, 512)
	_, err := a.s.W.ExecContext(ctx,
		`UPDATE inbound SET state = 'failed', last_error = ?, updated_at = ?
		 WHERE id = ? AND enabled = 1 AND (state <> 'failed' OR last_error <> ?)`, msg, unix(now), id, msg)
	return err
}

// RetainedKeyAAD is the vault AAD of a retained server key: bound to the pair, not to the inbound that is gone.
func RetainedKeyAAD(profileID, nodeID string) string {
	return "awg_retained_key:" + profileID + ":" + nodeID
}

// AccessRetainedKey is the server key of a (profile, node) whose inbound was removed. StateEnc is the vault blob
// under RetainedKeyAAD.
type AccessRetainedKey struct {
	StateEnc   []byte
	PublicJSON string
}

// RetainedKey returns the retained server key of the pair, or ErrNotFound.
func (a Access) RetainedKey(ctx context.Context, profileID, nodeID string) (AccessRetainedKey, error) {
	var k AccessRetainedKey
	err := a.s.W.QueryRowContext(ctx, // the writer: a delete just before must be visible
		`SELECT state_enc, public_json FROM awg_retained_key WHERE profile_id = ? AND node_id = ?`, profileID, nodeID).
		Scan(&k.StateEnc, &k.PublicJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	return k, err
}

// DeleteInbound removes an inbound. With retain set and key material on the inbound, the key moves to
// awg_retained_key in the same transaction (replacing an older row of the pair, unless the node is retired):
// retain turns the inbound's vault blob into the blob for RetainedKeyAAD, and returns nil to keep nothing (an
// unreadable key must not make the inbound undeletable).
func (a Access) DeleteInbound(ctx context.Context, id string, now time.Time, retain func(stateEnc []byte, profileID, nodeID string) ([]byte, error)) error {
	for range 8 { // the guard pins what retain saw; a change in between starts over
		var profileID, nodeID, public, protocol string
		var enc []byte
		err := a.s.W.QueryRowContext(ctx, `SELECT i.profile_id, i.node_id, i.plugin_state_enc, i.plugin_public_json, p.protocol
			FROM inbound i JOIN profile p ON p.id = i.profile_id WHERE i.id = ?`, id).
			Scan(&profileID, &nodeID, &enc, &public, &protocol)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		stmts := []Stmt{guard(`EXISTS (SELECT 1 FROM inbound WHERE id = ? AND profile_id = ? AND node_id = ?
			AND plugin_state_enc IS ? AND plugin_public_json = ?)
			AND EXISTS (SELECT 1 FROM profile WHERE id = ? AND protocol = ?)`, id, profileID, nodeID, enc, public, profileID, protocol)}
		if retain != nil && len(enc) > 0 {
			kept, err := retain(enc, profileID, nodeID)
			if err != nil {
				return err
			}
			if len(kept) > 0 {
				stmts = append(stmts, Stmt{Query: `INSERT OR REPLACE INTO awg_retained_key (profile_id, node_id, state_enc, public_json, created_at)
					 SELECT ?1, ?2, ?3, ?4, ?5 WHERE EXISTS (SELECT 1 FROM node WHERE id = ?2 AND state <> 'retired')`,
					Args: []any{profileID, nodeID, kept, accPublicJSON(public), unix(now)}})
			}
		}
		stmts = append(stmts, Stmt{Query: `INSERT OR REPLACE INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol)
			VALUES (?, ?, ?)`, Args: []any{nodeID, id, protocol}})
		stmts = append(stmts, Stmt{Query: `DELETE FROM inbound WHERE id = ?`, Args: []any{id}})
		if _, err := a.s.batch(ctx, stmts...); errors.Is(err, errGuard) {
			continue
		} else if err != nil {
			return err
		}
		return nil
	}
	return ErrConflict
}

// RemoveProfileInbounds removes the inbounds of a profile on the given nodes in one transaction and returns them; a node
// that does not carry the profile is skipped. With deleteProfile the profile goes in the same transaction: every inbound on a
// live node must be among the removed ones, while inbounds left on retired nodes are not deployments and are cleaned with it,
// else ErrAccessInUse and nothing changes. Without it retain parks the server key of a per-device (AWG) inbound for the pair,
// as DeleteInbound does. ErrNotFound: no such profile; ErrConflict: the inbounds of the profile kept changing while this ran.
func (a Access) RemoveProfileInbounds(ctx context.Context, profileID string, nodeIDs []string, deleteProfile bool, now time.Time,
	retain func(stateEnc []byte, profileID, nodeID string) ([]byte, error)) ([]AccessInbound, error) {
	for range 8 { // the guards pin what was read; a change in between starts over
		var protocol string
		if err := a.s.W.QueryRowContext(ctx, `SELECT protocol FROM profile WHERE id = ?`, profileID).Scan(&protocol); errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		} else if err != nil {
			return nil, err
		}
		all, err := a.InboundsOfProfile(ctx, profileID)
		if err != nil {
			return nil, err
		}
		retired, err := a.retiredNodeIDs(ctx)
		if err != nil {
			return nil, err
		}
		var selected, extras []AccessInbound
		var liveAll, liveSelected int
		for _, in := range all {
			chosen := slices.Contains(nodeIDs, in.NodeID)
			if retired[in.NodeID] {
				switch {
				case chosen:
					selected = append(selected, in)
				case deleteProfile:
					extras = append(extras, in) // cleaned with the profile, never counted as removed from a chosen node
				}
				continue
			}
			liveAll++
			if chosen {
				selected = append(selected, in)
				liveSelected++
			}
		}
		if deleteProfile && liveSelected != liveAll {
			return nil, ErrAccessInUse
		}
		removed := selected
		if deleteProfile {
			removed = append(append([]AccessInbound(nil), selected...), extras...)
		}
		stmts := []Stmt{guard(`EXISTS (SELECT 1 FROM profile WHERE id = ? AND protocol = ?)
			AND (SELECT count(*) FROM inbound WHERE profile_id = ?) = ?`, profileID, protocol, profileID, len(all))}
		for _, in := range removed {
			var enc []byte
			var public string
			if err := a.s.W.QueryRowContext(ctx, `SELECT plugin_state_enc, plugin_public_json FROM inbound WHERE id = ?`, in.ID).Scan(&enc, &public); errors.Is(err, sql.ErrNoRows) {
				stmts = nil // gone since the list was read
				break
			} else if err != nil {
				return nil, err
			}
			if retain != nil && !deleteProfile && len(enc) > 0 {
				stmts = append(stmts, guard(`EXISTS (SELECT 1 FROM inbound WHERE id = ? AND plugin_state_enc IS ? AND plugin_public_json = ?)`, in.ID, enc, public))
				kept, err := retain(enc, profileID, in.NodeID)
				if err != nil {
					return nil, err
				}
				if len(kept) > 0 {
					stmts = append(stmts, Stmt{Query: `INSERT OR REPLACE INTO awg_retained_key (profile_id, node_id, state_enc, public_json, created_at)
						 SELECT ?1, ?2, ?3, ?4, ?5 WHERE EXISTS (SELECT 1 FROM node WHERE id = ?2 AND state <> 'retired')`,
						Args: []any{profileID, in.NodeID, kept, accPublicJSON(public), unix(now)}})
				}
			}
			stmts = append(stmts,
				Stmt{Query: `INSERT OR REPLACE INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol) VALUES (?, ?, ?)`, Args: []any{in.NodeID, in.ID, protocol}},
				Stmt{Query: `DELETE FROM inbound WHERE id = ?`, Args: []any{in.ID}})
		}
		if stmts == nil {
			continue
		}
		if deleteProfile {
			stmts = append(stmts, deleteProfileStmts(profileID, now)...)
		}
		if len(selected) == 0 && !deleteProfile {
			return nil, nil // nothing to do: a repeated call
		}
		if _, err := a.s.batch(ctx, stmts...); errors.Is(err, errGuard) {
			continue
		} else if err != nil {
			return nil, err
		}
		return selected, nil
	}
	return nil, ErrConflict
}

// retiredNodeIDs is the set of nodes a profile cannot be applied to any more.
func (a Access) retiredNodeIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := a.s.R.QueryContext(ctx, `SELECT id FROM node WHERE state = 'retired'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// AccessInboundFull is an inbound with its profile and node.
type AccessInboundFull struct {
	Inbound AccessInbound
	Profile AccessProfile
	Node    AccessNode
}

// InboundsFull returns every inbound joined with its profile and node, in the order they were created (rowid breaks a
// tie within a second); nodeID non-empty restricts it to one node. Retired nodes are excluded. This is the subscription's
// order, and the server names are numbered in it ("Germany", "Germany 2"): a server added later never takes the name
// of an older one. Deleting a server still renumbers the ones after it; a stored ordinal would keep them.
func (a Access) InboundsFull(ctx context.Context, nodeID string) ([]AccessInboundFull, error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT `+accInboundCols+`, `+accProfileCols+`, `+accNodeCols+`
		 FROM inbound i JOIN profile p ON p.id = i.profile_id JOIN node n ON n.id = i.node_id
		 WHERE n.state <> 'retired' AND (? = '' OR n.id = ?)
		 ORDER BY i.created_at, i.rowid`, nodeID, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessInboundFull
	for rows.Next() {
		f, err := scanAccessInboundFull(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// InboundsFullByIDs is InboundsFull for these inbounds, by id, in one query. Unlike InboundsFull it keeps retired nodes (as
// Inbound, Profile and Node read one by one do); an id with no inbound is absent from the result.
func (a Access) InboundsFullByIDs(ctx context.Context, ids []string) (map[string]AccessInboundFull, error) {
	out := make(map[string]AccessInboundFull, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT `+accInboundCols+`, `+accProfileCols+`, `+accNodeCols+`
		 FROM inbound i JOIN profile p ON p.id = i.profile_id JOIN node n ON n.id = i.node_id
		 WHERE i.id IN (SELECT value FROM json_each(?))`, accJSON(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		f, err := scanAccessInboundFull(rows)
		if err != nil {
			return nil, err
		}
		out[f.Inbound.ID] = f
	}
	return out, rows.Err()
}

func scanAccessInboundFull(r rowScanner) (AccessInboundFull, error) {
	values, err := scanRowValues(r, 47)
	if err != nil {
		return AccessInboundFull{}, err
	}
	inbound, err := scanAccessInbound(batchRow(values[:21]))
	if err != nil {
		return AccessInboundFull{}, err
	}
	profile, err := scanAccessProfile(batchRow(values[21:29]))
	if err != nil {
		return AccessInboundFull{}, err
	}
	node, err := scanAccessNode(batchRow(values[29:]))
	if err != nil {
		return AccessInboundFull{}, err
	}
	return AccessInboundFull{Inbound: inbound, Profile: profile, Node: node}, nil
}

// AccessGroup is an access group: a named set of profiles with an optional disabled-node set.
type AccessGroup struct {
	ID, Name        string
	ProfileIDs      []string
	DisabledNodeIDs []string
	UserCount       int // people whose main group it is
	// ExtraUserCount is the people who have it as an extra group (user_extra_group). Read by groups() only.
	ExtraUserCount int
	CreatedAt      time.Time
	DNSPresetID    string // "" = the instance default
	// Color is a tone of GroupTones, "" = none picked. CreateGroup fills in the least used tone when it is empty.
	Color string
}

// GroupGetsNode is the one rule of which nodes a group hands out: every node except the ones on its disabled list. A node the
// owner holds back (NodeShare) is on the list of every group that was not given it, groups made later included, so the rule has
// no case for it. Every reader of a group's nodes asks here (or, in SQL, uses accGroupGetsNode).
func GroupGetsNode(disabledNodeIDs []string, nodeID string) bool {
	return !slices.Contains(disabledNodeIDs, nodeID)
}

// GetsNode is GroupGetsNode for the group.
func (g AccessGroup) GetsNode(nodeID string) bool { return GroupGetsNode(g.DisabledNodeIDs, nodeID) }

// AccessGroups are the groups of one person: the main one first. The person gets what each of them hands out, pair by pair:
// profile P on node N comes from a group that holds P and gets N, the same group for both. The one rule of what a person is
// given asks Gives (in SQL the same rule is the granted pairs of DesiredCreds). A person in one group gets exactly what the
// group hands out.
type AccessGroups []AccessGroup

// Gives reports whether some group holds the profile and gets every one of the nodes: the node of the inbound and, for a twin
// served through a relay, its entry node as well, all through the same group.
func (gs AccessGroups) Gives(profileID string, nodeIDs ...string) bool {
	return slices.ContainsFunc(gs, func(g AccessGroup) bool {
		return slices.Contains(g.ProfileIDs, profileID) && !slices.ContainsFunc(nodeIDs, func(id string) bool { return !g.GetsNode(id) })
	})
}

// Holds reports whether some group holds the profile, wherever it is deployed.
func (gs AccessGroups) Holds(profileID string) bool {
	return slices.ContainsFunc(gs, func(g AccessGroup) bool { return slices.Contains(g.ProfileIDs, profileID) })
}

// ProfileIDs are the profiles of all the groups, sorted, each once.
func (gs AccessGroups) ProfileIDs() []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.ProfileIDs...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// GroupsOf picks the person's groups out of all groups by id: the main one first, then the extra ones. A group that is not in
// the map (it was deleted since the person was read) is skipped.
func GroupsOf(u AccessUser, byID map[string]AccessGroup) AccessGroups {
	out := make(AccessGroups, 0, 1+len(u.ExtraGroupIDs))
	for _, id := range append([]string{u.GroupID}, u.ExtraGroupIDs...) {
		if g, ok := byID[id]; ok {
			out = append(out, g)
		}
	}
	return out
}

// groupItem is one row of a group's profile list or disabled-node list: the group and the profile or node id.
type groupItem struct{ group, id string }

func scanGroupItem(r rowScanner) (groupItem, error) {
	var group, id sql.NullString
	if err := r.Scan(&group, &id); err != nil {
		return groupItem{}, err
	}
	return groupItem{group.String, id.String}, nil
}

// groupsWithLists fills the groups (in the order given) with their profile and disabled-node rows, which keep their order.
func groupsWithLists(groups []AccessGroup, profiles, disabled []groupItem) AccessGroups {
	idx := make(map[string]int, len(groups))
	for i := range groups {
		groups[i].ProfileIDs, groups[i].DisabledNodeIDs = []string{}, []string{}
		idx[groups[i].ID] = i
	}
	for _, p := range profiles {
		if i, ok := idx[p.group]; ok {
			groups[i].ProfileIDs = append(groups[i].ProfileIDs, p.id)
		}
	}
	for _, d := range disabled {
		if i, ok := idx[d.group]; ok {
			groups[i].DisabledNodeIDs = append(groups[i].DisabledNodeIDs, d.id)
		}
	}
	return groups
}

// accUserGroupIDs is the SQL list of the ids of one person's groups, the main one and the extra ones, where userExpr is the SQL
// of the person's id (a numbered placeholder, or a subquery of one: it is written twice, so it must not be a bare "?").
func accUserGroupIDs(userExpr string) string {
	return `SELECT group_id FROM user WHERE id = ` + userExpr + ` UNION ALL SELECT group_id FROM user_extra_group WHERE user_id = ` + userExpr
}

// UserGroups reads the person's groups, the main one first; ErrNotFound when the main group is gone.
func (a Access) UserGroups(ctx context.Context, u AccessUser) (AccessGroups, error) {
	all, err := a.groups(ctx, append([]string{u.GroupID}, u.ExtraGroupIDs...))
	if err != nil {
		return nil, err
	}
	byID := make(map[string]AccessGroup, len(all))
	for _, g := range all {
		byID[g.ID] = g
	}
	if _, ok := byID[u.GroupID]; !ok {
		return nil, ErrNotFound
	}
	return GroupsOf(u, byID), nil
}

// GroupTones is the palette of a group's colour, in the order the admin offers it and the order a new group takes the least
// used tone in (ties go to the earlier one). Sky and mint come last: they are also the Link and Keys chips.
var GroupTones = []string{"lavender", "sand", "sage", "rose", "sky", "mint"}

func accJSON(ids []string) string {
	if ids == nil {
		ids = []string{}
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// CreateGroup inserts a group with its profile set. ErrAccessExists on a name clash, ErrNotFound when a
// profile id does not exist.
func (a Access) CreateGroup(ctx context.Context, g AccessGroup) error {
	insert := Stmt{Query: `INSERT INTO user_group (id, name, created_at, dns_preset_id, color) VALUES (?, ?, ?, ?, ?)`,
		Args: []any{g.ID, g.Name, unix(g.CreatedAt), accNullStr(g.DNSPresetID), g.Color}}
	if g.Color == "" {
		values := make([]string, len(GroupTones))
		args := make([]any, 0, len(GroupTones)*2+4)
		for i, tone := range GroupTones {
			values[i] = "(?, ?)"
			args = append(args, tone, int64(i))
		}
		args = append(args, g.ID, g.Name, unix(g.CreatedAt), accNullStr(g.DNSPresetID))
		insert = Stmt{Query: `WITH tones(color, position) AS (VALUES ` + strings.Join(values, ",") + `)
			INSERT INTO user_group (id, name, created_at, dns_preset_id, color)
			SELECT ?, ?, ?, ?, (SELECT tones.color FROM tones
				ORDER BY (SELECT count(*) FROM user_group existing WHERE existing.color = tones.color), tones.position LIMIT 1)`, Args: args}
	}
	stmts := []Stmt{insert}
	stmts = append(stmts, accSetGroupProfileStmts(g.ID, g.ProfileIDs)...)
	stmts = append(stmts, accSetGroupDisabledNodeStmts(g.ID, g.DisabledNodeIDs)...)
	// a node the owner holds back is not given to a group made later
	stmts = append(stmts, Stmt{Query: `INSERT OR IGNORE INTO user_group_disabled_node (group_id, node_id)
		SELECT ?, id FROM node WHERE hold_new_groups = 1 AND state <> 'retired'`, Args: []any{g.ID}})
	_, err := a.s.batch(ctx, stmts...)
	switch {
	case accIsUnique(err):
		return ErrAccessExists
	case accIsFK(err):
		return ErrNotFound
	}
	return err
}

func accSetGroupProfileStmts(groupID string, profileIDs []string) []Stmt {
	stmts := []Stmt{{Query: `DELETE FROM user_group_profile WHERE group_id = ?`, Args: []any{groupID}}}
	for _, pid := range profileIDs {
		stmts = append(stmts, Stmt{Query: `INSERT OR IGNORE INTO user_group_profile (group_id, profile_id) VALUES (?, ?)`, Args: []any{groupID, pid}})
	}
	return stmts
}

func accSetGroupDisabledNodeStmts(groupID string, nodeIDs []string) []Stmt {
	stmts := []Stmt{{Query: `DELETE FROM user_group_disabled_node WHERE group_id = ?`, Args: []any{groupID}}}
	for _, nodeID := range nodeIDs {
		stmts = append(stmts, Stmt{Query: `INSERT OR IGNORE INTO user_group_disabled_node (group_id, node_id) VALUES (?, ?)`, Args: []any{groupID, nodeID}})
	}
	return stmts
}

// Groups returns all groups with their profile ids and user counts, ordered by name.
func (a Access) Groups(ctx context.Context) ([]AccessGroup, error) {
	return a.groups(ctx, nil)
}

// Group returns one group, or ErrNotFound.
func (a Access) Group(ctx context.Context, id string) (AccessGroup, error) {
	var ids []string
	if id != "" {
		ids = []string{id}
	}
	gs, err := a.groups(ctx, ids)
	if err != nil {
		return AccessGroup{}, err
	}
	if len(gs) == 0 {
		return AccessGroup{}, ErrNotFound
	}
	return gs[0], nil
}

// groups reads the groups with the given ids (every group when ids is empty), ordered by name.
func (a Access) groups(ctx context.Context, ids []string) ([]AccessGroup, error) {
	list := accJSON(ids)
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT g.id, g.name, g.created_at, (SELECT count(*) FROM user u WHERE u.group_id = g.id), g.dns_preset_id, g.color
		 FROM user_group g WHERE (json_array_length(?1) = 0 OR g.id IN (SELECT value FROM json_each(?1))) ORDER BY g.name`, list)
	if err != nil {
		return nil, err
	}
	var out []AccessGroup
	idx := map[string]int{}
	for rows.Next() {
		g, err := scanAccessGroup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		g.ProfileIDs = []string{}
		g.DisabledNodeIDs = []string{}
		idx[g.ID] = len(out)
		out = append(out, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	xrows, err := a.s.R.QueryContext(ctx,
		`SELECT group_id, count(*) FROM user_extra_group WHERE (json_array_length(?1) = 0 OR group_id IN (SELECT value FROM json_each(?1))) GROUP BY group_id`, list)
	if err != nil {
		return nil, err
	}
	for xrows.Next() {
		var gid string
		var n int
		if err := xrows.Scan(&gid, &n); err != nil {
			xrows.Close()
			return nil, err
		}
		if i, ok := idx[gid]; ok {
			out[i].ExtraUserCount = n
		}
	}
	xrows.Close()
	if err := xrows.Err(); err != nil {
		return nil, err
	}
	prow, err := a.s.R.QueryContext(ctx,
		`SELECT group_id, profile_id FROM user_group_profile WHERE (json_array_length(?1) = 0 OR group_id IN (SELECT value FROM json_each(?1))) ORDER BY profile_id`, list)
	if err != nil {
		return nil, err
	}
	defer prow.Close()
	for prow.Next() {
		var gid, pid string
		if err := prow.Scan(&gid, &pid); err != nil {
			return nil, err
		}
		if i, ok := idx[gid]; ok {
			out[i].ProfileIDs = append(out[i].ProfileIDs, pid)
		}
	}
	if err := prow.Err(); err != nil {
		prow.Close()
		return nil, err
	}
	prow.Close()
	drows, err := a.s.R.QueryContext(ctx,
		`SELECT group_id, node_id FROM user_group_disabled_node WHERE (json_array_length(?1) = 0 OR group_id IN (SELECT value FROM json_each(?1))) ORDER BY node_id`, list)
	if err != nil {
		return nil, err
	}
	defer drows.Close()
	for drows.Next() {
		var gid, nodeID string
		if err := drows.Scan(&gid, &nodeID); err != nil {
			return nil, err
		}
		if i, ok := idx[gid]; ok {
			out[i].DisabledNodeIDs = append(out[i].DisabledNodeIDs, nodeID)
		}
	}
	return out, drows.Err()
}

func scanAccessGroup(r rowScanner) (AccessGroup, error) {
	var g AccessGroup
	var id, name, dnsPresetID, color sql.NullString
	var created, userCount sql.NullInt64
	err := r.Scan(&id, &name, &created, &userCount, &dnsPresetID, &color)
	if err != nil {
		return AccessGroup{}, err
	}
	g.ID, g.Name, g.DNSPresetID, g.Color = id.String, name.String, dnsPresetID.String, color.String
	g.UserCount = int(userCount.Int64)
	if created.Valid {
		g.CreatedAt = fromUnix(created.Int64)
	}
	return g, nil
}

// UpdateGroup renames a group, replaces its profile set and/or its DNS preset, sets its colour (nil = unchanged, "" = none).
func (a Access) UpdateGroup(ctx context.Context, id string, name *string, profileIDs *[]string, dnsPresetID, color *string) error {
	return a.UpdateGroupWithDisabledNodes(ctx, id, name, profileIDs, dnsPresetID, color, nil, nil, nil)
}

// UpdateGroupWithDisabledNodes updates a group and optionally replaces its disabled node set. addProfiles and removeProfiles
// change the profile set by those ids alone (ErrNotFound for an added profile that does not exist).
func (a Access) UpdateGroupWithDisabledNodes(ctx context.Context, id string, name *string, profileIDs *[]string, dnsPresetID, color *string, disabledNodeIDs *[]string, addProfiles, removeProfiles []string) error {
	stmts := []Stmt{guard(`EXISTS (SELECT 1 FROM user_group WHERE id = ?)`, id)}
	if name != nil {
		stmts = append(stmts, Stmt{Query: `UPDATE user_group SET name = ? WHERE id = ?`, Args: []any{*name, id}})
	}
	if dnsPresetID != nil {
		stmts = append(stmts, Stmt{Query: `UPDATE user_group SET dns_preset_id = ? WHERE id = ?`, Args: []any{accNullStr(*dnsPresetID), id}})
	}
	if color != nil {
		stmts = append(stmts, Stmt{Query: `UPDATE user_group SET color = ? WHERE id = ?`, Args: []any{*color, id}})
	}
	if profileIDs != nil {
		stmts = append(stmts, accSetGroupProfileStmts(id, *profileIDs)...)
	}
	for _, pid := range removeProfiles {
		stmts = append(stmts, Stmt{Query: `DELETE FROM user_group_profile WHERE group_id = ? AND profile_id = ?`, Args: []any{id, pid}})
	}
	for _, pid := range addProfiles {
		stmts = append(stmts, Stmt{Query: `INSERT OR IGNORE INTO user_group_profile (group_id, profile_id) VALUES (?, ?)`, Args: []any{id, pid}})
	}
	if disabledNodeIDs != nil {
		stmts = append(stmts, accSetGroupDisabledNodeStmts(id, *disabledNodeIDs)...)
	}
	_, err := a.s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		return ErrNotFound
	}
	switch {
	case accIsUnique(err):
		return ErrAccessExists
	case accIsFK(err):
		return ErrNotFound
	}
	return err
}

// DeleteGroup removes a group without users; ErrAccessInUse otherwise. A non-empty moveTo first moves the group's
// users there, in the same transaction (ErrNotFound when that group does not exist).
func (a Access) DeleteGroup(ctx context.Context, id, moveTo string) error {
	var err error
	if moveTo == "" || moveTo == id {
		_, err = a.s.batch(ctx,
			guard(`EXISTS (SELECT 1 FROM user_group WHERE id = ?)
				AND NOT EXISTS (SELECT 1 FROM user WHERE group_id = ?)`, id, id),
			Stmt{Query: `DELETE FROM user_group WHERE id = ?`, Args: []any{id}},
		)
		if errors.Is(err, errGuard) {
			var groupExists, hasUsers int
			if readErr := a.s.R.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_group WHERE id = ?),
				EXISTS (SELECT 1 FROM user WHERE group_id = ?)`, id, id).Scan(&groupExists, &hasUsers); readErr != nil {
				return readErr
			}
			if hasUsers != 0 {
				return ErrAccessInUse
			}
			return ErrNotFound
		}
		return err
	}
	// The people of the group are the ones that have it as their main group; the ones that have it as an extra group just leave it
	// (their rows go with the group). A person that is moved to a group they already have as an extra group keeps it as the
	// main one only (user_extra_group never holds a person's main group): the extra row goes first.
	_, err = a.s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM user_group WHERE id = ?)`, id),
		Stmt{Query: `DELETE FROM user_extra_group WHERE group_id = ?1 AND user_id IN (SELECT id FROM user WHERE group_id = ?2)`, Args: []any{moveTo, id}},
		Stmt{Query: `UPDATE user SET group_id = ? WHERE group_id = ?`, Args: []any{moveTo, id}},
		Stmt{Query: `DELETE FROM user_group WHERE id = ?`, Args: []any{id}},
	)
	if errors.Is(err, errGuard) {
		return ErrNotFound
	}
	if accIsFK(err) {
		return ErrNotFound
	}
	return err
}
