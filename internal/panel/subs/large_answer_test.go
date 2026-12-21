package subs

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func TestListCompressionAndLargeEvent(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.MaxPerHour = -1
		c.AfterResponse = func(f func()) { f() }
		c.MinInterval = time.Minute
	})
	r.src.set(tokA, access.SubView{UserName: "alice", Status: access.StatusActive, Lines: []string{strings.Repeat("example", 4000)}})
	request := func(method, token, ua, encoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/"+token, nil)
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept-Encoding", encoding)
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		return rec
	}
	noEvent := func() {
		t.Helper()
		select {
		case e := <-r.ev.ch:
			t.Fatalf("unexpected event: %+v", e)
		default:
		}
	}
	zipped := request("GET", tokA, "Happ", "gzip")
	if zipped.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(zipped.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("gzip headers: %v", zipped.Header())
	}
	noEvent()
	zr, err := gzip.NewReader(bytes.NewReader(zipped.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	unzipped, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	zr.Close()
	if len(unzipped) <= largeAnswerBytes || zipped.Body.Len() >= largeAnswerBytes {
		t.Fatal("fixture does not cross the compression threshold")
	}
	plain := request("GET", tokA, "Happ", "")
	if plain.Header().Get("Content-Encoding") != "" || !bytes.Equal(unzipped, plain.Body.Bytes()) || !strings.Contains(plain.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatal("plain response differs")
	}
	var e store.EventRow
	select {
	case e = <-r.ev.ch:
	default:
		t.Fatal("missing event")
	}
	expected := 17 + plain.Body.Len()
	for name, values := range plain.Result().Header {
		for _, value := range values {
			expected += len(name) + len(value) + 4
		}
	}
	if e.Code != EventSubscriptionLarge || e.Severity != 2 || e.Source != "panel" || e.Params["user"] != "alice" || e.Params["format"] != "list" || e.Params["bytes"] != strconv.Itoa(expected) || e.Params["gzip"] != "false" {
		t.Fatalf("event: %+v, expected bytes %d", e, expected)
	}
	if strings.Contains(fmt.Sprint(e.Params), tokA) {
		t.Fatal("token in event")
	}
	zero := request("GET", tokA, "Happ", "gzip;q=0")
	if zero.Header().Get("Content-Encoding") != "" || !bytes.Equal(zero.Body.Bytes(), plain.Body.Bytes()) {
		t.Fatal("q=0 response differs")
	}
	noEvent()
	request("HEAD", tokA, "Happ", "")
	noEvent()
	request("GET", tokA, "Mozilla/5.0", "")
	noEvent()
	request("GET", tokB, "Happ", "")
	noEvent()
	r.now = r.now.Add(24 * time.Hour)
	request("GET", tokA, "Happ", "")
	select {
	case <-r.ev.ch:
	default:
		t.Fatal("missing next-day event")
	}
}
