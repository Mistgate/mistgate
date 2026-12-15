//go:build !js

package access

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

const dnsTestKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

// dnsFix is a node with a DNS tunnel server, a Hysteria2 server beside it, a person holding both and the app's device.
type dnsFix struct {
	e       *env
	profile string
	inbound string
	userID  string
	token   string
	dev     store.AccessDevice
}

func newDNSFix(t *testing.T) *dnsFix {
	t.Helper()
	e := newEnv(t)
	e.node("nod_de1", "de1", "203.0.113.10", "active")
	hy2 := e.profile("hy2", `{"port":8443,"sni":"de1.example.com"}`)
	e.inbound(hy2.Id, "nod_de1")
	dns := must(e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Protocol: "dnstunnel", Name: "dns", SettingsJson: `{"base_domain":"t.example.com"}`}))).Msg.Profile
	f := &dnsFix{e: e, profile: dns.Id, inbound: e.inbound(dns.Id, "nod_de1").Id}
	r := e.userBare("alice", e.group("default", hy2.Id, dns.Id), nil)
	f.userID, f.token = r.User.Id, e.tokenOf(r.User.Id)
	fetchAs(e, f.token, phone(), "") // a link device
	key := sha256.Sum256([]byte("a key of the app"))
	if _, err := e.s.EnrolLinkDevice(e.ctx, f.userID, f.token, tablet(), key[:]); err != nil {
		t.Fatal(err)
	}
	f.dev, _, _ = e.s.ClientDeviceByKey(e.ctx, key[:])
	return f
}

// reportKey is what the fleet does with the node's stats: the public key goes into the inbound's public document.
func (f *dnsFix) reportKey(key string) {
	f.e.sql(`UPDATE inbound SET plugin_public_json = json_set(plugin_public_json, '$.server_public_key', ?) WHERE id = ?`, key, f.inbound)
}

func (f *dnsFix) label() string {
	f.e.t.Helper()
	in := must(f.e.st.Access().Inbound(f.e.ctx, f.inbound))
	pub, err := dnstunnel.ParsePublic(json.RawMessage(in.PluginPublicJSON))
	if err != nil {
		f.e.t.Fatal(err)
	}
	return pub.Label
}

func dnsServers(v SubView) []SubServer {
	var out []SubServer
	for _, s := range v.Servers {
		if s.Protocol == protocols.DNSTunnelID {
			out = append(out, s)
		}
	}
	return out
}

// Only the Mistgate app that announced dnstunnel=1 is given the server, and only once the node has reported its key; no link
// format of the same person carries it, whatever the app's switches say.
func TestDNSTunnelIsForTheAppAlone(t *testing.T) {
	f := newDNSFix(t)
	e := f.e
	app := func(caps ...string) SubView {
		return must(e.s.ClientSubscription(e.ctx, f.dev, tablet(), caps))
	}

	if got := dnsServers(app("v=1", "dnstunnel=1")); len(got) != 0 {
		t.Fatalf("a server whose node has not reported its key: %+v", got)
	}
	f.reportKey(dnsTestKey)
	if got := dnsServers(app("v=1")); len(got) != 0 {
		t.Fatalf("an app that did not announce the capability got %+v", got)
	}
	v := app("v=1", "dnstunnel=1")
	got := dnsServers(v)
	if len(got) != 1 || got[0].PathKey != store.PathDirect || got[0].NodeID != "nod_de1" {
		t.Fatalf("the app's DNS tunnel servers = %+v", got)
	}
	var path map[string]any
	if err := json.Unmarshal([]byte(got[0].URI), &path); err != nil {
		t.Fatal(err)
	}
	if path["domain"] != f.label()+".t.example.com" || path["server_public_key"] != dnsTestKey || path["udp"] != false || path["v"] != float64(1) ||
		!strings.Contains(path["key"].(string), ".") || len(path) != 5 {
		t.Fatalf("path settings %s", got[0].URI)
	}
	if want := []string{"system", "77.88.8.8", "77.88.8.1"}; strings.Join(v.DNSTunnelResolvers, ",") != strings.Join(want, ",") {
		t.Fatalf("resolvers %v, want %v", v.DNSTunnelResolvers, want)
	}
	if hy2 := len(v.Servers) - len(got); hy2 != 1 {
		t.Fatalf("the app has %d other servers, want the Hysteria2 one", hy2)
	}

	// every other format of the same person, the link device and the app's own token page alike
	for _, format := range []plugin.ClientFormat{"", plugin.FormatURIList, plugin.FormatMihomo, plugin.FormatXrayJSON, plugin.FormatSingbox} {
		for _, hint := range []DeviceHint{phone(), tablet()} {
			view := fetchAs(e, f.token, hint, format)
			if len(dnsServers(view)) != 0 || len(view.DNSTunnelResolvers) != 0 {
				t.Errorf("format %q gives the DNS tunnel: %+v", format, view.Servers)
			}
			for _, line := range view.Lines {
				if strings.Contains(line, dnsTestKey) || strings.Contains(line, ".t.example.com") {
					t.Errorf("format %q carries the tunnel in a line: %s", format, line)
				}
			}
		}
	}
	// the person's page and key blocks hold none of it either
	page := must(e.s.Subscription(e.ctx, f.token))
	if len(dnsServers(page)) != 0 {
		t.Errorf("the subscription page lists the DNS tunnel: %+v", page.Servers)
	}

	// the person's switch for the app is off: nothing
	e.sql(`UPDATE user SET app_mistgate_off = 1 WHERE id = ?`, f.userID)
	if got := dnsServers(app("v=1", "dnstunnel=1")); len(got) != 0 {
		t.Fatalf("the app switched off is served %+v", got)
	}
}

// The credential reaches the node for the app's device only, and what the node reads (spec and data) is what the plugin built.
func TestDNSTunnelDesiredState(t *testing.T) {
	f := newDNSFix(t)
	e := f.e
	f.reportKey(dnsTestKey)
	dnsIn := func() *struct {
		spec  plugin.InboundSpec
		creds []plugin.UserCred
	} {
		for _, in := range must(e.s.Desired(e.ctx, "nod_de1")) {
			if in.Spec.Protocol == protocols.DNSTunnelID {
				return &struct {
					spec  plugin.InboundSpec
					creds []plugin.UserCred
				}{in.Spec, in.Creds}
			}
		}
		t.Fatal("the node's desired state has no DNS tunnel inbound")
		return nil
	}
	if got := dnsIn(); len(got.creds) != 0 {
		t.Fatalf("credentials before the app announced the capability: %+v", got.creds)
	}
	must(e.s.ClientSubscription(e.ctx, f.dev, tablet(), []string{"v=1", "dnstunnel=1"}))
	got := dnsIn()
	if len(got.creds) != 1 || got.creds[0].DeviceID != f.dev.ID {
		t.Fatalf("credentials of the node = %+v, want the app device's one", got.creds)
	}
	var data dnstunnel.NodeCredential
	if err := json.Unmarshal(got.creds[0].Data, &data); err != nil || len(data.KID) != 16 || len(data.Key) != 43 {
		t.Fatalf("node data %s: %v", got.creds[0].Data, err)
	}
	spec := got.spec
	if spec.Listen != (plugin.Listen{Network: "udp", Port: 53}) || spec.Egress != "direct" || !spec.Enabled {
		t.Fatalf("spec %+v", spec)
	}
	var ns dnstunnel.NodeSettings
	if err := json.Unmarshal(spec.Settings, &ns); err != nil {
		t.Fatal(err)
	}
	if ns.Zone != f.label()+".t.example.com" || ns.NSName != "ns-"+f.label()+".t.example.com" || ns.NSAddress != "203.0.113.10" || ns.MaxSessions != 64 || len(ns.CheckKey) != 64 {
		t.Fatalf("node settings %s", spec.Settings)
	}
	// the node's own public key is not in the spec: the node makes it
	if strings.Contains(string(spec.Settings), dnsTestKey) {
		t.Error("the spec carries the node's public key")
	}
	if side := plugin.SideListens(spec); len(side) != 1 || side[0].Network != "tcp" || side[0].Port != 53 {
		t.Errorf("side listeners %+v", side)
	}
}

// A server reached by the DNS has neither the IPv6 twin nor a relay: its path is the person's resolvers, not the node's addresses.
func TestDNSTunnelHasNoTwins(t *testing.T) {
	spec := plugin.InboundSpec{Protocol: "dnstunnel", Listen: plugin.Listen{Network: "udp", Port: 53}}
	node := store.AccessNode{ID: "nod_1", Address: "203.0.113.10", IPv6Entry: "2001:db8::10"}
	relays := []store.RelayLink{{ViaNodeID: "nod_2", ViaNodeCountry: "fi"}}
	if paths := serverPaths(node, spec, relays); len(paths) != 1 || paths[0].Kind != pathDirect {
		t.Fatalf("paths of a DNS tunnel server: %+v", paths)
	}
	spec.Protocol = "hysteria2"
	if paths := serverPaths(node, spec, relays); len(paths) < 2 {
		t.Fatalf("the control (Hysteria2) lost its twins: %+v", paths)
	}
}

func TestDNSTunnelProfileRules(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.OwnHosts = []string{"https://panel.example.com/", "agents.example.net"}
	create := func(domain string) error {
		_, err := e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Protocol: "dnstunnel", Name: "dns " + domain, SettingsJson: `{"base_domain":"` + domain + `"}`}))
		return err
	}
	for _, domain := range []string{"panel.example.com", "example.com", "sub.example.com", "agents.example.net", "Panel.Example.com"} {
		if err := create(domain); err == nil || !strings.Contains(err.Error(), "/base_domain") {
			t.Errorf("the base domain %q is the panel's or holds it, but: %v", domain, err)
		}
	}
	for _, domain := range []string{"t.example.org", "tunnel.example.com", "x.panel.example.org", "xample.com"} {
		if err := create(domain); err != nil {
			t.Errorf("the base domain %q: %v", domain, err)
		}
	}
	// the pure checks come first
	if err := create(""); err == nil || !strings.Contains(err.Error(), "/base_domain") {
		t.Errorf("no domain: %v", err)
	}
	// a preview says the same
	r := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: "dnstunnel", SettingsJson: `{"base_domain":"panel.example.com"}`}))).Msg
	if len(r.Errors) != 1 || r.Errors[0].Pointer != "/base_domain" || r.Errors[0].Code != "panel_domain" {
		t.Errorf("preview errors %+v", r.Errors)
	}
}

func TestDNSTunnelExperimentalAndMasked(t *testing.T) {
	e := newEnv(t)
	for _, p := range must(e.s.ListProtocols(e.ctx, connect.NewRequest(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		if p.GetId() == "dnstunnel" {
			if !p.GetExperimental() || len(p.GetApps()) != 0 {
				t.Errorf("protocol info %+v: experimental, and no link app", p)
			}
			if strings.Contains(p.GetDefaultSettingsJson(), "base_domain\":\"t") {
				t.Errorf("defaults name a domain: %s", p.GetDefaultSettingsJson())
			}
			e.node("nod_de1", "de1", "203.0.113.10", "active")
			r := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: "dnstunnel", NodeId: "nod_de1", SettingsJson: `{"base_domain":"t.example.org"}`}))).Msg
			if len(r.Errors) != 0 || r.Summary != "DNS · *.t.example.org · UDP/TCP 53" {
				t.Fatalf("preview %+v", r)
			}
			var path map[string]any
			if err := json.Unmarshal([]byte(r.ClientPreview), &path); err != nil {
				t.Fatalf("client preview %q: %v", r.ClientPreview, err)
			}
			if path["key"] != protocols.MaskedSecret || path["server_public_key"] != protocols.MaskedSecret || !strings.HasSuffix(path["domain"].(string), ".t.example.org") {
				t.Errorf("preview path %s", r.ClientPreview)
			}
			return
		}
	}
	t.Fatal("the DNS tunnel is not in the protocol list")
}

// ---- the records ----

type fakeResolver struct {
	ns, ips, txt map[string][]string
	fails        map[string]error
	asked        []string
}

func (f *fakeResolver) miss(name string) error {
	f.asked = append(f.asked, name)
	if err := f.fails[name]; err != nil {
		return err
	}
	return nil
}

func (f *fakeResolver) LookupNS(_ context.Context, name string) ([]*net.NS, error) {
	if err := f.miss(name); err != nil {
		return nil, err
	}
	hosts, ok := f.ns[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	var out []*net.NS
	for _, h := range hosts {
		out = append(out, &net.NS{Host: h + "."})
	}
	return out, nil
}

func (f *fakeResolver) LookupIPAddr(_ context.Context, name string) ([]net.IPAddr, error) {
	if err := f.miss(name); err != nil {
		return nil, err
	}
	ips, ok := f.ips[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	var out []net.IPAddr
	for _, ip := range ips {
		out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
	}
	return out, nil
}

func (f *fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if err := f.miss(name); err != nil {
		return nil, err
	}
	txt, ok := f.txt[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return txt, nil
}

func recordsOf(t *testing.T, e *env, inbound string, check bool) *adminv1.GetDnsTunnelRecordsResponse {
	t.Helper()
	return must(e.s.GetDnsTunnelRecords(e.ctx, req(&adminv1.GetDnsTunnelRecordsRequest{InboundId: inbound, Check: check}))).Msg
}

func TestDNSTunnelRecords(t *testing.T) {
	f := newDNSFix(t)
	e := f.e
	zone, ns := f.label()+".t.example.com", "ns-"+f.label()+".t.example.com"
	res := &fakeResolver{ns: map[string][]string{}, ips: map[string][]string{}}
	e.s.resolver = res

	// without a check: the records, no lookup, nothing known of the DNS
	r := recordsOf(t, e, f.inbound, false)
	if r.Zone != zone || r.NsName != ns || r.Verdict != "unchecked" || r.Reached != "unchecked" || r.CheckedUnix != 0 || r.PublicReported ||
		r.NodeName != "de1" || r.ProfileName != "dns" || len(r.Records) != 2 {
		t.Fatalf("records %+v", r)
	}
	if ns0, a := r.Records[0], r.Records[1]; ns0.Type != "NS" || ns0.Name != zone || ns0.Value != ns || ns0.State != "unchecked" ||
		a.Type != "A" || a.Name != ns || a.Value != "203.0.113.10" || a.State != "unchecked" {
		t.Fatalf("records %+v", r.Records)
	}
	if len(res.asked) != 0 {
		t.Fatalf("a request without a check looked up %v", res.asked)
	}

	// nothing in the DNS
	r = recordsOf(t, e, f.inbound, true)
	if r.Verdict != "no_ns" || r.Records[0].State != "missing" || r.Records[1].State != "missing" || r.CheckedUnix != e.clock.Unix() {
		t.Fatalf("empty DNS: %+v", r)
	}
	// the owner's two records
	res.ns[zone], res.ips[ns] = []string{ns}, []string{"203.0.113.10"}
	// the records are right, but no node answers the delegation check name: a query for the zone did not come to a node that knows the key
	if r = recordsOf(t, e, f.inbound, true); r.Verdict != "not_reached" || r.Reached != "no" || r.Records[0].State != "found" || r.Records[1].State != "found" {
		t.Fatalf("both records, no node: %+v", r)
	}
	// a wrong address, and what the DNS has instead
	res.ips[ns] = []string{"198.51.100.9"}
	if r = recordsOf(t, e, f.inbound, true); r.Verdict != "wrong_a" || r.Records[1].State != "other_value" || len(r.Records[1].Seen) != 1 || r.Records[1].Seen[0] != "198.51.100.9" {
		t.Fatalf("wrong A: %+v", r)
	}
	saved := recordsOf(t, e, f.inbound, false)
	if !proto.Equal(r, saved) {
		t.Fatalf("saved check = %v, want %v", saved, r)
	}

	// the node answers the delegation check name: the proof that a query came to this very node
	res.ips[ns] = []string{"203.0.113.10"}
	in := must(e.st.Access().Inbound(e.ctx, f.inbound))
	checkKey, err := e.s.vault.Open(in.PluginStateEnc, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.s.resolver = &answeringResolver{fakeResolver: res, answer: func(name string) []string {
		nonce := strings.TrimSuffix(strings.TrimPrefix(name, "_mgchk-"), "."+zone)
		mac := hmac.New(sha256.New, checkKey)
		mac.Write([]byte(nonce))
		return []string{hex.EncodeToString(mac.Sum(nil))}
	}}
	if r = recordsOf(t, e, f.inbound, true); r.Verdict != "ok" || r.Reached != "yes" {
		t.Fatalf("an answering node: %+v", r)
	}

	// the key the node reported
	f.reportKey(dnsTestKey)
	if r = recordsOf(t, e, f.inbound, false); !r.PublicReported {
		t.Error("the reported key is not told")
	}
}

func TestDNSTunnelSavedCheckAfterDomainChange(t *testing.T) {
	f := newDNSFix(t)
	f.e.s.resolver = &fakeResolver{}
	checked := recordsOf(t, f.e, f.inbound, true)
	if checked.CheckedUnix == 0 {
		t.Fatal("check has no timestamp")
	}
	f.e.sql(`UPDATE profile SET settings_json = json_set(settings_json, '$.base_domain', 'new.example.com') WHERE id = ?`, f.profile)
	r := recordsOf(t, f.e, f.inbound, false)
	if r.Zone != f.label()+".new.example.com" || r.Verdict != "unchecked" || r.Reached != "unchecked" || r.CheckedUnix != 0 || r.Records[0].State != "unchecked" || r.Records[1].State != "unchecked" {
		t.Fatalf("records after domain change: %v", r)
	}
}

func TestDNSTunnelSavedCheckAfterNodeAddressChange(t *testing.T) {
	f := newDNSFix(t)
	f.e.s.resolver = &fakeResolver{}
	if r := recordsOf(t, f.e, f.inbound, true); r.CheckedUnix == 0 {
		t.Fatal("check has no timestamp")
	}
	f.e.sql(`UPDATE node SET address = '198.51.100.20' WHERE id = 'nod_de1'`)
	r := recordsOf(t, f.e, f.inbound, false)
	if r.Verdict != "unchecked" || r.CheckedUnix != 0 || r.Records[1].Value != "198.51.100.20" {
		t.Fatalf("records after the node's address changed: %v", r)
	}
}

type answeringResolver struct {
	*fakeResolver
	answer func(string) []string
}

func (a *answeringResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return a.answer(name), nil
}

func TestDNSTunnelRecordsOfAnotherServerAndErrors(t *testing.T) {
	f := newDNSFix(t)
	e := f.e
	zone, ns := f.label()+".t.example.com", "ns-"+f.label()+".t.example.com"
	res := &fakeResolver{ns: map[string][]string{zone: {ns}}, ips: map[string][]string{ns: {"203.0.113.10"}}}
	e.s.resolver = res

	// a second server of the panel with the same zone (the labels are random: this is a collision by hand)
	e.node("nod_nl1", "nl1", "203.0.113.20", "active")
	second := e.inbound(f.profile, "nod_nl1")
	e.sql(`UPDATE inbound SET plugin_public_json = (SELECT plugin_public_json FROM inbound WHERE id = ?) WHERE id = ?`, f.inbound, second.Id)
	r := recordsOf(t, e, f.inbound, true)
	if r.Verdict != "taken" || r.Records[0].State != "taken" || r.Records[0].TakenBy != "nl1" {
		t.Fatalf("the same zone on another node: %+v", r)
	}
	if r = recordsOf(t, e, second.Id, true); r.Verdict != "taken" || r.Records[0].TakenBy != "de1" {
		t.Fatalf("seen from the other side: %+v", r)
	}
	for _, asked := range res.asked {
		if asked == zone {
			t.Error("a zone that belongs to another server was looked up")
		}
	}

	// the zone delegated to the name server of the other server
	e.sql(`UPDATE inbound SET plugin_public_json = '{"label":"zzzzzz"}' WHERE id = ?`, second.Id)
	res.ns[zone] = []string{"ns-zzzzzz.t.example.com"}
	if r = recordsOf(t, e, f.inbound, true); r.Verdict != "taken" || r.Records[0].TakenBy != "nl1" {
		t.Fatalf("delegated to the other server: %+v", r)
	}

	// a lookup that fails says nothing about the DNS
	res.ns[zone] = []string{ns}
	res.fails = map[string]error{zone: &net.DNSError{Err: "i/o timeout", Name: zone, IsTimeout: true}}
	if r = recordsOf(t, e, f.inbound, true); r.Verdict != "lookup_failed" || r.Records[0].State != "lookup_failed" {
		t.Fatalf("a failed lookup: %+v", r)
	}

	// an inbound of another protocol, and one that is not there
	hy2 := e.profile("hy2b", `{"port":9443,"sni":"de1.example.com"}`)
	other := e.inbound(hy2.Id, "nod_de1")
	if _, err := e.s.GetDnsTunnelRecords(e.ctx, req(&adminv1.GetDnsTunnelRecordsRequest{InboundId: other.Id})); err == nil || !strings.Contains(err.Error(), "not_dnstunnel") {
		t.Errorf("a Hysteria2 inbound: %v", err)
	}
	if _, err := e.s.GetDnsTunnelRecords(e.ctx, req(&adminv1.GetDnsTunnelRecordsRequest{InboundId: "inb_nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown inbound: %v", err)
	}
}

func TestDNSTunnelRecordsOfANodeReachedByName(t *testing.T) {
	e := newEnv(t)
	e.node("nod_de1", "de1", "de1.example.com", "active")
	dns := must(e.s.CreateProfile(e.ctx, req(&adminv1.CreateProfileRequest{Protocol: "dnstunnel", Name: "dns", SettingsJson: `{"base_domain":"t.example.com"}`}))).Msg.Profile
	in := e.inbound(dns.Id, "nod_de1")
	e.s.resolver = &fakeResolver{ips: map[string][]string{"de1.example.com": {"203.0.113.10"}}}
	// no lookup without a check: the address is not known as an address
	if r := recordsOf(t, e, in.Id, false); r.Records[1].Value != "" {
		t.Errorf("A value without a lookup: %q", r.Records[1].Value)
	}
	if r := recordsOf(t, e, in.Id, true); r.Records[1].Value != "203.0.113.10" {
		t.Errorf("A value of the node's name: %q", r.Records[1].Value)
	}
}
