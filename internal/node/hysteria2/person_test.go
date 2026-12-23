package hysteria2

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apernet/hysteria/core/v2/client"

	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
)

// personEgress tells people apart, as the node resolver's wrapper does, and notes whom each dial was for.
type personEgress struct {
	engine.Egress
	user  string
	calls chan string
}

func (p personEgress) ForUser(id string) engine.Egress { p.user = id; return p }
func (p personEgress) TCP(addr string) (net.Conn, error) {
	p.calls <- "tcp " + p.user
	return p.Egress.TCP(addr)
}
func (p personEgress) UDP(addr string) (engine.EgressUDP, error) {
	p.calls <- "udp " + p.user
	return p.Egress.UDP(addr)
}
func (p personEgress) CheckUDP(addr string) error {
	p.calls <- "check " + p.user
	return p.Egress.CheckUDP(addr)
}

func TestEgressIsAskedForThePerson(t *testing.T) {
	r := newRig(t, "")
	en := r.e.(*eng)
	direct, err := en.out("direct")
	if err != nil {
		t.Fatal(err)
	}
	calls := make(chan string, 8)
	en.out = func(string) (engine.Egress, error) { return personEgress{Egress: direct, calls: calls}, nil }
	r.apply(cred("a"))
	c := r.mustDial("a")
	if err := echoOnce(c, r.echo, payload(100)); err != nil {
		t.Fatal(err)
	}
	uc, err := c.UDP()
	if err != nil {
		t.Fatal(err)
	}
	defer uc.Close()
	if err := uc.Send([]byte("who"), udpEcho(t)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := uc.Receive(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("udp echo timed out")
	}
	if err := uc.Send([]byte("who"), udpEcho(t)); err != nil { // a second address in the session is checked
		t.Fatal(err)
	}
	for _, want := range []string{"tcp usr_a", "udp usr_a", "check usr_a"} {
		if got := <-calls; got != want {
			t.Fatalf("egress was asked %q, want %q", got, want)
		}
	}
}

// A person at the limit of UDP sessions loses the one quiet the longest; the new one works, and so does another person.
func TestUDPSessionsOfOnePersonAreLimited(t *testing.T) {
	r := newRig(t, "")
	en := r.e.(*eng)
	direct, err := en.out("direct")
	if err != nil {
		t.Fatal(err)
	}
	counted := &closeCounting{Egress: direct}
	limited := egress.NewUDPLimit(3).Wrap(counted)
	en.out = func(string) (engine.Egress, error) { return limited, nil }
	r.apply(cred("a"), cred("b"))
	a, b := r.mustDial("a"), r.mustDial("b")
	echo := udpEcho(t)
	ask := func(c client.Client) {
		t.Helper()
		u, err := c.UDP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { u.Close() })
		if err := u.Send([]byte("x"), echo); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { _, _, err := u.Receive(); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("udp echo timed out")
		}
	}
	for range 5 {
		ask(a)
	}
	ask(b)
	if opened, closed := counted.opened.Load(), counted.closed.Load(); opened != 6 || closed != 2 {
		t.Fatalf("sockets opened %d, closed %d; want 6 and 2", opened, closed)
	}
}

// closeCounting counts the UDP sockets the egress under it opens and closes.
type closeCounting struct {
	engine.Egress
	opened, closed atomic.Int32
}

func (c *closeCounting) UDP(addr string) (engine.EgressUDP, error) {
	u, err := c.Egress.UDP(addr)
	if err != nil {
		return nil, err
	}
	c.opened.Add(1)
	return &closeCounted{EgressUDP: u, n: &c.closed}, nil
}

type closeCounted struct {
	engine.EgressUDP
	n    *atomic.Int32
	once sync.Once
}

func (c *closeCounted) Close() error {
	c.once.Do(func() { c.n.Add(1) })
	return c.EgressUDP.Close()
}
