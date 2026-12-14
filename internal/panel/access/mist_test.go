package access

import (
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

func TestMistExperimentalProfilePreview(t *testing.T) {
	e := newEnv(t)
	e.node("nod_de1", "de1", "de1.example.org", "active")
	for _, p := range must(e.s.ListProtocols(e.ctx, req(&adminv1.ListProtocolsRequest{}))).Msg.Protocols {
		if p.Id != protocols.MistID {
			continue
		}
		if !p.Experimental || len(p.Apps) != 0 {
			t.Fatal("Mist must be experimental and unavailable to link apps")
		}
		r := must(e.s.PreviewProfile(e.ctx, req(&adminv1.PreviewProfileRequest{Protocol: p.Id, NodeId: "nod_de1", SettingsJson: p.DefaultSettingsJson}))).Msg
		var path map[string]any
		if len(r.Errors) != 0 || json.Unmarshal([]byte(r.ClientPreview), &path) != nil || path["credential"] != protocols.MaskedSecret || path["server_name"] != "de1.example.org" {
			t.Fatalf("bad preview, errors %v", r.Errors)
		}
		return
	}
	t.Fatal("missing Mist protocol")
}

func TestMistNeedsItsOwnTCPPort(t *testing.T) {
	mist := plugin.InboundSpec{ID: "in_mist", Protocol: protocols.MistID, Listen: plugin.Listen{Network: "tcp", Port: 443},
		TLS: plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: "exit.example.org"}}
	hy2 := plugin.InboundSpec{ID: "in_hy", Protocol: "hysteria2", Listen: plugin.Listen{Network: "udp", Port: 8443},
		TLS: plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: "other.example.org"}}
	check := func(candidate, other plugin.InboundSpec, conflict bool) {
		t.Helper()
		peers := []nodeListen{{enabled: true, spec: other, l: other.Listen, protocol: other.Protocol}}
		err := portRefusal(candidate, "node", peers, nil, time.Now(), portSubject{})
		if conflict && connect.CodeOf(err) != connect.CodeAlreadyExists || !conflict && err != nil {
			t.Errorf("%s on %d with %s, expected conflict %v, got %v", candidate.Protocol, candidate.Listen.Port, other.Protocol, conflict, err)
		}
	}
	check(mist, hy2, true)
	check(hy2, mist, true)
	mist.Listen.Port = 8443
	check(mist, hy2, false)
	check(hy2, mist, false)
	check(mist, plugin.InboundSpec{ID: "in_tt", Protocol: "trusttunnel", Listen: mist.Listen, TLS: hy2.TLS}, true)
}
