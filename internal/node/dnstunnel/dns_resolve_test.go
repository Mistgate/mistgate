package dnstunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
)

type resolverEgress struct{ tcp atomic.Int32 }

func (e *resolverEgress) TCP(addr string) (net.Conn, error) {
	e.tcp.Add(1)
	return net.Dial("tcp4", addr)
}
func (*resolverEgress) UDP(string) (engine.EgressUDP, error) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &resolverUDP{c}, nil
}
func (*resolverEgress) CheckUDP(string) error { return nil }

type resolverUDP struct{ net.PacketConn }

func (c *resolverUDP) ReadFrom(b []byte) (int, string, error) {
	n, a, err := c.PacketConn.ReadFrom(b)
	if err != nil {
		return n, "", err
	}
	return n, a.String(), nil
}
func (c *resolverUDP) WriteTo(b []byte, addr string) (int, error) {
	a, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return 0, err
	}
	return c.PacketConn.WriteTo(b, a)
}

type testResolver struct {
	addr     string
	udp, tcp atomic.Int32
}

func startResolver(t *testing.T, udpCode, tcpCode int, listenTCP bool) *testResolver {
	t.Helper()
	// the TCP listener needs the UDP socket's port, which another test may hold over TCP: retry on a new port
	var pc net.PacketConn
	var ln net.Listener
	for try := 0; ; try++ {
		var err error
		if pc, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		if !listenTCP {
			break
		}
		if ln, err = net.Listen("tcp4", pc.LocalAddr().String()); err == nil {
			break
		}
		pc.Close()
		if try == 63 {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { pc.Close() })
	s := &testResolver{addr: pc.LocalAddr().String()}
	answer := func(q []byte, code int) []byte {
		if code == 0 {
			return fakeDNSAnswer(q)
		}
		a := append([]byte(nil), q...)
		a[2], a[3] = 0x81, byte(0x80|code)
		return a
	}
	go func() {
		b := make([]byte, 4096)
		for {
			n, a, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			s.udp.Add(1)
			pc.WriteTo(answer(b[:n], udpCode), a)
		}
	}()
	if listenTCP {
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				s.tcp.Add(1)
				go func() {
					defer c.Close()
					var size [2]byte
					if _, err := io.ReadFull(c, size[:]); err != nil {
						return
					}
					q := make([]byte, binary.BigEndian.Uint16(size[:]))
					if _, err := io.ReadFull(c, q); err != nil {
						return
					}
					a := answer(q, tcpCode)
					binary.BigEndian.PutUint16(size[:], uint16(len(a)))
					c.Write(append(size[:], a...))
				}()
			}
		}()
	}
	return s
}

func TestResolveNXDOMAINConfirmation(t *testing.T) {
	tests := []struct {
		name                string
		udp1, tcp1          int
		tcpListen, second   bool
		wantCode            int
		wantTCP, wantSecond int32
	}{
		{"TCP A", 3, 0, true, false, 0, 1, 0},
		{"TCP NXDOMAIN stops", 3, 3, true, true, 3, 1, 0},
		{"TCP SERVFAIL tries next", 3, 2, true, true, 0, 1, 1},
		{"TCP unavailable retains NXDOMAIN", 3, 0, false, false, 3, 1, 0},
		{"UDP A skips TCP", 0, 0, true, false, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := startResolver(t, tt.udp1, tt.tcp1, tt.tcpListen)
			var second *testResolver
			h := newHarness(t)
			h.dns = []string{first.addr}
			if tt.second {
				second = startResolver(t, 0, 0, true)
				h.dns = append(h.dns, second.addr)
			}
			out := &resolverEgress{}
			in := &inbound{e: h.e, out: out}
			in.idx.Store(&index{byKID: map[string]*credState{"test": {}}})
			got, err := in.resolve(context.Background(), "test", dnsQuery("example.com"))
			if err != nil {
				t.Fatal(err)
			}
			if int(got[3]&15) != tt.wantCode {
				t.Fatalf("rcode = %d, want %d", got[3]&15, tt.wantCode)
			}
			if tt.wantCode == 0 && (len(got) < 4 || string(got[len(got)-4:]) != string([]byte{192, 0, 2, 77})) {
				t.Fatalf("missing expected A answer: %x", got)
			}
			if n := out.tcp.Load(); n != tt.wantTCP {
				t.Errorf("TCP dials = %d, want %d", n, tt.wantTCP)
			}
			if first.udp.Load() != 1 {
				t.Errorf("first UDP queries = %d", first.udp.Load())
			}
			if tt.tcpListen && first.tcp.Load() != tt.wantTCP {
				t.Errorf("first TCP connections = %d, want %d", first.tcp.Load(), tt.wantTCP)
			}
			if second != nil && second.udp.Load() != tt.wantSecond {
				t.Errorf("second UDP queries = %d, want %d", second.udp.Load(), tt.wantSecond)
			}
		})
	}
}

// An empty resolver list means the server's own resolver, as for the other engines. It is asked from the node itself,
// not through the egress of the clients, which refuses the loopback address it usually has.
func TestResolveWithoutNodeResolversAsksTheServersOwn(t *testing.T) {
	own := startResolver(t, 0, 0, true)
	h := newHarness(t)
	h.dns = nil
	h.e.hostDNS = func() []string { return []string{own.addr} }
	clients := &fakeEgress{err: errors.New("the clients' egress refuses this address")}
	in := &inbound{e: h.e, out: clients}
	in.idx.Store(&index{byKID: map[string]*credState{"test": {}}})
	got, err := in.resolve(context.Background(), "test", dnsQuery("example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if got[3]&15 != 0 || own.udp.Load() != 1 || len(clients.queried) != 0 {
		t.Fatalf("rcode %d, asked the server's resolver %d times, the clients' egress %v", got[3]&15, own.udp.Load(), clients.queried)
	}
	h.e.hostDNS = func() []string { return nil }
	if s := h.e.hostServers(); len(s) != 1 || s[0] != "127.0.0.1:53" {
		t.Fatalf("without resolv.conf: %v", s)
	}
}
