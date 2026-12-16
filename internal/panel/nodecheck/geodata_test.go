//go:build !js

package nodecheck

import (
	"bytes"
	"compress/gzip"
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func geoFiles(t *testing.T, e *regionEnv) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(e.dir, "geo"))
	var out []string
	for _, f := range ents {
		out = append(out, f.Name())
	}
	slices.Sort(out)
	return out
}

func lookup(e *regionEnv, a string) (string, bool) {
	m, ok := e.svc.geo.countries(e.ctx, netip.MustParseAddr(a))
	return m[netip.MustParseAddr(a)], ok
}

func TestDBIPFileIsDownloadedChecked_AndFound(t *testing.T) {
	e := newRegionEnv(t)
	files := geoFiles(t, e)
	month := e.clock().UTC().Format("2006-01")
	if len(files) != 1 || files[0] != "dbip-country-lite-"+month+".csv.gz" {
		t.Fatalf("files = %v", files)
	}
	if c, ok := lookup(e, egressAddr); c != "NL" || !ok {
		t.Errorf("lookup = %q %v", c, ok)
	}
	if c, ok := lookup(e, "198.51.100.9"); c != "" || !ok {
		t.Errorf("an address in no row: %q %v", c, ok)
	}
	// several addresses in one pass
	m, ok := e.svc.geo.countries(e.ctx, netip.MustParseAddr(egressAddr), netip.MustParseAddr("10.0.1.5"), netip.MustParseAddr("2001:db8::1"))
	if !ok || m[netip.MustParseAddr(egressAddr)] != "NL" || m[netip.MustParseAddr("10.0.1.5")] != "DE" || len(m) != 2 {
		t.Errorf("batch = %v %v", m, ok)
	}
	// the file of this month is held: no new download within the month
	e.dbipStatus = http.StatusInternalServerError
	e.advance(25 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	if strings.Contains(e.logs.String(), "dbip_update_failed") {
		t.Errorf("a download was tried with the month's file in place: %s", e.logs.String())
	}
}

func TestDBIPFailedDownloadsKeepTheOldFile(t *testing.T) {
	small := func() []byte { return dbipFileFor(map[string]string{"203.0.113.0": "FR"}, 0) } // far under the row minimum
	huge := bytes.Repeat([]byte("x"), 2000)
	var notGzip = []byte("<html>not a gzip file</html>")
	var cut []byte
	{
		full := dbipFileFor(map[string]string{"203.0.113.0": "FR"}, 5)
		cut = full[:len(full)/2]
	}
	var badRow bytes.Buffer
	{
		zw := gzip.NewWriter(&badRow)
		for i := 0; i < 3000; i++ {
			zw.Write([]byte("10.0.0.0,10.0.0.255,DE\n"))
		}
		zw.Write([]byte("not,a,row\n"))
		zw.Close()
	}
	cases := map[string]struct {
		body   func() []byte
		status int
		max    int64
	}{
		"not gzip":     {body: func() []byte { return notGzip }},
		"cut gzip":     {body: func() []byte { return cut }},
		"too few rows": {body: small},
		"a bad row":    {body: func() []byte { return badRow.Bytes() }},
		"too large":    {body: func() []byte { return huge }, max: 1000},
		"server error": {body: func() []byte { return nil }, status: http.StatusInternalServerError},
		"not found":    {body: func() []byte { return nil }, status: http.StatusNotFound},
		"empty answer": {body: func() []byte { return nil }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newRegionEnv(t)
			before := geoFiles(t, e)
			if len(before) != 1 {
				t.Fatalf("setup: %v", before)
			}
			e.dbip = tc.body()
			if tc.status != 0 {
				e.dbipStatus = tc.status
			}
			if tc.max != 0 {
				old := dbipMaxBytes
				dbipMaxBytes = tc.max
				t.Cleanup(func() { dbipMaxBytes = old })
			}
			e.advance(40 * 24 * time.Hour) // the next month: a new file is asked for
			e.svc.geo.refresh(e.ctx)
			if got := geoFiles(t, e); !slices.Equal(got, before) {
				t.Errorf("files after the failed download = %v, before %v (no temporary file may stay)", got, before)
			}
			if c, ok := lookup(e, egressAddr); c != "NL" || !ok {
				t.Errorf("the old file is not used: %q %v", c, ok)
			}
			if !strings.Contains(e.logs.String(), "dbip_update_failed") {
				t.Errorf("a failed download is not logged")
			}
		})
	}
}

func TestDBIPNewMonthReplacesTheOldFile(t *testing.T) {
	e := newRegionEnv(t)
	e.dbip = dbipFileFor(map[string]string{"203.0.113.0": "FR"}, 5)
	e.advance(40 * 24 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	files := geoFiles(t, e)
	if len(files) != 1 || !strings.Contains(files[0], e.clock().UTC().Format("2006-01")) {
		t.Fatalf("files = %v", files)
	}
	if c, _ := lookup(e, egressAddr); c != "FR" {
		t.Errorf("lookup = %q", c)
	}
}

func TestDBIPFallsBackToLastMonthWhenThisOneIsNotOutYet(t *testing.T) {
	e := newRegionEnv(t) // a service with no file yet
	e.dir = t.TempDir()
	e.dbipMissing = e.clock().UTC().Format("2006-01")
	e.svc = e.newService()
	files := geoFiles(t, e)
	last := e.clock().UTC().AddDate(0, -1, 0).Format("2006-01")
	if len(files) != 1 || !strings.Contains(files[0], last) {
		t.Fatalf("files = %v, want the file of %s", files, last)
	}
}

func TestDownloadErrorsNameNoURL(t *testing.T) {
	e := newRegionEnv(t)
	e.web.Close()
	e.advance(40 * 24 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	log := e.logs.String()
	if !strings.Contains(log, "dbip_update_failed") || !strings.Contains(log, "tor_list_failed") {
		t.Fatalf("log = %s", log)
	}
	if strings.Contains(log, "127.0.0.1") || strings.Contains(log, "http://") {
		t.Errorf("an error carries a URL: %s", log)
	}
}

func TestListsKeepTheLastGoodCopy(t *testing.T) {
	e := newRegionEnv(t)
	names, known := e.svc.geo.lists(netip.MustParseAddr("198.51.100.1"))
	if !known || !slices.Equal(names, []string{"tor_exit"}) {
		t.Fatalf("lists = %v %v", names, known)
	}
	// a Tor list that is not a list, and a DROP list of which one half is gone
	e.tor = []byte("<html>blocked</html>\n<p>no</p>")
	e.drop6 = []byte("garbage")
	e.advance(25 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	if names, _ := e.svc.geo.lists(netip.MustParseAddr("198.51.100.1")); !slices.Equal(names, []string{"tor_exit"}) {
		t.Errorf("a bad Tor list replaced the good one: %v", names)
	}
	if names, _ := e.svc.geo.lists(netip.MustParseAddr("192.0.2.5")); !slices.Equal(names, []string{"spamhaus_drop"}) {
		t.Errorf("a bad half replaced the DROP lists: %v", names)
	}
	if names, _ := e.svc.geo.lists(netip.MustParseAddr("2001:db8::1")); !slices.Equal(names, []string{"spamhaus_drop"}) {
		t.Errorf("the IPv6 DROP list was lost: %v", names)
	}
	// a list that is a size over the cap is refused
	e.tor = bytes.Repeat([]byte("198.51.100.200\n"), listMaxBytes/10)
	e.advance(25 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	if names, _ := e.svc.geo.lists(netip.MustParseAddr("198.51.100.200")); len(names) != 0 {
		t.Errorf("an oversize list was taken: %v", names)
	}
	// no data at all: nothing is known
	empty := newGeoData("", nil, geoURLs{}, e.clock, slog.New(slog.DiscardHandler))
	if names, known := empty.lists(netip.MustParseAddr("198.51.100.1")); known || len(names) != 0 {
		t.Errorf("an empty geoData claims %v %v", names, known)
	}
}

func TestListParsers(t *testing.T) {
	if _, err := parseTor([]byte("")); err == nil {
		t.Error("an empty Tor list was accepted")
	}
	if v, err := parseTor([]byte("# comment\n198.51.100.1\n\n2001:db8::5\n  198.51.100.2  \n::ffff:198.51.100.3\n")); err != nil || len(v.(map[netip.Addr]struct{})) != 4 {
		t.Errorf("parseTor = %v %v", v, err)
	}
	v, err := parseDROP([]byte(`{"cidr":"192.0.2.0/24","sblid":"SBL1","rir":"x"}` + "\n" + `{"cidr":"2001:db8::/32","sblid":"SBL2"}` + "\n" + `{"type":"metadata","timestamp":1,"size":2}` + "\n"))
	if err != nil || len(v.([]netip.Prefix)) != 2 {
		t.Errorf("parseDROP = %v %v", v, err)
	}
	if _, err := parseDROP([]byte(`{"type":"metadata"}`)); err == nil {
		t.Error("a DROP list with no prefix was accepted")
	}
	if _, err := parseDROP([]byte("<html>\n<html>\n")); err == nil {
		t.Error("garbage was accepted as a DROP list")
	}
}

func TestLookupStopsOnCancelAndMissingFile(t *testing.T) {
	e := newRegionEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	cancel()
	if m, ok := e.svc.geo.countries(ctx, netip.MustParseAddr("10.0.0.1")); ok || len(m) != 0 {
		t.Errorf("a cancelled lookup: %v %v", m, ok)
	}
	none := newGeoData(t.TempDir(), nil, geoURLs{}, e.clock, slog.New(slog.DiscardHandler))
	if _, ok := none.countries(e.ctx, netip.MustParseAddr("10.0.0.1")); ok {
		t.Error("a lookup with no file claims an answer")
	}
	var nilGeo *geoData
	if _, ok := nilGeo.countries(e.ctx, netip.MustParseAddr("10.0.0.1")); ok {
		t.Error("a nil geoData claims an answer")
	}
	nilGeo.refresh(e.ctx) // must not panic
}
