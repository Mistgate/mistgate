//go:build !js

package backup

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// countAttempts makes every run end at the storage and counts them.
func countAttempts(s *Service) *int {
	calls := 0
	s.r2Factory = func(context.Context, store.PanelBackupSettings) (s3API, error) {
		calls++
		return nil, errBackupStorageFailed
	}
	return &calls
}

func TestScheduleRunsAfterAClockThatWasAhead(t *testing.T) {
	s, _, _ := newTestService(t)
	calls := countAttempts(s)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if err := s.st.RecordPanelBackupRun(ctx, now.AddDate(1, 0, 0), true, ""); err != nil {
		t.Fatal(err)
	}
	s.runDue(ctx)
	if *calls != 1 {
		t.Fatalf("a success a year ahead: %d attempts", *calls)
	}
	// the same for the wait after that failure, when the clock goes back once more
	now = now.AddDate(-1, 0, 0)
	s.runDue(ctx)
	if *calls != 2 {
		t.Fatalf("a retry time a year ahead: %d attempts", *calls)
	}
	s.runDue(ctx)
	if *calls != 2 {
		t.Fatalf("the wait after a failure is gone: %d attempts", *calls)
	}
}

func TestScheduleRunsPastAHalfWrittenLock(t *testing.T) {
	s, _, _ := newTestService(t)
	calls := countAttempts(s)
	lock := s.dataDir + ".mistgate-operation.lock"
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lock)
	s.runDue(context.Background())
	if *calls != 0 {
		t.Fatal("a lock that was just made is an operation that is starting")
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	s.runDue(context.Background())
	if *calls != 1 {
		t.Fatalf("an hour-old empty lock: %d attempts", *calls)
	}
}

// The owner sees one code; the log keeps the cause.
func TestArchiveFailureLogsTheCause(t *testing.T) {
	s, _, _ := newTestService(t)
	s.r2Factory = func(context.Context, store.PanelBackupSettings) (s3API, error) { return &fakeS3{}, nil }
	var logged bytes.Buffer
	s.log = slog.New(slog.NewTextHandler(&logged, nil))
	if err := os.WriteFile(filepath.Join(s.dataDir, manifestName), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.createBackup(context.Background()); errorCode(err) != "backup_create_failed" {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(logged.String(), "reserved archive path") {
		t.Fatalf("the cause is not in the log: %s", logged.String())
	}
}

// A scheduled run that is refused for its settings is recorded, so the alert about backups sees it.
func TestRefusedSettingsAreRecorded(t *testing.T) {
	s, _, _ := newTestService(t)
	ctx := context.Background()
	if _, err := s.st.W.ExecContext(ctx, `UPDATE panel_backup_settings SET bucket = ''`); err != nil {
		t.Fatal(err)
	}
	s.runDue(ctx)
	v, err := s.st.PanelBackupSettings(ctx)
	if err != nil || v.LastErrorCode != "backup_not_configured" {
		t.Fatalf("last error %q, %v", v.LastErrorCode, err)
	}
}

// The traffic of a big panel is more than the 2 GiB the limit used to be, and what was made must restore.
func TestBackupLimits(t *testing.T) {
	if maxBackupBytes < 16<<30 || maxEncryptedBytes < maxBackupBytes || maxPlaintextBytes < maxBackupBytes {
		t.Fatalf("limits: data %d, encrypted %d, plaintext %d", maxBackupBytes, maxEncryptedBytes, maxPlaintextBytes)
	}
}

// A backup that would fill the disk the panel's database is on is not begun, and the reason is in the log.
func TestBackupLeavesTheDiskRoomForThePanel(t *testing.T) {
	s, api, _ := newTestService(t)
	logs := &strings.Builder{}
	s.log = slog.New(slog.NewTextHandler(logs, nil))
	free := freeDiskBytes
	t.Cleanup(func() { freeDiskBytes = free })
	info, err := os.Stat(filepath.Join(s.dataDir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	need := info.Size() + info.Size()/2 + spareDiskBytes
	freeDiskBytes = func(string) (int64, bool) { return need - 1, true }
	if _, _, err := s.run(context.Background()); err == nil || api.putCalls != 0 {
		t.Fatalf("a backup without room for it: %v, %d uploaded", err, api.putCalls)
	}
	if !strings.Contains(logs.String(), "MiB are free") {
		t.Errorf("the log does not say why: %s", logs)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dataDir, stagePrefix+"*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}
	if err := s.checkFreeSpace(false); err != nil { // a download is streamed: only its snapshot is on the disk
		t.Errorf("a download with room for the snapshot: %v", err)
	}
	for _, room := range []func(string) (int64, bool){
		func(string) (int64, bool) { return need + 1<<20, true },
		func(string) (int64, bool) { return 0, false }, // not known: tried as before
	} {
		freeDiskBytes = room
		if _, _, err := s.run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}
