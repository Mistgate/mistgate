package statehash

import (
	"testing"

	"github.com/mistgate/mistgate/internal/plugin"
)

// A forward to an IPv6 exit hashes otherwise than the same forward on IPv4, so an agent that holds the other family is sent
// the state again; an IPv4 forward (to_family "" or "4") keeps the line it always had.
func TestRelayLineCarriesTheFamily(t *testing.T) {
	v4 := plugin.RelayForward{ID: "rly_a", Network: "udp", Port: 8443, ToHost: "203.0.113.7", ToPort: 443}
	const golden = "relay\x1frly_a\x1fudp\x1f8443\x1f203.0.113.7\x1f443"
	if got := Relay(v4); got != golden {
		t.Fatalf("IPv4 line = %q", got)
	}
	four := v4
	four.ToFamily = "4"
	if got := Relay(four); got != golden {
		t.Fatalf(`to_family "4" changed the line: %q`, got)
	}
	v6 := v4
	v6.ToFamily = "6"
	if got, want := Relay(v6), golden+"\x1f6"; got != want {
		t.Fatalf("IPv6 line = %q, want %q", got, want)
	}
}
