//go:build !js

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAssistantMemoryStore(t *testing.T) { assistantMemoryStoreProof(t, openTemp(t)) }

// The memory module tells the person that nothing was saved once its time is up, so a save must not go on after that.
func TestAssistantMemorySaveHeedsItsContext(t *testing.T) {
	st := openTemp(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := st.SaveAssistantMemoryState(ctx, "adm_a", []byte("late"), 0, time.Time{}, time.Now()); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("save after the end = %v, %v", ok, err)
	}
	if _, err := st.AssistantMemoryState(t.Context(), "adm_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a record was written: %v", err)
	}
}
