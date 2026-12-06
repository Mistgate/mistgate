package protocols

import "github.com/mistgate/mistgate/internal/plugin"

// IPv6Unsupported says why a server has no IPv6 twin, "" when it has: a CDN host or a certificate for the node's IPv4 address
// cannot be used when people connect directly to the node's IPv6 address. The same two reasons keep a relay entry from passing
// the server on: people reach a CDN server through the CDN, and a certificate on the exit's IP address would not fit the entry's.
// A Telegram Web Proxy is reached by its own name, which the link carries in place of an address: a twin at another address would
// be a copy of the same link, so it has neither an IPv6 twin nor a relay.
// The DNS tunnel has neither twin: its path is the resolvers of the person's network to the zone's name server, which is the
// node's IPv4 address (no AAAA record is published), and a relay entry would pass on a port that is not the tunnel's.
func IPv6Unsupported(spec plugin.InboundSpec) string {
	switch {
	case spec.Protocol == DNSTunnelID:
		return DNSTunnelID
	case spec.TLS.Mode == plugin.TLSAcmeIP:
		return "acme_ip"
	case plugin.ServerCDN(spec):
		return "cdn"
	case plugin.MTProtoWeb(spec):
		return "webproxy"
	}
	return ""
}
