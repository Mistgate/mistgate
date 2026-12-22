package httpheaders

import (
	"net/http"
	"testing"
)

func TestRedirectRules(t *testing.T) {
	req := func(u string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	via := []*http.Request{req("https://api.example.com/a")}
	for _, tc := range []struct {
		to          string
		same, https bool
	}{
		{"https://api.example.com/b", true, true},
		{"https://API.example.com/b", true, true},
		{"https://cdn.example.net/b", false, true},
		{"http://api.example.com/b", false, false},
		{"https://api.example.com:8443/b", false, true},
	} {
		if got := SameHost(req(tc.to), via) == nil; got != tc.same {
			t.Errorf("SameHost %s = %v, want %v", tc.to, got, tc.same)
		}
		if got := HTTPSOnly(req(tc.to), via) == nil; got != tc.https {
			t.Errorf("HTTPSOnly %s = %v, want %v", tc.to, got, tc.https)
		}
	}
	long := []*http.Request{via[0], via[0], via[0], via[0], via[0]}
	if SameHost(req("https://api.example.com/b"), long) == nil {
		t.Error("a sixth redirect is followed")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// On the Cloudflare edition the platform's fetch must hand a redirect to Go, or no rule here is asked.
func TestManualFetchAsksForTheRedirect(t *testing.T) {
	var got string
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/a", nil)
	_, _ = manualFetch{roundTripFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Header.Get("js.fetch:redirect")
		return nil, http.ErrHandlerTimeout
	})}.RoundTrip(req)
	if got != "manual" || len(req.Header) != 0 {
		t.Errorf("option %q, the caller's headers %v", got, req.Header)
	}
}
