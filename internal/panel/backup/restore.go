//go:build !js

package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"filippo.io/age"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/instance"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
)

const (
	maxRestoreKeyBytes      = 64 << 10
	maxRestoreStageBytes    = maxEncryptedBytes + 2*maxPlaintextBytes
	restoreStageTTL         = 30 * time.Minute
	uploadStageTTL          = 30 * time.Minute
	restoreHelperStartGrace = 3 * time.Minute
	restoreResultKey        = "backup.restore_result"
	restoreStagePrefix      = update.PanelRestoreStagePrefix
	uploadStagePrefix       = stagePrefix + "upload-"
)

var r2ArchiveKeyPattern = regexp.MustCompile(`^mistgate/backups/v1/[A-Za-z0-9/_-]+\.tar\.gz\.age$`)

type uploadRecord struct {
	stageDir string
	fileName string
	expires  time.Time
}

type restoreRecord struct {
	stageDir string
	request  update.PanelRestoreRequest
	summary  *adminv1.RestoreSummary
	expires  time.Time
}

type dataCounts struct {
	nodes, users, profiles int64
}

func newRestoreID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func (s *Service) upload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeRestoreConnectError(w, r, connect.CodeInvalidArgument, "use POST")
		return
	}
	if r.URL.Path != auth.BackupUploadProcedure {
		http.NotFound(w, r)
		return
	}
	if err := edition.Check(s.edge, edition.Backups); err != nil {
		writeRestoreConnectError(w, r, connect.CodeUnimplemented, "backup restore is available on the VPS edition")
		return
	}
	if _, err := auth.OwnerSession(r.Context()); err != nil {
		writeRestoreConnectError(w, r, connect.CodePermissionDenied, "owner access required")
		return
	}
	if err := s.requireOwnerStepUp(r.Context()); err != nil {
		writeRestoreConnectErr(w, r, err)
		return
	}
	if s.panelOperationRunning() {
		writeRestoreConnectError(w, r, connect.CodeAborted, "a panel restore is already running")
		return
	}
	if err := s.checkRestore(); err != nil {
		writeRestoreConnectErr(w, r, err)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/octet-stream" {
		writeRestoreConnectError(w, r, connect.CodeInvalidArgument, "send the archive as application/octet-stream")
		return
	}
	if r.ContentLength > maxEncryptedBytes {
		writeRestoreConnectError(w, r, connect.CodeResourceExhausted, "the encrypted archive exceeds the upload size limit")
		return
	}
	if !s.tryBeginArchiveWork(maxEncryptedBytes) {
		writeRestoreConnectError(w, r, connect.CodeAborted, "an archive transfer or restore preparation is already running")
		return
	}
	defer s.endArchiveWork()
	fileName := safeUploadFileName(r.Header.Get("X-Mistgate-Filename"))
	if fileName == "" {
		fileName = "backup.tar.gz.age"
	}
	stageDir, err := os.MkdirTemp(s.dataDir, uploadStagePrefix)
	if err != nil {
		writeRestoreConnectError(w, r, connect.CodeInternal, "could not create the private upload stage")
		return
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		writeRestoreConnectError(w, r, connect.CodeInternal, "could not secure the private upload stage")
		return
	}
	s.setStageActive(stageDir, true)
	defer s.setStageActive(stageDir, false)
	archivePath := filepath.Join(stageDir, "backup.tar.gz.age")
	f, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		writeRestoreConnectError(w, r, connect.CodeInternal, "could not create the private upload file")
		return
	}
	n, copyErr := io.Copy(f, http.MaxBytesReader(w, r.Body, maxEncryptedBytes))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || n < 1 {
		_ = os.RemoveAll(stageDir)
		var maxErr *http.MaxBytesError
		if errors.As(copyErr, &maxErr) {
			writeRestoreConnectError(w, r, connect.CodeResourceExhausted, "the encrypted archive exceeds the upload size limit")
			return
		}
		writeRestoreConnectError(w, r, connect.CodeInvalidArgument, "the archive upload was incomplete or invalid")
		return
	}
	id, err := newRestoreID()
	if err != nil {
		_ = os.RemoveAll(stageDir)
		writeRestoreConnectError(w, r, connect.CodeInternal, "could not register the private upload")
		return
	}
	s.restore.mu.Lock()
	s.restore.uploads[id] = uploadRecord{stageDir: stageDir, fileName: fileName, expires: s.now().Add(uploadStageTTL)}
	s.restore.mu.Unlock()
	s.audit(r.Context(), "backup.uploaded", map[string]any{"file_name": fileName, "size_bytes": n})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		UploadID string `json:"upload_id"`
	}{UploadID: id})
}

func (s *Service) tryBeginArchiveWork(reserve int64) bool {
	s.restore.mu.Lock()
	if s.restore.archiveWork || s.panelOperationRunning() {
		s.restore.mu.Unlock()
		return false
	}
	s.restore.archiveWork = true
	s.restore.mu.Unlock()
	withinBudget, err := restoreStageBudgetAllows(s.dataDir, reserve, maxRestoreStageBytes)
	if err != nil || !withinBudget {
		s.endArchiveWork()
		return false
	}
	return true
}

func (s *Service) endArchiveWork() {
	s.restore.mu.Lock()
	s.restore.archiveWork = false
	s.restore.mu.Unlock()
}

// checkRestore refuses, before a file is uploaded or a key is asked for, where the helper would refuse too.
func (s *Service) checkRestore() error {
	if s.restore.check == nil || s.restore.check() == nil {
		return nil
	}
	return connect.NewError(connect.CodeUnimplemented, errors.New("this server cannot replace the panel's data in one step"))
}

func safeUploadFileName(value string) string {
	value = strings.ReplaceAll(value, `\`, "/")
	value = filepath.Base(value)
	value = strings.TrimSpace(value)
	if len(value) > 255 || value == "." || value == string(filepath.Separator) || !utf8.ValidString(value) {
		return ""
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return value
}

func writeRestoreConnectError(w http.ResponseWriter, r *http.Request, code connect.Code, message string) {
	_ = connect.NewErrorWriter().Write(w, r, connect.NewError(code, errors.New(message)))
}

func writeRestoreConnectErr(w http.ResponseWriter, r *http.Request, err error) {
	var ce *connect.Error
	if errors.As(err, &ce) {
		_ = connect.NewErrorWriter().Write(w, r, ce)
		return
	}
	writeRestoreConnectError(w, r, connect.CodePermissionDenied, "confirm it is you first")
}

func (s *Service) setStageActive(path string, active bool) {
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	if s.restore.activeStages == nil {
		s.restore.activeStages = map[string]bool{}
	}
	if active {
		s.restore.activeStages[path] = true
	} else {
		delete(s.restore.activeStages, path)
	}
}

func (s *Service) trySetStageActive(path string) bool {
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	if s.panelOperationRunning() {
		return false
	}
	if s.restore.activeStages == nil {
		s.restore.activeStages = map[string]bool{}
	}
	s.restore.activeStages[path] = true
	return true
}

func (s *Service) cleanupExpiredStages(now time.Time) {
	cutoff := now.Add(-max(restoreStageTTL, uploadStageTTL))
	var remove []string
	s.restore.mu.Lock()
	for id, record := range s.restore.uploads {
		if !now.Before(record.expires) {
			remove = append(remove, record.stageDir)
			delete(s.restore.uploads, id)
		}
	}
	for id, record := range s.restore.restores {
		if !now.Before(record.expires) {
			remove = append(remove, record.stageDir)
			delete(s.restore.restores, id)
		}
	}
	active := make(map[string]bool, len(s.restore.activeStages))
	for path := range s.restore.activeStages {
		active[path] = true
	}
	activeStageCount := len(active)
	s.restore.mu.Unlock()
	for _, path := range remove {
		_ = os.RemoveAll(path)
	}
	entries, err := os.ReadDir(s.dataDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		extractionStage := strings.HasPrefix(name, extractStagePrefix)
		if !entry.IsDir() || (!strings.HasPrefix(name, restoreStagePrefix) && !strings.HasPrefix(name, uploadStagePrefix) && !extractionStage) {
			continue
		}
		path := filepath.Join(s.dataDir, name)
		if active[path] || (extractionStage && activeStageCount > 0) {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(path)
		}
	}
}

func restoreStageBudgetAllows(dataDir string, reserve, limit int64) (bool, error) {
	if reserve < 0 || limit < 0 || reserve > limit {
		return false, nil
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return false, err
	}
	var used int64
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, restoreStagePrefix) && !strings.HasPrefix(name, uploadStagePrefix) {
			continue
		}
		path := filepath.Join(dataDir, name)
		if err := filepath.WalkDir(path, func(current string, _ os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			info, err := os.Lstat(current)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return errors.New("restore stage contains a symlink")
			}
			if info.IsDir() {
				return nil
			}
			if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > limit-used {
				return errors.New("restore stage exceeds the aggregate size limit")
			}
			used += info.Size()
			return nil
		}); err != nil {
			return false, err
		}
	}
	return used <= limit-reserve, nil
}

func (s *Service) prepareRestore(ctx context.Context, req *connect.Request[adminv1.PrepareRestoreRequest]) (*connect.Response[adminv1.PrepareRestoreResponse], error) {
	if req != nil && req.Msg != nil {
		defer clearIdentities(req.Msg)
	}
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(s.edge, edition.Backups); err != nil {
		return nil, err
	}
	if err := s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	if s.panelOperationRunning() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("a panel restore is already running"))
	}
	if err := s.checkRestore(); err != nil {
		return nil, err
	}
	s.cleanupExpiredStages(s.now())
	if req == nil || req.Msg == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("restore request is missing"))
	}
	msg := req.Msg
	sourceCount := 0
	if msg.UploadId != "" {
		sourceCount++
	}
	if msg.R2ObjectKey != "" {
		sourceCount++
	}
	keyCount := 0
	if len(msg.IdentityFile) > 0 {
		keyCount++
	}
	if msg.Passphrase != "" {
		keyCount++
	}
	if sourceCount != 1 || keyCount != 1 || len(msg.IdentityFile) > maxRestoreKeyBytes {
		clear(msg.IdentityFile)
		msg.IdentityFile = nil
		msg.Passphrase = ""
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("choose one archive source and exactly one recovery key"))
	}
	reserve := maxPlaintextBytes
	if msg.R2ObjectKey != "" {
		reserve += maxEncryptedBytes
	}
	if !s.tryBeginArchiveWork(reserve) {
		return nil, connect.NewError(connect.CodeAborted, errors.New("an archive transfer or restore preparation is already running"))
	}
	defer s.endArchiveWork()
	identities, keyErr := restoreIdentities(msg)
	if keyErr != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("the recovery key is invalid"))
	}
	var archivePath, fileName, source string
	var cleanupArchive func()
	if msg.UploadId != "" {
		record, ok := s.takeUpload(msg.UploadId)
		if !ok {
			if s.restore.pending.Load() {
				return nil, connect.NewError(connect.CodeAborted, errors.New("a panel restore is already running"))
			}
			return nil, connect.NewError(connect.CodeNotFound, errors.New("the uploaded archive has expired or does not exist"))
		}
		defer s.setStageActive(record.stageDir, false)
		defer os.RemoveAll(record.stageDir)
		archivePath, fileName, source = filepath.Join(record.stageDir, "backup.tar.gz.age"), record.fileName, "upload"
	} else {
		path, name, err := s.downloadR2Archive(ctx, msg.R2ObjectKey)
		if err != nil {
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("the R2 backup could not be downloaded"))
		}
		defer s.setStageActive(filepath.Dir(path), false)
		archivePath, fileName, source, cleanupArchive = path, name, "r2", func() { _ = os.RemoveAll(filepath.Dir(path)) }
	}
	if cleanupArchive != nil {
		defer cleanupArchive()
	}
	stageID, err := newRestoreID()
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("could not create the private restore stage"))
	}
	stageDir := filepath.Join(s.dataDir, restoreStagePrefix+stageID)
	if !s.trySetStageActive(stageDir) {
		return nil, connect.NewError(connect.CodeAborted, errors.New("a panel restore is already running"))
	}
	defer s.setStageActive(stageDir, false)
	info, err := restoreArchiveFile(ctx, archivePath, identities, stageDir)
	clearIdentities(msg)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the archive could not be decrypted or did not pass verification"))
	}
	summary, err := s.restoreSummary(ctx, stageDir, info)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the verified archive summary could not be read"))
	}
	restoreID, err := newRestoreID()
	if err != nil {
		_ = os.RemoveAll(stageDir)
		return nil, connect.NewError(connect.CodeInternal, errors.New("could not register the private restore stage"))
	}
	metadata := update.PanelRestoreRequest{StageDir: filepath.Base(stageDir), Source: source, FileName: fileName, MadeByVersion: info.AppVersion}
	s.restore.mu.Lock()
	s.restore.restores[restoreID] = restoreRecord{stageDir: stageDir, request: metadata, summary: summary, expires: s.now().Add(restoreStageTTL)}
	s.restore.mu.Unlock()
	return connect.NewResponse(&adminv1.PrepareRestoreResponse{RestoreId: restoreID, Summary: summary}), nil
}

func restoreIdentities(msg *adminv1.PrepareRestoreRequest) ([]age.Identity, error) {
	if len(msg.IdentityFile) != 0 {
		identities, err := age.ParseIdentities(bytes.NewReader(msg.IdentityFile))
		clear(msg.IdentityFile)
		msg.IdentityFile = nil
		if err != nil || len(identities) == 0 {
			return nil, errors.New("invalid identity")
		}
		return identities, nil
	}
	passphrase := msg.Passphrase
	msg.Passphrase = ""
	identity, err := passphraseIdentity(passphrase)
	passphraseBytes := []byte(passphrase)
	clear(passphraseBytes)
	if err != nil {
		return nil, errors.New("invalid passphrase")
	}
	return []age.Identity{identity}, nil
}

func clearIdentities(msg *adminv1.PrepareRestoreRequest) {
	if msg == nil {
		return
	}
	clear(msg.IdentityFile)
	msg.IdentityFile = nil
	msg.Passphrase = ""
}

func (s *Service) takeUpload(id string) (uploadRecord, bool) {
	if len(id) != 32 {
		return uploadRecord{}, false
	}
	if _, err := hex.DecodeString(id); err != nil {
		return uploadRecord{}, false
	}
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	record, ok := s.restore.uploads[id]
	if !ok || s.panelOperationRunning() {
		return uploadRecord{}, false
	}
	delete(s.restore.uploads, id)
	if !s.now().Before(record.expires) {
		_ = os.RemoveAll(record.stageDir)
		return uploadRecord{}, false
	}
	if s.restore.activeStages == nil {
		s.restore.activeStages = map[string]bool{}
	}
	s.restore.activeStages[record.stageDir] = true
	return record, true
}

func restoreArchiveFile(ctx context.Context, path string, identities []age.Identity, destination string) (ArchiveInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return ArchiveInfo{}, err
	}
	info, statErr := f.Stat()
	if statErr != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxEncryptedBytes {
		_ = f.Close()
		return ArchiveInfo{}, errors.New("invalid encrypted archive")
	}
	archiveInfo, restoreErr := RestoreEncryptedArchiveWithInfo(ctx, f, identities, destination)
	closeErr := f.Close()
	return archiveInfo, errors.Join(restoreErr, closeErr)
}

func (s *Service) downloadR2Archive(ctx context.Context, key string) (string, string, error) {
	if !r2ArchiveKeyPattern.MatchString(key) || strings.Contains(key, "..") || strings.ContainsAny(key, "\\\r\n\x00") {
		return "", "", errors.New("invalid backup object key")
	}
	settings, err := s.st.PanelBackupSettings(ctx)
	if err != nil {
		return "", "", errBackupInvalidSettings
	}
	api, err := s.r2Factory(ctx, settings)
	if err != nil {
		return "", "", err
	}
	stageDir, err := os.MkdirTemp(s.dataDir, uploadStagePrefix)
	if err != nil {
		return "", "", err
	}
	if err := os.Chmod(stageDir, 0o700); err != nil {
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	if !s.trySetStageActive(stageDir) {
		_ = os.RemoveAll(stageDir)
		return "", "", errBackupBusy
	}
	path := filepath.Join(stageDir, "backup.tar.gz.age")
	if _, err := downloadBackup(ctx, api, settings.Bucket, key, path); err != nil {
		s.setStageActive(stageDir, false)
		_ = os.RemoveAll(stageDir)
		return "", "", err
	}
	return path, filepath.Base(key), nil
}

func (s *Service) restoreSummary(ctx context.Context, stageDir string, info ArchiveInfo) (*adminv1.RestoreSummary, error) {
	archived, err := store.Open(ctx, filepath.Join(stageDir, databaseName))
	if err != nil {
		return nil, err
	}
	defer archived.Close()
	counts, err := queryDataCounts(ctx, archived.R)
	if err != nil {
		return nil, err
	}
	brand, err := instance.Load(ctx, archived)
	if err != nil {
		return nil, err
	}
	current, err := queryDataCounts(ctx, s.st.R)
	if err != nil {
		return nil, err
	}
	name := brand.BrandName()
	if strings.TrimSpace(name) == "" {
		name = "Mistgate"
	}
	return &adminv1.RestoreSummary{
		PanelName: name, MadeByVersion: info.AppVersion, CreatedUnix: info.CreatedAt.UTC().Unix(),
		BackupNodes: counts.nodes, BackupUsers: counts.users, BackupProfiles: counts.profiles,
		CurrentNodes: current.nodes, CurrentUsers: current.users, CurrentProfiles: current.profiles,
	}, nil
}

func queryDataCounts(ctx context.Context, db *sql.DB) (dataCounts, error) {
	var counts dataCounts
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM node`).Scan(&counts.nodes); err != nil {
		return dataCounts{}, err
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM user`).Scan(&counts.users); err != nil {
		return dataCounts{}, err
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM profile`).Scan(&counts.profiles); err != nil {
		return dataCounts{}, err
	}
	return counts, nil
}

func (r rpc) PrepareRestore(ctx context.Context, req *connect.Request[adminv1.PrepareRestoreRequest]) (*connect.Response[adminv1.PrepareRestoreResponse], error) {
	return r.s.prepareRestore(ctx, req)
}

func (r rpc) ConfirmRestore(ctx context.Context, req *connect.Request[adminv1.ConfirmRestoreRequest]) (*connect.Response[adminv1.ConfirmRestoreResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	if err := r.s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.Msg == nil || req.Msg.RestoreId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("restore id is required"))
	}
	if err := r.s.consumeRestoreResult(ctx); err != nil { // the next helper run drops an unread one
		return nil, connect.NewError(connect.CodeInternal, errors.New("the end of the previous restore could not be recorded"))
	}
	r.s.cleanupExpiredStages(r.s.now())
	r.s.restore.mu.Lock()
	record, ok := r.s.restore.restores[req.Msg.RestoreId]
	r.s.restore.mu.Unlock()
	if !ok || !r.s.now().Before(record.expires) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("the prepared restore has expired or does not exist"))
	}
	// Case does not matter: the name is shown in a label that can be upper-cased, and it guards against a slip, not an attacker.
	if !strings.EqualFold(strings.TrimSpace(req.Msg.TypedPanelName), strings.TrimSpace(record.summary.PanelName)) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the typed panel name does not match"))
	}
	if r.s.panelOperationRunning() || !r.s.mu.TryLock() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("a backup or restore is already running"))
	}
	defer r.s.mu.Unlock()
	r.s.restore.mu.Lock()
	current, stillPrepared := r.s.restore.restores[req.Msg.RestoreId]
	if !stillPrepared || current.stageDir != record.stageDir || !r.s.now().Before(current.expires) {
		r.s.restore.mu.Unlock()
		return nil, connect.NewError(connect.CodeNotFound, errors.New("the prepared restore has expired or does not exist"))
	}
	if r.s.panelOperationRunning() || r.s.restore.archiveWork || len(r.s.restore.activeStages) > 0 {
		r.s.restore.mu.Unlock()
		return nil, connect.NewError(connect.CodeAborted, errors.New("an archive transfer or restore preparation is already running"))
	}
	delete(r.s.restore.restores, req.Msg.RestoreId)
	if r.s.restore.activeStages == nil {
		r.s.restore.activeStages = map[string]bool{}
	}
	r.s.restore.activeStages[record.stageDir] = true
	r.s.restore.pending.Store(true)
	r.s.restore.mu.Unlock()
	restoreScheduled := false
	defer func() {
		r.s.setStageActive(record.stageDir, false)
		if !restoreScheduled {
			_ = os.RemoveAll(record.stageDir)
		}
	}()
	beforeStart := func() error {
		return r.s.auditEvent(ctx, "backup.restore_started", map[string]any{
			"source": record.request.Source, "file_name": record.request.FileName, "made_by_version": record.request.MadeByVersion,
		})
	}
	if r.s.restore.panelData == nil {
		r.s.restore.pending.Store(false)
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("panel restore helper is unavailable"))
	}
	acceptedRequest := record.request
	acceptedRequest.RequestedUnix = r.s.now().UTC().Unix()
	r.s.restore.mu.Lock()
	r.s.restore.pendingRestore = acceptedRequest // named before the helper starts: its end, or an earlier one, may come at once
	r.s.restore.mu.Unlock()
	if err := r.s.restore.panelData(context.WithoutCancel(ctx), RestoreRequest{
		StageDir: acceptedRequest.StageDir, Source: acceptedRequest.Source, FileName: acceptedRequest.FileName,
		MadeByVersion: acceptedRequest.MadeByVersion, RequestedUnix: acceptedRequest.RequestedUnix,
	}, beforeStart); err != nil {
		r.s.closePendingAttempt(acceptedRequest.StageDir)
		return nil, restoreStartError(err)
	}
	restoreScheduled = true
	return connect.NewResponse(&adminv1.ConfirmRestoreResponse{}), nil
}

func restoreStartError(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("the panel restore helper could not be started"))
}

// These two reads are owner-only without fresh step-up so the Backups page can load them every time it opens.
func (r rpc) ListKeptData(ctx context.Context, _ *connect.Request[adminv1.ListKeptDataRequest]) (*connect.Response[adminv1.ListKeptDataResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	items, err := listKeptData(filepath.Dir(r.s.dataDir), filepath.Base(r.s.dataDir))
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("kept restore data could not be listed"))
	}
	return connect.NewResponse(&adminv1.ListKeptDataResponse{Directories: items}), nil
}

func (r rpc) DeleteKeptData(ctx context.Context, req *connect.Request[adminv1.DeleteKeptDataRequest]) (*connect.Response[adminv1.DeleteKeptDataResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	if err := r.s.requireOwnerStepUp(ctx); err != nil {
		return nil, err
	}
	if req == nil || req.Msg == nil || req.Msg.Name == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("kept directory name is required"))
	}
	if r.s.panelOperationRunning() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("a panel update or restore is already running"))
	}
	keptPath, ok := keptDataPath(filepath.Dir(r.s.dataDir), filepath.Base(r.s.dataDir), req.Msg.Name)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("only a .before-restore directory can be deleted"))
	}
	info, err := os.Lstat(keptPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("kept restore directory does not exist"))
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("kept restore path is not a real directory"))
	}
	if r.s.restore.deleteKeptData == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("kept-data deletion helper is unavailable"))
	}
	if !r.s.mu.TryLock() {
		return nil, connect.NewError(connect.CodeAborted, errors.New("a backup or restore is already running"))
	}
	defer r.s.mu.Unlock()
	r.s.restore.mu.Lock()
	workRunning := r.s.restore.archiveWork || len(r.s.restore.activeStages) > 0
	r.s.restore.mu.Unlock()
	if workRunning {
		return nil, connect.NewError(connect.CodeAborted, errors.New("an archive transfer or restore preparation is already running"))
	}
	if err := r.s.restore.deleteKeptData(ctx, req.Msg.Name); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("kept restore directory could not be deleted"))
	}
	r.s.audit(ctx, "backup.kept_data_deleted", map[string]any{"name": req.Msg.Name})
	return connect.NewResponse(&adminv1.DeleteKeptDataResponse{}), nil
}

var keptDataNamePattern = regexp.MustCompile(`^.+\.before-restore-[0-9]{8}-[0-9]{6}$`)

func keptDataPath(parent, dataBase, name string) (string, bool) {
	if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, "/\\\x00") || !strings.HasPrefix(name, dataBase+".before-restore-") || !keptDataNamePattern.MatchString(name) {
		return "", false
	}
	return filepath.Join(parent, name), true
}

func listKeptData(parent, dataBase string) ([]*adminv1.KeptData, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil, err
	}
	var result []*adminv1.KeptData
	for _, entry := range entries {
		name := entry.Name()
		path, ok := keptDataPath(parent, dataBase, name)
		if !ok || !entry.IsDir() {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		var size int64
		modified := info.ModTime()
		err = filepath.WalkDir(path, func(current string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			item, err := os.Lstat(current)
			if err != nil {
				return err
			}
			if item.Mode().IsRegular() {
				size += item.Size()
			}
			if item.ModTime().After(modified) {
				modified = item.ModTime()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		result = append(result, &adminv1.KeptData{Name: name, SizeBytes: size, ModifiedUnix: modified.Unix()})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name > result[j].Name })
	return result, nil
}

func (r rpc) GetRestoreResult(ctx context.Context, _ *connect.Request[adminv1.GetRestoreResultRequest]) (*connect.Response[adminv1.GetRestoreResultResponse], error) {
	if _, err := auth.OwnerSession(ctx); err != nil {
		return nil, err
	}
	if err := edition.Check(r.s.edge, edition.Backups); err != nil {
		return nil, err
	}
	_ = r.s.consumeRestoreResult(ctx) // the next pass tries again
	encoded, err := r.s.st.Setting(ctx, restoreResultKey)
	if errors.Is(err, store.ErrNotFound) {
		return connect.NewResponse(&adminv1.GetRestoreResultResponse{}), nil
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("restore result could not be read"))
	}
	var result update.PanelRestoreResult
	if err := json.Unmarshal([]byte(encoded), &result); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("restore result is invalid"))
	}
	return connect.NewResponse(&adminv1.GetRestoreResultResponse{Outcome: result.Outcome, Source: result.Source,
		FileName: result.FileName, MadeByVersion: result.MadeByVersion, CompletedUnix: result.CompletedUnix}), nil
}

// toldRestore is the last end of a restore the owner was told, and which attempts were told at all.
type toldRestore struct {
	update.PanelRestoreResult
	Attempts []toldAttempt `json:"attempts"` // the newest last; nil: told by a panel of an earlier version
}

// toldAttempt is a restore by the name of its stage, which no other has. The request's time is what the helper dates the end of
// an interrupted restore by.
type toldAttempt struct {
	StageDir      string `json:"stage_dir"`
	FileName      string `json:"file_name"`
	RequestedUnix int64  `json:"requested_unix"`
	Outcome       string `json:"outcome"`
}

// A dead helper's lock stays through restores whose helper never started, so more than the last attempt is remembered.
const maxToldAttempts = 16

// attempt finds the told attempt whose end the next helper run wrote once more when it closed the interrupted restore. The times
// are compared for being the same, never for being later: the clock may have been wrong.
func (t toldRestore) attempt(result update.PanelRestoreResult) int {
	return slices.IndexFunc(t.Attempts, func(a toldAttempt) bool {
		return a.FileName == result.FileName && a.RequestedUnix == result.CompletedUnix
	})
}

func (t toldRestore) covers(request update.PanelRestoreRequest) bool {
	if t.Attempts == nil {
		return t.FileName == request.FileName && t.CompletedUnix >= request.RequestedUnix
	}
	return slices.ContainsFunc(t.Attempts, func(a toldAttempt) bool { return a.StageDir == request.StageDir })
}

// consumeRestoreResult tells the owner what the helper wrote. An error means that there is an end and it could not be told.
func (s *Service) consumeRestoreResult(ctx context.Context) error {
	s.restore.consume.Lock() // the page and the maintenance pass both come here
	defer s.restore.consume.Unlock()
	// The request is read before the result: the helper drops an earlier result before it takes the request.
	attempt := s.pendingAttempt()
	request, requestErr := update.ReadPanelRestoreRequest(s.dataDir)
	result, err := update.ReadPanelRestoreResult(s.dataDir)
	if err != nil {
		return nil // none, or not one the panel can read
	}
	if requestErr == nil && request.StageDir == attempt.StageDir {
		attempt = update.PanelRestoreRequest{} // it still waits for the helper: the result is of an earlier one
	} else if attempt.FileName != result.FileName {
		attempt = update.PanelRestoreRequest{}
	}
	ended, err := s.tellRestoreEnd(ctx, result, attempt)
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(s.dataDir, update.PanelRestoreResultFileName))
	s.closePendingAttempt(ended)
	return nil
}

// tellRestoreEnd writes the end of a restore to the log and for the page, unless it was told already, and returns the stage it
// ended. attempt has no name when it is not known whose end this is. The caller holds s.restore.consume.
func (s *Service) tellRestoreEnd(ctx context.Context, result update.PanelRestoreResult, attempt update.PanelRestoreRequest) (ended string, err error) {
	ctx = context.WithoutCancel(ctx) // the owner may leave the page between the log and the setting
	told, err := s.toldRestoreResult(ctx)
	if err != nil {
		return "", err
	}
	ended = attempt.StageDir
	if i := told.attempt(result); attempt.StageDir == "" && i >= 0 {
		ended = told.Attempts[i].StageDir
		if told.Attempts[i].Outcome != "failed" || result.Outcome != "restored" {
			return ended, nil
		}
		told.Attempts[i].Outcome = result.Outcome // what was said is corrected, never to a failure
		if i == len(told.Attempts)-1 {
			told.PanelRestoreResult = result
		}
	} else if attempt.StageDir == "" && (told.PanelRestoreResult == result || // read twice: the file could not be removed
		told.Attempts == nil && told.FileName == result.FileName && told.Outcome == result.Outcome && told.CompletedUnix >= result.CompletedUnix) {
		return ended, nil
	} else {
		told.PanelRestoreResult = result
		if told.Attempts == nil {
			told.Attempts = []toldAttempt{}
		}
		if attempt.StageDir != "" {
			told.Attempts = append(told.Attempts, toldAttempt{attempt.StageDir, attempt.FileName, attempt.RequestedUnix, result.Outcome})
			told.Attempts = told.Attempts[max(0, len(told.Attempts)-maxToldAttempts):]
		}
	}
	action := "backup.restore_failed"
	if result.Outcome == "restored" {
		action = "backup.restored"
	}
	encoded, err := json.Marshal(told)
	if err != nil {
		return "", err
	}
	if err := s.auditEvent(ctx, action, map[string]any{"source": result.Source, "file_name": result.FileName, "made_by_version": result.MadeByVersion}); err != nil {
		return "", err
	}
	return ended, s.st.SetSettings(ctx, map[string]string{restoreResultKey: string(encoded)})
}

func (s *Service) pendingAttempt() update.PanelRestoreRequest {
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	return s.restore.pendingRestore
}

// closePendingAttempt ends the wait for that stage's restore. Another one that waits goes on.
func (s *Service) closePendingAttempt(stageDir string) {
	s.restore.mu.Lock()
	defer s.restore.mu.Unlock()
	if s.restore.pendingRestore.StageDir != stageDir && s.restore.pendingRestore.StageDir != "" {
		return
	}
	delete(s.restore.activeStages, filepath.Join(s.dataDir, stageDir))
	s.restore.pendingRestore = update.PanelRestoreRequest{}
	s.restore.pending.Store(false)
}

// toldRestoreResult is zero when this data's panel told no end of a restore.
func (s *Service) toldRestoreResult(ctx context.Context) (told toldRestore, err error) {
	encoded, err := s.st.Setting(ctx, restoreResultKey)
	if errors.Is(err, store.ErrNotFound) {
		return told, nil
	}
	if err != nil {
		return told, err
	}
	if json.Unmarshal([]byte(encoded), &told) != nil {
		return toldRestore{}, nil // unreadable: as if nothing was told
	}
	return told, nil
}

// reconcilePendingRestore records the end of a restore whose helper is gone without a result: it never started, or it died.
// The restore failed, unless the panel runs on the restored data. This also prevents an accepted request whose systemd unit
// never started from locking backups.
func (s *Service) reconcilePendingRestore(ctx context.Context) {
	if s.pendingAttempt().StageDir == "" {
		s.reconstructPendingRestore(ctx)
	}
	s.restore.consume.Lock()
	defer s.restore.consume.Unlock()
	request := s.pendingAttempt()
	if request.StageDir == "" || !s.restore.pending.Load() {
		return
	}
	_, active, exists, stateErr := update.ReadPanelOperationState(s.dataDir, s.now())
	if stateErr != nil || active {
		return
	}
	if _, err := update.ReadPanelRestoreResult(s.dataDir); err == nil { // read after the lock: the helper writes it before it lets go
		return // the next pass tells it
	}
	if s.now().Sub(time.Unix(request.RequestedUnix, 0)).Abs() < restoreHelperStartGrace { // Abs: the clock may have been ahead
		return
	}
	_, requestErr := update.ReadPanelRestoreRequest(s.dataDir)
	if s.restore.helperRunning != nil && s.restore.helperRunning() && requestErr != nil && !exists {
		return
	}
	result := update.PanelRestoreResult{
		Outcome: "failed", Source: request.Source, FileName: request.FileName,
		MadeByVersion: request.MadeByVersion, CompletedUnix: s.now().UTC().Unix(),
	}
	if update.PanelRunsOnRestore(s.dataDir, request.StageDir) {
		result.Outcome = "restored"
	}
	if _, err := s.tellRestoreEnd(ctx, result, request); err != nil { // the request stays until its end is told
		s.log.Error("record panel restore helper failure", "code", "restore_result_write_failed")
		return
	}
	if err := update.RemovePanelRestoreRequest(s.dataDir); err != nil {
		s.log.Warn("remove stale panel restore request", "code", "restore_request_cleanup_failed")
	}
	if stagePath, ok := restoreStagePath(s.dataDir, request.StageDir); ok {
		_ = os.RemoveAll(stagePath)
	}
	s.closePendingAttempt(request.StageDir)
}

func restoreStagePath(dataDir, name string) (string, bool) {
	if filepath.Base(name) != name || len(name) != len(restoreStagePrefix)+32 || !strings.HasPrefix(name, restoreStagePrefix) {
		return "", false
	}
	for _, r := range strings.TrimPrefix(name, restoreStagePrefix) {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return "", false
		}
	}
	return filepath.Join(dataDir, name), true
}

func (s *Service) auditEvent(ctx context.Context, action string, params any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ip := auth.ClientIPFrom(ctx)
	ipText := ""
	if ip.IsValid() {
		ipText = ip.String()
	}
	return s.st.Audit(ctx, time.Now(), store.AuditEntry{Actor: auth.ActorID(ctx), Action: action, Params: string(encoded), Result: "ok", IP: ipText})
}
