package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

// The rows go in only in the order of their sequence numbers and only for a live person and device, what is no longer live is found
// once per scope, and a tombstone erases what it covers and nothing else.
func subMirrorStoreProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := st.R.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_sm', 'mirror group', 1)`)
	exec(`INSERT INTO node (id, name, address, state, created_at)
		VALUES ('nod_sm', 'mirror node', 'mirror.example.com', 'active', 1)`)

	var ids [6][32]byte
	var devices [6][16]byte
	var tokenHashes [6][32]byte
	for i := range ids {
		ids[i][0] = byte(i + 1)
		devices[i][0] = byte(i + 1)
		tokenHashes[i] = sha256.Sum256([]byte(fmt.Sprintf("token-%d", i)))
		user := fmt.Sprintf("usr_sm_%d", i)
		exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at)
			VALUES (?, ?, 'grp_sm', 1, ?, x'01', 1)`, user, user, tokenHashes[i][:])
		var hwidHash any // NULL for the shared device: a nil []byte is an empty blob on D1
		if i != 5 {
			hwidHash = HWIDHash(user, fmt.Sprintf("hwid-%d", i))
		}
		exec(`INSERT INTO device (id, user_id, hwid_hash, kind, first_seen_at, last_seen_at, created_at)
			VALUES (?, ?, ?, 'link', 1, 1, 1)`, fmt.Sprintf("dev_sm_%d", i), user, hwidHash)
	}
	record := func(i int, seq uint64) SubMirrorRecord {
		var hwidHash []byte
		if i != 5 {
			hwidHash = HWIDHash(fmt.Sprintf("usr_sm_%d", i), fmt.Sprintf("hwid-%d", i))
		}
		return SubMirrorRecord{
			MirrorID: ids[i], Device: devices[i], Format: 1, Seq: seq,
			Issued: time.Unix(100, 0), Expires: time.Unix(200, 0),
			UserID: fmt.Sprintf("usr_sm_%d", i), TokenHash: tokenHashes[i][:],
			HWIDHash: hwidHash, ContentHash: []byte{byte(seq)}, Record: []byte{byte(seq)},
		}
	}
	put := func(r SubMirrorRecord, want bool) {
		t.Helper()
		got, err := st.PutSubMirrorSnapshot(ctx, r, time.Unix(150, 0))
		if err != nil || got != want {
			t.Fatalf("put seq %d = %v, %v; want %v", r.Seq, got, err, want)
		}
	}
	state, err := st.SubMirrorState(ctx, ids[0], devices[0], 1)
	if err != nil || state.MaxSeq != 0 || state.ContentHash != nil {
		t.Fatalf("initial state = %+v, %v", state, err)
	}
	put(record(0, 1), false)
	mirrored := func(want bool) {
		t.Helper()
		now := time.Unix(150, 0)
		if data, err := st.Access().SubscriptionData(ctx, "usr_sm_0", now, true, now, nil); err != nil || data.Mirrored != want {
			t.Fatalf("a subscription's view says mirrored %v, %v; want %v", data.Mirrored, err, want)
		}
	}
	mirrored(false)
	exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES ('nod_sm', 1)`)
	mirrored(true)
	put(record(0, 1), true)
	put(record(0, 2), true)
	put(record(0, 2), false)
	put(record(0, 1), false)
	// One made before the stored one does not replace it, however late it comes; one of a clock that ran ahead is replaced.
	overtaken := record(0, 3)
	overtaken.Issued = time.Unix(99, 0)
	put(overtaken, false)
	exec(`UPDATE sub_mirror_record SET issued_at = 151`)
	put(overtaken, true)
	exec(`UPDATE sub_mirror_record SET issued_at = 100, seq = 2, content_hash = x'02'`)
	state, err = st.SubMirrorState(ctx, ids[0], devices[0], 1)
	if err != nil || state.MaxSeq != 2 || !bytes.Equal(state.ContentHash, []byte{2}) ||
		!state.Issued.Equal(time.Unix(100, 0)) {
		t.Fatalf("replaced state = %+v, %v", state, err)
	}

	for i := 1; i < 6; i++ {
		put(record(i, uint64(i+2)), true)
	}
	// A second view of one person must still yield only one person scope.
	extra := record(0, 8)
	extra.Format = 2
	put(extra, true)

	exec(`UPDATE user SET disabled = 1 WHERE id = 'usr_sm_0'`)
	exec(`UPDATE user SET sub_token_hash = x'99' WHERE id = 'usr_sm_1'`)
	exec(`DELETE FROM user WHERE id = 'usr_sm_2'`)
	exec(`UPDATE device SET revoked_at = 1 WHERE id = 'dev_sm_3'`)
	exec(`UPDATE device SET blocked_at = 1 WHERE id = 'dev_sm_4'`)
	for i := 0; i < 5; i++ {
		put(record(i, 9), false)
	}
	// The shared device is identified by SQL NULL and remains live.
	put(record(5, 9), true)

	dead, err := st.DeadSubMirrorSnapshots(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(dead) != 5 {
		t.Fatalf("dead scopes = %#v, want 5", dead)
	}
	for i := 0; i < 5; i++ {
		want := SubMirrorDead{MirrorID: ids[i]}
		if i >= 3 {
			want.Device = devices[i]
		}
		found := false
		for _, got := range dead {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing dead scope %#v in %#v", want, dead)
		}
	}

	tombstone := func(id [32]byte, device [16]byte, seq uint64, want bool) {
		t.Helper()
		ok, err := st.PutSubMirrorTombstone(ctx, SubMirrorRecord{
			MirrorID: id, Device: device, Seq: seq,
			Issued: time.Unix(100, 0), Expires: time.Unix(200, 0), Record: []byte{byte(seq)},
		})
		if err != nil || ok != want {
			t.Fatalf("tombstone seq %d = %v, %v; want %v", seq, ok, err, want)
		}
	}
	tombstone(ids[0], [16]byte{}, 9, false)
	tombstone(ids[0], [16]byte{}, 10, true)
	if n := count(`SELECT count(*) FROM sub_mirror_record WHERE mirror_id = ? AND format <> 0`, ids[0][:]); n != 0 {
		t.Fatalf("person tombstone left %d snapshots", n)
	}
	if n := count(`SELECT count(*) FROM sub_mirror_record WHERE mirror_id = ?`, ids[1][:]); n != 1 {
		t.Fatalf("person tombstone affected another person: %d rows", n)
	}

	// Two devices of a live person demonstrate that a device tombstone is scoped.
	otherDevice := [16]byte{99}
	otherHash := HWIDHash("usr_sm_5", "second-hwid")
	exec(`INSERT INTO device (id, user_id, hwid_hash, kind, first_seen_at, last_seen_at, created_at)
		VALUES ('dev_sm_second', 'usr_sm_5', ?, 'link', 1, 1, 1)`, otherHash)
	other := record(5, 11)
	other.Device, other.HWIDHash = otherDevice, otherHash
	put(other, true)
	tombstone(ids[5], devices[5], 12, false) // live: nothing to revoke
	tombstone(ids[5], [16]byte{}, 12, false)
	exec(`UPDATE device SET revoked_at = 1 WHERE id = 'dev_sm_5'`)
	tombstone(ids[5], [16]byte{}, 12, false) // the person is live, only the device is gone
	tombstone(ids[5], devices[5], 12, true)
	if n := count(`SELECT count(*) FROM sub_mirror_record WHERE mirror_id = ? AND device = ? AND format = 1`,
		ids[5][:], otherDevice[:]); n != 1 {
		t.Fatal("device tombstone erased another device")
	}
	if n := count(`SELECT count(*) FROM sub_mirror_record WHERE mirror_id = ? AND device = ? AND format = 1`,
		ids[5][:], devices[5][:]); n != 0 {
		t.Fatal("device tombstone left its snapshot")
	}

	// Every way a person's access ends, and a term made shorter than the snapshot, on the one device that is still live.
	for i, c := range []struct{ off, on string }{
		{`status = 'limited'`, `status = 'active'`},
		{`status = 'expired'`, `status = 'active'`},
		{`expires_at = 199`, `expires_at = 200`},
	} {
		seq := uint64(13 + 2*i)
		other.Seq = seq
		put(other, true)
		exec(`UPDATE user SET ` + c.off + ` WHERE id = 'usr_sm_5'`)
		other.Seq = seq + 1
		put(other, false)
		if dead, err = st.DeadSubMirrorSnapshots(ctx, 100); err != nil || !slices.Contains(dead, SubMirrorDead{MirrorID: ids[5]}) {
			t.Fatalf("%s: dead scopes %#v, %v", c.off, dead, err)
		}
		exec(`UPDATE user SET ` + c.on + ` WHERE id = 'usr_sm_5'`)
		tombstone(ids[5], [16]byte{}, seq+1, false) // back since the scan
		exec(`UPDATE user SET ` + c.off + ` WHERE id = 'usr_sm_5'`)
		tombstone(ids[5], [16]byte{}, seq+1, true)
		exec(`UPDATE user SET ` + c.on + ` WHERE id = 'usr_sm_5'`)
	}
	// A key of the person is no device of the link.
	exec(`UPDATE device SET kind = 'key' WHERE id = 'dev_sm_second'`)
	other.Seq = 19
	put(other, false)

	if err := st.PruneSubMirror(ctx, time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	if n := count(`SELECT count(*) FROM sub_mirror_record`); n != 1 {
		t.Fatalf("prune left %d rows, want the newest", n)
	}
	if n := count(`SELECT count(*) FROM sub_mirror_record WHERE seq = 18`); n != 1 {
		t.Fatal("prune did not keep the highest sequence")
	}
}

// A mirror node gets the records after the one it has, in order and in small batches that skip none, one that is ahead is
// told to start over, and no other node gets anything. Retiring a node ends its mirror role.
func subMirrorBatchProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO node (id, name, address, state, created_at)
		VALUES ('nod_smb', 'batch mirror', 'batch.example.com', 'active', 1)`)
	put := func(seq int, size int) {
		t.Helper()
		var id [32]byte
		var device [16]byte
		id[0], id[1], id[2] = 0xb0, byte(seq), byte(seq>>8)
		exec(`INSERT INTO sub_mirror_record (mirror_id, device, format, seq, issued_at, expires_at,
			user_id, token_hash, hwid_hash, content_hash, record) VALUES (?, ?, 1, ?, 1, 2, 'u', x'01', NULL, x'01', ?)`,
			id[:], device[:], seq, bytes.Repeat([]byte{byte(seq)}, size))
	}
	// firsts are the first bytes of the records, which put made the sequence number.
	get := func(after uint64, maxBytes int, firsts []byte, last uint64, more, reset bool) {
		t.Helper()
		b, err := st.SubMirrorRecordsAfter(ctx, "nod_smb", after, maxBytes)
		if err != nil {
			t.Fatal(err)
		}
		var got []byte
		for _, r := range b.Records {
			got = append(got, r[0])
		}
		if !bytes.Equal(got, firsts) || b.LastSeq != last || b.More != more || b.Reset != reset {
			t.Fatalf("after %d = %v, last %d, more %v, reset %v; want %v, %d, %v, %v", after, got, b.LastSeq, b.More, b.Reset,
				firsts, last, more, reset)
		}
	}
	mirrorFlag := func(want bool) {
		t.Helper()
		if n, err := st.Node(ctx, "nod_smb"); err != nil || n.SubMirror != want {
			t.Fatalf("node mirror flag = %v, %v; want %v", n.SubMirror, err, want)
		}
	}

	exec(`DELETE FROM sub_mirror_record`)
	mirrorFlag(false)
	get(0, 1000, nil, 0, false, false)
	get(7, 1000, nil, 0, false, false) // no mirror: nothing, not even a reset
	choices := func(want ...SubMirrorChoice) {
		t.Helper()
		if got, err := st.SubMirrorChoices(ctx); err != nil || !slices.Equal(got, want) {
			t.Fatalf("chosen mirrors = %v, %v; want %v", got, err, want)
		}
	}
	choices()
	exec(`INSERT INTO sub_mirror (node_id, created_at, name) VALUES ('nod_smb', 1, 'm1.example.com')`)
	choices(SubMirrorChoice{NodeID: "nod_smb", CreatedAt: 1, Name: "m1.example.com"})
	mirrorFlag(true)
	get(0, 1000, nil, 0, false, false)
	get(7, 1000, nil, 0, false, true) // an empty table and a node that holds something

	for seq, size := range []int{100, 100, 100, 1000} {
		put(seq+1, size)
	}
	get(0, 250, []byte{1, 2}, 2, true, false)
	get(2, 250, []byte{3}, 3, true, false)
	get(3, 250, []byte{4}, 4, false, false) // one larger than the limit goes alone
	get(4, 250, nil, 0, false, false)
	get(5, 250, nil, 0, false, true)
	get(math.MaxUint64, 250, nil, 0, false, true)

	exec(`DELETE FROM sub_mirror_record`)
	for seq := 1; seq <= 201; seq++ {
		put(seq, 1)
	}
	b, err := st.SubMirrorRecordsAfter(ctx, "nod_smb", 0, 1<<20)
	if err != nil || len(b.Records) != 200 || b.LastSeq != 200 || !b.More {
		t.Fatalf("201 records: %d, last %d, more %v, %v", len(b.Records), b.LastSeq, b.More, err)
	}

	if err := st.RetireNode(ctx, "nod_smb", time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	mirrorFlag(false)
	get(0, 1000, nil, 0, false, false)
	// A retired node is refused by the query itself, whatever the table holds.
	exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES ('nod_smb', 1)`)
	get(0, 1000, nil, 0, false, false)
	choices()
}

// A node is chosen, renamed and dropped; a rename keeps its pass and forgets what it reported under the old name.
func subMirrorChosenProof(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := func(i int) string { return fmt.Sprintf("nod_c%d", i) }
	name := func(i int) string { return fmt.Sprintf("m%d.example.com", i) }
	for i := range MaxSubMirrors + 1 {
		exec(`INSERT INTO node (id, name, address, state, created_at) VALUES (?, ?, 'x.example.com', 'active', 1)`, id(i), id(i))
	}
	set := func(i int, name string, at int64, want error) {
		t.Helper()
		if err := st.SetSubMirror(ctx, id(i), name, time.Unix(at, 0)); !errors.Is(err, want) {
			t.Fatalf("set %d %s = %v, want %v", i, name, err, want)
		}
	}
	first := func() SubMirror {
		t.Helper()
		rows, err := st.SubMirrors(ctx)
		if err != nil || len(rows) == 0 {
			t.Fatalf("mirrors = %v, %v", rows, err)
		}
		return rows[0]
	}

	set(0, name(0), 10, nil)
	set(1, name(0), 11, ErrConflict)
	if err := st.SetSubMirror(ctx, "nod_none", name(1), time.Unix(11, 0)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown node = %v", err)
	}
	for _, of := range []string{name(0), "other.example.com"} {
		if err := st.SetSubMirrorStatus(ctx, id(0), of, fmt.Sprintf(`{"name":%q}`, of), time.Unix(1000, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for seq, issued := range []int64{500, 820, 821} { // the last one is not three minutes old at the report
		exec(`INSERT INTO sub_mirror_record (mirror_id, device, format, seq, issued_at, expires_at, user_id, token_hash, content_hash, record)
			VALUES (zeroblob(32), zeroblob(16), ?, ?, ?, 9999, 'u', x'01', x'01', x'01')`, seq+1, seq+1, issued)
	}
	set(0, name(0), 13, nil)
	if m := first(); m.Status != `{"name":"m0.example.com"}` || m.StatusAt.Unix() != 1000 || m.DueSeq != 2 || m.CreatedAt.Unix() != 10 || m.NodeName != id(0) {
		t.Fatalf("the same name again = %+v", m)
	}
	set(0, "new.example.com", 14, nil)
	if m := first(); m.Status != "" || m.StatusAt.Unix() != 0 || m.CreatedAt.Unix() != 10 || m.Name != "new.example.com" {
		t.Fatalf("another name = %+v", m)
	}
	if n, err := st.Node(ctx, id(0)); err != nil || !n.SubMirror || n.SubMirrorName != "new.example.com" || n.SubMirrorAt != 10 {
		t.Fatalf("the node's row = %v %q %d, %v", n.SubMirror, n.SubMirrorName, n.SubMirrorAt, err)
	}

	for i := 1; i < MaxSubMirrors; i++ {
		set(i, name(i), 20, nil)
	}
	set(MaxSubMirrors, name(MaxSubMirrors), 21, ErrSubMirrorLimit)
	set(1, "other.example.com", 21, nil) // the limit does not stop a rename
	if got, was, err := st.DeleteSubMirror(ctx, id(1)); err != nil || !was || got != "other.example.com" {
		t.Fatalf("delete = %q, %v, %v", got, was, err)
	}
	if _, was, err := st.DeleteSubMirror(ctx, id(1)); err != nil || was {
		t.Fatalf("delete again = %v, %v", was, err)
	}
	set(MaxSubMirrors, name(MaxSubMirrors), 22, nil)
	if err := st.RetireNode(ctx, id(2), time.Unix(30, 0)); err != nil {
		t.Fatal(err)
	}
	set(2, name(2), 31, ErrNotFound)
	exec(`INSERT INTO sub_mirror (node_id, name, created_at) VALUES (?, 'late.example.com', 31)`, id(2)) // and is not listed, whatever the table holds
	if rows, err := st.SubMirrors(ctx); err != nil || len(rows) != MaxSubMirrors-1 {
		t.Fatalf("mirrors in the end = %v, %v", rows, err)
	}
	exec(`UPDATE sub_mirror SET created_at = 1 WHERE node_id = ?`, id(5)) // the order the apps get them in
	if rows, err := st.SubMirrorChoices(ctx); err != nil || len(rows) != MaxSubMirrors-1 || rows[0].NodeID != id(5) || rows[1].NodeID != id(0) {
		t.Fatalf("chosen in the end = %v, %v", rows, err)
	}
}
