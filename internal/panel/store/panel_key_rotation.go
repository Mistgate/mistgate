package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// States of a node in the replacement of the panel's SSH key (migration 00192).
const (
	PanelKeyWaiting  = "waiting"
	PanelKeyCleaning = "cleaning"
	PanelKeyDone     = "done"
	PanelKeyLost     = "lost"
	PanelKeyOldLeft  = "old_left"
)

var (
	// ErrPanelKeyRotationActive: a replacement goes on already.
	ErrPanelKeyRotationActive = errors.New("store: the panel's SSH key is being replaced")
	// ErrPanelKeyChanged: the panel's key is not the one the caller saw.
	ErrPanelKeyChanged = errors.New("store: the panel's SSH key is another one")
	// ErrProvisionActive: an installation is queued or running, which may have read the key already.
	ErrProvisionActive = errors.New("store: a node is being installed")
	// ErrPanelKeyNodesChanged: the nodes that are not finished are not the ones the caller named.
	ErrPanelKeyNodesChanged = errors.New("store: the nodes that wait for the panel's SSH key changed")
	// ErrPanelKeyNotTried: a node that would be given up was not tried yet.
	ErrPanelKeyNotTried = errors.New("store: a node was not tried with the panel's new SSH key yet")
)

// PanelKeyRotation is the replacement of the panel's SSH key that goes on, or the last one. OldKey.PrivateKey is vault ciphertext,
// empty once FinishedAt is set.
type PanelKeyRotation struct {
	OldKey                    PanelSSHKey
	NewFingerprint, StartedBy string
	StartedAt, FinishedAt     time.Time
	Held                      bool
}

// Active says that the replacement is not finished: the panel has two keys.
func (r PanelKeyRotation) Active() bool { return !r.StartedAt.IsZero() && r.FinishedAt.IsZero() }

// PanelKeyRotationNode is a node that had the old key when the replacement began.
type PanelKeyRotationNode struct {
	NodeID, NodeName, State, ErrorCode string
	Retired                            bool
	Attempts                           int
	AttemptedAt, NextAt                time.Time
}

// Open says that the panel still has something to do on the node.
func (n PanelKeyRotationNode) Open() bool {
	return !n.Retired && (n.State == PanelKeyWaiting || n.State == PanelKeyCleaning)
}

const (
	panelKeyRotationActive = `EXISTS (SELECT 1 FROM panel_ssh_key_rotation WHERE finished_at = 0)`
	// the live nodes a replacement is not finished on
	panelKeyOpenNodes = `FROM panel_ssh_key_rotation_node r JOIN node n ON n.id = r.node_id
		WHERE n.state != 'retired' AND r.state IN ('waiting', 'cleaning')`
	provisionActive = `EXISTS (SELECT 1 FROM node_provision_job WHERE state IN ('queued', 'running', 'cancel_requested'))`
)

// StartPanelKeyRotation makes next the panel's key and keeps the old one for the nodes that have it. It is on the disk when this
// returns, as PanelKeyNodeSwitched is: a server must not lose its old key while a power loss could still take the new one from the panel.
// expected is the fingerprint of the key the caller means to replace, nodeIDs are exactly the live nodes that have it.
func (s *Store) StartPanelKeyRotation(ctx context.Context, expected string, nodeIDs []string, next PanelSSHKey, by string, now time.Time) error {
	const isKey = `EXISTS (SELECT 1 FROM panel_ssh_key WHERE id = 1 AND fingerprint = ?)`
	const sameNodes = `(SELECT json_group_array(node_id) FROM (SELECT a.node_id FROM node_server_access a JOIN node n ON n.id = a.node_id
		WHERE n.state != 'retired' AND a.panel_key_fp = ? ORDER BY a.node_id)) = ?`
	nodes, err := sortedJSON(nodeIDs)
	if err != nil {
		return err
	}
	_, err = s.batchDurable(ctx,
		guard(`NOT `+panelKeyRotationActive+` AND `+isKey+` AND NOT `+provisionActive+` AND `+sameNodes, expected, expected, nodes),
		Stmt{Query: `DELETE FROM panel_ssh_key_rotation_node`},
		Stmt{Query: `DELETE FROM panel_ssh_key_rotation`},
		Stmt{Query: `INSERT INTO panel_ssh_key_rotation (id, old_key_enc, old_public_key, old_fingerprint, new_fingerprint, started_by, started_at)
			SELECT 1, private_key, public_key, fingerprint, ?, ?, ? FROM panel_ssh_key WHERE id = 1`,
			Args: []any{next.Fingerprint, by, unix(now)}},
		Stmt{Query: `UPDATE panel_ssh_key SET private_key = ?, public_key = ?, fingerprint = ?, created_at = ? WHERE id = 1`,
			Args: []any{next.PrivateKey, next.PublicKey, next.Fingerprint, unix(next.CreatedAt)}},
		Stmt{Query: `INSERT INTO panel_ssh_key_rotation_node (node_id, state)
			SELECT node_id, 'waiting' FROM node_server_access WHERE panel_key_fp = ?`, Args: []any{expected}},
	)
	if !errors.Is(err, errGuard) {
		return err
	}
	var active, same, installing bool
	if err := s.R.QueryRowContext(ctx, `SELECT `+panelKeyRotationActive+`, `+isKey+`, `+provisionActive, expected).Scan(&active, &same, &installing); err != nil {
		return err
	}
	switch {
	case active:
		return ErrPanelKeyRotationActive
	case !same:
		return ErrPanelKeyChanged
	case installing:
		return ErrProvisionActive
	default:
		return ErrPanelKeyNodesChanged
	}
}

func sortedJSON(ids []string) (string, error) {
	ids = append([]string{}, ids...)
	slices.Sort(ids)
	raw, err := json.Marshal(ids)
	return string(raw), err
}

// PanelKeyRotation returns the replacement that goes on or the last one, ErrNotFound when there never was one.
func (s *Store) PanelKeyRotation(ctx context.Context) (PanelKeyRotation, error) {
	var r PanelKeyRotation
	var started, finished int64
	err := s.R.QueryRowContext(ctx, `SELECT old_key_enc, old_public_key, old_fingerprint, new_fingerprint, started_by, started_at, held, finished_at
		FROM panel_ssh_key_rotation WHERE id = 1`).Scan(&r.OldKey.PrivateKey, &r.OldKey.PublicKey, &r.OldKey.Fingerprint,
		&r.NewFingerprint, &r.StartedBy, &started, &r.Held, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return PanelKeyRotation{}, ErrNotFound
	}
	if err != nil {
		return PanelKeyRotation{}, err
	}
	r.StartedAt = fromUnix(started)
	if finished != 0 {
		r.FinishedAt = fromUnix(finished)
	}
	return r, nil
}

// PanelKeyRotationNodes lists the nodes of that replacement by name, live ones before retired ones of the same name.
func (s *Store) PanelKeyRotationNodes(ctx context.Context) ([]PanelKeyRotationNode, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT r.node_id, n.name, n.state = 'retired', r.state, r.error_code, r.attempts, r.attempted_at, r.next_at
		FROM panel_ssh_key_rotation_node r JOIN node n ON n.id = r.node_id
		ORDER BY n.name COLLATE NOCASE, n.state = 'retired', r.node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PanelKeyRotationNode
	for rows.Next() {
		var n PanelKeyRotationNode
		var attempted, next int64
		if err := rows.Scan(&n.NodeID, &n.NodeName, &n.Retired, &n.State, &n.ErrorCode, &n.Attempts, &attempted, &next); err != nil {
			return nil, err
		}
		if attempted != 0 {
			n.AttemptedAt = fromUnix(attempted)
		}
		if next != 0 {
			n.NextAt = fromUnix(next)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// PanelKeyAttemptFailed records why a node is not finished yet and when it is tried again.
func (s *Store) PanelKeyAttemptFailed(ctx context.Context, nodeID, code string, next, now time.Time) error {
	return s.changePanelKeyNode(ctx, `UPDATE panel_ssh_key_rotation_node SET attempts = attempts + 1, error_code = ?, attempted_at = ?, next_at = ?
		WHERE node_id = ? AND state IN ('waiting', 'cleaning') AND `+panelKeyRotationActive, code, unix(now), unix(next), nodeID)
}

// PanelKeyNodeDone ends the replacement on a node: the old key is refused there.
func (s *Store) PanelKeyNodeDone(ctx context.Context, nodeID string) error {
	return s.changePanelKeyNode(ctx, `UPDATE panel_ssh_key_rotation_node SET state = 'done', error_code = '', next_at = 0
		WHERE node_id = ? AND state = 'cleaning' AND `+panelKeyRotationActive, nodeID)
}

func (s *Store) changePanelKeyNode(ctx context.Context, query string, args ...any) error {
	result, err := s.W.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	return nil
}

// PanelKeyNodeSwitched records that the new key opens the node: from here on it is the node's key, and the old one is to be
// removed. ErrConflict: the node is retired by now, or its access is of another key.
func (s *Store) PanelKeyNodeSwitched(ctx context.Context, nodeID string, now time.Time) error {
	_, err := s.batchDurable(ctx,
		guard(`EXISTS (SELECT 1 FROM panel_ssh_key_rotation k JOIN node_server_access a ON a.panel_key_fp IN (k.old_fingerprint, k.new_fingerprint)
			WHERE k.finished_at = 0 AND a.node_id = ? AND a.node_id IN (SELECT r.node_id `+panelKeyOpenNodes+`))`, nodeID),
		Stmt{Query: `UPDATE node_server_access SET panel_key_fp = (SELECT new_fingerprint FROM panel_ssh_key_rotation WHERE id = 1)
			WHERE node_id = ?`, Args: []any{nodeID}},
		Stmt{Query: `UPDATE panel_ssh_key_rotation_node SET state = 'cleaning', attempts = attempts + 1, error_code = '', attempted_at = ?, next_at = 0
			WHERE node_id = ?`, Args: []any{unix(now), nodeID}},
	)
	if errors.Is(err, errGuard) {
		return ErrConflict
	}
	return err
}

// CompletePanelKeyRotation erases the old key and ends the replacement when no live node depends on it any more.
func (s *Store) CompletePanelKeyRotation(ctx context.Context, now time.Time) (bool, error) {
	result, err := s.W.ExecContext(ctx, `UPDATE panel_ssh_key_rotation SET finished_at = ?, old_key_enc = X'' WHERE finished_at = 0
		AND NOT EXISTS (SELECT 1 `+panelKeyOpenNodes+`)
		AND NOT EXISTS (SELECT 1 FROM node_server_access a JOIN node n ON n.id = a.node_id
			WHERE n.state != 'retired' AND a.panel_key_fp = panel_ssh_key_rotation.old_fingerprint)`, unix(now))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// ResumePanelKeyRotation lets a held replacement go on and its nodes be tried now. ErrPanelKeyChanged: none goes on for the key old.
func (s *Store) ResumePanelKeyRotation(ctx context.Context, old string) error {
	_, err := s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM panel_ssh_key_rotation WHERE finished_at = 0 AND old_fingerprint = ?)`, old),
		Stmt{Query: `UPDATE panel_ssh_key_rotation SET held = 0 WHERE id = 1`},
		Stmt{Query: `UPDATE panel_ssh_key_rotation_node SET next_at = 0 WHERE state IN ('waiting', 'cleaning')`},
	)
	if errors.Is(err, errGuard) {
		return ErrPanelKeyChanged
	}
	return err
}

// FinishPanelKeyRotationWithout ends the replacement without the nodes nodeIDs, the owner's explicit decision: the panel has no key
// for the ones that waited. They must be exactly the live nodes it is not finished on, each tried at least once.
func (s *Store) FinishPanelKeyRotationWithout(ctx context.Context, old string, nodeIDs []string, now time.Time) error {
	nodes, err := sortedJSON(nodeIDs)
	if err != nil {
		return err
	}
	const same = `EXISTS (SELECT 1 FROM panel_ssh_key_rotation WHERE finished_at = 0 AND old_fingerprint = ?)
		AND (SELECT json_group_array(node_id) FROM (SELECT r.node_id ` + panelKeyOpenNodes + ` ORDER BY r.node_id)) = ?`
	_, err = s.batch(ctx,
		guard(same+` AND NOT EXISTS (SELECT 1 `+panelKeyOpenNodes+` AND r.attempts = 0)`, old, nodes),
		Stmt{Query: `UPDATE panel_ssh_key_rotation_node SET state = CASE state WHEN 'waiting' THEN 'lost' ELSE 'old_left' END, next_at = 0
			WHERE node_id IN (SELECT r.node_id ` + panelKeyOpenNodes + `)`},
		Stmt{Query: `UPDATE panel_ssh_key_rotation SET finished_at = ?, old_key_enc = X'' WHERE id = 1`, Args: []any{unix(now)}},
	)
	if !errors.Is(err, errGuard) {
		return err
	}
	var listed bool
	if err := s.R.QueryRowContext(ctx, `SELECT `+same, old, nodes).Scan(&listed); err != nil {
		return err
	}
	if !listed {
		return ErrPanelKeyNodesChanged
	}
	return ErrPanelKeyNotTried
}
