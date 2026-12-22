package hysteria2

import (
	"net"
	"testing"
	"time"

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
	for _, want := range []string{"tcp usr_a", "udp usr_a"} {
		if got := <-calls; got != want {
			t.Fatalf("egress was asked %q, want %q", got, want)
		}
	}
}
