package trusttunnel

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/plugin"
)

func healthOf(e *eng, id string) plugin.EngineHealth {
	for _, health := range e.Health() {
		if health.InboundID == id {
			return health
		}
	}
	return plugin.EngineHealth{}
}

// A UDP socket that dies takes HTTP/3 only: the inbound stays RUNNING and says why, TCP and its tunnels go on, a try that
// fails changes the reason, and HTTP/3 comes back by itself once the port can be had.
func TestHTTP3SocketDeathLeavesTCPAndListensAgain(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
	backend := echoBackend(t)
	ts := defaultTimings
	ts.h3Retry = 200 * time.Millisecond // long enough to take the port before the first try
	h := newH3Harness(t, []plugin.UserCred{alice.cred}, &testEgress{tcpAddr: backend.listener.Addr().String()}, ts)
	response, writer := newHTTP2Client(t, h.addr).connect(t, "example.com:80", authValue(t, alice), true)
	defer writer.Close()
	exchange(t, writer, response.Body, "before")
	limiter := h.in.h3Anonymous

	// quic-go sees what it sees on a read error: its transport closes, and Accept says net.ErrClosed as after a stop.
	if err := h.in.h3Ln.Close(); err != nil {
		t.Fatal(err)
	}
	taken, err := net.ListenPacket("udp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	waitFor(t, 5*time.Second, func() bool {
		got := healthOf(h.e, h.spec.ID)
		return got.State == plugin.RunRunning && strings.HasPrefix(got.Detail, "http/3: listen udp")
	})
	exchange(t, writer, response.Body, "while down")
	if got := statusOf(t, newHTTP2Client(t, h.addr), "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("a new TCP connection while HTTP/3 is down: %d", got.StatusCode)
	}

	_ = taken.Close()
	waitFor(t, 10*time.Second, func() bool { return healthOf(h.e, h.spec.ID).Detail == "" })
	if got := newHTTP3Client(t, h.addr).status(t, "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("HTTP/3 after it came back: %d", got.StatusCode)
	}
	exchange(t, writer, response.Body, "after")
	h.e.mu.Lock()
	defer h.e.mu.Unlock()
	if h.e.inbounds[h.spec.ID] != h.in || h.in.h3Anonymous != limiter {
		t.Fatal("the retry replaced the inbound or the limiter that running handlers read")
	}
}

// Only the accept loop ends here: the transport and its socket still hold the port, and have to be closed before the new
// listen.
func TestHTTP3ListenerDeathClosesTheOldSocketBeforeListeningAgain(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
	ts := defaultTimings
	ts.h3Retry = 20 * time.Millisecond
	h := newH3Harness(t, []plugin.UserCred{alice.cred}, nil, ts)
	old := h.in.h3Listener
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool {
		h.e.mu.Lock()
		current := h.in.h3Listener
		h.e.mu.Unlock()
		return current != old && healthOf(h.e, h.spec.ID).Detail == ""
	})
	if got := healthOf(h.e, h.spec.ID); got.State != plugin.RunRunning {
		t.Fatalf("state = %v", got.State)
	}
	if got := newHTTP3Client(t, h.addr).status(t, "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("HTTP/3 after it came back: %d", got.StatusCode)
	}
}

func TestHTTP3RetryEndsWithTheInbound(t *testing.T) {
	for name, end := range map[string]func(context.Context, *eng) error{
		"remove": func(ctx context.Context, e *eng) error { return e.Remove(ctx, "de1") },
		"close":  func(ctx context.Context, e *eng) error { return e.Close(ctx) },
	} {
		t.Run(name, func(t *testing.T) {
			alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
			ts := defaultTimings
			ts.h3Retry = time.Hour // the wait never ends by itself
			h := newH3Harness(t, []plugin.UserCred{alice.cred}, nil, ts)
			done := h.in.h3ServeDone
			_ = h.in.h3Listener.Close()
			waitFor(t, 5*time.Second, func() bool { return strings.HasPrefix(healthOf(h.e, h.spec.ID).Detail, "http/3: ") })
			select {
			case <-done:
				t.Fatal("the HTTP/3 goroutine left while the inbound runs")
			default:
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := end(ctx, h.e); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("the HTTP/3 goroutine still waits for its retry")
			}
			udp, err := net.ListenPacket("udp", h.addr)
			if err != nil {
				t.Fatalf("the UDP port was not freed: %v", err)
			}
			_ = udp.Close()
		})
	}
}

// A dead TCP listener under a live HTTP/3 fails the inbound; Apply listens on TCP again and leaves QUIC alone.
func TestApplyBringsTCPBackAloneUnderLiveHTTP3(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
	bob := makeCredential(t, "bob", "bob", "person-bob", 0, 0)
	backend := echoBackend(t)
	h := newH3Harness(t, []plugin.UserCred{alice.cred, bob.cred}, &testEgress{tcpAddr: backend.listener.Addr().String()}, timings{})
	client := newHTTP3Client(t, h.addr)
	client.useSingleConnection(t)
	response, writer := client.connect(t, "example.com:80", authValue(t, alice), true)
	defer writer.Close()
	exchange(t, writer, response.Body, "before")
	server := h.in.srv
	killTCP := func() {
		t.Helper()
		_ = h.in.ln.Close()
		waitFor(t, 5*time.Second, func() bool { return healthOf(h.e, h.spec.ID).State == plugin.RunFailed })
	}
	apply := func() error {
		report, err := h.e.Apply(context.Background(), h.spec, []plugin.UserCred{alice.cred})
		if report.Restarted {
			t.Fatal("listening on TCP again is reported as a restart")
		}
		return err
	}

	killTCP()
	taken, err := net.Listen("tcp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if err := apply(); err == nil || !strings.Contains(err.Error(), "listen tcp") {
		t.Fatalf("Apply with the port taken = %v", err)
	}
	if got := healthOf(h.e, h.spec.ID); got.State != plugin.RunFailed || !strings.HasPrefix(got.Detail, "listen tcp") {
		t.Fatalf("health with the port taken = %+v", got)
	}
	exchange(t, writer, response.Body, "while down")
	// Bob was left out of that Apply: HTTP/3 goes on serving, so it must not serve him.
	if got := newHTTP3Client(t, h.addr).status(t, "_check", authValue(t, bob)); got.StatusCode != http.StatusNotFound {
		t.Fatalf("a removed credential over HTTP/3 = %d", got.StatusCode)
	}

	_ = taken.Close()
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	if got := healthOf(h.e, h.spec.ID); got.State != plugin.RunRunning || got.Detail != "" {
		t.Fatalf("health after TCP came back = %+v", got)
	}
	if h.e.inbounds[h.spec.ID] != h.in || h.in.srv != server {
		t.Fatal("TCP alone was down and the inbound was rebuilt")
	}
	exchange(t, writer, response.Body, "after")
	if got := statusOf(t, newHTTP2Client(t, h.addr), "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("TCP after it came back: %d", got.StatusCode)
	}

	killTCP() // the new listener is watched like the first
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.e.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestHTTP3DeathWhileTCPIsDownRebuildsBoth(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
	ts := defaultTimings
	ts.h3Retry = time.Hour // only Apply brings anything back here
	h := newH3Harness(t, []plugin.UserCred{alice.cred}, nil, ts)
	_ = h.in.ln.Close()
	waitFor(t, 5*time.Second, func() bool { return healthOf(h.e, h.spec.ID).State == plugin.RunFailed })
	reason := healthOf(h.e, h.spec.ID).Detail
	_ = h.in.h3Ln.Close()
	waitFor(t, 5*time.Second, func() bool {
		h.in.mu.Lock()
		defer h.in.mu.Unlock()
		return h.in.h3Err != ""
	})
	if got := healthOf(h.e, h.spec.ID); got.State != plugin.RunFailed || got.Detail != reason {
		t.Fatalf("health = %+v, want FAILED with the TCP reason %q", got, reason)
	}

	if _, err := h.e.Apply(context.Background(), h.spec, []plugin.UserCred{alice.cred}); err != nil {
		t.Fatal(err)
	}
	if h.e.inbounds[h.spec.ID] == h.in {
		t.Fatal("HTTP/3 was dead and only TCP was brought back")
	}
	if got := healthOf(h.e, h.spec.ID); got.State != plugin.RunRunning || got.Detail != "" {
		t.Fatalf("health after the rebuild = %+v", got)
	}
	if got := newHTTP3Client(t, h.addr).status(t, "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("HTTP/3 after the rebuild: %d", got.StatusCode)
	}
}

func TestApplyRebuildsADeadTCPListenerAndLeavesTheNeighbour(t *testing.T) {
	alice := makeCredential(t, "alice", "alice", "person-alice", 0, 0)
	backend := echoBackend(t)
	h := newHarness(t, []plugin.UserCred{alice.cred}, &testEgress{tcpAddr: backend.listener.Addr().String()}, timings{})
	other := testSpec(reservePort(t))
	other.ID = "de2"
	if _, err := h.e.Apply(context.Background(), other, []plugin.UserCred{alice.cred}); err != nil {
		t.Fatal(err)
	}
	neighbour := h.e.inbounds[other.ID]
	response, writer := newHTTP2Client(t, neighbour.ln.Addr().String()).connect(t, "example.com:80", authValue(t, alice), true)
	defer writer.Close()
	exchange(t, writer, response.Body, "before")

	_ = h.in.ln.Close()
	waitFor(t, 5*time.Second, func() bool { return healthOf(h.e, h.spec.ID).State == plugin.RunFailed })
	if got := healthOf(h.e, other.ID); got.State != plugin.RunRunning {
		t.Fatalf("the neighbour = %+v", got)
	}
	if _, err := h.e.Apply(context.Background(), h.spec, []plugin.UserCred{alice.cred}); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(t, newHTTP2Client(t, h.addr), "_check", authValue(t, alice)); got.StatusCode != http.StatusOK {
		t.Fatalf("the inbound after Apply: %d", got.StatusCode)
	}
	if h.e.inbounds[other.ID] != neighbour {
		t.Fatal("the neighbour was replaced")
	}
	exchange(t, writer, response.Body, "after")
}
