package protocols

import "encoding/base64"

// DNSTunnelID is the plugin id of the DNS tunnel (internal/panel/protocols/dnstunnel). It is here for the code that must not
// import that plugin: the Cloudflare edition does not carry it.
const DNSTunnelID = "dnstunnel"

// ValidDNSTunnelKey says whether s is a node public key as the DNS tunnel fork writes it (server_public_key): 43 base64url
// characters without padding, 32 bytes. The node reports it, the panel stores it in the inbound's public document and gives it
// to every device with its credential.
func ValidDNSTunnelKey(s string) bool {
	if len(s) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(raw) == 32
}
