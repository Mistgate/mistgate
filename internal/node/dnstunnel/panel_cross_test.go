package dnstunnel

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"testing"
	"time"

	mgdns "masterdnsvpn-go"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	pdns "github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The panel plugin and this engine meet only through bytes: the inbound spec (Settings, Listen, SideListens), a credential's
// NodeData, the node's public key that goes back to the panel and the path settings the app reads. Each side has tests of its
// own; this is the one that holds what the plugin makes against what the engine reads. The real plugin builds the inbound and two
// credentials, the real engine takes them exactly as the agent would, and a device that holds only what the plugin rendered for
// the app (domain, key, server_public_key) tunnels through it. The plugin's delegation check, aimed at the engine's own sockets,
// is answered.

const crossNodeIP = "203.0.113.10"

// crossPanel is a DNS tunnel profile on a node as the panel makes it.
type crossPanel struct {
	p       *pdns.Protocol
	public  json.RawMessage // InboundInit.Public
	state   []byte          // InboundInit.State: the delegation check key
	profile json.RawMessage
}

func newCrossPanel(t *testing.T) crossPanel {
	t.Helper()
	p := pdns.New()
	made, err := p.InitInbound(protocols.InboundInitInput{})
	if err != nil {
		t.Fatal(err)
	}
	profile := json.RawMessage(`{"base_domain":"t.example.com","egress":"direct","max_sessions":12,"client_resolvers":["system"]}`)
	if errs := p.Validate(profile); len(errs) != 0 {
		t.Fatalf("profile: %+v", errs)
	}
	return crossPanel{p: p, public: made.Public, state: made.State, profile: profile}
}

// spec is the inbound the panel sends, as the agent hands it to the engine (the listen port is the test's: nothing may bind 53).
func (c crossPanel) spec(t *testing.T, port uint16, enabled bool) plugin.InboundSpec {
	t.Helper()
	spec, err := c.p.BuildInbound(protocols.InboundInput{
		Profile: protocols.ProfileView{ID: "prf_1", Settings: c.profile}, Node: protocols.NodeView{ID: "nod_1", Name: "de1", Address: crossNodeIP},
		SpecVersion: 3, Enabled: enabled, InboundID: "inb_dns", PluginState: c.state, PluginPublic: c.public,
	})
	if err != nil {
		t.Fatal(err)
	}
	spec.ID = "dns1"
	if spec.Listen.Port != 53 || spec.Listen.Network != "udp" {
		t.Fatalf("the plugin's listener is %+v", spec.Listen)
	}
	spec.Listen.Port = port
	return spec
}

func (c crossPanel) label(t *testing.T) string {
	t.Helper()
	pub, err := pdns.ParsePublic(c.public)
	if err != nil {
		t.Fatal(err)
	}
	return pub.Label
}

// What the plugin builds is what the engine parses, field by field.
func TestPanelSpecIsWhatTheEngineParses(t *testing.T) {
	c := newCrossPanel(t)
	spec := c.spec(t, 5300, true)
	got, err := parseSpec(spec)
	if err != nil {
		t.Fatalf("parseSpec(the plugin's spec): %v", err)
	}
	label := c.label(t)
	if got.zone != label+".t.example.com" || got.nsName != "ns-"+label+".t.example.com" || got.nsAddr != netip.MustParseAddr(crossNodeIP) ||
		got.maxSessions != 12 || string(got.checkKey) != string(c.state) {
		t.Fatalf("engine settings %+v from %s", got, spec.Settings)
	}
	// the zone is within what the first message of a device fits
	if len(got.zone) > maxZoneLen {
		t.Fatalf("zone of %d characters", len(got.zone))
	}
	// a disabled inbound is remembered only; a node reached by name has no apex address
	if _, err := parseSpec(c.spec(t, 5300, false)); err != nil {
		t.Errorf("a disabled inbound: %v", err)
	}
	// the egress and the side port the plugin asks for are what the engine and the agent understand
	for _, egress := range []string{"direct", "warp"} {
		spec.Egress = egress
		if _, err := parseSpec(spec); err != nil {
			t.Errorf("egress %q: %v", egress, err)
		}
	}
	if side := plugin.SideListens(c.spec(t, 53, true)); len(side) != 1 || side[0] != (plugin.Listen{Network: "tcp", Port: 53}) {
		t.Errorf("side listeners %+v", side)
	}
}

// The credentials the plugin issues are accepted by the engine's index, and a device that holds only what the plugin renders for
// the app connects, with the node's public key as the engine reports it.
func TestPanelCredentialAndPathWorkAgainstTheEngine(t *testing.T) {
	h := newHarness(t)
	c := newCrossPanel(t)
	var creds []plugin.UserCred
	var secrets []string
	for _, id := range []string{"alice", "bob"} {
		issued, err := c.p.IssueCredential(protocols.IssueInput{UserID: "person-" + id, DeviceID: "device-" + id})
		if err != nil {
			t.Fatal(err)
		}
		creds = append(creds, plugin.UserCred{CredID: id, UserID: "person-" + id, DeviceID: "device-" + id, Data: issued.NodeData})
		secrets = append(secrets, issued.Secret)
	}
	report, err := h.e.Apply(context.Background(), c.spec(t, h.port, true), creds)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.CredCount != 2 || len(report.Warnings) != 0 {
		t.Fatalf("the engine took %d credentials with warnings %v, want 2 and none", report.CredCount, report.Warnings)
	}

	// The node's key goes back to the panel through Health, and the panel writes it into the inbound's public document.
	health := h.e.Health()
	if len(health) != 1 || health[0].ServerPublicKey == "" || health[0].ServerPublicKey != h.e.ServerPublicKey() || !protocols.ValidDNSTunnelKey(health[0].ServerPublicKey) {
		t.Fatalf("health %+v: the node's public key is not reported", health)
	}
	var pub pdns.Public
	if err := json.Unmarshal(c.public, &pub); err != nil {
		t.Fatal(err)
	}
	pub.ServerPublicKey = health[0].ServerPublicKey
	public, _ := json.Marshal(pub)

	for i, id := range []string{"alice", "bob"} {
		frag, ok := c.p.Render(protocols.RenderInput{Format: plugin.FormatMistgate, Capabilities: []string{"dnstunnel=1"}, Settings: c.profile,
			Secret: secrets[i], InboundPublic: public})
		if !ok {
			t.Fatalf("%s: the plugin did not render", id)
		}
		var path struct {
			V               int    `json:"v"`
			Domain          string `json:"domain"`
			Key             string `json:"key"`
			ServerPublicKey string `json:"server_public_key"`
		}
		if err := json.Unmarshal(frag.Data, &path); err != nil || path.V != 1 {
			t.Fatalf("path %s: %v", frag.Data, err)
		}
		// the device knows nothing but the path
		client, err := mgdns.NewClient(mgdns.ClientConfig{
			Domains: []string{path.Domain}, Credential: path.Key, ServerPublicKey: path.ServerPublicKey,
			Resolvers:   []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), h.port)},
			IdleTimeout: -1, SessionTimeout: 60 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		if err := client.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = client.Close() })
		roundTrip(t, dial(t, client), []byte("hello from "+id))
	}
	sessions := h.collect().Sessions
	if len(sessions) != 2 {
		t.Fatalf("sessions %+v, want one for each device", sessions)
	}
}

// crossResolver answers the NS and the address of the owner's two records as a registrar's DNS would, and the delegation check
// name with a real DNS query to the engine's own sockets (UDP, then TCP for what does not fit).
type crossResolver struct {
	*net.Resolver
	zone, ns string
}

func (r crossResolver) LookupNS(context.Context, string) ([]*net.NS, error) {
	return []*net.NS{{Host: r.ns + "."}}, nil
}

func (r crossResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP(crossNodeIP)}}, nil
}

// The panel's records check, with its check key from the plugin's state, is answered by the engine: the proof that a query for the
// zone came to this node, and not to another one.
func TestPanelDelegationCheckIsAnsweredByTheEngine(t *testing.T) {
	h := newHarness(t)
	c := newCrossPanel(t)
	if _, err := h.e.Apply(context.Background(), c.spec(t, h.port, true), nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	label := c.label(t)
	zone, ns := pdns.Zone("t.example.com", label), pdns.NSName("t.example.com", label)
	addr := net.JoinHostPort("127.0.0.1", itoa(h.port))
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	resolver := crossResolver{zone: zone, ns: ns, Resolver: &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}}}
	check := func(key []byte) pdns.Result {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return pdns.Check(ctx, resolver, pdns.CheckInput{Zone: zone, NSName: ns, NodeIPv4: netip.MustParseAddr(crossNodeIP), CheckKey: key, Nonce: "abcd1234efgh"})
	}
	if res := check(c.state); res.Verdict != pdns.VerdictOK || res.Reached != pdns.ReachedYes {
		t.Fatalf("the check with the plugin's key: %+v", res)
	}
	// another node, which does not hold this key, would not be believed
	other := append([]byte(nil), c.state...)
	other[0] ^= 0xFF
	if res := check(other); res.Reached != pdns.ReachedNo || res.Verdict != pdns.VerdictNotReached {
		t.Fatalf("the check with another key: %+v", res)
	}
}
