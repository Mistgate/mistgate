package mirror

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// passStore is a list of chosen nodes that counts its reads and, while hold is set, makes them wait for it.
type passStore struct {
	mu    sync.Mutex
	nodes []store.SubMirrorChoice
	err   error
	hold  chan struct{}
	reads int
}

func (s *passStore) SubMirrorChoices(ctx context.Context) ([]store.SubMirrorChoice, error) {
	s.mu.Lock()
	s.reads++
	hold := s.hold
	s.mu.Unlock()
	if hold != nil {
		<-hold
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nodes, cmp.Or(s.err, ctx.Err())
}

func (s *passStore) set(err error, hold chan struct{}, nodes ...store.SubMirrorChoice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes, s.err, s.hold = nodes, err, hold
}

func (s *passStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func TestPass(t *testing.T) {
	key := make([]byte, 32)
	a, b := store.SubMirrorChoice{NodeID: "nod_a", CreatedAt: 1}, store.SubMirrorChoice{NodeID: "nod_b", CreatedAt: 1}
	st := &passStore{}
	st.set(nil, nil, a, b)
	now := time.Unix(1000, 0)
	p := NewPass(st, key, nil, func() time.Time { return now })
	header := func(n store.SubMirrorChoice) string { return n.NodeID + " " + PassSecret(key, n.NodeID, n.CreatedAt) }
	trusted := func(h string, want string) {
		t.Helper()
		if id, ok := p.Node(t.Context(), h); id != want || ok != (want != "") {
			t.Fatalf("Node(%q) = %q, %v; want %q", h, id, ok, want)
		}
	}

	// A stranger's header, however close to a real one, costs no read.
	good := PassSecret(key, "nod_a", 1)
	for _, h := range []string{"", "nod_a", "nod_a garbage", "nod_a 1", "nod_a 1.", "nod_a 2" + good[1:], "nod_a 01" + good[1:], "nod_a " + good + "A",
		"nod_b " + good, "nod_a " + PassSecret([]byte("another key"), "nod_a", 1)} {
		trusted(h, "")
	}
	if n := st.count(); n != 0 {
		t.Fatalf("inventions cost %d reads", n)
	}
	trusted(header(a), "nod_a")
	trusted(header(b), "nod_b")
	trusted(header(store.SubMirrorChoice{NodeID: "nod_c", CreatedAt: 1}), "")
	if n := st.count(); n != 1 {
		t.Fatalf("%d reads for requests of one moment", n)
	}

	// Unchosen or retired (the store leaves it out) is trusted until the list is read again; chosen again is a new secret.
	st.set(nil, nil, store.SubMirrorChoice{NodeID: "nod_b", CreatedAt: 2})
	trusted(header(a), "nod_a")
	now = now.Add(passListFor)
	trusted(header(a), "")
	trusted(header(b), "")
	b.CreatedAt = 2
	trusted(header(b), "nod_b")

	// While one reads, the others go on with the old list.
	hold := make(chan struct{})
	st.set(nil, hold, b)
	now = now.Add(passListFor)
	before := st.count()
	read := make(chan struct{})
	go func() {
		defer close(read)
		p.Node(context.Background(), header(b))
	}()
	for st.count() == before {
		time.Sleep(time.Millisecond)
	}
	trusted(header(b), "nod_b")
	close(hold)
	<-read
	if n := st.count() - before; n != 1 {
		t.Fatalf("%d reads at once", n)
	}

	// A store that fails: nothing new is trusted, the old list lives for passListMax, and the failure is not retried at once.
	st.set(errors.New("down"), nil)
	now = now.Add(passListFor)
	before = st.count()
	trusted(header(b), "nod_b")
	trusted(header(a), "")
	if n := st.count() - before; n != 1 {
		t.Fatalf("%d reads right after a failure", n)
	}
	now = now.Add(passListMax)
	trusted(header(b), "")
}

func TestPassNames(t *testing.T) {
	st := &passStore{}
	st.set(nil, nil, store.SubMirrorChoice{NodeID: "nod_b", Name: "b.example.com"}, store.SubMirrorChoice{NodeID: "nod_new"},
		store.SubMirrorChoice{NodeID: "nod_a", Name: "a.example.com"})
	now := time.Unix(1000, 0)
	p := NewPass(st, make([]byte, 32), nil, func() time.Time { return now })
	names := func(want ...string) {
		t.Helper()
		if got, err := p.Names(t.Context()); err != nil || !slices.Equal(got, want) {
			t.Fatalf("names = %q, %v; want %q", got, err, want)
		}
	}
	names("b.example.com", "a.example.com")
	st.set(errors.New("down"), nil)
	now = now.Add(passListFor)
	names("b.example.com", "a.example.com")
	now = now.Add(passListMax)
	if got, err := p.Names(t.Context()); err == nil { // not "there are none": the apps would forget them
		t.Fatalf("names of a list that is too old: %q", got)
	}
	st.set(nil, nil)
	now = now.Add(passRetry)
	names()
}

// The first requests of a process wait for the one read instead of being refused or reading too.
func TestPassColdStart(t *testing.T) {
	key := make([]byte, 32)
	hold := make(chan struct{})
	st := &passStore{}
	st.set(nil, hold, store.SubMirrorChoice{NodeID: "nod_a", CreatedAt: 1})
	p := NewPass(st, key, nil, nil)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, ok := p.Node(context.Background(), "nod_a "+PassSecret(key, "nod_a", 1)); !ok {
				t.Error("a chosen node is refused")
			}
		})
	}
	for st.count() == 0 {
		time.Sleep(time.Millisecond)
	}
	close(hold)
	wg.Wait()
	if n := st.count(); n != 1 {
		t.Fatalf("%d reads", n)
	}

	// A request that was given up still reads the list for the others.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := NewPass(st, key, nil, nil).Node(gone, "nod_a "+PassSecret(key, "nod_a", 1)); !ok {
		t.Error("the read ended with the request that began it")
	}
}
