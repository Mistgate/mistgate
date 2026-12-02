package httpserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/url"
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

func (c testTunnelConn) RemoteAddr() net.Addr {
	if c.host != "" {
		return &net.TCPAddr{IP: net.IPv4zero}
	}
	return c.Conn.RemoteAddr()
}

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
	node := func(id string) tls.Certificate {
		return selfSignedWithURIs(t, []*url.URL{{Scheme: "spiffe", Host: "agent", Path: "/" + id}}, "node.example.test")
	}
	nodeCert, renewedNodeCert := node("nod_one"), node("nod_one")
	otherNodeCert := node("nod_two")
	nodeRoots := x509.NewCertPool()
	for _, cert := range []tls.Certificate{nodeCert, renewedNodeCert, otherNodeCert} {
		nodeRoots.AddCert(cert.Leaf)
	}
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
				c.Limits.Agent = Rate{PerSecond: 0.001, Burst: 1}
				c.AgentLinkPrefix = "/secret-agent-link/"
				c.AgentLinkHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					io.WriteString(w, "link:"+r.URL.Path)
				})
				c.PublicTunnel = testTunnelListener{Listener: tunnel, host: lane.host}
				c.PublicTunnelTLS = &tls.Config{
					NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
					GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
						return &publicCert, nil
					},
				}
				c.AgentSNI = agentSNI
				c.AgentTLS = func(*tls.ClientHelloInfo) (*tls.Config, error) {
					return &tls.Config{Certificates: []tls.Certificate{agentCert}, ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: nodeRoots}, nil
				}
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
			if got := get(directClient, agentSNI, enrollPath, "", agentCert); got.status != http.StatusTooManyRequests {
				t.Fatalf("direct enrollment no longer uses the IP limit: %+v", got)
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
			signedPath := "/secret-agent-link/link/nod_one"
			if lane.host == "" {
				sameResponse(t, "agent SNI on anonymous lane", decoy, get(tunnelClient, agentSNI, enrollPath, "", publicCert))
				if got := get(tunnelClient, domain, signedPath, "", publicCert); got.status != http.StatusTooManyRequests {
					t.Fatalf("anonymous signed link did not share the direct IP limit: %+v", got)
				}
			} else {
				if got := get(tunnelClient, agentSNI, testPrefix, testAdminHst, agentCert); got.status != 200 || got.body != "agent:"+domain {
					t.Fatalf("mTLS agent: %+v", got)
				}
				if got := get(client(tunnel, &renewedNodeCert), agentSNI, testPrefix, "", agentCert); got.status != http.StatusTooManyRequests {
					t.Fatalf("renewed certificate did not share the node limit: %+v", got)
				}
				if got := get(client(tunnel, &otherNodeCert), agentSNI, testPrefix, "", agentCert); got.status != 200 || got.body != "agent:"+domain {
					t.Fatalf("another verified node shared the first node's limit: %+v", got)
				}
				for range 2 {
					linkClient := client(tunnel, nil) // proof is inside the link, not an end-to-end client certificate
					if got := get(linkClient, domain, signedPath, "", publicCert); got.status != 200 || got.body != "link:/link/nod_one" {
						t.Fatalf("signed-link preauth shared another connection's limit: %+v", got)
					}
					if got := get(linkClient, domain, signedPath, "", publicCert); got.status != http.StatusTooManyRequests {
						t.Fatalf("signed-link preauth exceeded its per-connection limit: %+v", got)
					}
				}
				bootstrap := "/secret-agent-link" + enrollPath
				if got := get(client(tunnel, nil), domain, bootstrap, "", publicCert); got.status != 200 || got.body != "link:"+enrollPath {
					t.Fatalf("signed-link bootstrap shared the control-lane budgets: %+v", got)
				}
				if got := get(client(tunnel, nil), domain, bootstrap, "", publicCert); got.status != http.StatusTooManyRequests {
					t.Fatalf("signed-link bootstrap did not preserve the IP limit: %+v", got)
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
