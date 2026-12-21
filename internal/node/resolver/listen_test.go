package resolver

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func listen(r *Resolver, tunnels ...string) error {
	var ps []netip.Prefix
	for _, t := range tunnels {
		ps = append(ps, netip.MustParsePrefix(t))
	}
	_, err := r.Listen(ps)
	return err
}

func listenTestPort(t *testing.T) {
	t.Helper()
	old := listenPort
	for i := 0; ; i++ { // Windows reserves port ranges for one protocol and not for the other
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		u, err := net.ListenPacket("udp4", l.Addr().String())
		l.Close()
		if err == nil {
			u.Close()
			listenPort = uint16(l.Addr().(*net.TCPAddr).Port)
			break
		}
		if i == 64 {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { listenPort = old })
}
func TestListenAnswersAndIsIdempotent(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil)
	first := r.ls[netip.MustParsePrefix("127.0.0.1/8")]
	if err := listen(r, "127.0.0.1/8", "127.0.0.1/8"); err != nil || r.ls[netip.MustParsePrefix("127.0.0.1/8")] != first {
		t.Fatalf("idempotence: %v", err)
	}
	addr := netip.AddrPortFrom(a, listenPort).String()
	for _, network := range []string{"udp", "tcp"} {
		q := new(dns.Msg)
		q.SetQuestion("example.com.", dns.TypeA)
		ans, _, err := (&dns.Client{Net: network, Timeout: time.Second}).Exchange(q, addr)
		if err != nil || ans.Id != q.Id {
			t.Fatalf("%s: %v", network, err)
		}
	}
	if err := listen(r); err != nil {
		t.Fatal(err)
	}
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
	r.Listen(nil)
}
func TestListenTCPPerClientCap(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil)
	addr := netip.AddrPortFrom(a, listenPort).String()
	var cs []net.Conn
	defer func() {
		for _, c := range cs {
			c.Close()
		}
	}()
	for i := 0; i < listenConnsPerClient+1; i++ {
		c, err := net.Dial("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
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
	go func() { r.servePipe(server, "client"); close(done) }()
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
	defer r.Listen(nil)
	addr := netip.AddrPortFrom(a, listenPort).String()
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeA)
	var wg sync.WaitGroup
	var refused atomic.Int32
	for i := 0; i < 260; i++ {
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
	r := New(func() []string { return []string{upstream.Addr().String()} }, nil)
	a := netip.MustParseAddr("127.0.0.1")
	if err := listen(r, "127.0.0.1/8"); err != nil {
		t.Fatal(err)
	}
	defer r.Listen(nil)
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
	defer r.Listen(nil)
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
	defer r.Listen(nil)
	busy, err := net.ListenPacket("udp4", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), listenPort).String())
	if err != nil {
		t.Skip("no second loopback address")
	}
	defer busy.Close()
	want := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/8"), netip.MustParsePrefix("127.0.0.2/8"), netip.MustParsePrefix("::1/128"), {}}
	for i := 0; i < 2; i++ { // opened now, then kept
		served, err := r.Listen(want)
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
	go func() { r.servePipe(server, "client"); close(done) }()
	client.Write([]byte{pipeQueryBytes >> 8, pipeQueryBytes&0xff + 1})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the frame")
	}
}
