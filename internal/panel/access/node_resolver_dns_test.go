package access

import (
	"testing"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/panel/dns"
)

// The pair an AmneziaWG key holds (and TrustTunnel's list, which is the same one) when the preset hands out the node's
// resolver: that address twice, never a second server next to it.
func TestAWGPairOfTheNodeResolver(t *testing.T) {
	for _, c := range []struct {
		node  string
		count int
		pair  string
	}{
		{"", 4, "9.9.9.9,1.1.1.1"},
		{dnsdefaults.NodeResolver, 1, "192.0.2.53,192.0.2.53"},
		{dnsdefaults.NodeResolverBlock, 1, "192.0.2.54,192.0.2.54"},
	} {
		p := dns.Preset{Name: "node", Servers: []dns.Server{{Variant: "quad9/standard"}, {Variant: "cloudflare/standard"}}, Transport: dns.KindPlain, NodeResolver: c.node}
		servers, _ := awgServers(p)
		if len(servers) != c.count || dnsSig(servers) != c.pair {
			t.Errorf("%q: servers %v, pair %s", c.node, servers, dnsSig(servers))
		}
	}
}
