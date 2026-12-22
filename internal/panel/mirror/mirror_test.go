//go:build !js

package mirror

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/submirror"
)

func mirrorFixture(t *testing.T, selected bool) (*store.Store, *Service, *time.Time) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_mirror', 'mirror', 1)`)
	tokenHash := sha256.Sum256([]byte("private-subscription-token"))
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at)
		VALUES ('usr_mirror', 'mirror', 'grp_mirror', 1, ?, x'01', 1)`, tokenHash[:])
	exec(`INSERT INTO node (id, name, address, state, created_at)
		VALUES ('nod_mirror', 'mirror', 'mirror.example.com', 'active', 1)`)
	if selected {
		exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES ('nod_mirror', 1)`)
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	svc := New(st, bytes.Repeat([]byte{7}, 32), nil, func() time.Time { return now })
	return st, svc, &now
}

func addMirrorDevice(t *testing.T, st *store.Store, hwid string) {
	t.Helper()
	var hash []byte
	if hwid != "" {
		hash = store.HWIDHash("usr_mirror", hwid)
	}
	_, err := st.W.ExecContext(context.Background(), `INSERT INTO device
		(id, user_id, hwid_hash, kind, first_seen_at, last_seen_at, created_at)
		VALUES (?, 'usr_mirror', ?, 'link', 1, 1, 1)`, "dev_"+hwid, hash)
	if err != nil {
		t.Fatal(err)
	}
}

func mirrorView(hwid string) View {
	return View{
		Token:  "private-subscription-token",
		UserID: "usr_mirror",
		HWID:   hwid,
		Format: submirror.FormatList,
		Answer: submirror.Answer{
			Header: http.Header{
				"Content-Type":          {"text/plain"},
				"Subscription-Userinfo": {"upload=1"},
			},
			Body: []byte("server one"),
		},
	}
}

func mirrorRows(t *testing.T, st *store.Store) [][]byte {
	t.Helper()
	rows, err := st.R.QueryContext(context.Background(), `SELECT record FROM sub_mirror_record ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		out = append(out, raw)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func verified(t *testing.T, svc *Service, raw []byte, now time.Time) submirror.Record {
	t.Helper()
	r, err := submirror.Verify(svc.PublicKey(), raw, now)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSaveAndSweep(t *testing.T) {
	ctx := context.Background()
	st, svc, clock := mirrorFixture(t, true)
	const hwid = "private-hardware-id"
	addMirrorDevice(t, st, hwid)
	v := mirrorView(hwid)
	v.Expires = clock.Add(3 * 24 * time.Hour)

	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	rows := mirrorRows(t, st)
	if len(rows) != 1 {
		t.Fatalf("records = %d, want 1", len(rows))
	}
	first := verified(t, svc, rows[0], *clock)
	answer, err := first.Open(v.Token)
	if err != nil || !reflect.DeepEqual(answer, v.Answer) {
		t.Fatalf("opened answer = %#v, %v", answer, err)
	}
	if !first.Expires.Equal(v.Expires) {
		t.Fatalf("expiry = %v, want %v", first.Expires, v.Expires)
	}

	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	v.Answer.Header.Set("Subscription-Userinfo", "upload=999")
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	if got := mirrorRows(t, st); len(got) != 1 || !bytes.Equal(got[0], rows[0]) {
		t.Fatal("unchanged content was written again")
	}

	v.Answer.Body = []byte("server two")
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	secondRaw := mirrorRows(t, st)[0]
	second := verified(t, svc, secondRaw, *clock)
	if second.Seq <= first.Seq {
		t.Fatal("changed body did not advance sequence")
	}

	*clock = clock.Add(25 * time.Hour)
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	third := verified(t, svc, mirrorRows(t, st)[0], *clock)
	if third.Seq <= second.Seq {
		t.Fatal("refresh did not advance sequence")
	}

	*clock = clock.Add(-26 * time.Hour)
	v.Answer.Body = []byte("server three")
	v.Expires = time.Time{}
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	oldRaw := mirrorRows(t, st)[0]
	old := verified(t, svc, oldRaw, *clock)
	if old.Seq <= third.Seq {
		t.Fatal("clock rollback moved sequence backwards")
	}
	if want := clock.Add(MaxAge); !old.Expires.Equal(want) {
		t.Fatalf("maximum expiry = %v, want %v", old.Expires, want)
	}

	if _, err := st.W.ExecContext(ctx, `UPDATE user SET disabled = 1 WHERE id = 'usr_mirror'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	rows = mirrorRows(t, st)
	if len(rows) != 1 {
		t.Fatalf("after sweep: %d records", len(rows))
	}
	tombstone := verified(t, svc, rows[0], *clock)
	if !tombstone.Tombstone || !tombstone.Blocks(old) {
		t.Fatal("tombstone does not block the old snapshot")
	}
	if err := svc.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	again := mirrorRows(t, st)
	if len(again) != 1 || !bytes.Equal(again[0], rows[0]) {
		t.Fatal("second sweep changed the tombstone")
	}

	if _, err := st.W.ExecContext(ctx, `UPDATE user SET disabled = 0 WHERE id = 'usr_mirror'`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	rows = mirrorRows(t, st)
	if len(rows) != 2 {
		t.Fatalf("after re-enabling: %d records", len(rows))
	}
	fresh := verified(t, svc, rows[1], *clock)
	if tombstone.Blocks(fresh) {
		t.Fatal("old tombstone blocks the newer snapshot")
	}

	// Scan every stored column, including ciphertext, for the input secrets.
	dbRows, err := st.R.QueryContext(ctx, `SELECT mirror_id, device, format, seq, issued_at, expires_at,
		user_id, token_hash, hwid_hash, content_hash, record FROM sub_mirror_record`)
	if err != nil {
		t.Fatal(err)
	}
	defer dbRows.Close()
	for dbRows.Next() {
		var columns [11]any
		dest := make([]any, len(columns))
		for i := range columns {
			dest[i] = &columns[i]
		}
		if err := dbRows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for _, column := range columns {
			var b []byte
			switch value := column.(type) {
			case []byte:
				b = value
			case string:
				b = []byte(value)
			}
			if bytes.Contains(b, []byte(v.Token)) || bytes.Contains(b, []byte(hwid)) {
				t.Fatal("database contains a raw token or HWID")
			}
		}
	}
	if err := dbRows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentSaves(t *testing.T) {
	st, svc, _ := mirrorFixture(t, true)
	const count = 20
	for i := 0; i < count; i++ {
		addMirrorDevice(t, st, fmt.Sprintf("hardware-%d", i))
	}
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- svc.Save(context.Background(), mirrorView(fmt.Sprintf("hardware-%d", i)))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := len(mirrorRows(t, st)); got != count {
		t.Fatalf("records = %d, want %d", got, count)
	}
}

func TestNoMirror(t *testing.T) {
	st, svc, clock := mirrorFixture(t, false)
	addMirrorDevice(t, st, "")
	if !svc.Wanted() {
		t.Fatal("initially unwanted")
	}
	if err := svc.Save(context.Background(), mirrorView("")); err != nil {
		t.Fatal(err)
	}
	if len(mirrorRows(t, st)) != 0 || svc.Wanted() {
		t.Fatal("unselected mirror accepted a snapshot or remained wanted")
	}
	*clock = clock.Add(59 * time.Second)
	if svc.Wanted() {
		t.Fatal("wanted before one minute")
	}
	*clock = clock.Add(time.Second)
	if !svc.Wanted() {
		t.Fatal("not wanted after one minute")
	}
}

// A snapshot is written again when the term or a header changes, and when a clock that ran ahead signed the last one.
func TestWhatMakesANewSnapshot(t *testing.T) {
	ctx := context.Background()
	st, svc, clock := mirrorFixture(t, true)
	addMirrorDevice(t, st, "")
	v := mirrorView("")
	var last []byte
	save := func(what string, want bool) {
		t.Helper()
		if err := svc.Save(ctx, v); err != nil {
			t.Fatal(err)
		}
		row := mirrorRows(t, st)[0]
		if !bytes.Equal(row, last) != want {
			t.Fatalf("%s: written %v, want %v", what, !want, want)
		}
		last = row
	}
	save("the first", true)
	save("the same", false)
	v.Expires = clock.Add(30 * 24 * time.Hour)
	save("a term past the greatest age", true)
	v.Answer.Header.Set("Announce", "hello")
	save("a header", true)
	*clock = clock.Add(-time.Hour)
	save("a clock set back", true)
}

// An app that got the credentials of the shared device has a snapshot under its own HWID, which lives as long as that device.
func TestSharedPlace(t *testing.T) {
	ctx := context.Background()
	st, svc, clock := mirrorFixture(t, true)
	addMirrorDevice(t, st, "")
	v := mirrorView("one-too-many")
	if err := svc.Save(ctx, v); err != nil || len(mirrorRows(t, st)) != 0 { // and an app without a device is no error
		t.Fatalf("a device nobody knows: %v, %d records", err, len(mirrorRows(t, st)))
	}
	v.Shared = true
	if err := svc.Save(ctx, v); err != nil {
		t.Fatal(err)
	}
	r := verified(t, svc, mirrorRows(t, st)[0], *clock)
	if r.Device != submirror.DeviceOf(v.Token, v.HWID) {
		t.Fatal("the snapshot is not under the HWID the app sends")
	}
	if err := svc.Sweep(ctx); err != nil || verified(t, svc, mirrorRows(t, st)[0], *clock).Tombstone {
		t.Fatalf("a live snapshot was revoked, %v", err)
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET revoked_at = 1`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(ctx); err != nil || !verified(t, svc, mirrorRows(t, st)[0], *clock).Tombstone {
		t.Fatalf("the snapshot outlived the shared device, %v", err)
	}
}

// failingStore refuses the first tombstone it is given.
type failingStore struct {
	Store
	calls int
}

func (f *failingStore) PutSubMirrorTombstone(ctx context.Context, r store.SubMirrorRecord) (bool, error) {
	if f.calls++; f.calls == 1 {
		return false, errors.New("no")
	}
	return f.Store.PutSubMirrorTombstone(ctx, r)
}

// More than one batch is revoked in one sweep, and a scope that fails is reported and does not stop the others.
func TestSweepOfManyDevices(t *testing.T) {
	ctx := context.Background()
	st, svc, _ := mirrorFixture(t, true)
	const count = sweepBatchSize + 5
	for i := range count {
		hwid := fmt.Sprintf("hardware-%d", i)
		addMirrorDevice(t, st, hwid)
		if err := svc.Save(ctx, mirrorView(hwid)); err != nil {
			t.Fatal(err)
		}
	}
	left := func() (n int) {
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FROM sub_mirror_record WHERE format <> 0`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET revoked_at = 1 WHERE id IN ('dev_hardware-1', 'dev_hardware-2')`); err != nil {
		t.Fatal(err)
	}
	svc.store = &failingStore{Store: st}
	if err := svc.Sweep(ctx); err == nil || left() != count-1 {
		t.Fatalf("a failing scope: %v, %d snapshots left", err, left())
	}
	svc.store = st
	if _, err := st.W.ExecContext(ctx, `UPDATE device SET revoked_at = 1`); err != nil {
		t.Fatal(err)
	}
	if err := svc.Sweep(ctx); err != nil || left() != 0 {
		t.Fatalf("sweep: %v, %d snapshots left", err, left())
	}
}

// An answer too large for a record is left out, and is no error of the fetch.
func TestTooLargeAnswer(t *testing.T) {
	st, svc, _ := mirrorFixture(t, true)
	addMirrorDevice(t, st, "")
	v := mirrorView("")
	v.Answer.Body = make([]byte, 9<<20)
	if err := svc.Save(context.Background(), v); err != nil || len(mirrorRows(t, st)) != 0 {
		t.Fatalf("Save = %v with %d records", err, len(mirrorRows(t, st)))
	}
}
