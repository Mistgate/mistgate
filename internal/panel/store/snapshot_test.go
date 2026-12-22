//go:build !js

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// The snapshot does not take the writer's connection: the panel goes on writing while it runs.
func TestSnapshotDoesNotUseTheWriter(t *testing.T) {
	s := openTemp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := s.W.BeginTx(ctx, nil) // the only writer connection is busy
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO setting (k, v) VALUES ('open', '1')`); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot.db")
	if err := s.SnapshotDatabase(ctx, path); err != nil {
		t.Fatal(err)
	}
	snap, err := OpenExisting(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var open int
	if err := snap.R.QueryRowContext(ctx, `SELECT count(*) FROM setting WHERE k = 'open'`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("the snapshot holds what was not committed: %d %v", open, err)
	}
}
