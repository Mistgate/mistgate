package engine

import "testing"

// The session of a dropped credential counts its last bytes and ends in the middle of a Collect. The next one still gets them.
func TestDrainRetiredKeepsTheLastBytes(t *testing.T) {
	counted, open, asked := 0, true, false
	between := func() { // runs after whichever of the two came first
		if !asked {
			asked = true
			counted += 300
			open = false
		}
	}
	got := 0
	collect := func(retired []string) []string {
		return DrainRetired(retired,
			func(string) bool { v := open; between(); return v },
			func(string) { got, counted = got+counted, 0; between() })
	}
	retired := collect([]string{"crd_1"})
	retired = collect(retired)
	if got != 300 || len(retired) != 0 {
		t.Fatalf("got %d bytes of 300, %d kept", got, len(retired))
	}
}

// The list given is read by others without a lock (mtproto), so it stays as it was.
func TestDrainRetiredLeavesTheListAlone(t *testing.T) {
	given := []string{"gone", "open"}
	kept := DrainRetired(given, func(id string) bool { return id == "open" }, func(string) {})
	if len(kept) != 1 || kept[0] != "open" || given[0] != "gone" || given[1] != "open" {
		t.Fatalf("kept %v of %v", kept, given)
	}
}
