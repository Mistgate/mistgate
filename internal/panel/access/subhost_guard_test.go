package access

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// TCP 443 of the subscription host must stay the node's own site: REALITY with another site as its target there is refused on
// the host and nowhere else; REALITY whose target is the node itself, and another port, stay allowed; a profile turned to
// another site later is refused while it sits on the host's 443; and the inbound that keeps the host fit cannot go.
func TestSubscriptionHostRefusesWhatMakesItUnfit(t *testing.T) {
	e := newEnv(t)
	e.s.SetSubHostRoles(func(nodeID string) (plugin.SubHostRole, bool) {
		return plugin.SubHostRole{Names: []string{"sub.example.com"}, Path: "/p"}, nodeID == "nod_host"
	})
	e.node("nod_host", "host", "host.example.com", "active")
	e.node("nod_other", "other", "other.example.com", "active")
	site := e.vlessProfile("vless site")
	self := e.vlessSelfProfile("vless self")

	unfit := map[string]string{"node": "host", "reason": plugin.SubHostRealityForeign}
	_, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: site.Id, NodeId: "nod_host"}))
	wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_inbound_unfit", unfit)
	if n := e.count(`SELECT count(*) FROM inbound`); n != 0 {
		t.Fatalf("a refused inbound was written: %d", n)
	}
	if _, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: site.Id, NodeId: "nod_host", PortOverride: 8443})); err != nil {
		t.Fatalf("another site on another port of the host: %v", err)
	}
	if _, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: site.Id, NodeId: "nod_other"})); err != nil {
		t.Fatalf("another site on a node that is not the host: %v", err)
	}
	created, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: self.Id, NodeId: "nod_host"}))
	if err != nil {
		t.Fatalf("the node's own site on the host: %v", err)
	}
	settings := `{"reality":{"target_kind":"site","target":"www.example.org:443"}}`
	ver := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: self.Id}))).Msg.Profile.Version
	_, err = e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: self.Id, ExpectedVersion: ver, SettingsJson: &settings}))
	wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_inbound_unfit", unfit)

	// The host's only site on 443 cannot be removed or switched off: the role would have no site to fall back to.
	_, err = e.s.DeleteInbound(e.ctx, req(&adminv1.DeleteInboundRequest{InboundId: created.Msg.Inbound.Id}))
	wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_inbound_unfit", map[string]string{"node": "host", "reason": plugin.SubHostSiteNameRequired})
	off := false
	_, err = e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: created.Msg.Inbound.Id, Enabled: &off}))
	wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_inbound_unfit", map[string]string{"node": "host", "reason": plugin.SubHostSiteNameRequired})
}

func TestRemoveProfileFromNodesPreservesSubscriptionHostSite(t *testing.T) {
	e := newEnv(t)
	e.node("nod_other", "other", "other.example.com", "active")
	e.node("nod_host", "host", "host.example.com", "active")
	const name = "node site"
	p := e.vlessSelfProfile(name)
	e.inbound(p.Id, "nod_other")
	e.inbound(p.Id, "nod_host")
	e.s.SetSubHostRoles(func(nodeID string) (plugin.SubHostRole, bool) {
		return plugin.SubHostRole{Names: []string{"sub.example.com"}, Path: "/p"}, nodeID == "nod_host"
	})

	for _, deleteProfile := range []bool{false, true} {
		_, err := e.removeFrom(p.Id, deleteProfile, name, "nod_other", "nod_host")
		wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_inbound_unfit", map[string]string{"node": "host", "reason": plugin.SubHostSiteNameRequired})
		if nodes := e.nodeIDsOf(p.Id); len(nodes) != 2 {
			t.Fatalf("refused batch (delete_profile=%v) changed the profile's deployments: %v", deleteProfile, nodes)
		}
	}
	if removed := must(e.removeFrom(p.Id, false, "", "nod_other")); removed.Removed != 1 {
		t.Fatalf("removal from a non-host: %+v", removed)
	}
	if nodes := e.nodeIDsOf(p.Id); len(nodes) != 1 || nodes[0] != "nod_host" {
		t.Fatalf("remaining deployments = %v, want only the subscription host", nodes)
	}
}

func TestSubscriptionHostReservesTCPPortFromRelayMutations(t *testing.T) {
	f := newRelayFix(t)
	tcp := addTCPRelayServer(f)
	const node = "nod_fi1"
	port, otherPort := uint32(plugin.SubHostPort), uint32(8443)
	on, off := true, false
	f.s.SetRelayGateForTest(allowRelays)
	f.s.SetRelaySettleForTest(allowRelays)
	legacy := must(f.create(tcp.Id, node, port))
	must(f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Enabled: &on}))

	roleOf := func(nodeID string) (plugin.SubHostRole, bool) {
		return plugin.SubHostRole{Names: []string{"sub.example.com"}, Path: "/p"}, nodeID == node
	}
	f.s.SetSubHostRoles(roleOf)
	wantReserved := func(err error) {
		t.Helper()
		wantCoded(t, err, connect.CodeFailedPrecondition, "sub_host_relay_conflict", map[string]string{"node": "fi1"})
	}
	mode := store.RelayModeReverse
	_, err := f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Mode: &mode})
	wantReserved(err)
	must(f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Enabled: &off}))
	_, err = f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Enabled: &on})
	wantReserved(err)

	f.s.SetSubHostRoles(nil)
	f.s.SetRelayGateForTest(func(context.Context, store.RelayLink) error {
		f.s.SetSubHostRoles(roleOf)
		return nil
	})
	_, err = f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Enabled: &on})
	wantReserved(err)
	f.s.SetRelayGateForTest(allowRelays)
	if f.relayOf(legacy.Id).Enabled {
		t.Fatal("a refused relay was switched on")
	}
	must(f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Port: &otherPort}))
	_, err = f.update(&adminv1.UpdateRelayRequest{Id: legacy.Id, Port: &port})
	wantReserved(err)
	if got := f.relayOf(legacy.Id).Port; uint32(got) != otherPort {
		t.Errorf("a refused move changed the relay's port to %d", got)
	}
	must(f.s.DeleteRelay(f.ctx, req(&adminv1.DeleteRelayRequest{Id: legacy.Id})))

	for _, mode := range []string{store.RelayModeAuto, store.RelayModeDNAT, store.RelayModeReverse} {
		_, err := f.s.CreateRelay(f.ctx, req(&adminv1.CreateRelayRequest{InboundId: tcp.Id, ViaNodeId: node, Port: port, Mode: mode}))
		wantReserved(err)
	}
	if got := must(f.create(tcp.Id, node, 0)); got.Port == port {
		t.Errorf("automatic port selection picked reserved TCP port %d", port)
	}
	udp := must(f.create(f.server.Id, node, port))
	if got := must(f.update(&adminv1.UpdateRelayRequest{Id: udp.Id, Enabled: &on})); !got.Enabled {
		t.Error("UDP on the subscription port should still work")
	}
}

func TestSubscriptionHostReallocatesDormantRelayBridge(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enabled     bool
		enable      bool
		upgradeExit bool
	}{
		{name: "active DNAT to auto", enabled: true},
		{name: "disabled DNAT to auto"},
		{name: "enable legacy auto", enable: true},
		{name: "exit gains reverse capability after switching to auto", enabled: true, upgradeExit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRelayFix(t)
			in := addTCPRelayServer(f)
			const node = "nod_fi1"
			f.sql(`UPDATE node SET agent_caps = 'relay-forward/1 relay-reverse/1' WHERE id IN ('nod_fi1', 'nod_de1')`)
			f.s.SetRelayGateForTest(allowRelays)
			f.s.SetRelaySettleForTest(allowRelays)
			auto, dnat := store.RelayModeAuto, store.RelayModeDNAT
			relay := must(f.s.CreateRelay(f.ctx, req(&adminv1.CreateRelayRequest{
				InboundId: in.Id, ViaNodeId: node, Port: 8443, Mode: auto,
			}))).Msg.Relay
			if tc.enabled {
				must(f.update(&adminv1.UpdateRelayRequest{Id: relay.Id, Enabled: new(true)}))
			}
			must(f.update(&adminv1.UpdateRelayRequest{Id: relay.Id, Mode: &dnat}))
			before := must(f.st.Node(f.ctx, node))
			if before.BridgePort != plugin.SubHostPort || before.BridgePath == "" {
				t.Fatalf("fixture did not retain a dormant bridge on 443: port %d path %q", before.BridgePort, before.BridgePath)
			}
			f.s.SetSubHostRoles(func(nodeID string) (plugin.SubHostRole, bool) {
				return plugin.SubHostRole{Names: []string{"sub.example.com"}, Path: "/p", SiteName: "site.example.com"}, nodeID == node
			})

			change := &adminv1.UpdateRelayRequest{Id: relay.Id, Mode: &auto}
			if tc.enable {
				// A legacy relay switched back to auto before the fix still holds the conflicting endpoint.
				if err := f.st.UpdateRelay(f.ctx, relay.Id, store.RelayPatch{Mode: &auto}, f.clock); err != nil {
					t.Fatal(err)
				}
				change.Mode, change.Enabled = nil, new(true)
			}
			if tc.upgradeExit {
				f.sql(`UPDATE node SET agent_caps = 'relay-forward/1' WHERE id = 'nod_de1'`)
			}
			after := must(f.update(change))
			if after.Mode != auto || after.Port != relay.Port || after.Enabled != (tc.enabled || tc.enable) {
				t.Fatalf("relay update = mode %s, port %d, enabled %v", after.Mode, after.Port, after.Enabled)
			}
			if tc.upgradeExit {
				f.sql(`UPDATE node SET agent_caps = 'relay-forward/1 relay-reverse/1' WHERE id = 'nod_de1'`)
				f.s.ControlRelay(f.ctx, relay.Id)
			}
			entry := must(f.st.Node(f.ctx, node))
			if entry.BridgePort < 1024 || uint32(entry.BridgePort) == after.Port || entry.BridgePath != before.BridgePath {
				t.Fatalf("bridge endpoint after update = port %d path %q, want a separate port and path %q", entry.BridgePort, entry.BridgePath, before.BridgePath)
			}
		})
	}
}

// A mirror's TCP 443 is kept from relays and bridges the same way.
func TestSubscriptionMirrorReservesTCPPortFromRelays(t *testing.T) {
	f := newRelayFix(t)
	tcp := addTCPRelayServer(f)
	const node = "nod_fi1"
	port, on := uint32(plugin.SubHostPort), true
	f.s.SetRelayGateForTest(allowRelays)
	f.s.SetRelaySettleForTest(allowRelays)
	bridge := must(f.s.ensureBridgeEndpoint(f.ctx, node, nil))
	if bridge.BridgePort != plugin.SubHostPort {
		t.Fatalf("bridge before the mirror = %d, want 443", bridge.BridgePort)
	}
	if err := f.st.SetSubMirror(f.ctx, node, "m1.example.com", f.clock); err != nil {
		t.Fatal(err)
	}
	refused := func(err error) {
		t.Helper()
		wantCoded(t, err, connect.CodeFailedPrecondition, "sub_mirror_relay_conflict", map[string]string{"node": "fi1"})
	}
	_, err := f.s.CreateRelay(f.ctx, req(&adminv1.CreateRelayRequest{InboundId: tcp.Id, ViaNodeId: node, Port: port, Mode: store.RelayModeDNAT}))
	refused(err)
	relay := must(f.create(tcp.Id, node, 0))
	if relay.Port == port {
		t.Fatal("automatic port selection picked the mirror's 443")
	}
	_, err = f.update(&adminv1.UpdateRelayRequest{Id: relay.Id, Port: &port})
	refused(err)
	if got := must(f.s.ensureBridgeEndpoint(f.ctx, node, nil)); got.BridgePort == plugin.SubHostPort || got.BridgePath != bridge.BridgePath {
		t.Fatalf("bridge on a mirror = port %d path %q", got.BridgePort, got.BridgePath)
	}
	udp := must(f.create(f.server.Id, node, port))
	if got := must(f.update(&adminv1.UpdateRelayRequest{Id: udp.Id, Enabled: &on})); !got.Enabled {
		t.Error("UDP on 443 of a mirror should still work")
	}
}

// mirrorOn makes a node a subscription mirror named m1.example.com.
func (e *env) mirrorOn(nodeID string) {
	e.t.Helper()
	if err := e.st.SetSubMirror(e.ctx, nodeID, "m1.example.com", e.clock); err != nil {
		e.t.Fatal(err)
	}
}

// Every change of a mirror's inbounds that would take TCP 443 from it is refused, in its plan and when it is saved, and nothing is written.
func TestSubscriptionMirrorRefusesWhatStopsIt(t *testing.T) {
	const node = "nod_m"
	foreign := map[string]string{"node": "m", "reason": plugin.SubHostRealityForeign}
	setup := func(t *testing.T) *env {
		e := newEnv(t)
		e.node(node, "m", "m.example.com", "active")
		e.node("nod_other", "other", "other.example.com", "active")
		return e
	}
	refused := func(t *testing.T, err error, want map[string]string) {
		t.Helper()
		wantCoded(t, err, connect.CodeFailedPrecondition, "sub_mirror_inbound_unfit", want)
	}
	on := func(e *env, profileID string, port uint32) string {
		return must(e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: profileID, NodeId: node, PortOverride: port}))).Msg.Inbound.Id
	}

	t.Run("a new server", func(t *testing.T) {
		e := setup(t)
		e.mirrorOn(node)
		site := e.vlessProfile("site")
		for _, plan := range []bool{true, false} {
			_, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: site.Id, NodeId: node, ValidateOnly: plan}))
			refused(t, err, foreign)
		}
		// under the mirror's own name; and the site of a Hysteria2 server, which no other server on 443 takes over
		_, err := e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: e.vlessSelfProfile("self").Id, NodeId: node, TlsServerNameOverride: "m1.example.com"}))
		refused(t, err, map[string]string{"node": "m", "reason": plugin.SubHostNameTaken})
		_, err = e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: e.profile("hy2", "").Id, NodeId: node}))
		refused(t, err, map[string]string{"node": "m", "reason": plugin.SubHostHysteria2Site})
		if n := e.count(`SELECT count(*) FROM inbound`); n != 0 {
			t.Fatalf("a refused inbound was written: %d", n)
		}
		on(e, site.Id, 8443) // another port of the mirror, and 443 of a node that is none
		e.inbound(site.Id, "nod_other")
	})

	t.Run("a server that is there", func(t *testing.T) {
		e := setup(t)
		moved := on(e, e.vlessProfile("moved").Id, 8443)
		off := on(e, e.vlessProfile("off").Id, 0)
		must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: off, Enabled: new(false)})))
		own := on(e, e.vlessSelfProfile("own").Id, 0)
		e.mirrorOn(node)
		for name, m := range map[string]*adminv1.UpdateInboundRequest{
			"port":   {InboundId: moved, PortOverride: new(uint32(443))},
			"on":     {InboundId: off, Enabled: new(true)},
			"target": {InboundId: own, RealityTargetOverride: new("www.example.org:443")},
			"name":   {InboundId: own, TlsServerNameOverride: new("m1.example.com")},
		} {
			want := foreign
			if name == "name" {
				want = map[string]string{"node": "m", "reason": plugin.SubHostNameTaken}
			}
			for _, plan := range []bool{true, false} {
				m.ValidateOnly = plan
				before := e.count(`SELECT sum(port_override) + sum(enabled) FROM inbound`)
				_, err := e.s.UpdateInbound(e.ctx, req(m))
				if err == nil {
					t.Fatalf("%s (plan=%v) was let through", name, plan)
				}
				refused(t, err, want)
				if after := e.count(`SELECT sum(port_override) + sum(enabled) FROM inbound`); after != before {
					t.Errorf("%s: a refused change was written", name)
				}
			}
		}
		must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: moved, PortOverride: new(uint32(9443))})))
	})

	t.Run("the settings of a profile", func(t *testing.T) {
		e := setup(t)
		own := e.vlessSelfProfile("own")
		on(e, own.Id, 0)
		e.mirrorOn(node)
		ver := must(e.s.GetProfile(e.ctx, req(&adminv1.GetProfileRequest{ProfileId: own.Id}))).Msg.Profile.Version
		for _, plan := range []bool{true, false} {
			_, err := e.s.UpdateProfile(e.ctx, req(&adminv1.UpdateProfileRequest{ProfileId: own.Id, ExpectedVersion: ver, DryRun: plan,
				SettingsJson: new(`{"reality":{"target_kind":"site","target":"www.example.org:443"}}`)}))
			refused(t, err, foreign)
		}
	})

	// The site of a Hysteria2 server waits behind the TCP server on 443: without that server it takes the port.
	t.Run("a removal", func(t *testing.T) {
		e := setup(t)
		own := e.vlessSelfProfile("own")
		in := on(e, own.Id, 0)
		e.inbound(e.profile("hy2", "").Id, node)
		e.mirrorOn(node)
		hy2 := map[string]string{"node": "m", "reason": plugin.SubHostHysteria2Site}
		_, err := e.s.DeleteInbound(e.ctx, req(&adminv1.DeleteInboundRequest{InboundId: in}))
		refused(t, err, hy2)
		_, err = e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: in, Enabled: new(false)}))
		refused(t, err, hy2)
		_, err = e.removeFrom(own.Id, false, "", node)
		refused(t, err, hy2)
		if n := e.count(`SELECT count(*) FROM inbound WHERE enabled = 1`); n != 2 {
			t.Fatalf("%d servers are left on, want 2", n)
		}
		must(e.twin(own.Id, "warp", true, 8443)) // the twin stands beside its profile, which keeps 443
	})

	t.Run("the twin of a profile", func(t *testing.T) {
		e := setup(t)
		site := e.vlessProfile("site")
		on(e, site.Id, 8443)
		e.mirrorOn(node)
		n := e.profileCount()
		for _, plan := range []bool{true, false} {
			refused(t, errOf(e.twin(site.Id, "warp", plan, 443)), foreign)
		}
		if e.profileCount() != n {
			t.Error("a refused twin left its profile behind")
		}
		must(e.twin(site.Id, "warp", true, 4443))
	})
}

// A mirror that is stopped already does not hold up other changes, the way out of the trouble included.
func TestStoppedSubscriptionMirrorBlocksNothing(t *testing.T) {
	e := newEnv(t)
	e.node("nod_m", "m", "m.example.com", "active")
	site := e.vlessProfile("site")
	in := e.inbound(site.Id, "nod_m")
	e.mirrorOn("nod_m")
	must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: in.Id, RealityTargetOverride: new("www.example.net:443")})))
	must(e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: in.Id, PortOverride: new(uint32(8443))})))
	_, err := e.s.UpdateInbound(e.ctx, req(&adminv1.UpdateInboundRequest{InboundId: in.Id, PortOverride: new(uint32(443))}))
	wantCoded(t, err, connect.CodeFailedPrecondition, "sub_mirror_inbound_unfit", map[string]string{"node": "m", "reason": plugin.SubHostRealityForeign})
}

// The address of a mirror is what its servers without a name of their own answer to: under an IP address the node's own site on 443 has no
// name, does not run, and leaves the port to the Hysteria2 site behind it. A mirror that is stopped already keeps no address.
func TestMirrorAddressRefusal(t *testing.T) {
	e := newEnv(t)
	e.node("nod_m", "m", "m.example.com", "active")
	own := must(e.s.CreateInbound(e.ctx, req(&adminv1.CreateInboundRequest{ProfileId: e.vlessSelfProfile("own").Id, NodeId: "nod_m"}))).Msg.Inbound.Id
	e.inbound(e.profile("hy2", `{"tls_mode":"self_signed"}`).Id, "nod_m")
	refusal := func(address string) error {
		return e.s.MirrorAddressRefusal(e.ctx, must(e.st.Node(e.ctx, "nod_m")), address)
	}
	if err := refusal("203.0.113.9"); err != nil {
		t.Fatalf("a node that is no mirror: %v", err)
	}
	e.mirrorOn("nod_m")
	wantCoded(t, refusal("203.0.113.9"), connect.CodeFailedPrecondition, "sub_mirror_inbound_unfit", map[string]string{"node": "m", "reason": plugin.SubHostHysteria2Site})
	if err := refusal("m2.example.com"); err != nil {
		t.Fatalf("another name: %v", err)
	}
	if _, err := e.st.W.ExecContext(e.ctx, `UPDATE inbound SET enabled = 0 WHERE id = ?`, own); err != nil {
		t.Fatal(err)
	}
	if err := refusal("203.0.113.9"); err != nil {
		t.Fatalf("a stopped mirror: %v", err)
	}
}
