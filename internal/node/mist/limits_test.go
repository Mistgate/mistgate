package mist

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mist/pipe"
	"github.com/mistgate/mist/session"
	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Connections that have not logged in are bounded per address with room to spare: the eight a device may open at once,
// from several devices behind one address, all get in, also while silent connections from that address fill the limit.
// A logged-in connection is not counted, so no number of newcomers pushes it out.
func TestConnectionsBeforeLoginAreBounded(t *testing.T) {
	r := newRig(t)
	var creds []plugin.UserCred
	var tokens []string
	for _, id := range []string{"phone", "laptop", "router"} {
		c, token := r.issue(t, id)
		creds, tokens = append(creds, c), append(tokens, token)
	}
	r.apply(t, creds...)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(r.spec.Listen.Port)))
	var silent []net.Conn
	flood := func() {
		for range 150 { // more than the listener keeps of them in all
			c, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			silent = append(silent, c)
		}
	}
	flood()
	start := time.Now()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var open []net.Conn
	var dialed atomic.Int32 // the client silently dials again when its connection is closed
	for _, token := range tokens {
		for range 8 {
			client := &http.Client{Transport: r.client.Transport.(*http.Transport).Clone()} // its own TCP connection
			t.Cleanup(client.CloseIdleConnections)
			wg.Go(func() {
				c, err := session.ConnectWith(r.ctx, []session.Path{{Name: "loopback", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
					dialed.Add(1)
					return pipe.Dial(ctx, client, r.url, token)
				}}}, session.Options{RetryBudget: 350 * time.Millisecond})
				if err != nil {
					t.Error("a login was refused:", err)
					return
				}
				t.Cleanup(func() { _ = c.Close() })
				tcp, err := c.DialContext(r.ctx, "tcp", "echo.example.com:443")
				if err != nil {
					t.Error("a session was refused:", err)
					return
				}
				mu.Lock()
				open = append(open, tcp)
				mu.Unlock()
			})
		}
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}

	if n := dialed.Load(); n != 24 {
		t.Fatalf("24 logins took %d dials: a connection was closed on the way", n)
	}

	flood()
	for _, c := range open {
		roundtrip(t, c, "still here")
	}
	if n := dialed.Load(); n != 24 {
		t.Fatalf("a logged-in connection was closed: %d dials", n)
	}

	// A connection that stays silent is let go.
	last := silent[len(silent)-1]
	_ = last.SetReadDeadline(start.Add(20 * time.Second))
	if _, err := last.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a silent connection is still open: %v", err)
	}
}

// A person's dead sites hold dials until they time out. They must not stop another person's dials, and every place
// comes back.
func TestPendingDialsAreSharedOut(t *testing.T) {
	r := newRig(t)
	a, _ := r.issue(t, "a")
	b, _ := r.issue(t, "b")
	b.UserID = "someone else"
	stuck := &stuckEgress{testEgress: r.out, release: make(chan struct{})}
	r.e.env.Egress = func(string) (engine.Egress, error) { return stuck, nil }
	r.apply(t, a, b)
	in := r.e.inbounds[r.spec.ID]
	first, second := in.idx.Load().byID["a"].principal, in.idx.Load().byID["b"].principal

	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	var wg sync.WaitGroup
	for range pendingPerPerson {
		wg.Go(func() { _, _ = in.dial(ctx, first, "tcp", "dead.example.com:443") })
	}
	waitFor(t, func() bool { return stuck.waiting.Load() == pendingPerPerson })
	if _, err := in.dial(r.ctx, first, "tcp", "echo.example.com:443"); !errors.Is(err, errRefused) {
		t.Fatalf("a dial over the person's share: %v", err)
	}
	c, err := in.dial(r.ctx, second, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal("one person's dead sites stop another:", err)
	}
	_ = c.Close()

	cancel()
	close(stuck.release)
	wg.Wait()
	waitFor(t, func() bool {
		r.e.pending.mu.Lock()
		defer r.e.pending.mu.Unlock()
		return r.e.pending.total == 0 && len(r.e.pending.people) == 0
	})
}

type stuckEgress struct {
	*testEgress
	waiting atomic.Int32
	release chan struct{}
}

func (s *stuckEgress) TCP(addr string) (net.Conn, error) {
	if addr == "dead.example.com:443" {
		s.waiting.Add(1)
		<-s.release
		return nil, errors.New("timed out")
	}
	return s.testEgress.TCP(addr)
}

func waitFor(t *testing.T, ready func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ready(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
	}
}

func (r *rig) session(token string, streams int) (*session.Client, error) {
	client := &http.Client{Transport: r.client.Transport.(*http.Transport).Clone()} // its own TCP connection
	c, err := session.ConnectWith(r.ctx, []session.Path{{Name: "loopback", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
		return pipe.Dial(ctx, client, r.url, token)
	}}}, session.Options{RetryBudget: 350 * time.Millisecond, MaxStreams: streams})
	if err != nil {
		client.CloseIdleConnections()
	}
	return c, err
}

// A router asks for 256 streams and may open all of them at once. A client that does not ask keeps 64.
func TestRouterFillsItsSessionAtOnce(t *testing.T) {
	r := newRig(t)
	a, token := r.issue(t, "router")
	r.apply(t, a)
	plain, err := r.session(token, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if n := plain.Stats().StreamLimit; n != 64 {
		t.Fatalf("a client that asks for nothing got %d streams", n)
	}
	router, err := r.session(token, 256)
	if err != nil {
		t.Fatal(err)
	}
	defer router.Close()
	var wg sync.WaitGroup
	for range 256 {
		wg.Go(func() {
			c, err := router.DialContext(r.ctx, "tcp", "echo.example.com:443")
			if err != nil {
				t.Error(err)
				return
			}
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			if _, err := c.Write([]byte{1}); err != nil {
				t.Error(err)
			} else if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := router.Stats().Streams; n != 256 {
		t.Fatalf("%d streams are open", n)
	}
}

// All devices of one person together leave sessions for the others.
func TestOnePersonLeavesSessionsForOthers(t *testing.T) {
	r := newRig(t)
	var creds []plugin.UserCred
	var tokens []string
	for i := range 5 {
		c, token := r.issue(t, "device"+strconv.Itoa(i))
		creds, tokens = append(creds, c), append(tokens, token)
	}
	other, otherToken := r.issue(t, "other")
	other.UserID = "someone else"
	r.apply(t, append(creds, other)...)
	open := 0
	for _, token := range tokens {
		for range 8 {
			c, err := r.session(token, 0)
			if err != nil {
				if !errors.Is(err, session.ErrCapacity) {
					t.Fatal(err)
				}
				continue
			}
			defer c.Close()
			open++
		}
	}
	if open != 32 {
		t.Fatalf("one person has %d sessions", open)
	}
	c, err := r.session(otherToken, 0)
	if err != nil {
		t.Fatal("another person is refused:", err)
	}
	_ = c.Close()
}

// A home with more devices than one device has sessions loses its line. Every session waits for its return.
func TestHomeReturnsAfterLosingItsLine(t *testing.T) {
	r := newRig(t)
	const devices = 12
	var creds []plugin.UserCred
	var tokens []string
	for i := range devices {
		c, token := r.issue(t, "device"+strconv.Itoa(i))
		creds, tokens = append(creds, c), append(tokens, token)
	}
	r.apply(t, creds...)
	var mu sync.Mutex
	var lines []net.Conn
	back := make(chan struct{})
	var streams []net.Conn
	for _, token := range tokens {
		var opened atomic.Bool
		c, err := session.ConnectWith(r.ctx, []session.Path{{Name: "loopback", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
			if opened.Swap(true) {
				select {
				case <-back:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			tr := r.client.Transport.(*http.Transport).Clone()
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				line, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err == nil {
					mu.Lock()
					lines = append(lines, line)
					mu.Unlock()
				}
				return line, err
			}
			return pipe.Dial(ctx, &http.Client{Transport: tr}, r.url, token)
		}}}, session.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		s, err := c.DialContext(r.ctx, "tcp", "echo.example.com:443")
		if err != nil {
			t.Fatal(err)
		}
		roundtrip(t, s, "before")
		streams = append(streams, s)
	}
	mu.Lock()
	for _, line := range lines {
		_ = line.Close()
	}
	mu.Unlock()
	time.Sleep(300 * time.Millisecond) // the node notices that all of them are gone
	close(back)
	for i, s := range streams {
		_ = s.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := s.Write([]byte{1}); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
		if _, err := io.ReadFull(s, make([]byte, 1)); err != nil {
			t.Fatalf("device %d: %v", i, err)
		}
	}
}

// Four full sessions are the share of one person; the next stream from any of their devices is refused.
func TestOnePersonsStreamsAreBounded(t *testing.T) {
	r := newRig(t)
	var creds []plugin.UserCred
	var tokens []string
	for i := range 5 {
		c, token := r.issue(t, "device"+strconv.Itoa(i))
		creds, tokens = append(creds, c), append(tokens, token)
	}
	other, otherToken := r.issue(t, "other")
	other.UserID = "someone else"
	r.apply(t, append(creds, other)...)
	open := func(token string) int {
		t.Helper()
		c, err := r.session(token, 256)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		for n := 0; ; n++ {
			if _, err := c.DialContext(r.ctx, "tcp", "echo.example.com:443"); errors.Is(err, session.ErrCapacity) {
				return n
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
	total := 0
	for _, token := range tokens {
		total += open(token)
	}
	if total != 1024 {
		t.Fatalf("one person holds %d streams", total)
	}
	if n := open(otherToken); n != 256 {
		t.Fatalf("another person opens %d streams", n)
	}
}

// The node closes a person's quietest UDP session to make room for a new one. Its stream ends, the rest of the session
// goes on, and the stream's place is free again.
func TestUDPSessionClosedByTheNode(t *testing.T) {
	r := newRig(t)
	a, token := r.issue(t, "a")
	limited := egress.NewUDPLimit(2).Wrap(r.out)
	r.e.env.Egress = func(string) (engine.Egress, error) { return limited, nil }
	r.apply(t, a)
	c := r.connect(t, token)
	open := func(text string) net.Conn {
		t.Helper()
		s, err := c.DialContext(r.ctx, "udp", "192.0.2.1:53")
		if err != nil {
			t.Fatal(err)
		}
		roundtrip(t, s, text)
		return s
	}
	quiet, busy := open("one"), open("two")
	roundtrip(t, busy, "again")
	third := open("three")

	_ = quiet.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := quiet.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("the closed session's stream: %v", err)
	}
	roundtrip(t, busy, "still here")
	roundtrip(t, third, "and here")
	waitFor(t, func() bool { return c.Stats().Streams == 2 })
	if s := c.Stats(); !s.Connected || s.Epoch != 1 {
		t.Fatalf("the session was disturbed: %+v", s)
	}
}

// A node carries extra streams according to its memory. When they run out, ordinary clients still get their 64.
func TestSmallNodeKeepsOrdinaryClients(t *testing.T) {
	if n := extraStreams(614 << 20); n != 818 { // cmd/mistgate-node/unit.go: a node with 1 GiB
		t.Fatalf("1 GiB carries %d extra streams", n)
	}
	if n := extraStreams(math.MaxInt64); n != 64*192 {
		t.Fatalf("no limit gives %d extra streams", n)
	}
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(600 << 20)) // 800 extra streams, 400 of them for one person
	r := newRig(t)
	var creds []plugin.UserCred
	var tokens []string
	for i, user := range []string{"first", "first", "first", "second", "second", "second", "ordinary", "router"} {
		c, token := r.issue(t, "device"+strconv.Itoa(i))
		c.UserID = user
		creds, tokens = append(creds, c), append(tokens, token)
	}
	r.apply(t, creds...)
	for i, want := range []struct{ ask, get int }{
		{256, 256}, {256, 256}, {256, 64 + 16}, {256, 256}, {256, 256}, {256, 64 + 16}, {0, 64}, {256, 64},
	} {
		c, err := r.session(tokens[i], want.ask)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		n := 0
		for ; err == nil; n++ {
			_, err = c.DialContext(r.ctx, "tcp", "echo.example.com:443")
		}
		if n--; n != want.get || !errors.Is(err, session.ErrCapacity) {
			t.Fatalf("session %d opened %d streams, want %d: %v", i, n, want.get, err)
		}
	}
}
