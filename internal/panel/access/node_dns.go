package access

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/dnsdefaults"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/protocols/awg"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// DNS per node for the person (migration 00044, the user page's "DNS for each server"): the rule is in the dns module
// (NodeChoices); this file carries it into what a client is handed and into the page's data.
//
// Where it reaches: the AmneziaWG keys (.conf, vpn://, QR) and the AmneziaWG proxies of a Mihomo profile carry a resolver
// per server, so they get the DNS of their node. The apps that take the link (Happ, Hysteria2 in Mihomo, Xray JSON, sing-box)
// have one resolver for the whole subscription: they get the DNS of the link apps (dns.LinkDNS), which the person may pick on
// their page too. A pick for the link apps never reaches the keys, and a pick per server never reaches the link apps.

// nodeDNS resolves a person's DNS preset per node, for one request.
type nodeDNS struct {
	s       *Service
	choices dns.NodeChoices
	cache   map[string]dns.Preset
	user    *dns.Preset
	link    dns.LinkDNS
	all     map[string]dns.Preset // presets from the subscription read
	mark    dns.Mark              // of the AmneziaWG and TrustTunnel configs rendered with awg; nil = a view
}

func (s *Service) newNodeDNS(ctx context.Context, userID string) *nodeDNS {
	state, err := s.dns.SubscriptionState(ctx, userID)
	if err == nil {
		n := &nodeDNS{s: s, choices: state.Choices, cache: map[string]dns.Preset{}, link: state.Link, all: state.Presets}
		if state.Effective.ID != "" {
			n.user = &state.Effective
		}
		return n
	}
	s.log.Warn("access: cannot read the subscription DNS state", "err", err)
	return &nodeDNS{s: s, choices: dns.NewNodeChoices(nil, nil), cache: map[string]dns.Preset{}, all: map[string]dns.Preset{}}
}

// linkApps is the preset of the person's link apps: their pick for them, else their own, the group's, the offer's default or
// the instance's.
func (n *nodeDNS) linkApps() (dns.Preset, bool) {
	p, ok := n.all[n.link.Effective]
	return p, ok
}

// withoutNode is the preset that applies to the person where no node decides (the keys): their own, the group's, the instance's.
func (n *nodeDNS) withoutNode() (dns.Preset, bool) {
	if n.user == nil {
		return dns.Preset{}, false
	}
	return *n.user, true
}

// on is the preset that applies to the person on a node: the pick the node still offers, else the node's default, else
// withoutNode.
func (n *nodeDNS) on(nodeID string) (dns.Preset, bool) {
	id := n.choices.Effective(nodeID)
	if id == "" {
		return n.withoutNode()
	}
	if p, ok := n.cache[id]; ok {
		return p, true
	}
	p, err := n.preset(id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			n.s.log.Warn("access: cannot read a dns preset", "err", err)
		}
		return n.withoutNode()
	}
	n.cache[id] = p
	return p, true
}

// preset is one preset by id; store.ErrNotFound when it is gone. The subscription state already read them in one batch.
func (n *nodeDNS) preset(id string) (dns.Preset, error) {
	if p, ok := n.all[id]; ok {
		return p, nil
	}
	return dns.Preset{}, store.ErrNotFound
}

// awg is what an AWG config of the node carries: the plain IPv4 resolvers of the preset that applies there (the node's own
// resolver where the preset hands it out), and whether the preset's split-direct rules are lost (a .conf carries one pair of
// addresses, no split).
func (n *nodeDNS) awg(ctx context.Context, node store.AccessNode) (servers []string, splitLost bool) {
	return n.plain(ctx, node, true)
}

// trustTunnel is the same list in a TrustTunnel link. The node's resolver is answered there by the node's process, not through
// a redirect inside a tunnel, so a fault of the tunnels does not take it away.
func (n *nodeDNS) trustTunnel(ctx context.Context, node store.AccessNode) []string {
	servers, _ := n.plain(ctx, node, false)
	return servers
}

func (n *nodeDNS) plain(ctx context.Context, node store.AccessNode, tunnel bool) (servers []string, splitLost bool) {
	pre, ok := n.on(node.ID)
	if !ok {
		return nil, false
	}
	// pre is a copy: the address of this node never gets into the presets that are kept.
	return awgServers(pre.ForNodes(ctx, []dns.ResolverNode{resolverNode(node, tunnel)}, n.s.now(), n.mark))
}

// dnsSig is the resolver pair an AWG config carries for these servers (what awg.PickDNS puts in the .conf). A key holds the
// pair it was issued with, per node (device_credential.dns_sig); it is stale on a node when the pair that applies now is another.
func dnsSig(servers []string) string {
	pair, _ := awg.PickDNS(servers)
	return pair[0] + "," + pair[1]
}

// ruSigKey is where a "Russian services direct" key records the version of the list it holds in dns_sig (no node has this id).
const ruSigKey = "_ru"

// markDNSStale sets DNSStale of AWG devices of the person u: the nodes where the DNS that applies now is not the one the key
// was issued with. Whatever changed it counts (the person's pick or its removal, the owner's offer or default, an edited
// or deleted preset). A key with nothing recorded, or on a node the person no longer uses, is not stale. The same goes for the list
// of a "Russian services direct" key (RouteStale): it records the version of the list it was rendered with (awg.RUDirectVersion).
func (s *Service) markDNSStale(u store.AccessUser, gs store.AccessGroups, full []store.AccessInboundFull, n *nodeDNS, devs []store.AccessAWGDevice) {
	type applies struct {
		pre  dns.Preset
		pair string // "" = unknown
	}
	now := map[string]applies{} // node id -> what applies to the person now
	for i := range devs {
		d := &devs[i]
		d.DNSStale = nil
		list := d.DNSSig[ruSigKey]
		d.RouteStale = d.Route == awg.RouteRUDirect && list != "" && list != awg.RUDirectVersion
		for _, f := range full {
			held, ok := d.DNSSig[f.Node.ID]
			if !ok || f.Profile.ID != d.ProfileID || !s.usable(f, gs, u) || slices.Contains(d.DNSStale, f.Node.ID) {
				continue
			}
			cur, seen := now[f.Node.ID]
			if !seen {
				if pre, ok := n.on(f.Node.ID); ok {
					// What a new key would carry. Nothing is written: the mark waits until the key is got.
					servers, _ := awgServers(pre.ForNodes(context.Background(), []dns.ResolverNode{resolverNode(f.Node, true)}, s.now(), dns.PreviewMark))
					cur = applies{pre, dnsSig(servers)}
				}
				now[f.Node.ID] = cur
			}
			if cur.pair != "" && cur.pair != held && !stillAnswered(cur.pre, f.Node, held, cur.pair) {
				d.DNSStale = append(d.DNSStale, f.Node.ID)
			}
		}
	}
}

// stillAnswered says that a key holding the node's resolver stays good although a new one would differ: under the preset that
// hands the address out, a marked node with "node-resolver/2" answers it also switched off, down or out of reach. What makes
// such a key old: the preset's block_ads switched on or off, another preset, an agent that lost "node-resolver/2". One case
// waits: a key with .53 whose node is switched off (or whose tunnels cannot answer) when block_ads is switched on stays good
// until the node is on again, since until then a new key would not carry .54 either.
func stillAnswered(pre dns.Preset, n store.AccessNode, held, now string) bool {
	if pre.ID != dns.NodeResolverPresetID || !n.ResolverGiven || !store.CapabilityPresent(n.AgentCaps, agentcap.NodeResolverStandby) {
		return false
	}
	plain, blocking := dnsSig([]string{dnsdefaults.NodeResolver}), dnsSig([]string{dnsdefaults.NodeResolverBlock})
	switch held {
	case blocking:
		return pre.BlockAds
	case plain:
		return !pre.BlockAds || now != blocking
	}
	return false
}

func awgServers(pre dns.Preset) (servers []string, splitLost bool) {
	eps, _ := pre.EndpointsFor(dns.ClientAmneziaWG)
	for _, e := range eps {
		if e.Kind != dns.KindPlain {
			continue
		}
		if a, err := netip.ParseAddr(e.Address); err == nil {
			servers = append(servers, a.String())
		} else if ap, err := netip.ParseAddrPort(e.Address); err == nil {
			servers = append(servers, ap.Addr().String())
		}
	}
	return servers, pre.SplitDirect && len(pre.Split) > 0
}

// ---- the page's data ----

// SubNodeDNS is what the page says about the DNS of one server; nil on a server that offers no choice.
type SubNodeDNS struct {
	Choice    string   // what the person picked ("" = nothing, or a pick the node no longer offers)
	Effective string   // the preset id that applies on this server
	Options   []string // what the owner offers, in order
	Default   string   // what applies without a pick: the node's default, else the person's usual DNS (rule 3)
	// KeysToRefresh are the AmneziaWG devices of the person with a key on this server that holds a DNS other than the one
	// that applies now.
	KeysToRefresh []string
}

// SubDNSPreset is a preset the page names: the stored name and description, translated by the page (dns.Preset.NameIn).
type SubDNSPreset = dns.Preset

// nodeDNSData fills the DNS of the page's servers and the presets they name. awgs are the AWG devices of the person.
func (s *Service) nodeDNSData(ctx context.Context, v *SubView, n *nodeDNS, awgs []store.AccessAWGDevice) {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for i := range v.Nodes {
		node := &v.Nodes[i]
		opts := n.choices.Options(node.ID)
		if len(opts) == 0 {
			continue
		}
		eff, ok := n.on(node.ID)
		d := &SubNodeDNS{Choice: n.choices.Pick(node.ID), Options: opts, Default: n.choices.Default(node.ID), KeysToRefresh: []string{}}
		if ok {
			d.Effective = eff.ID
		}
		if d.Default == "" {
			if p, ok := n.withoutNode(); ok {
				d.Default = p.ID
			}
		}
		for _, dev := range awgs {
			if slices.Contains(dev.DNSStale, node.ID) {
				d.KeysToRefresh = append(d.KeysToRefresh, dev.ID)
			}
		}
		node.DNS = d
		for _, id := range opts {
			add(id)
		}
		add(d.Effective)
		add(d.Default)
	}
	v.DNSLink = n.link
	if len(ids) > 0 || len(n.link.Options) > 0 { // the note over the list and the choice for the link apps name them
		for _, id := range n.link.Options {
			add(id)
		}
		add(n.link.Effective)
		add(n.link.Default)
	}
	for _, id := range ids {
		if p, ok := n.cache[id]; ok {
			v.DNSPresets = append(v.DNSPresets, p)
		} else if n.user != nil && n.user.ID == id {
			v.DNSPresets = append(v.DNSPresets, *n.user)
		} else if p, err := n.preset(id); err == nil {
			v.DNSPresets = append(v.DNSPresets, p)
		}
	}
}

// ---- the person's pick ----

// PageDNSChoice is what the page's POST <link>/dns changes: the person's pick on one node, or for the link apps. Nothing here
// reaches the nodes (DNS is carried by the client); the next subscription fetch and the next fetch of a key carry it.
type PageDNSChoice struct {
	NodeID   string
	Link     bool   // the pick for the link apps, one for all servers (NodeID is "")
	PresetID string // "" = back to the default: the node's, or what the link apps get without a pick
}

// Error codes of SetPageDNS, the messages of its FailedPrecondition/NotFound errors (the page's codes).
const (
	DNSNotFound   = "not_found"
	DNSNotAllowed = "not_allowed"
)

// SetPageDNS records the pick of a user on a node, or for the link apps. NotFound: the node is not one of the person's servers.
// FailedPrecondition "not_allowed": the node (or the offer for the link apps) does not have that preset. The audit row names
// the person, the node the owner gave names to and the preset; never the link and never an address.
func (s *Service) SetPageDNS(ctx context.Context, userID string, c PageDNSChoice) error {
	a := s.st.Access()
	u, err := a.User(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("user")
	} else if err != nil {
		return s.internal("get user", err)
	}
	if ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, u.UsedBytes, s.now()) != StatusActive {
		return failed("user_inactive") // a user without access has no servers
	}
	if c.Link {
		return s.setLinkDNS(ctx, u, c.PresetID)
	}
	gs, err := a.UserGroups(ctx, u)
	if err != nil {
		return s.internal("get group", err)
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return s.internal("inbounds", err)
	}
	var node *store.AccessNode
	for _, f := range full {
		if f.Node.ID == c.NodeID && s.usable(f, gs, u) {
			node = &f.Node
			break
		}
	}
	if node == nil {
		return notFound("server")
	}
	if c.PresetID != "" {
		offered := false
		offers, err := s.st.DNS().NodeOptions(ctx)
		if err != nil {
			return s.internal("node options", err)
		}
		for _, o := range offers[c.NodeID] {
			offered = offered || o.PresetID == c.PresetID
		}
		if !offered {
			return failed(DNSNotAllowed)
		}
	}
	err = s.st.DNS().SetUserNodeChoice(ctx, u.ID, c.NodeID, c.PresetID, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return failed(DNSNotAllowed) // the preset was deleted between the check and the write
	case err != nil:
		return s.internal("set dns choice", err)
	}
	params := map[string]any{"user": u.Name, "node": node.Name, "preset": c.PresetID}
	if row, err := s.st.DNS().Get(ctx, c.PresetID); err == nil {
		params["preset_name"] = row.Name
	}
	s.auditNoAddress(ctx, "user:"+u.ID, "page_dns_choice", params)
	return nil
}

// setLinkDNS records the pick of an active user for their link apps: one of the presets the owner offers for them, or "" for
// none. Audit: page_link_dns_choice, the person's name and the preset.
func (s *Service) setLinkDNS(ctx context.Context, u store.AccessUser, presetID string) error {
	d := s.st.DNS()
	if presetID != "" {
		offers, err := d.LinkOptions(ctx)
		if err != nil {
			return s.internal("link dns options", err)
		}
		if !slices.ContainsFunc(offers, func(o store.LinkDNSOption) bool { return o.PresetID == presetID }) {
			return failed(DNSNotAllowed)
		}
	}
	switch err := d.SetUserLinkChoice(ctx, u.ID, presetID, s.now()); {
	case errors.Is(err, store.ErrNotFound):
		return failed(DNSNotAllowed) // the preset was deleted between the check and the write
	case err != nil:
		return s.internal("set link dns choice", err)
	}
	params := map[string]any{"user": u.Name, "preset": presetID}
	if row, err := d.Get(ctx, presetID); err == nil {
		params["preset_name"] = row.Name
	}
	s.auditNoAddress(ctx, "user:"+u.ID, "page_link_dns_choice", params)
	return nil
}

// auditNoAddress writes an audit row of the public page without the client address (the page's rows never carry one).
func (s *Service) auditNoAddress(ctx context.Context, by, action string, params map[string]any) {
	b, _ := json.Marshal(params)
	e := store.AuditEntry{Actor: by, Action: action, Params: string(b), Result: "ok"}
	if err := s.st.Audit(ctx, s.now(), e); err != nil {
		s.log.Error("access: audit write failed", "action", action, "err", err)
	}
}
