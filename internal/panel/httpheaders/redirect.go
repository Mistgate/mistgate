package httpheaders

import (
	"net/http"
	"runtime"
	"strings"
)

// The redirect rules of the panel's outbound clients. They are Go's CheckRedirect. On the Cloudflare edition the platform's
// fetch would follow a redirect before Go sees it, so there fetch is told to hand it over (manualFetch).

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
	if runtime.GOOS == "js" {
		cp.Transport = manualFetch{cp.Transport}
	}
	return &cp
}

// manualFetch makes fetch return a redirect as it is. The key is an option of Go's js/wasm transport, which takes it out of
// the headers before it sends them; no other transport may see it.
type manualFetch struct{ base http.RoundTripper }

func (t manualFetch) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("js.fetch:redirect", "manual")
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}
