//go:build !js

package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"filippo.io/age"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
)

// deadHelper is a panel started again after the root helper died in a restore: its lock stays beside the data. onBackup:
// the directories were exchanged already, and the marker of the restored tree lies in the data directory.
func deadHelper(t *testing.T, onBackup bool) (*Service, update.PanelRestoreRequest) {
	t.Helper()
	s, _, _ := newTestService(t)
	id, asked := strings.Repeat("a", 32), time.Now().Add(-time.Hour)
	request := update.PanelRestoreRequest{StageDir: restoreStagePrefix + id, Source: "upload", FileName: "backup.tar.gz.age",
		MadeByVersion: "v1.2.3", RequestedUnix: asked.Unix()}
	writeLock(t, s.dataDir, request)
	t.Cleanup(func() { _ = os.Remove(s.dataDir + ".mistgate-operation.lock") })
	if onBackup {
		if err := os.WriteFile(filepath.Join(s.dataDir, ".mistgate-restore-marker-"+id), []byte(request.StageDir), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s.restarted(t), request
}

func writeLock(t *testing.T, dataDir string, request update.PanelRestoreRequest) {
	t.Helper()
	lock, err := json.Marshal(update.PanelOperationState{ID: strings.Repeat("1", 32), Kind: "restore", StartedUnix: request.RequestedUnix,
		HeartbeatUnix: request.RequestedUnix, RestoreRequest: &request})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataDir+".mistgate-operation.lock", lock, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (s *Service) restarted(t *testing.T) *Service {
	t.Helper()
	again, err := New(Config{Store: s.st, Vault: s.vault, DataDir: s.dataDir, MasterKey: s.masterKey})
	if err != nil {
		t.Fatal(err)
	}
	return again
}

// wantEnds checks the ends of restores in the log, oldest first, and what the page shows.
func wantEnds(t *testing.T, s *Service, outcome string, actions ...string) {
	t.Helper()
	rows, err := s.st.R.QueryContext(context.Background(), `SELECT action FROM audit WHERE action IN ('backup.restored', 'backup.restore_failed') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		got = append(got, action)
	}
	if strings.Join(got, " ") != strings.Join(actions, " ") {
		t.Errorf("log = %v, want %v", got, actions)
	}
	r, err := rpc{s}.GetRestoreResult(ownerContext("owner", store.RoleOwner), connect.NewRequest(&adminv1.GetRestoreResultRequest{}))
	if err != nil || r.Msg.Outcome != outcome {
		t.Errorf("the page says %q (%v), want %q", r.Msg.GetOutcome(), err, outcome)
	}
}

func TestDeadHelperRestoreIsToldOnceByWhatThePanelRunsOn(t *testing.T) {
	ctx := context.Background()
	for outcome, action := range map[string]string{"restored": "backup.restored", "failed": "backup.restore_failed"} {
		t.Run(outcome, func(t *testing.T) {
			s, request := deadHelper(t, outcome == "restored")
			for range 3 {
				s.maintainRestore(ctx)
			}
			s = s.restarted(t)
			s.maintainRestore(ctx)
			wantEnds(t, s, outcome, action)
			if s.panelOperationRunning() {
				t.Error("a restore that is over still holds backups")
			}

			// the next helper run closes the old restore and writes its end again
			end := update.PanelRestoreResult{Outcome: outcome, Source: request.Source, FileName: request.FileName, MadeByVersion: request.MadeByVersion, CompletedUnix: request.RequestedUnix}
			if err := update.WritePanelRestoreResult(s.dataDir, end); err != nil {
				t.Fatal(err)
			}
			s.maintainRestore(ctx)
			wantEnds(t, s, outcome, action)

			// a new restore of the same file is another matter, also when the clock was ahead and is right again
			request.StageDir, request.RequestedUnix = restoreStagePrefix+strings.Repeat("b", 32), request.RequestedUnix-3600
			writeLock(t, s.dataDir, request)
			s = s.restarted(t)
			end.Outcome, end.CompletedUnix = "failed", request.RequestedUnix+50
			if err := update.WritePanelRestoreResult(s.dataDir, end); err != nil {
				t.Fatal(err)
			}
			s.maintainRestore(ctx)
			wantEnds(t, s, "failed", action, "backup.restore_failed")
		})
	}
}

// The helper told "restored", the panel read it, and the helper died before it removed its lock.
func TestRestoredStaysRestoredWhenTheHelperDiesAtTheEnd(t *testing.T) {
	ctx := context.Background()
	s, request := deadHelper(t, false)
	if err := update.WritePanelRestoreResult(s.dataDir, update.PanelRestoreResult{Outcome: "restored", Source: request.Source, FileName: request.FileName,
		MadeByVersion: request.MadeByVersion, CompletedUnix: request.RequestedUnix + 50}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.maintainRestore(ctx)
	}
	s = s.restarted(t)
	s.maintainRestore(ctx)
	wantEnds(t, s, "restored", "backup.restored")
}

// oldPanelTold is what a panel of an earlier version left: the end, and no name of the attempt.
func oldPanelTold(t *testing.T, s *Service, result update.PanelRestoreResult) {
	t.Helper()
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.SetSettings(context.Background(), map[string]string{restoreResultKey: string(b)}); err != nil {
		t.Fatal(err)
	}
}

func writeResult(t *testing.T, s *Service, outcome string, request update.PanelRestoreRequest, at int64) {
	t.Helper()
	if err := update.WritePanelRestoreResult(s.dataDir, update.PanelRestoreResult{Outcome: outcome, Source: request.Source, FileName: request.FileName,
		MadeByVersion: request.MadeByVersion, CompletedUnix: at}); err != nil {
		t.Fatal(err)
	}
}

// writeRequest is the owner's restore whose helper has not taken it, seen by a panel that has started since.
func writeRequest(t *testing.T, s *Service, request update.PanelRestoreRequest) *Service {
	t.Helper()
	b, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dataDir, "panel-restore.request"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return s.restarted(t)
}

// A panel of an earlier version said "failed" while it ran on the backup; the helper's word corrects it, once.
func TestHelperCorrectsAFalseFailure(t *testing.T) {
	ctx := context.Background()
	s, request := deadHelper(t, true)
	oldPanelTold(t, s, update.PanelRestoreResult{Outcome: "failed", Source: request.Source, FileName: request.FileName,
		MadeByVersion: request.MadeByVersion, CompletedUnix: request.RequestedUnix + 900})
	s = s.restarted(t)
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed")                                                  // the old panel's own log line is not in this test
	if err := os.Remove(s.dataDir + ".mistgate-operation.lock"); err != nil { // the next helper run took it over and ended
		t.Fatal(err)
	}
	writeResult(t, s, "failed", request, request.RequestedUnix)
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed") // the same word again is no news
	for range 2 {
		writeResult(t, s, "restored", request, request.RequestedUnix)
		s.maintainRestore(ctx)
	}
	wantEnds(t, s, "restored", "backup.restored")
}

// The helper was gone before the panel started, so the first end has no name; the clock was ahead. The second is told too.
func TestAnEndWithoutANameSilencesNothing(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newTestService(t)
	request := update.PanelRestoreRequest{StageDir: restoreStagePrefix + strings.Repeat("a", 32), Source: "upload", FileName: "backup.tar.gz.age",
		MadeByVersion: "v1.2.3", RequestedUnix: time.Now().Add(-time.Hour).Unix()}
	writeResult(t, s, "failed", request, time.Now().Add(3*time.Hour).Unix())
	s.maintainRestore(ctx)
	writeResult(t, s, "failed", request, time.Now().Unix())
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed")

	writeLock(t, s.dataDir, request)
	t.Cleanup(func() { _ = os.Remove(s.dataDir + ".mistgate-operation.lock") })
	s = s.restarted(t)
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed", "backup.restore_failed")
}

// The result is of a restore nobody named, and another of the same file still waits for its helper.
func TestAResultBesideAWaitingRequestIsNotItsOwn(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newTestService(t)
	next := update.PanelRestoreRequest{StageDir: restoreStagePrefix + strings.Repeat("b", 32), Source: "upload", FileName: "backup.tar.gz.age",
		MadeByVersion: "v1.2.3", RequestedUnix: time.Now().Unix()}
	s = writeRequest(t, s, next)
	writeResult(t, s, "restored", next, next.RequestedUnix-600)
	s.maintainRestore(ctx)
	if s.pendingAttempt() != next || !s.restore.pending.Load() || !s.restore.activeStages[filepath.Join(s.dataDir, next.StageDir)] {
		t.Error("the waiting restore was closed by an earlier one's end")
	}
	s.now = func() time.Time { return time.Now().Add(time.Hour) } // its helper never comes
	s.maintainRestore(ctx)
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restored", "backup.restore_failed")
}

// The end of the waiting restore cannot be written at first. It is told later, and the dead lock's own attempt is not.
func TestAnEndThatCannotBeWrittenIsToldLater(t *testing.T) {
	ctx := context.Background()
	s, first := deadHelper(t, false)
	s.maintainRestore(ctx)
	next := first
	next.StageDir, next.FileName = restoreStagePrefix+strings.Repeat("b", 32), "next.tar.gz.age"
	s = writeRequest(t, s, next)
	if _, err := s.st.W.ExecContext(ctx, `CREATE TRIGGER full BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT, 'full'); END`); err != nil {
		t.Fatal(err)
	}
	s.maintainRestore(ctx)
	if _, err := s.st.W.ExecContext(ctx, `DROP TRIGGER full`); err != nil {
		t.Fatal(err)
	}
	s = s.restarted(t)
	s.maintainRestore(ctx)
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed")
	if told, err := s.toldRestoreResult(ctx); err != nil || told.FileName != next.FileName {
		t.Errorf("told = %+v, %v; want the end of %s", told, err, next.FileName)
	}

	s = writeRequest(t, s, next) // its removal did not reach the disk
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed")
	if s.restore.pending.Load() {
		t.Error("a told restore is waited for again")
	}
}

// Asked for while the clock was ahead, and the clock is right again: backups are not held until it catches up.
func TestARequestFromTheFutureDoesNotHoldBackups(t *testing.T) {
	s, _, _ := newTestService(t)
	at := time.Now().Add(3 * time.Hour)
	s = writeRequest(t, s, update.PanelRestoreRequest{StageDir: restoreStagePrefix + strings.Repeat("b", 32), Source: "upload",
		FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3", RequestedUnix: at.Unix()})
	if err := os.Chtimes(filepath.Join(s.dataDir, "panel-restore.request"), at, at); err != nil {
		t.Fatal(err)
	}
	if update.PanelHelperRequestPending(s.dataDir, time.Now()) {
		t.Error("the request counts as fresh")
	}
	s.maintainRestore(context.Background())
	wantEnds(t, s, "failed", "backup.restore_failed")
	if s.panelOperationRunning() {
		t.Error("backups are held")
	}
}

// The clock was three hours ahead when the first end was told. The next restore dies too: that is told as well.
func TestDeadHelperIsToldAfterTheClockWentBack(t *testing.T) {
	ctx := context.Background()
	s, request := deadHelper(t, false)
	s.now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed")

	s = s.restarted(t)
	request.StageDir = restoreStagePrefix + strings.Repeat("b", 32)
	request.RequestedUnix += 60
	writeLock(t, s.dataDir, request)
	for range 3 {
		s.maintainRestore(ctx)
	}
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed")
}

// The helper closes the first restore while the second waits for it: the second keeps its stage and stays pending.
func TestTheEndOfAnEarlierRestoreLeavesTheWaitingOne(t *testing.T) {
	ctx := context.Background()
	for _, sameFile := range []bool{true, false} {
		s, first := deadHelper(t, false)
		s.maintainRestore(ctx)
		next := first
		next.StageDir, next.RequestedUnix = restoreStagePrefix+strings.Repeat("b", 32), time.Now().Unix()
		if !sameFile {
			next.FileName = "next.tar.gz.age"
		}
		s = writeRequest(t, s, next)
		if err := update.WritePanelRestoreResult(s.dataDir, update.PanelRestoreResult{Outcome: "failed", Source: first.Source, FileName: first.FileName,
			MadeByVersion: first.MadeByVersion, CompletedUnix: first.RequestedUnix}); err != nil {
			t.Fatal(err)
		}
		if err := s.consumeRestoreResult(ctx); err != nil {
			t.Fatal(err)
		}
		if s.restore.pendingRestore != next || !s.restore.pending.Load() || !s.restore.activeStages[filepath.Join(s.dataDir, next.StageDir)] {
			t.Errorf("same file %v: the waiting restore lost its stage", sameFile)
		}
		wantEnds(t, s, "failed", "backup.restore_failed")
	}
}

var helperFiles = []string{"panel-update.request", "panel-restore.request", "panel-kept-delete.request", "panel-restore.result",
	"panel-kept-delete.result", "panel-update.new", ".panel-update-1", ".panel-update-request-1", ".panel-restore-request-1",
	".panel-restore-result-1", ".panel-kept-delete-request-1", ".panel-kept-delete-result-1", update.PanelRestoreMarkerPrefix + strings.Repeat("a", 32)}

// What the helper and the panel tell each other is about this server's running operation, and the marker the panel cannot even read.
func TestBackupSkipsTheHelperFiles(t *testing.T) {
	for _, name := range helperFiles {
		if !skipDataFile(name) {
			t.Errorf("%s is backed up", name)
		}
		if skipDataFile("credentials/" + name) {
			t.Errorf("credentials/%s is not the helper's and is not backed up", name)
		}
	}
}

// Backups of earlier versions hold the files a cut operation left. Restored, they would tell of a restore this server never made.
func TestRestoreLeavesOutTheHelperFilesOfAnOldBackup(t *testing.T) {
	s, _, _ := newTestService(t)
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	archive := addToArchive(t, identity, restoreArchiveFixture(t, s, identity.Recipient(), "v1.2.3", time.Now()), helperFiles)
	restored := filepath.Join(t.TempDir(), "restored")
	if err := RestoreEncryptedArchive(context.Background(), bytes.NewReader(archive), []age.Identity{identity}, restored); err != nil {
		t.Fatal(err)
	}
	for _, name := range helperFiles {
		if _, err := os.Lstat(filepath.Join(restored, name)); !os.IsNotExist(err) {
			t.Errorf("%s was restored: %v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(restored, databaseName)); err != nil {
		t.Error(err)
	}
}

// addToArchive makes the archive an earlier version made: with these files in it.
func addToArchive(t *testing.T, identity *age.HybridIdentity, archive []byte, names []string) []byte {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	plain, err := age.Decrypt(bytes.NewReader(archive), identity)
	must(err)
	unzipped, err := gzip.NewReader(plain)
	must(err)
	in := tar.NewReader(unzipped)
	_, err = in.Next()
	must(err)
	raw, err := io.ReadAll(in)
	must(err)
	manifest, err := decodeManifest(raw)
	must(err)
	content := []byte("{}")
	hash := sha256.Sum256(content)
	for _, name := range names {
		manifest.Files = append(manifest.Files, backupFile{Path: name, Size: int64(len(content)), SHA256: hex.EncodeToString(hash[:])})
	}
	raw, err = json.Marshal(manifest)
	must(err)
	var out bytes.Buffer
	encrypted, err := age.Encrypt(&out, identity.Recipient())
	must(err)
	zipped := gzip.NewWriter(encrypted)
	tw := tar.NewWriter(zipped)
	must(writeTarFile(tw, manifestName, raw, 0o600, time.Now()))
	for {
		header, err := in.Next()
		if err == io.EOF {
			break
		}
		must(err)
		must(tw.WriteHeader(header))
		_, err = io.Copy(tw, in)
		must(err)
	}
	for _, name := range names {
		must(writeTarFile(tw, name, content, 0o600, time.Now()))
	}
	must(tw.Close())
	must(zipped.Close())
	must(encrypted.Close())
	return out.Bytes()
}

// The next restore's helper never starts, so the first one's dead lock is still there: only the next one is told.
func TestDeadLockIsNotToldAgainAfterTheNextRestore(t *testing.T) {
	ctx := context.Background()
	s, request := deadHelper(t, false)
	s.maintainRestore(ctx)
	request.StageDir, request.FileName = restoreStagePrefix+strings.Repeat("b", 32), "next.tar.gz.age"
	b, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dataDir, "panel-restore.request"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	s = s.restarted(t)
	for range 3 {
		s.maintainRestore(ctx)
	}
	wantEnds(t, s, "failed", "backup.restore_failed", "backup.restore_failed")
}

// The clock went back, and the next restore of the same file ends in the very second the first was asked for.
func TestTheSameSecondIsNotTheSameRestore(t *testing.T) {
	ctx := context.Background()
	s, first := deadHelper(t, false)
	s.maintainRestore(ctx)
	next := first
	next.StageDir, next.RequestedUnix = restoreStagePrefix+strings.Repeat("b", 32), first.RequestedUnix-50
	writeLock(t, s.dataDir, next)
	s = s.restarted(t)
	writeResult(t, s, "restored", next, first.RequestedUnix)
	s.maintainRestore(ctx)
	wantEnds(t, s, "restored", "backup.restore_failed", "backup.restored")
	if s.restore.pending.Load() {
		t.Error("the restore that ended is waited for")
	}
}

// The next helper run drops a result nobody read, so it is told before another restore is asked for.
func TestAnUnreadEndIsToldBeforeTheNextRestore(t *testing.T) {
	s, _, _ := newTestService(t)
	s.stepUp = func(context.Context) error { return nil }
	writeResult(t, s, "failed", update.PanelRestoreRequest{Source: "upload", FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3"}, time.Now().Unix())
	_, err := (rpc{s}).ConfirmRestore(ownerContext("owner", store.RoleOwner), connect.NewRequest(&adminv1.ConfirmRestoreRequest{RestoreId: "none"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("confirm = %v", err)
	}
	if _, err := update.ReadPanelRestoreResult(s.dataDir); !os.IsNotExist(err) {
		t.Errorf("the result was not read: %v", err)
	}
	wantEnds(t, s, "failed", "backup.restore_failed")
}

// An end that could not be recorded is not lost to the next restore: that one is refused.
func TestAnEndThatCannotBeToldStopsTheNextRestore(t *testing.T) {
	s, _, _ := newTestService(t)
	s.stepUp = func(context.Context) error { return nil }
	writeResult(t, s, "failed", update.PanelRestoreRequest{Source: "upload", FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3"}, time.Now().Unix())
	if _, err := s.st.W.ExecContext(context.Background(), `ALTER TABLE audit RENAME TO audit_away`); err != nil {
		t.Fatal(err)
	}
	_, err := (rpc{s}).ConfirmRestore(ownerContext("owner", store.RoleOwner), connect.NewRequest(&adminv1.ConfirmRestoreRequest{RestoreId: "none"}))
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("confirm = %v", err)
	}
	if _, err := update.ReadPanelRestoreResult(s.dataDir); err != nil {
		t.Errorf("the untold end is gone: %v", err)
	}
}

// A request that was told stays when its removal failed. While another restore is being accepted, the pass does not touch the file:
// by then it can be the new one.
func TestAToldRequestIsNotRemovedWhileAnotherIsAccepted(t *testing.T) {
	ctx := context.Background()
	s, first := deadHelper(t, false)
	s.maintainRestore(ctx)
	if err := os.Remove(filepath.Clean(s.dataDir) + ".mistgate-operation.lock"); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.dataDir, "panel-restore.request"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock() // as ConfirmRestore does
	s.reconstructPendingRestore(ctx)
	if _, err := update.ReadPanelRestoreRequest(s.dataDir); err != nil {
		t.Errorf("the request was removed under the other restore: %v", err)
	}
	s.mu.Unlock()
	s.reconstructPendingRestore(ctx)
	if _, err := update.ReadPanelRestoreRequest(s.dataDir); !os.IsNotExist(err) {
		t.Errorf("the told request stayed: %v", err)
	}
	if s.restore.pending.Load() {
		t.Error("the told restore is waited for")
	}
}

// The helper may refuse, and the page may ask for the end, before the call that started the helper returns.
func TestAnEndThatComesWithTheStartIsThatRestores(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newTestService(t)
	s.stepUp = func(context.Context) error { return nil }
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	prepared := prepareUploadedRestore(t, s, restoreArchiveFixture(t, s, identity.Recipient(), "v1.2.3", time.Now()), "backup.tar.gz.age", []byte(identity.String()), "")
	s.restore.panelData = func(_ context.Context, req RestoreRequest, beforeStart func() error) error {
		if err := beforeStart(); err != nil {
			return err
		}
		writeResult(t, s, "failed", update.PanelRestoreRequest{Source: req.Source, FileName: req.FileName, MadeByVersion: req.MadeByVersion}, time.Now().Unix())
		return s.consumeRestoreResult(ctx)
	}
	if _, err := (rpc{s}).ConfirmRestore(ownerContext("owner", store.RoleOwner), connect.NewRequest(&adminv1.ConfirmRestoreRequest{
		RestoreId: prepared.RestoreId, TypedPanelName: prepared.Summary.PanelName})); err != nil {
		t.Fatal(err)
	}
	if s.restore.pending.Load() || s.pendingAttempt().StageDir != "" {
		t.Error("the restore that ended is waited for")
	}
	told, err := s.toldRestoreResult(ctx)
	if err != nil || len(told.Attempts) != 1 {
		t.Errorf("told = %+v, %v; want this attempt by its name", told, err)
	}
	s.maintainRestore(ctx)
	wantEnds(t, s, "failed", "backup.restore_failed")
}
