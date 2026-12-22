package mist

import (
	"net"
	"slices"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
)

// personEgress tells people apart, as the node resolver's wrapper does, and notes whom each dial was for.
type personEgress struct {
	engine.Egress
	user  string
	calls *[]string
}

func (p personEgress) ForUser(id string) engine.Egress { p.user = id; return p }
func (p personEgress) TCP(addr string) (net.Conn, error) {
	*p.calls = append(*p.calls, "tcp "+p.user)
	return p.Egress.TCP(addr)
}
func (p personEgress) UDP(addr string) (engine.EgressUDP, error) {
	*p.calls = append(*p.calls, "udp "+p.user)
	return p.Egress.UDP(addr)
}

func TestEgressIsAskedForThePerson(t *testing.T) {
	r := newRig(t)
	a, _ := r.issue(t, "a")
	var calls []string
	r.e.env.Egress = func(string) (engine.Egress, error) { return personEgress{Egress: r.out, calls: &calls}, nil }
	r.apply(t, a)
	in := r.e.inbounds[r.spec.ID]
	principal := in.idx.Load().byID["a"].principal
	for _, dest := range [][2]string{{"tcp", "echo.example.com:443"}, {"udp", "192.0.2.1:53"}} {
		c, err := in.dial(r.ctx, principal, dest[0], dest[1])
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	if want := []string{"tcp person", "udp person"}; !slices.Equal(calls, want) {
		t.Fatalf("egress was asked %q, want %q", calls, want)
	}
}
