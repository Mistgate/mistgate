//go:build !js

package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	quipuembed "github.com/limeflash/quipu-embed/go"
	"github.com/mistgate/mistgate/internal/panel/assistant/memorycore"
)

// newMemoryOverStore is the memory module over the panel's own database, with the given model.
func newMemoryOverStore(t *testing.T, f *assistantFixture, model quipuembed.Model) (*quipuembed.Memory, memoryStore) {
	t.Helper()
	st := memoryStore{st: f.st, vault: f.vault, now: time.Now}
	return newMemory(t, st, model), st
}

func newMemory(t *testing.T, st quipuembed.Store, model quipuembed.Model) *quipuembed.Memory {
	t.Helper()
	memory, err := quipuembed.New(quipuembed.Options{Wasm: memorycore.Wasm, Store: st, Model: model,
		// the first call compiles the core; a slow runner must not turn that into a failure
		Limits: quipuembed.Limits{Learn: time.Minute, Recall: time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memory.Close() })
	return memory
}

// remembers is a model that proposes the whole message as a note.
func remembers(_ context.Context, r quipuembed.ModelRequest) (quipuembed.ModelReply, error) {
	_, message, _ := strings.Cut(r.User, "<message>")
	message, _, _ = strings.Cut(message, "</message>")
	message = strings.TrimSpace(message)
	b, _ := json.Marshal(map[string]any{"said": []string{message}, "changes": []any{map[string]string{"do": "add", "text": message, "quote": message}}})
	return quipuembed.ModelReply{Text: string(b), TokensIn: 10, TokensOut: 5}, nil
}

func memoryOf(t *testing.T, m *quipuembed.Memory, id string) *quipuembed.UserMemory {
	t.Helper()
	u, err := m.ForUser(id)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func noteTexts(t *testing.T, u *quipuembed.UserMemory) []string {
	t.Helper()
	notes, err := u.Notes.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, n := range notes {
		out = append(out, n.Text)
	}
	return out
}

func TestMemoryRecordIsSealedForItsAdmin(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := t.Context()
	memory, _ := newMemoryOverStore(t, f, remembers)
	alice, bob := memoryOf(t, memory, "adm_alice"), memoryOf(t, memory, "adm_bob")
	if got := alice.Learn(ctx, quipuembed.LearnInput{Message: "nl1 is the test node", From: "c1"}); got.Err != nil || len(got.Changes) != 1 {
		t.Fatalf("learn = %+v", got)
	}
	state, err := f.st.AssistantMemoryState(ctx, "adm_alice")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(state.Sealed, []byte("test node")) {
		t.Fatal("the record lies open in the database")
	}

	// alice's record under bob, and a damaged one: an error, and the row stays as it is
	damaged := bytes.Clone(state.Sealed)
	damaged[len(damaged)-1] ^= 1
	for name, sealed := range map[string][]byte{"another admin's": state.Sealed, "a damaged": damaged} {
		if err := f.st.ForgetAssistantMemory(ctx, "adm_bob"); err != nil {
			t.Fatal(err)
		}
		if ok, err := f.st.SaveAssistantMemoryState(ctx, "adm_bob", sealed, 0, time.Time{}, time.Now()); err != nil || !ok {
			t.Fatal(ok, err)
		}
		before, err := f.st.AssistantMemoryState(ctx, "adm_bob")
		if err != nil {
			t.Fatal(err)
		}
		if got := bob.Recall(ctx, "nl1"); got.Block != "" || quipuembed.CodeOf(got.Err) != quipuembed.CodeStore {
			t.Errorf("%s record: recall = %+v", name, got)
		}
		if got := bob.Learn(ctx, quipuembed.LearnInput{Message: "de1 is mine", From: "c2"}); quipuembed.CodeOf(got.Err) != quipuembed.CodeStore {
			t.Errorf("%s record: learn = %+v", name, got)
		}
		if after, err := f.st.AssistantMemoryState(ctx, "adm_bob"); err != nil || !reflect.DeepEqual(before, after) {
			t.Errorf("%s record was written over (%v)", name, err)
		}
	}
}

// meetingStore holds the first two saves until both have come: by then each has read the record without the other's note.
type meetingStore struct {
	memoryStore
	saves   atomic.Int32
	both    chan struct{}
	refused atomic.Int32
}

func (m *meetingStore) Save(ctx context.Context, adminID, data string, rev int64, purgeAt time.Time) (bool, error) {
	if m.saves.Add(1) == 2 {
		close(m.both)
	}
	select {
	case <-m.both:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	ok, err := m.memoryStore.Save(ctx, adminID, data, rev, purgeAt)
	if err == nil && !ok {
		m.refused.Add(1)
	}
	return ok, err
}

// Two conversations of one admin learn at once: the one that saves second is refused, reads again, and both notes stay.
func TestMemoryOfTwoConversationsAtOnce(t *testing.T) {
	f := newAssistantFixture(t)
	st := &meetingStore{memoryStore: memoryStore{st: f.st, vault: f.vault, now: time.Now}, both: make(chan struct{})}
	memory := newMemory(t, st, remembers)
	alice := memoryOf(t, memory, "adm_alice")
	var wg sync.WaitGroup
	for _, message := range []string{"nl1 is the test node", "I never restart de1 by day"} {
		wg.Go(func() {
			if got := alice.Learn(t.Context(), quipuembed.LearnInput{Message: message, From: message[:3]}); got.Err != nil || len(got.Changes) != 1 {
				t.Errorf("learn %q = %+v", message, got)
			}
		})
	}
	wg.Wait()
	if got := noteTexts(t, alice); len(got) != 2 {
		t.Fatalf("notes = %q, want both", got)
	}
	if st.refused.Load() == 0 {
		t.Fatal("the two never met: the test proves nothing")
	}
}

// What the person does while a message is still being learned wins over it.
func TestMemoryForgottenWhileLearning(t *testing.T) {
	for name, act := range map[string]func(context.Context, *quipuembed.UserMemory) error{
		"forget everything": func(ctx context.Context, u *quipuembed.UserMemory) error { return u.Notes.Clear(ctx) },
		"switch off": func(ctx context.Context, u *quipuembed.UserMemory) error {
			return u.SetEnabled(ctx, false, quipuembed.EnabledOptions{Clear: true})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAssistantFixture(t)
			var during func(context.Context) error
			memory, _ := newMemoryOverStore(t, f, func(ctx context.Context, r quipuembed.ModelRequest) (quipuembed.ModelReply, error) {
				if during != nil {
					if err := during(ctx); err != nil {
						t.Error(err)
					}
				}
				return remembers(ctx, r)
			})
			alice := memoryOf(t, memory, "adm_alice")
			if got := alice.Learn(t.Context(), quipuembed.LearnInput{Message: "nl1 is the test node", From: "c1"}); got.Err != nil {
				t.Fatal(got.Err)
			}
			during = func(ctx context.Context) error { return act(ctx, alice) }
			if got := alice.Learn(t.Context(), quipuembed.LearnInput{Message: "de1 is mine", From: "c1"}); got.Err != nil || len(got.Changes) != 0 {
				t.Errorf("the learn it interrupted = %+v", got)
			}
			if got := noteTexts(t, alice); len(got) != 0 {
				t.Fatalf("notes = %q, want none", got)
			}
		})
	}
}

func TestMemoryCountsAreRowsOfAdminAndDay(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := t.Context()
	st := memoryStore{st: f.st, vault: f.vault, now: time.Now}
	for _, c := range []struct {
		admin, day string
		counters   map[string]int64
	}{{"adm_a", "2026-12-26", map[string]int64{"added": 1, "learns": 2}}, {"adm_b", "2026-12-26", map[string]int64{"added": 3}}, {"adm_a", "2026-12-27", map[string]int64{"added": 4}}} {
		if err := st.Count(ctx, c.admin, c.day, c.counters); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Counts(ctx, quipuembed.CountsQuery{From: "2026-12-26", To: "2026-12-27"})
	want := []quipuembed.CounterRow{
		{User: "adm_a", Day: "2026-12-26", Counters: map[string]int64{"added": 1, "learns": 2}},
		{User: "adm_b", Day: "2026-12-26", Counters: map[string]int64{"added": 3}},
		{User: "adm_a", Day: "2026-12-27", Counters: map[string]int64{"added": 4}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %+v, %v; want %+v", got, err, want)
	}
}
