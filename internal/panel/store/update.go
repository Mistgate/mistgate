package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Rollout and step states as stored (migration 00013).
const (
	RolloutRunning   = "running"
	RolloutPaused    = "paused"
	RolloutDone      = "done"
	RolloutCancelled = "cancelled"
	RolloutFailed    = "failed"

	StepPending    = "pending"
	StepSent       = "sent"
	StepGating     = "gating"
	StepPassed     = "passed"
	StepFailed     = "failed"
	StepRolledBack = "rolled_back"
	StepSkipped    = "skipped"
)

// LastUpdateRow is Hello.last_update as stored on the node row (JSON). Outcome is "ok", "rolled_back" or "failed".
type LastUpdateRow struct {
	Outcome     string `json:"outcome"`
	FromVersion string `json:"from_version"`
	FromBuilt   int64  `json:"from_built"`
	ToVersion   string `json:"to_version"`
	ToBuilt     int64  `json:"to_built"`
	Reason      string `json:"reason"`
	AtUnix      int64  `json:"at_unix"`
}

// JSON is the stored form.
func (l LastUpdateRow) JSON() string {
	b, _ := json.Marshal(l)
	return string(b)
}

// LastUpdate is what the node reported about its last self-update; false when it never did.
func (n NodeRow) LastUpdate() (LastUpdateRow, bool) {
	var l LastUpdateRow
	if n.LastUpdateJSON == "" || json.Unmarshal([]byte(n.LastUpdateJSON), &l) != nil || l.Outcome == "" {
		return LastUpdateRow{}, false
	}
	return l, true
}

// RolloutRow is one rollout of a signed bundle.
type RolloutRow struct {
	ID, Status, ToVersion string
	ToBuilt               int64
	Manifest, Signature   []byte
	BatchSize             int
	PauseKey              string
	PauseParams           map[string]string
	CreatedBy             string
	CreatedAt, FinishedAt time.Time // FinishedAt zero while active
}

// Active is RUNNING or PAUSED.
func (r RolloutRow) Active() bool { return r.Status == RolloutRunning || r.Status == RolloutPaused }

// StepRow is one node's turn in a rollout.
type StepRow struct {
	RolloutID, NodeID, NodeName string
	Stage                       int
	State                       string
	RequestID                   string
	RequestAt                   time.Time
	Answer                      string
	DownloadSHA                 string
	FromVersion                 string
	FromBuilt                   int64
	PreFailed                   []string // the baseline: inbound ids that were FAILED before the update, and "probe:<id>" for profiles whose newest check round failed then (update/gate_profiles.go)
	SentAt, AckedAt             time.Time
	AnswerWait                  time.Duration // effective command wait captured when the step was sent
	ProgressPhase               string
	ProgressRank                int
	ProgressDownloaded          uint64
	ProgressTotal               uint64
	ProgressSpeed               uint64
	ProgressUpdatedUnix         int64
	ProgressError               string
	ProgressSource              string
	ReconnectedAt, FinishedAt   time.Time
	ErrorKey                    string
	Params                      map[string]string
	loaded                      bool
	loadedState                 string
	loadedRequestID             string
	loadedAnswer                string
}

// Decided is a step that will not change any more on its own (passed, failed, rolled back, skipped).
func (s StepRow) Decided() bool {
	return s.State != StepPending && s.State != StepSent && s.State != StepGating
}

const rolloutCols = `id, status, to_version, to_built, manifest, signature, batch_size, pause_key, pause_params_json,
	created_by, created_at, finished_at`

func scanRollout(r rowScanner) (RolloutRow, error) {
	var x RolloutRow
	var params string
	var created, finished int64
	err := r.Scan(&x.ID, &x.Status, &x.ToVersion, &x.ToBuilt, &x.Manifest, &x.Signature, &x.BatchSize, &x.PauseKey, &params,
		&x.CreatedBy, &created, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return RolloutRow{}, ErrNotFound
	}
	if err != nil {
		return RolloutRow{}, err
	}
	_ = json.Unmarshal([]byte(params), &x.PauseParams)
	x.CreatedAt, x.FinishedAt = fromUnix(created), fleetTime(finished)
	return x, nil
}

func insertStepStmt(x StepRow) Stmt {
	progressRank := x.ProgressRank
	if x.ProgressPhase == "" {
		progressRank = -1
	}
	return Stmt{Query: `
		INSERT INTO update_step (rollout_id, node_id, node_name, stage, state, from_version, from_built, pre_failed_json,
			sent_at, acked_at, answer_wait_seconds, progress_phase, progress_rank, progress_downloaded, progress_total,
			progress_speed, progress_updated_unix, progress_error, progress_source, reconnected_at, finished_at, error_key, params_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{x.RolloutID, x.NodeID, x.NodeName, int64(x.Stage), x.State, x.FromVersion, x.FromBuilt, jsonStrings(x.PreFailed),
			fleetUnix(x.SentAt), fleetUnix(x.AckedAt), durationSeconds(x.AnswerWait), x.ProgressPhase, int64(progressRank), int64(x.ProgressDownloaded), int64(x.ProgressTotal),
			int64(x.ProgressSpeed), x.ProgressUpdatedUnix, x.ProgressError, x.ProgressSource, fleetUnix(x.ReconnectedAt), fleetUnix(x.FinishedAt), x.ErrorKey, jsonMap(x.Params)}}
}

func durationSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Second - 1) / time.Second)
}

// CreateRollout stores a rollout and its steps in one atomic batch. ErrConflict when another rollout is active
// (the unique index 00013 allows one RUNNING or PAUSED rollout).
func (s *Store) CreateRollout(ctx context.Context, r RolloutRow, steps []StepRow) error {
	return s.createRollout(ctx, r, steps, nil, nil)
}

// CreateRolloutAndClearSchedules atomically starts an owner-triggered rollout and removes
// any scheduled update for nodes that it will update. A later timer must not undo that choice.
func (s *Store) CreateRolloutAndClearSchedules(ctx context.Context, r RolloutRow, steps []StepRow, nodeIDs []string) error {
	return s.createRollout(ctx, r, steps, nil, nodeIDs)
}

// CreateScheduledRollout atomically starts a scheduled node update and consumes the exact
// schedule it was based on. A concurrent reschedule or cancellation makes this fail safely.
func (s *Store) CreateScheduledRollout(ctx context.Context, r RolloutRow, steps []StepRow, schedule NodeUpdateScheduleRow) error {
	return s.createRollout(ctx, r, steps, &schedule, nil)
}

// AddNodeToRunningRollout inserts a manually selected node as its own stage after stage, shifting later stages down
// the rollout plan. The update and its release must still be current, and consuming the node's schedule is atomic.
func (s *Store) AddNodeToRunningRollout(ctx context.Context, rolloutID, version string, built int64, stage int, x StepRow) error {
	x.RolloutID = rolloutID
	x.Stage = stage
	x.State = StepPending
	_, err := s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM update_rollout WHERE id = ? AND status = 'running' AND to_version = ? AND to_built = ?)`, rolloutID, version, built),
		Stmt{Query: `UPDATE update_step SET stage = stage + 1 WHERE rollout_id = ? AND stage >= ?`, Args: []any{rolloutID, int64(stage)}},
		insertStepStmt(x),
		Stmt{Query: `DELETE FROM node_update_schedule WHERE node_id = ?`, Args: []any{x.NodeID}},
	)
	if errors.Is(err, errGuard) || fleetIsUnique(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) createRollout(ctx context.Context, r RolloutRow, steps []StepRow, schedule *NodeUpdateScheduleRow, clearScheduleIDs []string) error {
	condition := `NOT EXISTS (SELECT 1 FROM update_rollout WHERE id = ?)`
	guardArgs := []any{r.ID}
	if r.Active() {
		condition += ` AND NOT EXISTS (SELECT 1 FROM update_rollout WHERE status IN ('running', 'paused'))`
	}
	if schedule != nil {
		condition += ` AND EXISTS (SELECT 1 FROM node_update_schedule
			WHERE node_id = ? AND to_version = ? AND to_built = ? AND scheduled_at = ? AND timezone_offset_minutes = ?)`
		guardArgs = append(guardArgs, schedule.NodeID, schedule.ToVersion, schedule.ToBuilt, schedule.ScheduledAt, int64(schedule.TimezoneOffsetMinutes))
	}
	stmts := []Stmt{guard(condition, guardArgs...)}
	stmts = append(stmts, Stmt{Query: `
		INSERT INTO update_rollout (id, status, to_version, to_built, manifest, signature, batch_size, pause_key, pause_params_json,
			created_by, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		Args: []any{r.ID, r.Status, r.ToVersion, r.ToBuilt, r.Manifest, r.Signature, int64(r.BatchSize), r.PauseKey, jsonMap(r.PauseParams),
			r.CreatedBy, unix(r.CreatedAt), fleetUnix(r.FinishedAt)}})
	for _, x := range steps {
		x.RolloutID = r.ID
		stmts = append(stmts, insertStepStmt(x))
	}
	if schedule != nil {
		stmts = append(stmts, Stmt{Query: `DELETE FROM node_update_schedule
			WHERE node_id = ? AND to_version = ? AND to_built = ? AND scheduled_at = ? AND timezone_offset_minutes = ?`,
			Args: []any{schedule.NodeID, schedule.ToVersion, schedule.ToBuilt, schedule.ScheduledAt, int64(schedule.TimezoneOffsetMinutes)}})
	} else {
		for _, nodeID := range clearScheduleIDs {
			stmts = append(stmts, Stmt{Query: `DELETE FROM node_update_schedule WHERE node_id = ?`, Args: []any{nodeID}})
		}
	}
	_, err := s.batch(ctx, stmts...)
	if errors.Is(err, errGuard) {
		return ErrConflict
	}
	return err
}

// ActiveRollout is the RUNNING or PAUSED rollout, ErrNotFound when there is none.
func (s *Store) ActiveRollout(ctx context.Context) (RolloutRow, error) {
	return scanRollout(s.R.QueryRowContext(ctx, `SELECT `+rolloutCols+` FROM update_rollout WHERE status IN ('running', 'paused')`))
}

// LatestRollout is the newest rollout of any status, ErrNotFound when there never was one.
func (s *Store) LatestRollout(ctx context.Context) (RolloutRow, error) {
	return scanRollout(s.R.QueryRowContext(ctx, `SELECT `+rolloutCols+` FROM update_rollout ORDER BY created_at DESC, rowid DESC LIMIT 1`))
}

// Rollout returns one rollout or ErrNotFound.
func (s *Store) Rollout(ctx context.Context, id string) (RolloutRow, error) {
	return scanRollout(s.R.QueryRowContext(ctx, `SELECT `+rolloutCols+` FROM update_rollout WHERE id = ?`, id))
}

// RolloutSteps lists the steps of a rollout by stage, then node name.
func (s *Store) RolloutSteps(ctx context.Context, rolloutID string) ([]StepRow, error) {
	rows, err := s.R.QueryContext(ctx, `
		SELECT rollout_id, node_id, node_name, stage, state, from_version, from_built, pre_failed_json, sent_at, acked_at,
		       answer_wait_seconds, progress_phase, progress_rank, progress_downloaded, progress_total, progress_speed, progress_updated_unix,
		       progress_error, progress_source, reconnected_at, finished_at, error_key, params_json, request_id, request_at, answer_json, download_sha
		FROM update_step WHERE rollout_id = ? ORDER BY stage, node_name COLLATE NOCASE, node_id`, rolloutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StepRow
	for rows.Next() {
		var x StepRow
		var pre, params string
		var sent, acked, answerWait, progressRank, progressDownloaded, progressTotal, progressSpeed, progressUpdated, recon, fin, requestAt int64
		if err := rows.Scan(&x.RolloutID, &x.NodeID, &x.NodeName, &x.Stage, &x.State, &x.FromVersion, &x.FromBuilt, &pre,
			&sent, &acked, &answerWait, &x.ProgressPhase, &progressRank, &progressDownloaded, &progressTotal, &progressSpeed, &progressUpdated,
			&x.ProgressError, &x.ProgressSource, &recon, &fin, &x.ErrorKey, &params, &x.RequestID, &requestAt, &x.Answer, &x.DownloadSHA); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(pre), &x.PreFailed)
		_ = json.Unmarshal([]byte(params), &x.Params)
		x.SentAt, x.AckedAt, x.AnswerWait, x.ReconnectedAt, x.FinishedAt, x.RequestAt = fleetTime(sent), fleetTime(acked), time.Duration(answerWait)*time.Second, fleetTime(recon), fleetTime(fin), fleetTime(requestAt)
		x.ProgressRank, x.ProgressDownloaded, x.ProgressTotal, x.ProgressSpeed, x.ProgressUpdatedUnix = int(progressRank), uint64(progressDownloaded), uint64(progressTotal), uint64(progressSpeed), progressUpdated
		x.loaded, x.loadedState, x.loadedRequestID, x.loadedAnswer = true, x.State, x.RequestID, x.Answer
		out = append(out, x)
	}
	return out, rows.Err()
}

// SetRolloutStatus moves a rollout to status only if it is currently in one of from (a compare-and-set: two
// callers cannot both win). pauseKey and params describe a pause and are cleared by any other status. It
// reports whether the row changed; finished is recorded for the terminal statuses.
func (s *Store) SetRolloutStatus(ctx context.Context, id string, from []string, status, pauseKey string, params map[string]string, finished time.Time) (bool, error) {
	return s.setRolloutStatus(ctx, "update_rollout", id, from, nil, status, pauseKey, params, finished)
}

// PauseRollout pauses a rollout only while it is in the status and under the pause key the caller read (a compare-and-set
// on both: a pause the caller did not read is another writer's). It reports whether the row changed.
func (s *Store) PauseRollout(ctx context.Context, id, status, key, code string, params map[string]string) (bool, error) {
	return s.setRolloutStatus(ctx, "update_rollout", id, []string{status}, &key, RolloutPaused, code, params, time.Time{})
}

// ResumeRollout lets a rollout run again only out of the pause the caller read, not out of a later one.
func (s *Store) ResumeRollout(ctx context.Context, r RolloutRow) (bool, error) {
	return s.setRolloutStatus(ctx, "update_rollout", r.ID, []string{RolloutPaused}, &r.PauseKey, RolloutRunning, "", nil, time.Time{})
}

// FinishRollout ends an active rollout that is still as the caller read it and has no step left to do: a pause, a cancel or a
// node added meanwhile stands. It reports whether the row changed.
func (s *Store) FinishRollout(ctx context.Context, r RolloutRow, status string, now time.Time) (bool, error) {
	res, err := s.W.ExecContext(ctx, `UPDATE update_rollout SET status = ?, pause_key = '', pause_params_json = '{}', finished_at = ?
		WHERE id = ? AND status = ? AND pause_key = ? AND status IN ('running', 'paused')
			AND NOT EXISTS (SELECT 1 FROM update_step WHERE rollout_id = update_rollout.id AND state IN ('pending', 'sent', 'gating'))`,
		status, unix(now), r.ID, r.Status, r.PauseKey)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// setRolloutStatus is the compare-and-set of the agent and the OS rollout tables, the same in both. table is one of the
// two names, never a caller's text. A non-nil fromKey also requires that pause key.
func (s *Store) setRolloutStatus(ctx context.Context, table, id string, from []string, fromKey *string, status, pauseKey string, params map[string]string, finished time.Time) (bool, error) {
	if len(from) == 0 {
		return false, nil
	}
	if status != RolloutPaused {
		pauseKey, params = "", nil
	}
	q := `UPDATE ` + table + ` SET status = ?, pause_key = ?, pause_params_json = ?, finished_at = ? WHERE id = ? AND status IN (?` +
		strings.Repeat(", ?", len(from)-1) + `)`
	args := []any{status, pauseKey, jsonMap(params), fleetUnix(finished), id}
	for _, f := range from {
		args = append(args, f)
	}
	if fromKey != nil {
		q += ` AND pause_key = ?`
		args = append(args, *fromKey)
	}
	res, err := s.W.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SaveStep overwrites the mutable fields of a step. A row read by RolloutSteps is a compare-and-set on the
// state and recorded-answer identity, and needs the rollout to be active still; a caller that did not read the row saves
// without that guard.
func (s *Store) SaveStep(ctx context.Context, x *StepRow) error {
	if x == nil {
		return ErrNotFound
	}
	// Progress frames can arrive while a SENT row is being saved by the rollout worker. Preserve those fields for
	// ordinary SENT updates, while a new send (loaded state was PENDING) and every non-SENT transition clear them.
	persistProgress := x.State != StepSent || !x.loaded || x.loadedState != StepSent
	query := `UPDATE update_step SET state = ?, from_version = ?, from_built = ?, pre_failed_json = ?, sent_at = ?, acked_at = ?, answer_wait_seconds = ?`
	args := []any{x.State, x.FromVersion, x.FromBuilt, jsonStrings(x.PreFailed), fleetUnix(x.SentAt), fleetUnix(x.AckedAt),
		durationSeconds(x.AnswerWait)}
	if persistProgress {
		progressRank := x.ProgressRank
		if x.ProgressPhase == "" {
			progressRank = -1
		}
		query += `, progress_phase = ?, progress_rank = ?, progress_downloaded = ?, progress_total = ?, progress_speed = ?, progress_updated_unix = ?, progress_error = ?, progress_source = ?`
		args = append(args, x.ProgressPhase, int64(progressRank), int64(x.ProgressDownloaded), int64(x.ProgressTotal), int64(x.ProgressSpeed), x.ProgressUpdatedUnix, x.ProgressError, x.ProgressSource)
	}
	query += `, reconnected_at = ?, finished_at = ?, error_key = ?, params_json = ?, request_id = ?, request_at = ?, answer_json = ?, download_sha = ?
		WHERE rollout_id = ? AND node_id = ?`
	args = append(args, fleetUnix(x.ReconnectedAt), fleetUnix(x.FinishedAt), x.ErrorKey, jsonMap(x.Params), x.RequestID, fleetUnix(x.RequestAt),
		x.Answer, x.DownloadSHA, x.RolloutID, x.NodeID)
	if x.loaded {
		query += ` AND state = ? AND request_id = ? AND answer_json = ?
			AND EXISTS (SELECT 1 FROM update_rollout WHERE id = update_step.rollout_id AND status IN ('running', 'paused'))`
		args = append(args, x.loadedState, x.loadedRequestID, x.loadedAnswer)
	}
	res, err := s.W.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if x.loaded {
			return ErrConflict
		}
		return ErrNotFound
	}
	x.loaded, x.loadedState, x.loadedRequestID, x.loadedAnswer = true, x.State, x.RequestID, x.Answer
	return nil
}

// MarkStepSent moves a pending step to SENT only while its rollout is running and the loaded snapshot is current.
func (s *Store) MarkStepSent(ctx context.Context, x *StepRow) (bool, error) {
	if x == nil || !x.loaded || x.loadedState != StepPending {
		return false, nil
	}
	progressRank := x.ProgressRank
	if x.ProgressPhase == "" {
		progressRank = -1
	}
	res, err := s.W.ExecContext(ctx, `UPDATE update_step SET state = ?, from_version = ?, from_built = ?, pre_failed_json = ?, sent_at = ?, acked_at = ?,
		answer_wait_seconds = ?, progress_phase = ?, progress_rank = ?, progress_downloaded = ?, progress_total = ?, progress_speed = ?, progress_updated_unix = ?, progress_error = ?, progress_source = ?,
		reconnected_at = ?, finished_at = ?, error_key = ?, params_json = ?, request_id = ?, request_at = ?, answer_json = ?, download_sha = ?
		WHERE rollout_id = ? AND node_id = ? AND state = ? AND request_id = ? AND answer_json = ?
		AND EXISTS (SELECT 1 FROM update_rollout WHERE id = ? AND status = 'running')`,
		StepSent, x.FromVersion, x.FromBuilt, jsonStrings(x.PreFailed), fleetUnix(x.SentAt), fleetUnix(x.AckedAt),
		durationSeconds(x.AnswerWait), x.ProgressPhase, int64(progressRank), int64(x.ProgressDownloaded), int64(x.ProgressTotal), int64(x.ProgressSpeed), x.ProgressUpdatedUnix, x.ProgressError, x.ProgressSource,
		fleetUnix(x.ReconnectedAt), fleetUnix(x.FinishedAt), x.ErrorKey, jsonMap(x.Params), x.RequestID, fleetUnix(x.RequestAt), x.Answer, x.DownloadSHA,
		x.RolloutID, x.NodeID, x.loadedState, x.loadedRequestID, x.loadedAnswer, x.RolloutID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	x.State = StepSent
	x.loaded, x.loadedState, x.loadedRequestID, x.loadedAnswer = true, x.State, x.RequestID, x.Answer
	return true, nil
}

// SetStepAnswer records the first result for the current request while its node step belongs to an active rollout.
func (s *Store) SetStepAnswer(ctx context.Context, nodeID, requestID, answer string) (bool, error) {
	if nodeID == "" || requestID == "" || answer == "" {
		return false, nil
	}
	res, err := s.W.ExecContext(ctx, `UPDATE update_step SET answer_json = ?
		WHERE node_id = ? AND request_id = ? AND request_id != '' AND answer_json = '' AND state IN ('sent', 'gating')
		AND EXISTS (SELECT 1 FROM update_rollout WHERE id = update_step.rollout_id AND status IN ('running', 'paused'))`,
		answer, nodeID, requestID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RecordStepProgress atomically advances the progress of a currently SENT update step. The rank and byte
// conditions make delayed frames harmless even when they arrive through different edge isolates.
func (s *Store) RecordStepProgress(ctx context.Context, nodeID, requestID, phase string, rank int, downloaded, total, speed uint64, updatedUnix int64, progressError, source string) (bool, error) {
	if nodeID == "" || requestID == "" || phase == "" {
		return false, nil
	}
	requestID, phase = Clip(requestID, 128), Clip(phase, 32)
	progressError, source = Clip(progressError, 256), Clip(source, 32)
	res, err := s.W.ExecContext(ctx, `UPDATE update_step SET
		progress_phase = ?, progress_rank = ?,
		progress_downloaded = CASE WHEN progress_downloaded > ? THEN progress_downloaded ELSE ? END,
		progress_total = CASE WHEN ? > 0 THEN ? ELSE progress_total END,
		progress_speed = ?, progress_updated_unix = ?, progress_error = ?, progress_source = ?
		WHERE node_id = ? AND request_id = ? AND state = 'sent'
		AND EXISTS (SELECT 1 FROM update_rollout WHERE id = update_step.rollout_id AND status IN ('running', 'paused'))
		AND (progress_rank < ? OR (progress_rank = ? AND progress_phase = ? AND (? >= progress_downloaded OR ? >= 5)))
		AND (progress_total = 0 OR ? = 0 OR progress_total = ?)`,
		phase, rank, int64(downloaded), int64(downloaded), int64(total), int64(total), int64(speed), updatedUnix, progressError, source,
		nodeID, requestID, rank, rank, phase, int64(downloaded), rank, int64(total), int64(total))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DownloadStep returns the pinned manifest and token digest only while the node has a SENT step in an active rollout.
func (s *Store) DownloadStep(ctx context.Context, nodeID string) ([]byte, string, error) {
	var manifest []byte
	var downloadSHA string
	err := s.R.QueryRowContext(ctx, `SELECT r.manifest, s.download_sha
		FROM update_step s JOIN update_rollout r ON r.id = s.rollout_id
		WHERE s.node_id = ? AND s.state = 'sent' AND r.status IN ('running', 'paused') LIMIT 1`, nodeID).
		Scan(&manifest, &downloadSHA)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return manifest, downloadSHA, nil
}

// CancelRollout cancels an active rollout, whatever it is paused for: its PENDING steps become SKIPPED with errorKey, and the
// rollout is CANCELLED, or PAUSED under waitKey while a step is on a node. It is one batch, so a node added or a command sent
// at the same time is either seen here or refused there. It reports false, and changes nothing, when the rollout has ended.
func (s *Store) CancelRollout(ctx context.Context, id, errorKey, waitKey string, now time.Time) (bool, error) {
	const onNode = `EXISTS (SELECT 1 FROM update_step WHERE rollout_id = update_rollout.id AND state IN ('sent', 'gating'))`
	_, err := s.batch(ctx,
		guard(`EXISTS (SELECT 1 FROM update_rollout WHERE id = ? AND status IN ('running', 'paused'))`, id),
		Stmt{Query: `UPDATE update_step SET state = 'skipped', error_key = ?, finished_at = ? WHERE rollout_id = ? AND state = 'pending'`,
			Args: []any{errorKey, unix(now), id}},
		Stmt{Query: `UPDATE update_rollout SET status = CASE WHEN ` + onNode + ` THEN 'paused' ELSE 'cancelled' END,
			pause_key = CASE WHEN ` + onNode + ` THEN ? ELSE '' END, pause_params_json = '{}',
			finished_at = CASE WHEN ` + onNode + ` THEN 0 ELSE ? END WHERE id = ?`, Args: []any{waitKey, unix(now), id}},
	)
	if errors.Is(err, errGuard) {
		return false, nil
	}
	return err == nil, err
}

// PruneRollouts deletes finished rollouts (their steps go with them) that are older than cutoff and are not among
// the newest keep finished ones. An active rollout is never touched. It returns how many were removed.
func (s *Store) PruneRollouts(ctx context.Context, keep int, cutoff time.Time) (int64, error) {
	return s.pruneRollouts(ctx, "update_rollout", keep, cutoff)
}

// pruneRollouts is the pruning of both rollout tables. table is one of the two names, never a caller's text.
func (s *Store) pruneRollouts(ctx context.Context, table string, keep int, cutoff time.Time) (int64, error) {
	res, err := s.W.ExecContext(ctx, `
		DELETE FROM `+table+`
		WHERE status NOT IN ('running', 'paused') AND created_at < ?
		  AND id NOT IN (SELECT id FROM `+table+` WHERE status NOT IN ('running', 'paused')
		                 ORDER BY created_at DESC, rowid DESC LIMIT ?)`, unix(cutoff), max(keep, 0))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// NodeEventSince reports whether the node has an event with this code at or after since (Unix seconds compare). A
// non-zero toBuilt also requires the event's to_built parameter, when it has one, to be that build (an event without
// the parameter, from an older agent, is judged by time alone).
func (s *Store) NodeEventSince(ctx context.Context, nodeID, code string, since time.Time, toBuilt int64) (bool, error) {
	var one int
	err := s.R.QueryRowContext(ctx, `SELECT 1 FROM event WHERE node_id = ? AND code = ? AND ts >= ?
		AND (? = 0 OR json_extract(params_json, '$.to_built') IS NULL OR json_extract(params_json, '$.to_built') = ?) LIMIT 1`,
		nodeID, code, unix(since), toBuilt, strconv.FormatInt(toBuilt, 10)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// GateRollback is a rollout step the panel rolled back because the node failed its gate.
type GateRollback struct {
	ErrorKey string // the gate's code: probe_failed, inbound_failed, not_committed, state_not_applied, ...
	ToBuilt  int64  // the build the rollout shipped
	At       time.Time
}

// GateRollbacks returns, per node, the newest step that ended rolled back by the gate: a rolled_back step whose
// error key is neither the owner's (manual) nor the agent's own (rolled_back_by_agent).
func (s *Store) GateRollbacks(ctx context.Context) (map[string]GateRollback, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT s.node_id, s.error_key, r.to_built, s.finished_at
		FROM update_step s JOIN update_rollout r ON r.id = s.rollout_id
		WHERE s.state = 'rolled_back' AND s.error_key NOT IN ('', 'manual', 'rolled_back_by_agent')
		ORDER BY s.finished_at, s.rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]GateRollback{}
	for rows.Next() {
		var node string
		var g GateRollback
		var at int64
		if err := rows.Scan(&node, &g.ErrorKey, &g.ToBuilt, &at); err != nil {
			return nil, err
		}
		g.At = fleetTime(at)
		out[node] = g // oldest first: the newest stays
	}
	return out, rows.Err()
}

// LastAuditByNode returns, per params.node_id, the time of the newest audit row of an action.
func (s *Store) LastAuditByNode(ctx context.Context, action string) (map[string]time.Time, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT json_extract(params, '$.node_id'), max(ts) FROM audit
		WHERE action = ? AND json_valid(params) GROUP BY 1`, action)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var node sql.NullString
		var ts int64
		if err := rows.Scan(&node, &ts); err != nil {
			return nil, err
		}
		if node.String != "" {
			out[node.String] = fromUnix(ts)
		}
	}
	return out, rows.Err()
}

// SetLastUpdateIfNewer stores l as the node's last update unless the stored one is newer: a Hello that carried a later
// outcome must not be overwritten by an event that arrives late. Every caller's l.AtUnix is the panel's own clock, so a
// stored time more than a day past it cannot be true and does not stand in the way.
func (s *Store) SetLastUpdateIfNewer(ctx context.Context, nodeID string, l LastUpdateRow) error {
	const stored = `(CASE WHEN json_valid(last_update_json) THEN coalesce(json_extract(last_update_json, '$.at_unix'), 0) ELSE 0 END)`
	_, err := s.W.ExecContext(ctx, `UPDATE node SET last_update_json = ? WHERE id = ?
		AND (`+stored+` <= ? OR `+stored+` > ?)`,
		l.JSON(), nodeID, l.AtUnix, l.AtUnix+86400)
	return err
}
