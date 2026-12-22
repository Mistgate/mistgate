package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/submirror"
)

var mirrorNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

type mirrorRig struct {
	t     *testing.T
	state string
	m     *subMirror
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	now   time.Time
}

func newMirrorRig(t *testing.T) *mirrorRig {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &mirrorRig{t: t, state: t.TempDir(), pub: pub, priv: priv, now: mirrorNow}
	r.open()
	r.m.set(pub, nil)
	return r
}

func (r *mirrorRig) open() {
	r.m = openSubMirror(r.state, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return r.now })
}

func (r *mirrorRig) snapshot(token, hwid string, seq uint64, life time.Duration) []byte {
	r.t.Helper()
	raw, err := submirror.NewSnapshot(r.priv, token, hwid, submirror.FormatList, seq, mirrorNow.Add(-time.Hour), mirrorNow.Add(life),
		submirror.Answer{Body: []byte("answer " + strconv.FormatUint(seq, 10))})
	if err != nil {
		r.t.Fatal(err)
	}
	return raw
}

func (r *mirrorRig) tombstone(token string, device submirror.Device, seq uint64) []byte {
	r.t.Helper()
	raw, err := submirror.NewTombstone(r.priv, submirror.IDOf(token), device, seq, mirrorNow)
	if err != nil {
		r.t.Fatal(err)
	}
	return raw
}

// apply hands over what the panel would answer to the current cursor; the last record's number is last.
func (r *mirrorRig) apply(last uint64, records ...[]byte) bool {
	seq, _ := r.m.cursor()
	return r.m.apply(&pb.SubMirrorRecords{AfterSeq: seq, Records: records, LastSeq: last})
}

// files are the snapshots on disk as "token hwid".
func (r *mirrorRig) files() []string {
	r.t.Helper()
	var out []string
	_ = filepath.WalkDir(r.m.dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name() == subMirrorStateFile {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			r.t.Fatal(err)
		}
		rec, err := submirror.Verify(r.pub, raw, time.Time{})
		if err != nil {
			out = append(out, "garbage")
			return nil
		}
		for _, token := range []string{"tok-a", "tok-b"} {
			for _, hwid := range []string{"one", "two"} {
				if rec.ID == submirror.IDOf(token) && rec.Device == submirror.DeviceOf(token, hwid) {
					out = append(out, token+" "+hwid+" "+strconv.FormatUint(rec.Seq, 10))
				}
			}
		}
		return nil
	})
	slices.Sort(out)
	return out
}

func (r *mirrorRig) want(seq uint64, files ...string) {
	r.t.Helper()
	got, _ := r.m.cursor()
	if have := r.files(); got != seq || !slices.Equal(have, files) {
		r.t.Fatalf("cursor %d, files %q; want %d, %q", got, have, seq, files)
	}
}

func TestSubMirrorApply(t *testing.T) {
	r := newMirrorRig(t)
	r.apply(3, r.snapshot("tok-a", "one", 1, time.Hour), r.snapshot("tok-a", "two", 2, time.Hour), r.snapshot("tok-b", "one", 3, time.Hour))
	r.want(3, "tok-a one 1", "tok-a two 2", "tok-b one 3")

	// A late answer and a replay change nothing.
	r.m.apply(&pb.SubMirrorRecords{AfterSeq: 1, Records: [][]byte{r.snapshot("tok-b", "two", 9, time.Hour)}, LastSeq: 9})
	r.apply(3, r.snapshot("tok-b", "two", 2, time.Hour))
	r.want(3, "tok-a one 1", "tok-a two 2", "tok-b one 3")

	// A forged record, one out of order and one above last_seq are skipped and do not hold back the revocation after them.
	forged := r.snapshot("tok-b", "two", 4, time.Hour)
	forged[len(forged)-1] ^= 1
	old := r.snapshot("tok-b", "two", 2, time.Hour)
	beyond := r.snapshot("tok-b", "two", 8, time.Hour)
	r.apply(6, forged, old, beyond, r.tombstone("tok-a", submirror.DeviceOf("tok-a", "one"), 5))
	r.want(6, "tok-a two 2", "tok-b one 3")

	// A newer snapshot that has expired takes the older one with it; a person tombstone takes every device.
	r.apply(7, r.snapshot("tok-b", "one", 7, -time.Minute))
	r.want(7, "tok-a two 2")
	r.apply(9, r.snapshot("tok-a", "one", 8, time.Hour), r.tombstone("tok-a", submirror.Device{}, 9))
	r.want(9)
	if r.m.size != 0 {
		t.Fatalf("size = %d with nothing kept", r.m.size)
	}

	// The panel was restored from an older backup.
	r.apply(10, r.snapshot("tok-a", "one", 10, time.Hour))
	if !r.m.apply(&pb.SubMirrorRecords{AfterSeq: 10, Reset_: true}) {
		t.Fatal("a reset does not ask again")
	}
	r.want(0)
}

func TestSubMirrorKeyAndRestart(t *testing.T) {
	r := newMirrorRig(t)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	r.m.set(r.pub, nil)
	r.open() // a restart keeps the role, the records and their size
	r.want(1, "tok-a one 1")
	if r.m.size != subMirrorBlock {
		t.Fatalf("size after restart = %d", r.m.size)
	}

	// A record of another key is not taken.
	other, _, _ := ed25519.GenerateKey(nil)
	signer := r.pub
	r.m.set(other, nil)
	r.apply(2, r.snapshot("tok-a", "one", 2, time.Hour))
	r.pub = other
	r.want(2) // another key started from 0 and dropped what the first signed

	r.pub = signer
	r.m.set(signer, nil)
	r.want(0)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	r.m.set(nil, nil)
	if _, on := r.m.cursor(); on {
		t.Fatal("still a mirror")
	}
	if _, err := os.Stat(r.m.dir); !os.IsNotExist(err) {
		t.Fatalf("data after the role went: %v", err)
	}

	// Records without a readable cursor are not trusted.
	r.m.set(signer, nil)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	if err := os.WriteFile(filepath.Join(r.m.dir, subMirrorStateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.open()
	if _, on := r.m.cursor(); on {
		t.Fatal("a corrupt state was accepted")
	}
	if _, err := os.Stat(r.m.dir); !os.IsNotExist(err) {
		t.Fatalf("data after a corrupt state: %v", err)
	}

	// A retired node creates nothing again.
	r.m.set(signer, nil)
	r.m.close()
	if err := os.RemoveAll(r.m.dir); err != nil {
		t.Fatal(err)
	}
	r.m.set(other, nil)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	r.m.sweep(context.Background())
	if _, err := os.Stat(r.m.dir); !os.IsNotExist(err) {
		t.Fatalf("created after close: %v", err)
	}
}

// What a reset or the role's end could not delete does not get a new cursor: it may hold a snapshot revoked since. The old
// cursor is gone first: it would say that records already deleted are there.
func TestSubMirrorRoleWaitsForTheOldData(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root deletes from a read-only directory")
	}
	r := newMirrorRig(t)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	dir := r.m.idDirs()[0]
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	held, err := os.Open(files[0]) // Windows does not delete an open file, the others nothing in a read-only directory
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r.m.apply(&pb.SubMirrorRecords{AfterSeq: 1, Reset_: true})
	if _, err := os.Stat(filepath.Join(r.m.dir, subMirrorStateFile)); !os.IsNotExist(err) {
		t.Errorf("a reset cut in the middle keeps the old cursor: %v", err)
	}
	r.m.set(r.pub, nil)
	if _, on := r.m.cursor(); on {
		t.Error("a mirror again on top of old records")
	}
	_ = held.Close()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.m.set(r.pub, nil)
	r.want(0)
	if _, on := r.m.cursor(); !on {
		t.Fatal("not a mirror once the old records are gone")
	}
}

// While the cursor cannot be deleted, neither are the records it stands for.
func TestSubMirrorKeepsRecordsWithTheirCursor(t *testing.T) {
	r := newMirrorRig(t)
	r.apply(1, r.snapshot("tok-a", "one", 1, time.Hour))
	state := filepath.Join(r.m.dir, subMirrorStateFile)
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "x"), 0o700); err != nil { // os.Remove fails on a directory that is not empty
		t.Fatal(err)
	}
	r.m.set(nil, nil)
	if len(r.m.idDirs()) != 2 {
		t.Fatal("records deleted under a cursor that stayed")
	}
	if r.m.servingKey() != nil {
		t.Fatal("a node that is no mirror any more serves what it could not delete")
	}
}

func TestSubMirrorDiskErrorKeepsCursor(t *testing.T) {
	r := newMirrorRig(t)
	id := submirror.IDOf("tok-b")
	blocker := filepath.Join(r.m.dir, hex.EncodeToString(id[:]))
	if err := os.WriteFile(blocker, nil, 0o600); err != nil { // a file where the directory of tok-b goes
		t.Fatal(err)
	}
	batch := [][]byte{r.snapshot("tok-a", "one", 1, time.Hour), r.snapshot("tok-b", "one", 2, time.Hour)}
	r.apply(2, batch...)
	if seq, _ := r.m.cursor(); seq != 0 {
		t.Fatalf("cursor moved to %d past a record that is not stored", seq)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	r.apply(2, batch...)
	r.want(2, "tok-a one 1", "tok-b one 2")
	if r.m.size != 2*subMirrorBlock {
		t.Fatalf("size = %d after applying twice", r.m.size)
	}
}

func TestSubMirrorFullAndSweep(t *testing.T) {
	r := newMirrorRig(t)
	r.m.max = 2 * subMirrorBlock
	r.apply(2, r.snapshot("tok-a", "one", 1, time.Minute), r.snapshot("tok-a", "two", 2, time.Hour))

	// Full: the expired one makes room first.
	r.now = mirrorNow.Add(2 * time.Minute)
	r.apply(3, r.snapshot("tok-b", "one", 3, time.Hour))
	r.want(3, "tok-a two 2", "tok-b one 3")

	// Still full: a new one is left out, a tombstone works.
	r.apply(4, r.snapshot("tok-b", "two", 4, time.Hour))
	r.want(4, "tok-a two 2", "tok-b one 3")
	r.apply(5, r.tombstone("tok-b", submirror.Device{}, 5))
	r.want(5, "tok-a two 2")

	// A newer one that does not fit takes the older one it replaces with it.
	r.m.max = subMirrorBlock
	big, err := submirror.NewSnapshot(r.priv, "tok-a", "two", submirror.FormatList, 6, mirrorNow, mirrorNow.Add(time.Hour),
		submirror.Answer{Body: []byte(hex.EncodeToString(randomBytes(t, 8<<10)))})
	if err != nil {
		t.Fatal(err)
	}
	r.apply(6, big)
	r.want(6)

	// The sweep removes what expired, what does not verify and what a crash left.
	r.apply(7, r.snapshot("tok-a", "one", 7, time.Hour))
	dir := r.m.idDirs()[0]
	for _, path := range []string{filepath.Join(dir, "junk"), filepath.Join(dir, ".x.tmp-1"), filepath.Join(r.m.dir, ".state.json.tmp-1")} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.open()
	r.m.sweep(context.Background())
	r.want(7, "tok-a one 7")
	if left, _ := filepath.Glob(filepath.Join(r.m.dir, ".*")); len(left) != 0 || r.m.size != subMirrorBlock {
		t.Fatalf("after the sweep: %d temporary files, size %d", len(left), r.m.size)
	}
	r.now = mirrorNow.Add(2 * time.Hour)
	r.m.sweep(context.Background())
	r.want(7)
	if len(r.m.idDirs()) != 0 || r.m.size != 0 {
		t.Fatalf("expired records left: %d directories, size %d", len(r.m.idDirs()), r.m.size)
	}
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// A node that becomes a mirror asks at once, a session cut in the middle goes on from the cursor, and the records arrive
// complete.
func TestSubMirrorPullsOverTheSession(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var records [][]byte
	for seq := uint64(1); seq <= 3; seq++ {
		raw, err := submirror.NewSnapshot(priv, "tok-"+strconv.FormatUint(seq, 10), "one", submirror.FormatList, seq, now, now.Add(time.Hour), submirror.Answer{})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, raw)
	}
	h := newHarness(t, harnessOpts{noStart: true})
	h.a.mirrorEvery, h.a.mirrorAgain = time.Hour, 5*time.Millisecond
	var mu sync.Mutex
	var asked []uint64
	cut := false
	answer := func(c *panelConn, have uint64) *pb.SubMirrorRecords {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, have)
		if have == 1 && !cut {
			cut = true
			c.drop()
			return nil
		}
		if have >= 3 {
			return nil
		}
		return &pb.SubMirrorRecords{AfterSeq: have, Records: records[have : have+1], LastSeq: have + 1, More: have < 2}
	}
	h.panel.mirror.Store(&answer)
	h.start()
	h.waitConnected()

	h.panel.push(&pb.DesiredState{Revision: 1, Settings: &pb.NodeSettings{StatsIntervalS: 10, SubMirrorKey: pub}})
	h.panel.settings.Store(&pb.NodeSettings{StatsIntervalS: 10, SubMirrorKey: pub}) // the reconnect says the same
	eventually(t, func() bool { seq, _ := h.a.mirror.cursor(); return seq == 3 }, "all records")
	mu.Lock()
	got := slices.Clone(asked)
	mu.Unlock()
	if !slices.Equal(got, []uint64{0, 1, 1, 2}) {
		t.Fatalf("asked %v", got)
	}
	files, _ := filepath.Glob(filepath.Join(h.dir, subMirrorDir, "*", "*"))
	if len(files) != 3 || slices.ContainsFunc(files, func(f string) bool { return strings.Contains(f, ".tmp-") }) {
		t.Fatalf("files = %d", len(files))
	}

	// The role taken away while the node was offline ends with the next HelloAck: no desired state need follow.
	h.panel.settings.Store(&pb.NodeSettings{StatsIntervalS: 10})
	h.a.cur.Load().cancel()
	eventually(t, func() bool { _, on := h.a.mirror.cursor(); return !on }, "the end of the role")
	if _, err := os.Stat(filepath.Join(h.dir, subMirrorDir)); !os.IsNotExist(err) {
		t.Fatalf("data after the role went: %v", err)
	}
}
