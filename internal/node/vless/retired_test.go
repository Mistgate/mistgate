package vless

import (
	"context"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/xtls/xray-core/common/buf"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/transport"
	"github.com/xtls/xray-core/transport/pipe"
)

// slowWriter takes the bytes for the client only when the test lets it.
type slowWriter struct{ entered, let chan struct{} }

func (w *slowWriter) WriteMultiBuffer(mb buf.MultiBuffer) error {
	w.entered <- struct{}{}
	<-w.let
	buf.ReleaseMulti(mb)
	return nil
}

// A key is removed while bytes are on their way to the client: its link ends, a Collect passes, and only then the bytes are
// counted. They belong to the next Collect.
func TestRemovedKeyKeepsWhatItStillMoves(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			f := newRuntimeFixture(t, false)
			target := "udp:203.0.113.10:53"
			if network == "udp" {
				egress := &fakeUDPEgress{}
				f.engine.out = func(string) (engine.Egress, error) { return egress, nil }
			} else {
				target = "tcp:" + startEchoServer(t).Addr().String()
			}
			spec := f.spec("node-a", "tcp")
			cred := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
			if _, err := f.engine.Apply(t.Context(), spec, []plugin.UserCred{cred}); err != nil {
				t.Fatal(err)
			}
			destination, err := xnet.ParseDestination(target)
			if err != nil {
				t.Fatal(err)
			}
			ctx := session.ContextWithInbound(context.Background(), &session.Inbound{User: &protocol.MemoryUser{Email: cred.CredID}})
			ctx = session.ContextWithOutbounds(ctx, []*session.Outbound{{Target: destination}})
			in := f.engine.inbounds[spec.ID]
			cs := in.idx.Load().byID[cred.CredID]
			upR, upW := pipe.New()
			slow := &slowWriter{entered: make(chan struct{}), let: make(chan struct{})}
			ended := make(chan struct{})
			go func() { defer close(ended); _ = in.dispatch(ctx, &transport.Link{Reader: upR, Writer: slow}) }()
			if err := upW.WriteMultiBuffer(buf.MultiBuffer{buf.FromBytes([]byte("last bytes"))}); err != nil {
				t.Fatal(err)
			}
			<-slow.entered

			if _, err := f.engine.Apply(t.Context(), spec, nil); err != nil {
				t.Fatal(err)
			}
			<-ended
			collect := func() uint64 {
				got, err := f.engine.Collect(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				_, down := trafficOf(got, cred.CredID)
				return down
			}
			if down := collect(); down != 0 {
				t.Fatalf("counted %d bytes before the client had them", down)
			}
			close(slow.let)
			waitFor(t, "the copies to end", func() bool { return cs.copies.Load() == 0 })
			if down := collect(); down != uint64(len("last bytes")) {
				t.Fatalf("counted %d bytes of %d", down, len("last bytes"))
			}
			if len(f.engine.retired) != 0 {
				t.Fatal("the key is kept with nothing left to count")
			}
		})
	}
}
