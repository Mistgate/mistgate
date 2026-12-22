package httpheaders

import (
	"net/http"
	"strings"
)

// The redirect rules of the panel's outbound clients. They are Go's CheckRedirect, so they bind the server edition; on the
// Cloudflare edition the platform's fetch follows redirects itself.

const maxRedirects = 5

// SameHost is the rule of a client that sends a secret or the addresses of nodes: https, and only to the host it asked. A
// redirect it refuses comes back as the answer, which the client reads as a failure.
func SameHost(req *http.Request, via []*http.Request) error {
	if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		return http.ErrUseLastResponse
	}
	return HTTPSOnly(req, via)
}

// HTTPSOnly is the rule of a download of a public file, which its publisher may serve from another host: https only.
func HTTPSOnly(req *http.Request, via []*http.Request) error {
	if !strings.EqualFold(req.URL.Scheme, "https") || len(via) >= maxRedirects {
		return http.ErrUseLastResponse
	}
	return nil
}

// Redirects is a copy of c that follows only what rule allows.
func Redirects(c *http.Client, rule func(*http.Request, []*http.Request) error) *http.Client {
	cp := *c
	cp.CheckRedirect = rule
	return &cp
}
