//go:build !js

package app

import (
	"context"
	"net"
	"net/netip"

	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/subhost"
)

// routerGateEdition gives the gate the system's resolver and, on a VPS, the roles of the subscription hosts.
func (k *core) routerGateEdition(a *routergate.Admin) {
	a.Lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	a.LookupCAA = subhost.LookupCAARecords
	if s, ok := k.sub.(*subhost.Service); ok {
		a.HostRole = s.RoleOf
	}
}
