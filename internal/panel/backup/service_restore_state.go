//go:build !js

package backup

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mistgate/mistgate/internal/panel/update"
)

type restoreState struct {
	mu             sync.Mutex
	consume        sync.Mutex // one reader of the helper's result at a time
	panelData      func(context.Context, RestoreRequest, func() error) error
	check          func() error
	deleteKeptData func(context.Context, string) error
	helperRunning  func() bool
	pendingRestore update.PanelRestoreRequest
	pending        atomic.Bool
	uploads        map[string]uploadRecord
	restores       map[string]restoreRecord
	activeStages   map[string]bool
	archiveWork    bool
}

func newRestoreState(cfg Config) restoreState {
	return restoreState{
		panelData: cfg.RestorePanelData, check: cfg.CheckRestore, deleteKeptData: cfg.DeleteKeptData, helperRunning: cfg.RestoreHelperRunning,
		uploads: map[string]uploadRecord{}, restores: map[string]restoreRecord{}, activeStages: map[string]bool{},
	}
}

func (s *Service) panelOperationRunning() bool {
	return s.restore.pending.Load() || update.PanelOperationRunning(s.dataDir, s.now()) || update.PanelHelperRequestPending(s.dataDir, s.now())
}

func (s *Service) protectRestoreStage(name string) bool {
	return strings.HasPrefix(name, restoreStagePrefix) || strings.HasPrefix(name, uploadStagePrefix)
}

func (s *Service) initializeRestore() {
	s.reconstructPendingRestore(context.Background())
	s.cleanupExpiredStages(s.now())
}

func (s *Service) reconcileRestore(ctx context.Context) {
	_ = s.consumeRestoreResult(ctx) // the next pass tries again
	s.reconcilePendingRestore(ctx)
}

func (s *Service) maintainRestore(ctx context.Context) {
	s.cleanupExpiredStages(s.now())
	s.reconcileRestore(ctx)
}

// reconstructPendingRestore finds a restore that a panel before this one asked for. A dead helper's lock stays until the next
// helper runs, so a restore whose end was told already is not taken from it again. ConfirmRestore holds the same lock from before
// it writes a request until the attempt has its name: a request read here is still the same one when it is removed.
func (s *Service) reconstructPendingRestore(ctx context.Context) {
	if !s.mu.TryLock() {
		return // the next pass looks again
	}
	defer s.mu.Unlock()
	if s.pendingAttempt().StageDir != "" {
		return // accepted since the caller looked
	}
	request, requestErr := update.ReadPanelRestoreRequest(s.dataDir)
	state, active, exists, stateErr := update.ReadPanelOperationState(s.dataDir, s.now())
	found := func() {
		s.restore.mu.Lock()
		s.restore.pendingRestore = request
		s.restore.activeStages[filepath.Join(s.dataDir, request.StageDir)] = true
		s.restore.pending.Store(true)
		s.restore.mu.Unlock()
	}
	if requestErr == nil {
		if told, err := s.toldRestoreResult(ctx); err != nil {
			return
		} else if told.Attempts != nil && told.covers(request) { // its removal failed, or did not reach the disk
			_ = update.RemovePanelRestoreRequest(s.dataDir)
		} else {
			found()
			return
		}
	}
	if stateErr == nil && exists && state.Kind == "restore" && state.RestoreRequest != nil {
		request = *state.RestoreRequest
		if request.RequestedUnix == 0 {
			request.RequestedUnix = state.StartedUnix
		}
		if told, err := s.toldRestoreResult(ctx); err != nil || told.covers(request) {
			return
		}
		found()
		return
	}
	if active && stateErr == nil && state.Kind == "restore" {
		s.restore.pending.Store(true)
	}
}
