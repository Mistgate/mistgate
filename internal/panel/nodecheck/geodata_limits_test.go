//go:build !js

package nodecheck

import (
	"bytes"
	"compress/gzip"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A file is read a row at a time and only so far, whatever it unpacks to.
func TestDBIPFileUnpackedIsBounded(t *testing.T) {
	rows := strings.Repeat("203.0.113.0,203.0.113.255,FR\n", 3000)
	for name, tc := range map[string]struct {
		text string
		max  int64
		want string
	}{
		"a line without an end": {text: rows + strings.Repeat("a", 8<<20), want: "is not a row"},
		"a row padded far out":  {text: rows + "203.0.113.0," + strings.Repeat(" ", 1000) + "203.0.113.255,FR\n", want: "is not a row"},
		"a long quoted field":   {text: rows + `"` + strings.Repeat("\n", 100) + strings.Repeat("a", 1000), want: "is not a row"},
		"past the size cap":     {text: rows, max: 1000, want: "unpacks past the size cap"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newRegionEnv(t)
			before := geoFiles(t, e)
			if tc.max != 0 {
				old := dbipMaxText
				dbipMaxText = tc.max
				t.Cleanup(func() { dbipMaxText = old })
			}
			e.dbip = gzipped(t, tc.text)
			e.advance(40 * 24 * time.Hour)
			e.svc.geo.refresh(e.ctx)
			if got := geoFiles(t, e); !slices.Equal(got, before) {
				t.Errorf("files = %v, before %v", got, before)
			}
			if !strings.Contains(e.logs.String(), tc.want) {
				t.Errorf("the log does not say %q: %s", tc.want, e.logs.String())
			}
		})
	}
}

// A temporary file left by a panel that died is removed at the start, and the download waits a day before it is tried again.
func TestDBIPLeftoverOfADeadDownload(t *testing.T) {
	e := newRegionEnv(t)
	month := e.clock().UTC().Format("2006-01")
	e.advance(40 * 24 * time.Hour)
	stale := filepath.Join(e.dir, "geo", ".dbip-123.tmp")
	if err := os.WriteFile(stale, []byte("cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.svc = e.newService() // the panel after the crash
	if got := geoFiles(t, e); !slices.Equal(got, []string{"dbip-country-lite-" + month + ".csv.gz"}) {
		t.Fatalf("files after the start = %v (the leftover stays, or the download was tried at once)", got)
	}
	e.advance(25 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	if got := geoFiles(t, e); len(got) != 1 || !strings.Contains(got[0], e.clock().UTC().Format("2006-01")) {
		t.Errorf("a day later the new month is not there: %v", got)
	}
}

// "In none of the lists" is said only with both lists loaded and fresh.
func TestAListThatIsNotThereIsNotClean(t *testing.T) {
	e := newRegionEnv(t)
	in, out := netip.MustParseAddr("192.0.2.55"), netip.MustParseAddr("203.0.113.1")
	if names, known := e.svc.geo.lists(out); !known || len(names) != 0 {
		t.Fatalf("both lists loaded: %v %v", names, known)
	}
	e.drop4 = []byte("<html>down</html>")
	e.advance(8 * 24 * time.Hour)
	e.svc.geo.refresh(e.ctx)
	if names, known := e.svc.geo.lists(out); known || len(names) != 0 {
		t.Errorf("a week old DROP list still says clean: %v %v", names, known)
	}
	if names, known := e.svc.geo.lists(in); known || !slices.Equal(names, []string{"spamhaus_drop"}) {
		t.Errorf("a hit of the old list is lost: %v %v", names, known)
	}
	e.svc = e.newService() // a start with DROP down: it never loads
	if _, known := e.svc.geo.lists(out); known {
		t.Error("a list that never loaded says clean")
	}
	e.runBoth("nod_1", "schedule")
	if rep := e.get("nod_1").Results[0].Reputation; !rep.ListsUnknown || rep.ListsMatched != 0 {
		t.Errorf("the answer does not say that the lists are unknown: %+v", rep)
	}
}
