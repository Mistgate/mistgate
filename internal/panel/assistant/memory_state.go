//go:build !js

package assistant

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	quipuembed "github.com/limeflash/quipu-embed/go"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

// memoryStore keeps the records of the memory module in the panel's database, each sealed for its admin.
type memoryStore struct {
	st    *store.Store
	vault *vault.Vault
	now   func() time.Time
}

var _ quipuembed.Store = memoryStore{}

// errMemoryDamaged: the record is there and does not open; asking again does not help.
var errMemoryDamaged = errors.New("assistant memory record does not open")

// memoryBusy tells a failure of the moment (the database, the time, the core itself) from a record that cannot be read: a damaged
// one, or one this core does not fit. What is not known to be the second is the first: nothing is thrown away for it.
func memoryBusy(err error) bool {
	return err != nil && !errors.Is(err, errMemoryDamaged) &&
		!slices.Contains([]quipuembed.Code{quipuembed.CodeState, quipuembed.CodeNewer, quipuembed.CodeContract}, quipuembed.CodeOf(err))
}

// memoryAnew in a context: the record there is not read, and what is saved takes its place.
type memoryAnew struct{}

// memorySaveGate in a context holds the *saveGate its saves go through.
type memorySaveGate struct{}

// saveGate lets the one who stops waiting for a call know that it is not saving now and will not save later.
type saveGate struct {
	mu     sync.Mutex
	closed bool
}

func (g *saveGate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

// Load gives nil, nil only when there is no record. One that does not open is an error: taken for "no notes yet", it would be written
// over by the next save.
func (m memoryStore) Load(ctx context.Context, adminID string) (*quipuembed.Record, error) {
	if ctx.Value(memoryAnew{}) != nil {
		return nil, nil
	}
	state, err := m.st.AssistantMemoryState(ctx, adminID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := m.vault.Open(state.Sealed, MemoryStateAAD(adminID))
	if err != nil {
		return nil, errMemoryDamaged
	}
	return &quipuembed.Record{Data: string(data), Rev: state.Rev}, nil
}

func (m memoryStore) Save(ctx context.Context, adminID, data string, rev int64, purgeAt time.Time) (bool, error) {
	if check, ok := ctx.Value(memorySaveCheck{}).(func(context.Context) error); ok {
		if err := check(ctx); err != nil {
			return false, err
		}
	}
	if ctx.Value(memoryAnew{}) != nil {
		err := m.st.ReplaceAssistantMemoryState(ctx, adminID, m.vault.Seal([]byte(data), MemoryStateAAD(adminID)), m.now())
		return err == nil, err
	}
	if gate, ok := ctx.Value(memorySaveGate{}).(*saveGate); ok {
		gate.mu.Lock()
		defer gate.mu.Unlock()
		if gate.closed {
			return false, context.Canceled
		}
	}
	return m.st.SaveAssistantMemoryState(ctx, adminID, m.vault.Seal([]byte(data), MemoryStateAAD(adminID)), rev, purgeAt, m.now())
}

func (m memoryStore) Due(ctx context.Context, now time.Time, limit int) ([]string, error) {
	return m.st.AssistantMemoryDue(ctx, now, limit)
}

func (m memoryStore) Count(ctx context.Context, adminID, day string, counters map[string]int64) error {
	return m.st.AddAssistantMemoryCounts(ctx, adminID, day, counters)
}

func (m memoryStore) Counts(ctx context.Context, q quipuembed.CountsQuery) ([]quipuembed.CounterRow, error) {
	counts, err := m.st.AssistantMemoryCounts(ctx, q.User, q.From, q.To)
	if err != nil {
		return nil, err
	}
	var rows []quipuembed.CounterRow
	for _, c := range counts { // ordered by day and admin: the counters of one row come together
		if n := len(rows); n == 0 || rows[n-1].Day != c.Day || rows[n-1].User != c.AdminID {
			rows = append(rows, quipuembed.CounterRow{User: c.AdminID, Day: c.Day, Counters: map[string]int64{}})
		}
		rows[len(rows)-1].Counters[c.Counter] = c.Value
	}
	return rows, nil
}

func (m memoryStore) Forget(ctx context.Context, adminID string) error {
	return m.st.ForgetAssistantMemory(ctx, adminID)
}
