//go:build !js

package store

import (
	"context"
	"encoding/json"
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

	if err := st.CreateRelay(ctx, Relay{ID: "rly_a", InboundID: "inb_de1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 8443}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.Leg != RelayLegAuto || l.ActiveFamily() != RelayFamily4 {
		t.Fatalf("a new relay = leg %q, family %q; want auto on IPv4", l.Leg, l.ActiveFamily())
	}
	if err := st.CreateRelay(ctx, Relay{ID: "rly_b", InboundID: "inb_nl1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 9443, Leg: RelayLegIPv6}, now); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_b"); l.ActiveFamily() != RelayFamily6 {
		t.Fatalf("a relay made on IPv6 = family %q", l.ActiveFamily())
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
	if l := mustRelay(t, st, "rly_a"); l.ActiveFamily() != RelayFamily6 || l.State != "pending" || l.ToIP != "" || !l.Enabled {
		t.Fatalf("a leg moved to IPv6 = family %q, state %q, to %q, on %v", l.ActiveFamily(), l.State, l.ToIP, l.Enabled)
	}
}

// A forward the panel leaves out marks its relay failed, unless the relay changed since the build read it: a build that raced
// the owner's change must not undo it.
func TestRelayWithheldLeavesANewerChange(t *testing.T) {
	st := openTemp(t)
	relayFixture(t, st)
	ctx := context.Background()
	now := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	if err := st.CreateRelay(ctx, Relay{ID: "rly_a", InboundID: "inb_de1_hy", ViaNodeID: "nod_fi1", Network: "udp", Port: 8443, Leg: RelayLegIPv6}, now); err != nil {
		t.Fatal(err)
	}
	on, v4 := true, RelayLegIPv4
	if err := st.UpdateRelay(ctx, "rly_a", RelayPatch{Enabled: &on}, now); err != nil {
		t.Fatal(err)
	}
	read := mustRelay(t, st, "rly_a")
	if err := st.UpdateRelay(ctx, "rly_a", RelayPatch{Leg: &v4}, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.RelayWithheld(ctx, "rly_a", "nod_fi1", "agent_old", read.UpdatedAt, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.State != "pending" {
		t.Fatalf("a stale build overwrote the owner's change: state %q, error %q", l.State, l.LastError)
	}
	read = mustRelay(t, st, "rly_a")
	if err := st.RelayWithheld(ctx, "rly_a", "nod_fi1", "agent_old", read.UpdatedAt, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if l := mustRelay(t, st, "rly_a"); l.State != "failed" || l.LastError != "agent_old" {
		t.Fatalf("a forward left out: state %q, error %q", l.State, l.LastError)
	}
}

func TestRelayLegOtherLegSQLite(t *testing.T) { relayLegStoreProof(t, openTemp(t)) }

func TestLegDead(t *testing.T) {
	for _, code := range []string{"broken", "timeout", "refused", "other", "no_route", "no_ipv6_address"} {
		if !legDead(code) {
			t.Errorf("%s is a dead leg", code)
		}
	}
	for _, code := range []string{"", "lossy", "busy", "node_offline", "exit_offline", "agent_too_old", "failed", "spec", "unverifiable"} {
		if legDead(code) {
			t.Errorf("%q says nothing about the leg", code)
		}
	}
}

// The counts a probe carries: a pass counts once per half hour up to three, a dead leg clears the passes and counts a failure
// up to sixteen, an undetermined code touches nothing, and a new target starts from zero.
func TestNextOtherLeg(t *testing.T) {
	const to, network = "[2001:db8::10]:443", "udp"
	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ok := func(at time.Time) RelayStage { return RelayStage{Status: "ok", At: at.Unix()} }
	fail := func(code string, at time.Time) RelayStage {
		return RelayStage{Status: "fail", Code: code, At: at.Unix()}
	}
	next := func(prev RelayOtherLeg, leg RelayStage) RelayOtherLeg {
		return NextOtherLeg(prev, "6", to, network, leg, RelayStage{})
	}

	o := next(RelayOtherLeg{}, ok(t0))
	if o.OKStreak != 1 || o.OKAt != t0.Unix() || o.FailStreak != 0 || o.Family != "6" || o.To != to || o.Network != network || o.Leg.Status != "ok" {
		t.Fatalf("the first pass = %+v", o)
	}
	if again := next(o, ok(t0.Add(29*time.Minute))); again.OKStreak != 1 || again.OKAt != t0.Unix() {
		t.Fatalf("a pass inside the half hour counted: %+v", again)
	}
	o = next(o, ok(t0.Add(30*time.Minute)))
	o = next(o, ok(t0.Add(60*time.Minute)))
	o = next(o, ok(t0.Add(90*time.Minute)))
	if o.OKStreak != 3 || o.OKAt != t0.Add(60*time.Minute).Unix() {
		t.Fatalf("the streak is capped at three: %+v", o)
	}

	// what is not a finding about the leg leaves the counts alone, whatever it does to the stage
	for _, leg := range []RelayStage{fail("lossy", t0.Add(2*time.Hour)), fail("busy", t0.Add(2*time.Hour)), fail("node_offline", t0.Add(2*time.Hour)),
		{Status: "skipped", Code: "unverifiable", At: t0.Add(2 * time.Hour).Unix()}} {
		if u := next(o, leg); u.OKStreak != 3 || u.OKAt != o.OKAt || u.FailStreak != 0 || u.Leg != leg {
			t.Errorf("%s changed the counts: %+v", leg.Code, u)
		}
	}
	dead := next(o, fail("timeout", t0.Add(2*time.Hour)))
	if dead.OKStreak != 0 || dead.OKAt != 0 || dead.FailStreak != 1 {
		t.Fatalf("a dead leg = %+v", dead)
	}
	for i := 0; i < 20; i++ {
		dead = next(dead, fail("refused", t0.Add(3*time.Hour)))
	}
	if dead.FailStreak != 16 {
		t.Fatalf("the failures are capped at sixteen: %+v", dead)
	}
	if healed := next(dead, ok(t0.Add(4*time.Hour))); healed.FailStreak != 0 || healed.OKStreak != 1 {
		t.Fatalf("a pass after failures = %+v", healed)
	}

	// another target or network: nothing carries over
	if moved := NextOtherLeg(o, "6", "[2001:db8::11]:443", network, ok(t0.Add(5*time.Hour)), RelayStage{}); moved.OKStreak != 1 || moved.FailStreak != 0 {
		t.Errorf("a new address kept the counts: %+v", moved)
	}
	if moved := NextOtherLeg(o, "6", to, "tcp", fail("broken", t0.Add(5*time.Hour)), RelayStage{}); moved.OKStreak != 0 || moved.FailStreak != 1 {
		t.Errorf("a new network kept the counts: %+v", moved)
	}
}

// A stored probe is the answer only for the target the other family has now: it goes stale with the exit's address or port.
func TestOtherLegForGoesStaleWithTheTarget(t *testing.T) {
	in := FleetInboundRow{ID: "inb_a"}
	stored := func(l RelayLink, o RelayOtherLeg) RelayLink {
		b, _ := json.Marshal(map[string]any{"other_leg": o})
		l.CheckJSON = string(b)
		return l
	}
	link := RelayLink{Relay: Relay{ID: "rly_a", Network: "udp", Leg: RelayLegAuto}}
	exit := NodeAddrs{Address: "192.0.2.10", IPv6Entry: "2001:db8::10"}
	o := RelayOtherLeg{Family: "6", To: "[2001:db8::10]:443", Network: "udp", Leg: RelayStage{Status: "ok"}}

	if link.OtherFamily() != "6" || (RelayLink{Relay: Relay{Leg: RelayLegIPv6}}).OtherFamily() != "4" {
		t.Fatal("the other family of a leg on IPv4 is 6 and of one on IPv6 is 4")
	}
	if got, ok := stored(link, o).OtherLegFor(in, exit, 443); !ok || got != o {
		t.Fatalf("a probe of the present target = %+v %v", got, ok)
	}
	for name, c := range map[string]struct {
		o      RelayOtherLeg
		exit   NodeAddrs
		listen uint16
	}{
		"the exit's address changed": {o, NodeAddrs{Address: "192.0.2.10", IPv6Entry: "2001:db8::11"}, 443},
		"the exit's port changed":    {o, exit, 8443},
		"the network changed":        {RelayOtherLeg{Family: "6", To: o.To, Network: "tcp"}, exit, 443},
		"it is of the family in use": {RelayOtherLeg{Family: "4", To: "192.0.2.10:443", Network: "udp"}, exit, 443},
		"the address went away":      {o, NodeAddrs{Address: "192.0.2.10"}, 443},
	} {
		if got, ok := stored(link, c.o).OtherLegFor(in, c.exit, c.listen); ok {
			t.Errorf("%s: the stale probe was returned: %+v", name, got)
		}
	}
	// an exit with no address of the family: the probe that said so is the answer until the exit gets one
	none := RelayOtherLeg{Family: "6", Network: "udp", Leg: RelayStage{Status: "fail", Code: "no_ipv6_address"}}
	if got, ok := stored(link, none).OtherLegFor(in, NodeAddrs{Address: "192.0.2.10"}, 443); !ok || got != none {
		t.Errorf("a probe of an exit without an address = %+v %v", got, ok)
	}
	if _, ok := stored(link, none).OtherLegFor(in, exit, 443); ok {
		t.Error("the exit got an address and the no-address probe stayed")
	}
	if _, ok := link.OtherLegFor(in, exit, 443); ok {
		t.Error("a relay with no probe has one")
	}
}
