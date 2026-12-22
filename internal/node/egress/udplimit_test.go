package egress

import (
	"errors"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
)

type stubUDP struct{ closed int }

func (s *stubUDP) ReadFrom([]byte) (int, string, error) {
	if s.closed > 0 {
		return 0, "", errors.New("closed")
	}
	return 1, "203.0.113.1:1", nil
}
func (s *stubUDP) WriteTo(b []byte, _ string) (int, error) { return len(b), nil }
func (s *stubUDP) Close() error                            { s.closed++; return nil }

type stubEgress struct {
	engine.Egress
	opened []*stubUDP
}

func (s *stubEgress) UDP(string) (engine.EgressUDP, error) {
	c := &stubUDP{}
	s.opened = append(s.opened, c)
	return c, nil
}

// One limit over two exits: a person at the limit loses the session quiet the longest, on whichever exit, and nobody
// else's. A closed session gives its place back.
func TestUDPLimitPerPerson(t *testing.T) {
	l := NewUDPLimit(2)
	a, b := &stubEgress{}, &stubEgress{}
	direct, warp := l.Wrap(a), l.Wrap(b)
	open := func(e engine.Egress) engine.EgressUDP {
		c, err := e.UDP("203.0.113.1:1")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := open(engine.ForUser(direct, "alice"))
	second := open(engine.ForUser(warp, "alice"))
	other := open(engine.ForUser(direct, "bob"))
	nobody := open(direct)
	first.WriteTo([]byte("x"), "203.0.113.1:1") // now the second is the quietest
	third := open(engine.ForUser(direct, "alice"))
	if b.opened[0].closed != 1 || a.opened[0].closed != 0 || a.opened[1].closed != 0 || a.opened[2].closed != 0 {
		t.Fatalf("closed: direct %v %v %v, warp %v", a.opened[0].closed, a.opened[1].closed, a.opened[2].closed, b.opened[0].closed)
	}
	first.Close()
	third.ReadFrom(make([]byte, 8))
	open(engine.ForUser(direct, "alice")) // the place of the closed one: nothing is pushed out
	if a.opened[3].closed != 0 {
		t.Fatal("a session was closed although a place was free")
	}
	second.Close()
	other.Close()
	nobody.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.open) != 1 || len(l.open["alice"]) != 2 {
		t.Fatalf("counted after the closes: %v", l.open)
	}
}
