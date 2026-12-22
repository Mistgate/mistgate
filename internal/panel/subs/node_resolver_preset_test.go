package subs_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The built-in DNS preset with the node's resolver, from the database to each app's document. Who gets the address is
// dns.Preset.ForNodes (tested there); here: that every way out asks it, with the nodes of that answer.

const (
	resolverCaps = "node-resolver/1 node-resolver/2 resolver-block/1"
	selfReport   = `{"mode":"RESOLVER_MODE_SELF"}`
	listReport   = `{"mode":"RESOLVER_MODE_SELF","blockNames":5}`
	stoodBy      = `{"mode":"RESOLVER_MODE_STANDBY","addressGiven":true}`
)

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.st.W.ExecContext(r.ctx, q, args...); err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
}

// resolverState is what the panel holds of a node's resolver: the switch, the agent and its latest report ("" = none).
func (r *rig) resolverState(node string, on bool, caps, report string) {
	r.t.Helper()
	r.exec(`UPDATE node SET node_resolver = ?, agent_caps = ? WHERE id = ?`, on, caps, node)
	r.exec(`DELETE FROM node_resolver WHERE node_id = ?`, node)
	if report != "" {
		r.exec(`INSERT INTO node_resolver VALUES (?, ?, 1, 1)`, node, report)
	}
}

func (r *rig) marked() (n int) {
	r.t.Helper()
	if err := r.st.R.QueryRowContext(r.ctx, `SELECT count(*) FROM node WHERE resolver_given_unix > 0`).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// twoNodes is newM3Rig with the two profiles on a second node too.
func twoNodes(t *testing.T) *m3rig {
	t.Helper()
	m := newM3Rig(t)
	m.exec(`INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_2', 'nl1', 'nl1.example.com', 'active', 2)`)
	for _, p := range []string{m.profile, m.awg} {
		must(m.svc.CreateInbound(m.ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p, NodeId: "nod_2"})))
	}
	return m
}

func routingDNS(t *testing.T, h http.Handler, tok, ua string) string {
	t.Helper()
	_, _, prof := routingLink(t, fetch(h, "/"+tok, ua).Header().Get("Routing"))
	ip, _ := prof["RemoteDNSIP"].(string)
	return ip
}

// apps is the resolver each app's document names first; for the AmneziaWG proxies of Mihomo, their pair per server.
func apps(t *testing.T, h http.Handler, tok string) map[string]string {
	t.Helper()
	var x []struct {
		DNS struct{ Servers []struct{ Address string } }
	}
	if err := json.Unmarshal(fetch(h, "/"+tok+"?format=xray-json", v2rayNGUA).Body.Bytes(), &x); err != nil || len(x) == 0 {
		t.Fatalf("xray json: %v", err)
	}
	var s struct {
		DNS struct{ Servers []struct{ Server string } }
	}
	if err := json.Unmarshal(fetch(h, "/"+tok, sfaUA).Body.Bytes(), &s); err != nil || len(s.DNS.Servers) == 0 {
		t.Fatalf("sing-box: %v", err)
	}
	mh, _ := parseYAML(t, fetch(h, "/"+tok, mihomoUA).Body.Bytes()).DNS["nameserver"].([]any)
	if len(mh) == 0 {
		t.Fatal("mihomo: no nameserver")
	}
	first, _, _ := strings.Cut(mh[0].(string), "#")
	keys := awgProxyDNS(t, h, tok)
	return map[string]string{
		"happ": routingDNS(t, h, tok, happUA), "incy": routingDNS(t, h, tok, incyUA),
		"xray": x[0].DNS.Servers[0].Address, "singbox": s.DNS.Servers[0].Server, "mihomo": first,
		"awg de1": keys["de1.example.com"], "awg nl1": keys["nl1.example.com"],
	}
}

// wantApps: link is what the apps on the link get, de1 and nl1 what the key of that node does; "" = the preset's servers.
func wantApps(t *testing.T, step string, got map[string]string, link, de1, nl1 string) {
	t.Helper()
	pair := func(a string) string {
		if a == "" {
			return "9.9.9.9, 1.1.1.1"
		}
		return a + ", " + a
	}
	if link == "" {
		link = "9.9.9.9"
	}
	want := map[string]string{"happ": link, "incy": link, "xray": link, "singbox": link, "mihomo": "9.9.9.9", "awg de1": pair(de1), "awg nl1": pair(nl1)}
	if !maps.Equal(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", step, got, want)
	}
}

// A person who does not have the preset gets the same documents, byte for byte, whatever the nodes' resolvers do, and
// nothing is marked or written for them.
func TestNodeResolverChangesNothingForOtherPresets(t *testing.T) {
	m := twoNodes(t)
	h, _ := m.handler(func(c *subs.Config) { c.MinInterval, c.MaxPerHour = -1, -1 })
	_, tok := m.newUser("alice", nil)
	documents := func() []string {
		var out []string
		for _, c := range []struct{ path, ua string }{
			{"", happUA}, {"", incyUA}, {"", curlUA}, {"", mihomoUA}, {"", sfaUA}, {"?format=xray-json", v2rayNGUA},
		} {
			rec := fetch(h, "/"+tok+c.path, c.ua)
			if rec.Code != 200 {
				t.Fatalf("%s: %d", c.ua, rec.Code)
			}
			out = append(out, rec.Header().Get("Routing")+"\n"+rec.Body.String())
		}
		return out
	}
	for _, node := range []string{"nod_1", "nod_2"} { // the same agents before and after: only the resolver moves
		m.resolverState(node, false, resolverCaps, "")
	}
	before := documents()
	for _, node := range []string{"nod_1", "nod_2"} {
		m.resolverState(node, true, resolverCaps, listReport)
	}
	if after := documents(); !slices.Equal(before, after) {
		t.Errorf("the documents moved with the nodes' resolvers:\n%q\n%q", before, after)
	}
	if m.gives != 0 || m.marked() != 0 {
		t.Errorf("%d calls, %d nodes marked", m.gives, m.marked())
	}
}

func TestNodeResolverPresetInEveryDocument(t *testing.T) {
	m := twoNodes(t)
	h, cache := m.handler(func(c *subs.Config) { c.MinInterval, c.MaxPerHour = -1, -1 })
	uid, tok := m.newUser("alice", nil)
	m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	const node, block = "192.0.2.53", "192.0.2.54"

	wantApps(t, "no node has the resolver", apps(t, h, tok), "", "", "")
	if m.gives != 0 {
		t.Errorf("%d calls with no node switched on", m.gives)
	}

	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, resolverCaps, selfReport)
	m.giveErr = errors.New("no database")
	wantApps(t, "the mark cannot be stored", apps(t, h, tok), "", "", "")
	if m.marked() != 0 {
		t.Errorf("%d nodes marked", m.marked())
	}
	m.giveErr, m.gives = nil, 0
	if got := routingDNS(t, h, tok, happUA); got != node || m.gives != 1 || m.marked() != 2 {
		t.Errorf("first answer with the address: %s, %d calls, %d marked; the marks come first", got, m.gives, m.marked())
	}
	wantApps(t, "ready", apps(t, h, tok), node, node, node)
	if m.gives != 1 {
		t.Errorf("%d calls: a marked node is not marked again", m.gives)
	}

	m.exec(`UPDATE node SET resolver_given_unix = 0`)
	m.resolverState("nod_2", true, resolverCaps, "")
	wantApps(t, "one node has not reported", apps(t, h, tok), "", node, "")
	if m.marked() != 2 {
		t.Errorf("%d nodes marked: the one that is not ready is marked too, so that it gets ready", m.marked())
	}

	m.resolverState("nod_2", false, resolverCaps, stoodBy)
	wantApps(t, "one node switched off after it was given", apps(t, h, tok), node, node, "")
	m.resolverState("nod_1", false, resolverCaps, stoodBy)
	wantApps(t, "all switched off", apps(t, h, tok), "", "", "")

	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, "node-resolver/1", selfReport)
	wantApps(t, "one node has an old agent", apps(t, h, tok), "", node, "")

	m.exec(`UPDATE dns_preset SET block_ads = 1 WHERE id = ?`, dns.NodeResolverPresetID)
	m.resolverState("nod_1", true, resolverCaps, listReport)
	m.resolverState("nod_2", true, resolverCaps, selfReport)
	singbox := func() string { return fetch(h, "/"+tok, sfaUA).Body.String() }
	wantApps(t, "block_ads, a list on one node", apps(t, h, tok), block, block, block)
	if !strings.Contains(singbox(), "geosite-category-ads-all") {
		t.Error("not every node blocks: sing-box keeps its ad rule")
	}
	m.resolverState("nod_2", true, resolverCaps, listReport)
	wantApps(t, "block_ads, a list on both", apps(t, h, tok), block, block, block)
	if strings.Contains(singbox(), "geosite-category-ads-all") {
		t.Error("every node blocks: sing-box leaves it to them")
	}

	// the owner's own routing profile takes the address the same way
	saveRouting(t, m, cache, routingEntry(ownProfile, false, m.group2))
	for _, ua := range []string{happUA, incyUA} {
		if got := routingDNS(t, h, tok, ua); got != block {
			t.Errorf("own profile, %s: %s", ua, got)
		}
	}
}

type keptViews struct{ bodies []string }

func (k *keptViews) Save(_ context.Context, v mirror.View) error {
	k.bodies = append(k.bodies, string(v.Answer.Body))
	return nil
}

// The answer rendered again for the mirrors carries what the app got and asks for no second mark, whether the first was
// stored or not.
func TestNodeResolverAndTheMirrors(t *testing.T) {
	for _, fail := range []error{nil, errors.New("no database")} {
		m := twoNodes(t)
		kept := &keptViews{}
		h, _ := m.handler(func(c *subs.Config) {
			c.MinInterval, c.MaxPerHour, c.Mirror = -1, -1, kept
			c.AfterResponse = func(f func()) { f() }
		})
		uid, tok := m.newUser("alice", nil)
		m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
		m.exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES ('nod_1', 1)`)
		m.resolverState("nod_1", true, resolverCaps, selfReport)
		m.resolverState("nod_2", true, resolverCaps, selfReport)
		m.giveErr = fail // were the mirrors' render to ask again, it would be a second call
		body := fetch(h, "/"+tok+"?format=xray-json", v2rayNGUA).Body.String()
		given := fail == nil
		if m.gives != 1 || len(kept.bodies) != 1 || strings.Contains(body, "192.0.2.53") != given || strings.Contains(kept.bodies[0], "192.0.2.53") != given {
			t.Errorf("mark %v: %d calls, %d kept, the answer:\n%s", fail, m.gives, len(kept.bodies), body)
		}
	}
}

// A mark that could not be stored is not asked again while the view is kept: the next view asks, and gives the address.
func TestNodeResolverAfterAFailedMark(t *testing.T) {
	m := twoNodes(t)
	now := time.Now()
	h, _ := m.handler(func(c *subs.Config) {
		c.MinInterval, c.MaxPerHour = 10*time.Second, -1
		c.Now = func() time.Time { return now }
	})
	uid, tok := m.newUser("alice", nil)
	m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, resolverCaps, selfReport)
	m.giveErr = errors.New("no database")
	if got := routingDNS(t, h, tok, happUA); got != "9.9.9.9" || m.gives != 1 {
		t.Fatalf("the failed mark: %s, %d calls", got, m.gives)
	}
	m.giveErr = nil
	now = now.Add(time.Second)
	if got := routingDNS(t, h, tok, happUA); got != "9.9.9.9" || m.gives != 1 {
		t.Errorf("inside MinInterval: %s, %d calls", got, m.gives)
	}
	now = now.Add(time.Minute)
	if got := routingDNS(t, h, tok, happUA); got != "192.0.2.53" || m.gives != 2 || m.marked() != 2 {
		t.Errorf("a new view: %s, %d calls, %d marked", got, m.gives, m.marked())
	}
}

// The nodes of an answer are those of its servers: the exit of a relayed server, not its entry; no node whose server the
// answer does not have; none for a refused app.
func TestNodeResolverNodesOfTheAnswer(t *testing.T) {
	r := newRelayRig(t)
	h, _ := r.handler(func(c *subs.Config) {
		c.Routing, c.MinInterval, c.MaxPerHour = subs.HappRouting(dns.New(r.st)), -1, -1
	})
	uid, tok := r.user("alice", func(c *adminv1.CreateUserRequest) { c.GroupId = r.group })
	r.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	r.resolverState("nod_1", true, resolverCaps, selfReport)
	// nod_2, the entry, has no resolver at all
	if got := routingDNS(t, h, tok, happUA); got != "192.0.2.53" {
		t.Errorf("a relayed server: %s", got)
	}
	r.exec(`UPDATE inbound SET direct_in_subscriptions = 0 WHERE id = ?`, r.exit)
	if got := routingDNS(t, h, tok, happUA); got != "192.0.2.53" {
		t.Errorf("only through the relay: %s", got)
	}

	// a server that is not in the answer does not count, ready or not
	m := twoNodes(t)
	mh, _ := m.handler(func(c *subs.Config) { c.MinInterval, c.MaxPerHour = -1, -1 })
	uid, tok = m.newUser("bob", nil)
	m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, "node-resolver/1", selfReport)
	m.exec(`UPDATE inbound SET direct_in_subscriptions = 0 WHERE node_id = 'nod_2'`)
	if got := routingDNS(t, mh, tok, happUA); got != "192.0.2.53" {
		t.Errorf("a hidden server: %s", got)
	}

	// a refused app gets the servers, and nothing is marked for it
	m.exec(`UPDATE node SET resolver_given_unix = 0`)
	m.gives = 0
	if _, err := m.st.SaveSubscriptionSettings(m.ctx, nil, store.LinkModeStrict, time.Now()); err != nil { // as the panel does: the shared device goes too
		t.Fatal(err)
	}
	if got := routingDNS(t, mh, tok, happUA); got != "9.9.9.9" || m.gives != 0 || m.marked() != 0 {
		t.Errorf("a refused app: %s, %d calls, %d marked", got, m.gives, m.marked())
	}
}

// A Mihomo profile's dns section never has the address, so nothing is marked for it.
func TestNodeResolverMihomoMarksNothing(t *testing.T) {
	m := twoNodes(t)
	h, _ := m.handler(func(c *subs.Config) { c.MinInterval, c.MaxPerHour = -1, -1 })
	uid, tok := m.user("carol", nil) // Hysteria2 alone: an AmneziaWG proxy would carry its node's resolver
	m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, resolverCaps, selfReport)
	body := fetch(h, "/"+tok, mihomoUA).Body.String()
	if !strings.Contains(body, "9.9.9.9") || strings.Contains(body, "192.0.2.") || m.gives != 0 || m.marked() != 0 {
		t.Errorf("%d calls, %d marked:\n%s", m.gives, m.marked(), body)
	}
}

// An admin's preview shows the address the person would get and marks nothing.
func TestNodeResolverInTheRoutingPreview(t *testing.T) {
	m := twoNodes(t)
	uid, _ := m.newUser("alice", nil)
	m.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	m.resolverState("nod_1", true, resolverCaps, selfReport)
	m.resolverState("nod_2", true, resolverCaps, selfReport)
	saveRouting(t, m, subsettings.NewCache(m.st, nil)) // no profile of the owner: the generated one
	svc := headerService(m)
	svc.RoutingWith(subs.HappRouting(dns.New(m.st)))
	svc.PreviewWith(m.svc)
	for _, ua := range []string{happUA, incyUA} {
		r := must(svc.PreviewResponseHeaders(m.ctx, connect.NewRequest(&adminv1.PreviewResponseHeadersRequest{UserId: uid, UserAgent: ua}))).Msg
		if len(r.Headers) != 1 {
			t.Fatalf("%s: %+v", ua, r)
		}
		if _, _, prof := routingLink(t, r.Headers[0].Value); prof["RemoteDNSIP"] != "192.0.2.53" {
			t.Errorf("%s: %v", ua, prof["RemoteDNSIP"])
		}
	}
	if m.gives != 0 || m.marked() != 0 {
		t.Errorf("%d calls, %d marked", m.gives, m.marked())
	}
}

// The Mistgate app: the node's resolver is the only one of the link's DNS, and the AmneziaWG path carries its node's.
func TestNodeResolverInTheMistgateApp(t *testing.T) {
	s := newSyncEnv(t, nil)
	uid, tok := s.person("alice", nil)
	s.exec(`UPDATE user SET dns_preset_id = ? WHERE id = ?`, dns.NodeResolverPresetID, uid)
	a := s.enrolDevice(tok, hwidA)
	got := func() (link []string, awg string) {
		t.Helper()
		b := s.mustSync(a.Key)
		for _, v := range b.DNS["servers"].([]any) {
			link = append(link, v.(map[string]any)["address"].(string))
		}
		paths := b.paths("awg")
		if len(paths) != 1 {
			t.Fatalf("%d AmneziaWG paths", len(paths))
		}
		raw, _ := json.Marshal(paths[0].Settings["dns"])
		return link, string(raw)
	}
	fallback := []string{"9.9.9.9", "1.1.1.1", "149.112.112.112", "1.0.0.1"}
	if link, awg := got(); !slices.Equal(link, fallback) || awg != `["9.9.9.9","1.1.1.1"]` || s.gives != 0 {
		t.Errorf("not ready: %v %s, %d calls", link, awg, s.gives)
	}
	s.resolverState("nod_1", true, resolverCaps, selfReport)
	if link, awg := got(); !slices.Equal(link, []string{"192.0.2.53"}) || awg != `["192.0.2.53","192.0.2.53"]` || s.marked() != 1 {
		t.Errorf("ready: %v %s, %d marked", link, awg, s.marked())
	}
	s.resolverState("nod_1", true, "node-resolver/1", selfReport)
	if link, awg := got(); !slices.Equal(link, fallback) || awg != `["9.9.9.9","1.1.1.1"]` {
		t.Errorf("old agent: %v %s", link, awg)
	}
}
