//go:build !js

package nodecheck

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/panel/httpheaders"
)

// The offline data of the panel, with which a node's address is compared in memory and which never leaves it. Nothing here puts an
// address into a URL or a body: DB-IP is a file that is fetched whole, the lists are fetched whole, the comparison is local.
//
// IP Geolocation by DB-IP (https://db-ip.com), the IP to Country Lite database, CC BY 4.0.

const (
	// DBIPURLFormat is the monthly file of DB-IP Lite Country (CC BY 4.0), the month as YYYY-MM.
	DBIPURLFormat = "https://download.db-ip.com/free/dbip-country-lite-%s.csv.gz"
	// TorExitsURL is the Tor Project's list of exit addresses, one per line.
	TorExitsURL = "https://check.torproject.org/torbulkexitlist"
	// SpamhausDROPv4URL and SpamhausDROPv6URL are Spamhaus's DROP lists, one JSON object per line.
	SpamhausDROPv4URL = "https://www.spamhaus.org/drop/drop_v4.json"
	SpamhausDROPv6URL = "https://www.spamhaus.org/drop/drop_v6.json"

	listMaxBytes = 4 << 20

	// The names the lists go by in a result.
	listTor  = "tor_exit"
	listDROP = "spamhaus_drop"
)

// dbipMaxBytes is the size cap of the download, dbipMaxText of what it unpacks to (the real file is some tens of MiB) and
// dbipMinRows the fewest rows a real file has (it has about five times as many; fewer is a broken or a cut one). They are
// variables for the tests.
var (
	dbipMaxBytes int64 = 64 << 20
	dbipMaxText  int64 = 512 << 20
	dbipMinRows        = 300_000
)

// dbipMaxLine bounds a row: two addresses and a country are under a hundred bytes.
const dbipMaxLine = 256

// listMaxAge is how old a list may be and still say that an address is not in it.
const listMaxAge = 7 * 24 * time.Hour

var dbipFile = regexp.MustCompile(`^dbip-country-lite-(\d{4}-\d{2})\.csv\.gz$`)

// geoURLs are the addresses of the data; a zero field takes the default (tests point them at a fake server).
type geoURLs struct {
	DBIP                   string // a format with one %s for the month
	TorExits, DROP4, DROP6 string
}

func (u geoURLs) withDefaults() geoURLs {
	if u.DBIP == "" {
		u.DBIP = DBIPURLFormat
	}
	if u.TorExits == "" {
		u.TorExits = TorExitsURL
	}
	if u.DROP4 == "" {
		u.DROP4 = SpamhausDROPv4URL
	}
	if u.DROP6 == "" {
		u.DROP6 = SpamhausDROPv6URL
	}
	return u
}

// geoData is DB-IP Lite Country on disk (read as a stream, no index in memory) and the reputation lists in memory.
type geoData struct {
	dir  string // <data dir>/geo
	hc   *http.Client
	urls geoURLs
	now  func() time.Time
	log  *slog.Logger

	mu      sync.RWMutex
	tor     map[netip.Addr]struct{}
	drop    []netip.Prefix
	torAt   time.Time
	dropAt  time.Time
	listsAt time.Time // the last attempt of the lists
	dbipAt  time.Time // the last attempt of the DB-IP file
}

func newGeoData(dir string, hc *http.Client, urls geoURLs, now func() time.Time, log *slog.Logger) *geoData {
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	hc = httpheaders.Redirects(hc, httpheaders.HTTPSOnly) // public files
	g := &geoData{dir: dir, hc: hc, urls: urls.withDefaults(), now: now, log: log}
	// A temporary file that is still here is a download the panel did not live through: it is removed, and the next try waits
	// a day like any other, so that whatever ended the process does not end it again at once.
	entries, _ := os.ReadDir(dir) // no directory: no entries
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".dbip-") && strings.HasSuffix(e.Name(), ".tmp") {
			_ = os.Remove(filepath.Join(dir, e.Name()))
			g.dbipAt = now()
		}
	}
	return g
}

// refresh brings the data up to date; every part fails alone and keeps what it had. It asks at most once in 24 hours, the lists for
// their daily copy and DB-IP for the file of the month it does not hold yet (the file itself changes monthly).
func (g *geoData) refresh(ctx context.Context) {
	if g == nil {
		return
	}
	now := g.now()
	g.mu.Lock()
	doDBIP := now.Sub(g.dbipAt) >= 24*time.Hour
	doLists := now.Sub(g.listsAt) >= 24*time.Hour
	if doDBIP {
		g.dbipAt = now
	}
	if doLists {
		g.listsAt = now
	}
	g.mu.Unlock()
	if doDBIP {
		if err := g.refreshDBIP(ctx, now); err != nil && ctx.Err() == nil {
			g.log.Warn("node checks: DB-IP file not updated", "code", "dbip_update_failed", "err", err)
		}
	}
	if doLists {
		g.refreshLists(ctx, now)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// DB-IP Lite Country

// currentDBIP is the newest valid file of the directory and its month.
func (g *geoData) currentDBIP() (path, month string) {
	entries, err := os.ReadDir(g.dir)
	if err != nil {
		return "", ""
	}
	for _, e := range entries {
		if m := dbipFile.FindStringSubmatch(e.Name()); m != nil && m[1] > month {
			path, month = filepath.Join(g.dir, e.Name()), m[1]
		}
	}
	return path, month
}

func (g *geoData) refreshDBIP(ctx context.Context, now time.Time) error {
	if g.dir == "" {
		return errors.New("no data directory")
	}
	_, have := g.currentDBIP()
	months := []string{now.UTC().Format("2006-01"), now.UTC().AddDate(0, -1, 0).Format("2006-01")}
	if have >= months[0] {
		return nil
	}
	var errs []error
	for _, month := range months {
		if have >= month {
			break // the file of last month is the one already held
		}
		if err := g.fetchDBIP(ctx, month); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", month, err))
			continue
		}
		return nil
	}
	return errors.Join(errs...)
}

// fetchDBIP downloads one month into a temporary file, checks it, and replaces the older files with it. Any failure leaves the files
// that were there.
func (g *geoData) fetchDBIP(ctx context.Context, month string) error {
	if err := os.MkdirAll(g.dir, 0o750); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(g.urls.DBIP, month), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", httpheaders.MistgateUserAgent)
	resp, err := g.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("request failed") // net/http puts the URL in its error: say nothing of it
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(g.dir, ".dbip-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, dbipMaxBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return errors.New("reading the file failed")
	case n > dbipMaxBytes:
		return errors.New("the file is larger than the size cap")
	}
	rows, err := countDBIPRows(ctx, tmp.Name())
	if err != nil {
		return err
	}
	if rows < dbipMinRows {
		return fmt.Errorf("only %d rows", rows)
	}
	final := filepath.Join(g.dir, "dbip-country-lite-"+month+".csv.gz")
	if err := os.Rename(tmp.Name(), final); err != nil {
		return err
	}
	entries, _ := os.ReadDir(g.dir)
	for _, e := range entries {
		if m := dbipFile.FindStringSubmatch(e.Name()); m != nil && m[1] < month {
			os.Remove(filepath.Join(g.dir, e.Name()))
		}
	}
	return nil
}

// countDBIPRows checks that the file is a gzip stream of well-formed rows (start, end, country) and counts them.
func countDBIPRows(ctx context.Context, path string) (int, error) {
	n := 0
	err := eachDBIPRow(ctx, path, func(start, end netip.Addr, _ string) bool {
		n++
		return true
	})
	return n, err
}

// eachDBIPRow streams the rows of a file; fn returns false to stop. A row that is not "address, address, XX" is an error of the file.
func eachDBIPRow(ctx context.Context, path string, fn func(start, end netip.Addr, country string) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return errors.New("not a gzip file")
	}
	defer zr.Close()
	// The rows have no comma inside a field, so a line is split as it is: a reader that holds one row, never the file.
	text := &io.LimitedReader{R: zr, N: dbipMaxText + 1}
	sc := bufio.NewScanner(text)
	sc.Buffer(make([]byte, dbipMaxLine), dbipMaxLine)
	i := 0
	for ; sc.Scan(); i++ {
		if i&0x3fff == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if text.N == 0 {
			break // the line in hand may be cut at the cap: the cap is what is wrong
		}
		if len(sc.Bytes()) == 0 {
			continue
		}
		rec := strings.Split(sc.Text(), ",")
		if len(rec) != 3 {
			return fmt.Errorf("row %d is not a row of the file", i+1)
		}
		for f := range rec {
			rec[f] = strings.Trim(rec[f], ` "`)
		}
		start, e1 := netip.ParseAddr(rec[0])
		end, e2 := netip.ParseAddr(rec[1])
		if e1 != nil || e2 != nil || len(rec[2]) != 2 {
			return fmt.Errorf("row %d is not a row of the file", i+1)
		}
		if !fn(start, end, strings.ToUpper(rec[2])) {
			return nil
		}
	}
	switch {
	case text.N == 0:
		return errors.New("the file unpacks past the size cap")
	case sc.Err() != nil:
		return fmt.Errorf("row %d is not a row of the file", i+1)
	}
	return nil
}

// countries looks the addresses up with one pass over the file and returns the country of each one it found. The second result
// is false when there is no file or it cannot be read: every address is then unanswered.
func (g *geoData) countries(ctx context.Context, addrs ...netip.Addr) (map[netip.Addr]string, bool) {
	out := map[netip.Addr]string{}
	if g == nil {
		return out, false
	}
	if len(addrs) == 0 {
		return out, true
	}
	path, _ := g.currentDBIP()
	if path == "" {
		return out, false
	}
	want := make([]netip.Addr, len(addrs))
	for i, a := range addrs {
		want[i] = a.Unmap()
	}
	err := eachDBIPRow(ctx, path, func(start, end netip.Addr, cc string) bool {
		for _, a := range want {
			if _, done := out[a]; !done && a.Is4() == start.Is4() && start.Compare(a) <= 0 && a.Compare(end) <= 0 {
				out[a] = cc
			}
		}
		return len(out) < len(want)
	})
	return out, err == nil
}

// ---------------------------------------------------------------------------------------------------------------------
// the reputation lists

func (g *geoData) refreshLists(ctx context.Context, now time.Time) {
	if tor, err := g.fetchList(ctx, g.urls.TorExits, parseTor); err != nil {
		if ctx.Err() == nil {
			g.log.Warn("node checks: Tor exit list not updated", "code", "tor_list_failed", "err", err)
		}
	} else {
		g.mu.Lock()
		g.tor, g.torAt = tor.(map[netip.Addr]struct{}), now
		g.mu.Unlock()
	}
	var all []netip.Prefix
	for _, u := range []string{g.urls.DROP4, g.urls.DROP6} {
		p, err := g.fetchList(ctx, u, parseDROP)
		if err != nil {
			if ctx.Err() == nil {
				g.log.Warn("node checks: Spamhaus DROP not updated", "code", "drop_list_failed", "err", err)
			}
			return // one list of the two is not a list: keep the pair that was loaded
		}
		all = append(all, p.([]netip.Prefix)...)
	}
	g.mu.Lock()
	g.drop, g.dropAt = all, now
	g.mu.Unlock()
}

func (g *geoData) fetchList(ctx context.Context, url string, parse func([]byte) (any, error)) (any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", httpheaders.MistgateUserAgent)
	resp, err := g.hc.Do(req)
	if err != nil {
		return nil, errors.New("request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, listMaxBytes+1))
	switch {
	case err != nil:
		return nil, errors.New("reading the list failed")
	case len(b) > listMaxBytes:
		return nil, errors.New("the list is larger than the size cap")
	}
	return parse(b)
}

// parseTor reads one address a line; a list with no address in it is not the list.
func parseTor(b []byte) (any, error) {
	set := map[netip.Addr]struct{}{}
	bad, total := 0, 0
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		total++
		if a, err := netip.ParseAddr(line); err == nil {
			set[a.Unmap()] = struct{}{}
		} else {
			bad++
		}
	}
	if len(set) == 0 || bad > 16+total/100 {
		return nil, fmt.Errorf("not a list of addresses: %d of %d lines are garbage", bad, total)
	}
	return set, nil
}

// parseDROP reads Spamhaus's JSON lines: {"cidr":"1.10.16.0/20",...}; the closing {"type":"metadata"} line has no cidr.
func parseDROP(b []byte) (any, error) {
	var out []netip.Prefix
	bad, total := 0, 0
	for _, line := range bytes.Split(b, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		total++
		var rec struct {
			CIDR string `json:"cidr"`
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &rec) != nil {
			bad++
			continue
		}
		if rec.CIDR == "" {
			continue
		}
		p, err := netip.ParsePrefix(rec.CIDR)
		if err != nil {
			bad++
			continue
		}
		out = append(out, p.Masked())
	}
	if len(out) == 0 || bad > 16+total/100 {
		return nil, fmt.Errorf("not a DROP list: %d of %d lines are garbage", bad, total)
	}
	return out, nil
}

// lists says which of the loaded lists hold the address. known: both lists are loaded and fresh, so that an address in none
// of them is clean; without that, an empty answer is no answer.
func (g *geoData) lists(a netip.Addr) (names []string, known bool) {
	if g == nil {
		return nil, false
	}
	a = a.Unmap()
	g.mu.RLock()
	defer g.mu.RUnlock()
	if _, ok := g.tor[a]; ok {
		names = append(names, listTor)
	}
	if slices.ContainsFunc(g.drop, func(p netip.Prefix) bool { return p.Contains(a) }) {
		names = append(names, listDROP)
	}
	now := g.now()
	return names, g.tor != nil && g.drop != nil && now.Sub(g.torAt) <= listMaxAge && now.Sub(g.dropAt) <= listMaxAge
}
