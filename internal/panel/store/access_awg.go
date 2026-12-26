package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Queries of the AWG devices: one device = one peer of ONE profile, its tunnel address
// handed out by the IPAM below. Both backends read a candidate index, then use an atomic guarded write and retry if
// another writer took it first.

// awgQuarantine is how long a released peer index is kept out of circulation: an old client may still use the
// address it was given.
const awgQuarantine = 24 * time.Hour

// awgTakenSQL is the one definition of the peer indexes of profile ?1 that are not free at cutoff ?2 for the person user (an
// SQL expression, an empty string for nobody): live device peers, quarantined ones, and the synthetic checker's credentials. An index in quarantine
// that was the person's own is free to them again: the quarantine keeps an address an old client may still use from other
// people, and without this one person who makes and removes devices would use up the network for everybody. Only live device
// peers have a unique index behind them, so every allocation reads its candidate from this and guards its write with
// "?3 NOT IN (awgTakenSQL)". A rotation keeps the device's own index and does not allocate. The live and the released peers are
// read apart because each has a partial index: an OR of the two reads the peers of every profile.
func awgTakenSQL(user string) string {
	return `
	SELECT ap.idx FROM awg_peer ap WHERE ap.profile_id = ?1 AND ap.released_at = 0
	UNION
	SELECT ap.idx FROM awg_peer ap WHERE ap.profile_id = ?1 AND ap.released_at > 0 AND ap.released_at > ?2
	   AND NOT EXISTS (SELECT 1 FROM device_credential own WHERE own.id = ap.credential_id AND own.user_id = ` + user + `)
	UNION
	SELECT c.awg_idx FROM health_probe_cred c JOIN inbound i ON i.id = c.inbound_id
	 WHERE i.profile_id = ?1 AND c.awg_idx > 0`
}

func awgPurgeExpiredStmt(profileID string, cutoff int64) Stmt {
	return Stmt{Query: `DELETE FROM awg_peer WHERE profile_id = ? AND released_at > 0 AND released_at <= ?`, Args: []any{profileID, cutoff}}
}

func awgInsertPeerStmt(credID, profileID string, idx int, publicKey string, createdAt time.Time) Stmt {
	return Stmt{Query: `INSERT INTO awg_peer (credential_id, profile_id, idx, public_key, created_at) VALUES (?, ?, ?, ?, ?)`,
		Args: []any{credID, profileID, int64(idx), publicKey, unix(createdAt)}}
}

// AWGHwidHash is the hwid_hash of an AWG device: NULL belongs to the implicit per-user device (one per user, a
// unique index), so an explicit device gets a synthetic hash that never equals the hash of a real HWID header.
func AWGHwidHash(deviceID string) []byte {
	h := sha256.Sum256([]byte("awg:" + deviceID))
	return h[:]
}

func accPublicJSON(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

// AccessLimitError is returned when the user already has as many devices as the limit allows. Limit is the ceiling that was
// reached (twice the user's limit for a HWID in TRACK mode); Mode is the link-device mode it was decided under ("" for a key).
type AccessLimitError struct {
	Used, Limit int
	Mode        string
	WasIdle     bool
}

func (e *AccessLimitError) Error() string { return fmt.Sprintf("device limit %d/%d", e.Used, e.Limit) }

// ErrAccessSubnetFull is returned when the client network of a profile has no free peer index.
var ErrAccessSubnetFull = errors.New("store: subnet full")

// AWGIssue makes the credential of one peer once its index is known: it fills ID, Protocol, SecretEnc and
// DataJSON (the store sets the owner, the profile and the epoch) and returns the peer's public key. It runs once per
// attempt between the candidate read and guarded write, so it must not access the database. Treat its result as
// provisional: do not keep it; only credentials returned by the store after commit or read back from the store are real.
type AWGIssue func(idx int) (cred AccessCred, publicKey string, err error)

// AWGDeviceAdd describes a new AWG device.
type AWGDeviceAdd struct {
	Device    AccessDevice // ID, UserID, Platform, Model, CreatedAt
	ProfileID string
	MaxIdx    int    // the largest peer index of the profile's client network
	Route     string // the key's route (device.awg_route): "" or awg's ru-direct; the caller has checked it
	Limit     int    // the user's device limit
}

func accMapErr(err error) error {
	switch {
	case accIsUnique(err):
		return ErrAccessExists
	case accIsFK(err):
		return ErrNotFound
	}
	return err
}

// AddAWGDevice inserts an AWG device with its credential and peer: limit check, index, credential and rows in one
// guarded batch. It returns the peer index. *AccessLimitError when the user has Limit devices already,
// ErrAccessSubnetFull when the network is used up, ErrNotFound when the user or profile is gone.
func (a Access) AddAWGDevice(ctx context.Context, add AWGDeviceAdd, now time.Time, issue AWGIssue) (int, error) {
	cutoff := unix(now.Add(-awgQuarantine))
	var idx int
	_, err := a.s.retryGuarded(ctx, func() ([]Stmt, error) {
		idx = 0
		var used int
		if err := a.s.R.QueryRowContext(ctx,
			accLimitDevices("?1", "?2"), add.Device.UserID, unix(now)).Scan(&used); err != nil {
			return nil, accMapErr(err)
		}
		if used >= add.Limit {
			return nil, &AccessLimitError{Used: used, Limit: add.Limit}
		}
		candidate, err := a.awgAllocIdxRead(ctx, add.ProfileID, add.Device.UserID, add.MaxIdx, cutoff)
		if err != nil {
			return nil, accMapErr(err)
		}
		idx = candidate
		var epoch int64
		if err := a.s.R.QueryRowContext(ctx, `SELECT critical_epoch FROM profile WHERE id = ?`, add.ProfileID).Scan(&epoch); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, accMapErr(err)
		}
		cred, publicKey, err := issue(idx)
		if err != nil {
			return nil, accMapErr(err)
		}
		device := add.Device
		device.AWG, device.CreatedAt = true, now
		cred.DeviceID, cred.UserID, cred.ProfileID, cred.ConfigEpoch, cred.CreatedAt = device.ID, device.UserID, add.ProfileID, epoch, now
		guardSQL := `(
			(` + accLimitDevices("?4", "?7") + `) < ?5
			AND EXISTS (SELECT 1 FROM profile WHERE id = ?1 AND critical_epoch = ?6)
			AND ?3 NOT IN (` + awgTakenSQL("?4") + `)
		)`
		stmts := []Stmt{
			guard(guardSQL, add.ProfileID, cutoff, int64(idx), device.UserID, int64(add.Limit), epoch, unix(now)),
			awgPurgeExpiredStmt(add.ProfileID, cutoff),
			accInsertDeviceStmt(device),
		}
		stmts = append(stmts, accInsertCredStmts([]AccessCred{cred})...)
		stmts = append(stmts, awgInsertPeerStmt(cred.ID, add.ProfileID, idx, publicKey, now))
		if add.Route != "" {
			stmts = append(stmts, Stmt{Query: `UPDATE device SET awg_route = ? WHERE id = ?`, Args: []any{add.Route, device.ID}})
		}
		return stmts, nil
	})
	if err != nil {
		return 0, accMapErr(err)
	}
	return idx, nil
}

// awgAllocIdxRead picks a free peer index of the profile for the person userID ("": for nobody, the synthetic checker).
func (a Access) awgAllocIdxRead(ctx context.Context, profileID, userID string, maxIdx int, cutoff int64) (int, error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT idx FROM (`+awgTakenSQL("?3")+`) taken ORDER BY idx`, profileID, cutoff, userID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	taken := map[int]bool{}
	for rows.Next() {
		var idx int
		if err := rows.Scan(&idx); err != nil {
			return 0, err
		}
		taken[idx] = true
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	next := nextAWGIndex(taken, maxIdx)
	if next == 0 {
		return 0, ErrAccessSubnetFull
	}
	return next, nil
}

// RotateAWGDevice replaces a live AWG credential while keeping its peer index (and tunnel address). A guarded batch
// revokes the old credential and peer before inserting the new pair. It returns the device's user. ErrNotFound when
// there is no such live AWG device, *AccessLimitError while it is parked: the old key stays then.
func (a Access) RotateAWGDevice(ctx context.Context, deviceID string, now time.Time, issue AWGIssue) (string, error) {
	var resultUserID string
	_, err := a.s.retryGuarded(ctx, func() ([]Stmt, error) {
		resultUserID = ""
		var userID, oldCred, profileID string
		var idx int
		var parkedAt int64
		err := a.s.R.QueryRowContext(ctx,
			`SELECT d.user_id, c.id, c.profile_id, ap.idx, d.parked_at FROM device d
				 JOIN device_credential c ON c.device_id = d.id AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
				 JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
				 WHERE d.id = ? AND d.revoked_at IS NULL AND d.kind = 'key' ORDER BY c.created_at, c.id LIMIT 1`, deviceID).
			Scan(&userID, &oldCred, &profileID, &idx, &parkedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, accMapErr(err)
		}
		resultUserID = userID
		if parkedAt != 0 {
			if err := a.ParkedDevice(ctx, deviceID, now); err != nil {
				return nil, err
			}
		}

		var epoch int64
		if err := a.s.R.QueryRowContext(ctx, `SELECT critical_epoch FROM profile WHERE id = ?`, profileID).Scan(&epoch); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, accMapErr(err)
		}
		cred, publicKey, err := issue(idx)
		if err != nil {
			return nil, accMapErr(err)
		}
		cred.DeviceID, cred.UserID, cred.ProfileID, cred.ConfigEpoch, cred.CreatedAt = deviceID, userID, profileID, epoch, now

		// The device keeps its own index: the guard proves it still holds it live through the old credential. The index
		// is not checked against awgTakenSQL, which also lists this device's own quarantined peers of earlier rotations.
		guardSQL := `EXISTS (
			SELECT 1 FROM device d
			JOIN device_credential c ON c.device_id = d.id AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
			JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
			WHERE d.id = ? AND d.user_id = ? AND d.revoked_at IS NULL AND d.parked_at = 0 AND d.kind = 'key'
			AND c.id = ? AND c.profile_id = ? AND ap.idx = ?
			AND NOT EXISTS (
				SELECT 1 FROM device_credential c2
				JOIN awg_peer ap2 ON ap2.credential_id = c2.id AND ap2.released_at = 0
				WHERE c2.device_id = d.id AND c2.revoked_at IS NULL AND c2.profile_id IS NOT NULL AND c2.path = ''
				AND (c2.created_at < c.created_at OR (c2.created_at = c.created_at AND c2.id < c.id))
			)
		) AND EXISTS (SELECT 1 FROM profile WHERE id = ? AND critical_epoch = ?)`
		stmts := []Stmt{
			guard(guardSQL, deviceID, userID, oldCred, profileID, int64(idx), profileID, epoch),
			{Query: `UPDATE device_credential SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, Args: []any{unix(now), oldCred}},
			{Query: `UPDATE awg_peer SET released_at = ? WHERE credential_id = ? AND released_at = 0`, Args: []any{unix(now), oldCred}},
			{Query: `UPDATE awg_peer SET released_at = ? WHERE released_at = 0 AND credential_id IN
				(SELECT id FROM device_credential WHERE device_id = ? AND protocol = 'awg' AND path <> '' AND revoked_at IS NULL)`, Args: []any{unix(now), deviceID}},
			{Query: `UPDATE device_credential SET revoked_at = ? WHERE device_id = ? AND protocol = 'awg' AND path <> '' AND revoked_at IS NULL`, Args: []any{unix(now), deviceID}},
		}
		stmts = append(stmts, accInsertCredStmts([]AccessCred{cred})...)
		stmts = append(stmts, awgInsertPeerStmt(cred.ID, profileID, idx, publicKey, now))
		return stmts, nil
	})
	if err != nil {
		return resultUserID, accMapErr(err)
	}
	return resultUserID, nil
}

// EnsureKeyPathCred gives a static AWG device one peer for the IPv6 entry or a relay entry of its profile. The direct key must
// still be live, and the entry or the relay is checked in the guarded insert so a concurrent change cannot leave a new orphan
// path key behind.
func (a Access) EnsureKeyPathCred(ctx context.Context, deviceID, profileID, path string, maxIdx int, now time.Time, issue AWGIssue) (AccessCred, bool, error) {
	if deviceID == "" || profileID == "" || (path != PathIPv6 && !IsRelayPath(path)) || path == relayPathPre || issue == nil {
		return AccessCred{}, false, errors.New("store: invalid AWG path credential request")
	}
	cutoff := unix(now.Add(-awgQuarantine))
	var result AccessCred
	created := false
	_, err := a.s.retryGuarded(ctx, func() ([]Stmt, error) {
		result, created = AccessCred{}, false
		var existing []AccessCred
		var device awgPathDeviceState
		var taken []awgTakenIndex
		r := reads{}
		r.add(appendRows(&existing, scanAWGPathCred), awgPathCredsSQL+` AND c.profile_id = ? AND c.path = ?`, deviceID, profileID, path)
		r.add(oneRow(&device, scanAWGPathDeviceState), `SELECT coalesce(d.user_id, '') AS user_id, coalesce(p.critical_epoch, 0) AS epoch,
			CASE WHEN d.id IS NOT NULL
				AND EXISTS (SELECT 1 FROM device_credential c JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
					WHERE c.device_id = d.id AND c.protocol = 'awg' AND c.profile_id = p.id AND c.path = '' AND c.revoked_at IS NULL)
				AND `+awgPathExistsSQL("p.id", "?3")+`
				THEN 1 ELSE 0 END AS eligible
			FROM (SELECT 1) AS anchor
			LEFT JOIN device d ON d.id = ?2 AND d.kind = 'key' AND d.revoked_at IS NULL
			LEFT JOIN profile p ON p.id = ?1`, profileID, deviceID, path)
		r.add(appendRows(&taken, scanAWGTakenIndex), `SELECT ?1 AS profile_id, taken.idx FROM (`+awgTakenSQL(`(SELECT user_id FROM device WHERE id = ?3)`)+`) taken`, profileID, cutoff, deviceID)
		if err := r.run(ctx, a.s); err != nil {
			return nil, accMapErr(err)
		}
		if device.Eligible == 0 || device.UserID == "" {
			return nil, ErrNotFound
		}
		if len(existing) > 0 {
			result = existing[0]
			return nil, nil
		}
		occupied := make(map[int]bool, len(taken))
		for _, row := range taken {
			occupied[row.Index] = true
		}
		idx := nextAWGIndex(occupied, maxIdx)
		if idx == 0 {
			return nil, ErrAccessSubnetFull
		}
		cred, publicKey, err := issue(idx)
		if err != nil {
			return nil, accMapErr(err)
		}
		cred.DeviceID, cred.UserID, cred.ProfileID, cred.Path, cred.ConfigEpoch, cred.CreatedAt = deviceID, device.UserID, profileID, path, device.Epoch, now
		guardSQL := `EXISTS (SELECT 1 FROM device d
			JOIN device_credential c ON c.device_id = d.id AND c.protocol = 'awg' AND c.profile_id = ?1 AND c.path = '' AND c.revoked_at IS NULL
			JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
			WHERE d.id = ?7 AND d.user_id = ?4 AND d.kind = 'key' AND d.revoked_at IS NULL)
			AND EXISTS (SELECT 1 FROM profile WHERE id = ?1 AND critical_epoch = ?5)
			AND ` + awgPathExistsSQL("?1", "?6") + `
			AND NOT EXISTS (SELECT 1 FROM device_credential WHERE device_id = ?7 AND profile_id = ?1 AND path = ?6 AND revoked_at IS NULL)
			AND CAST(?3 AS INTEGER) NOT IN (` + awgTakenSQL("?4") + `)`
		stmts := []Stmt{
			guard(guardSQL, profileID, cutoff, int64(idx), device.UserID, device.Epoch, path, deviceID),
			awgPurgeExpiredStmt(profileID, cutoff),
		}
		stmts = append(stmts, accInsertCredStmts([]AccessCred{cred})...)
		stmts = append(stmts, awgInsertPeerStmt(cred.ID, profileID, idx, publicKey, now))
		result, created = cred, true
		return stmts, nil
	})
	if err != nil {
		return AccessCred{}, false, accMapErr(err)
	}
	return result, created, nil
}

// awgPathCredsSQL reads the live relay keys of a device (the first ?); a caller narrows it with AND.
const awgPathCredsSQL = `SELECT c.id, c.device_id, c.user_id, c.protocol, coalesce(c.profile_id, ''), c.path,
	c.secret_enc, coalesce(c.data_json, ''), c.config_epoch, c.created_at
	FROM device_credential c WHERE c.device_id = ? AND c.protocol = 'awg' AND c.path <> '' AND c.revoked_at IS NULL`

type awgPathDeviceState struct {
	UserID   string
	Epoch    int64
	Eligible int64
}

func scanAWGPathDeviceState(r rowScanner) (awgPathDeviceState, error) {
	var value awgPathDeviceState
	err := r.Scan(&value.UserID, &value.Epoch, &value.Eligible)
	return value, err
}

func scanAWGPathCred(r rowScanner) (AccessCred, error) {
	var value AccessCred
	var createdAt int64
	err := r.Scan(&value.ID, &value.DeviceID, &value.UserID, &value.Protocol, &value.ProfileID, &value.Path,
		&value.SecretEnc, &value.DataJSON, &value.ConfigEpoch, &createdAt)
	value.CreatedAt = fromUnix(createdAt)
	return value, err
}

// The names of the ways to a server. They are in the database (a path credential of an AmneziaWG key) and in the client API, so
// their values never change; awgPathExistsSQL spells the same two prefixes inside its SQL.
const (
	PathDirect   = "direct" // SubServer.PathKey of the server itself; its credentials hold "" as the path
	PathIPv6     = "ipv6"
	relayPathPre = "relay:"
)

// RelayPath is the path through the relay whose entry is the node entryNodeID.
func RelayPath(entryNodeID string) string { return relayPathPre + entryNodeID }

// IsRelayPath says whether path goes through a relay entry.
func IsRelayPath(path string) bool { return strings.HasPrefix(path, relayPathPre) }

// AWGImplicitWant asks for an AWG credential of one profile on the request's link device.
type AWGImplicitWant struct {
	ProfileID string
	Path      string // "" is direct; extra paths are PathIPv6 or RelayPath(entry node id)
	MaxIdx    int
	Issue     AWGIssue
}

// AWGPathFull names a skipped path credential whose profile has no free peer address.
type AWGPathFull struct {
	ProfileID string
	Path      string
}

// AWGPathFailure records a relay key that could not be issued without failing the direct credentials in the same request.
type AWGPathFailure struct {
	ProfileID string
	Path      string
	Err       error
}

func awgWantKey(profileID, path string) string { return profileID + "\x00" + path }

// awgPathExistsSQL checks the kind of extra AWG path while its credential is issued. An IPv6 path needs a live inbound whose
// configured entry is on; a relay path needs the matching relay row.
func awgPathExistsSQL(profileExpr, pathExpr string) string {
	return `((` + pathExpr + ` = 'ipv6' AND EXISTS (
		SELECT 1 FROM inbound i JOIN node n ON n.id = i.node_id
		WHERE i.profile_id = ` + profileExpr + ` AND i.enabled = 1 AND i.state IN ('pending', 'active')
		AND n.state = 'active' AND n.ipv6_entry <> ''
	)) OR (` + pathExpr + ` GLOB 'relay:*' AND EXISTS (
		SELECT 1 FROM relay r JOIN inbound i ON i.id = r.inbound_id
		WHERE i.profile_id = ` + profileExpr + ` AND 'relay:' || r.via_node_id = ` + pathExpr + `
	)))`
}

type accessProfileEpoch struct {
	ID    string
	Epoch int64
}

func scanAccessProfileEpoch(r rowScanner) (accessProfileEpoch, error) {
	var value accessProfileEpoch
	err := r.Scan(&value.ID, &value.Epoch)
	return value, err
}

type awgTakenIndex struct {
	ProfileID string
	Index     int
}

func scanAWGTakenIndex(r rowScanner) (awgTakenIndex, error) {
	var value awgTakenIndex
	err := r.Scan(&value.ProfileID, &value.Index)
	return value, err
}

type awgPathRelay struct {
	Key    string
	Exists bool
}

func scanAWGPathRelay(r rowScanner) (awgPathRelay, error) {
	var value awgPathRelay
	var profileID, path string
	err := r.Scan(&profileID, &path, &value.Exists)
	value.Key = awgWantKey(profileID, path)
	return value, err
}

type awgDeviceProfile struct {
	Device  AccessAWGDevice
	Profile AccessProfile
}

func scanAWGDeviceProfile(r rowScanner) (awgDeviceProfile, error) {
	device, profile, err := scanAWGDeviceWithProfile(r)
	return awgDeviceProfile{Device: device, Profile: profile}, err
}

// EnsureLinkAWGCreds gives the request's link device (dev.HWIDHash, nil for the shared one) an AWG credential for every
// wanted profile that it has none for, and returns the device's full live credential set plus the credentials it added.
// A subscription in the Mihomo format carries AmneziaWG proxies, so the device that fetches it needs a peer per profile.
// A device that does not exist is born here, as in EnsureLinkDevice (the person with only the AmneziaVPN access and a
// HWID-reporting Mihomo app has no other credential to be born with): taken over from the shared device, or new under the
// ceiling of the stored mode (*AccessLimitError at it, ErrAccessBlocked, ErrNoSharedDevice: see linkDeviceState.birth);
// limit is the user's device limit. No existing device or credential is replaced to make room.
func (a Access) EnsureLinkAWGCreds(ctx context.Context, dev AccessDevice, limit int, now time.Time, want []AWGImplicitWant) (LinkDeviceResult, error) {
	return a.ensureLinkAWGCreds(ctx, dev, limit, now, nil, want, false)
}

// EnsureEnrolledLinkDevice fills an already enrolled link device with ordinary and per-profile credentials in one guarded
// write batch. The key hash, and that the device is still enrolled under the user's current link, are checked again in the
// batch, so a concurrent leave, block, re-key or link rotation cannot issue credentials to a stale request (ErrAccessExists).
// Basic link issuance keeps its key_hash IS NULL guards.
func (a Access) EnsureEnrolledLinkDevice(ctx context.Context, dev AccessDevice, now time.Time, issue LinkIssue, want []AWGImplicitWant, limits ...int) (LinkDeviceResult, error) {
	if dev.ID == "" || dev.UserID == "" || len(dev.HWIDHash) != sha256.Size || len(dev.KeyHash) != sha256.Size || issue == nil {
		return LinkDeviceResult{}, errors.New("store: invalid enrolled link device")
	}
	limit := 0
	if len(limits) > 0 {
		limit = limits[0]
	}
	return a.ensureLinkAWGCreds(ctx, dev, limit, now, issue, want, true)
}

func (a Access) ensureLinkAWGCreds(ctx context.Context, dev AccessDevice, limit int, now time.Time, issue LinkIssue, want []AWGImplicitWant, enrolled bool) (LinkDeviceResult, error) {
	if len(want) == 0 && issue == nil {
		return LinkDeviceResult{}, nil
	}
	userID := dev.UserID
	profileIDs := make([]string, 0, len(want))
	seen := map[string]bool{}
	for _, w := range want {
		if w.ProfileID != "" && !seen[w.ProfileID] {
			seen[w.ProfileID] = true
			profileIDs = append(profileIDs, w.ProfileID)
		}
	}
	if len(profileIDs) == 0 && issue == nil {
		return LinkDeviceResult{}, nil
	}
	cutoff := unix(now.Add(-awgQuarantine))
	var result LinkDeviceResult
	results, err := a.s.retryGuarded(ctx, func() ([]Stmt, error) {
		result = LinkDeviceResult{}
		var st linkDeviceState
		var profileEpochs []accessProfileEpoch
		var taken []awgTakenIndex
		var pathRelays []awgPathRelay
		var linkCurrent int // enrolled: 1 while the device was enrolled under the user's current link
		r := reads{}
		st.add(&r, userID, dev.HWIDHash, now)
		if enrolled {
			r.add(oneRow(&linkCurrent, scanCount), `SELECT count(*) AS n FROM device d JOIN user u ON u.id = d.user_id WHERE d.id = ? AND d.enrol_token_hash = u.sub_token_hash`, dev.ID)
		}
		r.add(appendRows(&profileEpochs, scanAccessProfileEpoch), `SELECT id, critical_epoch FROM profile WHERE id IN (SELECT value FROM json_each(?))`, accJSON(profileIDs))
		for _, profileID := range profileIDs {
			r.add(appendRows(&taken, scanAWGTakenIndex), `SELECT ?1 AS profile_id, taken.idx FROM (`+awgTakenSQL("?3")+`) taken`, profileID, cutoff, userID)
		}
		type pathWant struct {
			ProfileID string `json:"profile_id"`
			Path      string `json:"path"`
		}
		var pathWants []pathWant
		seenPaths := map[string]bool{}
		for _, w := range want {
			if w.Path == "" {
				continue
			}
			key := awgWantKey(w.ProfileID, w.Path)
			if seenPaths[key] {
				continue
			}
			seenPaths[key] = true
			pathWants = append(pathWants, pathWant{ProfileID: w.ProfileID, Path: w.Path})
		}
		if len(pathWants) > 0 {
			encoded, err := json.Marshal(pathWants)
			if err != nil {
				return nil, err
			}
			r.add(appendRows(&pathRelays, scanAWGPathRelay), `SELECT json_extract(wanted.value, '$.profile_id') AS profile_id,
				json_extract(wanted.value, '$.path') AS path,
				`+awgPathExistsSQL(`json_extract(wanted.value, '$.profile_id')`, `json_extract(wanted.value, '$.path')`)+` AS path_exists
				FROM json_each(?) AS wanted`, string(encoded))
		}
		if err := r.run(ctx, a.s); err != nil {
			return nil, accMapErr(err)
		}
		if len(st.userIDs) == 0 {
			return nil, ErrNotFound
		}
		epochs := make(map[string]int64, len(profileEpochs))
		for _, profile := range profileEpochs {
			epochs[profile.ID] = profile.Epoch
		}
		occupied := make(map[string]map[int]bool, len(profileIDs))
		for _, profileID := range profileIDs {
			occupied[profileID] = map[int]bool{}
		}
		for _, row := range taken {
			occupied[row.ProfileID][row.Index] = true
		}
		pathExists := make(map[string]bool, len(pathRelays))
		for _, row := range pathRelays {
			pathExists[row.Key] = row.Exists
		}
		own := linkDeviceSnapshotOf(st.own)
		result.Device, result.Creds = own.Device, own.Creds
		var b linkBirth
		var err error
		if enrolled {
			mode := LinkModeOf(st.mode)
			if own.Device.ID == dev.ID && own.Device.Idle && len(own.Device.Protocols) > 0 && limit > 0 && mode != LinkModeTrack && st.used >= limit {
				return nil, &AccessLimitError{Used: st.used, Limit: limit, Mode: mode, WasIdle: true}
			}
			b, err = st.enrolled(dev, linkCurrent == 1)
		} else {
			fresh := dev
			fresh.ID = "" // the template's id may be that of a device revoked since: a new device always gets a new id
			b, err = st.birth(fresh, limit, now, false)
		}
		if err != nil {
			return nil, err
		}
		deviceID := b.deviceID
		have := map[string]bool{}
		haveProtocol := map[string]bool{}
		for _, cred := range b.creds {
			if cred.Path == "" {
				haveProtocol[cred.Protocol] = true
			}
			if cred.ProfileID != "" {
				have[awgWantKey(cred.ProfileID, cred.Path)] = true
			}
		}
		var added []AccessCred
		if issue != nil {
			added, err = issue(deviceID, haveProtocol)
			if err != nil {
				return nil, accMapErr(err)
			}
		}
		var issues []awgBatchIssue
		for _, w := range want {
			if w.ProfileID == "" || have[awgWantKey(w.ProfileID, w.Path)] {
				continue
			}
			if w.Path != "" && !pathExists[awgWantKey(w.ProfileID, w.Path)] {
				continue
			}
			idx := nextAWGIndex(occupied[w.ProfileID], w.MaxIdx)
			if idx == 0 {
				if w.Path == "" {
					result.FullProfiles = append(result.FullProfiles, w.ProfileID)
				} else {
					result.FullPaths = append(result.FullPaths, AWGPathFull{ProfileID: w.ProfileID, Path: w.Path})
				}
				continue
			}
			epoch, ok := epochs[w.ProfileID]
			if !ok {
				return nil, ErrNotFound
			}
			cred, publicKey, err := w.Issue(idx)
			if err != nil {
				if w.Path != "" {
					result.FailedPaths = append(result.FailedPaths, AWGPathFailure{ProfileID: w.ProfileID, Path: w.Path, Err: err})
					continue
				}
				return nil, accMapErr(err)
			}
			cred.DeviceID, cred.UserID, cred.ProfileID, cred.Path, cred.ConfigEpoch, cred.CreatedAt = deviceID, userID, w.ProfileID, w.Path, epoch, now
			issues = append(issues, awgBatchIssue{profileID: w.ProfileID, idx: idx, epoch: epoch, cred: cred, publicKey: publicKey})
			occupied[w.ProfileID][idx] = true
			have[awgWantKey(w.ProfileID, w.Path)] = true
		}
		if len(issues) == 0 && len(added) == 0 && (b.exists || b.born) {
			return nil, nil // nothing to add, and no device is born empty; an adoption still happens
		}
		stmts := make([]Stmt, 0, len(b.stmts)+len(added)*2+len(issues)*4+1)
		stmts = append(stmts, b.stmts...)
		result.Born = b.born
		result.Added = make([]AccessCred, 0, len(added)+len(issues))
		for _, cred := range added {
			cred.DeviceID, cred.UserID, cred.CreatedAt = deviceID, userID, now
			result.Added = append(result.Added, cred)
			stmts = append(stmts, guard(`NOT EXISTS (SELECT 1 FROM device_credential WHERE device_id = ?1 AND protocol = ?2 AND coalesce(profile_id, '') = ?3 AND path = '' AND revoked_at IS NULL)`,
				deviceID, cred.Protocol, cred.ProfileID))
			stmts = append(stmts, accInsertCredStmts([]AccessCred{cred})...)
		}
		for _, issue := range issues {
			deviceGuard := `EXISTS (SELECT 1 FROM device WHERE id = ?4 AND user_id = ?5 AND hwid_hash IS ?7 AND kind = 'link' AND revoked_at IS NULL AND key_hash IS NULL)`
			args := []any{issue.profileID, cutoff, int64(issue.idx), deviceID, userID, issue.epoch, hwidArg(dev.HWIDHash)}
			pathArg := "?8"
			if enrolled {
				deviceGuard = `EXISTS (SELECT 1 FROM device WHERE id = ?4 AND user_id = ?5 AND hwid_hash IS ?7 AND kind = 'link' AND revoked_at IS NULL AND blocked_at IS NULL AND key_hash = ?8 AND enrol_token_hash = (SELECT sub_token_hash FROM user WHERE id = ?5))`
				args = append(args, dev.KeyHash)
				pathArg = "?9"
			}
			args = append(args, issue.cred.Path)
			stmts = append(stmts, guard(deviceGuard+`
				AND EXISTS (SELECT 1 FROM profile WHERE id = ?1 AND critical_epoch = ?6)
				AND NOT EXISTS (SELECT 1 FROM device_credential WHERE device_id = ?4 AND profile_id = ?1 AND path = `+pathArg+` AND revoked_at IS NULL)
				AND (`+pathArg+` = '' OR `+awgPathExistsSQL("?1", pathArg)+`)
				AND CAST(?3 AS INTEGER) NOT IN (`+awgTakenSQL("?5")+`)`, args...))
			stmts = append(stmts, awgPurgeExpiredStmt(issue.profileID, cutoff))
			stmts = append(stmts, accInsertCredStmts([]AccessCred{issue.cred})...)
			stmts = append(stmts, awgInsertPeerStmt(issue.cred.ID, issue.profileID, issue.idx, issue.publicKey, now))
			result.Added = append(result.Added, issue.cred)
		}
		stmts = append(stmts, Stmt{Query: linkDeviceCredsSQL, Args: []any{userID, hwidArg(dev.HWIDHash), unix(now)}, Returning: true})
		return stmts, nil
	})
	if err != nil {
		return LinkDeviceResult{}, accMapErr(err)
	}
	if len(results) > 0 {
		var snapshot linkDeviceSnapshot
		for _, row := range results[len(results)-1].Rows {
			if err := snapshot.scan(batchRow(row)); err != nil {
				return LinkDeviceResult{}, err
			}
		}
		result.Device, result.Creds = snapshot.Device, snapshot.Creds
	}
	return result, nil
}

// CountLinkAWGKeys counts live AWG peers held by link devices, across all users. AmneziaVPN keys are separate devices and
// are not part of the subscription link's count, nor are the peers of the devices of the Mistgate app (they hold a key of their
// own and do not follow the owner's link switch).
func (a Access) CountLinkAWGKeys(ctx context.Context) (int, error) {
	var count int
	err := a.s.R.QueryRowContext(ctx, `SELECT count(*) FROM device d
		JOIN device_credential c ON c.device_id = d.id AND c.protocol = 'awg' AND c.path = '' AND c.revoked_at IS NULL
		JOIN awg_peer p ON p.credential_id = c.id AND p.released_at = 0
		WHERE d.kind = 'link' AND d.key_hash IS NULL AND d.revoked_at IS NULL`).Scan(&count)
	return count, err
}

// RevokeLinkAWGCreds drops the live AWG credentials of one link device and quarantines their peer indexes in one guarded
// batch. The device identity is checked in the database so an AmneziaVPN key can never be passed through accidentally, nor a
// device of the Mistgate app (one that holds a key): its AmneziaWG does not follow the owner's link switch.
func (a Access) RevokeLinkAWGCreds(ctx context.Context, dev AccessDevice, now time.Time) (int, error) {
	if dev.ID == "" || dev.UserID == "" {
		return 0, nil
	}
	const liveCount = `SELECT count(*) AS n FROM device d
		JOIN device_credential c ON c.device_id = d.id AND c.user_id = d.user_id
		WHERE d.id = ? AND d.user_id = ? AND d.kind = 'link' AND d.key_hash IS NULL AND d.revoked_at IS NULL
		AND c.protocol = 'awg' AND c.revoked_at IS NULL`
	var dropped int
	_, err := a.s.retryGuarded(ctx, func() ([]Stmt, error) {
		dropped = 0
		var live int
		r := reads{}
		r.add(oneRow(&live, scanCount), liveCount, dev.ID, dev.UserID)
		if err := r.run(ctx, a.s); err != nil {
			return nil, accMapErr(err)
		}
		if live == 0 {
			return nil, nil
		}
		dropped = live
		return []Stmt{
			guard(`EXISTS (SELECT 1 FROM device d WHERE d.id = ?1 AND d.user_id = ?2 AND d.kind = 'link' AND d.key_hash IS NULL AND d.revoked_at IS NULL)
				AND (SELECT count(*) FROM device_credential c WHERE c.device_id = ?1 AND c.user_id = ?2 AND c.protocol = 'awg' AND c.revoked_at IS NULL) = ?3`,
				dev.ID, dev.UserID, live),
			{Query: `UPDATE awg_peer SET released_at = ? WHERE released_at = 0 AND credential_id IN
				(SELECT c.id FROM device_credential c JOIN device d ON d.id = c.device_id
				 WHERE d.id = ? AND d.user_id = ? AND d.kind = 'link' AND d.key_hash IS NULL AND d.revoked_at IS NULL
				 AND c.protocol = 'awg' AND c.revoked_at IS NULL)`, Args: []any{unix(now), dev.ID, dev.UserID}},
			{Query: `UPDATE device_credential SET revoked_at = ? WHERE device_id = ? AND user_id = ? AND protocol = 'awg' AND revoked_at IS NULL
				AND EXISTS (SELECT 1 FROM device d WHERE d.id = device_credential.device_id AND d.user_id = device_credential.user_id
				 AND d.kind = 'link' AND d.key_hash IS NULL AND d.revoked_at IS NULL)`, Args: []any{unix(now), dev.ID, dev.UserID}},
		}, nil
	})
	if err != nil {
		return 0, accMapErr(err)
	}
	return dropped, nil
}

type awgBatchIssue struct {
	profileID string
	idx       int
	epoch     int64
	cred      AccessCred
	publicKey string
}

func nextAWGIndex(taken map[int]bool, maxIdx int) int {
	for idx := 2; idx <= maxIdx; idx++ {
		if !taken[idx] {
			return idx
		}
	}
	return 0
}

// AccessAWGDevice is a live AWG device with its one live credential and peer.
type AccessAWGDevice struct {
	AccessDevice
	ProfileID, ProfileName, ProfileSettingsJSON string // the settings without secrets: enough for the version
	CredID, DataJSON, PublicKey                 string
	SecretEnc                                   []byte // vault, AAD = CredID
	Idx                                         int
	ConfigEpoch, CriticalEpoch                  int64
	// DNSSig is written by RecordDeviceConfig for each node config the device receives; anything else reads as nothing recorded.
	DNSSig map[string]string
	// Route is how the key routes: "" = all through the VPN, "ru-direct" = the Russian services around it (device.awg_route).
	Route string
	// DNSStale lists the nodes where the DNS that applies to the person is not the one the key holds. The store leaves it
	// empty: only the access module knows what applies.
	DNSStale []string
	// RouteStale: the key is a "Russian services direct" one and holds another version of the list than the panel has now.
	// The store leaves it false, like DNSStale.
	RouteStale bool
}

// AccessAWGDeviceScope is the read-only state needed to render one device's configs.
type AccessAWGDeviceScope struct {
	Device AccessAWGDevice
	User   AccessUser
	// Groups are the person's groups, the main one first.
	Groups   AccessGroups
	Profile  AccessProfile
	Inbounds []AccessInboundFull
	// Relays are the relays that are on, and PathCreds the live extra-path keys of the device (path <> ''), read in the same batch:
	// the configs through an entry need both, and a call of their own would cost the edge another round trip.
	Relays    []RelayLink
	PathCreds []AccessCred
	// Idle: the device holds no place of the limit, so it is parked or may be at the next pass (ParkIdleDevices).
	Idle bool
}

// Stale reports whether the profile changed in a way that breaks the config the device last received.
func (d AccessAWGDevice) Stale() bool { return d.ConfigEpoch < d.CriticalEpoch }

func scanAWGDevice(r rowScanner) (AccessAWGDevice, error) {
	var d AccessAWGDevice
	var id, userID, platform, model, osVersion sql.NullString
	var first, last, created sql.NullInt64
	var profileID, profileName, profileSettings sql.NullString
	var credID, dataJSON, publicKey, dnsSig, route sql.NullString
	var secretEnc []byte
	var idx, configEpoch, criticalEpoch sql.NullInt64
	if err := r.Scan(&id, &userID, &platform, &model, &osVersion, &first, &last, &created,
		&profileID, &profileName, &profileSettings, &credID, &dataJSON, &secretEnc, &publicKey, &idx, &configEpoch, &criticalEpoch, &dnsSig, &route); err != nil {
		return AccessAWGDevice{}, err
	}
	d.ID, d.UserID, d.Platform, d.Model, d.OSVersion = id.String, userID.String, platform.String, model.String, osVersion.String
	d.ProfileID, d.ProfileName, d.ProfileSettingsJSON = profileID.String, profileName.String, profileSettings.String
	d.CredID, d.DataJSON, d.SecretEnc, d.PublicKey = credID.String, dataJSON.String, secretEnc, publicKey.String
	d.Idx, d.ConfigEpoch, d.CriticalEpoch = int(idx.Int64), configEpoch.Int64, criticalEpoch.Int64
	d.Route = route.String
	d.AWG, d.Protocols = true, []string{"awg"}
	if first.Valid && first.Int64 != 0 {
		d.FirstSeenAt = fromUnix(first.Int64)
	}
	if last.Valid && last.Int64 != 0 {
		d.LastSeenAt = fromUnix(last.Int64)
	}
	if created.Valid {
		d.CreatedAt = fromUnix(created.Int64)
	}
	if dnsSig.String != "" {
		_ = json.Unmarshal([]byte(dnsSig.String), &d.DNSSig)
	}
	return d, nil
}

func scanAWGDeviceWithProfile(r rowScanner) (AccessAWGDevice, AccessProfile, error) {
	values, err := scanRowValues(r, 28)
	if err != nil {
		return AccessAWGDevice{}, AccessProfile{}, err
	}
	device, err := scanAWGDevice(batchRow(values[:20]))
	if err != nil {
		return AccessAWGDevice{}, AccessProfile{}, err
	}
	profile, err := scanAccessProfile(batchRow(values[20:]))
	if err != nil {
		return AccessAWGDevice{}, AccessProfile{}, err
	}
	return device, profile, nil
}

func (a Access) awgDevices(ctx context.Context, where string, arg any) ([]AccessAWGDevice, error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT d.id, d.user_id, d.platform, d.model, d.os_version, d.first_seen_at, d.last_seen_at, d.created_at,
		   p.id, p.name, p.settings_json, c.id, c.data_json, c.secret_enc, ap.public_key, ap.idx, c.config_epoch, p.critical_epoch, c.dns_sig, d.awg_route
		 FROM device d
		 JOIN device_credential c ON c.device_id = d.id AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
		 JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
		 JOIN profile p ON p.id = c.profile_id
		 WHERE d.revoked_at IS NULL AND d.kind = 'key' AND `+where+` ORDER BY d.created_at, d.id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccessAWGDevice
	for rows.Next() {
		d, err := scanAWGDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AWGDevices returns the live AWG devices of a user, oldest first. FirstSeenAt and LastSeenAt are zero while the
// device has never connected.
func (a Access) AWGDevices(ctx context.Context, userID string) ([]AccessAWGDevice, error) {
	return a.awgDevices(ctx, `d.user_id = ?`, userID)
}

// AWGDevice returns one live AWG device, or ErrNotFound.
func (a Access) AWGDevice(ctx context.Context, deviceID string) (AccessAWGDevice, error) {
	ds, err := a.awgDevices(ctx, `d.id = ?`, deviceID)
	if err != nil {
		return AccessAWGDevice{}, err
	}
	if len(ds) == 0 {
		return AccessAWGDevice{}, ErrNotFound
	}
	return ds[0], nil
}

// awgDeviceUser is the SQL of the owner of device ?1.
const awgDeviceUser = `(SELECT user_id FROM device WHERE id = ?1)`

// AWGDeviceScope reads the device and the related user, group, profile and live inbounds in one fixed batch.
func (a Access) AWGDeviceScope(ctx context.Context, deviceID string, now time.Time) (AccessAWGDeviceScope, error) {
	var device awgDeviceProfile
	var user AccessUser
	var userNodeIDs, userExtraGroupIDs []string
	var groups []AccessGroup
	var groupProfileIDs, groupDisabledNodeIDs []groupItem
	var inbounds []AccessInboundFull
	var relays []RelayLink
	var pathCreds []AccessCred
	var place devicePlace
	r := reads{}
	r.add(oneRow(&place, scanDevicePlace), devicePlaceSQL, deviceID, unix(now))
	r.add(oneRow(&device, scanAWGDeviceProfile), `SELECT d.id AS device_id, d.user_id AS device_user_id, d.platform, d.model, d.os_version,
			coalesce(d.first_seen_at, 0) AS first_seen_at, coalesce(d.last_seen_at, 0) AS last_seen_at, d.created_at AS device_created_at,
			p.id AS device_profile_id, p.name AS device_profile_name, p.settings_json AS device_profile_settings,
			c.id AS credential_id, c.data_json AS credential_data, c.secret_enc AS credential_secret, ap.public_key, ap.idx,
			c.config_epoch, p.critical_epoch, coalesce(c.dns_sig, '') AS dns_sig, d.awg_route AS awg_route,
			p.id AS profile_id, p.protocol AS profile_protocol, p.name AS profile_name, p.settings_json AS profile_settings_json,
			p.secrets_enc AS profile_secrets_enc, p.version AS profile_version, p.created_at AS profile_created_at, p.updated_at AS profile_updated_at
			FROM device d
			JOIN device_credential c ON c.device_id = d.id AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
			JOIN awg_peer ap ON ap.credential_id = c.id AND ap.released_at = 0
			JOIN profile p ON p.id = c.profile_id
			WHERE d.revoked_at IS NULL AND d.kind = 'key' AND d.id = ?`, deviceID)
	r.add(oneRow(&user, scanAccessUser), `SELECT `+accUserCols+accUserFrom+`WHERE u.id = (SELECT user_id FROM device WHERE id = ?)`, deviceID)
	r.add(appendRows(&userNodeIDs, scanString), `SELECT node_id FROM user_node WHERE user_id = (SELECT user_id FROM device WHERE id = ?) ORDER BY node_id`, deviceID)
	r.add(appendRows(&userExtraGroupIDs, scanString), `SELECT group_id FROM user_extra_group WHERE user_id = `+awgDeviceUser+` ORDER BY group_id`, deviceID)
	r.add(appendRows(&groups, scanAccessGroup), `SELECT g.id, g.name, g.created_at, 0 AS user_count,
			coalesce(g.dns_preset_id, '') AS dns_preset_id, g.color
			FROM user_group g WHERE g.id IN (`+accUserGroupIDs(awgDeviceUser)+`)
			ORDER BY g.id = (SELECT group_id FROM user WHERE id = `+awgDeviceUser+`) DESC, g.name, g.id`, deviceID)
	r.add(appendRows(&groupProfileIDs, scanGroupItem), `SELECT group_id, profile_id FROM user_group_profile WHERE group_id IN (`+accUserGroupIDs(awgDeviceUser)+`) ORDER BY profile_id`, deviceID)
	r.add(appendRows(&groupDisabledNodeIDs, scanGroupItem), `SELECT group_id, node_id FROM user_group_disabled_node WHERE group_id IN (`+accUserGroupIDs(awgDeviceUser)+`) ORDER BY node_id`, deviceID)
	r.add(appendRows(&inbounds, scanAccessInboundFull), `SELECT `+accInboundCols+`, `+accProfileCols+`, `+accNodeCols+`
			FROM inbound i JOIN profile p ON p.id = i.profile_id JOIN node n ON n.id = i.node_id
			WHERE n.state <> 'retired' AND i.profile_id = (
				SELECT c.profile_id FROM device_credential c WHERE c.device_id = ? AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND c.path = ''
			)
			ORDER BY i.created_at, i.rowid`, deviceID)
	r.add(appendRows(&relays, scanRelayLink), relayEnabledQuery)
	r.add(appendRows(&pathCreds, scanAWGPathCred), awgPathCredsSQL, deviceID)
	if err := r.run(ctx, a.s); err != nil {
		return AccessAWGDeviceScope{}, err
	}
	user.NodeIDs, user.ExtraGroupIDs = userNodeIDs, userExtraGroupIDs
	return AccessAWGDeviceScope{Device: device.Device, User: user, Groups: groupsWithLists(groups, groupProfileIDs, groupDisabledNodeIDs), Profile: device.Profile, Inbounds: inbounds,
		Relays: relays, PathCreds: pathCreds, Idle: place.idle()}, nil
}

// RecordDeviceConfig records what the credential's device received: the profile epoch of the config (never lowered; nil
// leaves it) and the DNS the key now holds per node id, replacing the stored one (nil leaves it), which is what "stale
// DNS" is measured against.
func (a Access) RecordDeviceConfig(ctx context.Context, credID string, epoch *int64, sig map[string]string) error {
	var epochValue any
	if epoch != nil {
		epochValue = *epoch
	}
	var sigValue any
	if sig != nil {
		b, err := json.Marshal(sig)
		if err != nil {
			return err
		}
		sigValue = string(b)
	}
	_, err := a.s.W.ExecContext(ctx, `UPDATE device_credential
		SET config_epoch = CASE WHEN ?1 IS NULL THEN config_epoch ELSE max(config_epoch, ?1) END,
		    dns_sig = coalesce(?2, dns_sig)
		WHERE id = ?3`, epochValue, sigValue, credID)
	return err
}

// RenameDevice sets the label (device.model) of a live device that has a name of its own, a key or a link device that
// reported a HWID; ErrNotFound when there is none (the shared device is no one's device to name).
func (a Access) RenameDevice(ctx context.Context, deviceID, label string) error {
	res, err := a.s.W.ExecContext(ctx,
		`UPDATE device SET model = ? WHERE id = ? AND revoked_at IS NULL AND (kind = 'key' OR NOT (hwid_hash IS NULL))`, label, deviceID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// BumpProfileEpoch marks every device of the profile that already received a config as stale (something on the
// nodes changed that an issued config cannot survive). The profile's updated_at says when: the producer of "awg_reconfig" takes
// that as the time of the event (UpdateProfile, the other way to bump, sets it too).
func (a Access) BumpProfileEpoch(ctx context.Context, profileID string, now time.Time) error {
	_, err := a.s.W.ExecContext(ctx, `UPDATE profile SET critical_epoch = critical_epoch + 1, updated_at = ? WHERE id = ?`, unix(now), profileID)
	return err
}

// ProfileLiveAWG counts the live credentials of explicit AWG devices of a profile (the configs an x-critical
// change breaks) and lists the names of all their owners, ordered.
func (a Access) ProfileLiveAWG(ctx context.Context, profileID string) (n int, users []string, err error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT u.name FROM device_credential c
		 JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL AND d.kind = 'key'
		 JOIN user u ON u.id = c.user_id
		 WHERE c.profile_id = ? AND c.path = '' AND c.revoked_at IS NULL ORDER BY u.name, c.id`, profileID)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return 0, nil, err
		}
		n++
		if len(users) == 0 || users[len(users)-1] != name {
			users = append(users, name)
		}
	}
	return n, users, rows.Err()
}

// AWGUse is what the keys of an AWG profile take up.
type AWGUse struct {
	Addresses    int // not free for a new person, as the allocation counts them (awgTakenSQL)
	Keys, Owners int // live keys issued by hand (ProfileLiveAWG) and the people who hold them
}

func (a Access) AWGProfileUse(ctx context.Context, profileID string, now time.Time) (u AWGUse, err error) {
	err = a.s.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM (`+awgTakenSQL("''")+`) taken), count(*), count(DISTINCT c.user_id)
		FROM device_credential c JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL AND d.kind = 'key'
		WHERE c.profile_id = ?1 AND c.path = '' AND c.revoked_at IS NULL`, profileID, unix(now.Add(-awgQuarantine))).Scan(&u.Addresses, &u.Keys, &u.Owners)
	return u, err
}

// AWGDevicesPerProfile counts the live explicit AWG devices (AmneziaVPN keys) per profile, of the members of a group (groupID:
// the main group or an extra one) or of one user (userID); the other argument is "".
func (a Access) AWGDevicesPerProfile(ctx context.Context, groupID, userID string) (map[string]int, error) {
	rows, err := a.s.R.QueryContext(ctx,
		`SELECT c.profile_id, count(*) FROM device_credential c
		 JOIN device d ON d.id = c.device_id AND d.revoked_at IS NULL AND d.kind = 'key'
		 JOIN user u ON u.id = c.user_id
		 WHERE c.path = '' AND c.revoked_at IS NULL AND c.profile_id IS NOT NULL AND (?1 = '' OR u.group_id = ?1 OR EXISTS (SELECT 1 FROM user_extra_group x WHERE x.user_id = u.id AND x.group_id = ?1))
		   AND (?2 = '' OR u.id = ?2)
		 GROUP BY c.profile_id`, groupID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var pid string
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, err
		}
		out[pid] = n
	}
	return out, rows.Err()
}

// An orphan is a live path key whose path no longer exists: the exact negation of awgPathExistsSQL, the rule that issues the key,
// so the sweep cannot revoke a key that the subscription would still give out.
var awgOrphanPathCredWhere = `c.protocol = 'awg' AND c.profile_id IS NOT NULL AND c.path <> '' AND c.revoked_at IS NULL
	AND NOT ` + awgPathExistsSQL("c.profile_id", "c.path")

// awgOrphanPathCredFrom names the partial index of the live path keys: the planner has no statistics to choose it over the
// protocol index, and the sweep runs on every retention pass, so it must read no row while no path key exists.
const awgOrphanPathCredFrom = `device_credential c INDEXED BY device_credential_path`

var awgOrphanPathCredIDs = `SELECT c.id FROM ` + awgOrphanPathCredFrom + ` WHERE ` + awgOrphanPathCredWhere

// RevokeOrphanPathCreds quarantines path peers whose path is gone: the relay through the entry node was deleted, or no inbound of
// the profile has an IPv6 entry any more.
func (s *Store) RevokeOrphanPathCreds(ctx context.Context, now time.Time) (int64, error) {
	var results []StmtResult
	var err error
	results, err = s.retryGuarded(ctx, func() ([]Stmt, error) {
		var count int64
		if err := s.R.QueryRowContext(ctx, `SELECT count(*) FROM `+awgOrphanPathCredFrom+` WHERE `+awgOrphanPathCredWhere).Scan(&count); err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, nil
		}
		return []Stmt{
			guard(`(SELECT count(*) FROM `+awgOrphanPathCredFrom+` WHERE `+awgOrphanPathCredWhere+`) = CAST(? AS INTEGER)`, count),
			{Query: `UPDATE awg_peer SET released_at = ? WHERE released_at = 0 AND credential_id IN (` + awgOrphanPathCredIDs + `)`, Args: []any{unix(now)}},
			{Query: `UPDATE device_credential SET revoked_at = ? WHERE revoked_at IS NULL AND id IN (` + awgOrphanPathCredIDs + `)`, Args: []any{unix(now)}},
		}, nil
	})
	if err != nil {
		return 0, err
	}
	if len(results) != 3 {
		return 0, nil
	}
	return results[2].RowsAffected, nil
}

// ProfileHasPeers reports whether the profile ever handed out a tunnel address (live or in quarantine): its client
// networks are then fixed.
func (a Access) ProfileHasPeers(ctx context.Context, profileID string) (bool, error) {
	var one int
	err := a.s.R.QueryRowContext(ctx, `SELECT 1 FROM awg_peer WHERE profile_id = ? LIMIT 1`, profileID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
