//go:build !js

package backup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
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
	lock, err := json.Marshal(update.PanelOperationState{ID: strings.Repeat("1", 32), Kind: "restore", StartedUnix: asked.Unix(),
		HeartbeatUnix: asked.Unix(), RestoreRequest: &request})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.dataDir+".mistgate-operation.lock", lock, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(s.dataDir + ".mistgate-operation.lock") })
	if onBackup {
		if err := os.WriteFile(filepath.Join(s.dataDir, ".mistgate-restore-marker-"+id), []byte(request.StageDir), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s.restarted(t), request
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

			// a new restore of the same file is another matter
			end.Outcome, end.CompletedUnix = "failed", time.Now().Unix()+1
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

// A panel of an earlier version said "failed" while it ran on the backup; the helper's word corrects it.
func TestHelperCorrectsAFalseFailure(t *testing.T) {
	ctx := context.Background()
	s, request := deadHelper(t, false)
	s.maintainRestore(ctx)
	if err := update.WritePanelRestoreResult(s.dataDir, update.PanelRestoreResult{Outcome: "restored", Source: request.Source, FileName: request.FileName,
		MadeByVersion: request.MadeByVersion, CompletedUnix: request.RequestedUnix}); err != nil {
		t.Fatal(err)
	}
	s.maintainRestore(ctx)
	s.maintainRestore(ctx)
	wantEnds(t, s, "restored", "backup.restore_failed", "backup.restored")
}
