// Package enginever knows the versions of the protocol software a node runs: the ones this release is built with, and how to
// read the line a node sends about itself (agent.v1.EngineInfo.version). The panel shows them on a profile.
package enginever

import (
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// What this release is built with. A test beside each engine or here compares the number with the code that is really built, so an
// update cannot leave an old one behind: Hysteria and AmneziaWG in enginever_test.go, Xray in internal/node/vless, Mist in
// internal/node/mist.
const (
	Hysteria  = "v2.14.1"
	Xray      = "v26.11.9"
	AmneziaWG = "v3.1.20261116"
	Mist      = "v1.0.0-rc.2"
)

// Version is what may be shown of an engine. Zero: the software has no number of its own (TrustTunnel and MTProto are part of
// the node and go by the node's version), or the node has not said one that can be read.
type Version struct {
	Version string // "2.14.1"
	Build   string // the date of the Mist library between two releases "2026-12-22", the upstream commit our MasterDnsVPN is based on "b996849"
	Kernel  bool   // AmneziaWG through the kernel module, whose number says nothing: it is the same on every 3.1 build
}

var (
	number = regexp.MustCompile(`^v([0-9]{1,8}(?:\.[0-9]{1,8}){2}(?:-rc\.[0-9]{1,3})?)$`)
	dnsvpn = regexp.MustCompile(`^MasterDnsVPN ([0-9a-f]{7,40}) \+ mistgate$`)
	kernel = regexp.MustCompile(`^amneziawg kernel module, genl v[0-9]{1,3}, maxattr [0-9]{1,4}$`)
)

// The first words of the engines whose line is "<name> v<number>".
var numbered = map[string]string{
	"hysteria2": "hysteria core ",
	"vless":     "xray-core ",
	"awg":       "amneziawg-go ",
	"mist":      "Mist ",
	"resolver":  "mistgate-dns ",
}

// Parse reads a node's line about one engine. The line comes from the node, so only text that has the known form to its last
// character is taken; anything else is the zero Version. "Mist v1 (experimental)" of agents up to v0.2.4-dev.2 names the wire
// protocol, not a version.
func Parse(protocol, line string) Version {
	var build string
	switch {
	case protocol == "awg" && kernel.MatchString(line):
		return Version{Kernel: true}
	case protocol == "dnstunnel":
		if m := dnsvpn.FindStringSubmatch(line); m != nil {
			return Version{Build: m[1]}
		}
		return Version{}
	case protocol == "mist":
		if head, day, ok := strings.Cut(line, " build "); ok {
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return Version{}
			}
			line, build = head, day
		}
	}
	name, ok := numbered[protocol]
	rest, found := strings.CutPrefix(line, name)
	if m := number.FindStringSubmatch(rest); ok && found && m != nil {
		return Version{Version: m[1], Build: build}
	}
	return Version{}
}

// Shipped is what this release puts on a node. AmneziaWG has none: 3.1 or 2.0 is a setting of its profile.
func Shipped(protocol string) Version {
	switch protocol {
	case "hysteria2":
		return Version{Version: strings.TrimPrefix(Hysteria, "v")}
	case "vless":
		return Version{Version: strings.TrimPrefix(Xray, "v")}
	case "mist":
		return Version{Version: strings.TrimPrefix(Mist, "v")}
	}
	return Version{}
}

// Compare orders two versions of one engine as Version.Version holds them, the older first.
func Compare(a, b string) int {
	return semver.Compare("v"+a, "v"+b)
}
