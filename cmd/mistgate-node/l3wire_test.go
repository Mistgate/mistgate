package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"reflect"
	"time"

	"errors"
	"github.com/miekg/dns"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/node/agent"
	"github.com/mistgate/mistgate/internal/node/awg"
	"github.com/mistgate/mistgate/internal/node/egress"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/resolver"
	"github.com/mistgate/mistgate/internal/node/warp"
)

// The names the host layer, the doctor and the unit cleanup use for what the engines create are written in three
// packages; this is the one place that sees all of them.
func TestNamesAreTheSameEverywhere(t *testing.T) {
	if hostctl.NftWarpTable != warp.NftTable {
		t.Errorf("hostctl calls the WARP table %q, warp %q", hostctl.NftWarpTable, warp.NftTable)
	}
	if hostctl.WarpIface != warp.DefaultIface {
		t.Errorf("hostctl calls the WARP device %q, warp %q", hostctl.WarpIface, warp.DefaultIface)
	}
	if hostctl.TunnelIface(51842) != awg.IfaceName(51842) {
		t.Errorf("hostctl calls the tunnel %q, awg %q", hostctl.TunnelIface(51842), awg.IfaceName(51842))
	}
}

// Generation 3 loosens exactly one thing, the device policy, and keeps every other right the unit had.
func TestUnitGen3LoosensOnlyTheDevice(t *testing.T) {
	u, err := renderUnit("/usr/local/bin/mistgate-node", "/var/lib/mistgate-node", 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_BIND_SERVICE\n", "NoNewPrivileges=yes\n", "ProtectSystem=strict\n",
		"ProtectKernelModules=yes\n", "ProtectKernelLogs=yes\n", "ProtectClock=yes\n", "RestrictNamespaces=yes\n",
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK\n", "SystemCallFilter=@system-service\n", "UMask=0077\n",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lost %q", want)
		}
	}
	if strings.Contains(u, "PrivateDevices=yes") {
		t.Error("PrivateDevices=yes hides /dev/net/tun")
	}
	if n := strings.Count(u, "DeviceAllow="); n != 1 || !strings.Contains(u, "DevicePolicy=closed") {
		t.Errorf("the device policy must be closed with exactly one allowed device (DeviceAllow lines: %d)", n)
	}
	// ExecStopPost is ignorable ("-") and takes the same binary path as ExecStart, which is checked against unsafe characters.
	if !strings.Contains(u, "\nExecStopPost=-/usr/local/bin/mistgate-node cleanup-net\n") {
		t.Error("no ExecStopPost cleanup")
	}
}

func awgEnv() engine.Env { return engine.Env{Log: slog.New(slog.DiscardHandler)} }

// The wrapper builds the real engine late, with the setting of that moment, and rebuilds it when the setting changes.
func TestAwgEngineWrapperFollowsTheBackendSetting(t *testing.T) {
	mode := "userspace"
	w := newAwgEngine(awgEnv(), func() string { return mode })
	if w.Protocol() != "awg" {
		t.Fatal(w.Protocol())
	}
	// Nothing is built by the readers the agent calls on every batch.
	if _, err := w.Collect(context.Background()); err != nil || w.Observed() != nil || w.Health() != nil || w.AwgHealth() != nil || w.peek() != nil {
		t.Fatal("a reader built the engine")
	}
	if n, err := w.Kick(context.Background(), []string{"c"}); n != 0 || err != nil || w.Remove(context.Background(), "x") != nil {
		t.Fatal("kick/remove of an unbuilt engine")
	}
	// First use builds it with the setting of the moment.
	st := w.BackendStatus()
	if st.Mode != "userspace" || w.peek() == nil {
		t.Fatalf("status = %+v", st)
	}
	// The same setting: nothing to do. A changed one: the engine is dropped and the agent is told to apply again.
	if w.NodeSettings(context.Background(), &pb.NodeSettings{AwgBackend: "userspace"}) {
		t.Error("an unchanged setting asked for a reset")
	}
	mode = "kernel"
	if !w.NodeSettings(context.Background(), &pb.NodeSettings{AwgBackend: "kernel"}) || w.peek() != nil {
		t.Fatal("a changed setting did not drop the engine")
	}
	if st := w.BackendStatus(); st.Mode != "kernel" {
		t.Errorf("rebuilt with %q", st.Mode)
	}
	// Garbage from a newer panel is "auto", never a failure to serve.
	if got := normMode("quantum"); got != "auto" {
		t.Errorf("normMode(quantum) = %q", got)
	}
	// An engine that was never rebuilt for the same effective mode is not reset by an empty setting versus "auto".
	mode = ""
	w = newAwgEngine(awgEnv(), func() string { return mode })
	_ = w.BackendStatus()
	if w.NodeSettings(context.Background(), &pb.NodeSettings{AwgBackend: "auto"}) || w.NodeSettings(context.Background(), &pb.NodeSettings{}) {
		t.Error("auto and empty are the same mode")
	}
	if err := w.Close(context.Background()); err != nil || w.peek() != nil {
		t.Fatal("close")
	}
}

// Hello asks every engine for its version on every connect, before NodeSettings arrive: for awg that must not build the engine
// (a backend probe, with a setting that is about to change), and after a build it names the backend.
func TestAwgEngineVersionDoesNotProbe(t *testing.T) {
	w := newAwgEngine(awgEnv(), func() string { return "" })
	if v := w.Version(); v == "" || w.peek() != nil {
		t.Fatalf("Version() = %q, built = %v", v, w.peek() != nil)
	}
	_ = w.BackendStatus()
	if w.peek() == nil || w.Version() != w.peek().Version() {
		t.Error("after the build Version must name the backend")
	}
}

// The wiring of this build: the engines, the WARP manager, and an egress "warp" that is an error, never the direct one,
// while the node has no WARP account.
func TestWireHasTheL3PartsAndNoSilentDirectExit(t *testing.T) {
	hooks := &agentHooks{}
	cfg, engines, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), hooks)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"hysteria2", "awg", "vless"} {
		if engines[p] == nil {
			t.Errorf("no %s engine in this build", p)
		}
	}
	if cfg.Warp == nil {
		t.Fatal("no WARP manager")
	}
	if e, err := cfg.Egress("direct"); err != nil || e == nil {
		t.Errorf("direct egress: %v", err)
	}
	if e, err := cfg.Egress(""); err != nil || e == nil {
		t.Errorf("default egress: %v", err)
	}
	if e, err := cfg.Egress("warp"); err == nil || e != nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("egress warp on a node without WARP = %v, %v", e, err)
	}
	if _, err := cfg.Egress("tor"); err == nil {
		t.Error("an unknown egress was accepted")
	}
	// The awg factory builds the lazy wrapper, which probes nothing yet.
	e, err := engines["awg"](engine.Env{Log: slog.New(slog.DiscardHandler)})
	if err != nil || e.Protocol() != "awg" {
		t.Fatalf("awg factory: %v", err)
	}
	if e.(*awgEngine).peek() != nil {
		t.Error("the awg factory probed for a backend")
	}
}

// The direct egress of the Hysteria2 engine follows "IPv6 for clients" (NodeSettings.client_ipv6_disabled, through the
// agent hook): off makes an IPv6 destination fail with ErrNoIPv4 before anything is dialed. [::1] is refused as a
// non-public address when the switch is on, so nothing leaves this machine. WARP's egress does not follow it.
func TestWireDirectEgressFollowsTheClientIPv6Switch(t *testing.T) {
	var off atomic.Bool
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{noClientV6: off.Load})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := direct.TCP("[::1]:443"); !errors.Is(err, egress.ErrBlocked) {
		t.Fatalf("IPv6 on: %v", err)
	}
	off.Store(true)
	if _, err := direct.TCP("[::1]:443"); !errors.Is(err, egress.ErrNoIPv4) {
		t.Fatalf("IPv6 off: %v", err)
	}
	if err := direct.CheckUDP("[::1]:443"); !errors.Is(err, egress.ErrNoIPv4) {
		t.Fatalf("IPv6 off, UDP: %v", err)
	}
	off.Store(false)
	if _, err := direct.TCP("[::1]:443"); !errors.Is(err, egress.ErrBlocked) {
		t.Fatalf("IPv6 back on: %v", err)
	}
}

func TestWireAnswersNodeResolver(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverOn: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	// ANY is answered locally by the DNS core, without an upstream or network.
	q := new(dns.Msg)
	q.SetQuestion("example.com.", dns.TypeANY)
	q.Id = 42
	b, _ := q.Pack()
	u, err := e.UDP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err = u.WriteTo(b, "192.0.2.53:53"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 2048)
		n, from, err := u.ReadFrom(buf)
		if err == nil {
			var m dns.Msg
			err = m.Unpack(buf[:n])
			if err == nil && (from != "192.0.2.53:53" || m.Id != 42) {
				err = fmt.Errorf("unexpected answer")
			}
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resolver timed out")
	}
	c, err := e.TCP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(b)))
	frame = append(frame, b...)
	go c.Write(frame)
	var hdr [2]byte
	if _, err = io.ReadFull(c, hdr[:]); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err = io.ReadFull(c, response); err != nil {
		t.Fatal(err)
	}
	var msg dns.Msg
	if err = msg.Unpack(response); err != nil || msg.Id != 42 {
		t.Fatalf("answer: %v, %v", msg.Id, err)
	}
}

func TestWireReportsTheResolverVersion(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResolverVersion == "" || cfg.ResolverVersion != resolver.Version() {
		t.Fatalf("ResolverVersion = %q, the module is %q", cfg.ResolverVersion, resolver.Version())
	}
}

// The resolver's address is served in the process (a pipe), never dialled; only the wrapper does that.
func TestWireDirectEgressServesTheNodeResolverInProcess(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverOn: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	c, err := direct.TCP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if n := c.RemoteAddr().Network(); n != "pipe" {
		t.Fatalf("the node resolver is reached over %q, want the in-process pipe", n)
	}
}

// The resolver follows the node's DNS list from the agent's settings.
func TestWireResolverForwardsToTheNodeDNS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: r.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(203, 0, 113, 7)}}
		w.WriteMsg(m)
	})}
	go srv.ActivateAndServe()
	defer srv.Shutdown()
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{dns: func() []string { return []string{ln.Addr().String()} }, resolverOn: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e, _ := cfg.Egress("direct")
	q := new(dns.Msg)
	q.SetQuestion("wire.example.test.", dns.TypeA)
	b, _ := q.Pack()
	u, err := e.UDP("192.0.2.53:53")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if _, err = u.WriteTo(b, "192.0.2.53:53"); err != nil {
		t.Fatal(err)
	}
	got := make(chan *dns.Msg, 1)
	go func() {
		buf := make([]byte, 2048)
		n, _, err := u.ReadFrom(buf)
		var m dns.Msg
		if err == nil && m.Unpack(buf[:n]) == nil {
			got <- &m
		}
	}()
	select {
	case m := <-got:
		if len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != "203.0.113.7" {
			t.Fatalf("answer: %v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer from the node's DNS server")
	}
}

func TestWireListensTheResolver(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResolverListen == nil {
		t.Fatal("resolver listener not wired")
	}
	if cfg.SetBlocklist == nil {
		t.Fatal("block list not wired to the resolver")
	}
	if cfg.ResolverCheck == nil || cfg.ResolverTake == nil || cfg.ResolverRestart == nil {
		t.Fatal("the self check, the counters and the restart are not wired to the resolver")
	}
}

// Without the owner's switch (no hook, or one that says no) a session to the resolver's address is the plain egress' own.
func TestWireResolverIsOffByDefault(t *testing.T) {
	for name, hooks := range map[string]*agentHooks{"no hook": {}, "off": {resolverOn: func() bool { return false }}} {
		cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), hooks)
		if err != nil {
			t.Fatal(err)
		}
		e, err := cfg.Egress("direct")
		if err != nil {
			t.Fatal(err)
		}
		u, err := e.UDP("192.0.2.53:53")
		if err != nil {
			t.Fatal(err)
		}
		u.Close()
		if kind := fmt.Sprintf("%T", u); strings.Contains(kind, "resolver.") {
			t.Errorf("%s: a session of the resolver: %s", name, kind)
		}
	}
}

// A wrapper put around the resolver's would hide ForUser, and every session would have limits of its own again.
func TestWireEgressTellsPeopleApart(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverOn: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.(interface{ ForUser(string) engine.Egress }); !ok {
		t.Fatalf("%T hides ForUser", e)
	}
}

// The UDP sessions of one person are counted: the one past the limit ends the session quiet the longest. The node
// resolver's address opens no socket, so this costs nothing.
func TestWireEgressLimitsAPersonsUDPSessions(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverOn: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	person := engine.ForUser(e, "usr_a")
	var sessions []engine.EgressUDP
	for range egress.UDPPerPerson + 1 {
		u, err := person.UDP(dnsdefaults.NodeResolver + ":53")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { u.Close() })
		sessions = append(sessions, u)
	}
	done := make(chan error, 1)
	go func() { _, _, err := sessions[0].ReadFrom(make([]byte, 512)); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the oldest session still reads")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the oldest session is still open")
	}
}

// Switched off on a marked node: the session is still the resolver's.
func TestWireResolverOnStandby(t *testing.T) {
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverStandby: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	e, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.UDP(dnsdefaults.NodeResolver + ":53")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	if kind := fmt.Sprintf("%T", u); !strings.Contains(kind, "resolver.") {
		t.Errorf("not a session of the resolver: %s", kind)
	}
}

// A hook left empty is a switch the engines never see.
func TestHooksAreAllFilled(t *testing.T) {
	hooks := &agentHooks{}
	hooks.fill(&agent.Agent{})
	v := reflect.ValueOf(hooks).Elem()
	for i := range v.NumField() {
		if v.Field(i).IsNil() {
			t.Errorf("hook %s is not filled", v.Type().Field(i).Name)
		}
	}
}
