// Package enginever knows the versions of the protocol software a node runs: the ones this release is built with, and how to
// read the line a node sends about itself (agent.v1.EngineInfo.version). The panel shows them on a profile.
package enginever

import (
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// What this release is built with. enginever_test.go compares them with go.mod, so an update cannot leave an old number here.
const (
	Hysteria  = "v2.14.1"
	Xray      = "v26.11.9" // the release name; its module version is another number (see the test)
	AmneziaWG = "v3.1.20261116"
	Mist      = "v1" // the wire protocol; the library has no releases, so its date goes with it (Version.Build)
)

// Version is what may be shown of an engine. Zero: the software has no number of its own (TrustTunnel and MTProto are part of
// the node and go by the node's version), or the node has not said one that can be read.
type Version struct {
	Version string // "2.14.1"; "v1" for Mist, as it is called
	Build   string // the date of the Mist library "2026-12-22", the commit of MasterDnsVPN "b996849"
	Kernel  bool   // AmneziaWG through the kernel module, whose number says nothing: it is the same on every 3.1 build
}

var (
	number = regexp.MustCompile(`^v([0-9]{1,8}(?:\.[0-9]{1,8}){1,3})$`)
	commit = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// The first words of the engines whose line is "<name> v<number>".
var numbered = map[string]string{
	"hysteria2": "hysteria core ",
	"vless":     "xray-core ",
	"awg":       "amneziawg-go ",
	"resolver":  "mistgate-dns ",
}

// Parse reads a node's line about one engine. The line comes from the node, so only text that has the known form to its last
// character is taken; anything else is the zero Version.
func Parse(protocol, line string) Version {
	switch protocol {
	case "mist":
		// "Mist v1 build 2026-12-22", and "Mist v1 (experimental)" from agents up to v0.2.4-dev.2
		rest, ok := strings.CutPrefix(line, "Mist "+Mist)
		if !ok {
			return Version{}
		}
		if day, ok := strings.CutPrefix(rest, " build "); ok {
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return Version{}
			}
			return Version{Version: Mist, Build: day}
		}
		if rest == "" || rest == " (experimental)" {
			return Version{Version: Mist}
		}
	case "dnstunnel":
		hash, ok := strings.CutPrefix(line, "MasterDnsVPN ")
		if hash = strings.TrimSuffix(hash, " + mistgate"); ok && commit.MatchString(hash) {
			return Version{Build: hash}
		}
	case "awg":
		if strings.HasPrefix(line, "amneziawg kernel module") {
			return Version{Kernel: true}
		}
		fallthrough
	default:
		if name, ok := numbered[protocol]; ok && strings.HasPrefix(line, name) {
			if m := number.FindStringSubmatch(line[len(name):]); m != nil {
				return Version{Version: m[1]}
			}
		}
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
		return Version{Version: Mist}
	}
	return Version{}
}

// Compare orders two versions of one engine, the older first.
func Compare(a, b string) int {
	return semver.Compare("v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v"))
}
