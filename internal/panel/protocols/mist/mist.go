// Package mist is the panel side of the experimental Mist v1 plugin.
package mist

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

const ID = protocols.MistID

type Protocol struct{}

var _ protocols.Protocol = (*Protocol)(nil)

func New() *Protocol                        { return &Protocol{} }
func (*Protocol) ID() string                { return ID }
func (*Protocol) DisplayName() string       { return "Mist" }
func (*Protocol) Experimental() bool        { return true }
func (*Protocol) Doctor() []protocols.Check { return nil }
func (*Protocol) Clients() []plugin.ClientSupport {
	return []plugin.ClientSupport{{Client: plugin.ClientMistgate, Formats: []plugin.ClientFormat{plugin.FormatMistgate}}}
}

type Settings struct {
	Port int    `json:"port"`
	SNI  string `json:"sni"`
}

func (*Protocol) SettingsSchema() []byte {
	return []byte(`{
      "$schema":"https://json-schema.org/draft/2020-12/schema",
      "title":"Mist","type":"object","additionalProperties":false,
      "properties":{
        "port":{"type":"integer","minimum":1,"maximum":65535,"default":8443,
                "title":"Dedicated TCP port","description":"HTTP/2 over TLS. Reserve this port for Mist.",
                "x-group":"basics","x-order":10,"x-critical":true},
        "sni":{"type":"string","maxLength":253,"default":"",
               "title":"Certificate name","description":"Domain used for Let's Encrypt and TLS verification on every path. Defaults to the node address.",
               "x-group":"basics","x-order":20,"x-critical":true}
      }
    }`)
}

func (*Protocol) DefaultSettings() (json.RawMessage, error) {
	return json.Marshal(Settings{Port: 8443})
}

func parse(raw json.RawMessage) (Settings, []protocols.FieldError) {
	var s Settings
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(&s) != nil {
		return s, []protocols.FieldError{{Code: "invalid_json", Message: "expected a TCP port and an optional certificate name"}}
	}
	var errs []protocols.FieldError
	if s.Port < 1 || s.Port > 65535 {
		errs = append(errs, protocols.FieldError{Pointer: "/port", Code: "out_of_range", Message: "port must be 1-65535"})
	}
	if s.SNI != "" && !protocols.IsHostname(s.SNI) {
		errs = append(errs, protocols.FieldError{Pointer: "/sni", Code: "invalid", Message: "a domain is required for Let's Encrypt"})
	}
	return s, errs
}

func (*Protocol) Validate(raw json.RawMessage) []protocols.FieldError {
	_, errs := parse(raw)
	return errs
}

func (*Protocol) Summary(raw json.RawMessage) string {
	s, errs := parse(raw)
	if len(errs) > 0 {
		return ""
	}
	return fmt.Sprintf("TCP %d · HTTP/2 · Let's Encrypt", s.Port)
}

func (*Protocol) BuildInbound(in protocols.InboundInput) (plugin.InboundSpec, error) {
	s, errs := parse(in.Profile.Settings)
	if len(errs) > 0 {
		return plugin.InboundSpec{}, fmt.Errorf("mist: invalid profile %s %s", errs[0].Pointer, errs[0].Message)
	}
	if in.RealityTargetOverride != "" {
		return plugin.InboundSpec{}, &protocols.RealityTargetError{Reason: "unsupported", Target: in.RealityTargetOverride}
	}
	name := cmp.Or(in.TLSServerNameOverride, s.SNI, in.Node.Address)
	if !protocols.IsHostname(name) {
		if in.TLSServerNameOverride != "" {
			return plugin.InboundSpec{}, &protocols.ServerNameError{Name: name, DomainOnly: true}
		}
		return plugin.InboundSpec{}, &protocols.NeedsDomainError{Address: in.Node.Address}
	}
	return plugin.InboundSpec{
		Protocol: ID, ProfileID: in.Profile.ID, Version: in.SpecVersion, Enabled: in.Enabled,
		Listen: plugin.Listen{Network: "tcp", Port: cmp.Or(in.PortOverride, uint16(s.Port))},
		TLS:    plugin.TLS{Mode: plugin.TLSAcmeDomain, ServerName: name}, Egress: "direct", Settings: json.RawMessage(`{}`),
	}, nil
}

// NodeCredential is a verifier of the exact string the client presents.
type NodeCredential struct {
	SHA256 string `json:"sha256"`
}

func (*Protocol) IssueCredential(protocols.IssueInput) (protocols.Issued, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return protocols.Issued{}, err
	}
	secret := hex.EncodeToString(entropy[:])
	digest := sha256.Sum256([]byte(secret))
	data, err := json.Marshal(NodeCredential{SHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		return protocols.Issued{}, err
	}
	return protocols.Issued{Secret: secret, NodeData: data}, nil
}

type clientSettings struct {
	URLs       []string `json:"urls"`
	Credential string   `json:"credential"`
	ServerName string   `json:"server_name"`
}

func endpoint(v protocols.InboundView) string {
	if v.Port == 0 {
		return ""
	}
	host := v.Node.Address
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		addr, err := netip.ParseAddr(host[1 : len(host)-1])
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return ""
		}
		host = addr.String()
	} else if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		host = ip.String()
	} else if !protocols.IsHostname(host) {
		return ""
	}
	return "https://" + net.JoinHostPort(strings.ToLower(host), strconv.Itoa(int(v.Port))) + "/mist/v1"
}

func (*Protocol) Render(in protocols.RenderInput) (plugin.Fragment, bool) {
	if in.Format != plugin.FormatMistgate || !protocols.HasCapability(in.Capabilities, ID, "1") {
		return plugin.Fragment{}, false
	}
	v := in.Inbound
	primary := endpoint(v)
	if v.TLSMode != plugin.TLSAcmeDomain || !protocols.IsHostname(v.TLSServerName) || primary == "" {
		return plugin.Fragment{}, false
	}
	secret := in.Secret
	if in.MaskSecrets {
		secret = protocols.MaskedSecret
	} else if len(secret) != 64 || strings.ToLower(secret) != secret {
		return plugin.Fragment{}, false
	} else if _, err := hex.DecodeString(secret); err != nil {
		return plugin.Fragment{}, false
	}
	urls := []string{primary}
	for _, alt := range in.MistAlternates {
		if len(urls) == 8 {
			break
		}
		if v.ID == "" || alt.ID != v.ID || alt.Node.ID != v.Node.ID || alt.TLSMode != v.TLSMode || alt.TLSServerName != v.TLSServerName {
			continue
		}
		if url := endpoint(alt); url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	b, err := json.Marshal(clientSettings{URLs: urls, Credential: secret, ServerName: v.TLSServerName})
	if err != nil {
		return plugin.Fragment{}, false
	}
	return plugin.Fragment{Format: in.Format, Data: b}, true
}
