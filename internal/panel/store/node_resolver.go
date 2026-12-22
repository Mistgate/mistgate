package store

import (
	"context"
	"fmt"
	"time"
)

// GiveResolver marks nodes whose resolver address has been given out: people hold a subscription in which that address
// works on each of these nodes, so each has to answer there, switched on or off (NodeSettings.node_resolver_standby).
// The mark is a latch: the first time stays, nothing takes it back and it goes with the node's row.
//
// An error means that at least one of the nodes ends up without the mark (unknown or retired): the address must not go
// out then. marked says that something was written, also beside an error: the nodes need their settings then
// (Fleet.GiveResolver does both). Nothing is written when all of them have the mark: subscriptions are built often.
func (s *Store) GiveResolver(ctx context.Context, nodeIDs []string) (marked bool, err error) {
	list := jsonStrings(nodeIDs)
	unmarked := func() (n int, err error) {
		err = s.R.QueryRowContext(ctx, `SELECT count(*) FROM json_each(?) AS w WHERE NOT EXISTS
			(SELECT 1 FROM node WHERE id = w.value AND state <> 'retired' AND resolver_given_unix > 0)`, list).Scan(&n)
		return n, err
	}
	if n, err := unmarked(); err != nil || n == 0 {
		return false, err
	}
	res, err := s.W.ExecContext(ctx, `UPDATE node SET resolver_given_unix = ?
		WHERE resolver_given_unix = 0 AND state <> 'retired' AND id IN (SELECT value FROM json_each(?))`, unix(time.Now()), list)
	if err != nil {
		return false, err
	}
	written, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	n, err := unmarked()
	if err == nil && n > 0 {
		err = fmt.Errorf("store: %d of the nodes cannot be marked: %w", n, ErrNotFound)
	}
	return written > 0, err
}
