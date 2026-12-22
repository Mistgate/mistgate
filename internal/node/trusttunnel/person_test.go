package trusttunnel

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	nodeengine "github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// personEgress tells people apart, as the node resolver's wrapper does, and notes whom each dial was for.
type personEgress struct {
	nodeengine.Egress
	user  string
	calls chan string
}

func (p personEgress) ForUser(id string) nodeengine.Egress { p.user = id; return p }
func (p personEgress) TCP(addr string) (net.Conn, error) {
	p.calls <- "tcp " + p.user
	return p.Egress.TCP(addr)
}
func (p personEgress) UDP(addr string) (nodeengine.EgressUDP, error) {
	p.calls <- "udp " + p.user
	return p.Egress.UDP(addr)
}

// The credential keeps its state when the panel gives it to another user; the next dials are the new user's.
func TestEgressIsAskedForThePerson(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-a", 0, 0)
	calls := make(chan string, 8)
	outbound := &testEgress{udpEcho: true, tcpAddr: echoBackend(t).listener.Addr().String()}
	h := newHarnessEnv(t, []plugin.UserCred{alice.cred}, outbound, timings{}, func(env *nodeengine.Env) {
		env.Egress = func(string) (nodeengine.Egress, error) { return personEgress{Egress: outbound, calls: calls}, nil }
	})
	use := func(person string) {
		t.Helper()
		client := newHTTP2Client(t, h.addr)
		response, writer := client.connect(t, "example.com:80", authValue(t, alice), true)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("CONNECT status = %d", response.StatusCode)
		}
		defer writer.Close()
		_, body, udp := openUDP(t, h, alice)
		defer udp.Close()
		writeUDPFrame(t, udp, udpFrame("192.0.2.1", 1111, "192.0.2.10", 443, "who"))
		if _, err := readUDPFrame(body); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"tcp " + person, "udp " + person} {
			select {
			case got := <-calls:
				if got != want {
					t.Fatalf("egress was asked %q, want %q", got, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("egress was not asked for %q", want)
			}
		}
	}
	use("person-a")
	state := h.in.idx.Load().byID["alice"]
	alice.cred.UserID = "person-b"
	if _, err := h.e.Apply(context.Background(), h.spec, []plugin.UserCred{alice.cred}); err != nil {
		t.Fatal(err)
	}
	if h.in.idx.Load().byID["alice"] != state {
		t.Fatal("the credential state was replaced, not updated")
	}
	use("person-b")
}
