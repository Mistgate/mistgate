package resolver

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	core "github.com/mistgate/mistgate-dns/resolver"
	"github.com/mistgate/mistgate/internal/node/engine"
)

type fakeEgress struct {
	mu               sync.Mutex
	udp, tcp, checks int
	closes           int // calls of Close on the sockets, repeats included
	writes           [][]byte
	udpErr, checkErr error
}
type fakeUDP struct {
	e       *fakeEgress
	packets chan answer
	done    chan struct{}
	once    sync.Once
}

func (e *fakeEgress) TCP(string) (net.Conn, error) {
	e.mu.Lock()
	e.tcp++
	e.mu.Unlock()
	a, b := net.Pipe()
	b.Close()
	return a, nil
}
func (e *fakeEgress) CheckUDP(string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.checks++
	return e.checkErr
}
func (e *fakeEgress) UDP(string) (engine.EgressUDP, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.udpErr != nil {
		return nil, e.udpErr
	}
	e.udp++
	return &fakeUDP{e: e, packets: make(chan answer, 16), done: make(chan struct{})}, nil
}
func (u *fakeUDP) WriteTo(b []byte, addr string) (int, error) {
	u.e.mu.Lock()
	u.e.writes = append(u.e.writes, append([]byte(nil), b...))
	u.e.mu.Unlock()
	select {
	case u.packets <- answer{append([]byte(nil), b...), addr}:
		return len(b), nil
	case <-u.done:
		return 0, net.ErrClosed
	}
}
func (u *fakeUDP) ReadFrom(b []byte) (int, string, error) {
	select {
	case p := <-u.packets:
		return copy(b, p.b), p.from, nil
	case <-u.done:
		return 0, "", net.ErrClosed
	}
}
func (u *fakeUDP) Close() error {
	u.e.mu.Lock()
	u.e.closes++
	u.e.mu.Unlock()
	u.once.Do(func() { close(u.done) })
	return nil
}
func testResolver() *Resolver {
	h := New(func() []string { return []string{"192.0.2.1"} }, func() bool { return true }, nil, nil)
	h.key, h.counted = "192.0.2.1", time.Now()
	h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			var hdr [2]byte
			if _, err := io.ReadFull(b, hdr[:]); err != nil {
				return
			}
			q := make([]byte, binary.BigEndian.Uint16(hdr[:]))
			if _, err := io.ReadFull(b, q); err != nil {
				return
			}
			var m dns.Msg
			if m.Unpack(q) != nil {
				return
			}
			var reply dns.Msg
			reply.SetReply(&m)
			out, _ := reply.Pack()
			binary.BigEndian.PutUint16(hdr[:], uint16(len(out)))
			b.Write(append(hdr[:], out...))
		}()
		return a, nil
	}})
	return h
}
func query(id uint16) []byte {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeA)
	m.Id = id
	b, _ := m.Pack()
	return b
}
func TestMixedAndPassThrough(t *testing.T) {
	h := testResolver()
	e := new(fakeEgress)
	w := h.Wrap(e)
	const magic = "192.0.2.53:53"
	const normal = "198.51.100.1:53"
	if err := w.CheckUDP(magic); err != nil {
		t.Fatal(err)
	}
	u, err := w.UDP(magic)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	for _, p := range []struct {
		b    []byte
		addr string
	}{{query(1), magic}, {[]byte("echo"), normal}, {query(2), magic}} {
		if _, err = u.WriteTo(p.b, p.addr); err != nil {
			t.Fatal(err)
		}
	}
	got := make(chan answer, 3)
	go func() {
		for range 3 {
			b := make([]byte, 2048)
			n, from, err := u.ReadFrom(b)
			if err == nil {
				got <- answer{b[:n], from}
			}
		}
	}()
	ids := map[uint16]bool{}
	echo := false
	for range 3 {
		select {
		case p := <-got:
			if p.from == normal {
				echo = string(p.b) == "echo"
			} else {
				var m dns.Msg
				if m.Unpack(p.b) != nil {
					t.Fatal("bad DNS")
				}
				ids[m.Id] = true
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timeout")
		}
	}
	if !echo || !ids[1] || !ids[2] {
		t.Fatal(echo, ids)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.udp != 1 || e.checks != 0 || len(e.writes) != 1 || string(e.writes[0]) != "echo" {
		t.Fatalf("unexpected egress: %+v", e)
	}
}
func TestTCPPipe(t *testing.T) {
	e := new(fakeEgress)
	w := testResolver().Wrap(e)
	c, err := w.TCP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	var frames []byte
	for i := 1; i <= 3; i++ {
		q := query(uint16(i))
		frames = binary.BigEndian.AppendUint16(frames, uint16(len(q)))
		frames = append(frames, q...)
	}
	go c.Write(frames)
	ids := map[uint16]bool{}
	for range 3 {
		var hdr [2]byte
		if _, err := io.ReadFull(c, hdr[:]); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, binary.BigEndian.Uint16(hdr[:]))
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		var m dns.Msg
		if err := m.Unpack(b); err != nil {
			t.Fatal(err)
		}
		ids[m.Id] = true
	}
	if len(ids) != 3 || e.tcp != 0 {
		t.Fatal(ids, e.tcp)
	}
	other, _ := w.TCP("198.51.100.1:53")
	other.Close()
	if e.tcp != 1 {
		t.Fatal(e.tcp)
	}
}
func TestOptionsAndCache(t *testing.T) {
	for _, tc := range []struct {
		in   uint64
		want int
	}{{0, 8 << 20}, {512 << 20, 16 << 20}, {1 << 30, 32 << 20}, {8 << 30, 64 << 20}} {
		if got := cacheSize(tc.in); got != tc.want {
			t.Fatal(got, tc.want)
		}
	}
	o := options(nil, []string{"127.0.0.53"}, 8)
	if len(o.Upstreams) != 0 || len(o.Fallback) != 5 || o.IPv6 {
		t.Fatal(o)
	}
	o = options([]string{"192.0.2.1"}, nil, 8)
	if len(o.Upstreams) != 1 || len(o.Fallback) != 0 {
		t.Fatal(o)
	}
}

func TestResolverOnlyAndClose(t *testing.T) {
	e := new(fakeEgress)
	u, err := testResolver().Wrap(e).UDP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = u.WriteTo(query(7), "192.0.2.53:53"); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2048)
	n, from, err := u.ReadFrom(b)
	if err != nil || from != "192.0.2.53:53" {
		t.Fatal(from, err)
	}
	var m dns.Msg
	if m.Unpack(b[:n]) != nil || m.Id != 7 {
		t.Fatal("bad answer")
	}
	if e.udp != 0 || len(e.writes) != 0 {
		t.Fatal("query reached egress")
	}
	done := make(chan error, 1)
	go func() { _, _, err := u.ReadFrom(b); done <- err }()
	u.Close()
	select {
	case err := <-done:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("read blocked after close")
	}
	if _, err = u.WriteTo(query(8), "192.0.2.53:53"); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
func TestRealFirstPassThrough(t *testing.T) {
	e := new(fakeEgress)
	u, err := testResolver().Wrap(e).UDP("198.51.100.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	original := query(9)
	u.WriteTo(original, "198.51.100.1:53")
	b := make([]byte, 2048)
	n, from, err := u.ReadFrom(b)
	if err != nil || from != "198.51.100.1:53" || !bytes.Equal(original, b[:n]) {
		t.Fatal(from, err)
	}
	// A session that began with a real address keeps reading its socket directly (no pump racing that reader); a
	// queued resolver answer goes out at the next read, before the socket, and no socket packet is lost.
	u.WriteTo(query(10), "192.0.2.53:53")
	for deadline := time.Now().Add(5 * time.Second); len(u.(*udpConn).answers) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("no resolver answer queued")
		}
		time.Sleep(time.Millisecond)
	}
	if u.(*udpConn).pumping.Load() {
		t.Fatal("a pump was started on a session read directly")
	}
	u.WriteTo([]byte("echo"), "198.51.100.1:53")
	for _, want := range []string{"192.0.2.53:53", "198.51.100.1:53"} {
		if _, from, err := u.ReadFrom(b); err != nil || from != want {
			t.Fatalf("got %q %v, want %q", from, err, want)
		}
	}
}
func TestHostResolversAndRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte("nameserver 127.0.0.53\nnameserver fe80::1%eth0\nnameserver 2001:db8::1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := resolvConf
	resolvConf = path
	defer func() { resolvConf = old }()
	if got := HostResolvers(); !reflect.DeepEqual(got, []string{"127.0.0.53", "2001:db8::1"}) {
		t.Fatal(got)
	}
	servers := []string{"192.0.2.1"}
	h := New(func() []string { return servers }, func() bool { return true }, nil, nil)
	a := h.current()
	if h.current() != a {
		t.Fatal("rebuilt unchanged resolver")
	}
	servers = []string{"192.0.2.2"}
	if h.current() == a {
		t.Fatal("did not rebuild")
	}
}

func TestUDPBusy(t *testing.T) {
	h := testResolver()
	release := make(chan struct{})
	defer close(release)
	h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case <-release:
			return nil, errors.New("released")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}})
	u, err := h.Wrap(new(fakeEgress)).UDP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	for range sessionQueries {
		if _, err = u.WriteTo(query(1), "192.0.2.53:53"); err != nil {
			t.Fatal(err)
		}
	}
	// Over the limit the datagram is dropped quietly: an error could make the engine close the session.
	if n, err := u.WriteTo(query(2), "192.0.2.53:53"); err != nil || n == 0 || len(u.(*udpConn).slots) != sessionQueries {
		t.Fatalf("over the limit: n %d err %v", n, err)
	}
}

const (
	magicAddr  = "192.0.2.53:53"
	blockAddr  = "192.0.2.54:53"
	normalAddr = "198.51.100.1:53"
)

var errBoom = errors.New("boom")

func readOne(t *testing.T, u engine.EgressUDP) (answer, error) {
	t.Helper()
	type res struct {
		a   answer
		err error
	}
	ch := make(chan res, 1)
	go func() {
		b := make([]byte, 2048)
		n, from, err := u.ReadFrom(b)
		ch <- res{answer{b[:n], from}, err}
	}()
	select {
	case r := <-ch:
		return r.a, r.err
	case <-time.After(2 * time.Second):
		t.Fatal("read timed out")
	}
	return answer{}, nil
}
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timeout: " + what)
		}
	}
}
func (e *fakeEgress) count() (udp, closes int, writes int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.udp, e.closes, len(e.writes)
}

func TestIsMagicAndCheckUDP(t *testing.T) {
	for addr, want := range map[string][2]bool{ // ours, blocking
		magicAddr: {true, false}, "[::ffff:192.0.2.53]:53": {true, false},
		blockAddr: {true, true}, "[::ffff:192.0.2.54]:53": {true, true},
		"192.0.2.53:5353": {}, "192.0.2.53:80": {}, "192.0.2.54:853": {}, "192.0.2.55:53": {}, "192.0.2.53": {},
		"[::1]:53": {}, "example.com:53": {}, "": {},
	} {
		if ours, block := isMagic(addr); ours != want[0] || block != want[1] {
			t.Errorf("isMagic(%q) = %v, %v", addr, ours, block)
		}
	}
	e := &fakeEgress{checkErr: errBoom}
	w := testResolver().Wrap(e)
	for _, addr := range []string{magicAddr, blockAddr} {
		if err := w.CheckUDP(addr); err != nil {
			t.Errorf("%s refused: %v", addr, err)
		}
	}
	if err := w.CheckUDP(normalAddr); err != errBoom {
		t.Errorf("ordinary address must get the egress verdict, got %v", err)
	}
}
func TestUDPErrorFromEgressIsReturned(t *testing.T) {
	u, err := testResolver().Wrap(&fakeEgress{udpErr: errBoom}).UDP(normalAddr)
	if err != errBoom || u != nil {
		t.Fatal(u, err)
	}
}
func TestReadBeforeFirstWrite(t *testing.T) {
	u, err := testResolver().Wrap(new(fakeEgress)).UDP(normalAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	got := make(chan answer, 1)
	go func() {
		b := make([]byte, 64)
		if n, from, err := u.ReadFrom(b); err == nil {
			got <- answer{b[:n], from}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	u.WriteTo([]byte("echo"), normalAddr)
	select {
	case a := <-got:
		if string(a.b) != "echo" || a.from != normalAddr {
			t.Fatal(a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a reader blocked before the first write never saw the echo")
	}
}

type gateEgress struct {
	*fakeEgress
	entered chan struct{}
	release chan struct{}
}

func (g gateEgress) UDP(addr string) (engine.EgressUDP, error) {
	c, err := g.fakeEgress.UDP(addr)
	g.entered <- struct{}{}
	<-g.release
	return c, err
}
func TestOpenKeepsOneSocket(t *testing.T) {
	e := new(fakeEgress)
	g := gateEgress{e, make(chan struct{}, 4), make(chan struct{})}
	s, err := testResolver().Wrap(g).UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	u := s.(*udpConn)
	defer u.Close()
	got := make(chan engine.EgressUDP, 2)
	for range 2 {
		go func() {
			c, err := u.open(normalAddr)
			if err != nil {
				t.Error(err)
			}
			got <- c
		}()
	}
	<-g.entered
	<-g.entered
	close(g.release)
	a, b := <-got, <-got
	if a != b {
		t.Fatal("two racing opens kept two different sockets")
	}
	if udp, closes, _ := e.count(); udp != 2 || closes != 1 {
		t.Fatalf("opened %d, closed %d: the loser must be closed", udp, closes)
	}
	if c, err := u.open(normalAddr); err != nil || c != a {
		t.Fatal(c, err)
	}
	if udp, _, _ := e.count(); udp != 2 {
		t.Fatalf("an open session dialed again: %d sockets", udp)
	}
}
func TestOpenAfterCloseClosesTheSocket(t *testing.T) {
	e := new(fakeEgress)
	s, _ := testResolver().Wrap(e).UDP(magicAddr)
	s.Close()
	if c, err := s.(*udpConn).open(normalAddr); !errors.Is(err, net.ErrClosed) || c != nil {
		t.Fatal(c, err)
	}
	if udp, closes, _ := e.count(); udp != 1 || closes != 1 {
		t.Fatalf("opened %d, closed %d", udp, closes)
	}
}
func TestMagicThenRealReachesTheReader(t *testing.T) {
	u, _ := testResolver().Wrap(new(fakeEgress)).UDP(magicAddr)
	defer u.Close()
	u.WriteTo(query(20), magicAddr)
	u.WriteTo([]byte("echo"), normalAddr)
	seen := map[string]bool{}
	for range 2 {
		a, err := readOne(t, u)
		if err != nil {
			t.Fatal(err)
		}
		seen[a.from] = true
	}
	if !seen[magicAddr] || !seen[normalAddr] {
		t.Fatal(seen)
	}
}

type errEgress struct {
	*fakeEgress
	reads *atomic.Int32
}
type errUDP struct{ reads *atomic.Int32 }

func (e errEgress) UDP(string) (engine.EgressUDP, error) { return errUDP{e.reads}, nil }
func (errUDP) WriteTo(b []byte, _ string) (int, error)   { return len(b), nil }
func (u errUDP) ReadFrom([]byte) (int, string, error)    { u.reads.Add(1); return 0, "", errBoom }
func (errUDP) Close() error                              { return nil }
func TestPumpDeliversASocketErrorOnce(t *testing.T) {
	var reads atomic.Int32
	s, _ := testResolver().Wrap(errEgress{new(fakeEgress), &reads}).UDP(normalAddr)
	defer s.Close()
	u := s.(*udpConn)
	u.pumpLocked(u.inner.Load().EgressUDP)
	if _, err := readOne(t, s); err != errBoom {
		t.Fatalf("the socket error was lost: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := reads.Load(); n != 1 {
		t.Fatalf("the pump read a dead socket %d times", n)
	}
}
func TestPumpCopiesThePacket(t *testing.T) {
	s, _ := testResolver().Wrap(new(fakeEgress)).UDP(normalAddr)
	defer s.Close()
	u := s.(*udpConn)
	in := u.inner.Load().EgressUDP
	in.WriteTo([]byte("first"), normalAddr)
	in.WriteTo([]byte("other"), normalAddr)
	u.pumpLocked(in)
	var p packet
	select {
	case p = <-u.pkts:
	case <-time.After(2 * time.Second):
		t.Fatal("no packet")
	}
	time.Sleep(100 * time.Millisecond) // the pump has read the next datagram into its buffer by now
	if string(p.b) != "first" {
		t.Fatalf("the packet shares the pump buffer: %q", p.b)
	}
}
func TestClosingStopsAPumpBlockedOnDelivery(t *testing.T) {
	s, _ := testResolver().Wrap(new(fakeEgress)).UDP(normalAddr)
	u := s.(*udpConn)
	in := u.inner.Load().EgressUDP
	in.WriteTo([]byte("a"), normalAddr)
	u.pumpLocked(in)
	time.Sleep(50 * time.Millisecond) // the pump now waits for a reader that never comes
	s.Close()
	eventually(t, "pump still alive after Close", func() bool {
		buf := make([]byte, 1<<20)
		return !strings.Contains(string(buf[:runtime.Stack(buf, true)]), "udpConn).pump(")
	})
}
func TestWriteAfterCloseNeverReachesTheEgress(t *testing.T) {
	e := new(fakeEgress)
	u, _ := testResolver().Wrap(e).UDP(normalAddr)
	u.Close()
	if _, err := u.WriteTo([]byte("late"), normalAddr); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
	if _, _, w := e.count(); w != 0 {
		t.Fatal("a datagram went to the socket of a closed session")
	}
}
func TestMagicWriteRacingCloseIsRefused(t *testing.T) {
	s, _ := testResolver().Wrap(new(fakeEgress)).UDP(magicAddr)
	u := s.(*udpConn)
	defer u.cancel()
	u.mu.Lock() // Close has run between the context check and the lock
	u.closed = true
	u.mu.Unlock()
	if _, err := u.WriteTo(query(1), magicAddr); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}
func TestReadAfterCloseIgnoresQueuedAnswers(t *testing.T) {
	for range 30 {
		s, _ := testResolver().Wrap(new(fakeEgress)).UDP(magicAddr)
		u := s.(*udpConn)
		s.WriteTo(query(1), magicAddr)
		eventually(t, "answer", func() bool { return len(u.answers) == 1 })
		s.Close()
		if _, _, err := s.ReadFrom(make([]byte, 2048)); !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	}
}
func TestCloseClosesTheSocketOnce(t *testing.T) {
	e := new(fakeEgress)
	u, _ := testResolver().Wrap(e).UDP(normalAddr)
	u.Close()
	u.Close()
	if _, closes, _ := e.count(); closes != 1 {
		t.Fatalf("socket closed %d times", closes)
	}
}
func TestSlotsAreReleasedAndAnswersMayBeDropped(t *testing.T) {
	s, _ := testResolver().Wrap(new(fakeEgress)).UDP(magicAddr)
	defer s.Close()
	for i := range sessionAnswers + 4 { // more answers than the queue holds, fewer queries than slots
		if _, err := s.WriteTo(query(uint16(i)), magicAddr); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "slots free", func() bool { return len(s.(*udpConn).slots) == 0 })
}
func TestQueryIsCopiedBeforeWriteReturns(t *testing.T) {
	s, _ := testResolver().Wrap(new(fakeEgress)).UDP(magicAddr)
	defer s.Close()
	for i := 1; i <= 100; i++ {
		b := query(uint16(i))
		s.WriteTo(b, magicAddr)
		clear(b) // the engine reuses its buffer
		a, err := readOne(t, s)
		var m dns.Msg
		if err != nil || m.Unpack(a.b) != nil || m.Id != uint16(i) || m.Rcode != dns.RcodeSuccess {
			t.Fatalf("query %d: %v %v rcode %d", i, err, m.Id, m.Rcode)
		}
	}
}

func longQuery(id uint16) []byte {
	label := strings.Repeat("a", 60)
	m := new(dns.Msg)
	m.SetQuestion(label+"."+label+"."+label+"."+label+".", dns.TypeA)
	m.Id = id
	b, _ := m.Pack()
	return b
}
func TestTCPPipeFrameLongerThan255(t *testing.T) {
	c, err := testResolver().Wrap(new(fakeEgress)).TCP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	q := longQuery(77)
	if len(q) < 256 {
		t.Fatal(len(q))
	}
	go c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...))
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatal(err)
	}
	var m dns.Msg
	if err := m.Unpack(b); err != nil || m.Id != 77 || m.Rcode != dns.RcodeSuccess {
		t.Fatal(err, m.Id, m.Rcode)
	}
}
func TestPipeServesAtMostPipeQueriesAtOnce(t *testing.T) {
	h := testResolver()
	var inflight, most atomic.Int32
	release := make(chan struct{})
	h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errBoom
	}})
	c, _ := h.Wrap(new(fakeEgress)).TCP(magicAddr)
	defer c.Close()
	defer close(release)
	go func() {
		for i := range 3 * pipeQueries {
			m := new(dns.Msg)
			m.SetQuestion("n"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+string(rune('a'+i/26))+".example.com.", dns.TypeA)
			q, _ := m.Pack()
			if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...)); err != nil {
				return
			}
		}
	}()
	eventually(t, "queries in flight", func() bool { return inflight.Load() >= pipeQueries })
	time.Sleep(150 * time.Millisecond)
	if n := most.Load(); n != pipeQueries {
		t.Fatalf("%d upstream exchanges at once, want %d", n, pipeQueries)
	}
}

// scriptConn is the server side of a TCP flow: it hands out its frames, then waits for eof.
type scriptConn struct {
	net.Conn
	mu        sync.Mutex
	in        *bytes.Reader
	eof       chan struct{}
	deadlines []time.Time
	closes    int
	writeWait time.Duration
	writes    int
}

func (c *scriptConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	n, err := c.in.Read(b)
	c.mu.Unlock()
	if err == io.EOF {
		<-c.eof
	}
	return n, err
}
func (c *scriptConn) Write(b []byte) (int, error) {
	time.Sleep(c.writeWait)
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()
	return len(b), nil
}
func (c *scriptConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadlines = append(c.deadlines, t)
	c.mu.Unlock()
	return nil
}
func (c *scriptConn) SetWriteDeadline(time.Time) error { return nil }
func (c *scriptConn) Close() error                     { c.mu.Lock(); c.closes++; c.mu.Unlock(); return nil }
func frame(q []byte) []byte                            { return append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...) }
func TestPipeIdleDeadlineAndClose(t *testing.T) {
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeANY) // answered by the core itself
	q, _ := m.Pack()
	c := &scriptConn{in: bytes.NewReader(frame(q)), eof: make(chan struct{})}
	done := make(chan struct{})
	go func() { testResolver().servePipe(c, "k", false); close(done) }()
	count := func() (int, int) { c.mu.Lock(); defer c.mu.Unlock(); return len(c.deadlines), c.closes }
	eventually(t, "the deadline is renewed for the next frame", func() bool { d, _ := count(); return d >= 2 })
	c.mu.Lock()
	for _, d := range c.deadlines {
		if left := time.Until(d); left < pipeIdle-5*time.Second || left > pipeIdle {
			t.Errorf("idle deadline in %v, want about %v", left, pipeIdle)
		}
	}
	c.mu.Unlock()
	close(c.eof)
	<-done
	if _, closes := count(); closes == 0 {
		t.Fatal("the flow was not closed")
	}
}
func TestPipeClientGoneCancelsAndWaits(t *testing.T) {
	h := testResolver()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(context.Context, string, string) (net.Conn, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release // the leader of a lookup ignores the client's context
		return nil, errBoom
	}})
	// The same question twice: one handler leads the lookup, the other waits for it and honours the context.
	c := &scriptConn{in: bytes.NewReader(append(frame(query(5)), frame(query(6))...)), eof: make(chan struct{}), writeWait: 50 * time.Millisecond}
	done := make(chan struct{})
	go func() { h.servePipe(c, "k", false); close(done) }()
	<-started
	time.Sleep(50 * time.Millisecond) // both frames are read, the second handler is waiting
	close(c.eof)
	writes := func() int { c.mu.Lock(); defer c.mu.Unlock(); return c.writes }
	eventually(t, "the waiter of a gone client is cancelled", func() bool { return writes() == 1 })
	select {
	case <-done:
		t.Fatal("servePipe returned while a handler still runs")
	case <-time.After(100 * time.Millisecond):
	}
	once.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("servePipe never finished")
	}
	if n := writes(); n != 2 {
		t.Fatalf("servePipe returned with %d of 2 handlers finished", n)
	}
}

func rcodeOf(t *testing.T, ask func([]byte) []byte) int {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion("example.com.", dns.TypeANY)
	q, _ := m.Pack()
	var r dns.Msg
	if err := r.Unpack(ask(q)); err != nil {
		t.Fatal(err)
	}
	return r.Rcode
}

// flowTCP and flowUDP open one session to an address of the resolver and return a way to ask it.
func flowTCP(t *testing.T, w engine.Egress, addr string) func([]byte) []byte {
	c, _ := w.TCP(addr)
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	return func(q []byte) []byte {
		c.Write(frame(q)) // net.Pipe: the server reads it at once
		var hdr [2]byte
		io.ReadFull(c, hdr[:])
		b := make([]byte, binary.BigEndian.Uint16(hdr[:]))
		io.ReadFull(c, b)
		return b
	}
}
func flowUDP(t *testing.T, w engine.Egress, addr string) func([]byte) []byte {
	u, _ := w.UDP(addr)
	t.Cleanup(func() { u.Close() })
	return func(q []byte) []byte {
		u.WriteTo(q, addr)
		a, _ := readOne(t, u)
		return a.b
	}
}
func TestEachFlowHasItsOwnRateLimit(t *testing.T) {
	w := engine.ForUser(testResolver().Wrap(new(fakeEgress)), "") // nobody is named
	for name, open := range map[string]func(*testing.T, engine.Egress, string) func([]byte) []byte{"tcp": flowTCP, "udp": flowUDP} {
		first := open(t, w, magicAddr)
		refused := 0
		for range 400 { // the bucket of a client holds 200 and gets 50 a second
			if rcodeOf(t, first) == dns.RcodeRefused {
				refused++
			}
		}
		if refused == 0 {
			t.Errorf("%s: a flood was never refused", name)
		}
		if rc := rcodeOf(t, open(t, w, magicAddr)); rc != dns.RcodeSuccess {
			t.Errorf("%s: a new flow was refused (rcode %d) because of another one", name, rc)
		}
	}
}

func TestOnePersonHasOneRateLimit(t *testing.T) {
	h := testResolver()
	direct, warp := h.Wrap(new(fakeEgress)), h.Wrap(new(fakeEgress))
	var flows []func([]byte) []byte
	for _, w := range []engine.Egress{direct, warp} {
		anna := engine.ForUser(w, "anna")
		for _, addr := range []string{magicAddr, blockAddr} { // the two addresses are one resolver
			flows = append(flows, flowTCP(t, anna, addr), flowUDP(t, anna, addr), flowUDP(t, anna, addr))
		}
	}
	// 600 questions are under 200 a session, so only a bucket shared by all of them runs dry.
	answered := 0
	for i := range 600 {
		switch rc := rcodeOf(t, flows[i%len(flows)]); {
		case rc == dns.RcodeSuccess:
			answered++
		case i < 200:
			t.Fatalf("question %d: rcode %d", i, rc)
		}
	}
	if answered >= 400 { // 200 and what flows back at 50 a second; a bucket for each address would give 400 at least
		t.Fatalf("one person got %d answers", answered)
	}
	for name, open := range map[string]func(*testing.T, engine.Egress, string) func([]byte) []byte{"tcp": flowTCP, "udp": flowUDP} {
		again := open(t, engine.ForUser(warp, "anna"), blockAddr)
		refused := 0
		for range 250 { // more than a full bucket
			if rcodeOf(t, again) == dns.RcodeRefused {
				refused++
			}
		}
		if refused == 0 {
			t.Errorf("%s: a new session of the same person got a bucket of its own", name)
		}
	}
	if rc := rcodeOf(t, flowUDP(t, engine.ForUser(direct, "boris"), magicAddr)); rc != dns.RcodeSuccess {
		t.Fatalf("another person was refused: rcode %d", rc)
	}
	plain := new(fakeEgress)
	if engine.ForUser(plain, "anna") != engine.Egress(plain) {
		t.Fatal("an egress that does not tell people apart was replaced")
	}
}

func TestOptionsExactAndCacheBounds(t *testing.T) {
	public := []string{"https://9.9.9.9/dns-query", "https://1.1.1.1/dns-query", "9.9.9.9", "1.1.1.1"}
	if o := options(nil, []string{"127.0.0.53"}, 8); !reflect.DeepEqual(o.Fallback, append(public[:4:4], "127.0.0.53")) || o.CacheBytes != 8 || o.Upstreams != nil {
		t.Fatal(o)
	}
	if o := options(nil, nil, 8); !reflect.DeepEqual(o.Fallback, public) {
		t.Fatal(o.Fallback)
	}
	servers := []string{"192.0.2.1"}
	o := options(servers, []string{"127.0.0.53"}, 8)
	servers[0] = "changed"
	if !reflect.DeepEqual(o.Upstreams, []string{"192.0.2.1"}) || o.CacheBytes != 8 || o.Fallback != nil {
		t.Fatal(o)
	}
	for _, tc := range []struct {
		in   uint64
		want int
	}{{256 << 20, 8 << 20}, {2 << 30, 64 << 20}, {(256 << 20) + 32, 8<<20 + 1}, {(2 << 30) - 32, 64<<20 - 1}} {
		if got := cacheSize(tc.in); got != tc.want {
			t.Errorf("cacheSize(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
func TestHostResolversMissingFile(t *testing.T) {
	old := resolvConf
	resolvConf = filepath.Join(t.TempDir(), "absent")
	defer func() { resolvConf = old }()
	if got := HostResolvers(); got != nil {
		t.Fatal(got)
	}
}
func TestRebuildKeySeparatesServers(t *testing.T) {
	servers := []string{"a", "bc"}
	h := New(func() []string { return servers }, func() bool { return true }, nil, nil)
	r := h.current()
	servers = []string{"ab", "c"}
	if h.current() == r {
		t.Fatal("different lists share a key")
	}
}

func blocklist(t *testing.T, name string) *core.Blocklist {
	t.Helper()
	l, err := core.ReadBlocklist(strings.NewReader("# mistgate blocklist 1\n" + name + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func isBlocked(t *testing.T, b []byte) bool {
	t.Helper()
	var m dns.Msg
	if err := m.Unpack(b); err != nil || m.Rcode != dns.RcodeSuccess {
		t.Errorf("%v, %v", err, &m)
	}
	return len(m.Answer) == 1 && strings.HasSuffix(m.Answer[0].String(), "\t0.0.0.0")
}

// The two addresses are told apart for each query, whichever of them the session began with, and neither opens a socket.
func TestBlockingAddress(t *testing.T) {
	h, e := testResolver(), new(fakeEgress)
	w := h.Wrap(e)
	asks := map[string]func(string) []byte{"TCP": func(addr string) []byte { return flowTCP(t, w, addr)(query(7)) }}
	for _, first := range []string{magicAddr, blockAddr} {
		u, err := w.UDP(first)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		asks["UDP from "+first] = func(addr string) []byte {
			if _, err := u.WriteTo(query(7), addr); err != nil {
				t.Fatal(err)
			}
			a, err := readOne(t, u)
			if err != nil || a.from != addr {
				t.Fatalf("an answer from %q, %v, want %q", a.from, err, addr)
			}
			return a.b
		}
	}
	for _, step := range []struct {
		name    string
		list    *core.Blocklist
		blocked bool
	}{
		{"no list yet", nil, false},
		{"with a list", blocklist(t, "example.com"), true},
		{"with another list", blocklist(t, "ads.example"), false},
		{"the list taken away", nil, false},
	} {
		h.SetBlocklist(step.list)
		for how, ask := range asks {
			for _, addr := range []string{blockAddr, magicAddr, blockAddr} {
				if got, want := isBlocked(t, ask(addr)), step.blocked && addr == blockAddr; got != want {
					t.Errorf("%s, %s, asked %s: blocked %v, want %v", step.name, how, addr, got, want)
				}
			}
		}
	}
	if udp, _, _ := e.count(); udp != 0 || e.tcp != 0 {
		t.Errorf("the egress saw %d UDP and %d TCP sessions", udp, e.tcp)
	}
}

// The core is built anew for other servers; the list stays.
func TestListOutlivesTheCore(t *testing.T) {
	servers := []string{"192.0.2.1"}
	h := New(func() []string { return servers }, func() bool { return true }, nil, nil)
	h.SetBlocklist(blocklist(t, "example.com"))
	var cores []*core.Resolver
	for _, server := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.2"} {
		servers = []string{server}
		if !isBlocked(t, h.ask(context.Background(), query(1), "anna", false, true)) {
			t.Errorf("not blocked with the server %s", server)
		}
		cores = append(cores, h.r)
	}
	if cores[0] == cores[1] {
		t.Error("the core was not built anew")
	}
}

// For the race detector: a list may be replaced while it is read. The answer is good with and without it.
func TestListChangesUnderLoad(t *testing.T) {
	h, l := testResolver(), blocklist(t, "example.com")
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				isBlocked(t, h.ask(context.Background(), query(1), fmt.Sprint(i), false, true))
			}
		}()
	}
	for range 200 {
		h.SetBlocklist(nil)
		h.SetBlocklist(l)
	}
	wg.Wait()
}
func TestVersionIsTheDNSModule(t *testing.T) {
	if v := Version(); !strings.HasPrefix(v, "v") {
		t.Fatalf("Version() = %q", v)
	}
}

// Off, the wrapper is the egress it wraps, for the resolver's address too, and the core is never built.
func TestOffIsThePlainEgress(t *testing.T) {
	for name, tc := range map[string]struct {
		on, standby func() bool
		user        string
	}{"no switch": {}, "off": {on: func() bool { return false }, standby: func() bool { return false }},
		"off, a named person": {on: func() bool { return false }, user: "anna"}} {
		e := &fakeEgress{checkErr: errBoom}
		h := New(func() []string { return []string{"192.0.2.1"} }, tc.on, tc.standby, nil)
		w := engine.ForUser(h.Wrap(e), tc.user)
		for _, addr := range []string{magicAddr, blockAddr} {
			if err := w.CheckUDP(addr); err != errBoom {
				t.Errorf("%s: CheckUDP answered by the resolver: %v", name, err)
			}
			c, err := w.TCP(addr)
			if err != nil {
				t.Fatal(err)
			}
			c.Close()
		}
		for _, addr := range []string{magicAddr, blockAddr, normalAddr} {
			u, err := w.UDP(addr)
			if err != nil {
				t.Fatal(err)
			}
			if _, plain := u.(*fakeUDP); !plain {
				t.Errorf("%s: %s: a wrapped session %T", name, addr, u)
			}
			u.Close()
		}
		if e.tcp != 2 || e.udp != 3 || e.checks != 2 {
			t.Errorf("%s: the egress saw %d TCP, %d UDP, %d checks", name, e.tcp, e.udp, e.checks)
		}
		if h.r != nil {
			t.Errorf("%s: the core was built", name)
		}
	}
}

// Sessions that began while it was on get nothing more from the resolver once it is off.
func TestSwitchingOffEndsRunningSessions(t *testing.T) {
	var on atomic.Bool
	on.Store(true)
	h := testResolver()
	h.on = on.Load
	e := new(fakeEgress)
	u, err := h.Wrap(e).UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	c, err := h.Wrap(e).TCP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	on.Store(false)
	if _, err := u.WriteTo(query(1), magicAddr); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	if e.udp != 1 || len(e.writes) != 1 {
		t.Errorf("the datagram did not go to the egress: %d sockets, %d writes", e.udp, len(e.writes))
	}
	e.mu.Unlock()
	if _, err := c.Write(frame(query(2))); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(make([]byte, 1)); err == nil {
		t.Errorf("%d bytes of an answer over TCP", n)
	}
}

// Eight sessions of one person hold 64 waiting queries together, not 64 each, and leave the shared slots to others.
func TestOnePersonHoldsAFewWaitingQueries(t *testing.T) {
	h := testResolver()
	release := make(chan struct{})
	defer close(release)
	var dials atomic.Int32
	h.r = core.New(core.Options{Upstreams: []string{"192.0.2.1"}, Dial: func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		<-release
		return nil, errBoom
	}})
	w := h.Wrap(new(fakeEgress))
	ask := func(u engine.EgressUDP, n int) {
		m := new(dns.Msg)
		m.SetQuestion(fmt.Sprintf("n%d.example.com.", n), dns.TypeA)
		b, _ := m.Pack()
		if _, err := u.WriteTo(b, magicAddr); err != nil {
			t.Fatal(err)
		}
	}
	var us []*udpConn
	for s := range 8 {
		u, err := engine.ForUser(w, "anna").UDP(magicAddr)
		if err != nil {
			t.Fatal(err)
		}
		defer u.Close()
		us = append(us, u.(*udpConn))
		for i := range 16 {
			ask(u, s*16+i)
		}
	}
	eventually(t, "64 wait and 64 are refused", func() bool {
		n := 0
		for _, u := range us {
			n += len(u.answers)
		}
		return n == 64 && dials.Load() == 64
	})
	b, err := engine.ForUser(w, "boris").UDP(magicAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ask(b, 1000)
	eventually(t, "another person is served", func() bool { return dials.Load() == 65 })
}

var sinkEgress engine.Egress

func TestOffCostsNoAllocation(t *testing.T) {
	off := func() bool { return false }
	w := New(nil, off, off, nil).Wrap(new(fakeEgress))
	if n := testing.AllocsPerRun(1000, func() { sinkEgress = engine.ForUser(w, "anna") }); n != 0 {
		t.Fatalf("%v allocations for a connection while off", n)
	}
}

func TestCountersAreLoggedOnceAnHour(t *testing.T) {
	var logs bytes.Buffer
	h := testResolver()
	h.log = slog.New(slog.NewTextHandler(&logs, nil))
	ask := func() { h.current().ExchangeTCP(context.Background(), query(1), "someone") }
	ask()
	if logs.Len() != 0 {
		t.Fatalf("logged before the hour: %s", logs.String())
	}
	h.counted = time.Now().Add(-time.Hour)
	ask()
	ask()
	got := logs.String()
	if strings.Count(got, "resolver counters") != 1 || !strings.Contains(got, "queries=1 ") || !strings.Contains(got, " blocked=0 ") || !strings.Contains(got, " busy=0 ") || !strings.Contains(got, " forged=0 ") {
		t.Fatalf("log: %s", got)
	}
	if strings.Contains(got, "example.com") || strings.Contains(got, "someone") {
		t.Fatalf("a name or a client in the log: %s", got)
	}
}
