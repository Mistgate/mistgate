package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Queries of the WARP module (migration 00015). One Cloudflare WARP account per node.
// The secrets (private key, access token, device id, license) live in SecretEnc, sealed by the vault with the node
// id as AAD; nothing else in the row is secret.

// WARP account sources, the values of warp_account.source.
const (
	WarpRegistered = "registered"
	WarpImported   = "imported"
)

// WarpAccountRow is one warp_account row.
type WarpAccountRow struct {
	NodeID, Source         string
	SecretEnc              []byte
	PeerPublicKey          string
	EndpointV4, EndpointV6 string // IP literals, no port
	Ports                  []uint16
	AddressV4, AddressV6   string
	MTU                    int
	ClientID               string // base64; its first three bytes are the "reserved" bytes
	UseReserved            bool
	AccountType            string
	Enabled                bool
	TOSURL, TOSAcceptedBy  string
	TOSAcceptedAt          time.Time // zero for an import
	RegisteredWith         string
	Attention              string // reason code while the owner has to decide; "" = fine
	HealthJSON             string // last agent.v1.WarpHealth (protojson); "" = never reported
	HealthAt               time.Time
	ReachJSON              string // the latest WARP reach result (migration 00144); "" = never
	ReachAt                time.Time
	CreatedAt, UpdatedAt   time.Time
}

const warpCols = `node_id, source, secret_enc, peer_public_key, endpoint_v4, endpoint_v6, ports_json, address_v4, address_v6,
	mtu, client_id, use_reserved, account_type, enabled, tos_url, tos_accepted_by, tos_accepted_at, registered_with,
	attention, health_json, health_at, reach_json, reach_at, created_at, updated_at`

func scanWarp(r rowScanner) (WarpAccountRow, error) {
	var a WarpAccountRow
	var ports string
	var reserved, enabled, tosAt, healthAt, reachAt, created, updated int64
	err := r.Scan(&a.NodeID, &a.Source, &a.SecretEnc, &a.PeerPublicKey, &a.EndpointV4, &a.EndpointV6, &ports, &a.AddressV4,
		&a.AddressV6, &a.MTU, &a.ClientID, &reserved, &a.AccountType, &enabled, &a.TOSURL, &a.TOSAcceptedBy, &tosAt,
		&a.RegisteredWith, &a.Attention, &a.HealthJSON, &healthAt, &a.ReachJSON, &reachAt, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return WarpAccountRow{}, ErrNotFound
	}
	if err != nil {
		return WarpAccountRow{}, err
	}
	_ = json.Unmarshal([]byte(ports), &a.Ports)
	a.UseReserved, a.Enabled = reserved == 1, enabled == 1
	a.TOSAcceptedAt, a.HealthAt, a.ReachAt = fleetTime(tosAt), fleetTime(healthAt), fleetTime(reachAt)
	a.CreatedAt, a.UpdatedAt = fromUnix(created), fromUnix(updated)
	return a, nil
}

// WarpAccount returns the account of a node or ErrNotFound.
func (s *Store) WarpAccount(ctx context.Context, nodeID string) (WarpAccountRow, error) {
	return scanWarp(s.R.QueryRowContext(ctx, `SELECT `+warpCols+` FROM warp_account WHERE node_id = ?`, nodeID))
}

// WarpAccounts returns every account (for the node list badges and the desired state of all nodes).
func (s *Store) WarpAccounts(ctx context.Context) ([]WarpAccountRow, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+warpCols+` FROM warp_account ORDER BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WarpAccountRow
	for rows.Next() {
		a, err := scanWarp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateWarpAccount stores a new account. ErrConflict when the node already has one (one per node: delete first),
// ErrNotFound when there is no such node.
func (s *Store) CreateWarpAccount(ctx context.Context, a WarpAccountRow) error {
	return insertWarp(ctx, s.W, a)
}

// ReplaceWarpAccount swaps the account of the node for a new one in one atomic batch (a re-registration: the old
// account must survive a failure to store the new one). ErrNotFound when the node has no account.
func (s *Store) ReplaceWarpAccount(ctx context.Context, a WarpAccountRow) error {
	_, err := s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM warp_account WHERE node_id = ?)`, a.NodeID),
		Stmt{Query: `DELETE FROM warp_account WHERE node_id = ?`, Args: []any{a.NodeID}},
		warpAccountStmt(a),
	)
	if errors.Is(err, errGuard) {
		return ErrNotFound
	}
	return warpInsertError(err)
}

func insertWarp(ctx context.Context, db execer, a WarpAccountRow) error {
	stmt := warpAccountStmt(a)
	_, err := db.ExecContext(ctx, stmt.Query, stmt.Args...)
	return warpInsertError(err)
}

func warpAccountStmt(a WarpAccountRow) Stmt {
	ports, _ := json.Marshal(a.Ports)
	return Stmt{Query: `INSERT INTO warp_account (` + warpCols + `)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{a.NodeID, a.Source, a.SecretEnc, a.PeerPublicKey, a.EndpointV4, a.EndpointV6, string(ports), a.AddressV4, a.AddressV6,
			int64(a.MTU), a.ClientID, int64(b2i(a.UseReserved)), a.AccountType, int64(b2i(a.Enabled)), a.TOSURL, a.TOSAcceptedBy, fleetUnix(a.TOSAcceptedAt),
			a.RegisteredWith, a.Attention, a.HealthJSON, fleetUnix(a.HealthAt), a.ReachJSON, fleetUnix(a.ReachAt), unix(a.CreatedAt), unix(a.UpdatedAt)}}
}

func warpInsertError(err error) error {
	switch {
	case err == nil:
		return nil
	case strings.Contains(err.Error(), "UNIQUE constraint failed"):
		return ErrConflict
	case strings.Contains(err.Error(), "FOREIGN KEY constraint failed"):
		return ErrNotFound
	}
	return err
}

// WarpRefresh is what a read of the account at Cloudflare may change.
type WarpRefresh struct {
	PeerPublicKey          string
	EndpointV4, EndpointV6 string
	Ports                  []uint16
	AddressV4, AddressV6   string
	ClientID               string
	UseReserved            bool
	AccountType            string
	// What "needs attention" said before the read, and the row's UpdatedAt then: the same reason recorded again is a newer one.
	Attention   string
	AttentionAt time.Time
}

// UpdateWarpRefresh replaces the connection facts of the account and clears "needs attention", unless another reason was
// recorded during the read. ErrNotFound when the node has no account.
func (s *Store) UpdateWarpRefresh(ctx context.Context, nodeID string, r WarpRefresh, now time.Time) error {
	ports, _ := json.Marshal(r.Ports)
	return s.warpExec(ctx, `UPDATE warp_account SET peer_public_key = ?, endpoint_v4 = ?, endpoint_v6 = ?, ports_json = ?,
		address_v4 = ?, address_v6 = ?, client_id = ?, use_reserved = ?, account_type = ?,
		attention = CASE WHEN attention = ? AND updated_at = ? THEN '' ELSE attention END, updated_at = ?
		WHERE node_id = ?`, r.PeerPublicKey, r.EndpointV4, r.EndpointV6, string(ports), r.AddressV4, r.AddressV6, r.ClientID,
		b2i(r.UseReserved), r.AccountType, r.Attention, unix(r.AttentionAt), unix(now), nodeID)
}

// SetWarpSecret replaces the sealed secrets of the account and its type (a WARP+ key was bound). ErrNotFound when the
// node has no account.
func (s *Store) SetWarpSecret(ctx context.Context, nodeID string, secretEnc []byte, accountType string, now time.Time) error {
	return s.warpExec(ctx, `UPDATE warp_account SET secret_enc = ?, account_type = ?, updated_at = ? WHERE node_id = ?`,
		secretEnc, accountType, unix(now), nodeID)
}

// SetWarpEnabled pauses or resumes the account. ErrNotFound when the node has no account.
func (s *Store) SetWarpEnabled(ctx context.Context, nodeID string, enabled bool, now time.Time) error {
	return s.warpExec(ctx, `UPDATE warp_account SET enabled = ?, updated_at = ? WHERE node_id = ?`, b2i(enabled), unix(now), nodeID)
}

// SetWarpAttention records why the owner has to decide ("" = nothing to decide). ErrNotFound when no account.
func (s *Store) SetWarpAttention(ctx context.Context, nodeID, reason string, now time.Time) error {
	return s.warpExec(ctx, `UPDATE warp_account SET attention = ?, updated_at = ? WHERE node_id = ?`, reason, unix(now), nodeID)
}

// MoveWarpAttention changes the attention from one reason to another and reports whether it did: false when something else was
// recorded meanwhile (the tunnel came up, another reason) or the node has no account.
func (s *Store) MoveWarpAttention(ctx context.Context, nodeID, from, to string, now time.Time) (bool, error) {
	err := s.warpExec(ctx, `UPDATE warp_account SET attention = ?, updated_at = ? WHERE node_id = ? AND attention = ?`, to, unix(now), nodeID, from)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// SetWarpHealth stores the last WarpHealth the node reported (protojson, "" is not allowed). The account's
// updated_at is not touched: health arrives every stats batch and is not a change of the account.
func (s *Store) SetWarpHealth(ctx context.Context, nodeID, healthJSON string, at time.Time) error {
	return s.warpExec(ctx, `UPDATE warp_account SET health_json = ?, health_at = ? WHERE node_id = ?`, healthJSON, unix(at), nodeID)
}

// DeleteWarpAccount removes the account. ErrNotFound when the node has none.
func (s *Store) DeleteWarpAccount(ctx context.Context, nodeID string) error {
	return s.warpExec(ctx, `DELETE FROM warp_account WHERE node_id = ?`, nodeID)
}

func (s *Store) warpExec(ctx context.Context, q string, args ...any) error {
	res, err := s.W.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
