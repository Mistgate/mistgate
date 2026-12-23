package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	core "github.com/mistgate/mistgate-dns/resolver"
	"github.com/mistgate/mistgate/internal/node/update"
)

const (
	blocklistBundleName = "mistgate-adblock-data-any" // the panel serves the list under this name
	blocklistFileName   = "adblock.gz"
	maxBlocklistFile    = 16 << 20 // the gzip file; both limits are inclusive
	maxBlocklistText    = 64 << 20 // what it unpacks to
	// The longest pause between tries, so also about the longest a node waits after the panel comes back: a new session
	// does not cut a pause short, or a flapping link would ask without end. It is above the network table's minute because
	// here a panel at fault is asked for 2.4 MB by every node.
	blocklistRetryMax     = 10 * time.Minute
	blocklistFetchTimeout = time.Hour // a download that trickles on must not hold the loop for good
)

var (
	errBlocklistSHA     = errors.New("block list digest mismatch")
	errBlocklistSize    = errors.New("block list exceeds size limit")
	errBlocklistInvalid = errors.New("block list cannot be read") // the file the panel named, so another try brings the same
)

// wakeBlocklist tells the block list loop that the settings changed; file I/O stays on the loop.
func (a *Agent) wakeBlocklist() {
	select {
	case a.blocklistWake <- struct{}{}:
	default:
	}
}

// blocklistLoop keeps the names the node resolver blocks: the copy in the state directory, replaced by the panel's when the
// panel names another digest, and retried with a growing pause while that fails. The list in use stays until a newer one is
// read. It asks only while a session with the panel is up. A switched off resolver holds no list in memory; the file stays.
func (a *Agent) blocklistLoop(ctx context.Context) {
	a.wakeBlocklist()       // the first turn: what restore found
	var held, wanted string // digests of the list the resolver holds and of the one the panel named last; "" = none
	var cached bool         // the file has been read since the resolver was switched on
	var refused bool        // the file of the wanted digest cannot be read: not asked for until the digest changes
	var retry <-chan time.Time
	var delay time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.blocklistWake:
		case <-retry:
			retry = nil
		}
		st := a.settings.Load()
		if !st.GetNodeResolverEnabled() {
			if held != "" {
				a.cfg.SetBlocklist(nil)
				a.noteBlocklist(0, time.Time{})
			}
			held, wanted, cached, retry = "", "", false, nil
			continue
		}
		if !cached {
			cached, held = true, a.loadBlocklist()
		}
		if sha := st.GetResolverBlocklistSha256(); sha != wanted {
			wanted, retry, delay, refused = sha, nil, 0, false
		}
		// No digest means the panel has no list to give: unlike the network table, keep the one here.
		// Without a session there is nobody to ask: the wake of the next one comes back here.
		if wanted == "" || wanted == held || refused || retry != nil || a.cur.Load() == nil {
			continue
		}
		if err := a.fetchBlocklist(ctx, wanted); err != nil {
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(err, update.ErrRetryLater) {
				a.log.Warn("block list not updated", "code", "blocklist_unavailable", "err", err)
			}
			if refused = errors.Is(err, errBlocklistInvalid); refused {
				continue
			}
			delay = min(max(2*delay, a.backoffMin), blocklistRetryMax)
			retry = a.blocklistAfter(jitter(delay))
			continue
		}
		held = wanted
	}
}

// loadBlocklist hands the resolver the stored list and returns its digest, "" when there is none. It is not compared with the
// settings: a digest that came only in a HelloAck is not in the saved state, and a node that restarts without the panel has
// to block with what it has.
func (a *Agent) loadBlocklist() string {
	path := filepath.Join(a.cfg.StateDir, blocklistFileName)
	var raw []byte
	var list *core.Blocklist
	var names int
	info, err := os.Stat(path)
	if err == nil && info.Size() > maxBlocklistFile {
		err = errBlocklistSize // not even read into memory
	}
	if err == nil {
		raw, err = os.ReadFile(path)
	}
	if err == nil {
		list, names, err = parseBlocklist(raw)
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.log.Warn("block list cache unavailable", "code", "blocklist_cache_unavailable", "err", err)
		}
		return ""
	}
	a.cfg.SetBlocklist(list)
	a.noteBlocklist(names, info.ModTime())
	a.log.Info("block list loaded", "bytes", len(raw))
	return fileSHA(raw)
}

// fetchBlocklist downloads the list with this digest, hands it to the resolver and stores it.
func (a *Agent) fetchBlocklist(ctx context.Context, sha string) error {
	body := limitedBuffer{max: maxBlocklistFile}
	ctx, cancel := context.WithTimeout(ctx, blocklistFetchTimeout)
	defer cancel()
	if _, err := (updSource{a: a}).Fetch(ctx, blocklistBundleName, 0, &body); err != nil {
		return err
	}
	raw := body.buf.Bytes()
	if fileSHA(raw) != sha {
		return errBlocklistSHA
	}
	list, names, err := parseBlocklist(raw)
	if err != nil {
		return fmt.Errorf("%w: %w", errBlocklistInvalid, err)
	}
	// A disk that cannot take the file must not cost the node its blocking; after a restart it asks again.
	if err := writeFileAtomic(filepath.Join(a.cfg.StateDir, blocklistFileName), raw, 0o600); err != nil {
		a.log.Warn("block list not stored", "code", "blocklist_store_failed", "err", err)
	}
	a.cfg.SetBlocklist(list)
	a.noteBlocklist(names, time.Now())
	a.log.Info("block list updated", "bytes", len(raw))
	return nil
}

// parseBlocklist unpacks the file and reads it with the core's reader. A file over a limit is refused whole: a reader that
// only stops at the limit would pass a cut list with a cut last name for a good one. names is how many the list blocks.
func parseBlocklist(raw []byte) (list *core.Blocklist, names int, err error) {
	if len(raw) > maxBlocklistFile {
		return nil, 0, errBlocklistSize
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	text := &io.LimitedReader{R: zr, N: maxBlocklistText + 1}
	var count blockedNames
	list, err = core.ReadBlocklist(io.TeeReader(text, &count))
	if text.N == 0 {
		return nil, 0, errBlocklistSize
	}
	return list, count.n, err
}

// blockedNames counts the names to block in the text of a list as it is read: the core keeps no count. Every line is one,
// but comments, allowed names and empty lines.
type blockedNames struct {
	n      int
	inside bool // of a line
}

func (c *blockedNames) Write(p []byte) (int, error) {
	for _, b := range p {
		if !c.inside && b != '#' && b != '@' && b != '\n' && b != '\r' {
			c.n++
		}
		c.inside = b != '\n'
	}
	return len(p), nil
}
