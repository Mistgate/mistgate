package agent

import (
	"crypto/tls"
	"net"
	"net/http"
	"strconv"
	"testing"

	"github.com/mistgate/mistgate/internal/node/sitehttp/sitehttptest"
)

// The site the bridge arrives at (the entry's own port) answers HTTP/2 with the SETTINGS and the connection window of every
// other site of the node.
func TestBridgeSiteSpeaksHTTP2LikeEverySite(t *testing.T) {
	cert := sitehttptest.Certificate(t)
	var site *bridgeSiteServer
	var port int
	for try := 0; ; try++ { // a port that is free when it is asked for can be taken a moment later
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = probe.Addr().(*net.TCPAddr).Port
		_ = probe.Close()
		site = &bridgeSiteServer{}
		err = site.Sync(uint16(port), func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }, "",
			http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		if err == nil {
			break
		}
		site.Close()
		if try == 20 {
			t.Fatal(err)
		}
	}
	defer site.Close()
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	sitehttptest.Check(t, "bridge", conn)
}
