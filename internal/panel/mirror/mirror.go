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
	PutSubMirrorSnapshot(context.Context, store.SubMirrorRecord, time.Time) (bool, error)
	DeadSubMirrorSnapshots(context.Context, int) ([]store.SubMirrorDead, error)
	PutSubMirrorTombstone(context.Context, store.SubMirrorRecord) (bool, error)
	PruneSubMirror(context.Context, time.Time) error
}

// Service signs snapshots and tombstones for subscription mirrors.
type Service struct {
	store Store
	key   ed25519.PrivateKey
	log   *slog.Logger
	now   func() time.Time
	// writing holds one token: who takes it writes the next number. It keeps the writers of this process apart, the store's
	// guard those of others. A channel, so that a waiting writer still ends with its context.
	writing chan struct{}
	last    uint64 // the last number written here; guarded by writing
}

// New constructs a service from the 32-byte seed derived from the panel vault.
func New(st Store, seed []byte, log *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{store: st, key: ed25519.NewKeyFromSeed(seed), log: log, now: now, writing: make(chan struct{}, 1)}
}

// PublicKey returns a copy so callers cannot change the service's signing key.
func (s *Service) PublicKey() ed25519.PublicKey {
	return bytes.Clone(s.key.Public().(ed25519.PublicKey))
}

// View is an answer to one subscription request.
type View struct {
	At      time.Time // just before the panel read what the answer is made of; an older one does not replace a newer, to the second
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

// write runs put with the next sequence number until it writes. ready, when there is one, first says whether what is stored
// makes the write needless. Only put holds the others off: most answers of apps change nothing and end at ready. A put that
// wrote nothing although nobody took the number has nothing to write: the person or the device is not live, or a newer answer
// is kept.
func (s *Service) write(ctx context.Context, id [32]byte, device [16]byte, format submirror.Format, ready func(st store.SubMirrorState, now time.Time) bool, put func(seq uint64, now time.Time) (done bool, err error)) error {
	var tried uint64
	for range maxTries {
		st, err := s.store.SubMirrorState(ctx, id, device, uint8(format))
		if err != nil {
			return fmt.Errorf("mirror: read state: %w", err)
		}
		if tried != 0 && st.MaxSeq < tried || ready != nil && !ready(st, s.now()) {
			return nil
		}
		select {
		case s.writing <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		now := s.now()
		seq := max(st.MaxSeq+1, s.last+1, uint64(max(now.UnixMilli(), 0)))
		done, err := put(seq, now)
		if done {
			s.last = seq
		}
		<-s.writing
		if err != nil || done {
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
	expires := v.At.Add(MaxAge)
	if !v.Expires.IsZero() && v.Expires.Before(expires) {
		expires = v.Expires
	}
	return s.write(ctx, id, device, v.Format, func(st store.SubMirrorState, now time.Time) bool {
		return expires.Unix() > now.Unix() && (!bytes.Equal(st.ContentHash, hash) ||
			!now.Before(st.Issued.Add(refreshAfter)) || st.Issued.After(now)) // a clock that ran ahead must not stop the refresh
	}, func(seq uint64, now time.Time) (bool, error) {
		raw, err := submirror.NewSnapshot(s.key, v.Token, v.HWID, v.Format, seq, v.At, expires, v.Answer)
		if errors.Is(err, submirror.ErrTooLarge) {
			s.log.Warn("a subscription answer is too large for a mirror", "code", "subscription_mirror_answer_too_large")
			return true, nil
		} else if err != nil {
			return false, err
		}
		return s.store.PutSubMirrorSnapshot(ctx, store.SubMirrorRecord{
			MirrorID: id, Device: device, Format: uint8(v.Format), Seq: seq, Issued: v.At, Expires: expires, UserID: v.UserID,
			TokenHash: tokenHash[:], HWIDHash: hwidHash, ContentHash: hash, Record: raw,
		}, now)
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
			err := s.write(ctx, d.MirrorID, d.Device, submirror.AnyFormat, nil, func(seq uint64, now time.Time) (bool, error) {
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
