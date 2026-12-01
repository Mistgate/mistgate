package access

import (
	"strings"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The leg family of a relay (relay.proto Relay.leg): "auto" is IPv4, an IPv6 leg that may go the direct way needs an entry agent
// that carries it in userspace, and the relays of one pair that may use the bridge (one transport) have one family.

func createTCPRelay(f *relayFix, inbound *adminv1.Inbound) *adminv1.Relay {
	f.t.Helper()
	return must(f.s.CreateRelay(f.ctx, req(&adminv1.CreateRelayRequest{InboundId: inbound.Id, ViaNodeId: "nod_fi1", Mode: store.RelayModeAuto}))).Msg.Relay
}

func TestIPv6LegNeedsAnAgentThatCarriesIt(t *testing.T) {
	f := newRelayFix(t)
	r := createTCPRelay(f, addTCPRelayServer(f))
	if r.Leg != store.RelayLegAuto || r.ActiveLeg != store.RelayFamily4 || r.Ipv6LegSupported {
		t.Fatalf("a new relay: leg %q, family %q, ipv6 supported %v; want auto on IPv4 and an old agent", r.Leg, r.ActiveLeg, r.Ipv6LegSupported)
	}
	v6, auto, reverse := store.RelayLegIPv6, store.RelayModeAuto, store.RelayModeReverse
	// An automatic way may go direct, and an agent with only relay-forward/1 cannot carry a direct IPv6 leg.
	wantMsg(t, errOf2(f.update(&adminv1.UpdateRelayRequest{Id: r.Id, Leg: &v6})), "failed_precondition: agent_old: node=fi1")

	// Pinned to the bridge, the leg is the exit dialing the entry's site: no agent update is needed for that.
	if err := f.st.UpdateRelay(f.ctx, r.Id, store.RelayPatch{Mode: &reverse}, f.clock); err != nil {
		t.Fatal(err)
	}
	if got := must(f.update(&adminv1.UpdateRelayRequest{Id: r.Id, Leg: &v6})); got.Leg != store.RelayLegIPv6 || got.ActiveLeg != store.RelayFamily6 {
		t.Fatalf("a bridge-only relay pinned to IPv6: leg %q, family %q", got.Leg, got.ActiveLeg)
	}
	// It may not leave the bridge while the agent cannot carry the leg itself.
	wantMsg(t, errOf2(f.update(&adminv1.UpdateRelayRequest{Id: r.Id, Mode: &auto})), "failed_precondition: agent_old: node=fi1")

	f.sql(`UPDATE node SET agent_caps = 'relay-forward/1 relay-forward/2' WHERE id = 'nod_fi1'`)
	if got := must(f.update(&adminv1.UpdateRelayRequest{Id: r.Id, Mode: &auto})); got.Mode != store.RelayModeAuto || !got.Ipv6LegSupported {
		t.Fatalf("an updated agent: mode %q, ipv6 supported %v", got.Mode, got.Ipv6LegSupported)
	}
	audited := false
	for _, row := range f.audited("relay.update") {
		audited = audited || strings.Contains(row.Params, `"leg":"ipv6"`)
	}
	if !audited {
		t.Fatalf("the leg is not in the audit: %+v", f.audited("relay.update"))
	}
}

// The bridge is one transport per pair of nodes, so its relays cannot stand on two families; a relay that only goes direct does
// not use it, and its leg is its own.
func TestRelaysSharingABridgeShareTheLegFamily(t *testing.T) {
	f := newRelayFix(t)
	f.sql(`UPDATE node SET agent_caps = 'relay-forward/1 relay-forward/2' WHERE id = 'nod_fi1'`)
	second := must(f.s.CreateProfile(f.ctx, req(&adminv1.CreateProfileRequest{Protocol: "vless", Name: "Second TCP relay server",
		SettingsJson: `{"port":8443,"transport":"tcp","security":"reality","reality":{"target_kind":"site","target":"site.example.net:443","server_names":["site.example.net"],"short_ids":["aabbccdd"],"fingerprint":"chrome"},"xhttp":{"mode":"auto","x_padding_bytes":"100-1000"},"egress":"direct"}`}))).Msg.Profile
	a := createTCPRelay(f, addTCPRelayServer(f))
	b := createTCPRelay(f, f.inbound(second.Id, "nod_de1"))
	v6, auto, dnat := store.RelayLegIPv6, store.RelayModeAuto, store.RelayModeDNAT

	wantMsg(t, errOf2(f.update(&adminv1.UpdateRelayRequest{Id: a.Id, Leg: &v6})), "failed_precondition: leg_conflict: exit=de1")
	must(f.update(&adminv1.UpdateRelayRequest{Id: b.Id, Mode: &dnat}))
	must(f.update(&adminv1.UpdateRelayRequest{Id: a.Id, Leg: &v6}))
	wantMsg(t, errOf2(f.update(&adminv1.UpdateRelayRequest{Id: b.Id, Mode: &auto})), "failed_precondition: leg_conflict: exit=de1")
	must(f.update(&adminv1.UpdateRelayRequest{Id: b.Id, Leg: &v6}))
	if got := must(f.update(&adminv1.UpdateRelayRequest{Id: b.Id, Mode: &auto})); got.Mode != store.RelayModeAuto || got.ActiveLeg != store.RelayFamily6 {
		t.Fatalf("the pair on one family: mode %q, family %q", got.Mode, got.ActiveLeg)
	}
}
