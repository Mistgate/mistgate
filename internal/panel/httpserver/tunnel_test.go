package httpserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/agentlink"
	"golang.org/x/crypto/acme"
)

type testTunnelListener struct {
	net.Listener
	host string
}

type testTunnelConn struct {
	net.Conn
	host string
}

func (c testTunnelConn) TunnelAgentHost() string { return c.host }

func (l testTunnelListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return testTunnelConn{Conn: c, host: l.host}, nil
}

func TestTunnelTLSRouting(t *testing.T) {
	const domain, agentSNI = "subs.example.test", "agent.example.test"
	publicCert := selfSigned(t, domain, agentSNI)
	agentCert := selfSigned(t, agentSNI)
	nodeCert := selfSigned(t, "node.example.test")
	roots := x509.NewCertPool()
	roots.AddCert(publicCert.Leaf)
	roots.AddCert(agentCert.Leaf)
	certFile, keyFile := writePEM(t, t.TempDir(), publicCert)
	for _, lane := range []struct{ name, host string }{
		{"anonymous", ""},
		{"agent", domain},
	} {
		t.Run(lane.name, func(t *testing.T) {
			listen := func() net.Listener {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { ln.Close() })
				return ln
			}
			tunnel, direct := listen(), listen()
			e := newTestEnv(t, func(c *Config) {
				c.PublicTunnel = testTunnelListener{Listener: tunnel, host: lane.host}
				c.PublicTunnelTLS = &tls.Config{
					NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
					GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
						return &publicCert, nil
					},
				}
				c.AgentSNI = agentSNI
				c.AgentTLS = verifyingTLS(t, agentCert, nodeCert)
				c.AgentHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, "agent:"+agentlink.TunnelHost(r.Context()))
				})
				c.PublicMounts = map[string]http.Handler{subPrefix: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, "public:"+r.URL.Path)
				})}
			})
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				addr := direct.Addr().String()
				done <- e.srv.Serve(ctx, ServeOptions{
					Public: addr, TLSCert: certFile, TLSKey: keyFile,
					listeners: map[string]net.Listener{addr: direct},
				})
			}()
			t.Cleanup(func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			client := func(ln net.Listener, cert *tls.Certificate) *http.Client {
				c := tlsClient(ln.Addr().String(), cert)
				tlsCfg := c.Transport.(*http.Transport).TLSClientConfig
				tlsCfg.InsecureSkipVerify = false
				tlsCfg.RootCAs = roots
				t.Cleanup(c.CloseIdleConnections)
				return c
			}
			get := func(c *http.Client, name, path, host string, cert tls.Certificate) response {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+name+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = host
				res, err := c.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				b, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				if res.ProtoMajor != 2 || !res.TLS.PeerCertificates[0].Equal(cert.Leaf) {
					t.Fatalf("%s %s: unexpected TLS peer or protocol %s", name, path, res.Proto)
				}
				res.Header.Del("Date")
				return response{res.StatusCode, res.Header, string(b)}
			}

			directClient := client(direct, nil)
			if got := get(directClient, agentSNI, enrollPath, "", agentCert); got.status != 200 || got.body != "agent:" {
				t.Fatalf("direct enrollment: %+v", got)
			}
			if got := get(directClient, domain, testPrefix, "", publicCert); got.status != 200 {
				t.Fatalf("direct admin: %+v", got)
			}

			tunnelClient := client(tunnel, &nodeCert)
			decoy := get(tunnelClient, domain, "/nothing", "", publicCert)
			sameResponse(t, "admin by prefix", decoy, get(tunnelClient, domain, testPrefix, "", publicCert))
			sameResponse(t, "admin by host", decoy, get(tunnelClient, domain, "/nothing", testAdminHst, publicCert))
			if got := get(tunnelClient, domain, subPrefix+"probe", "", publicCert); got.status != 200 || got.body != "public:/probe" {
				t.Fatalf("public mount: %+v", got)
			}
			if lane.host == "" {
				sameResponse(t, "agent SNI on anonymous lane", decoy, get(tunnelClient, agentSNI, enrollPath, "", publicCert))
			} else {
				if got := get(tunnelClient, agentSNI, testPrefix, testAdminHst, agentCert); got.status != 200 || got.body != "agent:"+domain {
					t.Fatalf("mTLS agent: %+v", got)
				}
				if res, err := client(tunnel, nil).Get("https://" + agentSNI + enrollPath); err == nil {
					res.Body.Close()
					t.Fatalf("agent lane accepted a connection without a client certificate: %s", res.Status)
				}
			}

			d := &net.Dialer{Timeout: 5 * time.Second}
			challenge, err := tls.DialWithDialer(d, "tcp", tunnel.Addr().String(), &tls.Config{
				RootCAs: roots, ServerName: domain, NextProtos: []string{acme.ALPNProto},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer challenge.Close()
			if got := challenge.ConnectionState().NegotiatedProtocol; got != acme.ALPNProto {
				t.Fatalf("ACME challenge negotiated %q", got)
			}
		})
	}
}
