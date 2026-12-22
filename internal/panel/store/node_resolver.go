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
