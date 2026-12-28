// Package store owns the panel's database, embedded migrations, and the plain-SQL
// queries the other modules use.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/base32"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mistgate/internal/reqid"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	// ErrNotFound is returned when a looked-up row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrSetupClosed is returned when the first admin cannot be created: the token is
	// unknown, used or expired, or an admin already exists.
	ErrSetupClosed = errors.New("store: setup closed")
)

// Store wraps the writer and read pools. The VPS backend uses one writer connection
// and a read pool; the D1 backend uses the same binding for both pools.
type Store struct {
	W, R           *sql.DB
	path           string        // the SQLite file ("" on D1)
	durableMu      sync.Mutex    // batchDurable changes how the writing connection commits
	readGate       chan struct{} // admits read batches in arrival order; nil: plain transactions on R
	readMu         sync.Mutex
	readers        []*reader // idle read-batch connections; the last one was used most recently
	writeStmtCache batchStmtCache
	batchRetry     chan struct{} // Serializes local retries after concurrent batches fail their guards.
	batchRetryOnce sync.Once

	loginFailureSwept atomic.Int64 // unix time RecordLoginFailure last dropped stale rows
}

func (s *Store) lockBatchRetry(ctx context.Context) error {
	// Initialize lazily so opened stores and zero-value test stores share one path.
	s.batchRetryOnce.Do(func() {
		s.batchRetry = make(chan struct{}, 1)
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.batchRetry <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) unlockBatchRetry() { <-s.batchRetry }

// Close closes both pools.
func (s *Store) Close() error {
	return errors.Join(s.closeReaders(), s.writeStmtCache.close(), s.R.Close(), s.W.Close())
}

// NewID returns prefix + 128 random bits as lowercase base32 (e.g. "adm_…").
func NewID(prefix string) string {
	var b [16]byte
	rand.Read(b[:]) // never fails on supported platforms
	return prefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))
}

func unix(t time.Time) int64 { return t.UTC().Unix() }

// unixOrZero is unix with the zero time as 0.
func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return unix(t)
}

func fromUnix(s int64) time.Time { return time.Unix(s, 0).UTC() }

// AuditEntry is one audit-log row.
type AuditEntry struct {
	Actor  string // admin id, or "anonymous"
	Action string
	Params string // JSON object without secrets; "" means {}
	Result string
	Source string // AuditPanel (default), AuditBot, AuditMCP, AuditAPI or AuditAssistant
	IP     string // client address the action came from, "" if none
}

// Audit sources, the values of audit.source.
const (
	AuditPanel     = "panel"
	AuditBot       = "bot"
	AuditMCP       = "mcp"
	AuditAPI       = "api"
	AuditAssistant = "assistant"
)

type auditSourceKey struct{}
type auditActorKey struct{}

type auditActorOverride struct{ adminID, actor string }

// WithAuditSource returns ctx marking every audit row written with it, whose entry names no source, as coming
// from source (AuditAPI or AuditMCP: a call made with an API token). Modules pass the request context to Audit,
// so their rows carry the source of the call without knowing about tokens. An unknown source is ignored.
func WithAuditSource(ctx context.Context, source string) context.Context {
	switch source {
	case AuditPanel, AuditBot, AuditMCP, AuditAPI, AuditAssistant:
		return context.WithValue(ctx, auditSourceKey{}, source)
	}
	return ctx
}

// WithAuditActor replaces a signed-in admin's id with the named in-process actor in audit rows. It is set only by the
// assistant's trusted MCP bridge and leaves domain writes using the actual admin id.
func WithAuditActor(ctx context.Context, adminID, actor string) context.Context {
	if adminID == "" || actor == "" {
		return ctx
	}
	return context.WithValue(ctx, auditActorKey{}, auditActorOverride{adminID: adminID, actor: actor})
}

// Audit appends a row to the audit log. An entry without a Source takes the one of WithAuditSource, else AuditPanel.
func (s *Store) Audit(ctx context.Context, now time.Time, e AuditEntry) error {
	if e.Params == "" {
		e.Params = "{}"
	}
	e.Params = withRequestID(e.Params, reqid.From(ctx))
	if e.Source == "" {
		e.Source, _ = ctx.Value(auditSourceKey{}).(string)
	}
	if override, ok := ctx.Value(auditActorKey{}).(auditActorOverride); ok && e.Actor == override.adminID {
		e.Actor = override.actor
	}
	if e.Source == "" {
		e.Source = AuditPanel
	}
	_, err := s.W.ExecContext(ctx,
		`INSERT INTO audit (ts, actor, action, params, result, source, ip) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		unix(now), e.Actor, e.Action, e.Params, e.Result, e.Source, e.IP)
	return err
}

// AuditRow is an audit entry as listed in the UI.
type AuditRow struct {
	ID        int64
	Time      time.Time
	Actor     string
	ActorName string // the admin's display name, or the token's name for "token:<id>" / "mcp:<id>"; "" if neither exists
	Action    string
	Params    string
	Result    string
	Source    string
	IP        string
}

// ListAudit returns up to limit rows, newest first, with id < beforeID (0 = from the
// newest), optionally only those of one source ("" = all).
func (s *Store) ListAudit(ctx context.Context, source string, beforeID int64, limit int) ([]AuditRow, error) {
	return s.ListAuditQuery(ctx, AuditQuery{Source: source, BeforeID: beforeID, Limit: limit})
}

// AuditQuery is one page of the audit log: newest first, id < BeforeID (0 = from the newest), at most Limit rows.
// Source keeps one source ("" = all). Actions and Prefixes keep the rows whose action is one of Actions or starts with
// one of Prefixes (both empty = every action). Failed keeps the rows whose result is not "ok". Since keeps the rows at or
// after that time (zero = any age). Actor keeps the rows whose actor id or resolved name contains it, Contains
// the rows whose action contains it; both are literal substrings (LIKE: ASCII case-insensitive), "" = any.
type AuditQuery struct {
	Source            string
	BeforeID          int64
	Limit             int
	Actions, Prefixes []string
	Failed            bool
	Since             time.Time
	Actor, Contains   string
}

// ListAuditQuery returns the rows of q.
func (s *Store) ListAuditQuery(ctx context.Context, q AuditQuery) ([]AuditRow, error) {
	where := `(? = '' OR a.source = ?) AND (? = 0 OR a.id < ?)`
	args := []any{q.Source, q.Source, q.BeforeID, q.BeforeID}
	if len(q.Actions)+len(q.Prefixes) > 0 {
		var or []string
		if len(q.Actions) > 0 {
			or = append(or, `a.action IN (?`+strings.Repeat(`, ?`, len(q.Actions)-1)+`)`)
			for _, x := range q.Actions {
				args = append(args, x)
			}
		}
		for _, p := range q.Prefixes {
			or = append(or, `a.action LIKE ? ESCAPE '\'`)
			args = append(args, strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(p)+"%")
		}
		where += ` AND (` + strings.Join(or, " OR ") + `)`
	}
	if q.Failed {
		where += ` AND a.result NOT IN ('', 'ok')`
	}
	if !q.Since.IsZero() {
		where += ` AND a.ts >= ?`
		args = append(args, unix(q.Since))
	}
	like := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	if q.Contains != "" {
		where += ` AND a.action LIKE ? ESCAPE '\'`
		args = append(args, "%"+like.Replace(q.Contains)+"%")
	}
	if q.Actor != "" {
		where += ` AND (a.actor LIKE ? ESCAPE '\' OR COALESCE(d.display_name, k.name, '') LIKE ? ESCAPE '\')`
		pat := "%" + like.Replace(q.Actor) + "%"
		args = append(args, pat, pat)
	}
	rows, err := s.R.QueryContext(ctx, `
		SELECT a.id, a.ts, a.actor, COALESCE(d.display_name, k.name, ''), a.action, a.params, a.result, a.source, a.ip
		FROM audit a LEFT JOIN admin d ON d.id = a.actor
		LEFT JOIN api_token k ON (a.actor LIKE 'token:%' OR a.actor LIKE 'mcp:%') AND k.id = substr(a.actor, instr(a.actor, ':') + 1)
		WHERE `+where+`
		ORDER BY a.id DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditRow
	for rows.Next() {
		var r AuditRow
		var ts int64
		if err := rows.Scan(&r.ID, &ts, &r.Actor, &r.ActorName, &r.Action, &r.Params, &r.Result, &r.Source, &r.IP); err != nil {
			return nil, err
		}
		r.Time = fromUnix(ts)
		out = append(out, r)
	}
	return out, rows.Err()
}

const auditPruneMaxBatches = 5

// PruneAudit deletes a bounded number of audit rows per sweep so a large backlog cannot use the whole D1 budget. The audit_ts
// index serves each batch scan. Rows left after the last batch are removed on a later sweep.
func (s *Store) PruneAudit(ctx context.Context, before time.Time, batch int) (int64, error) {
	var total int64
	for batches := 0; batches < auditPruneMaxBatches; batches++ {
		res, err := s.W.ExecContext(ctx, `DELETE FROM audit WHERE id IN (SELECT id FROM audit WHERE ts < ? LIMIT ?)`, unix(before), batch)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
	return total, nil
}

// Setting returns a setting value, or ErrNotFound.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.R.QueryRowContext(ctx, `SELECT v FROM setting WHERE k = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return v, err
}

// SetSettingIfChanged stores a setting only when its value differs. The upsert is one statement so D1 does not need a
// read before the write, and the conditional update avoids rewriting an unchanged value.
func (s *Store) SetSettingIfChanged(ctx context.Context, key, value string) error {
	_, err := s.W.ExecContext(ctx, `INSERT INTO setting (k, v) VALUES (?, ?)
		ON CONFLICT(k) DO UPDATE SET v = excluded.v WHERE setting.v <> excluded.v`, key, value)
	return err
}

// SwapSetting stores value only while the setting still is old ("" also stands for a setting that is not there), so that of
// two writers who read the same value one is refused: ErrConflict, and nothing is written.
func (s *Store) SwapSetting(ctx context.Context, key, old, value string) error {
	_, err := s.batch(ctx,
		guard(`coalesce((SELECT v FROM setting WHERE k = ?), '') = ?`, key, old),
		Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, Args: []any{key, value}})
	if errors.Is(err, errGuard) {
		return ErrConflict
	}
	return err
}

// SettingValues returns the stored values among keys. Missing settings are omitted.
func (s *Store) SettingValues(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.R.QueryContext(ctx,
		`SELECT k, v FROM setting WHERE k IN (SELECT value FROM json_each(?))`, accJSON(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

// SetSettings upserts several settings in one transaction.
func (s *Store) SetSettings(ctx context.Context, kv map[string]string) error {
	stmts := make([]Stmt, 0, len(kv))
	for k, v := range kv {
		stmts = append(stmts, Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, Args: []any{k, v}})
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// DeleteSettings removes the settings; a key that is not there is ignored.
func (s *Store) DeleteSettings(ctx context.Context, keys ...string) error {
	_, err := s.W.ExecContext(ctx, `DELETE FROM setting WHERE k IN (SELECT value FROM json_each(?))`, accJSON(keys))
	return err
}

// SetAndDeleteSettings applies setting upserts and deletes in one atomic batch.
func (s *Store) SetAndDeleteSettings(ctx context.Context, kv map[string]string, keys ...string) error {
	return s.writeSettingChanges(ctx, make([]Stmt, 0, len(kv)+1), kv, keys)
}

const (
	SubHostNodeSetting = "sub_host_node"
	SubHostNextSetting = "sub_host_next_node"
)

// SetSubscriptionHostSettings makes assigning a host and retiring it mutually exclusive.
// Both nodes stay protected while the successor's role is being cleaned up over SSH.
func (s *Store) SetSubscriptionHostSettings(ctx context.Context, kv map[string]string, keys ...string) error {
	stmts := make([]Stmt, 0, len(kv)+3)
	for _, id := range [...]string{kv[SubHostNodeSetting], kv[SubHostNextSetting]} {
		if id != "" {
			stmts = append(stmts, guard(`EXISTS (SELECT 1 FROM node WHERE id = ? AND state <> 'retired')`, id))
		}
	}
	err := s.writeSettingChanges(ctx, stmts, kv, keys)
	if errors.Is(err, errGuard) {
		return ErrNodeRetired
	}
	return err
}

func (s *Store) writeSettingChanges(ctx context.Context, stmts []Stmt, kv map[string]string, keys []string) error {
	for k, v := range kv {
		stmts = append(stmts, Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, Args: []any{k, v}})
	}
	if len(keys) > 0 {
		stmts = append(stmts, Stmt{Query: `DELETE FROM setting WHERE k IN (SELECT value FROM json_each(?))`, Args: []any{accJSON(keys)}})
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err := s.batch(ctx, stmts...)
	return err
}

// SetSettingsIfAbsent stores each setting of kv that has no value yet and returns the stored value of every key of kv
// (the supplied one, or the one that was there first). Isolates that generate the same first-run settings at the same
// time all end up with the stored ones.
func (s *Store) SetSettingsIfAbsent(ctx context.Context, kv map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(kv))
	if len(kv) == 0 {
		return out, nil
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	stmts := make([]Stmt, 0, len(keys)+1)
	for _, k := range keys {
		stmts = append(stmts, Stmt{Query: `INSERT INTO setting (k, v) VALUES (?, ?) ON CONFLICT(k) DO NOTHING`, Args: []any{k, kv[k]}})
	}
	stmts = append(stmts, Stmt{Query: `SELECT k, v FROM setting WHERE k IN (SELECT value FROM json_each(?))`, Args: []any{accJSON(keys)}, Returning: true})
	results, err := s.batch(ctx, stmts...)
	if err != nil {
		return nil, err
	}
	for _, row := range results[len(results)-1].Rows {
		var k, v string
		if err := batchRow(row).Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	if len(out) != len(kv) {
		return nil, errors.New("store: stored settings read-back is incomplete")
	}
	return out, nil
}
