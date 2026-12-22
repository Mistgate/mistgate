package store

import (
	"context"
	"errors"
	"time"
)

// The mark node.resolver_given_unix: the node has to answer at its resolver's addresses always, switched on or off
// (NodeSettings.node_resolver_standby). It is stored BEFORE the address may go out to people. It is a latch: the first
// time stays, nothing takes it back and it goes with the node's row.

// ErrResolverOff: none of the nodes has the resolver switched on, so none of them is marked.
var ErrResolverOff = errors.New("store: the resolver is off on all of these nodes")

// GiveResolver marks the nodes of one subscription (or key) that may carry a resolver address. Success does not allow
// giving the address out: it only asks the nodes to answer always, and the address waits for them to report that they
// do. The caller leaves out nodes without "node-resolver/2".
//
// Nodes are marked only when at least one of the listed nodes is switched on, so an owner who switches the last one off
// a moment earlier does not get the standby on all of them for good. An error means that a node is left without the
// mark: ErrNotFound when one is unknown or retired (the others are marked), ErrResolverOff when none is on. marked says
// that something was written, also beside an error: the nodes need their settings then (Fleet.GiveResolver does both).
// Nothing is written when all of them have the mark: subscriptions are built often.
func (s *Store) GiveResolver(ctx context.Context, nodeIDs []string) (marked bool, err error) {
	list := jsonStrings(nodeIDs)
	// the listed nodes without the mark, and how many of them are unknown or retired
	left := func() (unmarked, gone int, err error) {
		err = s.R.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(n.id IS NULL), 0) FROM json_each(?) AS w
			LEFT JOIN node n ON n.id = w.value AND n.state <> 'retired'
			WHERE n.id IS NULL OR n.resolver_given_unix = 0`, list).Scan(&unmarked, &gone)
		return unmarked, gone, err
	}
	if unmarked, _, err := left(); err != nil || unmarked == 0 {
		return false, err
	}
	// The switch is read by the statement that writes the mark.
	res, err := s.W.ExecContext(ctx, `UPDATE node SET resolver_given_unix = ?1
		WHERE resolver_given_unix = 0 AND state <> 'retired' AND id IN (SELECT value FROM json_each(?2))
		AND EXISTS (SELECT 1 FROM node WHERE node_resolver = 1 AND state <> 'retired' AND id IN (SELECT value FROM json_each(?2)))`,
		unix(time.Now()), list)
	if err != nil {
		return false, err
	}
	written, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	unmarked, gone, err := left()
	switch {
	case err != nil || unmarked == 0:
	case gone > 0:
		err = ErrNotFound
	default:
		err = ErrResolverOff
	}
	return written > 0, err
}

// RestoreResolverGiven puts the mark back on a node whose agent holds it (ResolverHealth.address_given) while the
// database does not, as after restoring an older backup. No switch is asked: the mark was given before. The caller
// calls it only for a node without the mark, so that an ordinary report costs no write.
func (s *Store) RestoreResolverGiven(ctx context.Context, nodeID string) (marked bool, err error) {
	res, err := s.W.ExecContext(ctx, `UPDATE node SET resolver_given_unix = ? WHERE id = ? AND resolver_given_unix = 0 AND state <> 'retired'`,
		unix(time.Now()), nodeID)
	if err != nil {
		return false, err
	}
	written, err := res.RowsAffected()
	return written > 0, err
}

// NodeResolverReport is the latest StatsBatch.resolver of a node, as protojson. JSON "" = none.
type NodeResolverReport struct {
	JSON string
	// ReportedAt is when it was stored last, StateSince since when its mode, check and error code are as they are.
	ReportedAt, StateSince time.Time
}

// SetNodeResolver stores the node's latest resolver report. unmarked: the node does not have the mark of GiveResolver
// (see RestoreResolverGiven).
func (s *Store) SetNodeResolver(ctx context.Context, nodeID, reportJSON string, now time.Time) (unmarked bool, err error) {
	// The unqualified columns on the right of SET are the stored row's, before this update.
	results, err := s.batch(ctx,
		Stmt{Query: `INSERT INTO node_resolver (node_id, report_json, reported_at, state_since)
			SELECT id, ?2, ?3, ?3 FROM node WHERE id = ?1 AND state <> 'retired'
			ON CONFLICT (node_id) DO UPDATE SET report_json = excluded.report_json, reported_at = excluded.reported_at,
				state_since = CASE WHEN json_extract(report_json, '$.mode') IS json_extract(excluded.report_json, '$.mode')
					AND json_extract(report_json, '$.check') IS json_extract(excluded.report_json, '$.check')
					AND json_extract(report_json, '$.errorCode') IS json_extract(excluded.report_json, '$.errorCode')
				THEN state_since ELSE excluded.state_since END`, Args: []any{nodeID, reportJSON, unix(now)}},
		Stmt{Query: `SELECT id FROM node WHERE id = ? AND resolver_given_unix = 0 AND state <> 'retired'`, Args: []any{nodeID},
			Returning: true},
	)
	if err != nil {
		return false, err
	}
	return len(results[1].Rows) > 0, nil
}

// DeleteNodeResolver drops the node's report: the node said it serves the resolver's addresses no longer.
func (s *Store) DeleteNodeResolver(ctx context.Context, nodeID string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM node_resolver WHERE node_id = ?`, nodeID)
	return err
}

// NodeResolverReports is the report_json of every node that has a report, by node id.
func (s *Store) NodeResolverReports(ctx context.Context) (map[string]string, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT node_id, report_json FROM node_resolver`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, report string
		if err := rows.Scan(&id, &report); err != nil {
			return nil, err
		}
		out[id] = report
	}
	return out, rows.Err()
}

// maxResolverCount bounds one counter of one batch, so that a broken node cannot overflow the sums.
const maxResolverCount = 1 << 40

// ResolverCounts is what one StatsBatch adds to the node's resolver counters; PerMin is its rate.
type ResolverCounts struct {
	Queries, CacheHits, Blocked, Fallbacks, Servfail, PerMin uint64
}

// resolverHourStmt folds the counts into the node's hour row, inside the batch that commits the stats.
func resolverHourStmt(nodeID string, hourStart int64, c ResolverCounts, now time.Time) Stmt {
	n := func(v uint64) int64 { return int64(min(v, maxResolverCount)) }
	return Stmt{Query: `
		INSERT INTO node_resolver_hour (node_id, hour_start, queries, cache_hits, blocked, fallbacks, servfail, queries_per_min, counted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (node_id, hour_start) DO UPDATE SET
			queries = queries + excluded.queries, cache_hits = cache_hits + excluded.cache_hits, blocked = blocked + excluded.blocked,
			fallbacks = fallbacks + excluded.fallbacks, servfail = servfail + excluded.servfail,
			queries_per_min = excluded.queries_per_min, counted_at = excluded.counted_at`,
		Args: []any{nodeID, hourStart, n(c.Queries), n(c.CacheHits), n(c.Blocked), n(c.Fallbacks), n(c.Servfail), n(c.PerMin), unix(now)}}
}

// ResolverDay is the sum of the last 24 hour buckets, the current one included. PerMin and CountedAt are those of the
// latest batch with counts.
type ResolverDay struct {
	Queries, CacheHits, Blocked, Fallbacks, Servfail, PerMin uint64
	CountedAt                                                time.Time
}

// NodeResolverDays is the ResolverDay of every node that counted anything, by node id; a nodeID limits it to that node.
func (s *Store) NodeResolverDays(ctx context.Context, nodeID string, now time.Time) (map[string]ResolverDay, error) {
	since := now.UTC().Truncate(time.Hour).Add(-23 * time.Hour).Unix()
	// The node's condition is added only when asked: then the primary key finds its rows.
	where, args := `hour_start >= ?`, []any{since}
	if nodeID != "" {
		where, args = `node_id = ? AND hour_start >= ?`, []any{nodeID, since}
	}
	// With the one max() SQLite takes queries_per_min from the row that has it.
	rows, err := s.R.QueryContext(ctx, `SELECT node_id, sum(queries), sum(cache_hits), sum(blocked), sum(fallbacks), sum(servfail),
			queries_per_min, max(counted_at)
		FROM node_resolver_hour WHERE `+where+` GROUP BY node_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ResolverDay{}
	for rows.Next() {
		var id string
		var queries, hits, blocked, fallbacks, servfail, perMin, at int64
		if err := rows.Scan(&id, &queries, &hits, &blocked, &fallbacks, &servfail, &perMin, &at); err != nil {
			return nil, err
		}
		out[id] = ResolverDay{Queries: uint64(queries), CacheHits: uint64(hits), Blocked: uint64(blocked),
			Fallbacks: uint64(fallbacks), Servfail: uint64(servfail), PerMin: uint64(perMin), CountedAt: fromUnix(at)}
	}
	return out, rows.Err()
}

// PruneNodeResolverHours drops the hour rows older than the cut (the hour bucket that touches the cut stays).
func (s *Store) PruneNodeResolverHours(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.W.ExecContext(ctx, `DELETE FROM node_resolver_hour WHERE hour_start < ?`, hourBucket(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
