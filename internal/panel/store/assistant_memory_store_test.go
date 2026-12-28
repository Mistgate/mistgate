package store

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

// assistantMemoryStoreProof runs on SQLite and on D1: the record of an admin with its revision, what is due, and the counters.
func assistantMemoryStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	now := time.UnixMilli(1_800_000_000_500).UTC()
	save := func(admin, text string, rev int64, purge time.Time, want bool) {
		t.Helper()
		ok, err := st.SaveAssistantMemoryState(ctx, admin, []byte(text), rev, purge, now)
		if err != nil || ok != want {
			t.Fatalf("save %q over %d = %v, %v; want %v", text, rev, ok, err, want)
		}
	}
	load := func(admin, text string) int64 {
		t.Helper()
		got, err := st.AssistantMemoryState(ctx, admin)
		if err != nil || string(got.Sealed) != text || got.Rev <= 0 {
			t.Fatalf("record of %s = %q, rev %d, %v; want %q", admin, got.Sealed, got.Rev, err, text)
		}
		return got.Rev
	}

	if _, err := st.AssistantMemoryState(ctx, "adm_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no record: %v", err)
	}
	save("adm_a", "update of nothing", 7, time.Time{}, false)
	save("adm_a", "one", 0, now, true)
	first := load("adm_a", "one")
	save("adm_a", "a second first", 0, now, false)
	save("adm_a", "two", first, now, true)
	second := load("adm_a", "two")
	if second == first {
		t.Fatal("a save kept the revision")
	}
	save("adm_a", "late", first, now, false)
	load("adm_a", "two")
	save("adm_b", "other", 0, now.Add(-time.Hour), true)
	save("adm_c", "nothing to clean", 0, time.Time{}, true)
	save("adm_d", "a millisecond early", 0, now.Add(time.Millisecond), true)

	due := func(limit int, want ...string) {
		t.Helper()
		if got, err := st.AssistantMemoryDue(ctx, now, limit); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("due = %v, %v; want %v", got, err, want)
		}
	}
	due(10, "adm_b", "adm_a")
	due(1, "adm_b")

	// several writers of one revision: one wins
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 5 {
		wg.Go(func() {
			ok, err := st.SaveAssistantMemoryState(ctx, "adm_a", []byte("race"), second, time.Time{}, now)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			if ok {
				won++
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d writers won, want 1", won)
	}

	add := func(admin, day string, counters map[string]int64) {
		t.Helper()
		if err := st.AddAssistantMemoryCounts(ctx, admin, day, counters); err != nil {
			t.Fatal(err)
		}
	}
	add("adm_a", "2026-12-26", map[string]int64{"added": 1})
	add("adm_a", "2026-12-27", map[string]int64{"added": 2, "tokensIn": 1800})
	add("adm_a", "2026-12-27", map[string]int64{"added": 3})
	add("adm_b", "2026-12-27", map[string]int64{"added": 5})
	add("adm_b", "2026-12-28", map[string]int64{"added": 9})
	add("adm_b", "2026-12-28", nil)
	counts := func(admin, from, to string, want ...AssistantMemoryCount) {
		t.Helper()
		if got, err := st.AssistantMemoryCounts(ctx, admin, from, to); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("counts of %q = %v, %v; want %v", admin, got, err, want)
		}
	}
	a27, in27, b27 := AssistantMemoryCount{"adm_a", "2026-12-27", "added", 5}, AssistantMemoryCount{"adm_a", "2026-12-27", "tokensIn", 1800}, AssistantMemoryCount{"adm_b", "2026-12-27", "added", 5}
	counts("", "2026-12-27", "2026-12-27", a27, in27, b27)
	counts("adm_a", "2026-12-26", "2026-12-28", AssistantMemoryCount{"adm_a", "2026-12-26", "added", 1}, a27, in27)

	// a failure of a new kind is a row like any other: no migration
	add("adm_f", "2026-12-29", map[string]int64{"failed_contract": 1, "failed_newer": 2})
	counts("adm_f", "2026-12-29", "2026-12-29", AssistantMemoryCount{"adm_f", "2026-12-29", "failed_contract", 1}, AssistantMemoryCount{"adm_f", "2026-12-29", "failed_newer", 2})

	// a writer that read before the forgetting does not bring the notes back, not even into a record as young as the one it read
	save("adm_e", "before", 0, time.Time{}, true)
	old := load("adm_e", "before")
	if err := st.ForgetAssistantMemory(ctx, "adm_e"); err != nil {
		t.Fatal(err)
	}
	save("adm_e", "back again", old, time.Time{}, false)
	save("adm_e", "new", 0, time.Time{}, true)
	save("adm_e", "back again", old, time.Time{}, false)
	load("adm_e", "new")

	if err := st.ForgetAssistantMemory(ctx, "adm_a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssistantMemoryState(ctx, "adm_a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after forgetting: %v", err)
	}
	counts("adm_a", "2026-12-01", "2026-12-31")
	load("adm_b", "other")
	counts("adm_b", "2026-12-27", "2026-12-27", b27)

	if err := st.DropAssistantMemoryCounts(ctx, "2026-12-28"); err != nil {
		t.Fatal(err)
	}
	counts("", "2026-01-01", "2026-12-28", AssistantMemoryCount{"adm_b", "2026-12-28", "added", 9})
}
