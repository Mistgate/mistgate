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

// The links of the page (Telegram, TrustTunnel) name the node and its address only with the switch on, and never give the node's
// address to a twin, which connects to another one.
func TestPageLinksNameTheNodeOnlyWhenShown(t *testing.T) {
	v := access.SubView{}
	for _, mark := range []string{"", access.MarkIPv6, access.ViaMark("RU")} {
		srv := access.SubServer{NodeID: "nod_1", Node: "de1", Address: "de1.example.com", CountryCode: "DE", URI: "tg://proxy?server=x", Mark: mark}
		v.Telegram = append(v.Telegram, srv)
		v.TrustTunnel = append(v.TrustTunnel, srv)
	}
	v.TrustTunnel = append(v.TrustTunnel, access.SubServer{NodeID: "nod_2", Node: "nl1", Address: "nl1.example.com", Note: "self_signed"})
	for _, show := range []bool{false, true} {
		tg, tt := pageTelegramOf(v, "en", show).Links, pageTrustTunnelOf(v, "en", show).Links
		if len(tg) != 3 || len(tt) != 4 {
			t.Fatalf("links = %d and %d", len(tg), len(tt))
		}
		name, host := "", ""
		if show {
			name, host = "de1", "de1.example.com"
		}
		for i := range tg {
			if i > 0 {
				host = ""
			}
			if tg[i].NodeName != name || tg[i].Host != host || tt[i].NodeName != name || tt[i].Host != host {
				t.Errorf("show=%v link %d: Telegram %q %q, TrustTunnel %q %q, want %q %q", show, i, tg[i].NodeName, tg[i].Host, tt[i].NodeName, tt[i].Host, name, host)
			}
		}
		if tt[0].IPv6 || !tt[1].IPv6 || tt[2].IPv6 || !tt[2].Relay {
			t.Errorf("the twins are not told apart: %+v", tt)
		}
		if tt[3].Host != "" || show != (tt[3].NodeName == "nl1") {
			t.Errorf("show=%v, a server without a link: %q %q", show, tt[3].NodeName, tt[3].Host)
		}
	}
}
