package dnstunnel

import (
	"context"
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

// The credential keeps its state when the panel gives it to another user; the next dials are the new user's.
func TestEgressIsAskedForThePerson(t *testing.T) {
	h := newHarness(t)
	var calls []string
	h.e.out = func(string) (engine.Egress, error) { return personEgress{Egress: h.out, calls: &calls}, nil }
	alice := makeCred(t, "alice", 1)
	use := func() {
		t.Helper()
		h.apply(alice)
		in := h.e.inbounds["dns1"]
		kid := in.idx.Load().byID["alice"].kid
		conn, err := in.dial(context.Background(), kid, "tcp", "echo.example.com:80")
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		if _, err := in.resolve(context.Background(), kid, dnsQuery("example.com")); err != nil {
			t.Fatal(err)
		}
	}
	use()
	state := h.e.inbounds["dns1"].idx.Load().byID["alice"]
	alice.cred.UserID = "person-b"
	use()
	if h.e.inbounds["dns1"].idx.Load().byID["alice"] != state {
		t.Fatal("the credential state was replaced, not updated")
	}
	want := []string{"tcp person-alice", "udp person-alice", "tcp person-b", "udp person-b"}
	if !slices.Equal(calls, want) {
		t.Fatalf("egress was asked %q, want %q", calls, want)
	}
}
