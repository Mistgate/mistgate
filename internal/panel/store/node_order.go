package store

import (
	"context"
	"encoding/json"
	"errors"
)

const nodeOrderKey = "fleet.node_order"

var ErrInvalidNodeOrder = errors.New("store: node order contains an empty or repeated ID")

// NodeOrder returns the last saved order verbatim. No setting means automatic ordering.
func (s *Store) NodeOrder(ctx context.Context) ([]string, error) {
	raw, err := s.Setting(ctx, nodeOrderKey)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeIDOrder(raw)
}

func decodeIDOrder(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var order []string
	if err := json.Unmarshal([]byte(raw), &order); err != nil {
		return nil, err
	}
	return order, nil
}

func encodeIDOrder(ids []string, invalid error) (string, error) {
	if len(ids) == 0 {
		return "", nil
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, exists := seen[id]; id == "" || exists {
			return "", invalid
		}
		seen[id] = struct{}{}
	}
	raw, err := json.Marshal(ids)
	return string(raw), err
}

// SetNodeOrder compares the exact saved order and verifies the current fleet in the same
// batch as the write. An empty order resets to automatic, irrespective of fleet membership.
func (s *Store) SetNodeOrder(ctx context.Context, previous, ordered []string) error {
	before, err := encodeIDOrder(previous, ErrInvalidNodeOrder)
	if err != nil {
		return err
	}
	after, err := encodeIDOrder(ordered, ErrInvalidNodeOrder)
	if err != nil {
		return err
	}

	const matchesPrevious = `coalesce((SELECT v FROM setting WHERE k = ?), '') = ?`
	var checks, write Stmt
	if after == "" {
		checks = guard(matchesPrevious, nodeOrderKey, before)
		write = Stmt{Query: `DELETE FROM setting WHERE k = ?`, Args: []any{nodeOrderKey}}
	} else {
		// With distinct requested IDs, equal counts and no unlisted active ID imply exact membership.
		checks = guard(matchesPrevious+` AND (SELECT count(*) FROM node WHERE state <> 'retired') = CAST(? AS INTEGER)
			AND NOT EXISTS (SELECT 1 FROM node WHERE state <> 'retired' AND id NOT IN (SELECT value FROM json_each(?)))`,
			nodeOrderKey, before, len(ordered), after)
		write = Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?)
			ON CONFLICT(k) DO UPDATE SET v = excluded.v WHERE setting.v <> excluded.v`, Args: []any{nodeOrderKey, after}}
	}
	_, err = s.batch(ctx, checks, write)
	if errors.Is(err, errGuard) {
		return ErrConflict
	}
	return err
}
