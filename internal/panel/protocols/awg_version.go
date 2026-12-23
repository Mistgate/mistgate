package protocols

import "encoding/json"

// AWGVersion is the version in the settings of an AmneziaWG profile: "3.1", "2.0" or "wg" (plain WireGuard); "" for another
// protocol and for settings that cannot be read. It is here and not in the plugin so that naming a profile needs no plugin code.
func AWGVersion(protocol string, settings []byte) string {
	if protocol != "awg" {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(settings, &v)
	return v.Version
}

// ShownAs is the name a profile's protocol is counted and shown under: its plugin id, or "wg" for plain WireGuard, which the
// "awg" plugin serves and people take for a protocol of its own.
func ShownAs(protocol string, settings []byte) string {
	if AWGVersion(protocol, settings) == "wg" {
		return "wg"
	}
	return protocol
}
