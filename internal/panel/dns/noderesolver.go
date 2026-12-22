package dns

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

// The node's own resolver in a preset (Preset.NodeResolver: 192.0.2.53, or .54 which blocks ads). It is an address inside the
// tunnel: every node answers it for the traffic it carries, and nothing outside does. So an app gets it only for names it asks
// through the tunnel, and the preset's servers stay as the fallbacks:
//
//   - AmneziaWG keys (.conf, vpn://, the AmneziaWG proxies of Mihomo, AmneziaWG in the Mistgate app) and TrustTunnel: the
//     node's resolver alone (an AmneziaWG client wants two addresses and gets it twice);
//   - sing-box: the resolver of the tunnel; the names of the nodes are asked of the fallbacks;
//   - Xray JSON: the node's resolver, then the fallbacks (Xray asks the next one only when one fails);
//   - Happ, INCY: the Remote resolver; the Domestic one, which is asked outside the VPN, stays a fallback;
//   - the Mistgate app, other protocols: the node's resolver alone (internal/panel/subs);
//   - Mihomo's dns section: not used, its resolvers' queries and some names do not go through the node;
//   - the plain link list carries no DNS.

// nodeEndpoint is the node's resolver as an app gets it.
func (p Preset) nodeEndpoint() Endpoint { return Endpoint{Kind: KindPlain, Address: p.NodeResolver} }

// appBlocksAds says whether an app that asks the node for every name (sing-box, Xray JSON, Happ, INCY) keeps its own ad rule.
// The blocking address replaces the rule, so that the owner's "never block this" reaches the person. The rule stays while some
// names get past that: the split's, which do not go to the node, or all of them when a node of the answer does not block.
// Mihomo and the Mistgate app always keep it (they read BlockAds): part of their names never reaches the node.
func (p Preset) appBlocksAds() bool {
	nodeBlocks := p.NodeResolver == dnsdefaults.NodeResolverBlock && !p.SomeNodeUnblocked && !(p.SplitDirect && len(p.Split) > 0)
	return p.BlockAds && !nodeBlocks
}

// ForRoutingProfile is the preset as the owner's own routing profile (Happ, INCY) can take it: without the node's resolver when
// the profile would send that address outside the tunnel, where nothing answers it. That is a profile whose DirectIp holds it
// (geoip:private has 192.0.2.0/24 in v2fly's list; a negated list; the address or a network around it), and one that does not
// say it sends everything else through the tunnel (GlobalProxy other than "true").
func (p Preset) ForRoutingProfile(globalProxy string, directIP []string) Preset {
	addr, err := netip.ParseAddr(p.NodeResolver)
	if err != nil {
		return p // no node resolver
	}
	if globalProxy != "true" || slices.ContainsFunc(directIP, func(e string) bool {
		if net, err := netip.ParsePrefix(e); err == nil {
			return net.Contains(addr)
		}
		if ip, err := netip.ParseAddr(e); err == nil {
			return ip == addr
		}
		return strings.HasSuffix(strings.ToLower(e), ":private") || strings.Contains(e, "!")
	}) {
		p.NodeResolver = ""
	}
	return p
}
