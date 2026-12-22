package mist

import (
	"runtime/debug"
	"time"

	"golang.org/x/mod/module"

	"github.com/mistgate/mistgate/internal/enginever"
)

// libraryVersion is "Mist v1.0.0-rc.1 build 2026-12-22". The agent is often built from a commit between two releases of the
// library, and then the day of that commit tells one node's Mist from another's. internal/enginever reads the line on the panel.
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
	line := "Mist " + enginever.Mist
	if at, err := module.PseudoVersionTime(moduleVersion); err == nil {
		line += " build " + at.UTC().Format(time.DateOnly)
	}
	return line
}
