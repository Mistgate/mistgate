//go:build !js

package store

import (
	"strings"
	"testing"
)

func TestSubMirrorStoreSQLite(t *testing.T) {
	subMirrorStoreProof(t, openTemp(t))
	subMirrorBatchProof(t, openTemp(t))
	subMirrorChosenProof(t, openTemp(t))
}

// A batch of a node's first transfer walks the index from the cursor and stops at its limit.
func TestSubMirrorSizesDoNotSortTheTable(t *testing.T) {
	rows, err := openTemp(t).R.QueryContext(t.Context(), `EXPLAIN QUERY PLAN `+subMirrorSizes, "n", 5)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var id, parent, unused int
		var step string
		if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
			t.Fatal(err)
		}
		t.Log(step)
		indexed = indexed || strings.HasPrefix(step, "SEARCH sub_mirror_record") && strings.Contains(step, "(seq>?)")
		if step == "SCAN sub_mirror_record" {
			t.Error("reads the whole table")
		}
	}
	if err := rows.Err(); err != nil || !indexed {
		t.Fatalf("the cursor is not looked up in the index: %v", err)
	}
}
