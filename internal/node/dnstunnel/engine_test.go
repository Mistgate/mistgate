package dnstunnel

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/engine/enginetest"
	"github.com/mistgate/mistgate/internal/plugin"
)

// A device with the fork's facade client reaches the internet through the engine: the bytes come back, they are counted
// once each way, its DNS queries are answered with the node's resolvers, and the engine reports its session.
func TestEchoThroughFacadeClient(t *testing.T) {
	h := newHarness(t)
	alice := makeCred(t, "alice", 1)
	h.apply(alice)
	client := h.client(alice)

	conn := dial(t, client)
	payload := bytes.Repeat([]byte("dns tunnel "), 200) // 2200 bytes: more than one query
	roundTrip(t, conn, payload)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	answer, err := client.ResolveDNS(ctx, dnsQuery("www.example.org"))
	if err != nil || len(answer) < 12 || answer[2]&0x80 == 0 {
		t.Fatalf("ResolveDNS = %x, %v", answer, err)
	}

	if got := h.out.dialedAddrs(); len(got) != 1 || got[0] != "echo.example.com:80" {
		t.Fatalf("the egress was asked for %v, want the name the device chose, once", got)
	}
	h.out.mu.Lock()
	queried := append([]string(nil), h.out.queried...)
	h.out.mu.Unlock()
	if len(queried) != 1 || queried[0] != "192.0.2.53:53" {
		t.Fatalf("the DNS query went to %v, want the node's resolver with port 53", queried)
	}
	c := h.collect()
	if len(c.Sessions) != 1 || c.Sessions[0].CredID != "alice" || c.Sessions[0].InboundID != "dns1" {
		t.Fatalf("sessions = %+v, want alice's one", c.Sessions)
	}
	enginetest.HostClock(t, h.e)
	up, down := totals(c)
	// the echo's bytes, plus the DNS query up and its answer down
	if up < uint64(len(payload)) || down < uint64(len(payload)) || up > uint64(len(payload))+64 || down > uint64(len(payload))+128 {
		t.Fatalf("traffic up/down = %d/%d for a %d byte echo and one DNS query", up, down, len(payload))
	}
	if h.echo.received.Load() != uint64(len(payload)) {
		t.Fatalf("the internet got %d bytes, want %d", h.echo.received.Load(), len(payload))
	}
}

// Replacing the devices of a running inbound does not touch the sessions of the devices that stay; the one that left loses
// its connections, and a new one connects. Nothing restarts.
func TestCredentialReplacementKeepsOtherSessions(t *testing.T) {
	h := newHarness(t)
	alice, bob, carol := makeCred(t, "alice", 1), makeCred(t, "bob", 20), makeCred(t, "carol", 40)
	h.apply(alice, bob)
	aliceConn := dial(t, h.client(alice))
	bobConn := dial(t, h.client(bob))
	roundTrip(t, aliceConn, []byte("alice before"))
	roundTrip(t, bobConn, []byte("bob before"))
	if h.echo.open.Load() != 2 {
		t.Fatalf("open connections on the internet = %d, want 2", h.echo.open.Load())
	}

	in := h.e.inbounds["dns1"]
	srvBefore, aliceState := in.srv, in.idx.Load().byID["alice"]
	report, err := h.e.Apply(context.Background(), h.spec(true), credsOf(alice, carol)) // bob out, carol in
	if err != nil {
		t.Fatal(err)
	}
	if report.Restarted || report.CredCount != 2 {
		t.Fatalf("report = %+v, want the same inbound with two credentials", report)
	}
	if in2 := h.e.inbounds["dns1"]; in2 != in || in2.srv != srvBefore || in2.idx.Load().byID["alice"] != aliceState {
		t.Fatal("the inbound, its server or alice's state was replaced")
	}

	waitFor(t, "bob's connection to the internet to close", 5*time.Second, func() bool { return h.echo.open.Load() == 1 })
	roundTrip(t, aliceConn, []byte("alice after")) // alice's session is whole
	roundTrip(t, dial(t, h.client(carol)), []byte("carol"))
	c := h.collect()
	have := map[string]bool{}
	for _, s := range c.Sessions {
		have[s.CredID] = true
	}
	if have["bob"] || !have["alice"] || !have["carol"] {
		t.Fatalf("sessions = %+v, want alice and carol", c.Sessions)
	}
	if bobTraffic := trafficOf(c, "bob"); bobTraffic == 0 {
		t.Fatalf("bob's traffic before he left was lost: %+v", c.Traffic)
	}
}

func trafficOf(c engine.Collected, id string) uint64 {
	var n uint64
	for _, tr := range c.Traffic {
		if tr.CredID == id {
			n += tr.Up + tr.Down
		}
	}
	return n
}

// Kick closes the sessions of a device at once: right after it returns the session is gone and the connection to the
// internet is closed, and what the device sends next is not carried.
func TestKickClosesTheSessionAtOnce(t *testing.T) {
	h := newHarness(t)
	alice, bob := makeCred(t, "alice", 1), makeCred(t, "bob", 20)
	h.apply(alice, bob)
	aliceConn, bobConn := dial(t, h.client(alice)), dial(t, h.client(bob))
	roundTrip(t, aliceConn, []byte("hello"))
	roundTrip(t, bobConn, []byte("hello"))

	n, err := h.e.Kick(context.Background(), []string{"alice", "nobody"})
	if err != nil || n != 1 {
		t.Fatalf("Kick = %d, %v, want 1", n, err)
	}
	// the session table, at once
	for _, s := range h.collect().Sessions {
		if s.CredID == "alice" {
			t.Fatal("alice's session is still listed right after Kick")
		}
	}
	waitFor(t, "alice's connection to the internet to close", 2*time.Second, func() bool { return h.echo.open.Load() == 1 })
	// the next request of the device finds no session: nothing comes back
	_ = aliceConn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	_, _ = aliceConn.Write([]byte("after the kick"))
	buf := make([]byte, 64)
	if n, err := aliceConn.Read(buf); n > 0 {
		t.Fatalf("a kicked device got %q back", buf[:n])
	} else if err == nil {
		t.Fatal("read returned nothing and no error")
	}
	roundTrip(t, bobConn, []byte("bob is untouched"))
}

// Whatever the devices move, the sum of Collect is what crossed the egress, each byte once, also for a device that was
// removed (its tail is handed out once) and across several Collect calls.
func TestCollectTotalsAddUp(t *testing.T) {
	h := newHarness(t)
	alice, bob := makeCred(t, "alice", 1), makeCred(t, "bob", 20)
	h.apply(alice, bob)
	aliceConn, bobConn := dial(t, h.client(alice)), dial(t, h.client(bob))

	var up, down uint64
	take := func() {
		u, d := totals(h.collect())
		up += u
		down += d
	}
	roundTrip(t, aliceConn, bytes.Repeat([]byte("a"), 3000))
	take()
	roundTrip(t, bobConn, bytes.Repeat([]byte("b"), 1700))
	roundTrip(t, aliceConn, bytes.Repeat([]byte("c"), 900))
	// bob leaves with traffic that was not collected
	if _, err := h.e.Apply(context.Background(), h.spec(true), credsOf(alice)); err != nil {
		t.Fatal(err)
	}
	take()
	// The writer of a chunk counts it after the write, when the reader may already have it: wait for the last ones.
	const sent = 3000 + 1700 + 900
	for end := time.Now().Add(5 * time.Second); (up < sent || down < sent || h.echo.sent.Load() < sent) && time.Now().Before(end); take() {
		time.Sleep(10 * time.Millisecond)
	}
	take() // nothing new: the deltas were handed out once
	if up != sent || down != sent {
		t.Fatalf("Collect summed to up/down = %d/%d, want %d/%d (what crossed the egress: %d received, %d sent)", up, down, sent, sent, h.echo.received.Load(), h.echo.sent.Load())
	}
	if h.echo.received.Load() != sent || h.echo.sent.Load() != sent {
		t.Fatalf("the internet saw %d/%d bytes, want %d each way", h.echo.received.Load(), h.echo.sent.Load(), sent)
	}
}

// A destination the egress refuses is refused to the device, nothing is counted, and the engine goes on.
func TestEgressRefusal(t *testing.T) {
	h := newHarness(t)
	alice := makeCred(t, "alice", 1)
	h.apply(alice)
	client := h.client(alice)
	h.out.setErr(egress.ErrBlocked)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if conn, err := client.DialContext(ctx, "tcp", "echo.example.com:80"); err == nil {
		_ = conn.Close()
		t.Fatal("a destination the egress refuses was reached")
	}
	if got := h.echo.received.Load(); got != 0 || h.echo.open.Load() != 0 {
		t.Fatalf("the internet was reached (%d bytes, %d connections)", got, h.echo.open.Load())
	}
	if up, down := totals(h.collect()); up != 0 || down != 0 {
		t.Fatalf("traffic up/down = %d/%d for a refused destination", up, down)
	}
	// the refusal is per destination: the same device connects once the egress lets it
	h.out.setErr(nil)
	roundTrip(t, dial(t, client), []byte("now it works"))
}

// An egress the node does not have (warp without a WARP configuration) fails the inbound, it does not fall back to direct.
func TestEgressUnavailableFailsTheInbound(t *testing.T) {
	h := newHarness(t)
	spec := h.spec(true)
	spec.Egress = "warp"
	if _, err := h.e.Apply(context.Background(), spec, nil); err == nil {
		t.Fatal("an inbound with an unavailable egress was applied")
	}
	if got := h.e.Health(); len(got) != 1 || got[0].State != plugin.RunFailed {
		t.Fatalf("health = %+v, want the inbound failed", got)
	}
	if h.e.ServerPublicKey() != "" {
		t.Fatal("a key was made for an inbound that could not start")
	}
}

// Another program on the port: a clear error, a failed inbound, a coded journal entry, the engine alive; when the port is
// free the same state applies.
func TestPortBusy(t *testing.T) {
	for _, tc := range []struct {
		name string
		take func(t *testing.T, port uint16) func()
	}{
		{"udp", func(t *testing.T, port uint16) func() {
			pc, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			return func() { _ = pc.Close() }
		}},
		{"tcp", func(t *testing.T, port uint16) func() {
			ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			return func() { _ = ln.Close() }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			alice := makeCred(t, "alice", 1)
			release := tc.take(t, h.port)
			_, err := h.e.Apply(context.Background(), h.spec(true), credsOf(alice))
			if err == nil || !strings.Contains(err.Error(), "busy") {
				t.Fatalf("Apply = %v, want a port busy error", err)
			}
			if got := h.e.Health(); len(got) != 1 || got[0].State != plugin.RunFailed || !strings.Contains(got[0].Detail, "busy") {
				t.Fatalf("health = %+v, want failed with the reason", got)
			}
			found := false
			for _, code := range h.log.codes() {
				found = found || code == codePortBusy
			}
			if !found {
				t.Fatalf("no journal entry with code %s: %v", codePortBusy, h.log.codes())
			}
			release()
			h.apply(alice) // the same state, once the port is free
			roundTrip(t, dial(t, h.client(alice)), []byte("after the port was freed"))
		})
	}
}

// Applying the state the engine already runs touches nothing: the same server, the same sockets, the same credential
// states, a session that goes on, and the key is not made again.
func TestReapplyingTheSameStateTouchesNothing(t *testing.T) {
	h := newHarness(t)
	alice, bob := makeCred(t, "alice", 1), makeCred(t, "bob", 20)
	first := h.apply(alice, bob)
	conn := dial(t, h.client(alice))
	roundTrip(t, conn, []byte("before"))

	in := h.e.inbounds["dns1"]
	srv, socks, idx, key, state := in.srv, in.socks, in.idx.Load(), h.e.ServerPublicKey(), h.e.inbounds["dns1"].state
	keyFile, err := os.ReadFile(h.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]testCred{{alice, bob}, {bob, alice}} {
		report, err := h.e.Apply(context.Background(), h.spec(true), credsOf(order...))
		if err != nil {
			t.Fatal(err)
		}
		if report.Restarted || report.SpecHash != first.SpecHash || report.CredCount != 2 {
			t.Fatalf("report = %+v, want the same hash and no restart", report)
		}
	}
	in2 := h.e.inbounds["dns1"]
	if in2 != in || in2.srv != srv || in2.socks != socks || in2.state != state || h.e.ServerPublicKey() != key {
		t.Fatal("the inbound was rebuilt")
	}
	for id, cs := range idx.byID {
		if in2.idx.Load().byID[id] != cs {
			t.Fatalf("the state of %s was replaced", id)
		}
	}
	if again, _ := os.ReadFile(h.keyPath); !bytes.Equal(again, keyFile) {
		t.Fatal("the key file changed")
	}
	roundTrip(t, conn, []byte("after")) // the session did not notice
	if len(h.e.Observed()) != 1 || len(h.e.Observed()[0].Creds) != 2 {
		t.Fatalf("Observed = %+v", h.e.Observed())
	}
}

// Nothing runs and nothing is written until an enabled inbound exists; removing it frees the port.
func TestNothingRunsUntilEnabled(t *testing.T) {
	h := newHarness(t)
	if got := h.e.Health(); len(got) != 0 {
		t.Fatalf("health of an engine without inbounds = %+v", got)
	}
	report, err := h.e.Apply(context.Background(), h.spec(false), nil)
	if err != nil || report.CredCount != 0 {
		t.Fatalf("Apply(disabled) = %+v, %v", report, err)
	}
	if got := h.e.Health(); len(got) != 1 || got[0].State != plugin.RunStopped {
		t.Fatalf("health = %+v, want the disabled inbound stopped", got)
	}
	if _, err := os.Stat(h.keyPath); !errors.Is(err, os.ErrNotExist) || h.e.ServerPublicKey() != "" {
		t.Fatalf("a key was made for a disabled inbound (%v)", err)
	}
	// the port is free: nothing listens
	pc, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", itoa(h.port)))
	if err != nil {
		t.Fatalf("the engine holds the port of a disabled inbound: %v", err)
	}
	_ = pc.Close()

	h.apply()
	if h.e.ServerPublicKey() == "" {
		t.Fatal("no key after the inbound was enabled")
	}
	if _, err := h.e.Apply(context.Background(), h.spec(false), nil); err != nil { // disabling stops it
		t.Fatal(err)
	}
	pc, err = net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", itoa(h.port)))
	if err != nil {
		t.Fatalf("the port is still held after the inbound was disabled: %v", err)
	}
	_ = pc.Close()
	if err := h.e.Remove(context.Background(), "dns1"); err != nil || len(h.e.Health()) != 0 {
		t.Fatalf("Remove = %v, health %+v", err, h.e.Health())
	}
}

// The node's key is made once, kept in the state directory and the same after a restart; a key file that cannot be read
// fails the inbound and is not replaced.
func TestNodeKeyIsKept(t *testing.T) {
	h := newHarness(t)
	h.apply()
	public := h.e.ServerPublicKey()
	if len(public) != 43 {
		t.Fatalf("public key %q is not 43 base64url characters", public)
	}
	info, err := os.Stat(h.keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Fatalf("key file mode %v", info.Mode())
	}
	if err := h.e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	again := h.newEngine() // a restart of the agent
	if _, err := again.Apply(context.Background(), h.spec(true), nil); err != nil {
		t.Fatal(err)
	}
	if again.ServerPublicKey() != public {
		t.Fatal("the node key changed across a restart")
	}
	_ = again.Close(context.Background())

	if err := os.WriteFile(h.keyPath, []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := h.newEngine()
	if _, err := broken.Apply(context.Background(), h.spec(true), nil); err == nil {
		t.Fatal("an inbound started with a key file that is not a key")
	}
	if raw, _ := os.ReadFile(h.keyPath); string(raw) != "not a key\n" {
		t.Fatal("the unreadable key file was replaced")
	}
	_ = broken.Close(context.Background())
}

// A credential past ValidUntil connects to nothing.
func TestExpiredCredentialIsRefused(t *testing.T) {
	h := newHarness(t)
	alice := makeCred(t, "alice", 1)
	alice.cred.ValidUntil = time.Now().Add(-time.Minute)
	h.apply(alice)
	client := h.client(alice)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if conn, err := client.DialContext(ctx, "tcp", "echo.example.com:80"); err == nil {
		_ = conn.Close()
		t.Fatal("an expired credential reached the internet")
	}
	if len(h.out.dialedAddrs()) != 0 {
		t.Fatal("the egress was asked for an expired credential")
	}
}

// Several devices at once through one engine, and a re-keyed device (same id, new key) is answered under the new key only.
func TestRekeyedCredential(t *testing.T) {
	h := newHarness(t)
	alice := makeCred(t, "alice", 1)
	h.apply(alice)
	roundTrip(t, dial(t, h.client(alice)), []byte("old key"))

	other := makeCred(t, "alice", 99) // another kid and key under the same panel id
	if _, err := h.e.Apply(context.Background(), h.spec(true), credsOf(other)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the old key's connection to close", 5*time.Second, func() bool { return h.echo.open.Load() == 0 })
	roundTrip(t, dial(t, h.client(other)), []byte("new key"))
}

func TestParseSpec(t *testing.T) {
	good := plugin.InboundSpec{ID: "dns1", Protocol: Protocol, Enabled: true, Listen: plugin.Listen{Network: "udp", Port: 53}, Settings: []byte(`{"zone":"K3X9AB.t.example.com."}`)}
	if s, err := parseSpec(good); err != nil || s.zone != "k3x9ab.t.example.com" || s.maxSessions != 64 {
		t.Fatalf("parseSpec(good) = %+v, %v", s, err)
	}
	long := strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 30) + ".example.com"
	for name, mutate := range map[string]func(*plugin.InboundSpec){
		"no zone":       func(s *plugin.InboundSpec) { s.Settings = []byte(`{}`) },
		"bad zone":      func(s *plugin.InboundSpec) { s.Settings = []byte(`{"zone":"a b.example.com"}`) },
		"zone too long": func(s *plugin.InboundSpec) { s.Settings = []byte(`{"zone":"` + long + `"}`) },
		"bad json":      func(s *plugin.InboundSpec) { s.Settings = []byte(`{`) },
		"ns address v6": func(s *plugin.InboundSpec) {
			s.Settings = []byte(`{"zone":"v.example.com","ns_address":"2001:db8::1"}`)
		},
		"short check key":  func(s *plugin.InboundSpec) { s.Settings = []byte(`{"zone":"v.example.com","check_key":"00ff"}`) },
		"too many":         func(s *plugin.InboundSpec) { s.Settings = []byte(`{"zone":"v.example.com","max_sessions":256}`) },
		"tcp":              func(s *plugin.InboundSpec) { s.Listen.Network = "tcp" },
		"no port":          func(s *plugin.InboundSpec) { s.Listen.Port = 0 },
		"hopping":          func(s *plugin.InboundSpec) { s.Listen.HopFrom, s.Listen.HopTo = 20000, 20010 },
		"unknown egress":   func(s *plugin.InboundSpec) { s.Egress = "tor" },
		"another protocol": func(s *plugin.InboundSpec) { s.Protocol = "hysteria2" },
	} {
		spec := good
		mutate(&spec)
		if _, err := parseSpec(spec); err == nil {
			t.Errorf("%s: parseSpec accepted %+v", name, spec)
		}
	}
}

// Credentials the engine cannot use are skipped with a warning that names no key; the rest run.
func TestBadCredentialsAreSkipped(t *testing.T) {
	h := newHarness(t)
	alice := makeCred(t, "alice", 1)
	twin := makeCred(t, "twin", 1) // alice's kid again
	bad := plugin.UserCred{CredID: "bad", Data: []byte(`{"kid":"zz","key":"zz"}`)}
	report, err := h.e.Apply(context.Background(), h.spec(true), append(credsOf(alice, twin), bad, plugin.UserCred{Data: alice.cred.Data}))
	if err != nil {
		t.Fatal(err)
	}
	if report.CredCount != 1 || len(report.Warnings) != 3 {
		t.Fatalf("report = %+v, want alice accepted and three warnings", report)
	}
	for _, w := range report.Warnings {
		if strings.Contains(w, strings.SplitN(alice.secret, ".", 2)[1]) {
			t.Fatalf("a warning carries a key: %q", w)
		}
	}
	roundTrip(t, dial(t, h.client(alice)), []byte("ok"))
}

// The look at the addresses changes the note only: a later start time tells the panel that the inbound was started again.
func TestRescanKeepsTheStartTime(t *testing.T) {
	h := newHarness(t)
	h.apply()
	in := h.e.inbounds["dns1"]
	in.mu.Lock()
	since := in.since.Add(-time.Hour)
	in.since = since
	in.mu.Unlock()
	busy := netip.MustParseAddr("192.0.2.1")
	old := Addrs
	defer func() { Addrs = old }()
	Addrs = func() ([]netip.Addr, error) {
		list, err := old()
		return append(list, busy), err
	}
	in.socks.mu.Lock()
	in.socks.busy[busy] = true
	in.socks.mu.Unlock()
	in.socks.rescan()
	if got := h.e.Health()[0]; got.State != plugin.RunRunning || !got.Since.Equal(since) || !strings.Contains(got.Detail, "busy on 1 of 2") {
		t.Fatalf("health = %+v, want the note and the start at %v", got, since)
	}
	// one that is stopped is left as it is
	in.setState(plugin.RunStopped, "")
	in.socks.rescan()
	if got := h.e.Health()[0]; got.State != plugin.RunStopped || got.Detail != "" {
		t.Fatalf("health of a stopped inbound = %+v", got)
	}
	in.setState(plugin.RunRunning, "")
}

// The sockets follow the node's addresses: a vanished one is closed, a new one opened.
func TestRescanFollowsAddresses(t *testing.T) {
	h := newHarness(t)
	h.apply()
	in := h.e.inbounds["dns1"]
	old := Addrs
	defer func() { Addrs = old }()
	Addrs = func() ([]netip.Addr, error) { return nil, nil }
	in.socks.rescan()
	in.socks.mu.Lock()
	n := len(in.socks.bound)
	in.socks.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d address(es) still bound after the node lost them", n)
	}
	Addrs = old
	in.socks.rescan()
	in.socks.mu.Lock()
	n = len(in.socks.bound)
	in.socks.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d address(es) bound after the address came back, want 1", n)
	}
	h.apply(makeCred(t, "alice", 1)) // the inbound still serves
	roundTrip(t, dial(t, h.client(makeCred(t, "alice", 1))), []byte("back"))
}

// Many devices and connections at the same time, with Collect called in between: nothing is lost or counted twice.
func TestConcurrentDevices(t *testing.T) {
	h := newHarness(t)
	var creds []testCred
	for i := range 4 {
		creds = append(creds, makeCred(t, "dev"+itoa(uint16(i)), byte(10+30*i)))
	}
	h.apply(creds...)
	var wg sync.WaitGroup
	for _, c := range creds {
		client := h.client(c)
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := dial(t, client)
			for i := range 5 {
				roundTrip(t, conn, bytes.Repeat([]byte{byte(i)}, 700))
			}
		}()
	}
	var up, down uint64
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(50 * time.Millisecond):
		}
		u, d := totals(h.collect())
		up, down = up+u, down+d
	}
	u, d := totals(h.collect())
	up, down = up+u, down+d
	const want = 4 * 5 * 700
	if up != want || down != want {
		t.Fatalf("up/down = %d/%d, want %d each", up, down, want)
	}
}

// A device that was removed from the inbound cannot start a new session with its old credential: the handshake gets no
// answer and the egress is never asked for it.
func TestRemovedCredentialIsRefused(t *testing.T) {
	h := newHarness(t)
	alice, bob := makeCred(t, "alice", 1), makeCred(t, "bob", 20)
	h.apply(alice, bob)
	roundTrip(t, dial(t, h.client(bob)), []byte("bob while he is a device"))
	if _, err := h.e.Apply(context.Background(), h.spec(true), credsOf(alice)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "bob's connection to close", 5*time.Second, func() bool { return h.echo.open.Load() == 0 })
	dialed := len(h.out.dialedAddrs())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if conn, err := h.client(bob).DialContext(ctx, "tcp", "echo.example.com:80"); err == nil {
		_ = conn.Close()
		t.Fatal("a removed device reached the internet")
	}
	if got := len(h.out.dialedAddrs()); got != dialed {
		t.Fatalf("the egress was asked %d more times for a removed device", got-dialed)
	}
	roundTrip(t, dial(t, h.client(alice)), []byte("alice is whole"))
}

func itoa(p uint16) string { return strconv.Itoa(int(p)) }
