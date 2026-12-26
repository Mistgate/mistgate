package mist

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mistgate/mist/pipe"
	"github.com/mistgate/mist/session"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/engine/enginetest"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	panel "github.com/mistgate/mistgate/internal/panel/protocols/mist"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

type testCerts struct {
	cert   tls.Certificate
	claims int
}

func (c *testCerts) Acquire(_ context.Context, _ string, info plugin.TLS) (engine.Cert, error) {
	if info.ServerName != "example.com" || info.Mode != plugin.TLSAcmeDomain {
		return engine.Cert{}, errors.New("bad certificate claim")
	}
	c.claims++
	return engine.Cert{
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello.ServerName != "example.com" {
				return nil, errors.New("bad server name")
			}
			return &c.cert, nil
		},
		Info: func() engine.CertInfo { return engine.CertInfo{PinSHA256: "test-pin"} },
	}, nil
}
func (c *testCerts) Release(string) { c.claims-- }

type testEgress struct {
	tcpCalls atomic.Int32
	udpCalls atomic.Int32
}

func (o *testEgress) TCP(addr string) (net.Conn, error) {
	o.tcpCalls.Add(1)
	if addr != "echo.example.com:443" {
		return nil, errors.New("denied")
	}
	a, b := net.Pipe()
	go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
	return a, nil
}
func (*testEgress) CheckUDP(addr string) error {
	if addr != "192.0.2.1:53" {
		return errors.New("denied")
	}
	return nil
}
func (o *testEgress) UDP(addr string) (engine.EgressUDP, error) {
	o.udpCalls.Add(1)
	return &udpEcho{addr: addr, packets: make(chan []byte, 1), closed: make(chan struct{})}, nil
}

type udpEcho struct {
	addr    string
	packets chan []byte
	closed  chan struct{}
	once    sync.Once // the node's UDP limit may close it before the engine does
	spoofed bool
}

func (u *udpEcho) Close() error { u.once.Do(func() { close(u.closed) }); return nil }
func (u *udpEcho) ReadFrom(b []byte) (int, string, error) {
	if !u.spoofed {
		u.spoofed = true
		return copy(b, "spoofed reply"), "192.0.2.1:54", nil
	}
	select {
	case body := <-u.packets:
		return copy(b, body), u.addr, nil
	case <-u.closed:
		return 0, "", net.ErrClosed
	}
}
func (u *udpEcho) WriteTo(b []byte, addr string) (int, error) {
	if addr != u.addr {
		return 0, errors.New("wrong destination")
	}
	select {
	case u.packets <- bytes.Clone(b):
		return len(b), nil
	case <-u.closed:
		return 0, net.ErrClosed
	}
}

type rig struct {
	ctx    context.Context
	e      *eng
	spec   plugin.InboundSpec
	cert   *testCerts
	out    *testEgress
	client *http.Client
	clock  atomic.Int64
	url    string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ts := httptest.NewTLSServer(http.NotFoundHandler())
	roots := x509.NewCertPool()
	roots.AddCert(ts.Certificate())
	r := &rig{cert: &testCerts{cert: ts.TLS.Certificates[0]}, out: &testEgress{}}
	ts.Close()
	r.clock.Store(enginetest.PanelClock().UnixNano())
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	r.ctx = ctx
	t.Cleanup(cancel)
	client, err := Factory(engine.Env{
		Certs: r.cert,
		Now:   func() time.Time { return time.Unix(0, r.clock.Load()) },
		Egress: func(name string) (engine.Egress, error) {
			if name != "direct" {
				return nil, errors.New("bad egress")
			}
			return r.out, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.e = client.(*eng)
	r.e.bindHost = "127.0.0.1"
	t.Cleanup(func() {
		if err := r.e.Close(context.Background()); err != nil || r.cert.claims != 0 {
			t.Errorf("shutdown: %v, claims %d", err, r.cert.claims)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	settings, err := panel.New().DefaultSettings()
	if err != nil {
		t.Fatal(err)
	}
	r.spec, err = panel.New().BuildInbound(protocols.InboundInput{
		Node:    protocols.NodeView{Address: "example.com"},
		Profile: protocols.ProfileView{ID: "profile", Settings: settings},
		Enabled: true, SpecVersion: 1, PortOverride: port,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.spec.ID = "exit"
	r.client = &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: r.spec.TLS.ServerName}}}
	t.Cleanup(r.client.CloseIdleConnections)
	return r
}

// Use the panel's real verifier and rendered client profile. Only certificate
// issuance and outbound connectivity are substituted for this loopback test.
func (r *rig) issue(t *testing.T, id string) (plugin.UserCred, string) {
	t.Helper()
	p := panel.New()
	issued, err := p.IssueCredential(protocols.IssueInput{UserID: "person", DeviceID: id})
	if err != nil {
		t.Fatal(err)
	}
	fragment, ok := p.Render(protocols.RenderInput{
		Format: plugin.FormatMistgate, Capabilities: []string{"mist=1"}, Secret: issued.Secret,
		Inbound: protocols.InboundView{ID: r.spec.ID, Node: protocols.NodeView{Address: "127.0.0.1"},
			Port: r.spec.Listen.Port, TLSMode: r.spec.TLS.Mode, TLSServerName: r.spec.TLS.ServerName},
	})
	var cfg struct {
		URLs       []string `json:"urls"`
		Credential string   `json:"credential"`
		ServerName string   `json:"server_name"`
	}
	if !ok || json.Unmarshal(fragment.Data, &cfg) != nil || len(cfg.URLs) != 1 || cfg.Credential != issued.Secret || cfg.ServerName != r.spec.TLS.ServerName {
		t.Fatal("panel profile mismatch")
	}
	r.url = cfg.URLs[0]
	return plugin.UserCred{CredID: id, DeviceID: id, UserID: "person", Data: issued.NodeData}, cfg.Credential
}

func (r *rig) apply(t *testing.T, creds ...plugin.UserCred) engine.ApplyReport {
	t.Helper()
	report, err := r.e.Apply(r.ctx, r.spec, creds)
	if err != nil || report.CredCount != len(creds) || report.SpecHash != statehash.Spec(r.spec) || len(report.Warnings) != 0 {
		t.Fatalf("apply: %v, %d accepted", err, report.CredCount)
	}
	return report
}

func (r *rig) connect(t *testing.T, token string) *session.Client {
	t.Helper()
	c, err := session.ConnectWith(r.ctx, []session.Path{{Name: "loopback", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
		return pipe.Dial(ctx, r.client, r.url, token)
	}}}, session.Options{RetryBudget: 350 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func roundtrip(t *testing.T, c net.Conn, text string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(c, text); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 128)
	n, err := c.Read(b)
	if err != nil || string(b[:n]) != text {
		t.Fatalf("echo mismatch: %d bytes, %v", n, err)
	}
}

func TestPanelProfileTLSMultiplexAndRotation(t *testing.T) {
	r := newRig(t)
	a, secret := r.issue(t, "a")
	b, other := r.issue(t, "b")
	a.UserRateLimitBps = 1_000_000
	report := r.apply(t, a, b)
	if report.Restarted || report.Cert.PinSHA256 != "test-pin" || r.e.Health()[0].State != plugin.RunRunning {
		t.Fatal("listener did not start")
	}
	if _, err := pipe.Dial(r.ctx, r.client, r.url, strings.Repeat("0", 64)); !errors.Is(err, pipe.ErrUnauthorized) {
		t.Fatalf("bad token: %v", err)
	}
	if _, err := pipe.Dial(r.ctx, r.client, r.url+"/extra", secret); err == nil {
		t.Fatal("unexpected route accepted")
	}
	if r.out.tcpCalls.Load() != 0 || r.out.udpCalls.Load() != 0 {
		t.Fatal("unauthenticated session reached egress")
	}
	client := r.connect(t, secret)
	tcp, err := client.DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	roundtrip(t, tcp, "hello")
	udp, err := client.DialContext(r.ctx, "udp", "192.0.2.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	roundtrip(t, udp, "udp")
	for network, addr := range map[string]string{"udp": "192.0.2.1:54", "tcp": "denied.example.com:443"} {
		if _, err := client.DialContext(r.ctx, network, addr); !errors.Is(err, session.ErrRefused) {
			t.Fatalf("egress %s: %v", network, err)
		}
	}
	if r.out.tcpCalls.Load() != 2 || r.out.udpCalls.Load() != 1 {
		t.Fatal("egress policy bypassed")
	}
	second := r.connect(t, other)
	kept, err := second.DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	stats, _ := r.e.Collect(r.ctx)
	if len(stats.Sessions) != 2 || len(stats.Traffic) != 1 || stats.Traffic[0] != (plugin.UserTraffic{CredID: "a", InboundID: r.spec.ID, Up: 8, Down: 8}) {
		t.Fatalf("unexpected traffic %+v", stats)
	}
	again, _ := r.e.Collect(r.ctx)
	if len(again.Traffic) != 0 || len(again.Links) != 0 || len(again.Sessions) != 2 {
		t.Fatal("deltas replayed or sessions lost")
	}
	enginetest.HostClock(t, r.e)
	replaced, newSecret := r.issue(t, "a")
	if r.apply(t, replaced, b).Restarted {
		t.Fatal("credential-only apply restarted listener")
	}
	if _, err := pipe.Dial(r.ctx, r.client, r.url, secret); !errors.Is(err, pipe.ErrUnauthorized) {
		t.Fatal("revoked credential still accepted")
	}
	if r.e.env.UserLimits.Limiter("person") != nil {
		t.Fatal("stale person limiter")
	}
	roundtrip(t, kept, "still live")
	stats, _ = r.e.Collect(r.ctx)
	if len(stats.Sessions) != 1 || stats.Sessions[0].CredID != "b" {
		t.Fatal("rotation did not fence the old principal")
	}
	r.connect(t, newSecret)
	r.connect(t, newSecret)
	if n, err := r.e.Kick(r.ctx, []string{"a", "a"}); err != nil || n != 1 {
		t.Fatalf("kick counted sessions instead of credentials: %d, %v", n, err)
	}
	roundtrip(t, kept, "survived")
}

func TestResumeOnSecondTLSConnectionKeepsOneOrigin(t *testing.T) {
	r := newRig(t)
	a, secret := r.issue(t, "a")
	r.apply(t, a)
	// Independent HTTP transports force two distinct TCP/TLS connections.
	backup := &http.Client{Transport: r.client.Transport.(*http.Transport).Clone()}
	t.Cleanup(backup.CloseIdleConnections)
	first := make(chan io.ReadWriteCloser, 1)
	c, err := session.Connect(r.ctx, []session.Path{
		{Name: "A", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
			ch, err := pipe.Dial(ctx, r.client, r.url, secret)
			if err == nil {
				select {
				case first <- ch:
				default:
				}
			}
			return ch, err
		}},
		{Name: "B", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
			return pipe.Dial(ctx, backup, r.url, secret)
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Stats().Path != "A" {
		t.Fatal("primary did not connect")
	}
	tcp, err := c.DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	roundtrip(t, tcp, "before")
	_ = (<-first).Close()
	roundtrip(t, tcp, "after")
	stats := c.Stats()
	if stats.Path != "B" || !stats.Connected || stats.Epoch != 2 || r.out.tcpCalls.Load() != 1 {
		t.Fatalf("resume opened another destination or failed: %+v", stats)
	}
	report := r.settle(t, plugin.UserTraffic{CredID: "a", InboundID: r.spec.ID, Up: 11, Down: 11})
	if len(report.Sessions) != 1 {
		t.Fatalf("resume changed sessions: %+v", report)
	}
}

// settle adds up collected deltas until they reach want, then checks the exact
// totals. Mist counts a download when its ACK arrives, just after the peer's Read.
func (r *rig) settle(t *testing.T, want ...plugin.UserTraffic) engine.Collected {
	t.Helper()
	got := make([]plugin.UserTraffic, len(want))
	for i, w := range want {
		got[i].CredID, got[i].InboundID = w.CredID, w.InboundID
	}
	for deadline := time.Now().Add(time.Second); ; time.Sleep(5 * time.Millisecond) {
		report, err := r.e.Collect(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range report.Traffic {
			i := slices.IndexFunc(got, func(g plugin.UserTraffic) bool { return g.CredID == u.CredID && g.InboundID == u.InboundID })
			if i < 0 {
				t.Fatalf("unexpected traffic %+v", u)
			}
			got[i].Up, got[i].Down = got[i].Up+u.Up, got[i].Down+u.Down
		}
		if slices.Equal(got, want) {
			return report
		}
		if time.Now().After(deadline) {
			t.Fatalf("traffic %+v, want %+v", got, want)
		}
	}
}
func TestHardExpiryAndListenerLifecycle(t *testing.T) {
	r := newRig(t)
	a, token := r.issue(t, "a")
	a.ValidUntil = r.e.env.Now().Add(time.Hour)
	r.apply(t, a)
	r.connect(t, token)
	in := r.e.inbounds[r.spec.ID]
	r.clock.Add(int64(time.Hour))
	if _, err := pipe.Dial(r.ctx, r.client, r.url, token); !errors.Is(err, pipe.ErrUnauthorized) {
		t.Fatal("expiry accepted")
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(in.sessions.Counts()) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("idle expired session was retained")
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.spec.Enabled = false
	if !r.apply(t).Restarted || r.cert.claims != 0 || r.e.Health()[0].State != plugin.RunStopped {
		t.Fatal("disabled listener retained")
	}
	r.spec.Enabled = true
	r.apply(t)
	r.spec.Version++
	if !r.apply(t).Restarted || r.cert.claims != 1 {
		t.Fatal("spec was not replaced")
	}
	if err := r.e.Remove(r.ctx, r.spec.ID); err != nil || len(r.e.Observed()) != 0 || r.cert.claims != 0 {
		t.Fatal("remove failed")
	}
}

func TestRejectMalformedAndDuplicateVerifiers(t *testing.T) {
	r := newRig(t)
	a, token := r.issue(t, "a")
	b := a
	b.CredID = "b"
	bad := plugin.UserCred{CredID: "bad", Data: []byte(token)}
	report, err := r.e.Apply(r.ctx, r.spec, []plugin.UserCred{a, b, bad})
	if err != nil || report.CredCount != 0 || len(report.Warnings) != 3 || strings.Contains(strings.Join(report.Warnings, ""), token) {
		t.Fatal("invalid credentials accepted or leaked")
	}
	if _, err := pipe.Dial(r.ctx, r.client, r.url, token); !errors.Is(err, pipe.ErrUnauthorized) {
		t.Fatal("ambiguous token accepted")
	}
	r.apply(t, a)
	snapshot := r.e.Observed()
	snapshot[0].Spec.Settings[0] = 0
	snapshot[0].Creds[0].Data[0] = 0
	if !bytes.Equal(r.e.Observed()[0].Creds[0].Data, a.Data) || !bytes.Equal(r.e.Observed()[0].Spec.Settings, r.spec.Settings) {
		t.Fatal("observed state aliases engine data")
	}
}

func TestFailClosedAndRetryWithoutLeakingClaims(t *testing.T) {
	r := newRig(t)
	a, _ := r.issue(t, "a")
	a.UserRateLimitBps = 100_000
	for _, modify := range []func(*plugin.InboundSpec){
		func(s *plugin.InboundSpec) { s.Listen.Network = "udp" },
		func(s *plugin.InboundSpec) { s.Listen.HopFrom = 42 },
		func(s *plugin.InboundSpec) { s.TLS.Mode = plugin.TLSSelfSigned },
		func(s *plugin.InboundSpec) { s.TLS.ServerName = "https://example.com" },
		func(s *plugin.InboundSpec) { s.TLS.ServerName = "192.0.2.1" },
		func(s *plugin.InboundSpec) { s.Egress = "warp" },
		func(s *plugin.InboundSpec) { s.Settings = []byte(`{"extra":true}`) },
	} {
		s := r.spec
		modify(&s)
		if _, err := r.e.Apply(r.ctx, s, []plugin.UserCred{a}); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
	if len(r.e.Observed()) != 0 || r.cert.claims != 0 {
		t.Fatal("invalid apply changed node state")
	}
	saved := r.e.env.Egress
	r.e.env.Egress = nil
	if _, err := r.e.Apply(r.ctx, r.spec, []plugin.UserCred{a}); err == nil {
		t.Fatal("started without egress")
	}
	r.e.env.Egress = saved
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	r.spec.Listen.Port = uint16(occupied.Addr().(*net.TCPAddr).Port)
	if _, err := r.e.Apply(r.ctx, r.spec, []plugin.UserCred{a}); err == nil {
		t.Fatal("bound a shared port")
	}
	if r.e.Health()[0].State != plugin.RunFailed || r.cert.claims != 0 || r.e.env.UserLimits.Limiter("person") != nil {
		t.Fatal("startup failure retained a certificate claim or person limit")
	}
	_ = occupied.Close()
	r.apply(t, a)
	if r.e.Health()[0].State != plugin.RunRunning || r.cert.claims != 1 {
		t.Fatal("listener could not be retried")
	}
}

func TestQuotaAndLiveRateChange(t *testing.T) {
	r := newRig(t)
	a, secret := r.issue(t, "a")
	b, other := r.issue(t, "b")
	a.UserRateLimitBps, b.UserRateLimitBps = 1_000_000, 1_000_000
	a.RateLimitBps = 500_000
	r.apply(t, a, b)
	var first *session.Client
	for i := range 8 {
		c := r.connect(t, secret)
		if i == 0 {
			first = c
		}
	}
	full, err := session.Connect(r.ctx, []session.Path{{Name: "loopback", Open: func(ctx context.Context) (io.ReadWriteCloser, error) {
		return pipe.Dial(ctx, r.client, r.url, secret)
	}}})
	if err == nil {
		_ = full.Close()
		t.Fatal("principal exceeded session quota")
	}
	if !errors.Is(err, session.ErrCapacity) {
		t.Fatalf("session quota: %v", err)
	}
	r.connect(t, other)
	in := r.e.inbounds[r.spec.ID]
	idx := in.idx.Load()
	before := idx.byID["a"]
	if before.device == nil || before.person == nil || before.person != idx.byID["b"].person {
		t.Fatal("missing or split limits")
	}
	a.RateLimitBps = 300_000
	if r.apply(t, a, b).Restarted {
		t.Fatal("rate update restarted listener")
	}
	after := in.idx.Load().byID["a"]
	if after.device != before.device || before.device.BPS() != 300_000 || after.principal != before.principal {
		t.Fatal("rate update reset live state")
	}
	stream, err := first.DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	roundtrip(t, stream, "still active")
}

type delayedDial struct {
	testEgress
	started chan struct{}
	release chan struct{}
	late    net.Conn
}

func (d *delayedDial) TCP(string) (net.Conn, error) {
	close(d.started)
	<-d.release
	return d.late, nil
}

func TestCanceledDialClosesLateResult(t *testing.T) {
	r := newRig(t)
	a, _ := r.issue(t, "a")
	left, right := net.Pipe()
	defer right.Close()
	d := &delayedDial{started: make(chan struct{}), release: make(chan struct{}), late: left}
	release := sync.OnceFunc(func() { close(d.release) })
	defer release()
	r.e.env.Egress = func(string) (engine.Egress, error) { return d, nil }
	r.apply(t, a)
	in := r.e.inbounds[r.spec.ID]
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		c, err := in.dial(ctx, in.idx.Load().byID["a"].principal, "tcp", "echo.example.com:443")
		if c != nil {
			_ = c.Close()
		}
		result <- err
	}()
	select {
	case <-d.started:
	case <-r.ctx.Done():
		t.Fatal("dial never started")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled dial: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation waited for blocked egress")
	}
	if r.e.pending.total != 1 {
		t.Fatal("released egress slot before late result")
	}
	release()
	_ = right.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := right.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("late socket not closed: %v", err)
	}
}

func TestLateTrafficIsDrainedExactlyOnce(t *testing.T) {
	r := newRig(t)
	a, _ := r.issue(t, "a")
	r.apply(t, a)
	in := r.e.inbounds[r.spec.ID]
	id := in.idx.Load().byID["a"].principal
	if err := r.e.Remove(r.ctx, r.spec.ID); err != nil {
		t.Fatal(err)
	}
	var writers sync.WaitGroup
	for range 4 {
		writers.Go(func() {
			for range 1000 {
				in.traffic(id, 1, 2)
			}
		})
	}
	var up, down uint64
	collect := func() {
		stats, _ := r.e.Collect(r.ctx)
		for _, d := range stats.Traffic {
			up += d.Up
			down += d.Down
		}
	}
	for range 50 {
		collect()
	}
	writers.Wait()
	collect()
	if up != 4000 || down != 8000 {
		t.Fatalf("lost late traffic: %d/%d", up, down)
	}
}
