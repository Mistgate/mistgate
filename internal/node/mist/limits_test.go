package mist

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mist/pipe"
	"github.com/mistgate/mist/session"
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

	// A connection that stays silent is let go soon.
	last := silent[len(silent)-1]
	_ = last.SetReadDeadline(start.Add(8 * time.Second))
	if _, err := last.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a silent connection is still open: %v", err)
	}
}
