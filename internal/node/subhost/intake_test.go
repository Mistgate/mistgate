package subhost

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/node/bridge"
)

// fakeEntry holds every attached connection until release is closed.
type fakeEntry struct {
	connected atomic.Bool
	attachErr error
	mu        sync.Mutex
	relays    []string
	dials     []string
	addrs     []netip.AddrPort
	release   chan struct{}
}

func (e *fakeEntry) Connected(string) bool { return e.connected.Load() }

func (e *fakeEntry) Attach(ctx context.Context, exitID string, c bridge.Client) error {
	if e.attachErr != nil {
		return e.attachErr
	}
	e.mu.Lock()
	e.relays, e.addrs = append(e.relays, c.RelayID), append(e.addrs, c.Addr)
	e.mu.Unlock()
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	_ = c.Conn.Close()
	return nil
}

func (e *fakeEntry) DialExit(_ context.Context, _ string, relay string, _ time.Duration) (net.Conn, error) {
	e.mu.Lock()
	e.dials = append(e.dials, relay)
	e.mu.Unlock()
	a, b := net.Pipe()
	go func() { <-e.release; _ = b.Close() }()
	return a, nil
}

type fakeFront struct {
	diverted atomic.Int32
	mu       sync.Mutex
	down     []bool
}

func (f *fakeFront) TryDivert(conn net.Conn) bool { f.diverted.Add(1); _ = conn.Close(); return true }
func (f *fakeFront) SetDown(_ string, down bool) {
	f.mu.Lock()
	f.down = append(f.down, down)
	f.mu.Unlock()
}

// fromConn is a person's connection from addr.
type fromConn struct {
	net.Conn
	addr net.Addr
}

func (c fromConn) RemoteAddr() net.Addr { return c.addr }

func person(ip string, port int) net.Conn {
	a, _ := net.Pipe()
	return fromConn{Conn: a, addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: port}}
}

func newTestIntake(t *testing.T) (*Intake, *fakeEntry, *fakeEntry, *fakeFront) {
	t.Helper()
	e := &fakeEntry{release: make(chan struct{})}
	e.connected.Store(true)
	control := &fakeEntry{release: make(chan struct{})}
	f := &fakeFront{}
	in := New(e, control, f, "~sub-host")
	t.Cleanup(func() {
		select {
		case <-e.release:
		default:
			close(e.release)
		}
		in.Close()
		close(control.release)
	})
	return in, e, control, f
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func TestIntakeLimitsPublicSourcesWithoutConsumingControlSlots(t *testing.T) {
	in, public, control, f := newTestIntake(t)
	in.SetLimits(Limits{Subscriptions: 4, Links: 2, SubPerSource: 2})
	start := in.accept

	// one IPv6 /64 is one source: the third connection from it goes to the site
	start(person("2001:db8:1::1", 1))
	start(person("2001:db8:1::2", 2))
	eventually(t, "two subscriptions", func() bool { return in.Stats().ClientsSub == 2 })
	start(person("2001:db8:1::3", 3))
	eventually(t, "a per-source divert", func() bool { return f.diverted.Load() == 1 && in.Stats().RefusedPerSource == 1 })

	// Traffic from the same IPv4 address still belongs to the public bridge and can fill only that class.
	start(person("198.51.100.1", 4))
	start(person("198.51.100.1", 5))
	eventually(t, "four subscriptions attached", func() bool {
		public.mu.Lock()
		defer public.mu.Unlock()
		return len(public.relays) == 4
	})
	start(person("198.51.100.3", 6))
	eventually(t, "the subscription class is full", func() bool { return f.diverted.Load() == 2 })

	ctx := context.Background()
	for range 2 {
		conn, err := in.DialLink(ctx)
		if err != nil {
			t.Fatalf("the full public bridge blocked an agent: %v", err)
		}
		defer conn.Close()
	}
	if _, err := in.DialLink(ctx); !errors.Is(err, bridge.ErrEntryBusy) {
		t.Fatalf("dial over the control limit: %v", err)
	}
	if s := in.Stats(); s.ClientsSub != 4 || s.ClientsLink != 2 {
		t.Fatalf("stats = %+v, want four subscriptions and two links", s)
	}

	public.mu.Lock()
	defer public.mu.Unlock()
	for i, relay := range public.relays {
		if relay != RelaySub || !public.addrs[i].IsValid() {
			t.Errorf("public attachment: relay %q, addr %v", relay, public.addrs[i])
		}
	}
	control.mu.Lock()
	defer control.mu.Unlock()
	if len(public.relays) != 4 || len(public.dials) != 0 || len(control.relays) != 0 ||
		len(control.dials) != 2 || control.dials[0] != RelayLink || control.dials[1] != RelayLink {
		t.Fatalf("public attachments %v, dials %v; control attachments %v, dials %v",
			public.relays, public.dials, control.relays, control.dials)
	}
}

// A network (an IPv4 /24, an IPv6 /48) is bounded as a whole: many /64s of one /48 cannot fill the subscription class.
func TestIntakeLimitsByNetwork(t *testing.T) {
	in, e, _, f := newTestIntake(t)
	in.SetLimits(Limits{Subscriptions: 18, SubPerSource: 2, SubPerNetwork: 3})
	start := in.accept

	start(person("2001:db8:1:1::1", 1))
	start(person("2001:db8:1:2::1", 2))
	start(person("2001:db8:1:3::1", 3))
	eventually(t, "three /64s of one /48", func() bool { return in.Stats().ClientsSub == 3 })
	start(person("2001:db8:1:4::1", 4)) // a fourth /64 of the same /48
	eventually(t, "the /48 is full", func() bool { return f.diverted.Load() == 1 && in.Stats().RefusedPerSource == 1 })
	start(person("2001:db8:2::1", 5)) // another /48
	eventually(t, "another network", func() bool { return in.Stats().ClientsSub == 4 })

	start(person("198.51.100.1", 6))
	start(person("198.51.100.2", 7))
	eventually(t, "two of one /24", func() bool { return in.Stats().ClientsSub == 6 })
	start(person("198.51.100.3", 9))
	eventually(t, "the third of the /24", func() bool { return in.Stats().ClientsSub == 7 })
	start(person("198.51.100.4", 10))
	eventually(t, "the /24 is full", func() bool { return f.diverted.Load() == 2 })

	close(e.release)
	eventually(t, "everyone left", func() bool { s := in.Stats(); return s.ClientsSub == 0 && s.ClientsLink == 0 })
	in.mu.Lock()
	left := len(in.perNet) + len(in.perSource)
	in.mu.Unlock()
	if left != 0 {
		t.Fatalf("counters left: %d", left)
	}
}

// Without the panel the route is down (the front sends the names to the site at once), and a connection that came anyway, or
// that the entry cannot attach, goes to the site.
func TestIntakeWithoutThePanel(t *testing.T) {
	in, e, _, f := newTestIntake(t)
	e.connected.Store(false)
	ln := newPipeListener()
	go in.Serve(ln)
	eventually(t, "the route is down", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.down) == 1 && f.down[0]
	})
	ln.ch <- person("198.51.100.9", 1)
	eventually(t, "diverted", func() bool { return f.diverted.Load() == 1 })

	e.connected.Store(true)
	eventually(t, "the route is up again", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.down) == 2 && !f.down[1]
	})
	e.attachErr = bridge.ErrNoPair
	ln.ch <- person("198.51.100.9", 2)
	eventually(t, "no pair: diverted and carry slot released", func() bool {
		s := in.Stats()
		return f.diverted.Load() == 2 && s.ClientsSub == 0 && s.RefusedPerSource == 0 && s.Diverted == 2
	})
}

// The host's own link counts as a link and is released when it is closed; closing the intake cuts what it carries.
func TestIntakeDialLinkAndClose(t *testing.T) {
	in, _, _, _ := newTestIntake(t)
	conn, err := in.DialLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if in.Stats().ClientsLink != 1 {
		t.Fatal("the host's own link is not counted")
	}
	_ = conn.Close()
	_ = conn.Close()
	if in.Stats().ClientsLink != 0 {
		t.Fatal("a closed link is still counted")
	}
	conn, err = in.DialLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	in.accept(person("198.51.100.1", 1))
	eventually(t, "carried", func() bool { return in.Stats().ClientsSub == 1 })
	done := make(chan struct{})
	go func() { in.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cut the streams")
	}
	if _, err := in.DialLink(context.Background()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("dial after Close: %v", err)
	}
	if s := in.Stats(); s.ClientsLink != 0 || s.ClientsSub != 0 {
		t.Fatalf("Close left active streams: %+v", s)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("active link was not closed by Close: %v", err)
	}
}

func TestIntakeResizesTheControlReserveWithoutEvictingSessions(t *testing.T) {
	in, _, _, _ := newTestIntake(t)
	in.SetControlCapacity(ControlCapacity(1))
	for range 18 {
		conn, err := in.DialLink(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
	}
	if _, err := in.DialLink(context.Background()); !errors.Is(err, bridge.ErrEntryBusy) {
		t.Fatalf("admitted beyond a one-node fleet's reserve: %v", err)
	}
	in.SetControlCapacity(ControlCapacity(0))
	if got := in.Stats().ClientsLink; got != 18 {
		t.Fatalf("shrinking the reserve dropped established sessions: %d remain", got)
	}
	in.SetControlCapacity(ControlCapacity(100))
	conn, err := in.DialLink(context.Background())
	if err != nil {
		t.Fatalf("fleet growth did not free more slots: %v", err)
	}
	_ = conn.Close()
}

type stalledControlEntry struct {
	fakeEntry
	started chan struct{}
}

func (e *stalledControlEntry) DialExit(ctx context.Context, _, _ string, _ time.Duration) (net.Conn, error) {
	close(e.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestIntakeCloseCancelsPendingControlDial(t *testing.T) {
	entry := &stalledControlEntry{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in := New(&fakeEntry{}, entry, &fakeFront{}, "~sub-host")
	dialed := make(chan error, 1)
	go func() {
		_, err := in.DialLink(ctx)
		dialed <- err
	}()
	select {
	case <-entry.started:
	case <-time.After(time.Second):
		t.Fatal("the control bridge did not receive the dial")
	}
	closed := make(chan struct{})
	go func() { in.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel the pending control dial")
	}
	if err := <-dialed; !errors.Is(err, context.Canceled) {
		t.Fatalf("pending dial after Close: %v", err)
	}
	if got := in.Stats().ClientsLink; got != 0 {
		t.Fatalf("pending dial left %d control slots occupied", got)
	}
}

type pipeListener struct {
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error   { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

// The first look at the panel's connection always tells the front, also when it says "up" (a front left with a down route
// by an earlier intake).
func TestIntakeTellsTheFrontAtOnce(t *testing.T) {
	in, _, _, f := newTestIntake(t)
	in.syncDown()
	in.syncDown()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.down) != 1 || f.down[0] {
		t.Fatalf("front told %v, want [false] once", f.down)
	}
}

// Serve and Close may race: Close waits for everything Serve started, nothing is started after it (the front hears nothing
// more), and a Serve after Close returns at once and closes its listener (L5).
func TestIntakeServeAndCloseRace(t *testing.T) {
	for range 20 {
		e := &fakeEntry{release: make(chan struct{})}
		f := &fakeFront{}
		in := New(e, e, f, "~sub-host")
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan struct{})
		go func() { in.Serve(ln); close(served) }()
		in.Close()
		f.mu.Lock()
		told := len(f.down)
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		f.mu.Lock()
		if len(f.down) != told {
			t.Fatal("the front was told after Close")
		}
		f.mu.Unlock()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Fatal("Serve did not end after Close")
		}
		close(e.release)
	}
	e := &fakeEntry{release: make(chan struct{})}
	in := New(e, e, &fakeFront{}, "~sub-host")
	in.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	in.Serve(ln)
	if _, err := ln.Accept(); err == nil {
		t.Fatal("a Serve after Close left its listener open")
	}
}

// The per-source and per-network caps of subscriptions apply only once the class is mostly taken (SoftFrom): below that, one
// address may hold more than its share, so a prober cannot switch the name to the site with a few connections (Medium-4).
func TestIntakeSoftCaps(t *testing.T) {
	in, _, _, f := newTestIntake(t)
	in.SetLimits(Limits{Subscriptions: 16, SubPerSource: 2, SubPerNetwork: 3, SoftFrom: 6})
	start := in.accept
	for i := range 6 {
		start(person("198.51.100.1", 10+i)) // one address, far over its cap of 2, while the class is below SoftFrom
		eventually(t, "carried", func() bool { return in.Stats().ClientsSub == uint32(i+1) })
	}
	if f.diverted.Load() != 0 {
		t.Fatal("a connection below SoftFrom went to the site")
	}
	start(person("198.51.100.1", 20)) // at SoftFrom: the caps apply now
	eventually(t, "over its cap at SoftFrom", func() bool { return f.diverted.Load() == 1 && in.Stats().RefusedPerSource == 1 })
	start(person("203.0.113.7", 21)) // another network still gets in
	eventually(t, "another network", func() bool { return in.Stats().ClientsSub == 7 })
}

// A connection over a limit waits up to QueueWait for a place and is carried if one frees; if none does, it goes to the site
// once the wait is over, not before.
func TestIntakeQueuesOverTheLimit(t *testing.T) {
	in, e, _, f := newTestIntake(t)
	in.SetLimits(Limits{Subscriptions: 2, SubPerSource: 10, QueueWait: 300 * time.Millisecond})
	start := in.accept
	start(person("198.51.100.1", 1))
	start(person("198.51.100.2", 2))
	eventually(t, "the class full", func() bool { return in.Stats().ClientsSub == 2 })

	began := time.Now()
	start(person("198.51.100.3", 3))
	eventually(t, "the over-limit connection goes to the site", func() bool { return f.diverted.Load() == 1 })
	if waited := time.Since(began); waited < 250*time.Millisecond {
		t.Fatalf("diverted after %v, before its wait was over", waited)
	}

	start(person("198.51.100.4", 4)) // waits; a place frees while it waits
	time.Sleep(50 * time.Millisecond)
	e.mu.Lock()
	n := len(e.relays)
	e.mu.Unlock()
	if n != 2 {
		t.Fatalf("attached %d before a place freed", n)
	}
	close(e.release) // the two carried ones leave
	eventually(t, "the queued one carried", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return len(e.relays) == 3
	})
	if f.diverted.Load() != 1 {
		t.Fatalf("diverted %d, want only the first over-limit one", f.diverted.Load())
	}
}

func TestIntakeDivertsOverflowWithoutWaiting(t *testing.T) {
	in, e, _, f := newTestIntake(t)
	in.SetLimits(Limits{Subscriptions: 1, SubPerSource: 1, QueueWait: 2 * time.Second})
	in.accept(person("198.51.100.1", 1))
	eventually(t, "the subscription class is full", func() bool { return in.Stats().ClientsSub == 1 })
	for i := range maxSubQueued + 9 {
		in.accept(person("198.51.100.1", i+2))
	}
	if n := f.diverted.Load(); n != 9 {
		t.Fatalf("%d diverted synchronously, want 9", n)
	}
	close(e.release)
	eventually(t, "the bounded queue attached", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return len(e.relays) == 1+maxSubQueued
	})
}
