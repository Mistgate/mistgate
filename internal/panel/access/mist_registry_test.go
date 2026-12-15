//go:build mistv1

package access

import (
	"encoding/json"
	"testing"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/protocols"
)

// The registry has Mist only in a panel built with -tags mistv1.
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
