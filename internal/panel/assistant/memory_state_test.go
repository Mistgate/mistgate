//go:build !js

package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"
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

// A record that a newer core wrote is left as it is: neither read in part nor written over.
func TestMemoryRecordNewerThanTheCore(t *testing.T) {
	const old = `"on":true,"epoch":1,"next":1,"nextChange":1,"notes":[],"log":[],"forgotten":[]`
	for name, record := range map[string]string{"another format": `{"v":2,` + old + `}`, "an unknown field": `{"v":1,` + old + `,"later":1}`} {
		t.Run(name, func(t *testing.T) {
			f := newAssistantFixture(t)
			ctx := t.Context()
			memory, st := newMemoryOverStore(t, f, remembers)
			alice := memoryOf(t, memory, "adm_alice")
			if ok, err := st.Save(ctx, "adm_alice", record, 0, time.UnixMilli(1)); err != nil || !ok {
				t.Fatal(ok, err)
			}
			unchanged := sameMemoryState(t, f, "adm_alice")
			if got := alice.Recall(ctx, "nl1"); got.Block != "" || quipuembed.CodeOf(got.Err) != quipuembed.CodeNewer {
				t.Errorf("recall = %+v", got)
			}
			if got := alice.Learn(ctx, quipuembed.LearnInput{Message: "nl1 is the test node", From: "c1"}); quipuembed.CodeOf(got.Err) != quipuembed.CodeNewer {
				t.Errorf("learn = %+v", got)
			}
			if _, err := alice.Notes.Add(ctx, "nl1 is the test node", quipuembed.AddOptions{NoModel: true}); quipuembed.CodeOf(err) != quipuembed.CodeNewer {
				t.Errorf("add: %v", err)
			}
			if got, err := memory.Purge(ctx, 0); err != nil || got.Failed != 1 || got.Cleaned != 0 {
				t.Errorf("purge = %+v, %v", got, err)
			}
			unchanged()
			if n := memoryFailures(t, st, "adm_alice")["failed_newer"]; n != 2 {
				t.Errorf("failed_newer = %d, want the recall and the learn", n)
			}
		})
	}
}

// A core that speaks another contract is asked for nothing but its version, and the records stay.
func TestMemoryCoreOfAnotherContract(t *testing.T) {
	f := newAssistantFixture(t)
	ctx := t.Context()
	now, st := newMemoryOverStore(t, f, remembers)
	if got := memoryOf(t, now, "adm_alice").Learn(ctx, quipuembed.LearnInput{Message: "nl1 is the test node", From: "c1"}); got.Err != nil {
		t.Fatal(got.Err)
	}
	if _, err := f.st.W.ExecContext(ctx, `UPDATE assistant_memory_state SET purge_at=1`); err != nil {
		t.Fatal(err)
	}
	unchanged := sameMemoryState(t, f, "adm_alice")

	later, err := quipuembed.New(quipuembed.Options{Wasm: coreThatSays(`{"ok":true,"version":"9.0.0","contract":2,"reads":[1],"writes":1}`), Store: st, Model: remembers,
		Limits: quipuembed.Limits{Learn: time.Minute, Recall: time.Minute}})
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	alice := memoryOf(t, later, "adm_alice")
	if got := alice.Recall(ctx, "nl1"); got.Block != "" || quipuembed.CodeOf(got.Err) != quipuembed.CodeContract {
		t.Errorf("recall = %+v", got)
	}
	if got := alice.Learn(ctx, quipuembed.LearnInput{Message: "de1 is mine", From: "c2"}); quipuembed.CodeOf(got.Err) != quipuembed.CodeContract {
		t.Errorf("learn = %+v", got)
	}
	if got, err := later.Purge(ctx, 0); quipuembed.CodeOf(err) != quipuembed.CodeContract || got != (quipuembed.PurgeResult{}) {
		t.Errorf("purge = %+v, %v; want one error for all", got, err)
	}
	unchanged()
	if n := memoryFailures(t, st, "adm_alice")["failed_contract"]; n != 2 {
		t.Errorf("failed_contract = %d, want the recall and the learn", n)
	}
	// the core that fits is back: nothing was lost
	if got := noteTexts(t, memoryOf(t, now, "adm_alice")); len(got) != 1 {
		t.Errorf("notes = %q", got)
	}
}

// sameMemoryState remembers the admin's row; the function it gives checks that the row is still the same.
func sameMemoryState(t *testing.T, f *assistantFixture, adminID string) func() {
	t.Helper()
	before, err := f.st.AssistantMemoryState(t.Context(), adminID)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if after, err := f.st.AssistantMemoryState(t.Context(), adminID); err != nil || !reflect.DeepEqual(before, after) {
			t.Errorf("the record was touched (%v)", err)
		}
	}
}

func memoryFailures(t *testing.T, st memoryStore, adminID string) map[string]int64 {
	t.Helper()
	rows, err := st.Counts(t.Context(), quipuembed.CountsQuery{User: adminID, From: "2000-01-01", To: "2999-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		for name, n := range r.Counters {
			out[name] += n
		}
	}
	return out
}

// coreThatSays is the smallest WebAssembly module with the core's three functions; every call gets the same reply.
func coreThatSays(reply string) []byte { return fakeCore(reply, false) }

// hangingCore says that it fits and never comes back from any other request.
func hangingCore() []byte {
	return fakeCore(`{"ok":true,"version":"9.0.0","contract":1,"reads":[1],"writes":1}`, true)
}

func fakeCore(reply string, hangs bool) []byte {
	const at = 4096                                                                   // the request's place; the reply lies at 0
	number := func(n int) []byte { return []byte{byte(n&0x7f | 0x80), byte(n >> 7)} } // LEB128 of a number below 8192
	section := func(id byte, body ...[]byte) []byte {
		b := bytes.Join(body, nil)
		return slices.Concat([]byte{id}, number(len(b)), b)
	}
	export := func(name string, kind, index byte) []byte {
		return slices.Concat([]byte{byte(len(name))}, []byte(name), []byte{kind, index})
	}
	gives := func(n int) []byte { return slices.Concat([]byte{5, 0, 0x41}, number(n), []byte{0x0b}) }
	call := gives(len(reply))
	if hangs { // if the request is longer than 63 bytes, which that for the version is not: loop for ever
		call = slices.Concat([]byte{0, 0, 0x20, 1, 0x41, 63, 0x4b, 0x04, 0x40, 0x03, 0x40, 0x0c, 0, 0x0b, 0x0b, 0x41}, number(len(reply)), []byte{0x0b})
		call[0] = byte(len(call) - 1)
	}
	return slices.Concat([]byte("\x00asm\x01\x00\x00\x00"),
		section(1, []byte{3, 0x60, 1, 0x7f, 1, 0x7f, 0x60, 2, 0x7f, 0x7f, 1, 0x7f, 0x60, 0, 1, 0x7f}),
		section(3, []byte{3, 0, 1, 2}),
		section(5, []byte{1, 0, 1}),
		section(7, []byte{4}, export("memory", 2, 0), export("qe_alloc", 0, 0), export("qe_call", 0, 1), export("qe_out", 0, 2)),
		section(10, []byte{3}, gives(at), call, gives(0)),
		section(11, []byte{1, 0, 0x41, 0, 0x0b}, number(len(reply)), []byte(reply)))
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
