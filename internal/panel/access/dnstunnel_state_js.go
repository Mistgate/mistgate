//go:build js

package access

// The Cloudflare edition does not carry the DNS tunnel (internal/panel/protocols/builtin plugins_js.go).
type dnsTunnelState struct{}
