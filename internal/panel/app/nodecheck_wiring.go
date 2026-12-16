//go:build !js

package app

import (
	"net/http"
	"net/netip"

	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/nodecheck"
)

// addNodeCheckWiring builds the node checks' service: its RPC handler, its scheduler (run with the health loop) and its alerts.
// The ASN data it votes with is the panel's own table (the one the update service keeps), read at every use.
func (k *core) addNodeCheckWiring(hl *health.Service) {
	svc := nodecheck.New(k.st, k.fl, k.log, k.c.Clock)
	svc.SetIPRegion(nodecheck.IPRegionConfig{
		DataDir: k.c.DataDir,
		ASN: func(addr netip.Addr) (uint32, string, string) {
			table := k.upd.NetworksTable()
			if table == nil {
				return 0, "", ""
			}
			asn := table.Lookup(addr)
			if asn == 0 {
				return 0, "", ""
			}
			country, name, _ := table.Name(asn)
			return asn, country, name
		},
	})
	k.ncHandler = func() (string, http.Handler) { return svc.Handler() }
	k.ncRun = svc.Run
	k.ncReach = svc
	hl.AddConditionSource(svc.Conditions)
}
