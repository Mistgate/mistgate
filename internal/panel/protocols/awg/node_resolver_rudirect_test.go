package awg

import (
	"slices"
	"testing"

	"github.com/mistgate/mistgate/internal/dnsdefaults"
)

// The node's resolver is among the addresses a "Russian services direct" key sends through the tunnel, so such a key keeps it.
func TestInsideRUDirectKeepsTheNodeResolver(t *testing.T) {
	for _, addr := range []string{dnsdefaults.NodeResolver, dnsdefaults.NodeResolverBlock} {
		if got := insideRUDirect([]string{addr}); !slices.Equal(got, []string{addr}) {
			t.Errorf("%s: %v", addr, got)
		}
	}
}
