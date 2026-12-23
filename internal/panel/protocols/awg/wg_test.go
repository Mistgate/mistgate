package awg

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/node/awg/awgcfg"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

// fixtureWG is a plain WireGuard profile as it is stored: the neutral block and the header protection key the framework
// keeps from the defaults, which must never be sent anywhere.
func fixtureWG() Settings {
	return Settings{
		Version: VersionWG, Port: 51842, MTU: 1280, Egress: "direct",
		Subnet4: "10.66.4.0/22", Subnet6: "fd66:66:0:1::/64",
		Obfuscation: Obfuscation{
			Preset: "custom", H1: "1", H2: "2", H3: "3", H4: "4",
			PersistentKeepalive: "25", HeaderProtectionKey: key32(0x40),
		},
	}
}

func TestWireGuardConf(t *testing.T) {
	frag, ok := New().Render(renderInput(t, fixtureWG(), plugin.FormatAWGConf))
	if !ok {
		t.Fatal("no .conf")
	}
	golden(t, "wg.conf", frag.Data)
	// Official apps refuse a key they do not know: only these, so no line of AmneziaWG.
	known := map[string][]string{
		"[Interface]": {"PrivateKey", "ListenPort", "Address", "DNS", "MTU"},
		"[Peer]":      {"PublicKey", "PresharedKey", "AllowedIPs", "Endpoint", "PersistentKeepalive"},
	}
	section := ""
	for _, line := range strings.Split(strings.TrimSpace(string(frag.Data)), "\n") {
		if line == "" {
			continue
		}
		if _, ok := known[line]; ok {
			section = line
			continue
		}
		k, _, _ := strings.Cut(line, " = ")
		if !slices.Contains(known[section], k) {
			t.Errorf("%s: %q is no key of a plain WireGuard config", section, k)
		}
	}
}

// Nothing but the .conf: no vpn:// key, no Mihomo proxy, no Mistgate path, whatever the app says it can do.
func TestWireGuardRendersConfOnly(t *testing.T) {
	for _, f := range []plugin.ClientFormat{plugin.FormatAmneziaVPN, plugin.FormatMihomo, plugin.FormatMistgate, plugin.FormatURIList, plugin.FormatXrayJSON, plugin.FormatSingbox} {
		in := renderInput(t, fixtureWG(), f)
		in.Capabilities = []string{"awg=wg", "awg=2.0", "awg=3.1"}
		if frag, ok := New().Render(in); ok || len(frag.Data) != 0 || frag.Note != plugin.NoteAWG {
			t.Errorf("%s: ok %v, note %q, %d bytes", f, ok, frag.Note, len(frag.Data))
		}
	}
}

func TestWireGuardNodeAndClient(t *testing.T) {
	s := fixtureWG()
	spec, err := New().BuildInbound(protocols.InboundInput{
		Profile: protocols.ProfileView{Settings: raw(t, s)}, Node: protocols.NodeView{Address: "203.0.113.10"},
		Enabled: true, SpecVersion: 1, PluginState: []byte(key32(0x20)),
	})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "node_settings_wg.json", append([]byte(spec.Settings), '\n')) // version "2.0", neutral, no header protection key
	ns, err := awgcfg.ParseSettings(spec.Settings)
	if err != nil {
		t.Fatal(err)
	}
	if ns.Version != awgcfg.Version20 {
		t.Errorf("the node gets version %q", ns.Version)
	}
	if r := awgcfg.Validate(ns, awgcfg.Options{MTU: 1280}); !r.OK() {
		t.Errorf("the node refuses the inbound: %v", r.Err())
	}

	// The in-process checker is configured like the node: no 3.x key, or it could not handshake.
	in := renderInput(t, s, plugin.FormatAWGConf)
	in.NodeAddr = "203.0.113.10"
	c, err := ClientDevice(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"header_protection_key", "random_trailers", "disable_cookies", "\ni1="} {
		if strings.Contains(c.IPC, k) {
			t.Errorf("the checker's configuration has %q", k)
		}
	}
}

func TestWireGuardValidation(t *testing.T) {
	p := New()
	if errs := p.Validate(raw(t, fixtureWG())); len(errs) != 0 {
		t.Fatalf("the neutral profile is refused: %v", errs)
	}
	for ptr, mut := range map[string]func(*Obfuscation){
		"jc": func(o *Obfuscation) { o.Jc = 1 }, "jmin": func(o *Obfuscation) { o.Jmin, o.Jmax = 1, 1 }, "jmax": func(o *Obfuscation) { o.Jmax = 50 },
		"s1": func(o *Obfuscation) { o.S1 = 1 }, "s2": func(o *Obfuscation) { o.S2 = 1 }, "s3": func(o *Obfuscation) { o.S3 = 1 }, "s4": func(o *Obfuscation) { o.S4 = 1 },
		"h1": func(o *Obfuscation) { o.H1 = "5" }, "h2": func(o *Obfuscation) { o.H2 = "6" }, "h3": func(o *Obfuscation) { o.H3 = "7" }, "h4": func(o *Obfuscation) { o.H4 = "8" },
		"i1": func(o *Obfuscation) { o.I1 = fixtureI1 }, "i5": func(o *Obfuscation) { o.I5 = fixtureI1 },
		"per_device_signature":     func(o *Obfuscation) { o.PerDeviceSignature, o.SignatureSeed = true, "x" },
		"content_padding_addition": func(o *Obfuscation) { o.ContentPaddingAddition = "2-10" },
		"random_trailers":          func(o *Obfuscation) { o.RandomTrailers = true },
		"disable_cookies":          func(o *Obfuscation) { o.DisableCookies = true },
		"persistent_keepalive":     func(o *Obfuscation) { o.PersistentKeepalive = "20-30" },
	} {
		s := fixtureWG()
		mut(&s.Obfuscation)
		errs := p.Validate(raw(t, s))
		if !slices.ContainsFunc(errs, func(e protocols.FieldError) bool {
			return e.Pointer == "/obfuscation/"+ptr && e.Code == "not_in_wg"
		}) {
			t.Errorf("%s: %v", ptr, errs)
		}
		// The words of AmneziaWG 2.0 ("pick 3.1") must never answer for plain WireGuard.
		if slices.ContainsFunc(errs, func(e protocols.FieldError) bool { return e.Code == "not_in_version" }) {
			t.Errorf("%s: an AmneziaWG code for plain WireGuard: %v", ptr, errs)
		}
	}
	// The .conf gets the keepalive as it is written, and a stock client takes nothing but one number.
	same := fixtureWG()
	same.Obfuscation.PersistentKeepalive = "25-25"
	if errs := p.Validate(raw(t, same)); len(errs) != 1 || errs[0].Code != "not_in_wg" {
		t.Errorf("a range of one number: %v", errs)
	}
	// 2.0 keeps its code for the same settings.
	old := fixture20()
	old.Obfuscation.RandomTrailers, old.Obfuscation.PersistentKeepalive = true, "20-30"
	errs := p.Validate(raw(t, old))
	for _, ptr := range []string{"random_trailers", "persistent_keepalive"} {
		if !slices.ContainsFunc(errs, func(e protocols.FieldError) bool {
			return e.Pointer == "/obfuscation/"+ptr && e.Code == "not_in_version"
		}) {
			t.Errorf("2.0 %s: %v", ptr, errs)
		}
	}
}

func TestWireGuardNormalize(t *testing.T) {
	// merged is what the framework makes of a bare {"version":"wg"}: the 3.1 defaults under it.
	merged := fixture31()
	merged.Version = VersionWG
	input := json.RawMessage(`{"version":"wg"}`)
	for _, save := range []bool{true, false} { // a preview gets the block too: there is nothing random in it
		out, err := New().NormalizeSettings(protocols.NormalizeInput{Input: input, Merged: raw(t, merged), Save: save})
		if err != nil {
			t.Fatal(err)
		}
		got, errs := parse(out)
		want := Obfuscation{Preset: "custom", H1: "1", H2: "2", H3: "3", H4: "4", PersistentKeepalive: "25", HeaderProtectionKey: merged.Obfuscation.HeaderProtectionKey}
		if errs != nil || got.Obfuscation != want || len(validate(got)) != 0 {
			t.Errorf("save %v: %+v %v", save, got.Obfuscation, errs)
		}
	}
	// A block that was sent is kept, so that the validator refuses it rather than silently dropping it.
	out, err := New().NormalizeSettings(protocols.NormalizeInput{Input: json.RawMessage(`{"version":"wg","obfuscation":{"jc":4}}`), Merged: raw(t, merged), Save: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := parse(out); got.Obfuscation.Jc != 4 || len(validate(got)) == 0 {
		t.Errorf("a sent block was replaced: %+v", got.Obfuscation)
	}
	// The fields that were not sent are neutral, not those of the 3.1 defaults: a keepalive alone is enough.
	out, err = New().NormalizeSettings(protocols.NormalizeInput{Input: json.RawMessage(`{"version":"wg","obfuscation":{"persistent_keepalive":"20"}}`), Merged: raw(t, merged), Save: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := parse(out); got.Obfuscation.PersistentKeepalive != "20" || got.Obfuscation.HeaderProtectionKey != merged.Obfuscation.HeaderProtectionKey || len(validate(got)) != 0 {
		t.Errorf("a keepalive alone: %+v %v", got.Obfuscation, validate(got))
	}
}

func TestWireGuardAdvice(t *testing.T) {
	p := New()
	s := fixtureWG()
	s.MTU = 1420 // the AmneziaVPN remark about MTU does not apply
	if got := Warnings(raw(t, s)); len(got) != 1 || got[0].Code != "wg_visible" {
		t.Errorf("warnings = %+v", got)
	}
	if _, ok := ScoreSettings(raw(t, s)); ok {
		t.Error("plain WireGuard has an obfuscation score")
	}
	if got := p.MinClients(raw(t, s)); len(got) != 0 {
		t.Errorf("min clients = %v", got)
	}
	s.Egress = "warp"
	if got := p.Summary(raw(t, s)); got != "UDP 51842 · WireGuard · WARP" {
		t.Errorf("summary = %q", got)
	}
}
