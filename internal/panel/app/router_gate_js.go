//go:build js

package app

import (
	nodeprovision "github.com/mistgate/mistgate/internal/panel/provision"
	"github.com/mistgate/mistgate/internal/panel/routergate"
)

// routerGateEdition: a Worker has no system resolver, so both lookups go over DNS-over-HTTPS.
func (k *core) routerGateEdition(a *routergate.Admin) {
	a.Lookup, a.LookupCAA = nodeprovision.DoHLookup(nil), nodeprovision.DoHCAA(nil)
}
