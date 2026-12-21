package subs

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The page's TrustTunnel links carry the server's name: no node name in it unless the owner shows node names.
func TestPageNameTemplateDropsTheNode(t *testing.T) {
	srv := []access.SubServer{{CountryCode: "DE", Node: "inner-de1", Profile: "tt"}}
	for tmpl, want := range map[string]string{"{node}": "DE", "x {node}": "DE", "{country} · {node}": "DE", "{country} · {profile}": "DE · tt"} {
		set := subsettings.Defaults()
		set.ServerNameTemplate = tmpl
		if got := remarks(srv, pageNameTemplate(set), "en")[0]; strings.Contains(got, "inner-de1") || !strings.HasSuffix(got, want) {
			t.Errorf("%q: %q, want it to end with %q", tmpl, got, want)
		}
		set.UserPage.ShowNodeNames = proto.Bool(true)
		if got := pageNameTemplate(set); got != tmpl {
			t.Errorf("switch on: %q, want the owner's %q", got, tmpl)
		}
	}
}
