package vless

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/pipe"

	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// personEgress tells people apart and notes whom each dial was for; every dial fails.
type personEgress struct {
	user  string
	calls *[]string
}

func (p personEgress) ForUser(id string) engine.Egress { p.user = id; return p }
func (p personEgress) TCP(string) (net.Conn, error) {
	*p.calls = append(*p.calls, "tcp "+p.user)
	return nil, errors.New("no dial")
}
func (p personEgress) UDP(string) (engine.EgressUDP, error) {
	*p.calls = append(*p.calls, "udp "+p.user)
	return nil, errors.New("no dial")
}
func (personEgress) CheckUDP(string) error { return nil }

func TestEgressIsAskedForThePerson(t *testing.T) {
	f := newRuntimeFixture(t, false)
	var calls []string
	f.engine.out = func(string) (engine.Egress, error) { return personEgress{calls: &calls}, nil }
	spec := f.spec("node-a", "tcp")
	cred := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
	if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{cred}); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"tcp:203.0.113.10:443", "udp:203.0.113.10:53"} {
		target, err := xnet.ParseDestination(address)
		if err != nil {
			t.Fatal(err)
		}
		up, _ := pipe.New()
		_, down := pipe.New()
		ctx := session.ContextWithInbound(context.Background(), &session.Inbound{User: &protocol.MemoryUser{Email: cred.CredID}})
		ctx = session.ContextWithOutbounds(ctx, []*session.Outbound{{Target: target}})
		_ = f.engine.inbounds[spec.ID].dispatch(ctx, &transport.Link{Reader: up, Writer: down})
	}
	if want := []string{"tcp user-alice", "udp user-alice"}; !slices.Equal(calls, want) {
		t.Fatalf("egress was asked %q, want %q", calls, want)
	}
}

// Mux streams are links on one client connection. A person at the limit of UDP sessions loses the stream quiet the
// longest; the connection stays, the others go on and another person is not touched.
func TestUDPSessionsOfOnePersonAreLimited(t *testing.T) {
	f := newRuntimeFixture(t, false)
	limited := egress.NewUDPLimit(2).Wrap(&multiSocketUDPEgress{})
	f.engine.out = func(string) (engine.Egress, error) { return limited, nil }
	spec := f.spec("node-a", "xhttp")
	alice := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
	bob := testCredential("bob", "7b0d0d8e-4a42-4e0a-9c57-1f3f9a3f2c11")
	if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{alice, bob}); err != nil {
		t.Fatal(err)
	}
	in := f.engine.inbounds[spec.ID]
	client, peer := net.Pipe()
	defer peer.Close()
	shared := &closeCountConn{Conn: client}
	target, err := xnet.ParseDestination("udp:203.0.113.10:53")
	if err != nil {
		t.Fatal(err)
	}
	start := func(cred plugin.UserCred) manualUDPLink {
		l := startManualUDPLink(t, in, cred, shared, target)
		t.Cleanup(func() { _ = l.up.Close() })
		l.sendAndExpect(t, []byte("open"))
		return l
	}
	first, second := start(alice), start(alice)
	other := start(bob)
	third := start(alice)
	select {
	case <-first.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the oldest session was not ended")
	}
	for _, l := range []manualUDPLink{second, third, other} {
		l.sendAndExpect(t, []byte("still here"))
	}
	if n := shared.closes.Load(); n != 0 {
		t.Fatalf("the shared connection was closed %d times", n)
	}
}
