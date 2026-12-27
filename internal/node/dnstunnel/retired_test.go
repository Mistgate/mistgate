package dnstunnel

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
)

// retiredTraffic is one Collect: the bytes it handed out.
func retiredTraffic(t *testing.T, e *eng) (up, down uint64) {
	t.Helper()
	got, err := e.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range got.Traffic {
		up += row.Up
		down += row.Down
	}
	return up, down
}

// slowConn gives its bytes, and takes them, only when the test lets it; Close does not wait for either.
type slowConn struct {
	net.Conn
	entered, let chan struct{}
}

func (c *slowConn) wait(n int) (int, error)     { c.entered <- struct{}{}; <-c.let; return n, nil }
func (c *slowConn) Read([]byte) (int, error)    { return c.wait(300) }
func (c *slowConn) Write(p []byte) (int, error) { return c.wait(len(p)) }
func (c *slowConn) Close() error                { return nil }

// A device is removed while its bytes are on the way: the connection closes, a Collect passes, and only then the bytes are
// counted. They belong to the next Collect.
func TestRemovedDeviceKeepsWhatItStillMoves(t *testing.T) {
	for name, move := range map[string]func(net.Conn){
		"read":  func(c net.Conn) { _, _ = c.Read(make([]byte, 512)) },
		"write": func(c net.Conn) { _, _ = c.Write(make([]byte, 300)) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			cs := &credState{id: "crd_1", inboundID: "dns1", kid: "k"}
			in := &inbound{e: h.e, ctx: context.Background()}
			slow := &slowConn{entered: make(chan struct{}), let: make(chan struct{})}
			cs.held.Add(1) // the open connection, as dial leaves it
			conn := &meteredConn{Conn: slow, in: in, cs: cs}
			done := make(chan struct{})
			go func() { defer close(done); move(conn) }()
			<-slow.entered
			h.e.retired = []*credState{cs}
			_ = conn.Close()
			if up, down := retiredTraffic(t, h.e); up+down != 0 {
				t.Fatalf("counted %d before anything moved", up+down)
			}
			close(slow.let)
			<-done
			if up, down := retiredTraffic(t, h.e); up+down != 300 {
				t.Fatalf("counted %d bytes of 300", up+down)
			}
			if len(h.e.retired) != 0 {
				t.Fatal("the credential is kept with nothing left to count")
			}
		})
	}
}

// The same for a DNS query that is waiting for its answer.
func TestRemovedDeviceKeepsItsDNSQuery(t *testing.T) {
	h := newHarness(t)
	h.dns = []string{"192.0.2.53:53"}
	cs := &credState{id: "crd_1", inboundID: "dns1", kid: "test"}
	in := &inbound{e: h.e, out: &ownResolver{}, ctx: context.Background()}
	in.idx.Store(&index{byKID: map[string]*credState{"test": cs}})
	asked, let := make(chan struct{}), make(chan struct{})
	h.e.env.NodeResolver = func() bool { close(asked); <-let; return false } // the query is in resolve and has not been answered
	query := dnsQuery("example.com")
	answered := make(chan int, 1)
	go func() {
		answer, err := in.resolve(context.Background(), "test", query)
		if err != nil {
			t.Error(err)
		}
		answered <- len(answer)
	}()
	<-asked
	cs.removed.Store(true)
	h.e.retired = []*credState{cs}
	retiredTraffic(t, h.e)
	close(let)
	size := <-answered
	if up, down := retiredTraffic(t, h.e); up != uint64(len(query)) || int(down) != size || size == 0 {
		t.Fatalf("counted %d up and %d down of %d and %d", up, down, len(query), size)
	}
	if len(h.e.retired) != 0 {
		t.Fatal("the credential is kept with nothing left to count")
	}
}

// slowDial is an egress whose connection is made only when the test lets it.
type slowDial struct {
	engine.Egress
	entered, let chan struct{}
}

func (e *slowDial) TCP(addr string) (net.Conn, error) {
	e.entered <- struct{}{}
	<-e.let
	return e.Egress.TCP(addr)
}

// A connection that is still being made when its device is removed: the device stays until the connection is closed.
func TestRemovedDeviceStaysWhileItsConnectionIsMade(t *testing.T) {
	h := newHarness(t)
	cs := &credState{id: "crd_1", inboundID: "dns1", kid: "k"}
	slow := &slowDial{Egress: h.out, entered: make(chan struct{}), let: make(chan struct{})}
	in := &inbound{e: h.e, out: slow, ctx: context.Background()}
	in.idx.Store(&index{byKID: map[string]*credState{"k": cs}})
	made := make(chan net.Conn, 1)
	go func() {
		conn, err := in.dial(context.Background(), "k", "tcp", "example.com:80")
		if err != nil {
			t.Error(err)
		}
		made <- conn
	}()
	<-slow.entered
	cs.removed.Store(true)
	h.e.retired = []*credState{cs}
	retiredTraffic(t, h.e)
	if len(h.e.retired) != 1 {
		t.Error("the device is forgotten while its connection is being made")
	}
	close(slow.let)
	if conn := <-made; conn != nil {
		_ = conn.Close()
	}
	retiredTraffic(t, h.e)
	if len(h.e.retired) != 0 {
		t.Error("the device is kept after its connection has closed")
	}
}

// An open connection holds its device once, a refused one leaves no hold.
func TestDialHoldsTheDevice(t *testing.T) {
	h := newHarness(t)
	cs := &credState{id: "crd_1", inboundID: "dns1", kid: "k"}
	in := &inbound{e: h.e, out: h.out, ctx: context.Background()}
	in.idx.Store(&index{byKID: map[string]*credState{"k": cs}})
	conn, err := in.dial(context.Background(), "k", "tcp", "example.com:80")
	if err != nil {
		t.Fatal(err)
	}
	if cs.held.Load() != 1 {
		t.Fatalf("an open connection holds %d times", cs.held.Load())
	}
	_ = conn.Close()
	_ = conn.Close()
	in.out = &fakeEgress{err: io.ErrUnexpectedEOF}
	_, refused := in.dial(context.Background(), "k", "tcp", "example.com:80")
	_, udp := in.dial(context.Background(), "k", "udp", "example.com:53")
	cs.removed.Store(true)
	_, removed := in.dial(context.Background(), "k", "tcp", "example.com:80")
	if refused == nil || udp == nil || removed == nil {
		t.Fatalf("dialed: %v, %v, %v", refused, udp, removed)
	}
	if n := cs.held.Load(); n != 0 {
		t.Fatalf("%d holds left with no connection", n)
	}
}

// Collect meets the last bytes of a removed device at every moment: none is lost between the counters and the hold.
func TestCollectLosesNothingOfARemovedDevice(t *testing.T) {
	const rounds, each = 300, 200
	h := newHarness(t)
	var want, got uint64
	for range rounds {
		creds := make([]*credState, each)
		for i := range creds {
			creds[i] = &credState{id: "crd_1", inboundID: "dns1"}
			creds[i].held.Store(1)
			creds[i].up.Store(1) // something to hand out, so that a Collect stays longer between the counters and the hold
		}
		want += 2 * each
		h.e.retired = append([]*credState(nil), creds...)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, cs := range creds {
				cs.down.Add(1)
				cs.held.Add(-1)
			}
		}()
		for running := true; running || len(h.e.retired) > 0; {
			select {
			case <-done:
				running = false
			default:
			}
			up, down := retiredTraffic(t, h.e)
			got += up + down
		}
	}
	if got != want {
		t.Fatalf("collected %d of %d", got, want)
	}
}
