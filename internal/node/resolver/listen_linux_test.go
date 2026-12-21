//go:build linux

package resolver

import (
	"net/netip"
	"testing"
)

func TestListenFreebind(t *testing.T) {
	listenTestPort(t)
	r := testResolver()
	if err := r.Listen([]netip.Addr{netip.MustParseAddr("198.51.100.77")}); err != nil {
		t.Fatal(err)
	}
	r.Listen(nil)
}
