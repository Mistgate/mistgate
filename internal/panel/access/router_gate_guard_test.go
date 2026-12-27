package access

import (
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// gateOn makes a node the routers' gate under r.example.com.
func (e *env) gateOn(nodeID string) {
	e.t.Helper()
	if err := e.st.SetRouterGate(e.ctx, nodeID, "r.example.com", true, e.clock); err != nil {
		e.t.Fatal(err)
	}
}

// The gate's TCP 443 is kept as a mirror's: from a relay, from a server that would take it, from an address that would, and its
// name from a REALITY target.
func TestRouterGateKeepsItsPort(t *testing.T) {
	t.Run("relays", func(t *testing.T) {
		f := newRelayFix(t)
		tcp := addTCPRelayServer(f)
		f.s.SetRelayGateForTest(allowRelays)
		f.s.SetRelaySettleForTest(allowRelays)
		f.gateOn("nod_fi1")
		port := uint32(plugin.SubHostPort)
		_, err := f.s.CreateRelay(f.ctx, req(&adminv1.CreateRelayRequest{InboundId: tcp.Id, ViaNodeId: "nod_fi1", Port: port, Mode: store.RelayModeDNAT}))
		wantCoded(t, err, connect.CodeFailedPrecondition, "router_gate_relay_conflict", map[string]string{"node": "fi1"})
		if relay := must(f.create(tcp.Id, "nod_fi1", 0)); relay.Port == port {
			t.Fatal("automatic port selection picked the gate's 443")
		}
	})

	t.Run("servers", func(t *testing.T) {
		e := newEnv(t)
		e.node("nod_m", "m", "m.example.com", "active")
		own := e.vlessSelfProfile("own")
		e.inbound(own.Id, "nod_m")
		e.gateOn("nod_m")
		ver := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: own.Id}))).Msg.Profile.Version
		_, err := e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: own.Id, ExpectedVersion: ver, DryRun: true,
			SettingsJson: new(`{"reality":{"target_kind":"site","target":"www.example.org:443"}}`)}))
		wantCoded(t, err, connect.CodeFailedPrecondition, "router_gate_inbound_unfit", map[string]string{"node": "m", "reason": plugin.SubHostRealityForeign})
	})

	t.Run("a REALITY target", func(t *testing.T) {
		e := newEnv(t)
		e.node("nod_m", "m", "m.example.com", "active")
		e.node("nod_other", "other", "other.example.com", "active")
		in := e.inbound(e.vlessProfile("site").Id, "nod_other")
		e.gateOn("nod_m")
		_, err := e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: in.Id, RealityTargetOverride: new("gate.r.example.com:443")}))
		wantCoded(t, err, connect.CodeInvalidArgument, "reality_target_own", map[string]string{"target": "gate.r.example.com:443", "node": "other"})
	})

	t.Run("the address", func(t *testing.T) {
		e := newEnv(t)
		e.node("nod_m", "m", "m.example.com", "active")
		e.inbound(e.vlessSelfProfile("own").Id, "nod_m")
		e.inbound(e.profile("hy2", `{"tls_mode":"self_signed"}`).Id, "nod_m")
		e.gateOn("nod_m")
		err := e.s.MirrorAddressRefusal(e.ctx, must(e.st.Node(e.ctx, "nod_m")), "203.0.113.9")
		wantCoded(t, err, connect.CodeFailedPrecondition, "router_gate_inbound_unfit", map[string]string{"node": "m", "reason": plugin.SubHostHysteria2Site})
	})
}
