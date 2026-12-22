package mist

import (
	"testing"

	"github.com/mistgate/mistgate/internal/enginever"
)

// The panel must be able to read what the node says of its Mist.
func TestVersionLineIsReadByThePanel(t *testing.T) {
	for module, want := range map[string]enginever.Version{
		"v0.0.0-20261222084440-e13c6c9dcd2f": {Version: "v1", Build: "2026-12-22"},
		"":                                   {Version: "v1"}, // a build without module data
		"v1.2.0":                             {Version: "v1"},
	} {
		if got := enginever.Parse(Protocol, versionLine(module)); got != want {
			t.Errorf("%q: %q is read as %+v, want %+v", module, versionLine(module), got, want)
		}
	}
}
