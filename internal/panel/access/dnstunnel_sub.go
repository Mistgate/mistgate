package access

import (
	"encoding/json"
	"slices"
)

// maxDNSTunnelResolvers is how many resolvers the client API's answer carries (the plugin allows 24 a profile).
const maxDNSTunnelResolvers = 64

// addDNSTunnelResolvers adds the client resolvers of one DNS tunnel profile's settings to the view, keeping the order and each
// once. The plugin has validated them; this reads one field and does not depend on the plugin package, which the Cloudflare
// edition does not carry.
func (v *SubView) addDNSTunnelResolvers(settings json.RawMessage) {
	var s struct {
		ClientResolvers []string `json:"client_resolvers"`
	}
	if json.Unmarshal(settings, &s) != nil {
		return
	}
	for _, r := range s.ClientResolvers {
		if len(v.DNSTunnelResolvers) < maxDNSTunnelResolvers && !slices.Contains(v.DNSTunnelResolvers, r) {
			v.DNSTunnelResolvers = append(v.DNSTunnelResolvers, r)
		}
	}
}
