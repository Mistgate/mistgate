package vless

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	xtlsreality "github.com/xtls/reality"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet/reality"
)

// realityPair is the server's config, with a running target, and the config of a client it lets in.
func realityPair(t *testing.T) (*xtlsreality.Config, *reality.Config) {
	t.Helper()
	f := newRuntimeFixture(t, false)
	privateKey, err := base64.RawURLEncoding.DecodeString(testPrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := base64.RawURLEncoding.DecodeString(testPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	shortID, _ := hex.DecodeString("6ba85179")
	shortID = append(shortID, make([]byte, 8-len(shortID))...)
	server := (&reality.Config{
		Type: "tcp", Dest: f.targetAddr, ServerNames: []string{"localhost"}, PrivateKey: privateKey, ShortIds: [][]byte{shortID},
	}).GetREALITYConfig()
	return server, &reality.Config{Fingerprint: "chrome", ServerName: "localhost", PublicKey: publicKey, ShortId: shortID, SpiderX: "/"}
}

// The listener of the vendored REALITY (third_party/reality/MISTGATE.md, "The listener") takes handshakes in goroutines and hands
// the finished ones to Accept. When the inner listener fails, a handshake that finishes afterwards must neither send on a closed
// channel (a data race the race detector reports) nor leave its connection open.
func TestRealityListenerCloseWhileHandshakesFinish(t *testing.T) {
	server, client := realityPair(t)

	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	l := xtlsreality.NewListener(inner, server)
	dest := xnet.TCPDestination(xnet.LocalHostIP, xnet.Port(inner.Addr().(*net.TCPAddr).Port))
	// A connection that does not come up after the inner listener is closed is no fault of the listener: one its accept loop
	// had not taken yet waits in the kernel's queue, and the close resets it. Before the close every connection must come up.
	var innerClosed atomic.Bool
	failed := func(format string, args ...any) {
		if innerClosed.Load() {
			t.Logf(format, args...)
		} else {
			t.Errorf(format, args...)
		}
	}
	dial := func() net.Conn {
		raw, err := net.Dial("tcp", inner.Addr().String())
		if err != nil {
			failed("%v", err)
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := reality.UClient(raw, client, ctx, dest)
		if err != nil {
			failed("REALITY handshake: %v", err)
			_ = raw.Close()
			return nil
		}
		return c
	}

	// A handshake finished while somebody accepts is delivered.
	accepted := make(chan net.Conn, 1)
	go func() { c, _ := l.Accept(); accepted <- c }()
	first := dial()
	if first == nil {
		return
	}
	defer first.Close()
	select {
	case c := <-accepted:
		if c == nil {
			t.Fatal("Accept returned no connection for a finished handshake")
		}
		_ = c.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("Accept did not deliver a finished handshake")
	}

	// Nobody accepts any more: handshakes finish and wait to be handed over while the inner listener fails. It fails once half
	// of them are over, not after a fixed pause (which on a busy machine under the race detector can pass before any is), so
	// some handshakes surely end before the close and others may end after it.
	const n = 12
	conns := make([]net.Conn, n)
	over := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i := range conns {
		wg.Add(1)
		go func() { defer wg.Done(); conns[i] = dial(); over <- struct{}{} }()
	}
	for range n / 2 {
		<-over
	}
	innerClosed.Store(true)
	_ = inner.Close()
	wg.Wait()

	// Every connection the listener never delivered is closed by it, whichever side of the close its handshake ended on.
	for i, c := range conns {
		if c == nil {
			continue
		}
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil || strings.Contains(err.Error(), "timeout") {
			t.Errorf("connection %d is still open after the listener failed: %v", i, err)
		}
		_ = c.Close()
	}
	for range 3 {
		if c, err := l.Accept(); c != nil || err == nil {
			t.Fatalf("Accept after the failure = (%v, %v), want the listener's error", c, err)
		}
	}

	// Neither the accept loop nor a handshake goroutine is left behind.
	deadline := time.Now().Add(10 * time.Second)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, "reality.NewListener.func") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines of the REALITY listener are still running:\n%s", stacks)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// outOfFiles is what Accept returns while the process has no free descriptor.
var outOfFiles error = &net.OpError{Op: "accept", Net: "tcp", Err: syscall.EMFILE}

// failingListener answers its first Accepts with errs (nil is a connection), then accepts from the listener inside, or fails
// with last. After Close it fails with net.ErrClosed.
type failingListener struct {
	net.Listener
	errs   []error
	last   error
	closed atomic.Bool
	calls  []time.Time // only for reading after the accept loop ended
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.calls = append(l.calls, time.Now())
	if l.closed.Load() {
		return nil, net.ErrClosed
	}
	if len(l.errs) > 0 {
		err := l.errs[0]
		l.errs = l.errs[1:]
		if err == nil {
			c, peer := net.Pipe()
			_ = peer.Close()
			return c, nil
		}
		return nil, err
	}
	if l.last != nil {
		return nil, l.last
	}
	return l.Listener.Accept()
}

func (l *failingListener) Close() error {
	l.closed.Store(true)
	if l.Listener == nil {
		return nil
	}
	return l.Listener.Close()
}

// A moment without free descriptors must not leave an open port where nobody is let in any more.
func TestRealityListenerOutlivesTransientAcceptErrors(t *testing.T) {
	server, client := realityPair(t)
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := xtlsreality.NewListener(&failingListener{Listener: inner, errs: []error{outOfFiles, outOfFiles, outOfFiles}}, server)
	defer l.Close()
	type result struct {
		c   net.Conn
		err error
	}
	accepted := make(chan result, 1)
	go func() { c, err := l.Accept(); accepted <- result{c, err} }()

	raw, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	dest := xnet.TCPDestination(xnet.LocalHostIP, xnet.Port(inner.Addr().(*net.TCPAddr).Port))
	if _, err := reality.UClient(raw, client, ctx, dest); err != nil {
		t.Fatalf("REALITY handshake after transient accept errors: %v", err)
	}
	select {
	case r := <-accepted:
		if r.err != nil {
			t.Fatalf("Accept after transient errors = %v, want the connection", r.err)
		}
		_ = r.c.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("Accept did not deliver the connection")
	}
}

// Errors in a row are waited out with pauses that double from 5 ms to a second: no busy loop. A connection between them starts
// the pauses from 5 ms again.
func TestRealityListenerPauses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		permanent := errors.New("the socket is gone")
		inner := &failingListener{last: permanent}
		for range 10 {
			inner.errs = append(inner.errs, outOfFiles)
		}
		inner.errs = append(inner.errs, nil, outOfFiles)
		l := xtlsreality.NewListener(inner, &xtlsreality.Config{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("no target") // ends the handshake of the connection
		}})
		if c, err := l.Accept(); c != nil || err != permanent {
			t.Fatalf("Accept = (%v, %v), want %v", c, err, permanent)
		}
		var got []time.Duration
		for i := 1; i < len(inner.calls); i++ {
			got = append(got, inner.calls[i].Sub(inner.calls[i-1]))
		}
		const ms = time.Millisecond
		want := []time.Duration{5 * ms, 10 * ms, 20 * ms, 40 * ms, 80 * ms, 160 * ms, 320 * ms, 640 * ms, time.Second, time.Second, 0, 5 * ms}
		if !slices.Equal(got, want) {
			t.Fatalf("pauses = %v, want %v", got, want)
		}
	})
}

// Close during a pause returns at once and ends the accept loop at once: a goroutine left behind fails the bubble.
func TestRealityListenerCloseEndsAPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := &failingListener{last: outOfFiles}
		l := xtlsreality.NewListener(inner, &xtlsreality.Config{})
		time.Sleep(1500 * time.Millisecond) // inside the first pause of a second (1275 ms to 2275 ms)
		start := time.Now()
		for range 2 {
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if c, err := l.Accept(); c != nil || !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Accept after Close = (%v, %v), want net.ErrClosed", c, err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("the listener ended %v after Close, want at once", waited)
		}
		if !inner.closed.Load() {
			t.Fatal("Close left the inner listener open")
		}
	})
}

// A closed inner listener and an error that is not transient end the listener with that error, without another try.
func TestRealityListenerEndsOnAPermanentError(t *testing.T) {
	for _, want := range []error{
		&net.OpError{Op: "accept", Net: "tcp", Err: net.ErrClosed},
		&net.OpError{Op: "accept", Net: "tcp", Err: syscall.EINVAL},
	} {
		synctest.Test(t, func(t *testing.T) {
			inner := &failingListener{last: want}
			l := xtlsreality.NewListener(inner, &xtlsreality.Config{})
			for range 3 {
				if c, err := l.Accept(); c != nil || err != want {
					t.Fatalf("Accept = (%v, %v), want %v", c, err, want)
				}
			}
			if len(inner.calls) != 1 {
				t.Fatalf("the inner listener was asked %d times, want once", len(inner.calls))
			}
		})
	}
}
