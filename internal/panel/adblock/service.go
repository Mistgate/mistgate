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
	"runtime/debug"
	"slices"
	"time"

	"github.com/mistgate/mistgate/internal/panel/httpheaders"
)

const (
	checkEvery   = 10 * time.Minute
	refreshAfter = 24 * time.Hour // a stored copy older than this is downloaded again
	alignAfter   = 12 * time.Hour // when one source is downloaded, a copy of another older than this goes with it
	retryAfter   = time.Hour      // after a failed download; a copy that does not pass doubles its pause, up to refreshAfter
	warnEvery    = 24 * time.Hour // the same failure is logged once in this time
	fetchTimeout = 2 * time.Minute
	reloadPause  = 3 * time.Second // after a Reload, so that saves in a row make one list
)

// sources are Hagezi Multi Normal and the AdGuard DNS filter, both GPL-3.0: downloaded while the panel runs, never shipped
// with Mistgate (NOTICE). The url is also what the built list names as the source, whichever address the copy came from.
var sources = [...]struct{ file, url, fallback string }{
	{"hagezi.txt", "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/multi.txt",
		"https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/adblock/multi.txt"},
	{"adguard.txt", "https://adguardteam.github.io/AdGuardSDNSFilter/Filters/filter.txt",
		"https://cdn.jsdelivr.net/gh/AdguardTeam/AdGuardSDNSFilter@gh-pages/Filters/filter.txt"},
}

// Config is what the Service needs. Needed, OwnNames, Rules, Publish and Dir are required.
type Config struct {
	Dir string // where the last good copy of each source is kept; its modification time is its age
	// Needed says whether any node can use the list. While none can, the panel downloads nothing.
	Needed func(context.Context) (bool, error)
	// OwnNames are the host names of the panel, the subscriptions and the nodes, without port or scheme (Build).
	OwnNames func(context.Context) ([]string, error)
	// Rules are the owner's own rules (Build). Reload says that they changed.
	Rules func(context.Context) (Rules, error)
	// Publish takes a newly built list. The list is not changed afterwards.
	Publish    func(list []byte)
	HTTPClient *http.Client // default: a client with a timeout
	Now        func() time.Time
	Log        *slog.Logger
}

// Service keeps the built list up to date. It runs in one goroutine (Run) and keeps no parsed list between two builds.
type Service struct {
	cfg    Config
	sha    string   // of the published list, "" before the first one
	own    []string // the own names of the published list
	rules  Rules    // the owner's rules of the published list
	src    [len(sources)]sourceState
	warned map[string]time.Time
	reload chan struct{}
	settle func(context.Context) // the pause after a Reload; a test holds it
}

// sourceState is what is remembered of a source between two checks.
type sourceState struct {
	blocking int           // names the stored copy blocks, 0 = not known: what KeepOld compares with
	retry    time.Time     // set while a download is owed after a failure
	pause    time.Duration // the last pause after a copy that did not pass
}

// download is a copy that passed its checks and is not stored yet.
type download struct {
	data []byte
	list *List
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
	settle := func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-time.After(reloadPause):
		}
	}
	return &Service{cfg: cfg, warned: map[string]time.Time{}, reload: make(chan struct{}, 1), settle: settle}
}

// Reload makes Run check in a few seconds instead of at its next turn: the owner's rules changed. It may be called from
// any goroutine and never waits.
func (s *Service) Reload() {
	select {
	case s.reload <- struct{}{}:
	default: // a check is owed already
	}
}

// Run checks the lists at the start, then every 10 minutes and shortly after a Reload, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		s.check(ctx)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-s.reload:
			// Every new list is a download of megabytes by every node: what is saved during the pause goes into this one.
			s.settle(ctx)
			select {
			case <-s.reload:
			default:
			}
		}
	}
}

// check downloads the sources that are due and builds the list again when a source, an own name or a rule of the owner
// changed. Whatever fails, the published list and the stored copies stay.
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
	rules, err := s.cfg.Rules(ctx)
	if err != nil {
		s.warn(ctx, "rules", "adblock_rules_read_failed", "ad block lists: cannot read the owner's rules", err)
		return
	}
	now := s.cfg.Now()
	changed := s.sha == "" || !slices.Equal(own, s.own) || !slices.Equal(rules.Block, s.rules.Block) || !slices.Equal(rules.Allow, s.rules.Allow)
	due := s.due(now)
	if !changed && due == [len(sources)]bool{} {
		return
	}
	s.update(ctx, now, own, rules, changed, due)
	// Lists of hundreds of thousands of names are garbage now; an idle panel would hold their memory for minutes.
	debug.FreeOSMemory()
}

// due says which sources are to be downloaded now: one whose retry time has come, or, with none owed, one whose copy is
// missing or older than a day. When one is, another that is more than half a day old goes with it: apart, they would
// change the list twice a day.
func (s *Service) due(now time.Time) (due [len(sources)]bool) {
	var age [len(sources)]time.Duration
	one := false
	for i := range sources {
		fi, err := os.Stat(s.path(i))
		if err == nil {
			age[i] = now.Sub(fi.ModTime())
		}
		if retry := s.src[i].retry; !retry.IsZero() {
			due[i] = !now.Before(retry) // however new a copy on disk looks: it did not serve
		} else {
			due[i] = err != nil || age[i] > refreshAfter
			one = one || due[i] // not for a retry: a source that is down would pull the other one every 12 hours
		}
	}
	for i := range sources {
		due[i] = due[i] || one && s.src[i].retry.IsZero() && age[i] > alignAfter
	}
	return due
}

// update downloads what is due and, when there is something new, builds, stores and publishes.
func (s *Service) update(ctx context.Context, now time.Time, own []string, rules Rules, changed bool, due [len(sources)]bool) {
	var fresh [len(sources)]download // stored only once a list has been built with them
	var tried [len(sources)]bool
	got := false
	fetch := func(i int) {
		tried[i] = true
		d, refused, err := s.download(ctx, i, now)
		if err != nil {
			if refused {
				s.backOff(i, now)
			} else {
				s.src[i].retry = now.Add(retryAfter)
			}
			s.warn(ctx, sources[i].file, "adblock_list_update_failed", "ad block list not updated", err)
			return
		}
		fresh[i], got = d, true
	}
	// All downloads come before any stored copy is read: with no network and nothing changed, none is parsed.
	for i := range sources {
		if due[i] {
			fetch(i)
		}
	}
	if !changed && !got {
		return
	}
	var lists []*List
	for i := range sources {
		l := fresh[i].list
		if l == nil {
			// A copy that cannot be read although it looks new is found only here.
			if l = s.stored(ctx, i); l == nil && !tried[i] && !now.Before(s.src[i].retry) {
				fetch(i)
				l = fresh[i].list
			}
		}
		if l != nil {
			lists = append(lists, l)
		}
	}
	// Without a single source nothing is published, the owner's rules neither: a list of those alone would replace the full
	// list the nodes hold, as after a restore of a backup where the lists cannot be downloaded. The rules take effect with
	// the first source.
	if len(lists) == 0 {
		return
	}
	out, err := Build(lists, rules, own)
	if err != nil {
		// ponytail: a list that cannot be built holds back both new copies, also when only one of them is at fault. Building
		// with one new and one stored copy would tell which; do that if it ever happens.
		for i := range fresh {
			if fresh[i].list != nil {
				s.backOff(i, now)
			}
		}
		s.warn(ctx, "build", "adblock_list_build_failed", "ad block list not built", err)
		return
	}
	for i := range fresh {
		if fresh[i].list == nil {
			continue
		}
		if err := s.store(i, fresh[i].data, now); err != nil {
			s.src[i].retry = now.Add(retryAfter)
			s.warn(ctx, sources[i].file, "adblock_list_store_failed", "ad block list copy not stored", err)
			continue
		}
		s.src[i] = sourceState{blocking: fresh[i].list.Blocking}
	}
	s.own, s.rules = own, rules
	sum := sha256.Sum256(out)
	if sha := hex.EncodeToString(sum[:]); sha != s.sha {
		s.sha = sha
		s.cfg.Publish(out)
		s.cfg.Log.Info("ad block list built", "bytes", len(out), "sources", len(lists))
	}
}

// backOff puts off a source whose copy did not pass: an hour, then twice as long each time, up to a day.
func (s *Service) backOff(i int, now time.Time) {
	src := &s.src[i]
	src.pause = min(max(2*src.pause, retryAfter), refreshAfter)
	src.retry = now.Add(src.pause)
}

func (s *Service) path(i int) string { return filepath.Join(s.cfg.Dir, sources[i].file) }

// stored reads the last good copy of a source, nil when there is none, and notes how many names it blocks.
func (s *Service) stored(ctx context.Context, i int) *List {
	var l *List
	f, err := os.Open(s.path(i))
	if err == nil {
		defer f.Close()
		l, err = Parse(sources[i].url, f)
	}
	s.src[i].blocking = 0
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.warn(ctx, sources[i].file, "adblock_copy_unreadable", "ad block list copy unusable", err)
		}
		return nil
	}
	s.src[i].blocking = l.Blocking
	return l
}

func (s *Service) store(i int, data []byte, now time.Time) error {
	if err := os.MkdirAll(s.cfg.Dir, 0o700); err != nil {
		return err
	}
	tmp := s.path(i) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	// Synced before the rename: a power loss must not leave a cut file under the name of the good copy.
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Chtimes(tmp, now, now); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(i))
}

// download gets a source from its address and, failing that, from the fallback. A copy that does not parse, or that shrank
// too much against the stored one (KeepOld), is a failure like any other; refused says that a copy came and did not pass.
func (s *Service) download(ctx context.Context, i int, now time.Time) (d download, refused bool, err error) {
	// KeepOld compares with the stored copy. After a restart its count is not known: the copy is read for it and let go.
	var age time.Duration
	if fi, err := os.Stat(s.path(i)); err != nil {
		s.src[i].blocking = 0
	} else {
		age = now.Sub(fi.ModTime())
		if s.src[i].blocking == 0 {
			s.stored(ctx, i)
		}
	}
	var errs []error
	for _, url := range []string{sources[i].url, sources[i].fallback} {
		data, err := s.get(ctx, url)
		if err == nil {
			var l *List
			if l, err = Parse(sources[i].url, bytes.NewReader(data)); err == nil {
				if !KeepOld(s.src[i].blocking, l.Blocking, age) {
					return download{data, l}, false, nil
				}
				err = fmt.Errorf("adblock: %d blocked names, the stored copy has %d", l.Blocking, s.src[i].blocking)
			}
			refused = true
		}
		errs = append(errs, err)
	}
	return download{}, refused, errors.Join(errs...)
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
