package dns

import (
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The node's own resolver in a preset (Preset.NodeResolver: 192.0.2.53, or .54 which blocks ads). It is an address inside the
// tunnel: every node answers it for the traffic it carries, and nothing outside does. So an app gets it only for names it asks
// through the tunnel, and the preset's servers stay as the fallbacks:
//
//   - AmneziaWG keys (.conf, vpn://, the AmneziaWG proxies of Mihomo, AmneziaWG in the Mistgate app) and TrustTunnel: the
//     node's resolver alone (an AmneziaWG client wants two addresses and gets it twice);
//   - sing-box: the resolver of the tunnel; the names of the nodes are asked of the fallbacks;
//   - Xray JSON: the node's resolver, then the fallbacks, which Xray asks when the one before fails, and also on NXDOMAIN and
//     on an empty answer. A name .54 blocks comes back as 0.0.0.0, an answer, so it goes no further;
//   - Happ, INCY: the Remote resolver; the Domestic one, which is asked outside the VPN, stays a fallback;
//   - the Mistgate app, other protocols: the node's resolver alone (internal/panel/subs);
//   - Mihomo's dns section: not used, its resolvers' queries and some names do not go through the node;
//   - the plain link list carries no DNS.

// NodeResolverPresetID is the built-in preset whose address depends on the nodes of the answer (DnsPreset.node_resolver).
const NodeResolverPresetID = "dns_builtin_node"

// Mark stores the mark of the nodes before an answer carries their address (store.GiveResolver); an error = the answer goes
// out with the preset's servers.
type Mark func(ctx context.Context, nodeIDs []string) error

// PreviewMark stores nothing and lets the address through: an admin's preview shows what the person would get.
func PreviewMark(context.Context, []string) error { return nil }

// ForNodes is the preset as an answer for exactly these nodes carries it: a key has its one node, a link every node of its
// servers. It is the one place that decides. mark nil: a view, which writes nothing, so a node that lacks the mark leaves the
// servers.
func (p Preset) ForNodes(ctx context.Context, nodes []ResolverNode, now time.Time, mark Mark) Preset {
	out, unmarked := p.onNodes(nodes, now)
	if unmarked != nil && (mark == nil || mark(ctx, unmarked) != nil) {
		return p
	}
	return out
}

// onNodes gives the address (NodeResolver) when every node is ready and at least one is switched on; a preset that is not the
// built-in one, and an answer with no node, come back as they are. unmarked: the nodes to mark, set whenever one that takes
// "node-resolver/2" lacks the mark and one is switched on, also while the address is not given yet (a node that is switched off
// answers, and so becomes ready, only once it is marked). The list holds the marked ones too: the mark is stored only while
// one of the listed nodes is on.
func (p Preset) onNodes(nodes []ResolverNode, now time.Time) (out Preset, unmarked []string) {
	if p.ID != NodeResolverPresetID || len(nodes) == 0 {
		return p, nil
	}
	var ids []string
	on, ready, lacks, allBlock := false, true, false, true
	for _, n := range nodes {
		msg := NodeResolver(n, now)
		takes := store.CapabilityPresent(n.Caps, agentcap.NodeResolverStandby)
		if takes {
			ids = append(ids, n.ID)
			on, lacks = on || n.On, lacks || !n.Marked
		}
		// Inside an AmneziaWG tunnel the address is a redirect of the node's firewall to a socket of the resolver: with either
		// broken nothing answers. The node's process, which serves the other ways, is not concerned.
		deaf := n.Tunnel && (msg.ErrorCode == "listen_failed" || msg.ErrorCode == "firewall_failed")
		ready = ready && msg.Ready && !deaf
		allBlock = allBlock && n.On && msg.BlockSupported && msg.BlockNames > 0
	}
	if on && lacks {
		unmarked = ids
	}
	if !on || !ready {
		return p, unmarked
	}
	out = p
	out.NodeResolver, out.AllNodesBlock = dnsdefaults.NodeResolver, allBlock
	// Whether a node has its block list now does not matter: without one, and in standby, .54 answers as .53 does, while an address
	// that followed the list would move with every restart of a node, and each move reconnects apps and makes keys old.
	if p.BlockAds {
		out.NodeResolver = dnsdefaults.NodeResolverBlock
	}
	return out, unmarked
}

// nodeEndpoint is the node's resolver as an app gets it.
func (p Preset) nodeEndpoint() Endpoint { return Endpoint{Kind: KindPlain, Address: p.NodeResolver} }

// singboxAds says whether a sing-box profile keeps its own ad rule. Its one TUN asks a resolver for every name, so with .54
// the node blocks instead, and the owner's "never block this" reaches the person. The rule stays while some names get past
// that: the split's, which do not go to the node, or all of them when a node of the answer may not block. Without the rule a
// browser with its own DoH loses the blocking too: the route rule of the list also matched the sniffed server name.
// Xray JSON, Happ and INCY always keep theirs (they read BlockAds): used as a system proxy, and with INCY's "Internal", they
// hand the node a domain name, which never asks .54, and the ads would be back. Mihomo and the Mistgate app keep it too.
func (p Preset) singboxAds() bool {
	nodeBlocks := p.NodeResolver == dnsdefaults.NodeResolverBlock && p.AllNodesBlock && !(p.SplitDirect && len(p.Split) > 0)
	return p.BlockAds && !nodeBlocks
}

// ForRoutingProfile is the preset as the owner's own routing profile (Happ, INCY) can take it: without the node's resolver when
// the profile would not send that address through the tunnel, the one place where something answers it. That is a profile whose
// DirectIp or BlockIp holds it (geoip:private has 192.0.2.0/24 in v2fly's list; a negated list; the address or a network around
// it), or one that sends nothing but its rules through the tunnel (GlobalProxy "false"; a missing GlobalProxy is "true" by
// Happ's and INCY's documentation).
func (p Preset) ForRoutingProfile(globalProxy string, directIP, blockIP []string) Preset {
	addr, err := netip.ParseAddr(p.NodeResolver)
	if err != nil {
		return p // no node resolver
	}
	if globalProxy == "false" || slices.ContainsFunc(slices.Concat(directIP, blockIP), func(e string) bool {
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
