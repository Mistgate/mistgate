package mist

import (
	"strings"
	"testing"

	mistlib "github.com/mistgate/mist"

	"github.com/mistgate/mistgate/internal/enginever"
)

// The number is the library's own, and the panel can read the line the node makes of it.
func TestVersionLineIsReadByThePanel(t *testing.T) {
	number := strings.TrimPrefix(mistlib.Version, "v")
	for module, want := range map[string]enginever.Version{
		"v1.0.1-0.20261222084440-e13c6c9dcd2f": {Version: number, Build: "2026-12-22"},
		"v1.0.0":                               {Version: number}, // a release needs no date
		"":                                     {Version: number}, // a build without module data
	} {
		if got := enginever.Parse(Protocol, versionLine(module)); got != want {
			t.Errorf("%q: %q is read as %+v, want %+v (enginever.Mist must be the library's Version)", module, versionLine(module), got, want)
		}
	}
}
