package subs

import (
	"slices"
	"strings"
	"unicode/utf8"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
)

// The servers of the page and the DNS of each of them (the user page's "Servers" and "DNS for each server"). Everything
// here is data about the person's own servers: node names and endpoints appear only with the owner's permission; no rate.

// pageNode is one server (one node) of the person. label is the country and the place, the name the page and the keys
// give a server. The node name and host are optional, as are app names containing {node}, controlled by the owner.
type pageNode struct {
	ID          string     `json:"id"`
	NodeName    string     `json:"node_name,omitempty"`
	Host        string     `json:"host,omitempty"`
	CountryCode string     `json:"country_code"`
	Place       string     `json:"place"`
	Label       string     `json:"label"`
	AppNames    []string   `json:"app_names"`
	Connections []pageConn `json:"connections"`
	// Online: the node's agent answers (a live session or a fresh sample); the page says "not responding" otherwise.
	Online bool `json:"online"`
	// Load is "low" | "medium" | "high", null when the node has no capacity set or no fresh sample. Never a percentage.
	Load *string      `json:"load"`
	DNS  *pageNodeDNS `json:"dns"` // null: the owner offers no choice of DNS on this server
	// Checks is what opens on this server, from the node checks; null when nothing fresh is known (page_checks.go).
	Checks *pageChecks `json:"checks"`
}

// pageConn is one way to use a server: by the link (app_name is how the apps list it) or by a key (profile_id).
type pageConn struct {
	Way       string `json:"way"`  // "link" | "key"
	Exit      string `json:"exit"` // "direct" | "warp"
	AppName   string `json:"app_name,omitempty"`
	ProfileID string `json:"profile_id,omitempty"`
	// Host: a key's own address, which may differ from the server's (a CDN link beside a key through a relay). As pageNode.Host.
	Host string `json:"host,omitempty"`
	// MihomoOnly: a link that only the Mihomo apps (kl!ck, Clash Verge, FlClash) can use; Happ and the other link-list apps do not get it.
	MihomoOnly bool `json:"mihomo_only,omitempty"`
	// Relay: a twin of the server through a relay of an entry node, whose country code Via is ("" if it has none).
	Relay bool   `json:"relay,omitempty"`
	Via   string `json:"via,omitempty"`
	// IPv6: the server at the node's IPv6 entry, listed in the apps as "<name> · IPv6".
	IPv6 bool `json:"ipv6,omitempty"`
}

// pageNodeDNS is the DNS of one server: what the person picked ("" = nothing), what applies, what the owner offers (in
// the owner's order), and the AmneziaWG devices whose key on this server still holds an older DNS.
type pageNodeDNS struct {
	Choice        string   `json:"choice"`
	Effective     string   `json:"effective"`
	Options       []string `json:"options"`
	Default       string   `json:"default"` // what applies without a pick (the page names the "default" option by it)
	KeysToRefresh []string `json:"keys_to_refresh"`
}

// pageDNS is the page's DNS settings: whether a person may pick (the owner's switch), where the pick is posted, how often
// the apps refresh and what the apps that take the link have.
type pageDNS struct {
	Enabled      bool        `json:"enabled"`
	Endpoint     string      `json:"endpoint"` // <link>/dns; "" in the owner's preview, when the choice is off and for a user without access
	RefreshHours int         `json:"refresh_hours"`
	Link         pageDNSLink `json:"link"`
}

// pageDNSLink: the apps that take the link (Happ, the Mihomo apps, Xray JSON, sing-box) have one resolver for the whole
// subscription, so a pick per server does not reach them: per_server is false and effective is the preset they all use. The
// person may pick it from options (POST <link>/dns {"link": true}): choice is their pick ("" = none), default what applies
// without one. No options: the owner offers no choice for them.
type pageDNSLink struct {
	PerServer bool     `json:"per_server"`
	Effective string   `json:"effective"`
	Choice    string   `json:"choice"`
	Default   string   `json:"default"`
	Options   []string `json:"options"`
}

// pageDNSPreset is a preset the page names, in the language of the browser (name, description). Names and descriptions hold
// the stock texts of a built-in preset in ru, en and zh, so the page shows its own language when the visitor switched it; they
// are absent for a text that is the same in every language (an owner's own preset, a renamed one).
type pageDNSPreset struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Category     string            `json:"category"` // "regional" | "regular" | "no_ads" | "family" | "security" | "" (the owner's own)
	Names        map[string]string `json:"names,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
}

// pageServers builds servers[] and, from it, the old server_loads. Only an active user has servers (Nodes is empty
// otherwise).
func pageServers(v access.SubView, set *adminv1.SubscriptionSettings, lang string) []pageNode {
	out := []pageNode{}
	if len(v.Nodes) == 0 {
		return out
	}
	// Apply the subscription template, suppressing node names and their fallback unless the owner permits them.
	var appNames []string
	showNames := subsettings.ShowNodeNames(set)
	if tmpl := set.GetServerNameTemplate(); (showNames || !strings.Contains(tmpl, "{node}")) && len(v.Servers) > 0 {
		safe := slices.Clone(v.Servers)
		if !showNames {
			for i := range safe {
				safe[i].Node = ""
			}
		}
		appNames = remarks(safe, tmpl, lang)
	}
	labels := serverLabels(v, lang)
	for _, n := range v.Nodes {
		p := pageNode{
			ID: n.ID, CountryCode: strings.ToUpper(strings.TrimSpace(n.CountryCode)), Place: place(n.Location),
			Label: labels[n.ID], AppNames: []string{}, Connections: []pageConn{}, Online: n.Online,
		}
		if showNames {
			p.NodeName, p.Host = n.Name, n.PageHost
		}
		if n.LoadPercent != nil {
			l := loadLevel(*n.LoadPercent)
			p.Load = &l
		}
		for _, c := range n.Conns {
			pc := pageConn{Way: c.Way, Exit: c.Exit, ProfileID: c.ProfileID, MihomoOnly: c.MihomoOnly, Relay: c.Relay, Via: c.Via, IPv6: c.IPv6}
			if showNames {
				pc.Host = c.Host
			}
			if c.Way == "link" && !c.MihomoOnly && c.Server < len(appNames) {
				pc.AppName = appNames[c.Server]
				p.AppNames = append(p.AppNames, pc.AppName)
			}
			p.Connections = append(p.Connections, pc)
		}
		if d := n.DNS; d != nil {
			p.DNS = &pageNodeDNS{Choice: d.Choice, Effective: d.Effective, Options: d.Options, Default: d.Default, KeysToRefresh: nonNil(d.KeysToRefresh)}
		}
		out = append(out, p)
	}
	return out
}

// serverLabels names the person's servers for the page, one label per node id (access.ServerLabeler: the country and the place,
// a number where a name repeats, never the panel's node name). The nodes of the server list come first, in order, then the
// nodes only a Telegram link uses, so a node has the same name in both.
func serverLabels(v access.SubView, lang string) map[string]string {
	label := access.ServerLabeler(lang)
	out := make(map[string]string, len(v.Nodes))
	for _, n := range v.Nodes {
		out[n.ID] = label(n.CountryCode, n.Location)
	}
	for _, t := range v.Telegram {
		if _, named := out[t.NodeID]; !named {
			out[t.NodeID] = label(t.CountryCode, t.Location)
		}
	}
	for _, t := range v.TrustTunnel {
		if _, named := out[t.NodeID]; !named {
			out[t.NodeID] = label(t.CountryCode, t.Location)
		}
	}
	return out
}

// pageTelegramOf is the Telegram block of the page: the links of the person's key, each named by its server and, for the
// node's IPv6 entry and a relay's twin, by the same mark the apps show ("· IPv6", "· via RU"). Nothing of the node's or the
// profile's own name is in it.
func pageTelegramOf(v access.SubView, lang string, showNames bool) *pageTelegram {
	tg := &pageTelegram{Links: []pageTelegramLink{}}
	labels := serverLabels(v, lang)
	for _, srv := range v.Telegram {
		if srv.URI == "" {
			continue
		}
		l := pageTelegramLink{
			Label: labels[srv.NodeID] + markText(srv.Mark, lang), NodeID: srv.NodeID, CountryCode: strings.ToUpper(strings.TrimSpace(srv.CountryCode)),
			Place: place(srv.Location), IPv6: srv.Mark == access.MarkIPv6, URL: srv.URI, QR: pageQROf(srv.URI),
		}
		if cc, ok := strings.CutPrefix(srv.Mark, access.MarkVia); ok {
			l.Relay, l.Via = true, cc
		}
		if showNames {
			l.NodeName, l.Host = linkNode(srv)
		}
		tg.Links = append(tg.Links, l)
	}
	return tg
}

// linkNode is the node name of a link and the address it connects to: a twin goes to another one (a relay's entry, the IPv6
// entry), and a server without a link to none.
func linkNode(srv access.SubServer) (name, host string) {
	if srv.Mark == "" && srv.URI != "" {
		host = srv.Address
	}
	return srv.Node, host
}

// place is the owner's text for the location of a node: one line, at most 100 characters, "" when there is none.
func place(s string) string {
	s = clean(s)
	if utf8.RuneCountInString(s) > 100 {
		s = string([]rune(s)[:100])
	}
	return s
}

// serverLoads is the old server_loads, derived from servers[]: one row for each server that has a load level.
func serverLoadsOf(servers []pageNode) []pageServer {
	out := []pageServer{}
	for _, s := range servers {
		if s.Load != nil {
			out = append(out, pageServer{Name: s.Label, Level: *s.Load})
		}
	}
	return out
}

// pageDNSOf is the page's DNS settings. The pick is offered (endpoint set) only when the owner switched the choice on, the
// page is not the owner's preview and the user has servers.
func pageDNSOf(v access.SubView, set *adminv1.SubscriptionSettings, link string, preview bool) pageDNS {
	hours := int(set.GetUpdateIntervalHours())
	if hours == 0 {
		hours = subsettings.DefaultUpdateHours
	}
	d := pageDNS{Enabled: subsettings.DNSChoice(set), RefreshHours: hours, Link: pageLinkDNS(v)}
	if d.Enabled && !preview && link != "" && v.Status == access.StatusActive {
		d.Endpoint = link + "/dns"
	}
	return d
}

func pageLinkDNS(v access.SubView) pageDNSLink {
	l := v.DNSLink
	return pageDNSLink{Effective: l.Effective, Choice: l.Choice, Default: l.Default, Options: nonNil(l.Options)}
}

func pageDNSPresets(v access.SubView, lang string) []pageDNSPreset {
	out := []pageDNSPreset{}
	for _, p := range v.DNSPresets {
		out = append(out, pageDNSPreset{ID: p.ID, Name: p.NameIn(lang), Description: p.DescriptionIn(lang), Category: string(dns.CategoryOf(p)),
			Names: inPageLangs(p.NameIn), Descriptions: inPageLangs(p.DescriptionIn)})
	}
	return out
}

// inPageLangs is a text in the page's languages (instance.Languages); nil when it is the same in all of them.
func inPageLangs(in func(lang string) string) map[string]string {
	out := make(map[string]string, len(instance.Languages))
	same := true
	for _, l := range instance.Languages {
		out[l] = in(l)
		same = same && out[l] == out[instance.Languages[0]]
	}
	if same {
		return nil
	}
	return out
}
