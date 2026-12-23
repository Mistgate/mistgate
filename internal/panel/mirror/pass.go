package mirror

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// PassKeyLabel is the label of vault.Derive for the key of the mirrors' passes.
const PassKeyLabel = "mistgate sub mirror pass/1"

const (
	passListFor  = 30 * time.Second // the list of the chosen nodes is read again after this: a node unchosen or retired is trusted that much longer
	passListMax  = 5 * time.Minute  // a list that cannot be read again is trusted up to this age, then no node is
	passRetry    = 5 * time.Second  // the pause after a read that failed
	passReadTime = 10 * time.Second // of one read
)

// PassSecret is what a mirror node shows the panel when it passes a request on: the time of the node's row in sub_mirror and
// an HMAC of it. Nothing is stored for it, and a node that is chosen again gets a new one. The time is in it so that the panel
// can tell its own secrets from inventions before it reads anything.
func PassSecret(key []byte, nodeID string, createdAt int64) string {
	at := strconv.FormatInt(createdAt, 10)
	mac := hmac.New(sha256.New, key)
	_, _ = io.WriteString(mac, nodeID+"\x00"+at)
	return at + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// PassStore reads the nodes chosen as mirrors.
type PassStore interface {
	SubMirrorChoices(context.Context) ([]store.SubMirrorChoice, error)
}

// Pass says which mirror node passed a request on. It is asked before the limits of the public listener, by anyone who sends
// the header: a stranger's costs an HMAC and never a read or a wait, which would also tell the subscription prefix from other
// paths. For the secrets the panel once gave it keeps the chosen nodes in memory and reads them at most once at a time.
type Pass struct {
	store PassStore
	key   []byte
	log   *slog.Logger
	now   func() time.Time

	list    atomic.Pointer[passList]
	reading sync.Mutex // held by the one who reads
}

type passList struct {
	chosen map[string]int64 // node id -> the time of its row; never changed once stored
	names  []string         // of the mirrors that have one, in the order they were chosen
	read   time.Time        // when the last read that worked began; zero: none did
	next   time.Time        // no read before it
}

// NewPass makes a Pass with the key vault.Derive(PassKeyLabel).
func NewPass(st PassStore, key []byte, log *slog.Logger, now func() time.Time) *Pass {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Pass{store: st, key: key, log: log, now: now}
}

// Node returns the chosen node that header ("<node id> <secret>") is the pass of.
func (p *Pass) Node(ctx context.Context, header string) (string, bool) {
	id, secret, _ := strings.Cut(header, " ")
	at, _, _ := strings.Cut(secret, ".")
	createdAt, err := strconv.ParseInt(at, 10, 64)
	if err != nil || !hmac.Equal([]byte(secret), []byte(PassSecret(p.key, id, createdAt))) {
		return "", false
	}
	l := p.current(ctx)
	if l == nil {
		return "", false
	}
	if now, ok := l.chosen[id]; !ok || now != createdAt { // unchosen since, or chosen again
		return "", false
	}
	return id, true
}

var errUnread = errors.New("mirror: the chosen nodes could not be read")

// Names returns the names of the mirrors.
func (p *Pass) Names(ctx context.Context) ([]string, error) {
	if l := p.current(ctx); l != nil {
		return l.names, nil
	}
	return nil, errUnread
}

// current is the list to go by, nil when there is none that may be trusted. While one caller reads it again the others go on with
// the old one, or wait for that read when there is none they may use.
func (p *Pass) current(ctx context.Context) *passList {
	l := p.list.Load()
	if l == nil || !p.now().Before(l.next) {
		if !p.reading.TryLock() {
			if l != nil && p.now().Sub(l.read) < passListMax {
				return l
			}
			p.reading.Lock()
		}
		defer p.reading.Unlock()
		if l = p.list.Load(); l == nil || !p.now().Before(l.next) {
			l = p.read(ctx, l)
			p.list.Store(l)
		}
	}
	if p.now().Sub(l.read) >= passListMax {
		return nil
	}
	return l
}

// read returns the list of now, or old with a pause before the next try.
func (p *Pass) read(ctx context.Context, old *passList) *passList {
	// not with the request: one that was given up must not decide what the others get
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), passReadTime)
	defer cancel()
	began := p.now()
	nodes, err := p.store.SubMirrorChoices(rctx)
	if err != nil {
		p.log.Warn("read the mirror nodes", "code", "subscription_mirror_nodes_read_failed", "err", err)
		var l passList
		if old != nil {
			l = *old
		}
		l.next = p.now().Add(passRetry)
		return &l
	}
	l := &passList{chosen: make(map[string]int64, len(nodes)), read: began, next: began.Add(passListFor)}
	for _, n := range nodes {
		l.chosen[n.NodeID] = n.CreatedAt
		if n.Name != "" {
			l.names = append(l.names, n.Name)
		}
	}
	return l
}
