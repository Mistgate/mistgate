//go:build linux

package awg

// The panel's side of issue #221: the node engine is given what the panel sends for a plain WireGuard profile, and the
// stock client of wireguard_linux_test.go is given nothing but the .conf the panel renders.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/amnezia-vpn/amneziawg-go/v3/device"
	wgconn "golang.zx2c4.com/wireguard/conn"
	wgdevice "golang.zx2c4.com/wireguard/device"
	wgnetstack "golang.zx2c4.com/wireguard/tun/netstack"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	panelawg "github.com/mistgate/mistgate/internal/panel/protocols/awg"
	"github.com/mistgate/mistgate/internal/plugin"
)

func TestStockWireGuardFromPanelConf(t *testing.T) {
	l, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	port := l.LocalAddr().(*net.UDPAddr).Port
	_ = l.Close()

	// The panel: a new "wg" profile, its inbound and one device.
	panel := panelawg.New()
	input := json.RawMessage(`{"version":"wg"}`)
	settings, err := panel.NormalizeSettings(protocols.NormalizeInput{Input: input, Save: true, Merged: json.RawMessage(fmt.Sprintf(
		`{"version":"wg","port":%d,"mtu":1280,"egress":"direct","subnet4":"10.66.4.0/22","subnet6":"fd66:66:0:1::/64","obfuscation":{}}`, port))})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := panel.InitInbound(protocols.InboundInitInput{})
	if err != nil {
		t.Fatal(err)
	}
	spec, err := panel.BuildInbound(protocols.InboundInput{
		Profile: protocols.ProfileView{ID: "prf_1", Settings: settings}, Node: protocols.NodeView{Address: "127.0.0.1"},
		Enabled: true, SpecVersion: 1, PluginState: keys.State,
	})
	if err != nil {
		t.Fatal(err)
	}
	spec.ID = "inb1"
	issued, err := panel.IssueCredential(protocols.IssueInput{UserID: "usr_1", DeviceID: "dev_1", ProfileID: "prf_1", Settings: settings, PeerIndex: 2})
	if err != nil {
		t.Fatal(err)
	}
	frag, ok := panel.Render(protocols.RenderInput{
		Format: plugin.FormatAWGConf, Settings: settings, NodeAddr: "127.0.0.1", DeviceID: "dev_1",
		Inbound: protocols.InboundView{Port: uint16(port)}, InboundPublic: keys.Public, Peer: json.RawMessage(issued.Secret),
	})
	if !ok {
		t.Fatal("the panel renders no .conf")
	}

	// The node.
	node := &stockNode{userspace: &userspace{log: slog.Default(), devs: map[string]*device.Device{}}}
	e := newEngine(engine.Env{}, node, BackendStatus{Mode: "userspace", Name: "userspace", Version: node.Version(), Available: true})
	t.Cleanup(func() { _ = e.Close(context.Background()) })
	rep, err := e.Apply(context.Background(), spec, []plugin.UserCred{{CredID: "cred1", UserID: "usr_1", DeviceID: "dev_1", Data: issued.NodeData}})
	if err != nil || rep.CredCount != 1 || len(rep.Warnings) != 0 {
		t.Fatalf("Apply: %+v, %v", rep, err)
	}
	v4, v6 := spec.Tunnel.AddrV4.Addr(), spec.Tunnel.AddrV6.Addr()
	for _, a := range []netip.Addr{v4, v6} {
		pc, err := node.tnet.ListenUDPAddrPort(netip.AddrPortFrom(a, 7))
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

	// The client, from the text of the .conf alone. An unknown key fails the test, as it fails a stock app.
	var addrs []netip.Addr
	var mtu int
	var priv, peer strings.Builder
	key := func(b *strings.Builder, name, v string) {
		raw, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(raw) != 32 {
			t.Fatalf("%s is no key", name)
		}
		b.WriteString(name + "=" + hex.EncodeToString(raw) + "\n")
	}
	for _, line := range strings.Split(string(frag.Data), "\n") {
		if line == "" || line == "[Interface]" || line == "[Peer]" {
			continue
		}
		k, v, _ := strings.Cut(line, " = ")
		switch k {
		case "Address":
			for _, a := range strings.Split(v, ", ") {
				addrs = append(addrs, netip.MustParsePrefix(a).Addr())
			}
		case "DNS":
		case "MTU":
			if mtu, err = strconv.Atoi(v); err != nil {
				t.Fatal(err)
			}
		case "PrivateKey":
			key(&priv, "private_key", v)
		case "PublicKey":
			key(&peer, "public_key", v) // the first line of the peer for the UAPI: the .conf writes it first too
		case "PresharedKey":
			key(&peer, "preshared_key", v)
		case "AllowedIPs":
			for _, a := range strings.Split(v, ", ") {
				peer.WriteString("allowed_ip=" + a + "\n")
			}
		case "Endpoint":
			peer.WriteString("endpoint=" + v + "\n")
		case "PersistentKeepalive":
			peer.WriteString("persistent_keepalive_interval=" + v + "\n")
		default:
			t.Fatalf("the .conf has %q, which WireGuard does not know", k)
		}
	}
	tun, tnet, err := wgnetstack.CreateNetTUN(addrs, nil, mtu)
	if err != nil {
		t.Fatal(err)
	}
	c := &stockClient{tnet: tnet}
	c.dev = wgdevice.NewDevice(tun, wgconn.NewDefaultBind(), &wgdevice.Logger{Verbosef: c.log.add, Errorf: c.log.add})
	t.Cleanup(func() {
		_ = c.dev.Down() // see stockNode.Destroy
		c.dev.Close()
	})
	if err := c.dev.IpcSet(priv.String() + peer.String()); err != nil {
		t.Fatal(err)
	}
	if err := c.dev.Up(); err != nil {
		t.Fatal(err)
	}
	for _, to := range []netip.Addr{v4, v6} {
		for _, size := range []int{0, 32, 1200} {
			c.echo(t, to, size)
		}
	}
	if st := c.server(t); st.LastHS.IsZero() {
		t.Fatalf("no handshake: %+v", st)
	}
}
