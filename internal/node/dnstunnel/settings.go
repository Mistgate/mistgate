package dnstunnel

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/mistgate/mistgate/internal/plugin"
)

// maxZoneLen is the longest zone a device's first message (INIT, 152 bytes as a DNS query with an 11-character zone)
// fits under: the fork's MISTGATE.md "Sizes" gives 141 characters.
const maxZoneLen = 141

const (
	defaultMaxSessions = 64
	maxSessionsCeiling = 255
)

type settings struct {
	zone        string
	nsName      string
	nsAddr      netip.Addr
	checkKey    []byte
	maxSessions int
}

// settingsJSON is InboundSpec.Settings. zone is the DNS zone this node is the authoritative server of (the tunnel's
// domain), ns_name the name server the owner delegates it to, ns_address the node's IPv4 that name resolves to (the A record
// of the zone's apex), check_key the HMAC key (hex, at least 16 bytes) of the delegation check name that proves to the
// panel that a query reached this node. Only zone is required.
type settingsJSON struct {
	Zone        string `json:"zone"`
	NSName      string `json:"ns_name"`
	NSAddress   string `json:"ns_address"`
	CheckKey    string `json:"check_key"`
	MaxSessions int    `json:"max_sessions"`
}

func parseSpec(spec plugin.InboundSpec) (settings, error) {
	s := settings{maxSessions: defaultMaxSessions}
	if spec.ID == "" {
		return s, errors.New("inbound id is empty")
	}
	if spec.Protocol != Protocol {
		return s, fmt.Errorf("protocol %q is not %s", spec.Protocol, Protocol)
	}
	if spec.Listen.HopFrom != 0 || spec.Listen.HopTo != 0 {
		return s, errors.New("port hopping is not supported")
	}
	switch spec.Egress {
	case "", "direct", "warp":
	default:
		return s, fmt.Errorf("egress %q is not supported", spec.Egress)
	}
	if !spec.Enabled {
		return s, nil // a disabled inbound is only remembered: whatever it holds is not served
	}
	if spec.Listen.Network != "udp" {
		return s, fmt.Errorf("listen network %q: dnstunnel is udp (tcp comes beside it on the same port)", spec.Listen.Network)
	}
	if spec.Listen.Port == 0 {
		return s, errors.New("listen port is 0")
	}
	var j settingsJSON
	if b := bytes.TrimSpace(spec.Settings); len(b) > 0 && !bytes.Equal(b, []byte("null")) {
		if err := json.Unmarshal(b, &j); err != nil {
			return s, errors.New("settings are invalid")
		}
	}
	var err error
	if s.zone, err = hostName(j.Zone, true); err != nil {
		return s, fmt.Errorf("settings: zone: %w", err)
	}
	if len(s.zone) > maxZoneLen {
		return s, fmt.Errorf("settings: zone is longer than %d characters", maxZoneLen)
	}
	if s.nsName, err = hostName(j.NSName, false); err != nil {
		return s, fmt.Errorf("settings: ns_name: %w", err)
	}
	if j.NSAddress != "" {
		if s.nsAddr, err = netip.ParseAddr(j.NSAddress); err != nil || !s.nsAddr.Is4() {
			return s, errors.New("settings: ns_address must be an IPv4 address")
		}
	}
	if j.CheckKey != "" {
		if s.checkKey, err = hex.DecodeString(j.CheckKey); err != nil || len(s.checkKey) < 16 || len(s.checkKey) > 64 {
			return s, errors.New("settings: check_key must be 32 to 128 hex characters")
		}
	}
	if j.MaxSessions != 0 {
		if j.MaxSessions < 1 || j.MaxSessions > maxSessionsCeiling {
			return s, fmt.Errorf("settings: max_sessions must be 1-%d", maxSessionsCeiling)
		}
		s.maxSessions = j.MaxSessions
	}
	return s, nil
}

// hostName lowercases a host name and drops its trailing dot; it must be letters, digits, hyphens and dots, at most 63
// characters a label. Empty is an error when required, else it stays empty.
func hostName(raw string, required bool) (string, error) {
	name := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if name == "" {
		if required {
			return "", errors.New("is empty")
		}
		return "", nil
	}
	if len(name) > 253 {
		return "", errors.New("is too long")
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("is not a host name")
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", errors.New("is not a host name")
			}
		}
	}
	return name, nil
}
