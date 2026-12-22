package vless

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/plugin"
)

// countingSite stands in front of the fixture's target and counts the connections held open to it.
func countingSite(t *testing.T, target string) (string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	open := new(atomic.Int32)
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			open.Add(1)
			go func() {
				go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
				_, _ = io.Copy(out, in)
				_ = out.Close()
				open.Add(-1)
			}()
		}
	}()
	return ln.Addr().String(), open
}

// closedByNode says whether the node ended a connection that sent nothing.
func closedByNode(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// Connections to REALITY that never name a key are bounded in number and, before a ClientHello, in time. A person's
// connection is not among them once its key is known.
func TestRealityStrangersAreBounded(t *testing.T) {
	for _, transport := range []string{"tcp", "xhttp"} {
		t.Run(transport, func(t *testing.T) {
			f := newRuntimeFixture(t, false)
			site, open := countingSite(t, f.targetAddr)
			spec := f.spec("node-a", transport)
			spec.Settings = []byte(strings.Replace(string(spec.Settings), f.targetAddr, site, 1))
			cred := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
			if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{cred}); err != nil {
				t.Fatal(err)
			}
			tracker := f.engine.inbounds[spec.ID].connTracker
			const limit = 8
			tracker.mu.Lock()
			tracker.maxStrangers = limit
			tracker.mu.Unlock()

			echo := startEchoServer(t)
			client := newXrayClient(t, spec.Listen.Port, transport, cred.CredID, stringID(cred))
			person := client.dial(t, echo.Addr().String())
			defer person.Close()
			if _, err := exchange(person, payload(100)); err != nil {
				t.Fatal(err)
			}

			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(spec.Listen.Port)))
			var strangers []net.Conn
			dial := func(n int) {
				for range n {
					c, err := net.Dial("tcp", addr)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = c.Close() })
					strangers = append(strangers, c)
				}
			}
			before := open.Load() // the site's connections of the person and of the target probe
			dial(3 * limit)
			waitFor(t, "the strangers past the limit to be closed", func() bool {
				tracker.mu.Lock()
				defer tracker.mu.Unlock()
				return tracker.strangers.Len() == limit && len(tracker.conns) <= limit+2
			})
			waitFor(t, "their connections to the site to end", func() bool { return open.Load() <= before+limit })
			if !closedByNode(strangers[0]) || closedByNode(strangers[len(strangers)-1]) {
				t.Fatal("not the oldest stranger made room")
			}
			if _, err := exchange(person, payload(100)); err != nil {
				t.Fatalf("the person was pushed out: %v", err)
			}

			tracker.mu.Lock()
			tracker.helloWait = 200 * time.Millisecond
			tracker.mu.Unlock()
			dial(1)
			waitFor(t, "a connection without a ClientHello to be closed", func() bool { return closedByNode(strangers[len(strangers)-1]) })
			if _, err := exchange(person, payload(100)); err != nil {
				t.Fatalf("the person was closed by the wait: %v", err)
			}
		})
	}
}
