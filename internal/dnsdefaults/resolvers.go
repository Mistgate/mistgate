// Package dnsdefaults defines the country-specific resolvers the doctor checks and offers
// for the server's own resolver when the node has none configured. Russian nodes use
// Yandex DNS, mainland Chinese nodes use AliDNS and DNSPod, and other nodes use
// Cloudflare and Google. An empty node list itself means the server's own resolver; the
// panel never substitutes these.
package dnsdefaults

import "strings"

// NodeResolver is the in-process resolver address for userspace engines.
const NodeResolver = "192.0.2.53"

// NodeResolverBlock is the same resolver with ad blocking.
const NodeResolverBlock = "192.0.2.54"

// NodeResolverPort is the tunnel resolver socket port, the one without blocking of the first pair.
const NodeResolverPort = 15353

// NodeResolverBlockPort is the one with ad blocking.
const NodeResolverBlockPort = 15354

// NodeResolverPortPairs are where the node resolver listens on a tunnel address, without and with ad blocking. The agent
// takes the first pair that is free on the node and holds it. A fixed list, not a free port of the moment: the rules of nft
// and UFW would move at every restart.
var NodeResolverPortPairs = [4][2]uint16{{NodeResolverPort, NodeResolverBlockPort}, {16353, 16354}, {17353, 17354}, {18353, 18354}}

var (
	russian = []string{"77.88.8.8", "77.88.8.1"}
	china   = []string{"223.5.5.5", "119.29.29.29"}
	global  = []string{"1.1.1.1", "8.8.8.8"}
)

// ForCountry returns the recommended DNS resolvers for a node. Russian nodes use
// Yandex so Russian services such as gosuslugi.ru resolve reliably; mainland Chinese
// nodes use AliDNS and DNSPod so Chinese services resolve reliably. Other nodes use
// Cloudflare and Google. The returned slice belongs to the caller.
func ForCountry(country string) []string {
	switch {
	case strings.EqualFold(country, "RU"):
		return append([]string(nil), russian...)
	case strings.EqualFold(country, "CN"):
		return append([]string(nil), china...)
	default:
		return append([]string(nil), global...)
	}
}
