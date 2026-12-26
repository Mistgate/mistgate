package dnstunnel

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mgdns "masterdnsvpn-go"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/engine/enginetest"
	"github.com/mistgate/mistgate/internal/plugin"
)

const testZone = "v.example.com"

func TestMain(m *testing.M) {
	// A test binary never listens on a wildcard or on a public address: the engine takes the loopback address only.
	Addrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil }
	os.Exit(m.Run())
}

// ---- credentials ----

type testCred struct {
	cred   plugin.UserCred
	secret string // "<kid>.<key>", what the device holds
}

func makeCred(t testing.TB, id string, seed byte) testCred {
	t.Helper()
	kid := make([]byte, 8)
	key := make([]byte, 32)
	for i := range kid {
		kid[i] = seed + byte(i)
	}
	for i := range key {
		key[i] = seed ^ byte(7*i+1)
	}
	data, err := json.Marshal(credData{KID: hex.EncodeToString(kid), Key: hex.EncodeToString(key)})
	if err != nil {
		t.Fatal(err)
	}
	return testCred{
		cred:   plugin.UserCred{CredID: id, UserID: "person-" + id, DeviceID: "device-" + id, Data: data},
		secret: hex.EncodeToString(kid) + "." + hex.EncodeToString(key),
	}
}

func credsOf(cs ...testCred) []plugin.UserCred {
	out := make([]plugin.UserCred, len(cs))
	for i, c := range cs {
		out[i] = c.cred
	}
	return out
}

// ---- the internet: an echo server and an egress that leads to it ----

type echoServer struct {
	ln       net.Listener
	open     atomic.Int32  // connections open now
	received atomic.Uint64 // bytes the server got
	sent     atomic.Uint64 // bytes the server sent back
}

func startEcho(t testing.TB) *echoServer {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &echoServer{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.open.Add(1)
			go func() {
				defer s.open.Add(-1)
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						s.received.Add(uint64(n))
						w, _ := conn.Write(buf[:n])
						s.sent.Add(uint64(w))
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return s
}

// fakeEgress dials whatever it is asked for at the echo server, and records what was asked.
type fakeEgress struct {
	backend string

	mu      sync.Mutex
	err     error // returned by TCP and UDP
	dialed  []string
	queried []string // resolvers asked for DNS
}

func (f *fakeEgress) TCP(addr string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, addr)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return net.Dial("tcp4", f.backend)
}

func (f *fakeEgress) UDP(addr string) (engine.EgressUDP, error) {
	f.mu.Lock()
	f.queried = append(f.queried, addr)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &fakeUDP{in: make(chan []byte, 1), closed: make(chan struct{}), from: addr}, nil
}

func (f *fakeEgress) CheckUDP(string) error { return f.err }

func (f *fakeEgress) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeEgress) dialedAddrs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.dialed...)
}

// fakeUDP answers every query with one A record.
type fakeUDP struct {
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	from   string
}

func (u *fakeUDP) WriteTo(b []byte, _ string) (int, error) {
	u.in <- fakeDNSAnswer(b)
	return len(b), nil
}

func (u *fakeUDP) ReadFrom(b []byte) (int, string, error) {
	select {
	case a := <-u.in:
		return copy(b, a), u.from, nil
	case <-u.closed:
		return 0, "", net.ErrClosed
	}
}

func (u *fakeUDP) Close() error {
	u.once.Do(func() { close(u.closed) })
	return nil
}

// fakeDNSAnswer answers an A query with 192.0.2.77.
func fakeDNSAnswer(query []byte) []byte {
	offset := 12
	for offset < len(query) && query[offset] != 0 {
		offset += int(query[offset]) + 1
	}
	answer := append([]byte(nil), query[:offset+5]...)
	answer[2], answer[3] = 0x81, 0x80
	binary.BigEndian.PutUint16(answer[6:8], 1)
	binary.BigEndian.PutUint16(answer[8:10], 0)
	binary.BigEndian.PutUint16(answer[10:12], 0)
	return append(answer, 0xC0, 0x0C, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 77)
}

func dnsQuery(name string) []byte {
	q := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range splitLabels(name) {
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	return append(q, 0, 0, 1, 0, 1)
}

func splitLabels(name string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(name); i++ {
		if i == len(name) || name[i] == '.' {
			out = append(out, name[start:i])
			start = i + 1
		}
	}
	return out
}

// ---- the journal ----

// journal collects the records of the engine and fails the test at its end when a Warn or Error has no "code".
type journal struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (j *journal) Enabled(context.Context, slog.Level) bool { return true }
func (j *journal) Handle(_ context.Context, r slog.Record) error {
	j.mu.Lock()
	j.recs = append(j.recs, r.Clone())
	j.mu.Unlock()
	return nil
}
func (j *journal) WithAttrs([]slog.Attr) slog.Handler { return j }
func (j *journal) WithGroup(string) slog.Handler      { return j }

// codes lists the "code" of every Warn and Error so far.
func (j *journal) codes() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []string
	for _, r := range j.recs {
		if r.Level < slog.LevelWarn {
			continue
		}
		code := ""
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "code" {
				code = a.Value.String()
			}
			return true
		})
		out = append(out, code)
	}
	return out
}

// ---- the harness ----

type harness struct {
	t       testing.TB
	e       *eng
	out     *fakeEgress
	echo    *echoServer
	log     *journal
	port    uint16
	keyPath string
	dns     []string
}

func freePort(t testing.TB) uint16 {
	t.Helper()
	for range 50 {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		port := pc.LocalAddr().(*net.UDPAddr).Port
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		_ = pc.Close()
		if err == nil {
			_ = ln.Close()
			return uint16(port)
		}
	}
	t.Fatal("no port free for both UDP and TCP")
	return 0
}

func newHarness(t testing.TB) *harness {
	t.Helper()
	h := &harness{t: t, echo: startEcho(t), log: &journal{}, port: freePort(t), keyPath: filepath.Join(t.TempDir(), "dnstunnel", "server.key"), dns: []string{"192.0.2.53"}}
	h.out = &fakeEgress{backend: h.echo.ln.Addr().String()}
	h.e = h.newEngine()
	t.Cleanup(func() {
		_ = h.e.Close(context.Background())
		for _, code := range h.log.codes() {
			if code == "" {
				t.Errorf("a Warn or Error of the engine has no \"code\" attribute")
			}
		}
	})
	return h
}

func (h *harness) newEngine() *eng {
	env := engine.Env{
		Log: slog.New(h.log),
		Egress: func(name string) (engine.Egress, error) {
			switch name {
			case "", "direct":
				return h.out, nil
			}
			return nil, fmt.Errorf("egress %q is not configured on this node", name)
		},
		DNS: func() []string { return h.dns },
		Now: enginetest.PanelClock,
	}
	return newEngine(env, h.keyPath, timings{rescan: time.Hour})
}

func (h *harness) spec(enabled bool) plugin.InboundSpec {
	return plugin.InboundSpec{
		ID: "dns1", Protocol: Protocol, Enabled: enabled, Listen: plugin.Listen{Network: "udp", Port: h.port},
		Settings: json.RawMessage(fmt.Sprintf(`{"zone":%q,"ns_name":"ns-k3x9ab.example.com","ns_address":"203.0.113.10","check_key":"%x"}`, testZone, make([]byte, 16))),
	}
}

func (h *harness) apply(creds ...testCred) engine.ApplyReport {
	h.t.Helper()
	report, err := h.e.Apply(context.Background(), h.spec(true), credsOf(creds...))
	if err != nil {
		h.t.Fatalf("Apply: %v", err)
	}
	return report
}

// client is a device: the facade client of the fork, aimed straight at the engine's sockets.
func (h *harness) client(c testCred, mutate ...func(*mgdns.ClientConfig)) *mgdns.Client {
	h.t.Helper()
	public := h.e.ServerPublicKey()
	if public == "" {
		h.t.Fatal("the engine has no public key yet")
	}
	cfg := mgdns.ClientConfig{
		Domains: []string{testZone}, Credential: c.secret, ServerPublicKey: public,
		Resolvers:   []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), h.port)},
		IdleTimeout: -1, SessionTimeout: 60 * time.Second,
	}
	for _, m := range mutate {
		m(&cfg)
	}
	client, err := mgdns.NewClient(cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := client.Start(ctx); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() {
		cancel()
		_ = client.Close()
	})
	return client
}

func dial(t testing.TB, client *mgdns.Client) net.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := client.DialContext(ctx, "tcp", "echo.example.com:80")
	if err != nil {
		t.Fatalf("DialContext: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// roundTrip sends payload and reads the same bytes back.
func roundTrip(t testing.TB, conn net.Conn, payload []byte) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	defer conn.SetDeadline(time.Time{})
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("the echo differs from what was sent")
	}
}

func (h *harness) collect() engine.Collected {
	h.t.Helper()
	c, err := h.e.Collect(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func waitFor(t testing.TB, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func totals(c engine.Collected) (up, down uint64) {
	for _, tr := range c.Traffic {
		up += tr.Up
		down += tr.Down
	}
	return
}
