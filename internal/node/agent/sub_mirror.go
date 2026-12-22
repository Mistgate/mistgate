package agent

// The subscription mirror of a node (design/adr/0020-subscription-mirrors.md; agent.proto "SUBSCRIPTION MIRROR"): the
// records the panel signed, kept on disk for the time the panel cannot answer. The agent pulls them over its session and
// holds the cursor. On disk, under <state dir>/sub-mirror/: state.json (the panel's public key, the cursor and the role the
// node serves by, sub_mirror_role.go) and one file per snapshot, <id hex>/<device hex>.<format number>. A tombstone is not
// kept: the cursor already refuses anything older than it. An error here is logged without its file name, which holds a
// record's id.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	subMirrorDir        = "sub-mirror"
	subMirrorStateFile  = "state.json"
	subMirrorMaxBytes   = 256 << 20
	subMirrorBlock      = 4096 // what a file costs at least, so that many small records cannot fill the disk
	subMirrorEvery      = time.Minute
	subMirrorAgain      = 2 * time.Second // the panel answers at most once a second
	subMirrorSweepEvery = 6 * time.Hour
)

type subMirrorState struct {
	Key  []byte      `json:"key"`
	Seq  uint64      `json:"seq"`
	Role *mirrorRole `json:"role,omitempty"`
}

type subMirror struct {
	dir  string
	log  *slog.Logger
	now  func() time.Time
	wake chan struct{} // the node became a mirror: ask at once

	// served is key for who answers requests (sub_mirror_serve.go), serving is role for the reconcile, and reported the last
	// status for the stats: without mu, which apply holds while it writes and syncs, for seconds on a slow disk.
	served   atomic.Pointer[ed25519.PublicKey]
	serving  atomic.Pointer[mirrorRole]
	reported atomic.Pointer[pb.SubMirrorStatus]
	// Since the agent started: requests answered with a snapshot, and those of a known link it had none for.
	snapshotsServed, devicesRefused atomic.Uint64
	// Of the requests passed to the panel: when it last answered one, and how many got no answer of its own.
	lastPass   atomic.Int64
	passFailed atomic.Uint64

	mu     sync.Mutex        // guards what follows and every change under dir
	key    ed25519.PublicKey // nil = not a mirror
	seq    uint64            // everything up to it is applied
	size   int64             // of the record files, each rounded up to subMirrorBlock
	max    int64
	fullAt time.Time // when the limit was last hit and expired records were looked for
	closed bool      // the node is retired: nothing is written any more

	role    *mirrorRole    // as saved; nil = nothing is served. Never changed once set, only replaced.
	invalid bool           // the settings carry a role that is none
	named   string         // the name in the latest settings
	pending *mirrorPending // the latest settings that could not be saved (retry)
	count   int            // record files
	synced  time.Time      // when an answer of the panel was last applied
}

func fileCost(size int64) int64 { return (size + subMirrorBlock - 1) / subMirrorBlock * subMirrorBlock }

// pathless is err without the file name.
func pathless(err error) error {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		return pe.Err
	case errors.As(err, &le):
		return le.Err
	}
	return err
}

// openSubMirror reads what an earlier run kept, so a mirror stays one and keeps its records without the panel. Records
// without a readable cursor are deleted: the cursor is what keeps a revoked record from coming back.
func openSubMirror(stateDir string, log *slog.Logger, now func() time.Time) *subMirror {
	m := &subMirror{dir: filepath.Join(stateDir, subMirrorDir), log: log, now: now, wake: make(chan struct{}, 1), max: subMirrorMaxBytes}
	var st subMirrorState
	raw, err := os.ReadFile(filepath.Join(m.dir, subMirrorStateFile))
	if err != nil || json.Unmarshal(raw, &st) != nil || len(st.Key) != ed25519.PublicKeySize {
		_ = m.wipe()
		return m
	}
	m.seq = st.Seq
	m.use(st.Key)
	if st.Role != nil && st.Role.valid() {
		m.serve(st.Role)
	}
	for _, dir := range m.idDirs() {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				m.size += fileCost(info.Size())
				m.count++
			}
		}
	}
	return m
}

func (m *subMirror) idDirs() []string {
	entries, _ := os.ReadDir(m.dir)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(m.dir, e.Name()))
		}
	}
	return dirs
}

// use changes the key, for the session and for who serves.
func (m *subMirror) use(key ed25519.PublicKey) {
	m.key = key
	m.served.Store(&key)
}

// serve changes the role, for the settings and for the reconcile.
func (m *subMirror) serve(role *mirrorRole) {
	m.role = role
	m.serving.Store(role)
}

// servingKey is nil while there is nothing to serve.
func (m *subMirror) servingKey() ed25519.PublicKey {
	if key := m.served.Load(); key != nil {
		return *key
	}
	return nil
}

// recordDir holds the records of one token.
func (m *subMirror) recordDir(id submirror.ID) string {
	return filepath.Join(m.dir, hex.EncodeToString(id[:]))
}

// recordName is the file of one device's snapshot of one format.
func recordName(device submirror.Device, format submirror.Format) string {
	return hex.EncodeToString(device[:]) + "." + strconv.Itoa(int(format))
}

// wipe forgets the role and everything kept. The state goes first, and nothing else goes while it stays: records left after
// a failure have no cursor, so the next start deletes them, and a cursor never stands for records that are gone.
func (m *subMirror) wipe() error {
	m.use(nil)
	m.serve(nil)
	m.seq, m.size, m.count = 0, 0, 0
	if _, err := os.Stat(m.dir); errors.Is(err, fs.ErrNotExist) {
		return nil // never a mirror: a disk that takes no writes is no trouble of ours
	}
	err := os.Remove(filepath.Join(m.dir, subMirrorStateFile))
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		err = os.RemoveAll(m.dir)
	}
	if err != nil {
		m.log.Warn("subscription mirror data not removed", "code", "sub_mirror_remove_failed", "err", pathless(err))
	}
	return err
}

func (m *subMirror) save(key ed25519.PublicKey, seq uint64, role *mirrorRole) error {
	raw, err := json.Marshal(subMirrorState{Key: key, Seq: seq, Role: role})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.dir, subMirrorStateFile), raw, 0o600)
}

// set takes NodeSettings.sub_mirror_key and sub_mirror: the same key keeps the records, none deletes all, another one
// starts from 0. No key, no role. changed says the role the node serves by is another one now.
func (m *subMirror) set(key []byte, r *pb.SubMirrorRole) (changed bool) {
	if m == nil {
		return false
	}
	var role *mirrorRole
	var invalid bool
	if len(key) != ed25519.PublicKeySize {
		key = nil
	} else {
		role, invalid = mirrorRoleOf(r)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	if invalid && !m.invalid {
		m.log.Warn("subscription mirror role is not usable", "code", "sub_mirror_role_invalid") // never its values
	}
	m.invalid, m.named = invalid, r.GetName()
	return m.take(bytes.Clone(key), role)
}

// take is set under mu.
func (m *subMirror) take(key ed25519.PublicKey, role *mirrorRole) (changed bool) {
	before := m.role
	m.pending = nil
	switch {
	case key != nil && bytes.Equal(key, m.key):
		if role.equal(m.role) {
			break
		}
		if err := m.save(m.key, m.seq, role); err != nil {
			m.log.Warn("subscription mirror role not saved", "code", "sub_mirror_write_failed", "err", pathless(err))
			m.pending = &mirrorPending{key, role}
			break
		}
		m.serve(role)
	case m.restart(key, role):
		select {
		case m.wake <- struct{}{}:
		default:
		}
	}
	return !before.equal(m.role)
}

// restart drops everything and, with a key, makes the node a mirror that holds nothing and serves by role. After a failure
// it is none until the next settings or retry: what could not be removed must not get a new cursor, it may hold a snapshot
// revoked meanwhile.
func (m *subMirror) restart(key ed25519.PublicKey, role *mirrorRole) bool {
	m.pending = nil
	err := m.wipe() // says itself what it could not remove
	if err == nil {
		if key == nil {
			return false
		}
		if err = os.MkdirAll(m.dir, 0o700); err == nil {
			err = m.save(key, 0, role)
		}
		if err != nil {
			m.log.Warn("subscription mirror not set up", "code", "sub_mirror_write_failed", "err", pathless(err))
		}
	}
	if err != nil {
		m.pending = &mirrorPending{key, role}
		return false
	}
	m.use(key)
	m.serve(role)
	return true
}

// retry saves again what could not be saved, even if the panel has no reason to send the settings once more. It does not
// wait for apply: there is a next time.
func (m *subMirror) retry() (changed bool) {
	if m == nil {
		return false
	}
	if !m.mu.TryLock() {
		return false
	}
	defer m.mu.Unlock()
	if m.pending == nil || m.closed {
		return false
	}
	return m.take(m.pending.key, m.pending.role)
}

// cursor is the number everything up to which is applied; false while the node is no mirror.
func (m *subMirror) cursor() (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq, m.key != nil && !m.closed
}

// ask is the cursor for a question about to be sent. It takes a waiting wake under the same lock: the question answers
// it, whether the timer or the wake started it.
func (m *subMirror) ask() (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.wake:
	default:
	}
	return m.seq, m.key != nil && !m.closed
}

// close is called before the state directory is wiped: nothing may create it again.
func (m *subMirror) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.served.Store(nil)
	m.serving.Store(nil)
}

// apply takes one answer of the panel; again says there is more to ask for now. The cursor moves only when every record
// of the answer is on disk, so after a disk error the next question brings the same ones: applying them twice is harmless.
// A record that does not verify or has expired does not hold back those after it, which may revoke something.
func (m *subMirror) apply(b *pb.SubMirrorRecords) (again bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.key == nil || b.AfterSeq != m.seq { // a late answer, to a question of before a reset or a new key
		return false
	}
	failed := func(err error) bool {
		m.log.Warn("subscription mirror records not stored", "code", "sub_mirror_write_failed", "err", pathless(err))
		return false
	}
	if b.Reset_ {
		role := m.role
		if m.pending != nil { // the settings said another one that could not be saved yet
			role = m.pending.role
		}
		ok := m.restart(m.key, role)
		if ok {
			m.synced = m.now()
		}
		return ok
	}
	if b.LastSeq <= m.seq {
		return false
	}
	now, last, skipped := m.now(), m.seq, 0
	for _, raw := range b.Records {
		// Verified as of the beginning of time: an expired record still says what it replaces.
		r, err := submirror.Verify(m.key, raw, time.Time{})
		if err != nil || r.Seq <= last || r.Seq > b.LastSeq {
			skipped++
			continue
		}
		last = r.Seq
		dir, device, file := m.recordDir(r.ID), hex.EncodeToString(r.Device[:]), recordName(r.Device, r.Format)
		switch {
		case r.Tombstone && r.Device == (submirror.Device{}):
			err = m.remove(dir, "")
		case r.Tombstone:
			err = m.remove(dir, device+".")
		case !now.Before(r.Expires):
			skipped++
			err = m.remove(dir, file)
		default:
			err = m.write(dir, file, raw, now)
		}
		if err != nil {
			return failed(err)
		}
	}
	if skipped > 0 {
		m.log.Warn("subscription mirror records skipped", "code", "sub_mirror_record_skipped", "count", skipped)
	}
	if err := m.save(m.key, b.LastSeq, m.role); err != nil {
		return failed(err)
	}
	m.seq, m.synced = b.LastSeq, now
	return b.More
}

// remove deletes the files of dir whose name starts with prefix, and dir when nothing is left in it.
func (m *subMirror) remove(dir, prefix string) error {
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), prefix) {
			continue
		}
		info, err := f.Info()
		if err == nil {
			err = os.Remove(filepath.Join(dir, f.Name()))
		}
		if err != nil {
			return err
		}
		m.size -= fileCost(info.Size())
		m.count--
	}
	_ = os.Remove(dir) // fails while it holds other records
	return nil
}

// write keeps a snapshot within the limit. One that does not fit is left out, and so is the one it replaces.
func (m *subMirror) write(dir, file string, raw []byte, now time.Time) error {
	path := filepath.Join(dir, file)
	cost := fileCost(int64(len(raw)))
	var old int64
	existed := false
	fits := func() bool {
		old, existed = 0, false
		if info, err := os.Stat(path); err == nil {
			old, existed = fileCost(info.Size()), true
		}
		return m.size-old+cost <= m.max
	}
	if !fits() && now.Sub(m.fullAt) >= time.Hour {
		// ponytail: a full mirror reads every file to find the expired ones, once an hour; keep an index of expiry times
		// if mirrors ever run at the limit.
		m.fullAt = now
		for _, d := range m.idDirs() {
			m.sweepDir(d, now)
		}
		if !fits() {
			m.log.Warn("subscription mirror is full, new snapshots are left out", "code", "sub_mirror_full")
		}
	}
	if !fits() {
		return m.remove(dir, file)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(path, raw, 0o600); err != nil {
		return err
	}
	m.size += cost - old
	if !existed {
		m.count++
	}
	return nil
}

// sweepDir removes what is expired or does not verify, and the temporary files a crash left.
func (m *subMirror) sweepDir(dir string, now time.Time) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), ".") {
			raw, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil {
				continue
			}
			if _, err := submirror.Verify(m.key, raw, now); err == nil {
				continue
			}
		}
		if err := m.remove(dir, f.Name()); err != nil {
			m.log.Warn("subscription mirror data not removed", "code", "sub_mirror_remove_failed", "err", pathless(err))
		}
	}
	_ = os.Remove(dir)
}

// sweep goes over everything kept. The lock is taken per person, so a session waits for one directory at most.
func (m *subMirror) sweep(ctx context.Context) {
	m.mu.Lock()
	dirs := m.idDirs()
	if left, err := filepath.Glob(filepath.Join(m.dir, ".*")); err == nil { // temporary files of the state
		for _, path := range left {
			_ = os.Remove(path)
		}
	}
	m.mu.Unlock()
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		if m.key != nil && !m.closed {
			m.sweepDir(dir, m.now())
		}
		m.mu.Unlock()
	}
}

func (a *Agent) subMirrorSweepLoop(ctx context.Context) {
	for ctx.Err() == nil {
		a.mirror.sweep(ctx)
		sleepCtx(ctx, subMirrorSweepEvery)
	}
}

// subMirrorSync asks the panel for mirror records over one stream and applies the answers: on connect, then every minute,
// and soon again while there is more. It ends with the stream.
func (a *Agent) subMirrorSync(s *session) {
	every, again := durOr(a.mirrorEvery, subMirrorEvery), durOr(a.mirrorAgain, subMirrorAgain)
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case r := <-s.mirrorRecords:
			if a.mirror.apply(r) {
				t.Reset(again)
			}
			continue
		case <-a.mirror.wake:
		case <-t.C:
		}
		if have, ok := a.mirror.ask(); ok {
			s.send(&pb.ConnectRequest{Message: &pb.ConnectRequest_SubMirrorSync{SubMirrorSync: &pb.SubMirrorSync{HaveSeq: have}}})
		}
		t.Reset(every)
	}
}
