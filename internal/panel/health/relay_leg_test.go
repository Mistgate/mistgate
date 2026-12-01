package health

import (
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A relay whose leg is pinned to IPv6 is checked at the exit's IPv6 address. The health round must see that check as the
// evidence of the target it probes, and key its monitor the way the access module reads it, or the relay is never usable.
func TestRelayOnAnIPv6LegKeepsItsEvidence(t *testing.T) {
	c := newCountryEnv(t)
	fx := newCountryRelayFixture(t, c)
	c.exec(`UPDATE node SET ipv6_entry = '2001:db8::7' WHERE id = 'de1'`)
	c.exec(`UPDATE node SET agent_caps = 'relay-forward/1 relay-forward/2' WHERE id = 'msk1'`)
	now := c.clock.Now()
	if err := c.st.CreateRelay(c.ctx, store.Relay{ID: "rly_v6", InboundID: fx.vless, ViaNodeID: "msk1", Network: "tcp", Port: 30443, Leg: store.RelayLegIPv6}, now); err != nil {
		t.Fatal(err)
	}
	on := true
	if err := c.st.UpdateRelay(c.ctx, "rly_v6", store.RelayPatch{Enabled: &on}, now); err != nil {
		t.Fatal(err)
	}
	c.exec(`UPDATE relay SET state = 'active' WHERE id = 'rly_v6'`)
	check := store.RelayCheck{At: now.Unix(), Network: "tcp", Port: 30443, To: "[2001:db8::7]:443",
		Leg: store.RelayStage{Status: "ok"}, Path: store.RelayStage{Status: "ok"}}
	check.Settle()
	if err := c.st.SetRelayCheck(c.ctx, "rly_v6", check); err != nil {
		t.Fatal(err)
	}

	c.s.invalidateSnapshot()
	rt := c.mustSnapshot().relayTargets[relayTargetID("rly_v6")]
	if rt == nil || rt.relay == nil || !rt.relay.link.Usable() {
		t.Fatalf("the health round dropped the check of the IPv6 leg: %+v", rt)
	}
	setCountryRelayMonitor(t, c, "rly_v6", true, 0)
	list, err := c.acc.ListRelays(c.ctx, connect.NewRequest(&adminv1.ListRelaysRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var got *adminv1.Relay
	for _, r := range list.Msg.Relays {
		if r.Id == "rly_v6" {
			got = r
		}
	}
	if got == nil || got.Check == nil || got.Monitor == nil {
		t.Fatalf("the access module keys the relay otherwise than the health round: %+v", got)
	}
}

// A relay leg on IPv6 to an exit without an IPv6 entry points at the address its doctor names: when that address changes the
// fleet builds the desired states again, and a report that changes nothing does not.
func TestIPv6LegFollowsTheDoctorsAddress(t *testing.T) {
	c := newCountryEnv(t)
	fx := newCountryRelayFixture(t, c)
	if err := c.st.CreateRelay(c.ctx, store.Relay{ID: "rly_v6", InboundID: fx.vless, ViaNodeID: "msk1", Network: "tcp", Port: 30443, Leg: store.RelayLegIPv6}, c.clock.Now()); err != nil {
		t.Fatal(err)
	}
	report := func(addrs string) {
		c.s.DoctorReport(c.ctx, "de1", &agentv1.DoctorReport{Results: []*agentv1.DoctorResult{{Id: "ipv6", Status: agentv1.DoctorStatus_DOCTOR_STATUS_OK,
			Params: map[string]string{"ipv6": "yes", "connect": "ok", "addrs": addrs}}}})
	}
	report("2001:db8::7/64")
	if n := c.fl.stateChanged.Load(); n != 1 {
		t.Fatalf("a first address: %d state changes, want 1", n)
	}
	report("2001:db8::7/64")
	if n := c.fl.stateChanged.Load(); n != 1 {
		t.Fatalf("the same address again: %d state changes, want still 1", n)
	}
	report("2001:db8::8/64")
	if n := c.fl.stateChanged.Load(); n != 2 {
		t.Fatalf("a moved address: %d state changes, want 2", n)
	}
}
