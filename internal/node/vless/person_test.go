package vless

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/pipe"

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
