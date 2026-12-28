package vless

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/plugin"
)

// An XHTTP session has one download stream, and its upload queue has one reader: of the requests with the same session id
// one is accepted and carries the traffic, the others are refused.
func TestXHTTPSessionTakesOneDownload(t *testing.T) {
	const (
		rounds    = 20
		downloads = 16
	)
	f, certs := newTLSRuntimeFixture(t)
	certs.setIssued()
	spec := f.tlsSpec("inb_de1", "xhttp", "auto")
	cred := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
	if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{cred}); err != nil {
		t.Fatal(err)
	}
	echo := startEchoServer(t).Addr().(*net.TCPAddr)

	transport := &http.Transport{
		TLSClientConfig:   &tls.Config{ServerName: tlsTestServerName, InsecureSkipVerify: true},
		ForceAttemptHTTP2: true,
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	send := func(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
		url := fmt.Sprintf("https://127.0.0.1:%d/q8x2kd7w/%s", spec.Listen.Port, path)
		request, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Referer", url+"?x_padding="+strings.Repeat("X", 150))
		return client.Do(request)
	}

	// VLESS: version, user id, no addons, TCP, port, IPv4 address, then the data for the echo server.
	id, err := hex.DecodeString(strings.ReplaceAll(stringID(cred), "-", ""))
	if err != nil {
		t.Fatal(err)
	}
	data := payload(400)
	upload := append([]byte{0}, id...)
	upload = append(upload, 0, 1, byte(echo.Port>>8), byte(echo.Port), 1, 127, 0, 0, 1)
	upload = append(upload, data...)
	want := append([]byte{0, 0}, data...) // the answer starts with the version and no addons

	for round := range rounds {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		session := fmt.Sprintf("session-%d", round)
		start := make(chan struct{})
		var wg sync.WaitGroup

		responses := make([]*http.Response, downloads)
		for i := range downloads {
			wg.Go(func() {
				<-start
				response, err := send(ctx, http.MethodGet, session, nil)
				if err != nil {
					t.Errorf("round %d: download: %v", round, err)
					return
				}
				responses[i] = response
			})
		}
		// Many small packets out of order keep the queue busy while the downloads arrive.
		const packet = 16
		for seq := 0; seq*packet < len(upload); seq++ {
			wg.Go(func() {
				<-start
				chunk := upload[seq*packet : min(len(upload), (seq+1)*packet)]
				response, err := send(ctx, http.MethodPost, fmt.Sprintf("%s/%d", session, seq), chunk)
				if err != nil {
					t.Errorf("round %d: upload %d: %v", round, seq, err)
					return
				}
				_ = response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Errorf("round %d: upload %d: status %d", round, seq, response.StatusCode)
				}
			})
		}
		close(start)
		wg.Wait()

		var accepted []*http.Response
		for _, response := range responses {
			if response == nil {
				continue
			}
			defer response.Body.Close()
			switch response.StatusCode {
			case http.StatusOK:
				accepted = append(accepted, response)
			case http.StatusForbidden:
			default:
				t.Errorf("round %d: download: status %d", round, response.StatusCode)
			}
		}
		if len(accepted) != 1 {
			t.Errorf("round %d: %d downloads of one session were accepted, want 1", round, len(accepted))
		} else {
			got := make([]byte, len(want))
			if _, err := io.ReadFull(accepted[0].Body, got); err != nil {
				t.Errorf("round %d: read the accepted download: %v", round, err)
			} else if !bytes.Equal(got, want) {
				t.Errorf("round %d: the accepted download carried other data", round)
			}
		}
		cancel()
		if t.Failed() {
			t.FailNow()
		}
	}
}
