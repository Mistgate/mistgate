//go:build !js

package access

import "github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"

// dnsTunnelState is what the DNS tunnel's records check needs beside the rest of the service: the resolver the lookups go
// through. nil means the public one (dnstunnel.PublicResolver); a test puts a fake in.
type dnsTunnelState struct{ resolver dnstunnel.Resolver }

func (st *dnsTunnelState) lookupResolver() dnstunnel.Resolver {
	if st.resolver == nil {
		return dnstunnel.PublicResolver()
	}
	return st.resolver
}
