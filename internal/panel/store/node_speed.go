//go:build !js

package store

import "context"

// NodeSpeedRow is one run of the weekly speed measurement of a node to the fleet's own node in Russia (migration 00178). Rates are
// kilobits a second and times microseconds, whole numbers; the rows are a history, so the weeks can be compared. There is no address.
type NodeSpeedRow struct {
	NodeID                             string
	AtUnix, StartedUnix                int64
	Trigger, State, Error              string // trigger schedule | button; state done | error; error is the code of a failed run
	TargetID, TargetName               string
	DownKbit, UpKbit, PingUS, JitterUS int64
	Bytes                              int64 // what the run moved, both directions
}

const nodeSpeedColumns = `node_id, at_unix, started_unix, trigger, state, error, target_id, target_name, down_kbit, up_kbit, ping_us, jitter_us, bytes`

func (s *Store) AddNodeSpeed(ctx context.Context, r NodeSpeedRow) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO node_speed (`+nodeSpeedColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.NodeID, r.AtUnix, r.StartedUnix, r.Trigger, r.State, r.Error, r.TargetID, r.TargetName, r.DownKbit, r.UpKbit, r.PingUS, r.JitterUS, r.Bytes)
	return err
}

// NodeSpeeds is the runs of a node since a time, newest first, at most limit of them.
func (s *Store) NodeSpeeds(ctx context.Context, nodeID string, since int64, limit int) ([]NodeSpeedRow, error) {
	return s.nodeSpeeds(ctx, `SELECT `+nodeSpeedColumns+` FROM node_speed WHERE node_id = ? AND at_unix >= ? ORDER BY at_unix DESC LIMIT ?`, nodeID, since, limit)
}

// LatestNodeSpeeds is the newest run of every node that has one.
func (s *Store) LatestNodeSpeeds(ctx context.Context) ([]NodeSpeedRow, error) {
	return s.nodeSpeeds(ctx, `SELECT `+nodeSpeedColumns+` FROM node_speed AS a WHERE at_unix = (SELECT MAX(at_unix) FROM node_speed WHERE node_id = a.node_id) ORDER BY node_id`)
}

// LatestNodeSpeedDone is the newest run of a node that finished well, nil when there is none.
func (s *Store) LatestNodeSpeedDone(ctx context.Context, nodeID string) (*NodeSpeedRow, error) {
	rows, err := s.nodeSpeeds(ctx, `SELECT `+nodeSpeedColumns+` FROM node_speed WHERE node_id = ? AND state = 'done' ORDER BY at_unix DESC LIMIT 1`, nodeID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (s *Store) nodeSpeeds(ctx context.Context, query string, args ...any) ([]NodeSpeedRow, error) {
	rows, err := s.R.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeSpeedRow
	for rows.Next() {
		var r NodeSpeedRow
		if err := rows.Scan(&r.NodeID, &r.AtUnix, &r.StartedUnix, &r.Trigger, &r.State, &r.Error, &r.TargetID, &r.TargetName, &r.DownKbit, &r.UpKbit, &r.PingUS, &r.JitterUS, &r.Bytes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneNodeSpeeds drops the runs older than a time.
func (s *Store) PruneNodeSpeeds(ctx context.Context, before int64) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM node_speed WHERE at_unix < ?`, before)
	return err
}
