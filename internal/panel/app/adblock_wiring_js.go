//go:build js

package app

import "github.com/mistgate/mistgate/internal/panel/dns"

// The Cloudflare edition has no ad blocking: a Worker has no room to download and parse the lists. No node is told of a
// list, so none fetches one.
func (k *core) addAdblock() {}

// resolverRules leaves DnsService without blocking: the owner's rules cannot be saved here and there are no lists.
func (k *core) resolverRules(*dns.Service) {}
