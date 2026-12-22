package cheburcheck

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// The token is in the URL: a redirect to another host is not followed, so that host learns nothing.
func TestRedirectStaysOnTheHost(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusFound)
	}))
	defer site.Close()
	e := newEnv(t, 0)
	c := &client{hc: e.svc.cfg.HTTPClient, base: site.URL}
	c.hc.Transport = site.Client().Transport
	if _, err := c.probe(context.Background(), "c1", testToken); err == nil {
		t.Error("a redirect to another host is read as an answer")
	}
	if hits.Load() != 0 {
		t.Error("the other host was asked")
	}
}

// A probe that is heard twice is one voice, and its last result stands.
func TestOneProbeIsOneVoice(t *testing.T) {
	c := &client{base: "http://cheburcheck.invalid", hc: &http.Client{Transport: cheburRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := "event: result\ndata: {\"probe_id\":17,\"verdicts\":[\"tspu_block\"]}\n\n" +
			"event: result\ndata: {\"probe_id\":17,\"verdicts\":[\"ok\"]}\n\n" +
			"event: done\ndata: {\"status\":\"done\"}\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	run, err := c.probe(context.Background(), "c1", "")
	if err != nil || len(run.Results) != 1 || len(run.Results[0].Verdicts) != 1 || run.Results[0].Verdicts[0] != "ok" {
		t.Fatalf("results = %+v err %v", run.Results, err)
	}
}
