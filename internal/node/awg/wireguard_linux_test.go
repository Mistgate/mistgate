//go:build linux

package awg

// Plain WireGuard on this engine (issue #221): with neutral AWG 2.0 parameters (Jc=Jmin=Jmax=0, S1-S4=0, H1-H4=1,2,3,4, no
// I1-I5, no 3.x keys) our server has to speak to a stock WireGuard client.
//
// TestStockWireGuard* need no root: the client is golang.zx2c4.com/wireguard, both tunnels end in netstack TUNs and the two
// devices talk UDP over loopback. TestStandStockWireGuardKernel is the same against the kernel's wireguard module, in the
// stand (stand_linux_test.go).

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/netstack"
	wgconn "golang.zx2c4.com/wireguard/conn"
	wgdevice "golang.zx2c4.com/wireguard/device"
	wgnetstack "golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/mistgate/mistgate/internal/node/awg/awgcfg"
	"github.com/mistgate/mistgate/internal/node/awg/awgtest"
	"github.com/mistgate/mistgate/internal/node/awg/awguapi"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// stockMTU leaves room for a 1280-byte payload in one packet.
const stockMTU = 1420

// stockLog counts the log templates of a device: the tests wait for the line that says what the device did with a packet.
type stockLog struct {
	mu   sync.Mutex
	seen map[string]int
}

func (l *stockLog) add(format string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]int{}
	}
	l.seen[format]++
}

func (l *stockLog) has(format string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen[format] > 0
}

// stockNode is the node's userspace backend with a netstack TUN where the node has a kernel one. SetPeers and Stats are the
// node's own; only what needs root (the TUN, its addresses and the link) is replaced.
type stockNode struct {
	*userspace
	tnet *netstack.Net
	log  stockLog
}

// Create is userspace.Create without the link: the same configuration (DeviceSet of what the engine parsed from the spec),
// applied through the same newConfiguredDevice, on the same UDP bind.
func (n *stockNode) Create(_ context.Context, name string, d deviceConfig) error {
	tun, tnet, err := netstack.CreateNetTUN([]netip.Addr{d.Tunnel.AddrV4.Addr(), d.Tunnel.AddrV6.Addr()}, nil, int(d.Tunnel.MTU))
	if err != nil {
		return err
	}
	logger := &device.Logger{Verbosef: n.log.add, Errorf: n.log.add}
	dev, err := newConfiguredDevice(tun, conn.NewDefaultBind(), logger, func(dev *device.Device) error {
		return dev.IpcSet(awguapi.DeviceSet(d.Version, d.PrivateKey, d.Port, d.Obf))
	})
	if err != nil {
		return err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.devs[name], n.tnet = dev, tnet
	return nil
}

func (n *stockNode) LinkUp(name string) bool {
	_, err := n.dev(name)
	return err == nil
}

func (n *stockNode) Destroy(_ context.Context, name string) error {
	n.mu.Lock()
	d := n.devs[name]
	delete(n.devs, name)
	n.mu.Unlock()
	if d != nil {
		_ = d.Down() // first: Close alone lets a late packet make the stack answer on a closed netstack TUN, which panics
		d.Close()
	}
	return nil
}

func (n *stockNode) Close() error { return nil } // the engine has destroyed every interface by now

// stockRig is one awg inbound of a real Engine with one credential, and an echo server inside its tunnel.
type stockRig struct {
	node   *stockNode
	p      profile
	d      tdev
	v4, v6 netip.Addr // the node's addresses inside the tunnel
}

func newStockRig(t *testing.T, obf awgcfg.Obfuscation) *stockRig {
	t.Helper()
	l, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(l.LocalAddr().(*net.UDPAddr).Port)
	_ = l.Close()

	p := newProfile(t, awgcfg.Version20, port, 1, obf)
	g := &stockRig{
		p: p, d: newDevice(t, p, 2),
		node: &stockNode{userspace: &userspace{log: slog.Default(), devs: map[string]*device.Device{}}},
		v4:   netip.MustParsePrefix(p.addr4()).Addr(), v6: netip.MustParsePrefix(p.addr6()).Addr(),
	}
	e := newEngine(engine.Env{}, g.node, BackendStatus{Mode: "userspace", Name: "userspace", Version: g.node.Version(), Available: true})
	t.Cleanup(func() { _ = e.Close(context.Background()) })
	sp := p.spec(t, "inb1", func(sp *plugin.InboundSpec) { sp.Tunnel.MTU = stockMTU })
	rep, err := e.Apply(context.Background(), sp, []plugin.UserCred{g.d.cred("cred1")})
	if err != nil || rep.CredCount != 1 || len(rep.Warnings) != 0 {
		t.Fatalf("Apply: %+v, %v", rep, err)
	}
	for _, a := range []netip.Addr{g.v4, g.v6} {
		pc, err := g.node.tnet.ListenUDPAddrPort(netip.AddrPortFrom(a, 7))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		go func() {
			buf := make([]byte, 2048)
			for {
				n, from, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				_, _ = pc.WriteTo(buf[:n], from)
			}
		}()
	}
	return g
}

// server is the node's view of the client.
func (g *stockRig) server(t *testing.T) awgcfg.PeerStat {
	t.Helper()
	st, err := g.node.Stats(context.Background(), ifacePrefix+strconv.Itoa(int(g.p.port)))
	if err != nil || len(st) != 1 || st[0].PublicKey != g.d.pub {
		t.Fatalf("server peers: %+v, %v", st, err)
	}
	return st[0]
}

func (g *stockRig) serverPeer(t *testing.T) *device.Peer {
	t.Helper()
	dev, err := g.node.dev(ifacePrefix + strconv.Itoa(int(g.p.port)))
	if err != nil {
		t.Fatal(err)
	}
	return dev.LookupPeer(device.NoisePublicKey(g.d.pub))
}

// stockClient is golang.zx2c4.com/wireguard, told only what a plain .conf says.
type stockClient struct {
	dev  *wgdevice.Device
	tnet *wgnetstack.Net
	log  stockLog
}

func (g *stockRig) client(t *testing.T, psk [32]byte) *stockClient {
	t.Helper()
	tun, tnet, err := wgnetstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(g.d.ip4()), netip.MustParseAddr(g.d.ip6())}, nil, stockMTU)
	if err != nil {
		t.Fatal(err)
	}
	c := &stockClient{tnet: tnet}
	c.dev = wgdevice.NewDevice(tun, wgconn.NewDefaultBind(), &wgdevice.Logger{Verbosef: c.log.add, Errorf: c.log.add})
	t.Cleanup(func() {
		_ = c.dev.Down() // see stockNode.Destroy
		c.dev.Close()
	})
	if err := c.dev.IpcSet(fmt.Sprintf("private_key=%x\npublic_key=%x\npreshared_key=%x\nendpoint=127.0.0.1:%d\nallowed_ip=0.0.0.0/0\nallowed_ip=::/0\n",
		g.d.priv, g.p.pub, psk, g.p.port)); err != nil {
		t.Fatal(err)
	}
	if err := c.dev.Up(); err != nil {
		t.Fatal(err)
	}
	return c
}

// server is the client's view of the node.
func (c *stockClient) server(t *testing.T) awgcfg.PeerStat {
	t.Helper()
	text, err := c.dev.IpcGet()
	if err != nil {
		t.Fatal(err)
	}
	st, err := awguapi.ParseStats(text)
	if err != nil || len(st) != 1 {
		t.Fatalf("client peers: %+v, %v", st, err)
	}
	return st[0]
}

// send puts one datagram for the node's echo server into the tunnel and returns the connection.
func (c *stockClient) send(t *testing.T, to netip.Addr, payload []byte) net.Conn {
	t.Helper()
	uc, err := c.tnet.DialUDPAddrPort(netip.AddrPort{}, netip.AddrPortFrom(to, 7))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = uc.Close() })
	_ = uc.SetDeadline(time.Now().Add(15 * time.Second)) // above the 5 s after which a lost handshake message is sent again
	if n, err := uc.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("send %d bytes to %s: %d, %v", len(payload), to, n, err)
	}
	return uc
}

// echo sends size random bytes there and expects the same back.
func (c *stockClient) echo(t *testing.T, to netip.Addr, size int) {
	t.Helper()
	want := make([]byte, size)
	_, _ = rand.Read(want)
	uc := c.send(t, to, want)
	got := make([]byte, 2048)
	n, err := uc.Read(got)
	if err != nil || !bytes.Equal(got[:n], want) {
		t.Fatalf("echo of %d bytes from %s: got %d bytes, %v", size, to, n, err)
	}
}

func TestStockWireGuardInterop(t *testing.T) {
	g := newStockRig(t, noObf())
	c := g.client(t, g.d.psk)
	sizes := []int{0, 32, 1252, 1280} // 1252 is a 1280-byte IPv4 packet
	total := 0
	for _, to := range []netip.Addr{g.v4, g.v6} {
		for _, size := range sizes {
			c.echo(t, to, size)
			total += size
		}
	}
	var srv, cli awgcfg.PeerStat
	if !awgtest.Wait(5*time.Second, func() bool { // a packet is counted after it is sent: the answer may be here before the counter
		srv, cli = g.server(t), c.server(t)
		return !srv.LastHS.IsZero() && !cli.LastHS.IsZero() && srv.RxBytes >= uint64(total) && srv.TxBytes >= uint64(total)
	}) {
		t.Fatalf("server %+v\nclient %+v", srv, cli)
	}

	// newHandshake waits until both sides hold another handshake than the given ones. Another, not a later one: the engines
	// stamp it with the wall clock, which may step back.
	newHandshake := func(who string, srvBefore, cliBefore time.Time) {
		t.Helper()
		if !awgtest.Wait(10*time.Second, func() bool {
			return !g.server(t).LastHS.Equal(srvBefore) && !c.server(t).LastHS.Equal(cliBefore)
		}) {
			t.Fatalf("no new handshake after %s expired the keys: server %v (was %v), client %v (was %v)",
				who, g.server(t).LastHS, srvBefore, c.server(t).LastHS, cliBefore)
		}
	}
	// A responder drops an initiation that follows the previous one within 20 ms, or carries the same 16 ms timestamp.
	spaced := func(since time.Time) {
		awgtest.Wait(time.Second, func() bool { return time.Since(since) > 50*time.Millisecond })
	}

	// The client starts a new handshake, as its rekey timer does after 120 s.
	spaced(srv.LastHS)
	c.dev.LookupPeer(wgdevice.NoisePublicKey(g.p.pub)).ExpireCurrentKeypairs()
	c.echo(t, g.v4, 32)
	newHandshake("the client", srv.LastHS, cli.LastHS)
	c.echo(t, g.v4, 1280)

	// The node starts one, as it does when it has something to send and its keys are too old: the stock client has to
	// accept our initiation.
	srv, cli = g.server(t), c.server(t)
	spaced(srv.LastHS)
	g.serverPeer(t).ExpireCurrentKeypairs()
	c.echo(t, g.v4, 32) // the request arrives under the old keys, the answer needs new ones
	newHandshake("the node", srv.LastHS, cli.LastHS)
	if !g.node.log.has("%v - Sending handshake initiation") || !c.log.has("%v - Received handshake initiation") {
		t.Fatal("the node did not start the last handshake")
	}
	c.echo(t, g.v4, 1280)
}

// The interop test is only worth what it can refuse: one differing value and there is no handshake.
func TestStockWireGuardRejectsAnyDifference(t *testing.T) {
	s1, h1 := noObf(), noObf()
	s1.S1 = 1
	h1.H1 = r("5")
	const unknownType = "Received message with unknown type"
	for _, tc := range []struct {
		name string
		obf  awgcfg.Obfuscation
		psk  bool // the client gets another preshared key
	}{
		{"wrong preshared key", noObf(), true},
		{"server S1=1", s1, false},
		{"server H1=5", h1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newStockRig(t, tc.obf)
			psk := g.d.psk
			if tc.psk {
				psk[0] ^= 0xff
			}
			c := g.client(t, psk)
			c.send(t, g.v4, []byte("hello")) // makes the client start a handshake
			// wait for the refusal itself, then look: the client refuses the answer made with another key, the node the packet
			refused := func() bool { return g.node.log.has(unknownType) }
			if tc.psk {
				refused = func() bool { return c.log.has("Received invalid response message from %s") }
			}
			if !awgtest.Wait(10*time.Second, refused) {
				t.Fatal("nobody refused the handshake")
			}
			if got := g.node.log.has(initiationLogFormat); got != tc.psk {
				t.Fatalf("the node read the initiation: %v, want %v", got, tc.psk)
			}
			if srv, cli := g.server(t), c.server(t); !srv.LastHS.IsZero() || !cli.LastHS.IsZero() {
				t.Fatalf("handshake although the two differ: server %+v\nclient %+v", srv, cli)
			}
		})
	}
}

// The kernel's wireguard module, configured by wg(8) from a plain config, against the engine in the stand.
func TestStandStockWireGuardKernel(t *testing.T) {
	s := newStand(t)
	if _, err := exec.LookPath("wg"); err != nil {
		t.Skip("wg (wireguard-tools) is not installed")
	}
	const iface = "wgstock"
	if out, err := s.cli.Run("ip", "link", "add", iface, "type", "wireguard"); err != nil {
		t.Skipf("the kernel has no wireguard: %v: %s", err, out)
	}
	p := newProfile(t, awgcfg.Version20, 51842, 1, noObf())
	d := newDevice(t, p, 2)
	s.apply(p.spec(t, "inb1"), d.cred("cred1"))

	conf := filepath.Join(t.TempDir(), "wg.conf")
	text := fmt.Sprintf("[Interface]\nPrivateKey = %s\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nEndpoint = %s:%d\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n",
		awgtest.B64(d.priv), awgtest.B64(p.pub), awgtest.B64(d.psk), srvAddr, p.port)
	if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cli.Must(t, "wg", "setconf", iface, conf)
	s.cli.Must(t, "ip", "addr", "add", d.ip4()+"/22", "dev", iface)
	s.cli.Must(t, "ip", "addr", "add", d.ip6()+"/64", "dev", iface, "nodad")
	s.cli.Must(t, "ip", "link", "set", iface, "mtu", "1280", "up")
	s.cli.Must(t, "ip", "route", "replace", "198.51.100.0/24", "dev", iface)
	s.cli.Must(t, "ip", "-6", "route", "replace", "2001:db8:2::/64", "dev", iface)

	handshaken := func() bool { // "<peer key>\t<unix time, 0 = never>"
		f := strings.Fields(s.cli.Must(t, "wg", "show", iface, "latest-handshakes"))
		return len(f) == 2 && f[1] != "0"
	}
	check := func() {
		t.Helper()
		if !awgtest.Wait(10*time.Second, handshaken) {
			t.Fatalf("no handshake: %s\nserver: %s", s.cli.Must(t, "wg", "show", iface), s.helper.Output())
		}
		for _, size := range []string{"0", "32", "1252"} { // 1252 makes a 1280-byte packet, the MTU
			if loss, out := awgtest.Ping(s.cli, "10.66.4.1", 3, 0, true, 200*time.Millisecond, "-s", size); loss != 0 {
				t.Fatalf("ping of %s bytes lost %d%%: %s", size, loss, out)
			}
		}
		s.mustPing(siteAddr, 3)
		s.mustPing(siteAddr6, 3)
		if got := awgtest.Whoami(s.cli, siteAddr, 8080); got != "198.51.100.1" {
			t.Fatalf("v4 whoami = %q, want the node's address behind masquerade", got)
		}
		if got := awgtest.Whoami(s.cli, siteAddr6, 8080); got != "2001:db8:2::1" {
			t.Fatalf("v6 whoami = %q (NAT66)", got)
		}
	}
	check()
	peers := s.peers("inb1")
	if len(peers) != 1 || peers[0].LastHS.IsZero() || peers[0].RxBytes == 0 || peers[0].TxBytes == 0 {
		t.Fatalf("server peers: %+v", peers)
	}

	// A new handshake: the client forgets the session with the peer and takes it from the config again.
	s.cli.Must(t, "wg", "set", iface, "peer", awgtest.B64(p.pub), "remove")
	s.cli.Must(t, "wg", "setconf", iface, conf)
	check()
	if after := s.peers("inb1"); len(after) != 1 || !after[0].LastHS.After(peers[0].LastHS) {
		t.Fatalf("no new handshake: %+v, before %+v", after, peers)
	}
}
