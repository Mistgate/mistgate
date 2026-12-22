package subs

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// largeRig serves tokA a list that is over largeAnswerBytes plain and far below it packed; every request starts a new day, so the
// once-a-day rule never hides an event another request would have written.
func largeRig(t *testing.T) (r *rig, request func(method, token, ua, encoding string) (*httptest.ResponseRecorder, *store.EventRow)) {
	r = newRig(t, func(c *Config) {
		c.MaxPerHour = -1
		c.AfterResponse = func(f func()) { f() }
	})
	r.src.set(tokA, access.SubView{UserID: "usr_a", UserName: "alice", Status: access.StatusActive, Lines: []string{strings.Repeat("example", 4000)}})
	return r, func(method, token, ua, encoding string) (*httptest.ResponseRecorder, *store.EventRow) {
		r.now = r.now.Add(24 * time.Hour)
		return r.large(method, token, ua, encoding)
	}
}

// large makes a request now and returns the event it wrote, nil for none.
func (r *rig) large(method, token, ua, encoding string) (*httptest.ResponseRecorder, *store.EventRow) {
	req := httptest.NewRequest(method, "/"+token, nil)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept-Encoding", encoding)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	select {
	case e := <-r.ev.ch:
		return rec, &e
	default:
		return rec, nil
	}
}

func TestListIsPackedForAppsThatAcceptIt(t *testing.T) {
	_, request := largeRig(t)
	plain, _ := request("GET", tokA, "Happ", "")
	packed, _ := request("GET", tokA, "Happ", "gzip")
	refused, _ := request("GET", tokA, "Happ", "gzip;q=0")
	if packed.Header().Get("Content-Encoding") != "gzip" || plain.Header().Get("Content-Encoding") != "" || refused.Header().Get("Content-Encoding") != "" {
		t.Fatal("the list is packed for an app that does not accept it, or not packed for one that does")
	}
	for _, rec := range []*httptest.ResponseRecorder{plain, packed, refused} {
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Fatalf("Vary: %q", rec.Header().Get("Vary"))
		}
	}
	zr, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(zr); err != nil || !bytes.Equal(body, plain.Body.Bytes()) || !bytes.Equal(body, refused.Body.Bytes()) {
		t.Fatalf("the packed list differs from the plain one: %v", err)
	}
}

// The event is about what an app was really sent: its size on the wire, for a GET, and not for a browser or a HEAD.
func TestLargeAnswerEvent(t *testing.T) {
	r, request := largeRig(t)
	for _, c := range []struct {
		name, method, token, ua, encoding string
		want                              bool
	}{
		{"plain", "GET", tokA, "Happ", "", true},
		{"gzip refused", "GET", tokA, "Happ", "gzip;q=0", true},
		{"packed, small on the wire", "GET", tokA, "Happ", "gzip", false},
		{"HEAD", "HEAD", tokA, "Happ", "", false},
		{"browser", "GET", tokA, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36", "", false},
		{"small list", "GET", tokB, "Happ", "", false},
	} {
		rec, e := request(c.method, c.token, c.ua, c.encoding)
		if (e != nil) != c.want {
			t.Errorf("%s: event %+v, want one: %v", c.name, e, c.want)
		}
		if e == nil {
			continue
		}
		size := len("HTTP/1.1 200 OK\r\n") + rec.Body.Len()
		for name, values := range rec.Result().Header {
			for _, value := range values {
				size += len(name) + len(value) + 4
			}
		}
		if e.UserID != "usr_a" || e.Params["format"] != "list" || e.Params["gzip"] != "false" || e.Params["bytes"] != strconv.Itoa(size) {
			t.Errorf("%s: event %+v, want %d bytes", c.name, e, size)
		}
	}

	// The day's second answer does not go to the store at all.
	if _, e := request("GET", tokA, "Happ", ""); e == nil {
		t.Fatal("no event on a new day")
	}
	if _, e := r.large("GET", tokA, "Happ", ""); e != nil {
		t.Fatal("a second event on the same day")
	}
}
