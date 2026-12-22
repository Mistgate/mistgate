// Package mirror makes what the subscription mirrors serve while the panel is away (ADR 0020): signed snapshots of the answers the
// apps got, and tombstones for those that must not be served any more. The records stay in the panel's table in the order of their
// sequence numbers; a mirror is brought up to date by the ones after the last it has.
package mirror

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	KeyLabel     = "mistgate sub mirror sign/1" // of vault.Derive; the number is the generation of the key
	MaxAge       = 14 * 24 * time.Hour          // the longest a snapshot is served
	refreshAfter = 24 * time.Hour
)

const (
	maxTries       = 5
	sweepBatchSize = 200
	maxSweepRounds = 50
)

// Store is the part of the panel store needed to maintain mirror records.
type Store interface {
	SubMirrorState(context.Context, [32]byte, [16]byte, uint8) (store.SubMirrorState, error)
	PutSubMirrorSnapshot(context.Context, store.SubMirrorRecord) (bool, error)
	DeadSubMirrorSnapshots(context.Context, int) ([]store.SubMirrorDead, error)
	PutSubMirrorTombstone(context.Context, store.SubMirrorRecord) (bool, error)
	PruneSubMirror(context.Context, time.Time) error
}

// signingMu reduces sequence collisions between services in this process. The store's
// sequence guard also handles writers in other processes.
var signingMu sync.Mutex

// Service signs snapshots and tombstones for subscription mirrors.
type Service struct {
	store       Store
	key         ed25519.PrivateKey
	log         *slog.Logger
	now         func() time.Time
	unwantedTil atomic.Int64
}

// New constructs a service from the 32-byte seed derived from the panel vault.
func New(st Store, seed []byte, log *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{store: st, key: ed25519.NewKeyFromSeed(seed), log: log, now: now}
}

// PublicKey returns a copy so callers cannot change the service's signing key.
func (s *Service) PublicKey() ed25519.PublicKey {
	return bytes.Clone(s.key.Public().(ed25519.PublicKey))
}

// Wanted avoids database reads for one minute after a read found no selected mirror.
func (s *Service) Wanted() bool {
	return s.now().UnixNano() >= s.unwantedTil.Load()
}

// View is an answer to one subscription request.
type View struct {
	Token   string
	UserID  string
	HWID    string
	Shared  bool // the app reported a HWID, but its answer holds the credentials of the shared device
	Format  submirror.Format
	Expires time.Time
	Answer  submirror.Answer
}

func writePart(h hash.Hash, b []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(b)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(b)
}

func contentHash(v View) ([]byte, error) {
	header := make(http.Header, len(v.Answer.Header))
	for name, values := range v.Answer.Header {
		if !strings.EqualFold(name, "Subscription-Userinfo") {
			header[name] = values
		}
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return nil, errors.New("mirror: encode answer headers")
	}
	var expiry [8]byte
	if !v.Expires.IsZero() {
		binary.BigEndian.PutUint64(expiry[:], uint64(v.Expires.Unix()))
	}
	h := sha256.New()
	writePart(h, expiry[:])
	writePart(h, headerJSON)
	writePart(h, v.Answer.Body)
	return h.Sum(nil), nil
}

// write runs put with the next sequence number under the lock until it writes. A put that wrote nothing although nobody took the
// number has no one to write for: the person or the device is not live.
func (s *Service) write(ctx context.Context, id [32]byte, device [16]byte, format submirror.Format, put func(st store.SubMirrorState, seq uint64, now time.Time) (done bool, err error)) error {
	signingMu.Lock()
	defer signingMu.Unlock()
	var tried uint64
	for range maxTries {
		st, err := s.store.SubMirrorState(ctx, id, device, uint8(format))
		if err != nil {
			return fmt.Errorf("mirror: read state: %w", err)
		}
		now := s.now()
		seq := max(st.MaxSeq+1, uint64(max(now.UnixMilli(), 0)))
		if tried != 0 && st.MaxSeq < tried {
			return nil
		}
		if done, err := put(st, seq, now); err != nil || done {
			return err
		}
		tried = seq
	}
	return errors.New("mirror: another writer kept taking the sequence number")
}

// Save keeps an answer when it changed, or when the kept one is a day old, so that its age says when the panel last confirmed it.
func (s *Service) Save(ctx context.Context, v View) error {
	hash, err := contentHash(v)
	if err != nil {
		return err
	}
	id, device := submirror.IDOf(v.Token), submirror.DeviceOf(v.Token, v.HWID)
	tokenHash := sha256.Sum256([]byte(v.Token))
	var hwidHash []byte // nil: the shared device
	if v.HWID != "" && !v.Shared {
		hwidHash = store.HWIDHash(v.UserID, v.HWID)
	}
	return s.write(ctx, id, device, v.Format, func(st store.SubMirrorState, seq uint64, now time.Time) (bool, error) {
		if !st.On {
			s.unwantedTil.Store(now.Add(time.Minute).UnixNano())
			return true, nil
		}
		expires := now.Add(MaxAge)
		if !v.Expires.IsZero() && v.Expires.Before(expires) {
			expires = v.Expires
		}
		if expires.Unix() <= now.Unix() || bytes.Equal(st.ContentHash, hash) &&
			now.Before(st.Issued.Add(refreshAfter)) && !st.Issued.After(now) { // a clock that ran ahead must not stop the refresh
			return true, nil
		}
		raw, err := submirror.NewSnapshot(s.key, v.Token, v.HWID, v.Format, seq, now, expires, v.Answer)
		if errors.Is(err, submirror.ErrTooLarge) {
			s.log.Warn("a subscription answer is too large for a mirror", "code", "subscription_mirror_answer_too_large")
			return true, nil
		} else if err != nil {
			return false, err
		}
		return s.store.PutSubMirrorSnapshot(ctx, store.SubMirrorRecord{
			MirrorID: id, Device: device, Format: uint8(v.Format), Seq: seq, Issued: now, Expires: expires, UserID: v.UserID,
			TokenHash: tokenHash[:], HWIDHash: hwidHash, ContentHash: hash, Record: raw,
		})
	})
}

// Sweep removes expired records and revokes, with a tombstone, the snapshots whose person, link or device is gone. It compares the
// tables instead of being told, so no way of taking access away can forget the mirrors. An expired record needs no tombstone: a
// mirror does not serve it.
func (s *Service) Sweep(ctx context.Context) error {
	if err := s.store.PruneSubMirror(ctx, s.now()); err != nil {
		return fmt.Errorf("mirror: prune: %w", err)
	}
	for range maxSweepRounds {
		dead, err := s.store.DeadSubMirrorSnapshots(ctx, sweepBatchSize)
		if err != nil {
			return fmt.Errorf("mirror: find what to revoke: %w", err)
		}
		var failed error // one scope that cannot be written does not keep the others alive
		for _, d := range dead {
			err := s.write(ctx, d.MirrorID, d.Device, submirror.AnyFormat, func(_ store.SubMirrorState, seq uint64, now time.Time) (bool, error) {
				raw, err := submirror.NewTombstone(s.key, d.MirrorID, d.Device, seq, now)
				if err != nil {
					return false, err
				}
				return s.store.PutSubMirrorTombstone(ctx, store.SubMirrorRecord{
					MirrorID: d.MirrorID, Device: d.Device, Seq: seq, Issued: now, Expires: now.Add(submirror.MaxLifetime), Record: raw,
				})
			})
			failed = errors.Join(failed, err)
		}
		if failed != nil || len(dead) < sweepBatchSize {
			return failed
		}
	}
	return nil
}
