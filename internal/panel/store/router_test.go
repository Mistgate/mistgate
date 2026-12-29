//go:build !js

package store

import (
	"context"
	"testing"
	"time"
)

func TestRouterStore(t *testing.T) { routerStoreProof(t, openTemp(t)) }

func TestRouterTurn(t *testing.T) { routerTurnProof(t, openTemp(t)) }

// A poll from the time of the backup must not pass as the next one.
func TestRestoredRouterForgetsItsNumber(t *testing.T) {
	st := openTemp(t)
	ctx := context.Background()
	if _, err := st.W.ExecContext(ctx, `INSERT INTO router (device_id, device_key_hash, public_key, bound_at, turn) VALUES ('dev_x', zeroblob(32), zeroblob(32), 1, 'old')`); err != nil {
		t.Fatal(err)
	}
	if err := st.HoldRestoredWork(ctx, time.Unix(9, 0)); err != nil {
		t.Fatal(err)
	}
	if r, err := st.Router(ctx, "dev_x"); err != nil || r.Turn != "" {
		t.Fatalf("router = %+v, %v", r, err)
	}
}
