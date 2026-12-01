//go:build linux

package hostctl

import (
	"errors"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// FlushUDPConntrack deletes the connection tracking entries of UDP flows to these local ports, in both families. A relay port
// that moves between the kernel's DNAT and a socket of the agent (or to another exit) keeps its old entries otherwise: each
// datagram of a flow renews its entry, so a client with a keepalive would stay on the old way until it reconnects by itself.
func (h *linuxHost) FlushUDPConntrack(ports []uint16) error {
	if len(ports) == 0 {
		return nil
	}
	filters := make([]netlink.CustomConntrackFilter, 0, len(ports))
	for _, p := range ports {
		f := &netlink.ConntrackFilter{}
		if err := f.AddProtocol(unix.IPPROTO_UDP); err != nil {
			return err
		}
		if err := f.AddPort(netlink.ConntrackOrigDstPort, p); err != nil {
			return err
		}
		filters = append(filters, f)
	}
	var errs []error
	for _, family := range []netlink.InetFamily{netlink.FAMILY_V4, netlink.FAMILY_V6} {
		if _, err := netlink.ConntrackDeleteFilters(netlink.ConntrackTable, family, filters...); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
