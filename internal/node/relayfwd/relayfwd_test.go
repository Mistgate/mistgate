package relayfwd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sync"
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
		t.Fatalf("a connection over the ceiling was not closed: %d, %v", n, err)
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

// A pair over the ceiling of its port, or of the node (shared by the ports), is closed at once; a place given back takes the
// next one. The ceilings count pairs, not sockets.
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

// A full table of a UDP port drops a datagram from a new address; it never pushes out a session that is in use.
func TestFullUDPTableKeepsItsSessions(t *testing.T) {
	echo := udpEcho(t, "udp4", "127.0.0.1:0")
	s := New()
	s.SessionsPerPort = 1
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, echo.LocalAddr()), Address: "127.0.0.1:0"})
	conn, err := net.Dial("udp", at["rly_u"])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	roundTrip(t, conn, "first")

	f := running(t, s, "rly_u")
	stranger := sessionKey{client: netip.MustParseAddrPort("127.0.0.1:9"), local: netip.MustParseAddr("127.0.0.1")}
	if got := f.session(f.udp[0], stranger); got != nil {
		t.Fatal("a full table made a session for a new address")
	}
	roundTrip(t, conn, "still here")
	if n := len(sessions(f)); n != 1 {
		t.Fatalf("sessions = %d, want the one in use", n)
	}
}

// A session the exit never answered ends idleUnanswered after it was made; an answered one lives on until it is idle for
// idleAnswered. The clock is the server's, so the test moves it.
func TestUDPSessionsExpire(t *testing.T) {
	exit := udpSocket(t, "udp4", "127.0.0.1:0") // the test answers for the exit
	t0 := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	s := New()
	s.now = func() time.Time { return t0 }
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, exit.LocalAddr()), Address: "127.0.0.1:0"})
	answered, unanswered := udpClient(t, at["rly_u"]), udpClient(t, at["rly_u"])

	send(t, answered, "hello")
	from := exitReads(t, exit, "hello")
	if _, err := exit.WriteToUDPAddrPort([]byte("back"), from); err != nil {
		t.Fatal(err)
	}
	clientReads(t, answered, "back")
	send(t, unanswered, "anyone?")
	exitReads(t, exit, "anyone?")

	f := running(t, s, "rly_u")
	if n := len(sessions(f)); n != 2 {
		t.Fatalf("sessions = %d, want 2", n)
	}
	f.sweep(t0.Add(idleUnanswered + time.Second))
	left := sessions(f)
	if len(left) != 1 {
		t.Fatalf("after the short limit: %d sessions, want the answered one", len(left))
	}
	for k := range left {
		if k.client != addrPort(t, answered.LocalAddr()) {
			t.Fatalf("the session left is %v, want the answered client", k.client)
		}
	}
	f.sweep(t0.Add(idleAnswered + time.Second))
	if n := len(sessions(f)); n != 0 {
		t.Fatalf("after the long limit: %d sessions", n)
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

	send(t, client, "one")
	exitReads(t, exit, "one")
	var old *udpSession
	for _, s := range sessions(f) {
		old = s
	}
	f.sweep(t0.Add(idleUnanswered + time.Second)) // the first session expires unanswered
	send(t, client, "two")
	from := exitReads(t, exit, "two")
	f.dropSession(old) // what the old session's reply loop does once its socket is closed
	if _, err := exit.WriteToUDPAddrPort([]byte("back"), from); err != nil {
		t.Fatal(err)
	}
	clientReads(t, client, "back")
}

// A listener on every address answers from the address the client sent to: an entry may hold several of one family, and a
// client drops a reply from another one.
func TestUDPRepliesFromTheAddressItWasSentTo(t *testing.T) {
	echo := udpEcho(t, "udp4", "127.0.0.1:0")
	s := New()
	defer s.Close()
	at := start(t, s, Forward{ID: "rly_u", Network: "udp", Port: 1, To: addrPort(t, echo.LocalAddr()), Address: "0.0.0.0:0"})
	to := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), addrPort(t, mustAddr(t, at["rly_u"])).Port())
	client := udpSocket(t, "udp4", "127.0.0.1:0")
	if _, err := client.WriteToUDPAddrPort([]byte("ping"), to); err != nil {
		t.Fatal(err)
	}
	_ = client.SetDeadline(time.Now().Add(deadline))
	buf := make([]byte, 64)
	n, from, err := client.ReadFromUDPAddrPort(buf)
	if err != nil || string(buf[:n]) != "ping" || from != to {
		t.Fatalf("reply %q from %v, %v; want ping from %v", buf[:n], from, err, to)
	}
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
	client := udpClient(t, at["rly_u"])
	send(t, client, "hello")
	exitReads(t, udpExit, "hello")

	s.Close()
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("goroutines: %d before, %d after Close", before, after)
	}
	refused(t, c)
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

func send(t *testing.T, c *net.UDPConn, text string) {
	t.Helper()
	if _, err := c.Write([]byte(text)); err != nil {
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

// exitReads is the exit taking one datagram; it returns the forwarder's socket it came from.
func exitReads(t *testing.T, exit *net.UDPConn, want string) netip.AddrPort {
	t.Helper()
	_ = exit.SetReadDeadline(time.Now().Add(deadline))
	buf := make([]byte, 64)
	n, from, err := exit.ReadFromUDPAddrPort(buf)
	if err != nil || string(buf[:n]) != want {
		t.Fatalf("the exit read %q, %v; want %q", buf[:n], err, want)
	}
	return from
}
