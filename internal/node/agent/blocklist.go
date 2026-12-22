package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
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
	blocklistRetryMax   = time.Hour
)

var (
	errBlocklistSHA  = errors.New("block list digest mismatch")
	errBlocklistSize = errors.New("block list exceeds size limit")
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
// read and stored. A switched off resolver holds no list in memory; the file stays.
func (a *Agent) blocklistLoop(ctx context.Context) {
	a.wakeBlocklist()       // the first turn: what restore found
	var held, wanted string // digests of the list the resolver holds and of the one the panel named last; "" = none
	var cached bool         // the file has been read since the resolver was switched on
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
			}
			held, wanted, cached, retry = "", "", false, nil
			continue
		}
		if !cached {
			cached, held = true, a.loadBlocklist()
		}
		if sha := st.GetResolverBlocklistSha256(); sha != wanted {
			wanted, retry, delay = sha, nil, 0
		}
		// No digest means the panel has no list to give: unlike the network table, keep the one here.
		if wanted == "" || wanted == held || retry != nil {
			continue
		}
		if err := a.fetchBlocklist(ctx, wanted); err != nil {
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(err, update.ErrRetryLater) {
				a.log.Warn("block list not updated", "code", "blocklist_unavailable", "err", err)
			}
			delay = min(max(2*delay, a.backoffMin), blocklistRetryMax)
			retry = time.After(jitter(delay))
			continue
		}
		held = wanted
	}
}

// loadBlocklist hands the resolver the stored list and returns its digest, "" when there is none. It is not compared with the
// settings: a digest that came only in a HelloAck is not in the saved state, and a node that restarts without the panel has
// to block with what it has.
func (a *Agent) loadBlocklist() string {
	raw, err := os.ReadFile(filepath.Join(a.cfg.StateDir, blocklistFileName))
	var list *core.Blocklist
	if err == nil {
		list, err = parseBlocklist(raw)
	}
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.log.Warn("block list cache unavailable", "code", "blocklist_cache_unavailable", "err", err)
		}
		return ""
	}
	a.cfg.SetBlocklist(list)
	a.log.Info("block list loaded", "bytes", len(raw))
	return fileSHA(raw)
}

// fetchBlocklist downloads the list with this digest, stores it and hands it to the resolver.
func (a *Agent) fetchBlocklist(ctx context.Context, sha string) error {
	body := limitedBuffer{max: maxBlocklistFile}
	if _, err := (updSource{a: a}).Fetch(ctx, blocklistBundleName, 0, &body); err != nil {
		return err
	}
	raw := body.buf.Bytes()
	if fileSHA(raw) != sha {
		return errBlocklistSHA
	}
	list, err := parseBlocklist(raw)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(a.cfg.StateDir, blocklistFileName), raw, 0o600); err != nil {
		return err
	}
	a.cfg.SetBlocklist(list)
	a.log.Info("block list updated", "bytes", len(raw))
	return nil
}

// parseBlocklist unpacks the file and reads it with the core's reader. A file over a limit is refused whole: a reader that
// only stops at the limit would pass a cut list with a cut last name for a good one.
func parseBlocklist(raw []byte) (*core.Blocklist, error) {
	if len(raw) > maxBlocklistFile {
		return nil, errBlocklistSize
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	text := &io.LimitedReader{R: zr, N: maxBlocklistText + 1}
	list, err := core.ReadBlocklist(text)
	if text.N == 0 {
		return nil, errBlocklistSize
	}
	return list, err
}
