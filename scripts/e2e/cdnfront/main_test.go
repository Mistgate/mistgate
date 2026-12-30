package main

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The point of this CDN: the origin is asked for the CDN host, its certificate is checked for its own name, and the request
// carries the client's address.
func TestAsksTheOriginForTheCDNHost(t *testing.T) {
	const host, name = "cdn.example.org", "origin.example.org"
	cert, err := selfSigned(name)
	if err != nil {
		t.Fatal(err)
	}
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.TLS.ServerName+" "+r.Host+" "+r.Header.Get("X-Forwarded-For"))
	}))
	origin.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	origin.StartTLS()
	defer origin.Close()
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)

	for _, tc := range []struct {
		checked string
		status  int
		body    string
	}{
		{name, http.StatusOK, host + " " + host + " 192.0.2.1"}, // httptest.NewRequest's client address
		{"other.example.org", http.StatusBadGateway, ""},
	} {
		w := httptest.NewRecorder()
		newProxy(host, origin.Listener.Addr().String(), tc.checked, roots).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+"/x", nil))
		if w.Code != tc.status || w.Body.String() != tc.body {
			t.Errorf("origin checked for %s: %d %q, want %d %q", tc.checked, w.Code, w.Body.String(), tc.status, tc.body)
		}
	}
}
