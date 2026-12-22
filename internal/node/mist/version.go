package mist

import (
	"runtime/debug"
	"time"

	"golang.org/x/mod/module"

	"github.com/mistgate/mistgate/internal/enginever"
)

// libraryVersion is "Mist v1 build 2026-12-22". The library has no releases yet, so the day of the commit the agent is built
// from tells one node's Mist from another's. internal/enginever reads the line back on the panel.
func libraryVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if d.Path == "github.com/mistgate/mist" {
				if d.Replace != nil {
					d = d.Replace
				}
				return versionLine(d.Version)
			}
		}
	}
	return versionLine("")
}

func versionLine(moduleVersion string) string {
	if at, err := module.PseudoVersionTime(moduleVersion); err == nil {
		return "Mist " + enginever.Mist + " build " + at.UTC().Format(time.DateOnly)
	}
	return "Mist " + enginever.Mist
}
