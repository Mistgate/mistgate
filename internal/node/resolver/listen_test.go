package resolver

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"
)

// The ports of the sockets under test: free ones of this machine (listenTestPort).
var listenPort, listenBlockPort uint16

func testPorts() [2]uint16 { return [2]uint16{listenPort, listenBlockPort} }

func listen(r *Resolver, tunnels ...string) error {
	var ps []netip.Prefix
	for _, t := range tunnels {
		ps = append(ps, netip.MustParsePrefix(t))
	}
	_, err := r.Listen(ps, testPorts())
	return err
}

func listenTestPort(t *testing.T) {
	t.Helper()
	old, oldBlock := listenPort, listenBlockPort
	listenPort = freePort(t)
	for listenBlockPort = freePort(t); listenBlockPort == listenPort; {
		listenBlockPort = freePort(t)
	}
	t.Cleanup(func() { listenPort, listenBlockPort = old, oldBlock })
}

// freePort is a port that is free for TCP and UDP on 127.0.0.1.
func freePort(t *testing.T) uint16 {
	t.Helper()
	for i := 0; ; i++ { // Windows reserves port ranges for one protocol and not for the other
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		u, err := net.ListenPacket("udp4", l.Addr().String())
		l.Close()
		if err == nil {
			u.Close()
			return uint16(l.Addr().(*net.TCPAddr).Port)
		}
		if i == 64 {
			t.Fatal(err)
		}
	}
}

// takeSlot returns when the server answered on c, so that c holds its place in the caps before the next dial.
func takeSlot(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write(frame(query(1))); err != nil {
		t.Fatal(err)
	}
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, make([]byte, binary.BigEndian.Uint16(hdr[:]))); err != nil {
		t.Fatal(err)
	}
}

// onBothPorts are the addresses of the two ports of a, without blocking and with it.
func onBothPorts(a netip.Addr) [2]string {
	return [2]string{netip.AddrPortFrom(a, listenPort).String(), netip.AddrPortFrom(a, listenBlockPort).String()}
}
func TestListenAnswersAndIsIdempotent(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	first := r.ls[netip.MustParsePrefix("127.0.0.1/8")]
	if err := listen(r, "127.0.0.1/8", "127.0.0.1/8"); err != nil || r.ls[netip.MustParsePrefix("127.0.0.1/8")] != first {
		t.Fatalf("idempotence: %v", err)
	}
	addrs := onBothPorts(a)
	for _, addr := range addrs {
		for _, network := range []string{"udp", "tcp"} {
			q := new(dns.Msg)
			q.SetQuestion("example.com.", dns.TypeA)
			ans, _, err := (&dns.Client{Net: network, Timeout: time.Second}).Exchange(q, addr)
			if err != nil || ans.Id != q.Id {
				t.Fatalf("%s %s: %v", network, addr, err)
			}
		}
	}
	if err := listen(r); err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		c, err := net.DialTimeout("tcp4", addr, time.Second)
		if err == nil {
			c.Close()
			t.Fatal("listener still open")
		}
		q := new(dns.Msg)
		q.SetQuestion("example.com.", dns.TypeA)
		if _, _, err := (&dns.Client{Net: "udp", Timeout: 300 * time.Millisecond}).Exchange(q, addr); err == nil {
			t.Fatal("UDP listener still answers")
		}
	}
}

func TestListenBlocksAtTheSecondPortOnly(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	r.SetBlocklist(blocklist(t, "example.com"))
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	for i, addr := range onBothPorts(netip.MustParseAddr("127.0.0.1")) {
		for _, network := range []string{"udp", "tcp"} {
			q := new(dns.Msg)
			q.SetQuestion("example.com.", dns.TypeA)
			ans, _, err := (&dns.Client{Net: network, Timeout: 5 * time.Second}).Exchange(q, addr)
			if err != nil {
				t.Fatalf("%s %s: %v", network, addr, err)
			}
			b, err := ans.Pack()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := isBlocked(t, b), i == 1; got != want {
				t.Errorf("%s %s: blocked %v, want %v", network, addr, got, want)
			}
		}
	}
}

// One taken socket of the four leaves none of the tunnel's address open, and the error names it.
func TestListenOpensAllOfATunnelOrNothing(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	defer r.Listen(nil, testPorts())
	addrs := onBothPorts(netip.MustParseAddr("127.0.0.1"))
	for i, addr := range addrs {
		for _, network := range []string{"udp4", "tcp4"} {
			var busy io.Closer
			var err error
			if network == "udp4" {
				busy, err = net.ListenPacket(network, addr)
			} else {
				busy, err = net.Listen(network, addr)
			}
			if err != nil {
				t.Fatal(err)
			}
			served, err := r.Listen([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/8")}, testPorts())
			if len(served) != 0 || err == nil || !strings.Contains(err.Error(), addr) {
				t.Fatalf("%s %s taken: served %v, err %v", network, addr, served, err)
			}
			other := addrs[1-i]
			u, err := net.ListenPacket("udp4", other)
			if err != nil {
				t.Fatalf("%s %s taken: a UDP socket was left behind: %v", network, addr, err)
			}
			u.Close()
			l, err := net.Listen("tcp4", other)
			if err != nil {
				t.Fatalf("%s %s taken: a TCP socket was left behind: %v", network, addr, err)
			}
			l.Close()
			busy.Close()
		}
	}
}
func TestListenRetriesFailedAddress(t *testing.T) {
	listenTestPort(t)
	a := netip.MustParseAddr("127.0.0.1")
	addr := netip.AddrPortFrom(a, listenPort).String()
	c, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err == nil {
		t.Fatal("expected bind error")
	}
	c.Close()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	r.Listen(nil, testPorts())
}
func TestListenTCPPerClientCap(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addrs := onBothPorts(a) // the cap is the tunnel's: the two ports share it
	var cs []net.Conn
	defer func() {
		for _, c := range cs {
			c.Close()
		}
	}()
	for i := 0; i < listenConnsPerClient+1; i++ {
		c, err := net.Dial("tcp4", addrs[i%2])
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
		if i < listenConnsPerClient {
			takeSlot(t, c)
		}
	}
	c := cs[len(cs)-1]
	c.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := c.Read(b[:]); err == nil {
		t.Fatal("extra connection remained open")
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("extra connection was not closed")
	}
}

func TestServePipeStuckWriterIsClosed(t *testing.T) {
	r := testResolver()
	r.idle = 200 * time.Millisecond
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() { r.servePipe(server, "client", false); close(done) }()
	defer client.Close()
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	raw, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	packet := frame(raw)
	go func() {
		for i := 0; i < 20; i++ {
			if _, err := client.Write(packet); err != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("blocked writer did not close")
	}
}

func TestListenLimitsPerSourceIP(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addr := netip.AddrPortFrom(a, listenPort).String()
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	var wg sync.WaitGroup
	var refused atomic.Int32
	for i := 0; i < 400; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := &dns.Client{Net: "udp", Timeout: 3 * time.Second}
			ans, _, err := c.Exchange(q.Copy(), addr)
			if err == nil && ans.Rcode == dns.RcodeRefused {
				refused.Add(1)
			}
		}()
	}
	wg.Wait()
	if refused.Load() == 0 {
		t.Fatal("no source IP rate limit")
	}
}

func TestListenTruncatesUDPToClientSize(t *testing.T) {
	listenTestPort(t)
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{Listener: upstream, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(q)
		for i := 0; i < 60; i++ {
			m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(198, 51, 100, 7)})
		}
		_ = w.WriteMsg(m)
	})}
	go srv.ActivateAndServe()
	defer srv.Shutdown()
	r := New(func() []string { return []string{upstream.Addr().String()} }, func() bool { return true }, nil, nil)
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addr := netip.AddrPortFrom(a, listenPort).String()
	for _, tc := range []struct {
		network   string
		edns      uint16
		max       int
		truncated bool
	}{{"udp", 0, 512, true}, {"udp", 1232, 1232, false}, {"tcp", 0, 65535, false}} {
		q := new(dns.Msg)
		q.SetQuestion("large.example.", dns.TypeA)
		if tc.edns > 0 {
			q.SetEdns0(tc.edns, false)
		}
		ans, _, err := (&dns.Client{Net: tc.network, Timeout: 3 * time.Second}).Exchange(q, addr)
		if err != nil {
			t.Fatal(err)
		}
		ans.Compress = true
		packed, err := ans.Pack()
		if err != nil {
			t.Fatal(err)
		}
		if len(packed) > tc.max || ans.Truncated != tc.truncated || (tc.network == "tcp" && len(ans.Answer) != 60) {
			t.Fatalf("%s edns=%d: size=%d truncated=%v answers=%d", tc.network, tc.edns, len(packed), ans.Truncated, len(ans.Answer))
		}
	}
}

func TestListenTCPPipelining(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	c, err := net.Dial("tcp4", netip.AddrPortFrom(a, listenPort).String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	var frames []byte
	for i := 0; i < 3; i++ {
		q := new(dns.Msg)
		q.SetQuestion("example.com.", dns.TypeA)
		q.Id = uint16(i + 1)
		raw, err := q.Pack()
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame(raw)...)
	}
	if _, err := c.Write(frames); err != nil {
		t.Fatal(err)
	}
	seen := map[uint16]bool{}
	for i := 0; i < 3; i++ {
		var hdr [2]byte
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, binary.BigEndian.Uint16(hdr[:]))
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		var ans dns.Msg
		if err := ans.Unpack(b); err != nil {
			t.Fatal(err)
		}
		seen[ans.Id] = true
	}
	if len(seen) != 3 || !seen[1] || !seen[2] || !seen[3] {
		t.Fatal(seen)
	}
}

// A source outside the tunnel's client subnet gets nothing, whatever the firewall lets through (over sockets:
// hostctl.TestLabTunnelDNS).
func TestAnswersItsClientsAndTheNode(t *testing.T) {
	subnet := netip.MustParsePrefix("10.66.4.0/22")
	for src, want := range map[string]bool{"10.66.4.5": true, "10.66.7.255": true, "10.66.4.1": true, "127.0.0.1": true,
		"10.66.8.5": false, "10.66.3.255": false, "192.0.2.2": false, "172.17.0.2": false} {
		if answers(subnet, netip.MustParseAddr(src)) != want {
			t.Errorf("%s: want %v", src, want)
		}
	}
}

func TestListenSaysWhatItServes(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	defer r.Listen(nil, testPorts())
	busy, err := net.ListenPacket("udp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), listenPort).String())
	if err != nil {
		t.Skip("no second loopback address")
	}
	defer busy.Close()
	want := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8"), netip.MustParsePrefix("127.0.0.2/8"), netip.MustParsePrefix("::1/128"), {}}
	for i := 0; i < 2; i++ { // opened now, then kept
		served, err := r.Listen(want, testPorts())
		if err == nil || len(served) != 1 || served[0] != netip.MustParseAddr("127.0.0.1") {
			t.Fatalf("served %v, err %v", served, err)
		}
	}
}

func TestPipeCutsOffAnOversizedFrame(t *testing.T) {
	r := testResolver()
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() { r.servePipe(server, "client", false); close(done) }()
	client.Write([]byte{pipeQueryBytes >> 8, pipeQueryBytes&0xff + 1})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the frame")
	}
}

// A passing error on a socket is waited out; closing the listener ends its two readers.
func TestListenOutlivesAPassingErrorAndStopsOnClose(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	l := r.ls[netip.MustParsePrefix("127.0.0.1/8")]
	deadline := func(at time.Time) {
		for i := range l.udp {
			l.udp[i].SetReadDeadline(at)
			l.tcp[i].(*net.TCPListener).SetDeadline(at)
		}
	}
	deadline(time.Now())
	time.Sleep(100 * time.Millisecond)
	deadline(time.Time{})
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	for _, addr := range onBothPorts(netip.MustParseAddr("127.0.0.1")) {
		for _, network := range []string{"udp", "tcp"} {
			c := &dns.Client{Net: network, Timeout: time.Second}
			if _, _, err := c.Exchange(q, addr); err != nil {
				t.Fatalf("%s %s after a passing error: %v", network, addr, err)
			}
		}
	}
	if err := listen(r); err != nil {
		t.Fatal(err)
	}
	stacks := make([]byte, 1<<20)
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s := string(stacks[:runtime.Stack(stacks, true)])
		if !strings.Contains(s, "(*Resolver).serveUDP(") && !strings.Contains(s, "(*Resolver).serveTCP(") {
			return
		}
		if time.Now().After(end) {
			t.Fatal("a reader of a closed socket still runs")
		}
	}
}

// Every finished query and connection frees its place: more of them than the caps, one after another, are all answered.
func TestListenFreesItsSlots(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), listenPort).String()
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	for _, tc := range []struct {
		network string
		n       int
	}{{"udp", listenQueries + 1}, {"tcp", listenConns + 1}} {
		c := &dns.Client{Net: tc.network, Timeout: time.Second}
		for i := 0; i < tc.n; i++ {
			if _, _, err := c.Exchange(q, addr); err != nil {
				t.Fatalf("%s number %d: %v", tc.network, i+1, err)
			}
		}
	}
}

// The UDP queue is one for the two ports of a tunnel address: a query waiting at one leaves no place at the other.
func TestListenUDPQueueIsSharedByThePorts(t *testing.T) {
	listenTestPort(t)
	old := listenQueries
	listenQueries = 1
	t.Cleanup(func() { listenQueries = old })
	asked, held := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	defer release()
	r := testResolver()
	r.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(context.Context, string, string) (net.Conn, error) {
		select {
		case asked <- struct{}{}:
		default:
		}
		<-held // whatever the deadline: the query keeps its place until the test lets it go
		return nil, net.ErrClosed
	}})
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addrs := onBothPorts(netip.MustParseAddr("127.0.0.1"))
	first, err := net.Dial("udp4", addrs[0])
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := first.Write(query(1)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the first query did not reach the upstream")
	}
	local := new(dns.Msg)
	local.SetQuestion("example.com.", dns.TypeANY) // answered by the core itself, at once
	c := &dns.Client{Net: "udp", Timeout: 300 * time.Millisecond}
	if _, _, err := c.Exchange(local, addrs[1]); err == nil {
		t.Fatal("the second port has a queue of its own")
	}
	release()
	for end := time.Now().Add(10 * time.Second); ; {
		if _, _, err := c.Exchange(local, addrs[1]); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the place was not freed")
		}
	}
}

func TestListenTCPTotalCap(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	addrs := onBothPorts(netip.MustParseAddr("127.0.0.1")) // the cap is the tunnel's: the two ports share it
	var cs []net.Conn
	defer func() {
		for _, c := range cs {
			c.Close()
		}
	}()
	dial := func(i int) net.Conn { // connection i comes from its own address after every listenConnsPerClient
		d := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, byte(2+i/listenConnsPerClient))}}
		c, err := d.Dial("tcp4", addrs[i%2])
		if err != nil {
			t.Skip("no more loopback addresses: ", err)
		}
		cs = append(cs, c)
		return c
	}
	for i := 0; i < listenConns; i++ {
		takeSlot(t, dial(i))
	}
	closed := func(c net.Conn) bool {
		c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, err := c.Read(make([]byte, 1))
		e, ok := err.(net.Error)
		return !ok || !e.Timeout()
	}
	if !closed(dial(listenConns)) {
		t.Error("a connection over the total cap stayed open")
	}
	if closed(cs[listenConns-1]) {
		t.Error("a connection within the total cap was closed")
	}
}

// A TCP port that is taken leaves no UDP socket behind, so the next call can open both.
func TestListenClosesUDPWhenTCPFails(t *testing.T) {
	listenTestPort(t)
	busy, err := net.Listen("tcp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), listenPort).String())
	if err != nil {
		t.Fatal(err)
	}
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err == nil {
		t.Fatal("expected a bind error")
	}
	busy.Close()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	r.Listen(nil, testPorts())
}

func TestPipeAnswersTheLongestFrame(t *testing.T) {
	r := testResolver()
	client, server := net.Pipe()
	defer client.Close()
	go r.servePipe(server, "client", false)
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	q.SetEdns0(4096, false)
	pad := &dns.EDNS0_PADDING{}
	q.IsEdns0().Option = []dns.EDNS0{pad}
	pad.Padding = make([]byte, pipeQueryBytes-q.Len())
	raw, err := q.Pack()
	if err != nil || len(raw) != pipeQueryBytes {
		t.Fatalf("query of %d bytes: %v", len(raw), err)
	}
	client.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := client.Write(frame(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, make([]byte, 2)); err != nil {
		t.Fatal("no answer: ", err)
	}
}

// An answer that could not be written whole leaves the stream unreadable: the connection goes, even while queries come.
func TestPipeClosesAfterATornAnswer(t *testing.T) {
	r := testResolver()
	r.idle = 400 * time.Millisecond
	client, server := net.Pipe()
	defer client.Close()
	go r.servePipe(server, "client", false)
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	raw, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write(frame(raw)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ { // three idle times of queries, so that only the write can end the connection
		time.Sleep(r.idle / 4)
		if _, err := client.Write(frame(raw)); err != nil {
			return
		}
	}
	t.Fatal("still open after a torn answer")
}

// The sockets of a resolver that was just switched off answer nothing until the agent closes them.
func TestListenerAnswersNothingWhenOff(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	var on atomic.Bool
	on.Store(true)
	r.on = on.Load
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	on.Store(false)
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), listenPort).String()
	for _, network := range []string{"udp", "tcp"} {
		if m, _, err := (&dns.Client{Net: network, Timeout: 300 * time.Millisecond}).Exchange(q, addr); err == nil {
			t.Errorf("%s: %v", network, m)
		}
	}
}

// After a restart the ports are free until the next Listen, the cache is empty and the counters go on.
func TestRestart(t *testing.T) {
	listenTestPort(t)
	h, _ := switched(newFakeNet(), "192.0.2.1")
	u := flowUDP(t, h.Wrap(new(fakeEgress)), magicAddr)
	u(ask("a.example."))
	u(ask("a.example.")) // from the cache
	if err := listen(h, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer h.Listen(nil, testPorts())
	h.Restart()
	for _, addr := range onBothPorts(netip.MustParseAddr("127.0.0.1")) {
		c, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatalf("%s is still taken: %v", addr, err)
		}
		c.Close()
	}
	if err := listen(h, "127.0.0.1/8"); err != nil || len(h.ls) != 1 {
		t.Fatalf("%d tunnels served again: %v", len(h.ls), err)
	}
	if !answered(u(ask("a.example."))) {
		t.Error("an open session is not answered after the restart")
	}
	if got := h.Take(); got != (core.Counters{Queries: 3, Hits: 1}) {
		t.Errorf("counters %+v", got)
	}
}

// Another pair of ports moves the sockets: nothing is left on the one before.
func TestListenMovesToOtherPorts(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil, testPorts())
	before := onBothPorts(netip.MustParseAddr("127.0.0.1"))
	listenTestPort(t)
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	for i, addr := range before {
		if addr == onBothPorts(netip.MustParseAddr("127.0.0.1"))[i] {
			t.Skip("the same free port again")
		}
		c, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatalf("%s is still taken: %v", addr, err)
		}
		c.Close()
	}
}
