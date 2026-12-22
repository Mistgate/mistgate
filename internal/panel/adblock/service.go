//go:build !js

package adblock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mistgate/mistgate/internal/panel/httpheaders"
)

// FileName is the name the nodes fetch the built list under (internal/node/agent/blocklist.go).
const FileName = "mistgate-adblock-data-any"

const (
	checkEvery   = 10 * time.Minute
	refreshAfter = 24 * time.Hour // a stored copy older than this is downloaded again
	retryAfter   = time.Hour      // after a download that did not give a copy to use
	warnEvery    = 24 * time.Hour // the same failure is logged once in this time
	fetchTimeout = 2 * time.Minute
)

// sources are Hagezi Multi Normal and the AdGuard DNS filter, both GPL-3.0: downloaded while the panel runs, never shipped
// with Mistgate (NOTICE). The url is also what the built list names as the source, whichever address the copy came from.
var sources = [...]struct{ file, url, fallback string }{
	{"hagezi.txt", "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/multi.txt",
		"https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/adblock/multi.txt"},
	{"adguard.txt", "https://adguardteam.github.io/AdGuardSDNSFilter/Filters/filter.txt",
		"https://cdn.jsdelivr.net/gh/AdguardTeam/AdGuardSDNSFilter@gh-pages/Filters/filter.txt"},
}

// Config is what the Service needs. Needed, OwnNames, Publish and Dir are required.
type Config struct {
	Dir string // where the last good copy of each source is kept; its modification time is its age
	// Needed says whether any node has the resolver on. While none has, the panel downloads nothing.
	Needed func(context.Context) (bool, error)
	// OwnNames are the host names of the panel, the subscriptions and the nodes, without port or scheme (Build).
	OwnNames func(context.Context) ([]string, error)
	// Publish takes a newly built list and its digest. The list is not changed afterwards.
	Publish    func(list []byte, sha256 string)
	HTTPClient *http.Client // default: a client with a timeout
	Now        func() time.Time
	Log        *slog.Logger
}

// Service keeps the built list up to date. It runs in one goroutine (Run) and keeps no parsed list between two builds.
type Service struct {
	cfg    Config
	sha    string   // of the published list, "" before the first one
	own    []string // the own names of the published list
	retry  [len(sources)]time.Time
	warned map[string]time.Time
}

func New(cfg Config) *Service {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: fetchTimeout}
	}
	cfg.HTTPClient = httpheaders.Redirects(cfg.HTTPClient, httpheaders.HTTPSOnly) // public lists
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{cfg: cfg, warned: map[string]time.Time{}}
}

// Run checks the lists at the start and then every 10 minutes until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		s.check(ctx)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

// check downloads the sources that are due and builds the list again when a source or an own name changed. Whatever fails,
// the published list and the stored copies stay.
func (s *Service) check(ctx context.Context) {
	needed, err := s.cfg.Needed(ctx)
	if err != nil {
		s.warn(ctx, "nodes", "adblock_nodes_read_failed", "ad block lists: cannot read the nodes", err)
		return
	}
	if !needed {
		return
	}
	// Without them the list could block the panel or a node: no list is built until they can be read.
	own, err := s.cfg.OwnNames(ctx)
	if err != nil {
		s.warn(ctx, "names", "adblock_own_names_failed", "ad block lists: cannot read the panel's own names", err)
		return
	}
	now := s.cfg.Now()
	changed := s.sha == "" || !slices.Equal(own, s.own)
	if !changed && !s.anyDue(now) {
		return
	}

	var lists []*List
	var fresh [len(sources)][]byte // the downloads, stored only once a list has been built with them
	downloaded := false
	for i := range sources {
		old, age := s.stored(ctx, i, now)
		if !now.Before(s.retry[i]) && (old == nil || age > refreshAfter) {
			data, l, err := s.download(ctx, i, old, age)
			if err != nil {
				s.retry[i] = now.Add(retryAfter)
				s.warn(ctx, sources[i].file, "adblock_list_update_failed", "ad block list not updated", err)
			} else {
				old, fresh[i], downloaded = l, data, true
			}
		}
		if old != nil {
			lists = append(lists, old)
		}
	}
	if len(lists) == 0 || !changed && !downloaded {
		return
	}
	out, err := Build(lists, own)
	if err != nil {
		for i := range fresh {
			if fresh[i] != nil {
				s.retry[i] = now.Add(retryAfter)
			}
		}
		s.warn(ctx, "build", "adblock_list_build_failed", "ad block list not built", err)
		return
	}
	for i := range fresh {
		if fresh[i] == nil {
			continue
		}
		if err := s.store(i, fresh[i], now); err != nil {
			s.retry[i] = now.Add(retryAfter)
			s.warn(ctx, sources[i].file, "adblock_list_store_failed", "ad block list copy not stored", err)
		}
	}
	s.own = own
	sum := sha256.Sum256(out)
	if sha := hex.EncodeToString(sum[:]); sha != s.sha {
		s.sha = sha
		s.cfg.Publish(out, sha)
		s.cfg.Log.Info("ad block list built", "bytes", len(out), "sources", len(lists))
	}
}

func (s *Service) path(i int) string { return filepath.Join(s.cfg.Dir, sources[i].file) }

// anyDue says whether a source is to be downloaded now.
func (s *Service) anyDue(now time.Time) bool {
	for i := range sources {
		if now.Before(s.retry[i]) {
			continue
		}
		if fi, err := os.Stat(s.path(i)); err != nil || now.Sub(fi.ModTime()) > refreshAfter {
			return true
		}
	}
	return false
}

// stored is the last good copy of a source and its age. A nil list means that there is none.
func (s *Service) stored(ctx context.Context, i int, now time.Time) (*List, time.Duration) {
	var l *List
	var fi fs.FileInfo
	f, err := os.Open(s.path(i))
	if err == nil {
		defer f.Close()
		if fi, err = f.Stat(); err == nil {
			l, err = Parse(sources[i].url, f)
		}
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.warn(ctx, sources[i].file, "adblock_copy_unreadable", "ad block list copy unusable", err)
		}
		return nil, 0
	}
	return l, now.Sub(fi.ModTime())
}

func (s *Service) store(i int, data []byte, now time.Time) error {
	if err := os.MkdirAll(s.cfg.Dir, 0o700); err != nil {
		return err
	}
	tmp := s.path(i) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chtimes(tmp, now, now); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(i))
}

// download gets a source from its address and, failing that, from the fallback. A copy that does not parse, or that shrank
// too much against the stored one (KeepOld), is a failure like any other.
func (s *Service) download(ctx context.Context, i int, old *List, age time.Duration) ([]byte, *List, error) {
	var errs []error
	for _, url := range []string{sources[i].url, sources[i].fallback} {
		data, err := s.get(ctx, url)
		if err == nil {
			var l *List
			if l, err = Parse(sources[i].url, bytes.NewReader(data)); err == nil {
				if old == nil || !KeepOld(old.Blocking, l.Blocking, age) {
					return data, l, nil
				}
				err = fmt.Errorf("adblock: %d blocked names, the stored copy has %d", l.Blocking, old.Blocking)
			}
		}
		errs = append(errs, err)
	}
	return nil, nil, errors.Join(errs...)
}

// get downloads one public file. The request says nothing about this panel: no header of ours, no cookie, no query. The
// transport unpacks a compressed answer, so the limit is on the unpacked bytes; Parse refuses what reaches past it.
func (s *Service) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("adblock: status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSource+1))
}

// warn logs a failure, at most once a day for each code and subject. No site name of a list goes into the log.
func (s *Service) warn(ctx context.Context, subject, code, msg string, err error) {
	if ctx.Err() != nil {
		return // the panel is stopping
	}
	now, key := s.cfg.Now(), code+" "+subject
	if at, ok := s.warned[key]; ok && now.Sub(at) < warnEvery {
		return
	}
	s.warned[key] = now
	if errors.Is(err, errCanary) {
		err = errCanary // the whole text names the site
	}
	s.cfg.Log.Warn(msg, "code", code, "subject", subject, "err", err)
}
