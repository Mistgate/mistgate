package dnstunnel

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/mistgate/mistgate/internal/node/hostctl"
)

func ia(iface, addr string) ifaceAddr {
	return ifaceAddr{iface: iface, addr: netip.MustParseAddr(addr)}
}

func addrs(list ...string) []netip.Addr {
	var out []netip.Addr
	for _, a := range list {
		out = append(out, netip.MustParseAddr(a))
	}
	return out
}

// The engine answers on the addresses the node is reached on, not on those of its own tunnels or of a container bridge, where a
// resolver's query never comes and an answer would go the wrong way.
func TestExternalAddrs(t *testing.T) {
	tunnel := hostctl.TunnelIface(51842)
	for name, c := range map[string]struct {
		in   []ifaceAddr
		want []netip.Addr
	}{
		"a node with its tunnels and a bridge": {
			in: []ifaceAddr{
				ia("lo", "127.0.0.1"), ia("eth0", "203.0.113.10"), ia("eth0", "fe80::1"), ia("eth0", "2001:db8::10"),
				ia(tunnel, "10.66.0.1"), ia(hostctl.WarpIface, "172.16.0.2"), ia("docker0", "172.17.0.1"), ia("br-1a2b3c", "172.18.0.1"),
			},
			want: addrs("203.0.113.10"),
		},
		"a tunnel interface with a public-looking address is still the node's own": {
			in:   []ifaceAddr{ia("eth0", "203.0.113.10"), ia(tunnel, "198.51.100.1"), ia(hostctl.WarpIface, "198.51.100.2")},
			want: addrs("203.0.113.10"),
		},
		"two public addresses, a second one on the same interface once": {
			in:   []ifaceAddr{ia("eth0", "203.0.113.10"), ia("eth0", "203.0.113.11"), ia("eth1", "198.51.100.7"), ia("eth1", "198.51.100.7")},
			want: addrs("203.0.113.10", "203.0.113.11", "198.51.100.7"),
		},
		"public addresses beat a private network beside them": {
			in:   []ifaceAddr{ia("eth0", "203.0.113.10"), ia("ens10", "10.0.0.2")},
			want: addrs("203.0.113.10"),
		},
		"a cloud 1:1 NAT has only a private address, and takes it": {
			in:   []ifaceAddr{ia("ens5", "10.0.0.5"), ia("docker0", "172.17.0.1"), ia(tunnel, "10.66.0.1"), ia("veth1234", "172.17.0.2")},
			want: addrs("10.0.0.5"),
		},
		"carrier-grade NAT counts as private": {
			in:   []ifaceAddr{ia("eth0", "100.64.3.4")},
			want: addrs("100.64.3.4"),
		},
		"an IPv4-mapped address is the IPv4 one": {
			in:   []ifaceAddr{ia("eth0", "::ffff:203.0.113.10")},
			want: addrs("203.0.113.10"),
		},
		"nothing usable": {
			in:   []ifaceAddr{ia("lo", "127.0.0.1"), ia("eth0", "169.254.1.2"), ia("eth0", "0.0.0.0"), ia("eth0", "224.0.0.1"), ia("eth0", "2001:db8::10"), ia(tunnel, "10.66.0.1")},
			want: nil,
		},
	} {
		if got := externalAddrs(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The real list of this machine is made of addresses the node could use: no loopback, no link-local, nothing of its own tunnel.
func TestHostAddrsOfThisMachine(t *testing.T) {
	got, err := hostAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range got {
		if !a.Is4() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
			t.Errorf("address %v is not one a node is reached on", a)
		}
	}
}
