package bsbord

import (
	"testing"

	"github.com/mistgate/mistgate/internal/panel/health"
)

// A private address is not sent to the service; the other nodes are.
func TestMakeCallsSkipsAPrivateAddress(t *testing.T) {
	calls, skipped, _, err := makeCalls([]health.CountryTarget{
		{Key: "de1", IP: "203.0.113.10", Ports: []uint16{443}}, {Key: "nl1", IP: "10.0.0.5", Ports: []uint16{443}},
	}, []string{"u1"})
	if err != nil || len(calls) != 1 || len(calls[0].Targets) != 1 || calls[0].Targets[0].Target != "203.0.113.10:443" {
		t.Fatalf("calls = %+v err %v", calls, err)
	}
	if len(skipped) != 1 || skipped[0] != "nl1:target_refused" {
		t.Errorf("skipped = %v", skipped)
	}
}
