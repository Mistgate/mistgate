package routergate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Admin is what the service of the gate and its sign-ins needs of the panel (routergaterpc.Handler). It is here, without a
// generated message of that service in it, so that the Workers that do not serve it never link them (app.Config.RouterGateAPI).
type Admin struct {
	Store  *store.Store
	Keys   *Keys
	StepUp func(context.Context) error // nil denies every change
	// PanelNames are the addresses and URLs of the panel and of its subscriptions.
	PanelNames func() []string
	// OwnHosts are the names in use by the panel, its nodes, their services, the mirrors and the gate itself.
	OwnHosts func(context.Context) ([]string, error)
	// Specs are the enabled inbounds of a node, and Live what the nodes are doing now.
	Specs func(ctx context.Context, nodeID string) ([]plugin.InboundSpec, error)
	Live  func(context.Context) ([]store.NodeLiveRow, error)
	// HostRole is the subscription host role of a node; nil: this edition has no hosts.
	HostRole func(nodeID string) (plugin.SubHostRole, bool)
	// Lookup resolves a name to its addresses; an error when it cannot or there is none.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// LookupCAA returns the issue and issuewild values of the CAA records at exactly name; found = there is a record of any kind.
	LookupCAA func(ctx context.Context, name string) (issue, issuewild []string, found bool, err error)
	// Changed tells the nodes.
	Changed func()
	Now     func() time.Time
	Log     *slog.Logger
}

// NormDomain is the domain as the certificates and the ClientHello have it; false when it cannot be the gate's: a router's name
// is 16 characters and a dot longer.
func NormDomain(domain string) (string, bool) {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	return domain, plugin.ValidSubMirrorName(domain) && len(domain) <= 253-nameLen-1
}

// hostOf is the host of a host, a host:port or a URL.
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Hostname()
	}
	if h, _, err := net.SplitHostPort(raw); err == nil {
		return h
	}
	return raw
}

// TakenBy is the name of the panel, of a subscription host or of a mirror that domain is, is under or holds, or the name of a node
// or of its service that domain is or holds: the DNS of the domain leads every name under it to the gate, and its CAA records keep
// everybody but the routers from getting a certificate there. "" when none.
func (a Admin) TakenBy(ctx context.Context, domain string) (string, error) {
	var names []string
	for _, raw := range a.PanelNames() {
		names = append(names, hostOf(raw))
	}
	nodes, err := a.Store.Nodes(ctx, false)
	if err != nil {
		return "", err
	}
	for _, n := range nodes {
		names = append(names, n.SubMirrorName)
		if a.HostRole != nil {
			if role, ok := a.HostRole(n.ID); ok {
				names = append(append(names, role.Names...), role.SiteName)
			}
		}
	}
	for _, name := range names {
		if plugin.NamesOverlap(domain, name) {
			return strings.ToLower(strings.TrimSuffix(name, ".")), nil
		}
	}
	own, err := a.OwnHosts(ctx)
	if err != nil {
		return "", err
	}
	g, err := a.Store.RouterGate(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	for _, name := range own {
		if plugin.NameUnder(name, domain) && (g.Domain == "" || name != GateName(g.Domain)) { // the gate's own name moves with it
			return name, nil
		}
	}
	return "", nil
}

// Unfit says why n cannot be the gate of domain, "" when it can.
func (a Admin) Unfit(ctx context.Context, n store.NodeRow, domain string) (string, error) {
	switch {
	case n.State == "retired":
		return "retired", nil
	case !store.CapabilityPresent(n.AgentCaps, agentcap.RouterGate):
		return "agent_too_old", nil
	}
	why, err := a.Store.RelayOn443(ctx, n)
	if err != nil || why != "" {
		return why, err
	}
	specs, err := a.Specs(ctx, n.ID)
	if err != nil {
		return "", err
	}
	var others []plugin.TCPExtraRoute
	if a.HostRole != nil {
		if role, ok := a.HostRole(n.ID); ok {
			others, _ = plugin.SubHostRoutes(role, specs)
		}
	}
	if n.SubMirrorName != "" {
		mirror, _ := plugin.SubMirrorRoutesOn(plugin.SubHostPort, n.SubMirrorName, specs, others)
		others = append(others, mirror...)
	}
	_, _, why = plugin.RouterGateRoutesOn(plugin.SubHostPort, GateName(domain), nil, specs, others)
	return why, nil
}

// Addresses are the addresses of n a router dials: the node's own (resolved when it is a name) and its IPv6 entry.
func (a Admin) Addresses(ctx context.Context, n store.NodeRow) []netip.Addr {
	var out []netip.Addr
	add := func(addr netip.Addr) {
		if addr = addr.Unmap(); !slices.Contains(out, addr) {
			out = append(out, addr)
		}
	}
	if ip, err := netip.ParseAddr(strings.Trim(n.Address, "[]")); err == nil {
		add(ip)
	} else if found, err := a.Lookup(ctx, n.Address); err == nil {
		for _, ip := range found {
			add(ip)
		}
	}
	if ip, err := netip.ParseAddr(n.IPv6Entry); err == nil {
		add(ip)
	}
	return out
}

// anyName is a name under domain nobody made records for: what the wildcard answers.
func anyName(domain string) string {
	var random [6]byte
	rand.Read(random[:]) // never fails on supported platforms
	return "mg-" + hex.EncodeToString(random[:]) + "." + domain
}

// CheckDNS says whether gate.<domain> and any other name under the domain lead to n: at least one A record, every A record
// one of the node's, and AAAA records the node's IPv6 (none when it has none). A lookup that fails does not match.
func (a Admin) CheckDNS(ctx context.Context, n store.NodeRow, domain string) (matches bool, found, expected []string, err error) {
	facts, err := a.Store.NodeFacts(ctx, n.ID)
	if err != nil {
		return false, nil, nil, err
	}
	want := a.Addresses(ctx, n)
	for _, c := range n.IPv6().Checks {
		if ip, err := netip.ParseAddr(c.Addr); err == nil && !slices.Contains(want, ip.Unmap()) {
			want = append(want, ip.Unmap())
		}
	}
	if !facts.HasIPv6 {
		want = slices.DeleteFunc(want, netip.Addr.Is6)
	}
	for _, ip := range want {
		expected = append(expected, ip.String())
	}
	matches = true
	for _, name := range []string{GateName(domain), anyName(domain)} {
		got, err := a.Lookup(ctx, name)
		ok, any4 := err == nil, false
		for _, ip := range got {
			ip = ip.Unmap()
			any4 = any4 || ip.Is4()
			ok = ok && slices.Contains(want, ip)
			if !slices.Contains(found, ip.String()) {
				found = append(found, ip.String())
			}
		}
		matches = matches && ok && any4
	}
	return matches, found, expected, nil
}

const (
	caaIssuer = "letsencrypt.org"
	caaMethod = "tls-alpn-01"

	// What the DNS says of the CAA record of a router.
	CAAPresent = "present"
	CAAAbsent  = "absent"
	CAAUnknown = "unknown"
)

// CAARecord is the line that lets the router with the ACME account get its certificate under domain.
func CAARecord(domain, account string) string {
	return domain + `. CAA 0 issue "` + caaIssuer + "; validationmethods=" + caaMethod + "; accounturi=" + account + `"`
}

// caaAccount is the account of an issue value that is exactly one of the panel's lines, "" for any other.
func caaAccount(value string) string {
	issuer, params, _ := strings.Cut(value, ";")
	if !strings.EqualFold(strings.Trim(issuer, " \t"), caaIssuer) {
		return ""
	}
	var account, method string
	for param := range strings.SplitSeq(params, ";") {
		name, v, ok := strings.Cut(param, "=")
		name, v = strings.Trim(name, " \t"), strings.Trim(v, " \t")
		switch {
		case ok && name == "accounturi" && account == "":
			account = v
		case ok && name == "validationmethods" && method == "":
			method = v
		default:
			return ""
		}
	}
	if method != caaMethod {
		return ""
	}
	return account
}

func caaIssuerOf(value string) string {
	issuer, _, _ := strings.Cut(value, ";")
	return strings.ToLower(strings.Trim(issuer, " \t"))
}

// CAA is what one look at the records of a domain found.
type CAA struct {
	issue, issuewild []string
	err              error
}

// ReadCAA looks up the records an authority goes by for a router's name under domain: those of the name itself (a wildcard, or the
// alias it leads to, may have some), else those of the domain; never above it. A name whose records say nothing of issuing is open
// to anybody, whatever the domain says. A made-up name stands for the router's, which nobody has to learn before the record is there.
func (a Admin) ReadCAA(ctx context.Context, domain string) CAA {
	var c CAA
	if c.issue, c.issuewild, _, c.err = a.LookupCAA(ctx, domain); c.err != nil {
		return c
	}
	issue, _, found, err := a.LookupCAA(ctx, anyName(domain))
	if c.err = err; found {
		c.issue = issue
	}
	return c
}

// maxExtra and maxExtraLen bound what is shown of records that others may have written.
const (
	maxExtra    = 10
	maxExtraLen = 300
)

// State says whether the router with account has its record: present, absent, or unknown when the DNS did not answer.
func (c CAA) State(account string) string {
	switch {
	case c.err != nil:
		return CAAUnknown
	case account != "" && slices.ContainsFunc(c.issue, func(v string) bool { return caaAccount(v) == account }):
		return CAAPresent
	}
	return CAAAbsent
}

// Extra returns the records that let somebody other than the routers of accounts get a certificate, each as `issue "<value>"`: the
// line of a router that is gone, another authority, a line without an account. While there is one, the records protect nobody.
func (c CAA) Extra(accounts []store.RouterAccount) []string {
	ours := map[string]bool{}
	for _, a := range accounts {
		ours[a.Account] = true
	}
	var out []string
	add := func(tag, value string) {
		if len(out) < maxExtra {
			if len(value) > maxExtraLen {
				value = strings.ToValidUTF8(value[:maxExtraLen], "") + "…"
			}
			out = append(out, tag+` "`+value+`"`)
		}
	}
	for _, v := range c.issue {
		if caaIssuerOf(v) != "" && !ours[caaAccount(v)] { // ";" lets nobody
			add("issue", v)
		}
	}
	for _, v := range c.issuewild {
		if issuer := caaIssuerOf(v); issuer != "" && issuer != caaIssuer {
			add("issuewild", v)
		}
	}
	return out
}
