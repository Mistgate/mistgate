package store

import (
	"context"
	"errors"
)

const profileOrderKey = "fleet.profile_order"

var ErrInvalidProfileOrder = errors.New("store: profile order contains an empty or repeated ID")

// ProfileOrder returns the last saved order verbatim, including since-deleted IDs.
func (s *Store) ProfileOrder(ctx context.Context) ([]string, error) {
	raw, err := s.Setting(ctx, profileOrderKey)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeIDOrder(raw)
}

// SetProfileOrder compares the saved snapshot and current membership in the same
// batch as the write. Reset compares only the snapshot, not membership.
func (s *Store) SetProfileOrder(ctx context.Context, previous, ordered []string) error {
	before, err := encodeIDOrder(previous, ErrInvalidProfileOrder)
	if err != nil {
		return err
	}
	after, err := encodeIDOrder(ordered, ErrInvalidProfileOrder)
	if err != nil {
		return err
	}

	const matchesPrevious = `coalesce((SELECT v FROM setting WHERE k = ?), '') = ?`
	var checks, write Stmt
	if after == "" {
		checks = guard(matchesPrevious, profileOrderKey, before)
		write = Stmt{Query: `DELETE FROM setting WHERE k = ?`, Args: []any{profileOrderKey}}
	} else {
		// Distinct requested IDs, equal counts and no unlisted profile imply exact membership.
		checks = guard(matchesPrevious+` AND (SELECT count(*) FROM profile) = CAST(? AS INTEGER)
			AND NOT EXISTS (SELECT 1 FROM profile WHERE id NOT IN (SELECT value FROM json_each(?)))`,
			profileOrderKey, before, len(ordered), after)
		write = Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?)
			ON CONFLICT(k) DO UPDATE SET v = excluded.v WHERE setting.v <> excluded.v`, Args: []any{profileOrderKey, after}}
	}
	_, err = s.batch(ctx, checks, write)
	if errors.Is(err, errGuard) {
		return ErrConflict
	}
	return err
}
