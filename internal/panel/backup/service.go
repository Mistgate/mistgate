package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"filippo.io/age"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
)

const (
	adminPagePath       = "/settings/backups"
	secretRecordID      = "panel_backup_settings.secret_access_key"
	defaultIntervalHour = 24
	listResponseLimit   = 100
	// backupTimeout bounds one backup, scheduled or started by hand: a snapshot and an upload of up to the 2 GiB the
	// archive may hold, to a slow bucket.
	backupTimeout = 4 * time.Hour
)

var (
	accountIDPattern             = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)
	bucketPattern                = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	errBackupNotConfigured       = errors.New("backup_not_configured")
	errBackupInvalidSettings     = errors.New("backup_settings_invalid")
	errBackupStorageFailed       = errors.New("backup_storage_failed")
	errBackupStorageDeleteFailed = errors.New("backup_storage_delete_failed")
	errBackupArchiveFailed       = errors.New("backup_create_failed")
	errBackupBusy                = errors.New("backup_already_running")
)

type Config struct {
	Store     *store.Store
	Vault     *vault.Vault
	DataDir   string
	MasterKey []byte
	StepUp    func(context.Context) error
	// Edge is the edge edition: no scheduled or manual backup runs there yet (R2), so those RPCs refuse.
	Edge bool
	// RestorePanelData hands a prepared stage to the update service's privileged helper.
	RestorePanelData func(context.Context, RestoreRequest, func() error) error
	// CheckRestore says whether this server can swap the data directory at all; nil: not asked.
	CheckRestore func() error
	// DeleteKeptData delegates deletion beside the data directory to the privileged panel-update helper.
	DeleteKeptData func(context.Context, string) error
	// RestoreHelperRunning reports the shared panel-update helper's in-progress state.
	RestoreHelperRunning func() bool
	Log                  *slog.Logger
}

// RestoreRequest is the public metadata passed to the VPS restore helper. It contains no recovery key.
type RestoreRequest struct {
	StageDir      string
	Source        string
	FileName      string
	MadeByVersion string
	RequestedUnix int64
}

type Service struct {
	st        *store.Store
	vault     *vault.Vault
	dataDir   string
	masterKey []byte
	stepUp    func(context.Context) error
	restore   restoreState
	edge      bool
	log       *slog.Logger
	mu        sync.Mutex  // held while a backup runs
	running   atomic.Bool // the same, for the settings page to read
	r2Factory func(context.Context, store.PanelBackupSettings) (s3API, error)
	now       func() time.Time

	retryMu  sync.Mutex
	failures int       // backups that failed in a row
	retryAt  time.Time // after a failure, no scheduled backup before this
}

func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Vault == nil || cfg.DataDir == "" || len(cfg.MasterKey) != vault.KeySize {
		return nil, errors.New("backup: store, vault, data directory and master key are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	s := &Service{st: cfg.Store, vault: cfg.Vault, dataDir: cfg.DataDir, masterKey: append([]byte(nil), cfg.MasterKey...),
		stepUp: cfg.StepUp, edge: cfg.Edge, log: cfg.Log, now: time.Now}
	s.restore = newRestoreState(cfg)
	s.r2Factory = s.newR2Client
	s.initializeRestore()
	return s, nil
}

func (s *Service) Run(ctx context.Context) {
	s.reconcileRestore(ctx)
	s.runDue(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.maintainRestore(ctx)
			s.runDue(ctx)
		}
	}
}

// runDue starts a scheduled backup once the interval has passed since the last success. After a failure it waits out
// the backoff first (retryDelay): every attempt snapshots the database and reads the whole data directory.
func (s *Service) runDue(ctx context.Context) {
	if s.panelOperationRunning() {
		return
	}
	settings, err := s.st.PanelBackupSettings(ctx)
	if err != nil {
		s.log.Error("read panel backup schedule", "code", "backup_settings_unavailable")
		return
	}
	if !settings.Enabled {
		return
	}
	// A success or a retry time further in the future than it can be was written by a clock that ran ahead: it holds nothing.
	now, interval := s.now(), intervalOf(settings)
	if since := now.Sub(settings.LastSuccess); !settings.LastSuccess.IsZero() && since >= 0 && since < interval {
		return
	}
	s.retryMu.Lock()
	wait := now.Before(s.retryAt) && s.retryAt.Sub(now) <= interval
	s.retryMu.Unlock()
	if wait {
		return
	}
	if _, warning, err := s.createBackup(ctx); err != nil {
		s.log.Error("scheduled panel backup failed", "code", errorCode(err))
	} else if warning != "" {
		s.log.Warn("panel backup completed with a warning", "code", warning)
	}
}

func intervalOf(settings store.PanelBackupSettings) time.Duration {
	if settings.IntervalHours < 1 {
		return defaultIntervalHour * time.Hour
	}
	return time.Duration(settings.IntervalHours) * time.Hour
}

// retryDelay is the wait after the n-th failure in a row: 2, 4, 8… minutes, never longer than the interval.
func retryDelay(failures int, interval time.Duration) time.Duration {
	return min(time.Minute<<min(failures, 16), interval)
}

// backoff remembers how the last backup went; a success (or new settings) lets the next scheduled one run when due.
func (s *Service) backoff(failed bool, interval time.Duration) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if !failed {
		s.failures, s.retryAt = 0, time.Time{}
		return
	}
	s.failures++
	s.retryAt = s.now().Add(retryDelay(s.failures, interval))
}

type rpc struct{ s *Service }

// GetBackupSettings answers the signed-in owner with the settings and a token of the admin profile (the MCP's backup_status, the
// assistant) with the status only: no account, bucket, key id, age recipient or whether a secret is set. Every other backup call
// stays closed to tokens.
func (r rpc) GetBackupSettings(ctx context.Context, _ *connect.Request[adminv1.GetBackupSettingsRequest]) (*connect.Response[adminv1.GetBackupSettingsResponse], error) {
	if a, ok := auth.AdminFrom(ctx); !ok || a.Role != store.RoleOwner {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("owner access required"))
	}
	settings, err := r.s.st.PanelBackupSettings(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errBackupInvalidSettings)
	}
	out := r.s.settingsProto(settings)
	if auth.PrincipalFrom(ctx).Token {
		out = &adminv1.BackupSettings{
			Enabled: out.Enabled, IntervalHours: out.IntervalHours, RetentionDays: out.RetentionDays,
			LastSuccessUnix: out.LastSuccessUnix, LastErrorCode: out.LastErrorCode, Running: out.Running,
		}
	}
	return connect.NewResponse(&adminv1.GetBackupSettingsResponse{Settings: out}), nil
}

func (r rpc) UpdateBackupSettings(ctx context.Context, req *connect.Request[adminv1.UpdateBackupSettingsRequest]) (*connect.Response[adminv1.UpdateBackupSettingsResponse], error) {
	if err := edition.Check(r.s.edge, edition.Backups); err != nil { // the schedule would never run there
		return nil, err
	}
	if err := r.s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	msg := req.Msg
	settings, err := r.s.st.PanelBackupSettings(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errBackupInvalidSettings)
	}
	settings.AccountID = strings.ToLower(strings.TrimSpace(msg.AccountId))
	settings.Jurisdiction = strings.ToLower(strings.TrimSpace(msg.Jurisdiction))
	if settings.Jurisdiction == "" {
		settings.Jurisdiction = "default"
	}
	settings.Bucket = strings.TrimSpace(msg.Bucket)
	settings.AccessKeyID = strings.TrimSpace(msg.AccessKeyId)
	settings.AgeRecipient = strings.TrimSpace(msg.AgeRecipient)
	settings.Enabled = msg.Enabled
	settings.IntervalHours = int(msg.IntervalHours)
	settings.RetentionDays = int(msg.RetentionDays)
	if settings.IntervalHours == 0 {
		settings.IntervalHours = defaultIntervalHour
	}
	if msg.ClearSecret {
		settings.SecretAccessKey = nil
	}
	if msg.SecretAccessKey != "" {
		if msg.SecretAccessKey != strings.TrimSpace(msg.SecretAccessKey) || len(msg.SecretAccessKey) > 1024 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errBackupInvalidSettings)
		}
		settings.SecretAccessKey = r.s.vault.Seal([]byte(msg.SecretAccessKey), secretRecordID)
	}
	if err := validateSettings(settings, msg.Enabled); err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errBackupInvalidSettings)
	}
	if err := r.s.st.SavePanelBackupSettings(ctx, settings, time.Now()); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errBackupInvalidSettings)
	}
	r.s.backoff(false, 0) // new settings: the next backup does not wait out the failures of the old ones
	r.s.audit(ctx, "backup_settings_update", map[string]any{
		"enabled": settings.Enabled, "interval_hours": settings.IntervalHours,
		"retention_days": settings.RetentionDays, "jurisdiction": settings.Jurisdiction,
		"has_secret": len(settings.SecretAccessKey) > 0,
	})
	return connect.NewResponse(&adminv1.UpdateBackupSettingsResponse{Settings: r.s.settingsProto(settings)}), nil
}

func (r rpc) TestBackupStorage(ctx context.Context, _ *connect.Request[adminv1.TestBackupStorageRequest]) (*connect.Response[adminv1.TestBackupStorageResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	if err := r.s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	settings, err := r.s.st.PanelBackupSettings(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errBackupInvalidSettings)
	}
	api, err := r.s.r2Factory(ctx, settings)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(errorCode(err)))
	}
	if err := testStorage(ctx, api, settings.Bucket); err != nil {
		r.s.audit(ctx, "backup_storage_test", map[string]any{"ok": false})
		return nil, connect.NewError(connect.CodeUnavailable, errors.New(errorCode(err)))
	}
	r.s.audit(ctx, "backup_storage_test", map[string]any{"ok": true})
	return connect.NewResponse(&adminv1.TestBackupStorageResponse{Ok: true}), nil
}

func (r rpc) CreateBackup(ctx context.Context, _ *connect.Request[adminv1.CreateBackupRequest]) (*connect.Response[adminv1.CreateBackupResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	if err := r.s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	if err := r.s.startBackup(context.WithoutCancel(ctx)); err != nil {
		return nil, connect.NewError(connectCodeForBackupError(err), errors.New(errorCode(err)))
	}
	return connect.NewResponse(&adminv1.CreateBackupResponse{}), nil
}

// startBackup starts a backup that outlives the request: the server's write timeout is a minute, and a big database or
// a slow bucket takes longer. A busy or unconfigured service is refused at once; the outcome lands in the settings (last
// success, last error) and the audit log. ctx carries the owner for the audit and must not end with the request.
func (s *Service) startBackup(ctx context.Context) error {
	if s.panelOperationRunning() {
		return errBackupBusy
	}
	if !s.mu.TryLock() {
		return errBackupBusy
	}
	if s.panelOperationRunning() {
		s.mu.Unlock()
		return errBackupBusy
	}
	settings, err := s.st.PanelBackupSettings(ctx)
	if err != nil || validateSettings(settings, true) != nil {
		s.mu.Unlock()
		return errBackupNotConfigured
	}
	s.running.Store(true)
	go func() {
		defer s.mu.Unlock()
		defer s.running.Store(false)
		object, warning, err := s.run(ctx)
		if err != nil {
			s.audit(ctx, "backup_create", map[string]any{"error": errorCode(err)})
			return
		}
		s.audit(ctx, "backup_create", map[string]any{"key": object.Key, "size_bytes": object.Size, "warning": warning})
	}()
	return nil
}

func (r rpc) ListBackups(ctx context.Context, _ *connect.Request[adminv1.ListBackupsRequest]) (*connect.Response[adminv1.ListBackupsResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	settings, err := r.s.st.PanelBackupSettings(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errBackupInvalidSettings)
	}
	api, err := r.s.r2Factory(ctx, settings)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(errorCode(err)))
	}
	objects, err := recentBackups(ctx, api, settings.Bucket, listResponseLimit)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New(errorCode(err)))
	}
	response := &adminv1.ListBackupsResponse{Backups: make([]*adminv1.Backup, 0, len(objects))}
	for _, object := range objects {
		response.Backups = append(response.Backups, backupProto(object))
	}
	return connect.NewResponse(response), nil
}

func (s *Service) requireOwnerStepUp(ctx context.Context) error {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return err
	}
	if s.stepUp == nil {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("backup step-up is unavailable"))
	}
	return s.stepUp(ctx)
}

func (s *Service) newR2Client(ctx context.Context, settings store.PanelBackupSettings) (s3API, error) {
	return newS3API(ctx, settings, func(ciphertext []byte) ([]byte, error) {
		return s.vault.Open(ciphertext, secretRecordID)
	})
}

func validateSettings(settings store.PanelBackupSettings, enabled bool) error {
	if settings.Jurisdiction == "" {
		settings.Jurisdiction = "default"
	}
	if settings.Jurisdiction != "default" && settings.Jurisdiction != "eu" && settings.Jurisdiction != "us" && settings.Jurisdiction != "fedramp" {
		return errBackupInvalidSettings
	}
	if _, err := s3Endpoint(settings.AccountID, settings.Jurisdiction); err != nil && settings.AccountID != "" {
		return errBackupInvalidSettings
	}
	if settings.AccountID != "" && !accountIDPattern.MatchString(settings.AccountID) {
		return errBackupInvalidSettings
	}
	if settings.Bucket != "" && (!bucketPattern.MatchString(settings.Bucket) || strings.Contains(settings.Bucket, "..") || strings.Contains(settings.Bucket, ".-") || strings.Contains(settings.Bucket, "-.")) {
		return errBackupInvalidSettings
	}
	if len(settings.AccessKeyID) > 128 || strings.ContainsAny(settings.AccessKeyID, "\r\n\x00") {
		return errBackupInvalidSettings
	}
	if settings.IntervalHours < 1 || settings.IntervalHours > 168 {
		return errBackupInvalidSettings
	}
	if settings.RetentionDays != 0 && (settings.RetentionDays < 7 || settings.RetentionDays > 3650) {
		return errBackupInvalidSettings
	}
	if settings.AgeRecipient != "" {
		if _, err := parseRecipient(settings.AgeRecipient); err != nil {
			return errBackupInvalidSettings
		}
	}
	if enabled && (settings.AccountID == "" || settings.Bucket == "" || settings.AccessKeyID == "" || len(settings.SecretAccessKey) == 0 || settings.AgeRecipient == "") {
		return errBackupInvalidSettings
	}
	return nil
}

// createBackup makes one backup unless one is already running (the scheduler's way).
func (s *Service) createBackup(ctx context.Context) (backupObject, string, error) {
	if s.panelOperationRunning() {
		return backupObject{}, "", errBackupBusy
	}
	if !s.mu.TryLock() {
		return backupObject{}, "", errBackupBusy
	}
	if s.panelOperationRunning() {
		s.mu.Unlock()
		return backupObject{}, "", errBackupBusy
	}
	defer s.mu.Unlock()
	s.running.Store(true)
	defer s.running.Store(false)
	return s.run(ctx)
}

// run makes one backup, within backupTimeout; s.mu is held.
func (s *Service) run(ctx context.Context) (_ backupObject, _ string, err error) {
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	interval := time.Duration(defaultIntervalHour) * time.Hour
	defer func() {
		s.backoff(err != nil, interval)
	}()
	settings, err := s.st.PanelBackupSettings(ctx)
	if err != nil {
		return backupObject{}, "", errBackupInvalidSettings
	}
	interval = intervalOf(settings)
	if err := validateSettings(settings, true); err != nil {
		if settings.Enabled {
			s.recordRun(ctx, false, errorCode(errBackupNotConfigured))
		}
		return backupObject{}, "", errBackupNotConfigured
	}
	api, err := s.r2Factory(ctx, settings)
	if err != nil {
		s.recordRun(ctx, false, errorCode(err))
		return backupObject{}, "", err
	}
	if err := checkBackupBucket(ctx, api, settings.Bucket); err != nil {
		s.recordRun(ctx, false, errorCode(errBackupStorageFailed))
		return backupObject{}, "", errBackupStorageFailed
	}
	// cannotMake ends a run whose archive could not be made: the owner sees one code, the log keeps what really happened.
	cannotMake := func(cause error) (backupObject, string, error) {
		s.log.Error("panel backup archive could not be made", "code", errorCode(errBackupArchiveFailed), "err", cause)
		s.recordRun(ctx, false, errorCode(errBackupArchiveFailed))
		return backupObject{}, "", errBackupArchiveFailed
	}
	workDir, snapshot, err := s.stageSnapshot(ctx, true)
	if err != nil {
		return cannotMake(err)
	}
	defer os.RemoveAll(workDir)
	archivePath := filepath.Join(workDir, "mistgate-backup.tar.gz.age")
	archive, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return cannotMake(err)
	}
	now := time.Now().UTC()
	createErr := CreateEncryptedArchive(ctx, s.dataDir, snapshot, s.masterKey, buildinfo.Version, settings.AgeRecipient, now, archive)
	closeErr := archive.Close()
	if err := errors.Join(createErr, closeErr); err != nil {
		return cannotMake(err)
	}
	key, err := backupObjectKey(now)
	if err != nil {
		return cannotMake(err)
	}
	size, err := uploadBackup(ctx, api, settings.Bucket, key, archivePath)
	if err != nil {
		s.recordRun(ctx, false, errorCode(err))
		return backupObject{}, "", err
	}
	object := backupObject{Key: key, Size: size, LastModified: now}
	warning := ""
	if err := pruneBackups(ctx, api, settings.Bucket, key, settings.RetentionDays, now); err != nil {
		warning = "retention_failed"
		s.log.Warn("panel backup retention failed", "code", warning)
	}
	if err := s.recordRun(ctx, true, warning); err != nil {
		s.log.Warn("save panel backup status failed", "code", "backup_status_unavailable")
		if warning == "" {
			warning = "backup_status_unavailable"
		}
	}
	return object, warning, nil
}

// stageSnapshot makes the consistent SQLite snapshot in a private directory under the panel data directory. A crashed
// prior backup's stage is removed first; callers hold s.mu and remove the returned directory on every exit path.
func (s *Service) stageSnapshot(ctx context.Context, withArchive bool) (workDir, snapshot string, err error) {
	if entries, readErr := os.ReadDir(s.dataDir); readErr == nil {
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() && strings.HasPrefix(name, stagePrefix) &&
				!s.protectRestoreStage(name) {
				_ = os.RemoveAll(filepath.Join(s.dataDir, entry.Name()))
			}
		}
	}
	if err = s.checkFreeSpace(withArchive); err != nil {
		return "", "", err
	}
	workDir, err = os.MkdirTemp(s.dataDir, snapshotStagePrefix)
	if err != nil {
		return "", "", err
	}
	stageDir := workDir
	defer func() {
		if err != nil {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err = os.Chmod(workDir, 0o700); err != nil {
		return "", "", err
	}
	snapshot = filepath.Join(workDir, "snapshot.db")
	if err = s.st.SnapshotDatabase(ctx, snapshot); err != nil {
		return "", "", err
	}
	return workDir, snapshot, nil
}

// spareDiskBytes stay free for the panel, which goes on writing while a backup is made.
const spareDiskBytes = 256 << 20

// checkFreeSpace refuses a backup that would fill the disk the panel's own database is on. The snapshot is as big as the
// database at most; the compressed archive, when it is made on the disk too, takes half of that at most.
func (s *Service) checkFreeSpace(withArchive bool) error {
	info, err := os.Stat(filepath.Join(s.dataDir, databaseName))
	if err != nil {
		return nil // the snapshot says what is wrong
	}
	need := info.Size() + spareDiskBytes
	if withArchive {
		need += info.Size() / 2
	}
	if free, ok := freeDiskBytes(s.dataDir); ok && free < need {
		return fmt.Errorf("backup: %d MiB are free beside the database and a backup of it needs %d MiB", free>>20, need>>20)
	}
	return nil
}

func (s *Service) recordRun(ctx context.Context, success bool, code string) error {
	statusCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.st.RecordPanelBackupRun(statusCtx, time.Now().UTC(), success, code)
}

func (s *Service) audit(ctx context.Context, action string, params any) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return
	}
	ip := auth.ClientIPFrom(ctx)
	ipText := ""
	if ip.IsValid() {
		ipText = ip.String()
	}
	if err := s.st.Audit(ctx, time.Now(), store.AuditEntry{
		Actor: auth.ActorID(ctx), Action: action, Params: string(encoded),
		Result: "ok", IP: ipText,
	}); err != nil {
		s.log.Warn("write backup audit event failed", "code", "audit_unavailable")
	}
}

func (s *Service) settingsProto(value store.PanelBackupSettings) *adminv1.BackupSettings {
	result := &adminv1.BackupSettings{
		AccountId: value.AccountID, Jurisdiction: value.Jurisdiction, Bucket: value.Bucket,
		AccessKeyId: value.AccessKeyID, HasSecret: len(value.SecretAccessKey) > 0,
		AgeRecipient: value.AgeRecipient, Enabled: value.Enabled,
		IntervalHours: int32(value.IntervalHours), RetentionDays: int32(value.RetentionDays),
		LastErrorCode: value.LastErrorCode, Running: s.running.Load(),
	}
	if !value.LastSuccess.IsZero() {
		result.LastSuccessUnix = value.LastSuccess.UTC().Unix()
	}
	return result
}

func backupProto(value backupObject) *adminv1.Backup {
	result := &adminv1.Backup{Key: value.Key, SizeBytes: value.Size}
	if !value.LastModified.IsZero() {
		result.CreatedUnix = value.LastModified.UTC().Unix()
	}
	return result
}

func connectCodeForBackupError(err error) connect.Code {
	switch {
	case errors.Is(err, errBackupBusy):
		return connect.CodeAborted
	case errors.Is(err, errBackupNotConfigured), errors.Is(err, errBackupInvalidSettings):
		return connect.CodeFailedPrecondition
	case errors.Is(err, errBackupStorageFailed), errors.Is(err, errBackupStorageDeleteFailed):
		return connect.CodeUnavailable
	default:
		return connect.CodeInternal
	}
}

func errorCode(err error) string {
	switch {
	case errors.Is(err, errBackupBusy):
		return "backup_already_running"
	case errors.Is(err, errBackupNotConfigured):
		return "backup_not_configured"
	case errors.Is(err, errBackupInvalidSettings):
		return "backup_settings_invalid"
	case errors.Is(err, errBackupStorageDeleteFailed):
		return "backup_storage_delete_failed"
	case errors.Is(err, errBackupStorageFailed):
		return "backup_storage_failed"
	default:
		return "backup_create_failed"
	}
}

// generateRecoveryKey creates a hybrid age identity using the library's native format.
func generateRecoveryKey(dst io.Writer) (string, error) {
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", err
	}
	if _, err := io.WriteString(dst, identity.String()+"\n"); err != nil {
		return "", err
	}
	return identity.Recipient().String(), nil
}
