// Package dnstunnel is the panel half of the DNS tunnel protocol plugin (experimental, off unless an owner makes a profile of
// it). The node answers one DNS zone on UDP and TCP port 53 and carries a device's connections inside the DNS queries that the
// device's recursive resolvers deliver to it, so it works where only DNS gets out (a mobile network in "white list" mode).
// Only the first-party Mistgate app can use it: no link format carries it.
//
// The profile names a base domain. Every inbound gets a label of its own (InitInbound), so its zone is <label>.<base domain>,
// and the owner delegates that zone to the node with two records (records.go). The node engine is internal/node/dnstunnel.
package dnstunnel

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

// ID is the plugin id; protocols.DNSTunnelID is the same string for the code that must not import this package.
const ID = protocols.DNSTunnelID

const (
	// Port is the port of the zone's authoritative server: a recursive resolver asks port 53 and nothing else.
	Port = 53
	// maxBaseDomain keeps the zone within what the node engine takes (141 characters, so that the first message of a device
	// fits one query name): <label 6>.<base domain>.
	maxBaseDomain = 134
	maxResolvers  = 24
	labelLen      = 6
	checkKeyLen   = 32
)

// SystemResolver stands for the resolver of the person's own network in the list the app gets.
const SystemResolver = "system"

// Settings is the merged profile settings document.
type Settings struct {
	BaseDomain      string   `json:"base_domain"`
	Egress          string   `json:"egress"` // direct | warp
	MaxSessions     int      `json:"max_sessions"`
	ClientResolvers []string `json:"client_resolvers"`
}

// NodeSettings is the byte-stable InboundSpec.Settings the node engine reads (internal/node/dnstunnel settings.go).
type NodeSettings struct {
	Zone        string `json:"zone"`
	NSName      string `json:"ns_name"`
	NSAddress   string `json:"ns_address,omitempty"`
	CheckKey    string `json:"check_key"`
	MaxSessions int    `json:"max_sessions"`
}

// NodeCredential is the byte-stable UserCred.Data the node engine reads: the device id and its key.
type NodeCredential struct {
	KID string `json:"kid"`
	Key string `json:"key"`
}

// Public is InboundInit.Public: what is not secret about one inbound. Label is made once; the server public key is the node's
// static key as the node reported it (the fleet writes it here), empty until the first report.
type Public struct {
	Label           string `json:"label"`
	ServerPublicKey string `json:"server_public_key,omitempty"`
}

// ParsePublic reads an inbound's public document; a document without a usable label is an error.
func ParsePublic(raw json.RawMessage) (Public, error) {
	var p Public
	if err := json.Unmarshal(raw, &p); err != nil || !validLabel(p.Label) {
		return Public{}, errors.New("the inbound has no zone label")
	}
	return p, nil
}

func validLabel(s string) bool {
	if len(s) != labelLen {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// Zone is the zone of one inbound: its label in front of the profile's base domain.
func Zone(baseDomain, label string) string { return label + "." + strings.ToLower(baseDomain) }

// NSName is the name server of the zone, written beside the zone and not inside it, so that no glue record is needed.
func NSName(baseDomain, label string) string {
	return "ns-" + label + "." + strings.ToLower(baseDomain)
}

type Protocol struct{}

func New() *Protocol                        { return &Protocol{} }
func (*Protocol) ID() string                { return ID }
func (*Protocol) DisplayName() string       { return "DNS tunnel" }
func (*Protocol) Experimental() bool        { return true }
func (*Protocol) SettingsSchema() []byte    { return []byte(settingsSchema) }
func (*Protocol) Doctor() []protocols.Check { return nil }

// Clients: the first-party app only. No link format has a place for it.
func (*Protocol) Clients() []plugin.ClientSupport {
	return []plugin.ClientSupport{{Client: plugin.ClientMistgate, Formats: []plugin.ClientFormat{plugin.FormatMistgate}}}
}

var (
	_ protocols.Protocol           = (*Protocol)(nil)
	_ protocols.InboundInitializer = (*Protocol)(nil)
	_ protocols.Experimental       = (*Protocol)(nil)
)

// DefaultSettings has no domain: a profile cannot be saved before the owner names one.
func (*Protocol) DefaultSettings() (json.RawMessage, error) {
	return json.Marshal(Settings{Egress: "direct", MaxSessions: 64, ClientResolvers: []string{SystemResolver, "77.88.8.8", "77.88.8.1"}})
}

func parse(raw json.RawMessage) (Settings, []protocols.FieldError) {
	var s Settings
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return s, []protocols.FieldError{{Pointer: "/" + strings.ReplaceAll(te.Field, ".", "/"), Code: "invalid_type", Message: "wrong type"}}
		}
		return s, []protocols.FieldError{{Pointer: "", Code: "invalid_json", Message: err.Error()}}
	}
	return s, nil
}

func fieldError(ptr, code, message string) protocols.FieldError {
	return protocols.FieldError{Pointer: ptr, Code: code, Message: message}
}

// Validate is the pure part of the checks. What needs the rest of the panel (the domain is not the panel's own) is the access
// module's: access dnstunnel_rpc.go.
func (*Protocol) Validate(raw json.RawMessage) []protocols.FieldError {
	s, errs := parse(raw)
	if errs != nil {
		return errs
	}
	return validateSettings(s)
}

func validateSettings(s Settings) []protocols.FieldError {
	var out []protocols.FieldError
	add := func(ptr, code, message string) { out = append(out, fieldError(ptr, code, message)) }
	switch d := s.BaseDomain; {
	case strings.TrimSpace(d) == "":
		add("/base_domain", "required", "a domain is required")
	case len(d) > maxBaseDomain:
		add("/base_domain", "length", fmt.Sprintf("domain must be at most %d characters", maxBaseDomain))
	case !protocols.IsHostname(d) || !strings.Contains(d, "."):
		add("/base_domain", "invalid", "must be a domain name such as t.example.com (not an IP address, no port)")
	}
	if s.Egress != "direct" && s.Egress != "warp" {
		add("/egress", "invalid_enum", "must be direct or warp")
	}
	if s.MaxSessions < 1 || s.MaxSessions > 255 {
		add("/max_sessions", "out_of_range", "sessions must be 1-255")
	}
	if len(s.ClientResolvers) > maxResolvers {
		add("/client_resolvers", "length", fmt.Sprintf("at most %d resolvers", maxResolvers))
	}
	seen := map[string]bool{}
	for i, r := range s.ClientResolvers {
		ptr := fmt.Sprintf("/client_resolvers/%d", i)
		switch {
		case !ValidResolver(r):
			add(ptr, "invalid", "must be system or a public IPv4 address")
		case seen[r]:
			add(ptr, "duplicate", "listed twice")
		}
		seen[r] = true
	}
	return out
}

// ValidResolver says whether r is "system" or a public IPv4 address.
func ValidResolver(r string) bool {
	if r == SystemResolver {
		return true
	}
	a, err := netip.ParseAddr(r)
	return err == nil && a.Is4() && a.IsGlobalUnicast() && !a.IsPrivate()
}

func (*Protocol) Summary(raw json.RawMessage) string {
	s, errs := parse(raw)
	if errs != nil || len(validateSettings(s)) != 0 {
		return ""
	}
	parts := []string{"DNS", "*." + strings.ToLower(s.BaseDomain), "UDP/TCP 53"}
	if s.Egress == "warp" {
		parts = append(parts, "WARP")
	}
	return strings.Join(parts, " · ")
}

// InitInbound makes the zone label and the key of the delegation check once, when the inbound is created. The label is public
// (it is in the DNS records); the check key stays in the plugin state and goes to the node, which answers the check name with it.
func (*Protocol) InitInbound(protocols.InboundInitInput) (protocols.InboundInit, error) {
	label, err := randomLabel()
	if err != nil {
		return protocols.InboundInit{}, err
	}
	state := make([]byte, checkKeyLen)
	if _, err := rand.Read(state); err != nil {
		return protocols.InboundInit{}, err
	}
	public, err := json.Marshal(Public{Label: label})
	if err != nil {
		return protocols.InboundInit{}, err
	}
	return protocols.InboundInit{State: state, Public: public}, nil
}

func randomLabel() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	const cutoff = byte(252) // 252 is the largest multiple of 36 below 256: no modulo bias
	out := make([]byte, 0, labelLen)
	for len(out) < labelLen {
		buf := make([]byte, labelLen)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if b < cutoff && len(out) < labelLen {
				out = append(out, alphabet[int(b)%len(alphabet)])
			}
		}
	}
	return string(out), nil
}

func (*Protocol) BuildInbound(in protocols.InboundInput) (plugin.InboundSpec, error) {
	s, errs := parse(in.Profile.Settings)
	if errs == nil {
		errs = validateSettings(s)
	}
	if len(errs) > 0 {
		return plugin.InboundSpec{}, fmt.Errorf("invalid profile settings: %s %s", errs[0].Pointer, errs[0].Message)
	}
	if in.PortOverride != 0 && in.PortOverride != Port {
		return plugin.InboundSpec{}, fmt.Errorf("the DNS tunnel listens on port %d only", Port)
	}
	if in.TLSServerNameOverride != "" {
		return plugin.InboundSpec{}, errors.New("the DNS tunnel has no TLS server name")
	}
	pub, err := ParsePublic(in.PluginPublic)
	if err != nil {
		return plugin.InboundSpec{}, err
	}
	if len(in.PluginState) != checkKeyLen {
		return plugin.InboundSpec{}, errors.New("the inbound has no delegation check key")
	}
	ns := NodeSettings{
		Zone: Zone(s.BaseDomain, pub.Label), NSName: NSName(s.BaseDomain, pub.Label),
		CheckKey: hex.EncodeToString(in.PluginState), MaxSessions: s.MaxSessions,
	}
	if a, err := netip.ParseAddr(strings.Trim(in.Node.Address, "[]")); err == nil && a.Unmap().Is4() {
		ns.NSAddress = a.Unmap().String() // a node reached by name has no address to write: the zone's apex then has no A record
	}
	settings, err := json.Marshal(ns)
	if err != nil {
		return plugin.InboundSpec{}, err
	}
	return plugin.InboundSpec{
		Protocol: ID, ProfileID: in.Profile.ID, Version: in.SpecVersion, Enabled: in.Enabled,
		Listen: plugin.Listen{Network: "udp", Port: Port}, Egress: s.Egress, Settings: settings,
	}, nil
}

// IssueCredential makes a device's id (8 random bytes, 16 hex characters) and key (32 random bytes, 43 base64url characters).
// The device holds "<kid>.<key>"; the node gets both halves, as with any symmetric key of a proxy protocol.
func (*Protocol) IssueCredential(protocols.IssueInput) (protocols.Issued, error) {
	var kid [8]byte
	var key [32]byte
	if _, err := rand.Read(kid[:]); err != nil {
		return protocols.Issued{}, err
	}
	if _, err := rand.Read(key[:]); err != nil {
		return protocols.Issued{}, err
	}
	nc := NodeCredential{KID: hex.EncodeToString(kid[:]), Key: base64.RawURLEncoding.EncodeToString(key[:])}
	data, err := json.Marshal(nc)
	if err != nil {
		return protocols.Issued{}, err
	}
	return protocols.Issued{Secret: nc.KID + "." + nc.Key, NodeData: data}, nil
}

func (*Protocol) Render(in protocols.RenderInput) (plugin.Fragment, bool) {
	if in.Format != plugin.FormatMistgate {
		return plugin.Fragment{}, false
	}
	return renderMistgate(in)
}
