package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"
)

// SubMirrorRecord is a signed snapshot or tombstone and its panel-side metadata.
type SubMirrorRecord struct {
	MirrorID    [32]byte
	Device      [16]byte
	Format      uint8
	Seq         uint64
	Issued      time.Time
	Expires     time.Time
	UserID      string
	TokenHash   []byte
	HWIDHash    []byte
	ContentHash []byte
	Record      []byte
}

// SubMirrorState is read in one query so its counter and view describe the same database state.
type SubMirrorState struct {
	MaxSeq      uint64
	ContentHash []byte
	Issued      time.Time
}

// SubMirrorDead identifies either a whole person or one device that needs a tombstone.
type SubMirrorDead struct {
	MirrorID [32]byte
	Device   [16]byte
}

// Both predicates use the alias r so writes and revocation scans agree on what is live. A person whose term ended or whose quota
// ran out is not, nor is a snapshot that would outlive a term made shorter since.
const subMirrorPersonLive = `EXISTS (
	SELECT 1 FROM user u
	WHERE u.id = r.user_id AND u.sub_token_hash = r.token_hash AND u.disabled = 0 AND u.status = 'active'
		AND (u.expires_at IS NULL OR u.expires_at >= r.expires_at)
)`

const subMirrorDeviceLive = `EXISTS (
	SELECT 1 FROM device d
	WHERE d.user_id = r.user_id AND d.hwid_hash IS r.hwid_hash
		AND d.kind = 'link' AND d.revoked_at IS NULL AND d.blocked_at IS NULL
)`

// SubMirrorState returns the global sequence and the requested view.
func (s *Store) SubMirrorState(
	ctx context.Context, mirrorID [32]byte, device [16]byte, format uint8,
) (SubMirrorState, error) {
	var state SubMirrorState
	var maxSeq, issued int64
	err := s.R.QueryRowContext(ctx, `
		SELECT COALESCE((SELECT MAX(seq) FROM sub_mirror_record), 0),
			(SELECT content_hash FROM sub_mirror_record
			 WHERE mirror_id = ? AND device = ? AND format = ?),
			COALESCE((SELECT issued_at FROM sub_mirror_record
			 WHERE mirror_id = ? AND device = ? AND format = ?), 0)`,
		mirrorID[:], device[:], int64(format), mirrorID[:], device[:], int64(format),
	).Scan(&maxSeq, &state.ContentHash, &issued)
	if err != nil {
		return SubMirrorState{}, err
	}
	state.MaxSeq = uint64(maxSeq)
	if state.ContentHash != nil {
		state.Issued = fromUnix(issued)
	}
	return state, nil
}

// PutSubMirrorSnapshot writes only while there is a mirror, the person and device are live and the sequence is globally new. A
// snapshot issued later stays, unless its time is still to come at now: a clock that ran ahead made it.
func (s *Store) PutSubMirrorSnapshot(ctx context.Context, r SubMirrorRecord, now time.Time) (bool, error) {
	if r.Seq == 0 || r.Seq > math.MaxInt64 || r.Format == 0 || r.Format > 5 {
		return false, errors.New("store: invalid mirror snapshot")
	}

	query := `
		WITH r AS (
			SELECT ?1 AS mirror_id, ?2 AS device, ?3 AS format, ?4 AS seq,
				?5 AS issued_at, ?6 AS expires_at, ?7 AS user_id, ?8 AS token_hash,
				?9 AS hwid_hash, ?10 AS content_hash, ?11 AS record
		)
		INSERT INTO sub_mirror_record
			(mirror_id, device, format, seq, issued_at, expires_at,
			 user_id, token_hash, hwid_hash, content_hash, record)
		SELECT r.mirror_id, r.device, r.format, r.seq, r.issued_at, r.expires_at,
			r.user_id, r.token_hash, r.hwid_hash, r.content_hash, r.record
		FROM r
		WHERE EXISTS (SELECT 1 FROM sub_mirror)
			AND NOT EXISTS (SELECT 1 FROM sub_mirror_record WHERE seq >= r.seq)
			AND ` + subMirrorPersonLive + `
			AND ` + subMirrorDeviceLive + `
		ON CONFLICT (mirror_id, device, format) DO UPDATE SET
			seq = excluded.seq,
			issued_at = excluded.issued_at,
			expires_at = excluded.expires_at,
			user_id = excluded.user_id,
			token_hash = excluded.token_hash,
			hwid_hash = excluded.hwid_hash,
			content_hash = excluded.content_hash,
			record = excluded.record
		WHERE sub_mirror_record.issued_at <= excluded.issued_at OR sub_mirror_record.issued_at > ?12`

	result, err := s.W.ExecContext(ctx, query,
		r.MirrorID[:], r.Device[:], int64(r.Format), int64(r.Seq),
		unix(r.Issued), unix(r.Expires), r.UserID, r.TokenHash, hwidArg(r.HWIDHash), r.ContentHash, r.Record, unix(now),
	)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// DeadSubMirrorSnapshots returns each dead person's scope once, or the scopes of its dead devices.
func (s *Store) DeadSubMirrorSnapshots(ctx context.Context, limit int) ([]SubMirrorDead, error) {
	if limit <= 0 {
		return nil, nil
	}

	query := `
		SELECT DISTINCT r.mirror_id,
			CASE WHEN NOT ` + subMirrorPersonLive + ` THEN zeroblob(16) ELSE r.device END AS dead_device
		FROM sub_mirror_record r
		WHERE r.format <> 0
			AND (NOT ` + subMirrorPersonLive + ` OR NOT ` + subMirrorDeviceLive + `)
		ORDER BY r.mirror_id, dead_device
		LIMIT ?`

	rows, err := s.R.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SubMirrorDead
	for rows.Next() {
		var id, device []byte
		if err := rows.Scan(&id, &device); err != nil {
			return nil, err
		}
		if len(id) != 32 || len(device) != 16 {
			return nil, errors.New("store: invalid mirror scope")
		}
		var dead SubMirrorDead
		copy(dead.MirrorID[:], id)
		copy(dead.Device[:], device)
		out = append(out, dead)
	}
	return out, rows.Err()
}

// PutSubMirrorTombstone atomically replaces every covered row with one signed tombstone. It writes nothing when the scope is live
// again: a person switched back on since the scan may already have a new snapshot.
func (s *Store) PutSubMirrorTombstone(ctx context.Context, r SubMirrorRecord) (bool, error) {
	if r.Seq == 0 || r.Seq > math.MaxInt64 || r.Format != 0 {
		return false, errors.New("store: invalid mirror tombstone")
	}

	scope, dead := `r.mirror_id = ?`, `NOT `+subMirrorPersonLive
	args := []any{r.MirrorID[:]}
	if r.Device != ([16]byte{}) {
		scope += ` AND r.device = ?`
		dead = `(` + dead + ` OR NOT ` + subMirrorDeviceLive + `)`
		args = append(args, r.Device[:])
	}

	_, err := s.batch(ctx,
		guard(`NOT EXISTS (SELECT 1 FROM sub_mirror_record WHERE seq >= ?)`, int64(r.Seq)),
		guard(`EXISTS (SELECT 1 FROM sub_mirror_record r WHERE `+scope+` AND r.format <> 0 AND `+dead+`)`, args...),
		Stmt{Query: `DELETE FROM sub_mirror_record AS r WHERE ` + scope, Args: args},
		Stmt{
			Query: `INSERT INTO sub_mirror_record
				(mirror_id, device, format, seq, issued_at, expires_at,
				 user_id, token_hash, hwid_hash, content_hash, record)
				VALUES (?, ?, 0, ?, ?, ?, '', x'', NULL, x'', ?)`,
			Args: []any{r.MirrorID[:], r.Device[:], int64(r.Seq), unix(r.Issued), unix(r.Expires), r.Record},
		},
	)
	if errors.Is(err, errGuard) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// PruneSubMirror retains the highest sequence even after its record expires, because it is the counter.
func (s *Store) PruneSubMirror(ctx context.Context, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `
		DELETE FROM sub_mirror_record
		WHERE expires_at <= ? AND seq < (SELECT MAX(seq) FROM sub_mirror_record)`, unix(now))
	return err
}

// SubMirrorBatch is what one mirror node is sent at a time.
type SubMirrorBatch struct {
	Records [][]byte // signed records in the order of their sequence numbers
	LastSeq uint64   // every record that exists up to this number, from the one asked for on, is in Records
	More    bool     // there are records after LastSeq
	Reset   bool     // the node is ahead of the panel: it must drop what it has and start from 0
}

// subMirrorNode is true while the node of the parameter ?1 is a mirror and not retired.
const subMirrorNode = `EXISTS (SELECT 1 FROM sub_mirror m JOIN node n ON n.id = m.node_id
	WHERE m.node_id = ?1 AND n.state <> 'retired')`

// subMirrorSizes gives one row even when there are no records, for the newest number. The limit stands inside: outside, every
// batch of a node's first transfer would read and sort all the records left.
const subMirrorSizes = `
	SELECT COALESCE(r.seq, 0), COALESCE(r.size, 0), COALESCE((SELECT MAX(seq) FROM sub_mirror_record), 0)
	FROM (SELECT 1) LEFT JOIN (
		SELECT seq, length(record) AS size FROM sub_mirror_record WHERE seq > ?2 ORDER BY seq LIMIT 200
	) r ON TRUE
	WHERE ` + subMirrorNode + `
	ORDER BY r.seq`

// SubMirrorRecordsAfter returns the records after the sequence number after, at most maxBytes of them but always at least
// one; nothing for a node that is no mirror. D1 returns a BLOB as an array of numbers, so a batch must be small: the sizes
// are read first and only the records that fit after them.
//
// A record that is replaced between the two reads leaves the range for a higher number, and no record can appear inside
// it (a write takes a number above all others), so LastSeq stays the number up to which nothing that exists is skipped.
func (s *Store) SubMirrorRecordsAfter(ctx context.Context, nodeID string, after uint64, maxBytes int) (SubMirrorBatch, error) {
	var batch SubMirrorBatch
	from := int64(min(after, 1<<53-1)) // D1 takes no larger integer, and no sequence number gets there
	rows, err := s.R.QueryContext(ctx, subMirrorSizes, nodeID, from)
	if err != nil {
		return batch, err
	}
	defer rows.Close()
	var cut, newest int64
	var size int
	mirror := false
	for rows.Next() {
		var seq int64
		var n int
		if err := rows.Scan(&seq, &n, &newest); err != nil {
			return SubMirrorBatch{}, err
		}
		mirror = true
		if seq == 0 || cut != 0 && size+n > maxBytes {
			break
		}
		cut, size = seq, size+n
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return SubMirrorBatch{}, err
	}
	switch {
	case !mirror:
		return batch, nil
	case after > uint64(newest):
		batch.Reset = true
		return batch, nil
	case cut == 0:
		return batch, nil
	}
	records, err := s.R.QueryContext(ctx, `
		SELECT record FROM sub_mirror_record WHERE seq > ?2 AND seq <= ?3 AND `+subMirrorNode+` ORDER BY seq`,
		nodeID, from, cut)
	if err != nil {
		return batch, err
	}
	defer records.Close()
	for records.Next() {
		var record []byte
		if err := records.Scan(&record); err != nil {
			return SubMirrorBatch{}, err
		}
		batch.Records = append(batch.Records, record)
	}
	if err := records.Err(); err != nil {
		return SubMirrorBatch{}, err
	}
	batch.LastSeq, batch.More = uint64(cut), cut < newest
	return batch, nil
}

// SubMirrorChoice is a node the owner chose as a mirror.
type SubMirrorChoice struct {
	NodeID    string
	CreatedAt int64  // of its row, as stored
	Name      string // "" = it has none yet
}

// SubMirrorChoices returns the chosen nodes that are not retired, in the order they were chosen.
func (s *Store) SubMirrorChoices(ctx context.Context) ([]SubMirrorChoice, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT m.node_id, m.created_at, m.name FROM sub_mirror m JOIN node n ON n.id = m.node_id
		WHERE n.state <> 'retired' ORDER BY m.created_at, m.node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubMirrorChoice
	for rows.Next() {
		var c SubMirrorChoice
		if err := rows.Scan(&c.NodeID, &c.CreatedAt, &c.Name); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MaxSubMirrors is how many mirrors a panel can have: the app takes no more addresses.
const MaxSubMirrors = 8

// ErrSubMirrorLimit: the panel has MaxSubMirrors mirrors.
var ErrSubMirrorLimit = errors.New("store: too many subscription mirrors")

// SubMirror is a chosen node as the owner sees it.
type SubMirror struct {
	NodeID, NodeName, Name string
	CreatedAt              time.Time
	Status                 string // agent.v1.SubMirrorStatus as protojson, "" = none with this name
	StatusAt               time.Time
	DueSeq                 uint64 // the newest record that was subMirrorGrace old at StatusAt: the node must have had it
}

// subMirrorGrace is how long a record may take to reach a mirror, which asks once a minute.
const subMirrorGrace = 3 * time.Minute

// SubMirrors returns the mirrors in the order they were chosen.
// Without a status there is nothing to compare, and the search for DueSeq would read every record to find none.
func (s *Store) SubMirrors(ctx context.Context) ([]SubMirror, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT m.node_id, n.name, m.name, m.created_at, m.status_json, m.status_at,
			CASE WHEN m.status_at = 0 THEN 0 ELSE
				COALESCE((SELECT r.seq FROM sub_mirror_record r WHERE r.issued_at <= m.status_at - ? ORDER BY r.seq DESC LIMIT 1), 0) END AS due_seq
		FROM sub_mirror m JOIN node n ON n.id = m.node_id
		WHERE n.state <> 'retired' ORDER BY m.created_at, m.node_id`, int64(subMirrorGrace/time.Second))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubMirror
	for rows.Next() {
		var m SubMirror
		var created, at, due int64
		if err := rows.Scan(&m.NodeID, &m.NodeName, &m.Name, &created, &m.Status, &at, &due); err != nil {
			return nil, err
		}
		m.CreatedAt, m.StatusAt, m.DueSeq = fromUnix(created), fromUnix(at), uint64(due)
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetSubMirror makes the node a mirror with this name, or renames the one it is; a rename keeps its pass and drops the status,
// which was about the other name. ErrConflict: another mirror has the name. ErrNotFound: no such node, or a retired one.
func (s *Store) SetSubMirror(ctx context.Context, nodeID, name string, now time.Time) error {
	res, err := s.W.ExecContext(ctx, `
		INSERT INTO sub_mirror (node_id, name, created_at)
		SELECT id, ?2, ?3 FROM node WHERE id = ?1 AND state <> 'retired'
			AND ((SELECT count(*) FROM sub_mirror) < ?4 OR EXISTS (SELECT 1 FROM sub_mirror WHERE node_id = ?1))
		ON CONFLICT (node_id) DO UPDATE SET name = excluded.name,
			status_json = CASE WHEN sub_mirror.name = excluded.name THEN sub_mirror.status_json ELSE '' END,
			status_at = CASE WHEN sub_mirror.name = excluded.name THEN sub_mirror.status_at ELSE 0 END`,
		nodeID, name, unix(now), MaxSubMirrors)
	if fleetIsUnique(err) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 0 {
		return err
	}
	node, err := s.Node(ctx, nodeID)
	if err != nil {
		return err
	}
	if node.State == "retired" {
		return ErrNotFound
	}
	return ErrSubMirrorLimit
}

// DeleteSubMirror makes the node a mirror no more and returns the name it had; false when it was none.
func (s *Store) DeleteSubMirror(ctx context.Context, nodeID string) (name string, was bool, err error) {
	err = s.W.QueryRowContext(ctx, `DELETE FROM sub_mirror WHERE node_id = ? RETURNING name`, nodeID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

// SetSubMirrorStatus keeps what a mirror reports of itself under name; nothing for a node that is none or has another name.
func (s *Store) SetSubMirrorStatus(ctx context.Context, nodeID, name, status string, now time.Time) error {
	_, err := s.W.ExecContext(ctx, `UPDATE sub_mirror SET status_json = ?, status_at = ? WHERE node_id = ? AND name = ?`, status, unix(now), nodeID, name)
	return err
}
