// Command cdnfront plays a CDN in front of a VLESS TLS inbound in the end-to-end steps (scripts/e2e/m3.sh, m3_vless_cdn). It
// ends the TLS of the clients with a certificate of its own for -host and passes every request on to -origin over TLS, the way
// a CDN does: the server name and the Host header it sends are -host, not the origin's name; X-Forwarded-For carries the
// client's address; the origin's certificate has to be valid for -origin-name under -origin-ca.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"flag"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"time"
)

func selfSigned(name string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(48 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// newProxy passes requests on to origin (an address) with host as the server name and the Host header.
func newProxy(host, origin, originName string, roots *x509.CertPool) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "https", Host: host})
			r.Out.Host = host
			r.SetXForwarded()
		},
		FlushInterval: -1, // a download is one long answer: pass every piece on at once
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", origin)
			},
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				ServerName: host,
				// The name asked for (host) and the name checked (originName) differ, so the check is ours.
				InsecureSkipVerify: true,
				VerifyConnection: func(s tls.ConnectionState) error {
					if len(s.PeerCertificates) == 0 {
						return errors.New("the origin sent no certificate")
					}
					_, err := s.PeerCertificates[0].Verify(x509.VerifyOptions{DNSName: originName, Roots: roots})
					return err
				},
			},
		},
	}
}

func main() {
	listen := flag.String("listen", "127.0.0.1:0", "address to listen on")
	host := flag.String("host", "", "the CDN host: the name the clients ask for and the origin is asked for")
	origin := flag.String("origin", "", "address of the origin")
	originName := flag.String("origin-name", "", "name the origin's certificate has to be valid for")
	originCA := flag.String("origin-ca", "", "PEM file the origin's certificate has to verify against")
	flag.Parse()
	pem, err := os.ReadFile(*originCA)
	if err != nil {
		log.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		log.Fatalf("no certificate in %s", *originCA)
	}
	cert, err := selfSigned(*host)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{Addr: *listen, Handler: newProxy(*host, *origin, *originName, roots), TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}}
	log.Fatal(srv.ListenAndServeTLS("", ""))
}
