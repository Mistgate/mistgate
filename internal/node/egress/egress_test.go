package egress

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// TestMain keeps the outgoing UDP sockets on loopback: a test binary that holds a wildcard socket makes Windows ask for a
// firewall rule on each run.
func TestMain(m *testing.M) {
	BindIP4 = net.IPv4(127, 0, 0, 1)
	os.Exit(m.Run())
}

// fakeDNS answers A queries for names in zone, NXDOMAIN for the rest, and counts queries.
func fakeDNS(t *testing.T, zone map[string]string) (addr string, queries *atomic.Int64) {
	t.Helper()
	return fakeDNSDrop(t, zone, false)
}

// fakeDNSDrop is fakeDNS that, with dropFirst, ignores the first query of each (name, type): a lost datagram.
func fakeDNSDrop(t *testing.T, zone map[string]string, dropFirst bool) (addr string, queries *atomic.Int64) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	queries = new(atomic.Int64)
	go func() {
		seen := map[string]bool{}
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var req dnsmessage.Message
			if req.Unpack(buf[:n]) != nil || len(req.Questions) != 1 {
				continue
			}
			q := req.Questions[0]
			queries.Add(1)
			if k := q.Name.String() + q.Type.String(); dropFirst && !seen[k] {
				seen[k] = true
				continue
			}
			resp := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: req.ID, Response: true, Authoritative: true, RecursionAvailable: true},
				Questions: req.Questions,
			}
			if ip, ok := zone[q.Name.String()]; ok && q.Type == dnsmessage.TypeA {
				a := net.ParseIP(ip).To4()
				resp.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte(a)},
				}}
			} else if !ok {
				resp.Header.RCode = dnsmessage.RCodeNameError
			}
			out, _ := resp.Pack()
			pc.WriteTo(out, from)
		}
	}()
	return pc.LocalAddr().String(), queries
}

// One lost UDP datagram must cost about a second, not the whole per-server budget, and a lone resolver must survive it.
func TestLookupViaSurvivesLostDatagram(t *testing.T) {
	dnsAddr, queries := fakeDNSDrop(t, map[string]string{"lossy.example.test.": "127.0.0.1"}, true)
	start := time.Now()
	ips, err := lookupVia([]string{dnsAddr}, "lossy.example.test")
	if err != nil || len(ips) == 0 {
		t.Fatalf("lookup after a lost datagram: %v %v", ips, err)
	}
	if d := time.Since(start); d >= perServerTimeout {
		t.Fatalf("took %v, want a retry well inside %v", d, perServerTimeout)
	}
	if queries.Load() < 3 { // A and AAAA lost, then at least one of them again
		t.Fatalf("queries = %d, the retry never happened", queries.Load())
	}
}

// "No such host" stays final: no retry, no waiting.
func TestLookupViaNXDomainIsFinal(t *testing.T) {
	dnsAddr, queries := fakeDNS(t, nil)
	start := time.Now()
	if _, err := lookupVia([]string{dnsAddr}, "nope.example.test"); err == nil || time.Since(start) > attemptTimeout/2 {
		t.Fatalf("NXDOMAIN: err=%v after %v", err, time.Since(start))
	}
	if n := queries.Load(); n > 2 { // A + AAAA, once
		t.Fatalf("queries = %d, NXDOMAIN was retried", n)
	}
}

func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

func roundTrip(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != msg {
		t.Fatalf("echo: %q %v", got, err)
	}
}

func TestResolvesWithConfiguredServers(t *testing.T) {
	dnsAddr, queries := fakeDNS(t, map[string]string{"app.example.test.": "127.0.0.1"})
	echo := echoServer(t)
	_, port, _ := net.SplitHostPort(echo)

	// The first server is dead (nothing listens), the second answers: order and failover.
	dead, _ := net.ListenPacket("udp", "127.0.0.1:0")
	deadAddr := dead.LocalAddr().String()
	dead.Close()
	e := New(func() []string { return []string{deadAddr, dnsAddr} }, AllowPrivate())

	c, err := e.TCP("app.example.test:" + port)
	if err != nil {
		t.Fatalf("dial by name: %v", err)
	}
	roundTrip(t, c, "hello")
	if queries.Load() == 0 {
		t.Fatal("the configured resolver was never asked")
	}

	// Second dial is served from the cache.
	before := queries.Load()
	c, err = e.TCP("app.example.test:" + port)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, c, "again")
	if queries.Load() != before {
		t.Fatal("cache miss on the second dial")
	}

	live := New(func() []string { return []string{dnsAddr} }, AllowPrivate())
	if _, err := live.TCP("missing.example.test:" + port); err == nil {
		t.Fatal("NXDOMAIN must fail the dial")
	}
}

func TestUDPResolvesPerSessionNotPerDatagram(t *testing.T) {
	dnsAddr, queries := fakeDNS(t, map[string]string{"udp.example.test.": "127.0.0.1"})
	sink, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	_, port, _ := net.SplitHostPort(sink.LocalAddr().String())

	e := New(func() []string { return []string{dnsAddr} }, AllowPrivate())
	addr := "udp.example.test:" + port
	if err := e.CheckUDP(addr); err != nil {
		t.Fatal(err)
	}
	c, err := e.UDP(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 20; i++ {
		if _, err := c.WriteTo([]byte("ping"), addr); err != nil {
			t.Fatal(err)
		}
	}
	buf := make([]byte, 16)
	sink.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, _, err := sink.ReadFrom(buf); err != nil || string(buf[:n]) != "ping" {
		t.Fatalf("sink got %q, %v", buf[:n], err)
	}
	// One lookup for the name (A, plus AAAA): far fewer than one per datagram.
	if q := queries.Load(); q == 0 || q > 4 {
		t.Fatalf("expected a handful of DNS queries for 20 datagrams, got %d", q)
	}
}

func TestBlocksNonPublicDestinations(t *testing.T) {
	dnsAddr, _ := fakeDNS(t, map[string]string{"sneaky.example.test.": "127.0.0.1", "meta.example.test.": "169.254.169.254"})
	echo := echoServer(t)
	_, port, _ := net.SplitHostPort(echo)
	e := New(func() []string { return []string{dnsAddr} })

	for _, addr := range []string{
		echo,                          // literal loopback
		"sneaky.example.test:" + port, // name that resolves to loopback
		"meta.example.test:80",        // link-local / cloud metadata
		"10.1.2.3:80", "192.168.0.1:80", "100.64.0.1:80", "[::1]:80", "[fe80::1]:80", "[fd00::1]:80", "0.0.0.0:80",
		"224.0.0.1:80", "[::ffff:127.0.0.1]:80",
	} {
		if _, err := e.TCP(addr); !errors.Is(err, ErrBlocked) {
			t.Errorf("TCP %s: want ErrBlocked, got %v", addr, err)
		}
		if err := e.CheckUDP(addr); !errors.Is(err, ErrBlocked) {
			t.Errorf("CheckUDP %s: want ErrBlocked, got %v", addr, err)
		}
	}
}

func TestVetAllowsPublic(t *testing.T) {
	for _, s := range []string{"8.8.8.8", "77.88.8.8", "2001:4860:4860::8888", "1.1.1.1"} {
		if vet(net.ParseIP(s)) == nil {
			t.Errorf("%s must be allowed", s)
		}
	}
}

func TestLookupIPv4(t *testing.T) {
	dnsAddr, _ := fakeDNS(t, map[string]string{"exit.example.test.": "192.0.2.7"})
	if a, err := LookupIPv4([]string{dnsAddr}, "exit.example.test"); err != nil || a.String() != "192.0.2.7" {
		t.Fatalf("by name: %v %v", a, err)
	}
	if a, err := LookupIPv4(nil, "203.0.113.9"); err != nil || a.String() != "203.0.113.9" {
		t.Fatalf("literal: %v %v", a, err)
	}
	if _, err := LookupIPv4(nil, "2001:db8::1"); err == nil {
		t.Fatal("an IPv6 literal is not an A record")
	}
	if _, err := LookupIPv4([]string{dnsAddr}, "nope.example.test"); err == nil {
		t.Fatal("NXDOMAIN must be an error")
	}
}

func fakeDualDNS(t *testing.T, udpIP, tcpIP string, tcpEnabled bool) (string, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	return fakeDualDNSAt(t, "127.0.0.1:0", udpIP, tcpIP, tcpEnabled)
}

func fakeDualDNSAt(t *testing.T, at, udpIP, tcpIP string, tcpEnabled bool) (string, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	// With TCP: bind TCP first, then UDP on the same port, retrying while the port is taken.
	var pc net.PacketConn
	var ln net.Listener
	var err error
	for i := 0; i < 64; i++ {
		if !tcpEnabled {
			pc, err = net.ListenPacket("udp", at)
			break
		}
		if ln, err = net.Listen("tcp", at); err != nil {
			continue
		}
		if pc, err = net.ListenPacket("udp", ln.Addr().String()); err == nil {
			break
		}
		ln.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	addr := pc.LocalAddr().String()
	var accepts, queries atomic.Int64
	answer := func(b []byte, ip string) []byte {
		var req dnsmessage.Message
		if req.Unpack(b) != nil || len(req.Questions) != 1 {
			return nil
		}
		q := req.Questions[0]
		resp := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, RecursionAvailable: true}, Questions: req.Questions}
		if ip == "" {
			resp.Header.RCode = dnsmessage.RCodeNameError
		} else if q.Type == dnsmessage.TypeA {
			resp.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.AResource{A: [4]byte(net.ParseIP(ip).To4())}}}
		}
		b, _ = resp.Pack()
		return b
	}
	go func() {
		b := make([]byte, 4096)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			queries.Add(1)
			if r := answer(b[:n], udpIP); r != nil {
				pc.WriteTo(r, from)
			}
		}
	}()
	if tcpEnabled {
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				accepts.Add(1)
				go func() {
					defer c.Close()
					c.SetDeadline(time.Now().Add(time.Second))
					var h [2]byte
					if _, err := io.ReadFull(c, h[:]); err != nil {
						return
					}
					b := make([]byte, binary.BigEndian.Uint16(h[:]))
					if _, err := io.ReadFull(c, b); err != nil {
						return
					}
					r := answer(b, tcpIP)
					binary.BigEndian.PutUint16(h[:], uint16(len(r)))
					c.Write(append(h[:], r...))
				}()
			}
		}()
	}
	return addr, &accepts, &queries
}

func TestLookupViaTCPConfirmation(t *testing.T) {
	t.Run("TCP corrects NXDOMAIN", func(t *testing.T) {
		addr, accepts, _ := fakeDualDNS(t, "", "192.0.2.7", true)
		ips, err := lookupVia([]string{addr}, "example.test")
		if err != nil || len(ips) != 1 || !ips[0].IP.Equal(net.ParseIP("192.0.2.7")) || accepts.Load() == 0 {
			t.Fatalf("got %v, %v; TCP accepts %d", ips, err, accepts.Load())
		}
	})
	t.Run("confirmed NXDOMAIN is final", func(t *testing.T) {
		addr, accepts, _ := fakeDualDNS(t, "", "", true)
		next, _, queries := fakeDualDNS(t, "192.0.2.8", "", true)
		_, err := lookupVia([]string{addr, next}, "example.test")
		if !isNotFound(err) || accepts.Load() == 0 || queries.Load() != 0 {
			t.Fatalf("error %v, TCP accepts %d, next queries %d", err, accepts.Load(), queries.Load())
		}
	})
	t.Run("failed TCP tries next", func(t *testing.T) {
		addr, _, _ := fakeDualDNS(t, "", "", false)
		next, _, queries := fakeDualDNS(t, "192.0.2.8", "", true)
		ips, err := lookupVia([]string{addr, next}, "example.test")
		if err != nil || len(ips) != 1 || !ips[0].IP.Equal(net.ParseIP("192.0.2.8")) || queries.Load() == 0 {
			t.Fatalf("got %v, %v; next queries %d", ips, err, queries.Load())
		}
	})
	t.Run("UDP success avoids TCP", func(t *testing.T) {
		addr, accepts, _ := fakeDualDNS(t, "192.0.2.9", "", true)
		ips, err := lookupVia([]string{addr}, "example.test")
		if err != nil || len(ips) != 1 || accepts.Load() != 0 {
			t.Fatalf("got %v, %v; TCP accepts %d", ips, err, accepts.Load())
		}
	})
}

// The host's DNS says "no such name": the public servers are asked over the family the server has a route for.
func TestNotFoundAsksPublicServers(t *testing.T) {
	for _, s := range publicDNS {
		a4, err4 := netip.ParseAddrPort(s[0])
		a6, err6 := netip.ParseAddrPort(s[1])
		if err4 != nil || err6 != nil || !a4.Addr().Is4() || !a6.Addr().Is6() || a4.Port() != 53 || a6.Port() != 53 {
			t.Errorf("%v: %v, %v", s, err4, err6)
		}
	}
	if !routed("127.0.0.1:53") || routed("127.0.0.1") { // an address without a port cannot be dialed
		t.Error("routed does not say what the dial says")
	}
	host, _, _ := fakeDualDNS(t, "", "", true)
	first4, asksFirst4, _ := fakeDualDNS(t, "", "", true) // does not know the name
	first6, asksFirst6, _ := fakeDualDNS(t, "", "", true)
	second4, asksSecond4, _ := fakeDualDNS(t, "", "192.0.2.4", true)
	second6, asksSecond6, _ := fakeDualDNS(t, "", "192.0.2.6", true)

	oldDNS, oldRouted, oldHost, oldDefault := publicDNS, routed, hostDNS, net.DefaultResolver
	t.Cleanup(func() { publicDNS, routed, hostDNS, net.DefaultResolver = oldDNS, oldRouted, oldHost, oldDefault })
	publicDNS, hostDNS = [][2]string{{first4, first6}, {second4, second6}}, host
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, host)
	}}
	for _, c := range []struct {
		name   string
		routes []string
		want   string
		asked  [4]bool // first4, first6, second4, second6
	}{
		{"IPv4", []string{first4, second4}, "192.0.2.4", [4]bool{true, false, true, false}},
		{"no IPv4", nil, "192.0.2.6", [4]bool{false, true, false, true}},
		{"IPv4 to the second only", []string{second4}, "192.0.2.4", [4]bool{false, true, true, false}},
	} {
		routed = func(addr string) bool { return slices.Contains(c.routes, addr) }
		var asked [4]bool
		v4, _, err := (&resolver{cache: map[string]cacheEntry{}}).lookup("example.test", "")
		for i, n := range []*atomic.Int64{asksFirst4, asksFirst6, asksSecond4, asksSecond6} {
			asked[i] = n.Swap(0) > 0
		}
		if err != nil || v4.String() != c.want || asked != c.asked {
			t.Errorf("%s: %v, %v; asked %v", c.name, v4, err, asked)
		}
	}
}

// The same over a real IPv6 connection. CI checks that this one is not skipped there.
func TestPublicServersOverIPv6(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("this machine has no IPv6: %v", err)
	}
	ln.Close()
	server, accepts, _ := fakeDualDNSAt(t, "[::1]:0", "", "192.0.2.6", true)
	old := publicDNS
	t.Cleanup(func() { publicDNS = old })
	publicDNS = [][2]string{{"no route", server}}
	ips := lookupPublic("example.test")
	if len(ips) != 1 || ips[0].String() != "192.0.2.6" || accepts.Load() == 0 {
		t.Fatalf("%s: got %v; TCP accepts %d", server, ips, accepts.Load())
	}
}

// Addresses that look public and lead inside: the IPv4 inside NAT64 and 6to4 is judged, not the range, so a node with
// no IPv4 of its own still reaches ordinary sites through its NAT64.
func TestVetEmbeddedAndReserved(t *testing.T) {
	for _, s := range []string{
		"64:ff9b::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b::a00:1", "64:ff9b::", "64:ff9b::6440:1", "64:ff9b::a83f:8110",
		"64:ff9b:1::a00:1", "64:ff9b:1:a00:1:0:808:808", "64:ff9b:1::808:808", "2002:a9fe:a9fe::1", "2002:a00:1::808:808", "2001:0:808:808::1",
		"0.1.2.3", "64:ff9b::1:203", "240.0.0.1", "250.1.2.3", "168.63.129.16",
	} {
		if vet(net.ParseIP(s)) != nil {
			t.Errorf("%s must be refused", s)
		}
	}
	for _, s := range []string{
		"64:ff9b::808:808", "2002:808:808::1", "2001:4860:4860::8888", "2001:1::1", "168.63.129.17",
	} {
		if vet(net.ParseIP(s)) == nil {
			t.Errorf("%s must be allowed", s)
		}
	}
}
