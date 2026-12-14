package mist

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

func TestSettingsAndDedicatedTLSListener(t *testing.T) {
	p := New()
	raw, err := p.DefaultSettings()
	if err != nil || p.Validate(raw) != nil || !json.Valid(p.SettingsSchema()) || !p.Experimental() || p.Summary(raw) == "" {
		t.Fatalf("default settings %s, error %v", raw, err)
	}
	input := protocols.InboundInput{
		Profile:     protocols.ProfileView{ID: "test", Settings: raw},
		Node:        protocols.NodeView{Address: "exit.example.org"},
		SpecVersion: 9, Enabled: true,
	}
	spec, err := p.BuildInbound(input)
	if err != nil || spec.Listen.Network != "tcp" || spec.Listen.Port != 8443 || spec.Protocol != ID || spec.Egress != "direct" ||
		spec.TLS.Mode != plugin.TLSAcmeDomain || spec.TLS.ServerName != input.Node.Address ||
		spec.ProfileID != "test" || spec.Version != 9 || !spec.Enabled || string(spec.Settings) != "{}" {
		t.Fatalf("spec %#v, error %v", spec, err)
	}
	if _, ok := plugin.TCPRouteOf(spec); ok {
		t.Fatal("Mist cannot share an SNI listener")
	}
	input.Node.Address = "192.0.2.1"
	if _, err := p.BuildInbound(input); err != nil {
		var domain *protocols.NeedsDomainError
		if !errors.As(err, &domain) {
			t.Fatalf("expected a domain requirement, got %v", err)
		}
	} else {
		t.Fatal("an IP cannot determine an ACME domain")
	}
	input.Profile.Settings = json.RawMessage(`{"port":8443,"sni":"exit.example.org"}`)
	input.PortOverride = 1234
	input.TLSServerNameOverride = "other.example.org"
	if spec, err := p.BuildInbound(input); err != nil || spec.Listen.Port != 1234 || spec.TLS.ServerName != input.TLSServerNameOverride {
		t.Fatalf("overrides ignored, spec %#v, error %v", spec, err)
	}
	input.TLSServerNameOverride = "bad:name"
	if _, err := p.BuildInbound(input); err == nil {
		t.Fatal("accepted a non-DNS name")
	}
	for _, bad := range []string{`{}`, `null`, `{"port":0}`, `{"port":65536}`, `{"port":"443"}`, `{"port":443}{}`, `{"port":443,"sni":"127.0.0.1"}`, `{"port":443,"tls_mode":"self_signed"}`, `{"port":443,"egress":"warp"}`} {
		input.Profile.Settings = json.RawMessage(bad)
		input.TLSServerNameOverride = ""
		_, err := p.BuildInbound(input)
		if p.Validate(input.Profile.Settings) == nil || err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestNodeOnlyReceivesVerifierOfClientString(t *testing.T) {
	p := New()
	issued, err := p.IssueCredential(protocols.IssueInput{})
	if err != nil {
		t.Fatal(err)
	}
	next, err := p.IssueCredential(protocols.IssueInput{})
	if err != nil || len(issued.Secret) != 64 || strings.ToLower(issued.Secret) != issued.Secret || next.Secret == issued.Secret {
		t.Fatal("credentials must be unique and canonical")
	}
	if _, err := hex.DecodeString(issued.Secret); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(issued.Secret))
	if string(issued.NodeData) != fmt.Sprintf(`{"sha256":"%x"}`, hash) || bytes.Contains(issued.NodeData, []byte(issued.Secret)) {
		t.Fatal("node data is not the expected verifier")
	}
}

func renderInput() protocols.RenderInput {
	return protocols.RenderInput{
		Format: plugin.FormatMistgate, Capabilities: []string{"mist=1"}, Secret: strings.Repeat("a3", 32),
		Inbound: protocols.InboundView{ID: "inbound", Node: protocols.NodeView{ID: "node", Address: "relay.example.com"}, Port: 8443,
			TLSMode: plugin.TLSAcmeDomain, TLSServerName: "exit.example.org"},
	}
}

func TestRenderRequiresOptInAndHidesSecretsInPreview(t *testing.T) {
	p := New()
	for _, change := range []func(*protocols.RenderInput){
		func(in *protocols.RenderInput) { in.Format = plugin.FormatURIList },
		func(in *protocols.RenderInput) { in.Capabilities = nil },
		func(in *protocols.RenderInput) { in.Capabilities = []string{"mist=11", "trusttunnel=1"} },
		func(in *protocols.RenderInput) { in.Secret = "short" },
		func(in *protocols.RenderInput) { in.Secret = strings.ToUpper(in.Secret) },
		func(in *protocols.RenderInput) { in.Secret = strings.Repeat("x", 64) },
		func(in *protocols.RenderInput) { in.Inbound.TLSMode = plugin.TLSSelfSigned },
		func(in *protocols.RenderInput) { in.Inbound.TLSServerName = "192.0.2.1" },
		func(in *protocols.RenderInput) { in.Inbound.Node.Address = "bad@site.example" },
		func(in *protocols.RenderInput) { in.Inbound.Node.Address = "[fe80::1%bad]" },
		func(in *protocols.RenderInput) { in.Inbound.Port = 0 },
	} {
		in := renderInput()
		change(&in)
		if f, ok := p.Render(in); ok || len(f.Data) != 0 {
			t.Fatal("rendered an ineligible path")
		}
	}
	in := renderInput()
	in.MaskSecrets = true
	f, ok := p.Render(in)
	if !ok || bytes.Contains(f.Data, []byte(in.Secret)) || !bytes.Contains(f.Data, []byte(protocols.MaskedSecret)) {
		t.Fatal("preview exposed a credential")
	}
}

func TestOnlyAlternatesOfSameSessionOwnerAndCertificate(t *testing.T) {
	in := renderInput()
	v := in.Inbound
	v.Node.Address = "2001:db8::1"
	badID, badHost, badNode, badTLS := v, v, v, v
	badID.ID = "other"
	badHost.TLSServerName = "other.example.org"
	badNode.Node.ID = "other"
	badTLS.TLSMode = plugin.TLSSelfSigned
	for i, bad := range []protocols.InboundView{badID, badHost, badNode, badTLS} {
		bad.Port = uint16(2000 + i)
		in.MistAlternates = append(in.MistAlternates, bad)
	}
	in.MistAlternates = append(in.MistAlternates, in.Inbound, v)
	v.Node.Address = "[2001:db8::1]"
	in.MistAlternates = append(in.MistAlternates, v)
	v.Node.Address = "192.0.2.1"
	for i := 1; i <= 9; i++ {
		v.Port = uint16(3000 + i)
		in.MistAlternates = append(in.MistAlternates, v)
	}
	f, ok := New().Render(in)
	var got clientSettings
	if !ok || f.Format != plugin.FormatMistgate || json.Unmarshal(f.Data, &got) != nil || got.Credential != in.Secret || got.ServerName != in.Inbound.TLSServerName {
		t.Fatal("invalid client settings")
	}
	want := []string{"https://relay.example.com:8443/mist/v1", "https://[2001:db8::1]:8443/mist/v1"}
	for i := 1; i <= 6; i++ {
		want = append(want, fmt.Sprintf("https://192.0.2.1:%d/mist/v1", 3000+i))
	}
	if !slices.Equal(got.URLs, want) {
		t.Fatalf("URLs %v, want %v", got.URLs, want)
	}
}
