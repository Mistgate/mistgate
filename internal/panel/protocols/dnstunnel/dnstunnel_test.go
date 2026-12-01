package dnstunnel

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

const goodKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8" // 43 base64url characters

// settingsWith is the default settings with a domain, changed by mutate.
func settingsWith(mutate func(*Settings)) json.RawMessage {
	raw, _ := New().DefaultSettings()
	var s Settings
	_ = json.Unmarshal(raw, &s)
	s.BaseDomain = "t.example.com"
	if mutate != nil {
		mutate(&s)
	}
	out, _ := json.Marshal(s)
	return out
}

func TestValidate(t *testing.T) {
	p := New()
	if errs := p.Validate(settingsWith(nil)); len(errs) != 0 {
		t.Fatalf("default settings with a domain: %+v", errs)
	}
	raw, _ := p.DefaultSettings()
	if errs := p.Validate(raw); len(errs) != 1 || errs[0].Pointer != "/base_domain" || errs[0].Code != "required" {
		t.Fatalf("the defaults alone must ask for a domain, got %+v", errs)
	}
	long := strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 20) + ".com"
	for name, c := range map[string]struct {
		mutate  func(*Settings)
		pointer string
	}{
		"no domain":        {func(s *Settings) { s.BaseDomain = "  " }, "/base_domain"},
		"ip address":       {func(s *Settings) { s.BaseDomain = "203.0.113.7" }, "/base_domain"},
		"one label":        {func(s *Settings) { s.BaseDomain = "localdomain" }, "/base_domain"},
		"trailing dot":     {func(s *Settings) { s.BaseDomain = "t.example.com." }, "/base_domain"},
		"port":             {func(s *Settings) { s.BaseDomain = "t.example.com:53" }, "/base_domain"},
		"too long":         {func(s *Settings) { s.BaseDomain = long }, "/base_domain"},
		"egress":           {func(s *Settings) { s.Egress = "tor" }, "/egress"},
		"no sessions":      {func(s *Settings) { s.MaxSessions = 0 }, "/max_sessions"},
		"too many":         {func(s *Settings) { s.MaxSessions = 256 }, "/max_sessions"},
		"bad resolver":     {func(s *Settings) { s.ClientResolvers = []string{"dns.example.com"} }, "/client_resolvers/0"},
		"private resolver": {func(s *Settings) { s.ClientResolvers = []string{"192.168.1.1"} }, "/client_resolvers/0"},
		"v6 resolver":      {func(s *Settings) { s.ClientResolvers = []string{"2001:db8::1"} }, "/client_resolvers/0"},
		"duplicate":        {func(s *Settings) { s.ClientResolvers = []string{"system", "77.88.8.8", "77.88.8.8"} }, "/client_resolvers/2"},
		"too many resolvers": {func(s *Settings) {
			s.ClientResolvers = nil
			for i := range 25 {
				s.ClientResolvers = append(s.ClientResolvers, "198.51.100."+itoa(i+1))
			}
		}, "/client_resolvers"},
	} {
		errs := p.Validate(settingsWith(c.mutate))
		found := false
		for _, e := range errs {
			found = found || e.Pointer == c.pointer
		}
		if !found {
			t.Errorf("%s: want an error at %s, got %+v", name, c.pointer, errs)
		}
	}
	if errs := p.Validate(json.RawMessage(`{"base_domain":"t.example.com","port":53}`)); len(errs) != 1 || errs[0].Code != "invalid_json" {
		t.Errorf("an unknown field (the port is fixed): %+v", errs)
	}
	if errs := p.Validate(json.RawMessage(`{"base_domain":7}`)); len(errs) != 1 || errs[0].Pointer != "/base_domain" {
		t.Errorf("a wrong type: %+v", errs)
	}
	// uppercase is a domain; the zone is written lower case
	if errs := p.Validate(settingsWith(func(s *Settings) { s.BaseDomain = "T.Example.COM" })); len(errs) != 0 {
		t.Errorf("an upper-case domain: %+v", errs)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestSummaryAndFlags(t *testing.T) {
	p := New()
	if got := p.Summary(settingsWith(nil)); got != "DNS · *.t.example.com · UDP/TCP 53" {
		t.Errorf("Summary = %q", got)
	}
	if got := p.Summary(settingsWith(func(s *Settings) { s.Egress = "warp" })); !strings.HasSuffix(got, "· WARP") {
		t.Errorf("Summary with WARP = %q", got)
	}
	if got := p.Summary(json.RawMessage(`{}`)); got != "" {
		t.Errorf("Summary of an invalid profile = %q", got)
	}
	if !protocols.IsExperimental(p) {
		t.Error("the DNS tunnel must be marked experimental")
	}
	if protocols.IsPerDevice(p) {
		t.Error("a device has one credential for all inbounds of the profile, not one per profile")
	}
	// only the first-party app takes it: no link format
	for _, c := range p.Clients() {
		if c.Client != plugin.ClientMistgate || len(c.Formats) != 1 || c.Formats[0] != plugin.FormatMistgate {
			t.Errorf("client %+v", c)
		}
	}
	if protocols.AllowedForApps(p, plugin.ClientHapp, plugin.ClientAmnezia, plugin.ClientTelegram, plugin.ClientTrustTunnel, plugin.ClientMihomo, plugin.ClientSingbox) {
		t.Error("a link app must not get the DNS tunnel")
	}
	if len(p.Doctor()) != 0 {
		t.Error("no doctor check")
	}
	if p.ID() != protocols.DNSTunnelID {
		t.Error("protocols.DNSTunnelID differs from the plugin id")
	}
}

func TestInitInbound(t *testing.T) {
	p := New()
	seen := map[string]bool{}
	for range 50 {
		made, err := p.InitInbound(protocols.InboundInitInput{})
		if err != nil {
			t.Fatal(err)
		}
		pub, err := ParsePublic(made.Public)
		if err != nil {
			t.Fatalf("public %s: %v", made.Public, err)
		}
		if len(made.State) != 32 || pub.ServerPublicKey != "" {
			t.Fatalf("state %d bytes, public %s", len(made.State), made.Public)
		}
		seen[pub.Label] = true
	}
	if len(seen) < 45 {
		t.Errorf("labels repeat: %d different of 50", len(seen))
	}
}

func publicOf(label, key string) json.RawMessage {
	b, _ := json.Marshal(Public{Label: label, ServerPublicKey: key})
	return b
}

func TestBuildInbound(t *testing.T) {
	p := New()
	state := make([]byte, 32)
	state[0], state[31] = 0xAB, 0xCD
	in := protocols.InboundInput{
		Profile: protocols.ProfileView{ID: "prf_1", Settings: settingsWith(func(s *Settings) { s.MaxSessions = 40; s.Egress = "warp" })},
		Node:    protocols.NodeView{ID: "n1", Name: "de1", Address: "203.0.113.10"}, SpecVersion: 7, Enabled: true,
		PluginState: state, PluginPublic: publicOf("k3x9ab", goodKey),
	}
	spec, err := p.BuildInbound(in)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Protocol != "dnstunnel" || spec.ProfileID != "prf_1" || spec.Version != 7 || !spec.Enabled || spec.Egress != "warp" ||
		spec.Listen != (plugin.Listen{Network: "udp", Port: 53}) || spec.TLS != (plugin.TLS{}) {
		t.Fatalf("spec %+v", spec)
	}
	want := `{"zone":"k3x9ab.t.example.com","ns_name":"ns-k3x9ab.t.example.com","ns_address":"203.0.113.10","check_key":"ab` +
		strings.Repeat("00", 30) + `cd","max_sessions":40}`
	if string(spec.Settings) != want {
		t.Fatalf("settings\n got %s\nwant %s", spec.Settings, want)
	}
	if side := plugin.SideListens(spec); len(side) != 1 || side[0] != (plugin.Listen{Network: "tcp", Port: 53}) {
		t.Errorf("side listeners %+v: TCP 53 must stand beside UDP 53", side)
	}

	// a node reached by name has no address to write
	in.Node.Address = "de1.example.com"
	if spec, err = p.BuildInbound(in); err != nil || strings.Contains(string(spec.Settings), "ns_address") {
		t.Errorf("a node with a name: %s, %v", spec.Settings, err)
	}
	// an IPv6-only node, too
	in.Node.Address = "[2001:db8::10]"
	if spec, err = p.BuildInbound(in); err != nil || strings.Contains(string(spec.Settings), "ns_address") {
		t.Errorf("a node with an IPv6 address: %s, %v", spec.Settings, err)
	}

	// the same input gives the same bytes: the spec hash must not move
	in.Node.Address = "203.0.113.10"
	a, _ := p.BuildInbound(in)
	b, _ := p.BuildInbound(in)
	if string(a.Settings) != string(b.Settings) {
		t.Error("settings are not stable")
	}

	for name, mutate := range map[string]func(*protocols.InboundInput){
		"port override":   func(i *protocols.InboundInput) { i.PortOverride = 5353 },
		"server name":     func(i *protocols.InboundInput) { i.TLSServerNameOverride = "a.example.com" },
		"no label":        func(i *protocols.InboundInput) { i.PluginPublic = json.RawMessage(`{}`) },
		"bad label":       func(i *protocols.InboundInput) { i.PluginPublic = publicOf("K3X", "") },
		"no key":          func(i *protocols.InboundInput) { i.PluginState = nil },
		"short key":       func(i *protocols.InboundInput) { i.PluginState = state[:16] },
		"invalid profile": func(i *protocols.InboundInput) { i.Profile.Settings = json.RawMessage(`{}`) },
	} {
		bad := in
		mutate(&bad)
		if _, err := p.BuildInbound(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	in.PortOverride = 53
	if _, err := p.BuildInbound(in); err != nil {
		t.Errorf("port override 53 is the port: %v", err)
	}
}

func TestIssueCredential(t *testing.T) {
	p := New()
	a, err := p.IssueCredential(protocols.IssueInput{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := p.IssueCredential(protocols.IssueInput{})
	var nc NodeCredential
	if err := json.Unmarshal(a.NodeData, &nc); err != nil {
		t.Fatal(err)
	}
	if len(nc.KID) != 16 || !validHex(nc.KID) || len(nc.Key) != 43 || a.Secret != nc.KID+"."+nc.Key {
		t.Fatalf("credential %q / %s", a.Secret, a.NodeData)
	}
	if !strings.HasPrefix(string(a.NodeData), `{"kid":"`) || !strings.Contains(string(a.NodeData), `","key":"`) {
		t.Errorf("the field order is part of the credential hash: %s", a.NodeData)
	}
	if a.Secret == b.Secret {
		t.Error("two devices got one credential")
	}
}

func renderIn(secret string, caps ...string) protocols.RenderInput {
	return protocols.RenderInput{
		Format: plugin.FormatMistgate, Capabilities: caps, Settings: settingsWith(nil), Secret: secret,
		InboundPublic: publicOf("k3x9ab", goodKey),
	}
}

func TestRenderMistgate(t *testing.T) {
	p := New()
	issued, _ := p.IssueCredential(protocols.IssueInput{})
	frag, ok := p.Render(renderIn(issued.Secret, "dnstunnel=1"))
	if !ok {
		t.Fatal("not rendered")
	}
	want := `{"v":1,"domain":"k3x9ab.t.example.com","key":"` + issued.Secret + `","server_public_key":"` + goodKey + `","udp":false}`
	if string(frag.Data) != want || frag.Format != plugin.FormatMistgate {
		t.Fatalf("fragment %s", frag.Data)
	}

	// an app that does not announce dnstunnel=1 gets nothing; neither does one that announces another version
	for _, caps := range [][]string{nil, {"trusttunnel=1"}, {"dnstunnel=2"}, {"dnstunnel=0"}} {
		if _, ok := p.Render(renderIn(issued.Secret, caps...)); ok {
			t.Errorf("rendered for caps %v", caps)
		}
	}
	// no link format carries it
	for _, f := range []plugin.ClientFormat{plugin.FormatURIList, plugin.FormatXrayJSON, plugin.FormatSingbox, plugin.FormatMihomo, plugin.FormatAWGConf,
		plugin.FormatAmneziaVPN, plugin.FormatTelegramLink, plugin.FormatTTLink} {
		in := renderIn(issued.Secret, "dnstunnel=1")
		in.Format = f
		if frag, ok := p.Render(in); ok || len(frag.Data) != 0 {
			t.Errorf("format %s rendered %s", f, frag.Data)
		}
	}
	// the node has not reported its key yet: the app could not reach it
	in := renderIn(issued.Secret, "dnstunnel=1")
	in.InboundPublic = publicOf("k3x9ab", "")
	if _, ok := p.Render(in); ok {
		t.Error("rendered without the node's public key")
	}
	in.InboundPublic = publicOf("k3x9ab", "short")
	if _, ok := p.Render(in); ok {
		t.Error("rendered with a malformed public key")
	}
	in.InboundPublic = json.RawMessage(`{}`)
	if _, ok := p.Render(in); ok {
		t.Error("rendered without a label")
	}
	for _, secret := range []string{"", "nodot", "zz00000000000000." + goodKey, issued.Secret + ".x", "0011223344556677." + goodKey[:40]} {
		if _, ok := p.Render(renderIn(secret, "dnstunnel=1")); ok {
			t.Errorf("rendered the secret %q", secret)
		}
	}

	// the preview of a profile: masked, and it needs neither a key nor a secret
	in = renderIn("", "dnstunnel=1")
	in.MaskSecrets = true
	in.InboundPublic = publicOf("k3x9ab", "")
	frag, ok = p.Render(in)
	if !ok || strings.Contains(string(frag.Data), goodKey) || !strings.Contains(string(frag.Data), `"key":"••••"`) || !strings.Contains(string(frag.Data), `"server_public_key":"••••"`) {
		t.Fatalf("masked render %s %v", frag.Data, ok)
	}
	// an upper-case domain gives a lower-case zone
	in = renderIn(issued.Secret, "dnstunnel=1")
	in.Settings = settingsWith(func(s *Settings) { s.BaseDomain = "T.Example.COM" })
	if frag, ok = p.Render(in); !ok || !strings.Contains(string(frag.Data), `"domain":"k3x9ab.t.example.com"`) {
		t.Errorf("zone %s", frag.Data)
	}
}

func TestIPv6AndRelayTwinsAreRefused(t *testing.T) {
	// the twins of a server (an IPv6 entry, a relay) are made only where this says "": the DNS tunnel has none
	if got := protocols.IPv6Unsupported(plugin.InboundSpec{Protocol: "dnstunnel"}); got != "dnstunnel" {
		t.Errorf("IPv6Unsupported = %q", got)
	}
	if got := protocols.IPv6Unsupported(plugin.InboundSpec{Protocol: "hysteria2"}); got != "" {
		t.Errorf("IPv6Unsupported(hysteria2) = %q", got)
	}
}

func TestValidDNSTunnelKey(t *testing.T) {
	if !protocols.ValidDNSTunnelKey(goodKey) {
		t.Error("a good key")
	}
	for _, k := range []string{"", goodKey[:42], goodKey + "A", strings.Repeat("!", 43), goodKey[:42] + "B"} {
		if protocols.ValidDNSTunnelKey(k) {
			t.Errorf("accepted %q", k)
		}
	}
}
