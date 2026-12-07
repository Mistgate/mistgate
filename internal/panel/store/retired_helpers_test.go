package store

import (
	"context"
	"testing"
)

// createLegacyInbound writes an inbound row the way a panel before the retire guard left it: old data may carry an inbound on
// a retired node, and the history proofs need such a row without CreateInbound refusing it.
func createLegacyInbound(t *testing.T, st *Store, in AccessInbound) {
	t.Helper()
	if _, err := st.W.ExecContext(context.Background(), `INSERT INTO inbound
		(id, profile_id, node_id, enabled, spec_version, state, created_at, updated_at)
		VALUES (?, ?, ?, 1, 1, 'active', ?, ?)`, in.ID, in.ProfileID, in.NodeID, unix(in.CreatedAt), unix(in.CreatedAt)); err != nil {
		t.Fatal(err)
	}
}
