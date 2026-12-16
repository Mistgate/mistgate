//go:build !js

package store

import "context"

// NodeCheckRow is the most recent completed result for one check and family.
type NodeCheckRow struct {
	NodeID, Kind                        string
	Family                              int64
	AtUnix, StartedUnix                 int64
	Trigger, State, AddrTag, ResultJSON string
}

type NodeCheckChange struct {
	NodeID, Kind       string
	Family, AtUnix     int64
	OldValue, NewValue string
}

func (s *Store) PutNodeCheck(ctx context.Context, r NodeCheckRow) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO node_check (node_id, kind, family, at_unix, started_unix, trigger, state, addr_tag, result_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(node_id, kind, family) DO UPDATE SET
		at_unix=excluded.at_unix, started_unix=excluded.started_unix, trigger=excluded.trigger,
		state=excluded.state, addr_tag=excluded.addr_tag, result_json=excluded.result_json`,
		r.NodeID, r.Kind, r.Family, r.AtUnix, r.StartedUnix, r.Trigger, r.State, r.AddrTag, r.ResultJSON)
	return err
}

func (s *Store) NodeChecks(ctx context.Context, nodeID string) ([]NodeCheckRow, error) {
	return s.nodeChecks(ctx, `SELECT node_id, kind, family, at_unix, started_unix, trigger, state, addr_tag, result_json FROM node_check WHERE node_id = ? ORDER BY kind, family`, nodeID)
}

func (s *Store) AllNodeChecks(ctx context.Context, kind string) ([]NodeCheckRow, error) {
	return s.nodeChecks(ctx, `SELECT node_id, kind, family, at_unix, started_unix, trigger, state, addr_tag, result_json FROM node_check WHERE kind = ? ORDER BY node_id, family`, kind)
}

func (s *Store) nodeChecks(ctx context.Context, query, arg string) ([]NodeCheckRow, error) {
	rows, err := s.R.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeCheckRow
	for rows.Next() {
		var r NodeCheckRow
		if err := rows.Scan(&r.NodeID, &r.Kind, &r.Family, &r.AtUnix, &r.StartedUnix, &r.Trigger, &r.State, &r.AddrTag, &r.ResultJSON); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AddNodeCheckChange(ctx context.Context, r NodeCheckChange) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO node_check_change (node_id, kind, family, at_unix, old_value, new_value) VALUES (?, ?, ?, ?, ?, ?)`, r.NodeID, r.Kind, r.Family, r.AtUnix, r.OldValue, r.NewValue)
	return err
}

func (s *Store) NodeCheckChanges(ctx context.Context, nodeID string, since int64) ([]NodeCheckChange, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT node_id, kind, family, at_unix, old_value, new_value FROM node_check_change WHERE node_id = ? AND at_unix >= ? ORDER BY at_unix DESC`, nodeID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeCheckChange
	for rows.Next() {
		var r NodeCheckChange
		if err := rows.Scan(&r.NodeID, &r.Kind, &r.Family, &r.AtUnix, &r.OldValue, &r.NewValue); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) PruneNodeCheckChanges(ctx context.Context, before int64) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM node_check_change WHERE at_unix < ?`, before)
	return err
}
