//go:build !js

package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/dns"
	ttwire "github.com/mistgate/mistgate/internal/trusttunnel"
)

// The DNS preset with the node's resolver in the keys (each is for one node) and in TrustTunnel.

const (
	resolverCaps = "node-resolver/1 node-resolver/2 resolver-block/1"
	selfReport   = `{"mode":"RESOLVER_MODE_SELF"}`
	listReport   = `{"mode":"RESOLVER_MODE_SELF","blockNames":5}`
	stoodBy      = `{"mode":"RESOLVER_MODE_STANDBY","addressGiven":true}`
	keyServers   = "9.9.9.9, 1.1.1.1" // the preset's own, in a .conf
	keyNode      = "192.0.2.53, 192.0.2.53"
	keyBlock     = "192.0.2.54, 192.0.2.54"
)

func (e *env) resolverState(node string, on bool, caps, report string) {
	e.t.Helper()
	e.sql(`UPDATE node SET node_resolver = ?, agent_caps = ? WHERE id = ?`, on, caps, node)
	e.sql(`DELETE FROM node_resolver WHERE node_id = ?`, node)
	if report != "" {
		e.sql(`INSERT INTO node_resolver VALUES (?, ?, 1, 1)`, node, report)
	}
}

// marking wires GiveResolver as the panel does and returns what it was asked to mark; fail makes it fail.
func (e *env) marking(fail *error) *[][]string {
	calls := &[][]string{}
	e.s.cfg.GiveResolver = func(ctx context.Context, ids []string) error {
		*calls = append(*calls, slices.Sorted(slices.Values(ids)))
		if *fail != nil {
			return *fail
		}
		_, err := e.st.GiveResolver(ctx, ids)
		return err
	}
	return calls
}

func TestKeysWithTheNodeResolver(t *testing.T) {
	m, uid, token := awgOnBothNodes(t)
	e := m.e
	e.sql(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	var fail error
	calls := e.marking(&fail)

	added := must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: m.profile, Platform: "ios", Label: "phone"}))).Msg
	dev := added.Device.Id
	for _, c := range added.Configs {
		if confDNS(c.Conf) != keyServers {
			t.Errorf("no resolver yet: %s has %s", c.NodeId, confDNS(c.Conf))
		}
	}
	fetch := func(step, de1, nl1 string) {
		t.Helper()
		_, cfgs, err := e.s.DeviceConfigs(e.ctx, "user:"+uid, uid, dev)
		if err != nil {
			t.Fatal(err)
		}
		if got := dnsByNode(cfgs); got["nod_de1"] != de1 || got["nod_nl1"] != nl1 {
			t.Errorf("%s: %v, want de1 %s, nl1 %s", step, got, de1, nl1)
		}
	}
	stale := func(step string, nodes ...string) {
		t.Helper()
		got := staleKeysOf(t, e, token)[dev]
		if !slices.Equal(slices.Sorted(slices.Values(got)), nodes) {
			t.Errorf("%s: stale on %v, want %v", step, got, nodes)
		}
	}
	marked := func() int { return e.count(`SELECT count(*) FROM node WHERE resolver_given_unix > 0`) }
	if len(*calls) != 0 {
		t.Errorf("marks with no node switched on: %v", *calls)
	}

	e.resolverState("nod_de1", true, resolverCaps, selfReport)
	e.resolverState("nod_nl1", false, resolverCaps, "")
	stale("the node became ready", "nod_de1")
	if len(*calls) != 0 || marked() != 0 {
		t.Fatalf("saying that a key is old marks nothing: %v, %d marked", *calls, marked())
	}
	fail = errors.New("no database")
	fetch("the mark cannot be stored", keyServers, keyServers)
	fail = nil
	fetch("ready", keyNode, keyServers)
	if marked() != 1 || len(*calls) != 2 || !slices.Equal((*calls)[1], []string{"nod_de1"}) {
		t.Errorf("marks: %d, %v", marked(), *calls)
	}
	stale("after the fetch")

	// Nothing answers inside this node's tunnels: a new key gets the servers, the one already issued stays.
	const deaf = `{"mode":"RESOLVER_MODE_SELF","errorCode":"listen_failed"}`
	e.resolverState("nod_de1", true, resolverCaps, deaf)
	stale("no socket in the tunnel")
	other := must(e.s.CreateAwgDevice(e.ctx, req(&adminv1.CreateAwgDeviceRequest{UserId: uid, ProfileId: m.profile, Platform: "ios", Label: "tablet"}))).Msg
	for _, c := range other.Configs {
		if confDNS(c.Conf) != keyServers {
			t.Errorf("no socket in the tunnel: %s has %s", c.NodeId, confDNS(c.Conf))
		}
	}

	e.resolverState("nod_de1", false, resolverCaps, stoodBy)
	stale("switched off: the node still answers")
	e.resolverState("nod_de1", true, resolverCaps, `{"mode":"RESOLVER_MODE_SELF","check":"RESOLVER_CHECK_FAILED"}`)
	stale("down")
	e.resolverState("nod_de1", true, resolverCaps, "")
	stale("no report")
	e.resolverState("nod_de1", true, "node-resolver/1", selfReport)
	stale("the agent lost node-resolver/2", "nod_de1")
	e.resolverState("nod_de1", true, resolverCaps, selfReport)
	stale("the agent is back")

	e.sql(`UPDATE dns_preset SET block_ads = 1 WHERE id = ?`, dns.NodeResolverPresetID)
	stale("block_ads, whatever list the node has", "nod_de1")
	e.resolverState("nod_de1", true, resolverCaps, listReport)
	stale("block_ads and a list", "nod_de1")
	fetch("block", keyBlock, keyServers)
	stale("after the fetch")
	e.resolverState("nod_de1", true, resolverCaps, selfReport)
	stale("the list is not read yet after a restart: .54 answers as .53")
	e.resolverState("nod_de1", false, resolverCaps, stoodBy)
	stale("switched off with .54")
	e.sql(`UPDATE dns_preset SET block_ads = 0 WHERE id = ?`, dns.NodeResolverPresetID)
	stale("block_ads off", "nod_de1")

	e.sql(`UPDATE user SET dns_preset_id = 'dns_builtin_standard' WHERE id = ?`, uid)
	stale("another preset", "nod_de1", "nod_nl1")
}

// TrustTunnel: a view writes nothing, so it shows the node's resolver only when the node is marked; issuing the key marks.
func TestTrustTunnelWithTheNodeResolver(t *testing.T) {
	r := newTrustTunnelKeyRig(t, 5, "acme_domain")
	e := r.e
	e.sql(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, r.userID)
	var fail error
	calls := e.marking(&fail)
	e.resolverState("nod_de1", true, resolverCaps, selfReport)
	if _, err := e.s.issueTrustTunnelKey(e.ctx, "admin", r.user()); err != nil {
		t.Fatal(err)
	}
	upstreams := func(step string, issue bool, want ...string) {
		t.Helper()
		links, err := e.s.trustTunnelKeyLinks(e.ctx, r.user(), issue)
		if err != nil || len(links.Links) != 1 {
			t.Fatalf("%s: %+v %v", step, links, err)
		}
		d, err := ttwire.DecodeDeepLink(links.Links[0].URI)
		if err != nil || !slices.Equal(d.DNSUpstreams, want) {
			t.Errorf("%s: %v %v, want %v", step, d.DNSUpstreams, err, want)
		}
	}
	upstreams("a view of an unmarked node", false, "9.9.9.9", "1.1.1.1")
	if len(*calls) != 0 {
		t.Errorf("a view marked: %v", *calls)
	}
	upstreams("the key is issued", true, "192.0.2.53")
	upstreams("a view of a marked node", false, "192.0.2.53")
	if len(*calls) != 1 {
		t.Errorf("calls: %v", *calls)
	}
	// TrustTunnel is served by the node's process: a tunnel that cannot answer is none of its concern.
	e.resolverState("nod_de1", true, resolverCaps, `{"mode":"RESOLVER_MODE_SELF","errorCode":"firewall_failed"}`)
	upstreams("the tunnels' firewall failed", false, "192.0.2.53")
}

// A key issued with the person's card marks too: the person may only take its links from their page, which writes nothing.
func TestTrustTunnelKeyFromTheCardMarksTheNode(t *testing.T) {
	r := newTrustTunnelKeyRig(t, 5, "acme_domain")
	e := r.e
	var fail error
	calls := e.marking(&fail)
	e.resolverState("nod_de1", true, resolverCaps, selfReport)
	e.sql(`UPDATE user SET app_trusttunnel = 0, dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, r.userID)
	apps := &adminv1.AppToggles{Happ: true, Amnezia: true, TrustTunnel: new(true)}
	must(e.s.UpdateUser(e.ctx, req(&adminv1.UpdateUserRequest{UserId: r.userID, Apps: apps})))
	if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"nod_de1"}) {
		t.Errorf("switched on: %v", *calls)
	}
	page := must(e.s.SubscriptionWith(e.ctx, r.token, SubOptions{IncludeTrustTunnel: true, NoTouch: true}))
	if len(page.TrustTunnel) != 1 {
		t.Fatalf("links on the page: %+v", page.TrustTunnel)
	}
	if d, err := ttwire.DecodeDeepLink(page.TrustTunnel[0].URI); err != nil || !slices.Equal(d.DNSUpstreams, []string{"192.0.2.53"}) {
		t.Errorf("the page: %v %v", d.DNSUpstreams, err)
	}

	// a person created with the switch on
	e.sql(`UPDATE node SET resolver_given_unix = 0`)
	*calls = nil
	e.userBare("bob", r.user().GroupID, func(m *adminv1.CreateUserRequest) { m.Apps, m.DnsPresetId = apps, dns.NodeResolverPresetID })
	if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"nod_de1"}) {
		t.Errorf("created: %v", *calls)
	}
}
