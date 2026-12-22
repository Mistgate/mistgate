//go:build linux

package hostctl

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// fakeTables stands for the kernel's table list: `nft -f -` scripts add and delete tables in it, `nft list tables` prints it.
type fakeTables struct {
	have    map[string]bool
	lists   int
	refused bool
}

func (f *fakeTables) run(_ context.Context, stdin, name string, args ...string) ([]byte, error) {
	switch cmd := strings.Join(args, " "); {
	case name == "nft" && cmd == "list tables":
		f.lists++
		out := "table ip filter\n"
		for n := range f.have {
			out += "table inet " + n + "\n"
		}
		return []byte(out), nil
	case name == "nft" && cmd == "-f -":
		if f.refused {
			return []byte("Error: Could not process rule"), context.DeadlineExceeded
		}
		for _, l := range strings.Split(stdin, "\n") {
			if n, ok := strings.CutPrefix(l, "delete table inet "); ok {
				delete(f.have, n)
			}
			if n, ok := strings.CutPrefix(l, "table inet "); ok {
				f.have[strings.TrimSuffix(n, " {")] = true
			}
		}
		return nil, nil
	}
	return nil, nil
}

// "nft flush ruleset" takes the tables while the agent remembers them as installed: one look puts the hop table back and
// lets the next pass install the rest.
func TestRestoreTablesAfterAFlush(t *testing.T) {
	ctx := context.Background()
	h, _, _ := tunHost(t)
	f := &fakeTables{have: map[string]bool{}}
	h.run = f.run
	h.rly.addrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil }
	if gone, err := h.RestoreTables(ctx); err != nil || len(gone) != 0 || f.lists != 0 {
		t.Fatalf("with nothing installed nft is not run: %v %v, %d lists", gone, err, f.lists)
	}

	tun := Tunnel{Iface: "mgawg51820", Subnet4: netip.MustParsePrefix("10.66.0.0/24"), Addr4: netip.MustParseAddr("10.66.0.1"), UDPPort: 51820, DNSPorts: [2]uint16{15353, 15354}}
	relay := []Forward{{ID: "rly_a", Network: "udp", Port: 9443, ToIP: netip.MustParseAddr("203.0.113.9"), ToPort: 443}}
	pass := func() {
		t.Helper()
		if err := h.SetPortHops(ctx, []Hop{{InboundID: "inb_a", Network: "udp", From: 50000, To: 60000, Port: 443}}); err != nil {
			t.Fatal(err)
		}
		if err := h.SetTunnels(ctx, []Tunnel{tun}, nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetTunnelDNS(ctx, []Tunnel{tun}); err != nil {
			t.Fatal(err)
		}
		if err := h.SetRelays(ctx, relay); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	if gone, err := h.RestoreTables(ctx); err != nil || len(gone) != 0 {
		t.Fatalf("all four are there: %v %v", gone, err)
	}

	clear(f.have)
	gone, err := h.RestoreTables(ctx)
	slices.Sort(gone)
	if want := []string{NftTunnelTable, NftTunnelDNSTable, NftTable, NftRelayTable}; err != nil || !slices.Equal(gone, slices.Sorted(slices.Values(want))) {
		t.Fatalf("gone = %v (%v), want %v", gone, err, want)
	}
	if !f.have[NftTable] {
		t.Fatal("the hop table is not back")
	}
	// the other three come back with the next pass, which calls the same setters with the same sets
	if err := h.SetTunnels(ctx, []Tunnel{tun}, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetTunnelDNS(ctx, []Tunnel{tun}); err != nil {
		t.Fatal(err)
	}
	if err := h.SetRelays(ctx, relay); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{NftTunnelTable, NftTunnelDNSTable, NftRelayTable} {
		if !f.have[n] {
			t.Errorf("table %s is not back", n)
		}
	}

	// A table nft refuses now is not reported as installed: the next pass fails instead of saying ok.
	clear(f.have)
	f.refused = true
	if _, err := h.RestoreTables(ctx); err == nil {
		t.Fatal("the refused hop table was not reported")
	}
	if err := h.SetTunnels(ctx, []Tunnel{tun}, nil); err == nil {
		t.Fatal("SetTunnels answered ok without its table")
	}

	// And after Cleanup nothing is expected any more.
	f.refused = false
	if err := h.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	f.lists = 0
	if gone, err := h.RestoreTables(ctx); err != nil || len(gone) != 0 || f.lists != 0 {
		t.Fatalf("after Cleanup: %v %v, %d lists", gone, err, f.lists)
	}
}
