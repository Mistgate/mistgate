//go:build !js

package store

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

// The address a leg of each family points at. The store never resolves anything; it only says which address a relay would use
// with what is known of the node now.
func TestLegHost(t *testing.T) {
	doctor := IPv6Doctor{State: IPv6OK, Src: "2001:db8::a", Addrs: []netip.Prefix{netip.MustParsePrefix("2001:db8::a/64")}}
	cases := []struct {
		name, family string
		addrs        NodeAddrs
		host         string
		ok           bool
	}{
		{"ipv4 is the node's own address", RelayFamily4, NodeAddrs{Address: "de1.example.com", IPv6Entry: "2001:db8::5", IPv6: doctor}, "de1.example.com", true},
		{"ipv4 with no address", RelayFamily4, NodeAddrs{IPv6Entry: "2001:db8::5"}, "", false},
		{"the ipv6 entry wins over the doctor", RelayFamily6, NodeAddrs{Address: "de1.example.com", IPv6Entry: "2001:db8::5", IPv6: doctor}, "2001:db8::5", true},
		{"ipv6 from the doctor", RelayFamily6, NodeAddrs{Address: "de1.example.com", IPv6: doctor}, "2001:db8::a", true},
		{"ipv6 with nothing known", RelayFamily6, NodeAddrs{Address: "de1.example.com"}, "", false},
		{"a unique-local entry is not usable", RelayFamily6, NodeAddrs{Address: "de1.example.com", IPv6Entry: "fd00::5"}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if host, ok := tc.addrs.LegHost(tc.family); host != tc.host || ok != tc.ok {
				t.Fatalf("LegHost(%s) = %q %v; want %q %v", tc.family, host, ok, tc.host, tc.ok)
			}
		})
	}
}

// The leg column (migration 00161): "auto" is IPv4, a pinned IPv6 is the family from the start, and a change of the family (not
// of the word) is a new forward the agent has not reported on yet.
func TestRelayLegStore(t *testing.T) {
	st := openTemp(t)
	relayFixture(t, st)
	ctx := context.Background()
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	activeLeg := func(id string) string {
		t.Helper()
		var v string
		if err := st.R.QueryRowContext(ctx, `SELECT active_leg FROM relay WHERE id = ?`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	if err := st.CreateRelay(ctx, Relay{ID: "rly_a", InboundID: "inb_de1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 8443}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.Leg != RelayLegAuto || l.ActiveFamily() != RelayFamily4 || activeLeg("rly_a") != RelayFamily4 {
		t.Fatalf("a new relay = leg %q, family %q, column %q; want auto on IPv4", l.Leg, l.ActiveFamily(), activeLeg("rly_a"))
	}
	if err := st.CreateRelay(ctx, Relay{ID: "rly_b", InboundID: "inb_nl1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 9443, Leg: RelayLegIPv6}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_b"); l.ActiveFamily() != RelayFamily6 || activeLeg("rly_b") != RelayFamily6 {
		t.Fatalf("a relay made on IPv6 = family %q, column %q", l.ActiveFamily(), activeLeg("rly_b"))
	}

	on, v4 := true, RelayLegIPv4
	if err := st.UpdateRelay(ctx, "rly_a", RelayPatch{Enabled: &on}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RelaysApplied(ctx, "nod_fi1", []RelayApplied{{ID: "rly_a", OK: true, ToIP: "192.0.2.10"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRelay(ctx, "rly_a", RelayPatch{Leg: &v4}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.Leg != RelayLegIPv4 || l.State != "active" || l.ToIP != "192.0.2.10" {
		t.Fatalf("auto pinned to ipv4 is the same forward: leg %q, state %q, to %q", l.Leg, l.State, l.ToIP)
	}
	v6 := RelayLegIPv6
	if err := st.UpdateRelay(ctx, "rly_a", RelayPatch{Leg: &v6}, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.ActiveFamily() != RelayFamily6 || activeLeg("rly_a") != RelayFamily6 || l.State != "pending" || l.ToIP != "" || !l.Enabled {
		t.Fatalf("a leg moved to IPv6 = family %q, column %q, state %q, to %q, on %v", l.ActiveFamily(), activeLeg("rly_a"), l.State, l.ToIP, l.Enabled)
	}
}
