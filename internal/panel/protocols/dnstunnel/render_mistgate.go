package dnstunnel

import (
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/plugin"
)

// FormatVersion is the "v" of the path settings the app reads.
const FormatVersion = 1

// mistgateSettings is the settings of one path in the client API's answer. The resolvers are not here: they belong to the
// person's network, not to the node, and travel in the answer's own dns_tunnel block (subs/clientsync.go). udp is always false:
// the tunnel carries TCP connections and DNS queries, nothing else.
type mistgateSettings struct {
	V               int    `json:"v"`
	Domain          string `json:"domain"`
	Key             string `json:"key"`
	ServerPublicKey string `json:"server_public_key"`
	UDP             bool   `json:"udp"`
}

// renderMistgate is the path for the app that announced dnstunnel=1. A server whose node has not yet reported its public key is
// not rendered (the app could not reach it); a masked preview shows the shape without it.
func renderMistgate(in protocols.RenderInput) (plugin.Fragment, bool) {
	if !protocols.HasCapability(in.Capabilities, ID, "1") {
		return plugin.Fragment{}, false
	}
	var s Settings
	if json.Unmarshal(in.Settings, &s) != nil || len(validateSettings(s)) != 0 {
		return plugin.Fragment{}, false
	}
	pub, err := ParsePublic(in.InboundPublic)
	if err != nil {
		return plugin.Fragment{}, false
	}
	key, serverKey := protocols.MaskedSecret, protocols.MaskedSecret
	if !in.MaskSecrets {
		kid, k, ok := strings.Cut(in.Secret, ".")
		if !ok || len(kid) != 16 || !validHex(kid) || len(k) != 43 || strings.Contains(k, ".") || !protocols.ValidDNSTunnelKey(pub.ServerPublicKey) {
			return plugin.Fragment{}, false
		}
		key, serverKey = in.Secret, pub.ServerPublicKey
	}
	b, err := json.Marshal(mistgateSettings{V: FormatVersion, Domain: Zone(s.BaseDomain, pub.Label), Key: key, ServerPublicKey: serverKey})
	if err != nil {
		return plugin.Fragment{}, false
	}
	return plugin.Fragment{Format: plugin.FormatMistgate, Data: b}, true
}

func validHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}
