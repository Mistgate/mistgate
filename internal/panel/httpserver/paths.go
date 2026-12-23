package httpserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"github.com/mistgate/mistgate/internal/subclient"
)

// canonicalPath is subclient.CanonicalPath, shared with the subscription mirrors: they pass on only what the panel routes.
func canonicalPath(r *http.Request) bool { return subclient.CanonicalPath(r) }

// ctEqual compares two strings in time independent of where they differ or of their
// lengths (it compares digests).
func ctEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// hostOnly lowercases the Host header and strips port and trailing dot.
func hostOnly(hostport string) string {
	h := hostport
	if hh, _, err := net.SplitHostPort(hostport); err == nil {
		h = hh
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}
