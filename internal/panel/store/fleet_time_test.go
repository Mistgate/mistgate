package store

import "testing"

// A row written before the node's reports were bounded must not come out as a time nothing can format.
func TestFleetTimeLeavesOutWhatIsNoTime(t *testing.T) {
	if !fleetTime(9_000_000_000_000_000).IsZero() || !fleetTime(0).IsZero() || fleetTime(1_800_000_000).Unix() != 1_800_000_000 {
		t.Fatal("fleetTime")
	}
}
