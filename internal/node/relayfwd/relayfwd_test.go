package relayfwd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The forwards of these tests listen on a port the kernel picks (Forward.Address with port 0; Port only has to be set) and
// are reached at the address they hold. A deadline is a safety net against a hang, never what a test waits for.

const deadline = 10 * time.Second

func tcpEcho(t *testing.T, network, addr string) net.Listener {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return ln
}

func udpEcho(t *testing.T, network, addr string) *net.UDPConn {
	t.Helper()
	pc := udpSocket(t, network, addr)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := pc.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteToUDPAddrPort(buf[:n], from)
		}
	}()
	return pc
}

func udpSocket(t *testing.T, network, addr string) *net.UDPConn {
	t.Helper()
	ua, err := net.ResolveUDPAddr(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenUDP(network, ua)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	return pc
}

func addrPort(t *testing.T, a net.Addr) netip.AddrPort {
	t.Helper()
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		t.Fatal(err)
	}
	return ap
}

// start runs the forwards on s and returns the address each one listens on, by id.
func start(t *testing.T, s *Server, fws ...Forward) map[string]string {
	t.Helper()
	if errs := s.Sync(fws); len(errs) != 0 {
		t.Fatalf("sync: %v", errs)
	}
	out := map[string]string{}
	for _, fw := range fws {
		f := running(t, s, fw.ID)
		if f.tcp != nil {
			out[fw.ID] = f.tcp.Addr().String()
		} else {
			out[fw.ID] = f.udp[0].conn.LocalAddr().String()
		}
	}
	return out
}

func running(t *testing.T, s *Server, id string) *forward {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.forwards[id]
	if f == nil {
		t.Fatalf("forward %s is not running", id)
	}
	return f
}

func sessions(f *forward) map[sessionKey]*udpSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[sessionKey]*udpSession, len(f.sessions))
	for k, s := range f.sessions {
		out[k] = s
	}
	return out
}

// roundTrip sends text over c and reads it back from the echo behind the forward.
func roundTrip(t *testing.T, c net.Conn, text string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(deadline))
	if _, err := c.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(text))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != text {
		t.Fatalf("echo = %q, %v", got, err)
	}
}

// refused says the forward closed c without passing anything on.
func refused(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(deadline))
	n, err := c.Read(make([]byte, 1))
	if n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a connection that should be closed was not: %d, %v", n, err)
	}
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, deadline)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func mustAddr(t *testing.T, s string) net.Addr {
	t.Helper()
	a, err := net.ResolveUDPAddr("udp", s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func udpClient(t *testing.T, addr string) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addrPort(t, mustAddr(t, addr))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func send(t *testing.T, c *net.UDPConn, b []byte) {
	t.Helper()
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
}

func clientReads(t *testing.T, c *net.UDPConn, want string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(deadline))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != want {
		t.Fatalf("the client read %q, %v; want %q", buf[:n], err, want)
	}
}

// exitReads is the exit taking one datagram; it returns the datagram and the forwarder's socket it came from.
func exitReads(t *testing.T, exit *net.UDPConn) ([]byte, netip.AddrPort) {
	t.Helper()
	_ = exit.SetReadDeadline(time.Now().Add(deadline))
	buf := make([]byte, 65536)
	n, from, err := exit.ReadFromUDPAddrPort(buf)
	if err != nil {
		t.Fatalf("the exit read nothing: %v", err)
	}
	return buf[:n], from
}

func exitAnswers(t *testing.T, exit *net.UDPConn, to netip.AddrPort, b []byte) {
	t.Helper()
	if _, err := exit.WriteToUDPAddrPort(b, to); err != nil {
		t.Fatal(err)
	}
}

// A TCP port carried to an IPv6 exit: both directions pass and every byte is counted. Close waits for the pair to end, so the
// counters it leaves are final.
func TestTCPForwardToIPv6(t *testing.T) {
	echo := tcpEcho(t, "tcp6", "[::1]:0")
	s := New()
	at := start(t, s, Forward{ID: "rly_a", Network: "tcp", Port: 1, To: addrPort(t, echo.Addr()), Address: "127.0.0.1:0"})
	roundTrip(t, dial(t, at["rly_a"]), "hello over the family")
	f := running(t, s, "rly_a")
	s.Close()
	if c := f.counters(); c.Bytes != 21 || c.BytesBack != 21 {
		t.Fatalf("counters = %+v, want 21 bytes each way", c)
	}
}

// A UDP port carried to an IPv6 exit: datagrams pass both ways and are counted one by one.
func TestUDPForwardToIPv6(t *testing.T) {
	echo := udpEcho(t, "udp6", "[::1]:0")
	s := New()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, echo.LocalAddr()), Address: "127.0.0.1:0"})
	conn, err := net.Dial("udp", at["rly_u"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for range 3 {
		roundTrip(t, conn, "ping")
	}
	f := running(t, s, "rly_u")
	s.Close()
	if c := f.counters(); c.Bytes != 12 || c.BytesBack != 12 || c.Packets != 3 || c.PacketsBack != 3 {
		t.Fatalf("counters = %+v, want 3 datagrams of 4 bytes each way", c)
	}
}

// A client that closes its writing still reads the whole answer, however long the exit takes to give it: the end of one
// direction half-closes the other side, it does not start a countdown.
func TestHalfCloseKeepsTheOtherDirection(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	answer := bytes.Repeat([]byte("answer "), 150000) // about 1 MiB
	served := make(chan error, 1)
	go func() {
		c, err := exit.Accept()
		if err != nil {
			served <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(deadline))
		if _, err := io.ReadAll(c); err != nil { // returns at the client's half-close, passed on by the forwarder
			served <- err
			return
		}
		_, err = c.Write(answer)
		served <- err
	}()
	s := New()
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "tcp", Port: 1, To: addrPort(t, exit.Addr()), Address: "127.0.0.1:0"})
	c := dial(t, at["rly_a"])
	_ = c.SetDeadline(time.Now().Add(deadline))
	if _, err := c.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	if err := c.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(c)
	if err != nil || !bytes.Equal(got, answer) {
		t.Fatalf("the answer after a half-close: %d of %d bytes, %v", len(got), len(answer), err)
	}
	if err := <-served; err != nil {
		t.Fatalf("the exit: %v", err)
	}
}

// A pair that moves nothing either way for PairIdle is closed, and gives its place back.
func TestIdlePairIsClosed(t *testing.T) {
	exit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer exit.Close()
	held := make(chan net.Conn, 1)
	go func() { // the exit accepts and never says a word
		if c, err := exit.Accept(); err == nil {
			held <- c
		}
	}()
	s := New()
	s.PairIdle = 50 * time.Millisecond
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "tcp", Port: 1, To: addrPort(t, exit.Addr()), Address: "127.0.0.1:0"})
	refused(t, dial(t, at["rly_a"]))
	select {
	case c := <-held:
		c.Close()
	case <-time.After(deadline):
		t.Fatal("the exit never saw the pair")
	}
}

// The same list again keeps the forward and its connections; a forward taken out of the list stops and leaves the others alone;
// a changed target starts the forward again.
func TestSyncKeepsWhatDidNotChange(t *testing.T) {
	echo := tcpEcho(t, "tcp4", "127.0.0.1:0")
	to := addrPort(t, echo.Addr())
	a := Forward{ID: "rly_a", Network: "tcp", Port: 1, To: to, Address: "127.0.0.1:0"}
	b := Forward{ID: "rly_b", Network: "tcp", Port: 2, To: to, Address: "127.0.0.1:0"}
	s := New()
	defer s.Close()
	at := start(t, s, a, b)
	ca := dial(t, at["rly_a"])
	roundTrip(t, ca, "one")

	if errs := s.Sync([]Forward{a, b}); len(errs) != 0 {
		t.Fatalf("the same forwards again: %v", errs)
	}
	roundTrip(t, ca, "two")
	if errs := s.Sync([]Forward{a}); len(errs) != 0 {
		t.Fatalf("one forward taken out: %v", errs)
	}
	roundTrip(t, ca, "three")
	if c, err := net.DialTimeout("tcp", at["rly_b"], deadline); err == nil {
		c.Close()
		t.Fatal("the port of a forward taken out still accepts")
	}

	a.To = netip.AddrPortFrom(to.Addr(), 9)
	if errs := s.Sync([]Forward{a}); len(errs) != 0 {
		t.Fatalf("a changed target: %v", errs)
	}
	refused(t, ca)
}

// A pair over the ceiling of its port, of the node (shared by the ports) or of its source is closed at once; a place given
// back takes the next one. The ceilings count pairs, not sockets.
func TestPairCeilings(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	to := addrPort(t, ln.Addr())
	s := New()
	s.PairsPerPort, s.PairsPerNode = 2, 3
	closed := make(chan struct{}, 8) // the exit's side of a pair, when the forwarder closes it
	s.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &watchedConn{TCPConn: c.(*net.TCPConn), closed: closed}, nil
	}
	go func() { // the exit: an echo
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "tcp", Port: 1, To: to, Address: "127.0.0.1:0"},
		Forward{ID: "rly_b", Network: "tcp", Port: 2, To: to, Address: "127.0.0.1:0"})

	a1, a2 := dial(t, at["rly_a"]), dial(t, at["rly_a"])
	roundTrip(t, a1, "a1")
	roundTrip(t, a2, "a2")
	refused(t, dial(t, at["rly_a"])) // the port holds two pairs
	b1 := dial(t, at["rly_b"])
	roundTrip(t, b1, "b1")
	refused(t, dial(t, at["rly_b"])) // the node holds three

	a1.Close()
	select { // the pair gives its place back before it closes the exit's side
	case <-closed:
	case <-time.After(deadline):
		t.Fatal("the pair of a closed connection did not end")
	}
	roundTrip(t, dial(t, at["rly_b"]), "b2")
}

// One source address holds at most PerSource pairs of a port, and PerSource sessions.
func TestPerSourceCeiling(t *testing.T) {
	echo := tcpEcho(t, "tcp4", "127.0.0.1:0")
	udpExit := udpEcho(t, "udp4", "127.0.0.1:0")
	s := New()
	s.PerSource = 1
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_t", Network: "tcp", Port: 1, To: addrPort(t, echo.Addr()), Address: "127.0.0.1:0"},
		Forward{ID: "rly_u", Network: "udp", Port: 2, To: addrPort(t, udpExit.LocalAddr()), Address: "127.0.0.1:0"})
	roundTrip(t, dial(t, at["rly_t"]), "first")
	refused(t, dial(t, at["rly_t"]))

	client := udpClient(t, at["rly_u"])
	send(t, client, []byte("hi"))
	clientReads(t, client, "hi")
	f := running(t, s, "rly_u")
	sameSource := sessionKey{client: netip.MustParseAddrPort("127.0.0.1:9"), local: netip.MustParseAddr("127.0.0.1")}
	if f.sessionFor(f.udp[0], sameSource, s.now().UnixNano()) != nil {
		t.Fatal("a second session of one source was made")
	}
}

// watchedConn is the exit's side of a pair; its Close says the pair has given its place back (serveConn closes it after).
type watchedConn struct {
	*net.TCPConn
	closed chan<- struct{}
	once   sync.Once
}

func (c *watchedConn) Close() error {
	c.once.Do(func() { c.closed <- struct{}{} })
	return c.TCPConn.Close()
}

// establish runs a client through request, reply, request, the handshake of QUIC and AmneziaWG; the exit is the test.
func establish(t *testing.T, client, exit *net.UDPConn) netip.AddrPort {
	t.Helper()
	send(t, client, []byte("hello"))
	_, from := exitReads(t, exit)
	exitAnswers(t, exit, from, []byte("back"))
	clientReads(t, client, "back")
	send(t, client, []byte("again"))
	exitReads(t, exit) // the forwarder marked the session established before it sent this on
	return from
}

// A full table of a UDP port keeps an established session that exchanged a datagram lately: with nothing else to give way, a
// datagram from a new address is dropped. One quiet for longer than establishedYield gives way.
func TestFullUDPTableKeepsEstablishedSessions(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixNano())
	s := New()
	s.now = func() time.Time { return time.Unix(0, clock.Load()) }
	s.SessionsPerPort = 1
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	client := udpClient(t, at["rly_u"])
	from := establish(t, client, exit)

	f := running(t, s, "rly_u")
	stranger := sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}
	clock.Store(t0.Add(establishedYield / 2).UnixNano())
	if f.sessionFor(f.udp[0], stranger, s.now().UnixNano()) != nil {
		t.Fatal("a full table pushed out a session in use for a new address")
	}
	exitAnswers(t, exit, from, []byte("still here")) // the exit's last datagram, at establishedYield/2
	clientReads(t, client, "still here")

	clock.Store(t0.Add(establishedYield/2 + establishedYield + time.Second).UnixNano())
	got := f.sessionFor(f.udp[0], stranger, s.now().UnixNano())
	if got == nil {
		t.Fatal("a session quiet for longer than establishedYield kept a new client out")
	}
	f.unpin(got, false)
	if left := sessions(f); len(left) != 1 || left[stranger] == nil {
		t.Fatalf("sessions = %v, want only the newcomer", left)
	}
}

// A session that gives way hands its place on the node to the new one: the node's count stays, and no other port can take
// that place in between.
func TestAPlaceGivenWayStaysWithThePort(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	s.SessionsPerPort, s.SessionsPerNode = 1, 2
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"},
		Forward{ID: "rly_b", Network: "udp", Port: 2, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	send(t, udpClient(t, at["rly_a"]), []byte("a"))
	exitReads(t, exit)
	send(t, udpClient(t, at["rly_b"]), []byte("b"))
	exitReads(t, exit)
	b := running(t, s, "rly_b")
	got := b.sessionFor(b.udp[0], sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}, s.now().UnixNano())
	if got == nil {
		t.Fatal("a session nobody answered kept a new client out")
	}
	b.unpin(got, false)
	if n := s.sessions.Load(); n != 2 {
		t.Fatalf("the node counts %d sessions, want 2", n)
	}
}

// A full table gives the place of its oldest session that is not established to a new client: forged sources that are never
// answered cannot keep people out.
func TestFullUDPTableGivesWayToANewClient(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	s.SessionsPerPort = 1
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	send(t, udpClient(t, at["rly_u"]), []byte("forged"))
	exitReads(t, exit)

	f := running(t, s, "rly_u")
	newcomer := sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}
	s2 := f.sessionFor(f.udp[0], newcomer, s.now().UnixNano())
	if s2 == nil {
		t.Fatal("a session nobody answered kept a new client out")
	}
	f.unpin(s2, false) // the write of its datagram is done
	if left := sessions(f); len(left) != 1 || left[newcomer] == nil {
		t.Fatalf("sessions = %v, want only the newcomer", left)
	}
}

// The node's session ceiling is shared by its ports: a port with nothing of its own to give way drops a new client.
func TestNodeSessionCeiling(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	s.SessionsPerNode = 1
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"},
		Forward{ID: "rly_b", Network: "udp", Port: 2, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	send(t, udpClient(t, at["rly_a"]), []byte("first"))
	exitReads(t, exit)
	b := running(t, s, "rly_b")
	newcomer := sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}
	if b.sessionFor(b.udp[0], newcomer, s.now().UnixNano()) != nil {
		t.Fatal("a port made a session past the node's ceiling")
	}
	if n := len(sessions(running(t, s, "rly_a"))); n != 1 {
		t.Fatalf("the other port's session was pushed out: %d left", n)
	}
}

// A session whose exit cannot be dialed gives its places back.
func TestFailedSessionGivesItsPlaceBack(t *testing.T) {
	s := New()
	s.dialUDP = func(netip.AddrPort) (*net.UDPConn, error) { return nil, errors.New("no route") }
	defer s.Close()
	start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: netip.MustParseAddrPort("127.0.0.1:9"), Address: "127.0.0.1:0"})
	f := running(t, s, "rly_u")
	key := sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}
	if f.sessionFor(f.udp[0], key, s.now().UnixNano()) != nil {
		t.Fatal("a session without an exit socket")
	}
	f.mu.Lock()
	pending, sources := f.pending, len(f.sources)
	f.mu.Unlock()
	if n := s.sessions.Load(); n != 0 || pending != 0 || sources != 0 {
		t.Fatalf("places held after a failed dial: node %d, pending %d, sources %d", n, pending, sources)
	}
}

// A session that is not established lives idleUnestablished after its client's last datagram and never past
// unestablishedCeiling; an established one lives idleEstablished without a datagram. The clock is the server's.
func TestUDPSessionsExpire(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixNano())
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	s := New()
	s.now = func() time.Time { return time.Unix(0, clock.Load()) }
	defer s.Close()
	addr := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	established, quiet, talking := udpClient(t, addr["rly_u"]), udpClient(t, addr["rly_u"]), udpClient(t, addr["rly_u"])
	establish(t, established, exit)
	send(t, quiet, []byte("anyone?"))
	exitReads(t, exit)
	send(t, talking, []byte("anyone?"))
	exitReads(t, exit)
	f := running(t, s, "rly_u")
	has := func(c *net.UDPConn) bool {
		for k := range sessions(f) {
			if k.client == addrPort(t, c.LocalAddr()) {
				return true
			}
		}
		return false
	}
	sendAt := func(d time.Duration, c *net.UDPConn) {
		clock.Store(at(d).UnixNano())
		send(t, c, []byte("still here"))
		exitReads(t, exit) // the forwarder took the datagram
	}

	sendAt(25*time.Second, talking)
	f.sweep(at(idleUnestablished + time.Second))
	if !has(established) || has(quiet) || !has(talking) {
		t.Fatalf("after %v: established %v, quiet %v, talking %v", idleUnestablished, has(established), has(quiet), has(talking))
	}
	last := unestablishedCeiling - time.Second
	sendAt(last, talking)
	sendAt(last, established)
	f.sweep(at(unestablishedCeiling + time.Second))
	if !has(established) || has(talking) {
		t.Fatalf("past the ceiling: established %v, talking %v", has(established), has(talking))
	}
	f.sweep(at(last + idleEstablished + time.Second))
	if has(established) {
		t.Fatal("an established session outlived its idle time")
	}
}

// The reply loop of a session that ended must not take a newer session of the same client with it.
func TestAnEndedSessionLeavesTheNextOneAlone(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	s := New()
	s.now = func() time.Time { return t0 }
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	client := udpClient(t, at["rly_u"])
	f := running(t, s, "rly_u")

	send(t, client, []byte("one"))
	exitReads(t, exit)
	var old *udpSession
	for _, s := range sessions(f) {
		old = s
	}
	f.sweep(t0.Add(idleUnestablished + time.Second)) // the first session expires unanswered
	send(t, client, []byte("two"))
	_, from := exitReads(t, exit)
	f.dropSession(old) // what the old session's reply loop does once its socket is closed
	exitAnswers(t, exit, from, []byte("back"))
	clientReads(t, client, "back")
}

// Close with pairs and sessions open returns, and leaves no goroutine of the forwarder behind.
func TestCloseEndsEverything(t *testing.T) {
	tcpExit, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpExit.Close()
	udpExit := udpSocket(t, "udp4", "127.0.0.1:0")
	before := runtime.NumGoroutine()

	s := New()
	at := start(t, s, Forward{ID: "rly_t", Network: "tcp", Port: 1, To: addrPort(t, tcpExit.Addr()), Address: "127.0.0.1:0"},
		Forward{ID: "rly_u", Network: "udp", Port: 2, To: addrPort(t, udpExit.LocalAddr()), Address: "127.0.0.1:0"})
	c := dial(t, at["rly_t"])
	up, err := tcpExit.Accept() // the pair is up once the exit has its side
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	send(t, udpClient(t, at["rly_u"]), []byte("hello"))
	exitReads(t, udpExit)

	s.Close()
	refused(t, c)
	// a goroutine that has called wg.Done is still counted until it returns: wait for the count, a deadline guards the wait
	for end := time.Now().Add(deadline); runtime.NumGoroutine() > before; {
		if time.Now().After(end) {
			t.Fatalf("goroutines: %d before, %d after Close", before, runtime.NumGoroutine())
		}
		runtime.Gosched()
	}
}

// A port that cannot be listened on is logged once, not on every Sync of the agent.
func TestAListenFailureIsLoggedOnce(t *testing.T) {
	taken, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	h := &countingHandler{}
	s := New()
	s.SetLogger(slog.New(h))
	defer s.Close()
	fw := Forward{ID: "rly_a", Network: "tcp", Port: 1, To: netip.MustParseAddrPort("127.0.0.1:9"), Address: taken.Addr().String()}
	for range 3 {
		if errs := s.Sync([]Forward{fw}); errs["rly_a"] == nil {
			t.Fatal("a taken port was listened on")
		}
	}
	if n := h.warnings.Load(); n != 1 {
		t.Fatalf("%d warnings for one persistent failure", n)
	}
}

type countingHandler struct{ warnings atomic.Int32 }

func (h *countingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *countingHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn {
		h.warnings.Add(1)
	}
	return nil
}
func (h *countingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *countingHandler) WithGroup(string) slog.Handler      { return h }

// The node's ceilings follow the agent's memory limit: a quarter of it at most, never below what keeps a relay useful.
func TestCeilingsFollowMemory(t *testing.T) {
	for _, tc := range []struct {
		limit                      int64
		pairs, sessions, perSource int
	}{
		{math.MaxInt64, maxPairsPerNode, maxSessionsPerNode, maxPerSource}, // an eighth of 4096
		{614 << 20, 1228, 4912, 153},                                       // an eighth of the port's 1228 pairs
		{307 << 20, 614, 2456, 76},                                         // a node of 512 MiB
		{64 << 20, minPairs, minSessions, minPerSource},                    // an eighth would be below one person's share
	} {
		if p, s := ceilings(tc.limit); p != tc.pairs || s != tc.sessions {
			t.Errorf("ceilings(%d) = %d, %d; want %d, %d", tc.limit, p, s, tc.pairs, tc.sessions)
		}
		if got := newServer(tc.limit).PerSource; got != tc.perSource {
			t.Errorf("per source with a limit of %d = %d, want %d", tc.limit, got, tc.perSource)
		}
	}
}

func TestBadConfigIsRefused(t *testing.T) {
	s := New()
	defer s.Close()
	errs := s.Sync([]Forward{
		{ID: "bad_net", Network: "icmp", Port: 8443, To: netip.MustParseAddrPort("127.0.0.1:1")},
		{ID: "no_target", Network: "tcp", Port: 8443},
		{ID: "no_port", Network: "tcp", To: netip.MustParseAddrPort("127.0.0.1:1")},
	})
	for _, id := range []string{"bad_net", "no_target", "no_port"} {
		if errs[id] == nil {
			t.Fatalf("%s was accepted: %v", id, errs)
		}
	}
}

// stuckConn is the receiving side of a pair: each Write takes plan[0] bytes and then times out, as a peer that reads slowly
// or not at all; with the plan spent it takes everything.
type stuckConn struct {
	net.Conn
	plan []int
	got  []byte
}

func (c *stuckConn) SetWriteDeadline(time.Time) error { return nil }
func (c *stuckConn) Write(b []byte) (int, error) {
	if len(c.plan) == 0 {
		c.got = append(c.got, b...)
		return len(b), nil
	}
	n := min(c.plan[0], len(b))
	c.plan = c.plan[1:]
	c.got = append(c.got, b[:n]...)
	return n, os.ErrDeadlineExceeded
}

// A write that waited out its deadline goes on, with what is left of it, while the pair is active; one that moved nothing
// while nothing moved either way ends the pair.
func TestBlockedWriteWaitsWhileThePairMoves(t *testing.T) {
	active := &pair{idle: time.Hour}
	active.touch()
	dst := &stuckConn{plan: []int{3, 0}}
	if err := active.write(dst, []byte("hello world")); err != nil || string(dst.got) != "hello world" {
		t.Fatalf("an active pair's write: %q, %v", dst.got, err)
	}
	idle := &pair{idle: time.Hour} // nothing moved since 1970
	if err := idle.write(&stuckConn{plan: []int{0}}, []byte("hello")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("an idle pair's stuck write = %v, want it to end the pair", err)
	}
}

// Should a session of the same client be in the table when the dial of a new one returns, the new socket gives way and the
// place it held goes back.
func TestASessionMadeTwiceKeepsOne(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	defer s.Close()
	start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	f := running(t, s, "rly_u")
	key := sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}
	first := &udpSession{key: key, conn: udpClient(t, exit.LocalAddr().String()), in: f.udp[0], removed: false}
	var spare *net.UDPConn
	s.dialUDP = func(to netip.AddrPort) (*net.UDPConn, error) {
		f.mu.Lock()
		f.sessions[key] = first // the other one wins the race
		f.mu.Unlock()
		c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(to))
		spare = c
		return c, err
	}
	got := f.sessionFor(f.udp[0], key, s.now().UnixNano())
	if got != first {
		t.Fatalf("sessionFor = %p, want the session already in the table %p", got, first)
	}
	f.unpin(got, false)
	if _, err := spare.Write([]byte("x")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("the spare socket is still open: %v", err)
	}
	f.mu.Lock()
	pending, sources := f.pending, len(f.sources)
	delete(f.sessions, key) // the test put it there by hand, without a place
	f.mu.Unlock()
	if n := s.sessions.Load(); n != 0 || pending != 0 || sources != 0 {
		t.Fatalf("places held after the spare gave way: node %d, pending %d, sources %d", n, pending, sources)
	}
}

// A session pushed out for a new client while its datagram is being written keeps its socket until that write is done.
func TestAPushedOutSessionKeepsItsSocketForTheWriteInFlight(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0")
	s := New()
	s.SessionsPerPort = 1
	defer s.Close()
	start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	f := running(t, s, "rly_u")
	old := f.sessionFor(f.udp[0], sessionKey{client: netip.MustParseAddrPort("192.0.2.8:8"), local: netip.MustParseAddr("127.0.0.1")}, s.now().UnixNano())
	newcomer := f.sessionFor(f.udp[0], sessionKey{client: netip.MustParseAddrPort("192.0.2.9:9"), local: netip.MustParseAddr("127.0.0.1")}, s.now().UnixNano())
	if old == nil || newcomer == nil {
		t.Fatalf("sessions: old %v, newcomer %v", old, newcomer)
	}
	f.unpin(newcomer, false)
	if _, err := old.conn.Write([]byte("in flight")); err != nil {
		t.Fatalf("the write of a session pushed out mid-way: %v", err)
	}
	if got, _ := exitReads(t, exit); string(got) != "in flight" {
		t.Fatalf("the exit got %q", got)
	}
	f.unpin(old, false)
	if _, err := old.conn.Write([]byte("late")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("a pushed-out session is still open after its last write: %v", err)
	}
}

// A reply loop pauses longer after each failed read and ends its session after maxReplyFailures of them in a row; a closed
// socket ends it at once.
func TestReplyRetries(t *testing.T) {
	var r replyRetries
	var waits []time.Duration
	for {
		wait, again := r.failed(errors.New("connection refused"))
		if !again {
			break
		}
		waits = append(waits, wait)
	}
	if len(waits) != maxReplyFailures-1 || waits[0] != acceptRetryMin || waits[1] != 2*acceptRetryMin || waits[len(waits)-1] != acceptRetryMax {
		t.Fatalf("pauses = %v", waits)
	}
	var fresh replyRetries
	if _, again := fresh.failed(net.ErrClosed); again {
		t.Fatal("a closed socket was read again")
	}
}

// An exit that does not answer is logged once when it stops answering, not once per connection, whatever the text of each
// failure; it is logged again only after it answered in between, and not more than once per unreachableWarnEvery.
func TestAnUnreachableExitIsLoggedOnce(t *testing.T) {
	echo := tcpEcho(t, "tcp4", "127.0.0.1:0")
	var calls atomic.Int32
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixNano())
	h := &countingHandler{}
	s := New()
	s.now = func() time.Time { return time.Unix(0, clock.Load()) }
	s.SetLogger(slog.New(h))
	s.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch calls.Add(1) {
		case 1, 3, 5, 7:
			return nil, errors.New("connection refused")
		case 2:
			return nil, errors.New("no route to host")
		}
		return (&net.Dialer{}).DialContext(ctx, network, echo.Addr().String())
	}
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_a", Network: "tcp", Port: 1, To: netip.MustParseAddrPort("127.0.0.1:9"), Address: "127.0.0.1:0"})
	for range 3 {
		refused(t, dial(t, at["rly_a"]))
	}
	if n := h.warnings.Load(); n != 1 {
		t.Fatalf("%d warnings for three failed dials", n)
	}
	roundTrip(t, dial(t, at["rly_a"]), "back") // dial 4 answers
	refused(t, dial(t, at["rly_a"]))           // dial 5 fails again within the minute
	if n := h.warnings.Load(); n != 1 {
		t.Fatalf("%d warnings for an exit that answers every other time, want still 1", n)
	}
	clock.Store(t0.Add(unreachableWarnEvery + time.Second).UnixNano())
	roundTrip(t, dial(t, at["rly_a"]), "back") // dial 6
	refused(t, dial(t, at["rly_a"]))           // dial 7
	if n := h.warnings.Load(); n != 2 {
		t.Fatalf("%d warnings after a minute, want 2", n)
	}
	if c := running(t, s, "rly_a").counters(); c.DialFailed != 5 {
		t.Fatalf("counters = %+v, want 5 failed dials", c)
	}
}
