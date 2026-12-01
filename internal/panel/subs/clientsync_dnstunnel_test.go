package subs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"
	"github.com/mistgate/mistgate/internal/plugin"
)

const syncDNSKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"

// dnsTunnelServer is a server of the DNS tunnel as the access module hands it over: the settings are what the real plugin renders
// for the app that announced dnstunnel=1.
func dnsTunnelServer(t *testing.T, resolvers []string) (access.SubServer, []string) {
	t.Helper()
	p := dnstunnel.New()
	issued, err := p.IssueCredential(protocols.IssueInput{})
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := json.Marshal(dnstunnel.Settings{BaseDomain: "t.example.com", Egress: "direct", MaxSessions: 64, ClientResolvers: resolvers})
	public, _ := json.Marshal(dnstunnel.Public{Label: "k3x9ab", ServerPublicKey: syncDNSKey})
	frag, ok := p.Render(protocols.RenderInput{Format: plugin.FormatMistgate, Capabilities: []string{"dnstunnel=1"}, Settings: settings, Secret: issued.Secret, InboundPublic: public})
	if !ok {
		t.Fatal("the plugin did not render")
	}
	return access.SubServer{URI: string(frag.Data), Protocol: "dnstunnel", ProfileID: "prf_d", Profile: "DNS", NodeID: "nod_3", InboundID: "inb_9", PathKey: "direct",
		Node: "edge-hel-c", CountryCode: "FI", Location: "Helsinki", Exit: "direct"}, resolvers
}

func TestClientSyncDNSTunnel(t *testing.T) {
	in := syncInput(t)
	server, _ := dnsTunnelServer(t, []string{"system", "77.88.8.8", "77.88.8.1"})
	in.View.Servers = append(in.View.Servers, server)
	in.View.DNSTunnelResolvers = []string{"system", "77.88.8.8", "77.88.8.1"}
	body, err := json.Marshal(buildClientSync(in))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		DNSTunnel *struct {
			TTL       int `json:"ttl"`
			Resolvers []struct {
				Addr  string `json:"addr"`
				Proto string `json:"proto"`
			} `json:"resolvers"`
		} `json:"dns_tunnel"`
		Servers []struct {
			Paths []struct {
				Protocol string          `json:"protocol"`
				Purpose  string          `json:"purpose"`
				Via      string          `json:"via"`
				IPv6     bool            `json:"ipv6"`
				Settings json.RawMessage `json:"settings"`
			} `json:"paths"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.DNSTunnel == nil || got.DNSTunnel.TTL != 86400 || len(got.DNSTunnel.Resolvers) != 3 ||
		got.DNSTunnel.Resolvers[0].Addr != "system" || got.DNSTunnel.Resolvers[0].Proto != "" ||
		got.DNSTunnel.Resolvers[1].Addr != "77.88.8.8:53" || got.DNSTunnel.Resolvers[1].Proto != "udp" || got.DNSTunnel.Resolvers[2].Addr != "77.88.8.1:53" {
		t.Fatalf("dns_tunnel = %+v", got.DNSTunnel)
	}
	var dnsPaths int
	for _, s := range got.Servers {
		for _, p := range s.Paths {
			if p.Protocol != "dnstunnel" {
				if p.Purpose != "" {
					t.Errorf("a %s path has the purpose %q: only the tunnel is for white lists", p.Protocol, p.Purpose)
				}
				continue
			}
			dnsPaths++
			if p.Purpose != "whitelist" || p.Via != "direct" || p.IPv6 {
				t.Errorf("DNS tunnel path = %+v", p)
			}
			var settings map[string]any
			if err := json.Unmarshal(p.Settings, &settings); err != nil {
				t.Fatal(err)
			}
			if len(settings) != 5 || settings["v"] != float64(1) || settings["domain"] != "k3x9ab.t.example.com" || settings["server_public_key"] != syncDNSKey ||
				settings["udp"] != false || !strings.Contains(settings["key"].(string), ".") {
				t.Errorf("settings %s", p.Settings)
			}
		}
	}
	if dnsPaths != 1 {
		t.Fatalf("%d DNS tunnel paths in %s", dnsPaths, body)
	}
}

func TestClientSyncWithoutDNSTunnelHasNoBlock(t *testing.T) {
	body, _ := json.Marshal(buildClientSync(syncInput(t)))
	if strings.Contains(string(body), "dns_tunnel") || strings.Contains(string(body), "purpose") {
		t.Errorf("a person without the DNS tunnel gets %s", body)
	}
	// resolvers without a path of the tunnel in the view say nothing either
	in := syncInput(t)
	in.View.DNSTunnelResolvers = []string{"system"}
	if body, _ = json.Marshal(buildClientSync(in)); strings.Contains(string(body), "dns_tunnel") {
		t.Errorf("a block without a path: %s", body)
	}
}
