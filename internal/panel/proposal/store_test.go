//go:build !js

package proposal

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// After the migrations the mode table is empty, so every kind resolves to suggest from the default: an update never turns the
// panel to auto.
func TestMigratedStoreHasNoModeAndResolvesToSuggest(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.ListAutomationModes(context.Background(), "")
	if err != nil || len(rows) != 0 {
		t.Fatalf("automation modes after the migrations = %v, %v", rows, err)
	}
	for kind := range Kinds {
		if mode, source := Resolve(rows, kind, "nod_a", "prf_a", "inb_a"); mode != ModeSuggest || source != SourceDefault {
			t.Errorf("%s resolves to %s from %s", kind, mode, source)
		}
	}
}
