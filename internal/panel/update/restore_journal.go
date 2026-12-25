//go:build !js

package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const restoreJournalVersion = 1

var restoreJournalHook func(string) error
var restoreRenameExchange = renameExchange
var errRestoreJournalInterruption = errors.New("simulated restore helper interruption")

type panelRestoreJournal struct {
	Version      int                 `json:"version"`
	Phase        string              `json:"phase"`
	DataDir      string              `json:"data_dir"`
	StageName    string              `json:"stage_name"`
	StagePath    string              `json:"stage_path"`
	StageOutside string              `json:"stage_outside"`
	KeptPath     string              `json:"kept_path"`
	MarkerName   string              `json:"marker_name"`
	Request      PanelRestoreRequest `json:"request"`
}

func restoreJournalPath(dataDir string) string {
	return filepath.Clean(dataDir) + ".mistgate-restore-journal"
}

func writeRestoreJournal(j panelRestoreJournal) error {
	encoded, err := json.Marshal(j)
	if err != nil {
		return err
	}
	path := restoreJournalPath(j.DataDir)
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".mistgate-restore-journal-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	return syncDirectoryDurable(dir)
}

func readRestoreJournal(dataDir string) (panelRestoreJournal, error) {
	path := restoreJournalPath(dataDir)
	info, err := os.Lstat(path)
	if err != nil {
		return panelRestoreJournal{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 8<<10 {
		return panelRestoreJournal{}, errors.New("panel restore journal is not a small regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return panelRestoreJournal{}, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return panelRestoreJournal{}, errors.New("panel restore journal changed while it was read")
	}
	var j panelRestoreJournal
	decoder := json.NewDecoder(io.LimitReader(f, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&j); err != nil || !validRestoreJournal(filepath.Clean(dataDir), j) {
		return panelRestoreJournal{}, errors.New("panel restore journal is invalid")
	}
	return j, nil
}

func validRestoreJournal(dataDir string, j panelRestoreJournal) bool {
	if j.Version != restoreJournalVersion || j.DataDir != dataDir || !validPanelRestoreStageDir(j.StageName) || !validPanelRestoreRequest(j.Request) ||
		j.Request.StageDir != j.StageName || j.StagePath != filepath.Join(dataDir, j.StageName) ||
		j.StageOutside != dataDir+".restore-stage-"+j.StageName ||
		j.MarkerName != restoreMarkerName(j.StageName) ||
		!strings.HasPrefix(j.KeptPath, dataDir+".before-restore-") || len(j.KeptPath) != len(dataDir)+len(".before-restore-")+15 {
		return false
	}
	stamp := strings.TrimPrefix(j.KeptPath, dataDir+".before-restore-")
	parsed, err := time.Parse("20060102-150405", stamp)
	if err != nil || parsed.Format("20060102-150405") != stamp {
		return false
	}
	switch j.Phase {
	case "prepared", "stage-moved", "exchange-intent", "old-kept", "swapped", "kept", "health", "rolling-back", "rolled-back", "committed":
		return true
	default:
		return false
	}
}

func restoreCheckpoint(phase string) error {
	if restoreJournalHook != nil {
		if err := restoreJournalHook(phase); err != nil {
			return errors.Join(errRestoreJournalInterruption, err)
		}
	}
	return nil
}

func createRestoreStageMarker(stagePath, markerName, stageName string) error {
	file, err := os.OpenFile(filepath.Join(stagePath, markerName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(stageName); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func hasRestoreStageMarker(dir, markerName, stageName string) bool {
	data, err := os.ReadFile(filepath.Join(dir, markerName))
	return err == nil && string(data) == stageName
}

func removeRestoreStageMarker(dir, markerName string) error {
	err := os.Remove(filepath.Join(dir, markerName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		return syncDirectoryDurable(dir)
	}
	return err
}

func renameExchangeUnsupported(err error) bool { return isRenameExchangeUnsupported(err) }

// ErrRestoreNoExchange: this server cannot swap two directories in one step. Two renames would do, but a power loss between
// them leaves no data directory, and the panel does not start without one.
var ErrRestoreNoExchange = errors.New("the file system cannot exchange two directories in one step")

// ProbeRestoreExchange tells the panel, before the owner confirms, whether a restore can be done here. The panel may write only
// inside its data directory. The name is a backup work directory's: backups skip it, and remove what a crash left. Only a sure
// "no" is an error; the helper asks again beside the data directory.
func ProbeRestoreExchange(dataDir string) error {
	dir, err := os.MkdirTemp(dataDir, ".mistgate-backup-probe-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	if err := probeExchange(dataDir, dir); errors.Is(err, ErrRestoreNoExchange) {
		return err
	}
	return nil
}

func restoreProbePath(dataDir string) string { return dataDir + ".restore-probe" }

// removeRestoreProbe removes the empty directories of the helper's probe and nothing else: a name alone does not tell that
// what is there is ours.
func removeRestoreProbe(dataDir string) {
	dir := restoreProbePath(dataDir)
	if !isRealDirectory(dir) { // a link leads to directories of somebody else
		return
	}
	for _, path := range []string{filepath.Join(dir, "a"), filepath.Join(dir, "b"), dir} {
		if isRealDirectory(path) {
			_ = os.Remove(path)
		}
	}
}

// probeBesideData is the helper's: it runs before the panel stops, and any failure refuses the restore.
func probeBesideData(dataDir string) error {
	dir := restoreProbePath(dataDir)
	removeRestoreProbe(dataDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	defer removeRestoreProbe(dataDir)
	return probeExchange(dataDir, dir)
}

func probeExchange(dataDir, dir string) error {
	if isMountPoint(dataDir) { // a mounted directory cannot be renamed at all
		return ErrRestoreNoExchange
	}
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := errors.Join(os.Mkdir(a, 0o700), os.Mkdir(b, 0o700)); err != nil {
		return err
	}
	err := restoreRenameExchange(a, b)
	if err != nil && renameExchangeUnsupported(err) {
		return ErrRestoreNoExchange
	}
	return err
}

func swapRestoreDirectories(j *panelRestoreJournal) error {
	parent := filepath.Dir(j.DataDir)
	if err := writeRestoreJournal(*j); err != nil {
		return fmt.Errorf("write restore journal: %w", err)
	}
	if err := restoreCheckpoint("prepared"); err != nil {
		return err
	}
	if err := os.Rename(j.StagePath, j.StageOutside); err != nil {
		return fmt.Errorf("move staged restore beside data directory: %w", err)
	}
	if err := syncDirectoryDurable(parent); err != nil {
		return err
	}
	j.Phase = "stage-moved"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	if err := restoreCheckpoint("stage-moved"); err != nil {
		return err
	}
	j.Phase = "exchange-intent"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	if err := restoreCheckpoint("exchange-intent"); err != nil {
		return err
	}
	if err := restoreRenameExchange(j.StageOutside, j.DataDir); err == nil {
		if err := syncDirectoryDurable(parent); err != nil {
			return err
		}
		j.Phase = "swapped"
		if err := writeRestoreJournal(*j); err != nil {
			return err
		}
		if err := restoreCheckpoint("swapped"); err != nil {
			return err
		}
		if err := os.Rename(j.StageOutside, j.KeptPath); err != nil {
			return fmt.Errorf("keep previous data directory: %w", err)
		}
		if err := syncDirectoryDurable(parent); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("exchange restored data directory: %w", err)
	}
	j.Phase = "kept"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	return restoreCheckpoint("kept")
}

func commitRestoreJournal(j *panelRestoreJournal) error {
	j.Phase = "health"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	if err := restoreCheckpoint("health"); err != nil {
		return err
	}
	j.Phase = "committed"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	return restoreCheckpoint("committed")
}

// recoverPanelRestoreJournal runs before each privileged helper operation. A committed swap is finalized. An uncommitted
// one is finished when the restored data is live and the panel runs on it, or has run on it: the host may have restarted and
// the panel been in use since, so nothing is moved from under it. Otherwise the swap is undone. A request that waits for this
// same helper run is another attempt and stays.
func recoverPanelRestoreJournal(dataDir, service string, systemctl systemctlFunc) error {
	j, err := readRestoreJournal(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("panel-update-helper: recover restore journal: %w", err)
	}
	if j.Phase == "committed" {
		if _, err := os.Lstat(j.KeptPath); err != nil {
			return fmt.Errorf("panel-update-helper: committed restore lost its kept data directory: %w", err)
		}
		if err := removeRestoreStageMarker(j.DataDir, j.MarkerName); err != nil {
			return err
		}
		return removeRestoreJournal(j.DataDir)
	}
	if restoredDataIsLive(j) {
		_, inactive := systemctl("is-active", "--quiet", service)
		if inactive == nil || newerRequestWaits(j) {
			if err := finishRestoreJournal(&j); err != nil {
				return fmt.Errorf("panel-update-helper: finish interrupted restore: %w", err)
			}
			return nil
		}
	}
	if _, err := systemctl("stop", service); err != nil {
		return fmt.Errorf("panel-update-helper: stop panel for restore recovery: %w", err)
	}
	if err := rollbackRestoreJournal(&j); err != nil {
		return fmt.Errorf("panel-update-helper: undo interrupted restore: %w", err)
	}
	dataInfo, err := os.Lstat(j.DataDir)
	if err != nil || !dataInfo.IsDir() || dataInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("panel-update-helper: recovered panel data path is not a real directory")
	}
	if err := writeRecoveredRestoreResult(j, "failed", dataInfo); err != nil {
		return fmt.Errorf("panel-update-helper: record interrupted restore: %w", err)
	}
	if own, err := ReadPanelRestoreRequest(j.DataDir); err == nil && own.StageDir == j.StageName { // its removal did not reach the disk
		if err := RemovePanelRestoreRequest(j.DataDir); err != nil {
			return err
		}
	}
	if err := removeRestoreJournal(j.DataDir); err != nil {
		return err
	}
	return systemctlStartAfterRestore(service, systemctl)
}

// newerRequestWaits: the live data holds a request that is not the interrupted restore's own. Only a running panel writes one,
// so the panel has worked on this data, even if it is down at this moment.
func newerRequestWaits(j panelRestoreJournal) bool {
	if request, err := ReadPanelRestoreRequest(j.DataDir); err == nil {
		return request.StageDir != j.StageName
	}
	return regularRequestExists(requestPath(j.DataDir, panelUpdateRequestName)) || regularRequestExists(requestPath(j.DataDir, panelKeptDeleteRequestName))
}

// writeRecoveredRestoreResult dates the end of an interrupted restore by its request: nobody saw when it was cut, and the
// panel, which may have told the owner about it by now, knows by that date that this is not a later attempt.
func writeRecoveredRestoreResult(j panelRestoreJournal, outcome string, dataInfo os.FileInfo) error {
	at := j.Request.RequestedUnix
	if at <= 0 {
		at = time.Now().UTC().Unix()
	}
	return writePanelRestoreResultOwned(j.DataDir, PanelRestoreResult{Outcome: outcome, Source: j.Request.Source, FileName: j.Request.FileName,
		MadeByVersion: j.Request.MadeByVersion, CompletedUnix: at}, dataInfo)
}

// PanelRunsOnRestore reports whether the data directory is the restored tree of that stage, and its restore was never
// committed. The panel cannot read the root helper's journal; the marker's name in its own directory is enough.
func PanelRunsOnRestore(dataDir, stageDir string) bool {
	if !validPanelRestoreStageDir(stageDir) {
		return false
	}
	info, err := os.Lstat(filepath.Join(dataDir, restoreMarkerName(stageDir)))
	return err == nil && info.Mode().IsRegular()
}

func restoreMarkerName(stageDir string) string {
	return PanelRestoreMarkerPrefix + strings.TrimPrefix(stageDir, PanelRestoreStagePrefix)
}

// restoredDataIsLive says whether the data directory holds the restored tree. The marker stays in that tree until the
// restore is committed.
func restoredDataIsLive(j panelRestoreJournal) bool {
	if j.Phase == "rolled-back" || !isRealDirectory(j.DataDir) {
		return false
	}
	marked := func(dir string) bool { return hasRestoreStageMarker(dir, j.MarkerName, j.StageName) }
	if marked(j.DataDir) {
		return true
	}
	// a helper of an earlier version removed the marker before it started the panel
	return (j.Phase == "kept" || j.Phase == "health") && isRealDirectory(j.KeptPath) && !marked(j.KeptPath) && !marked(j.StageOutside)
}

// finishRestoreJournal completes an interrupted restore whose data the running panel already uses.
func finishRestoreJournal(j *panelRestoreJournal) error {
	if !isRealDirectory(j.KeptPath) && isRealDirectory(j.StageOutside) {
		if err := moveRestoreDirectory(j.StageOutside, j.KeptPath); err != nil {
			return err
		}
	}
	if j.Phase != "health" { // in "health" the result was written already, and the panel may have shown it
		dataInfo, err := os.Lstat(j.DataDir)
		if err != nil {
			return err
		}
		if err := writeRecoveredRestoreResult(*j, "restored", dataInfo); err != nil {
			return err
		}
	}
	if isRealDirectory(j.KeptPath) {
		j.Phase = "committed"
		if err := writeRestoreJournal(*j); err != nil {
			return err
		}
		if err := removeRestoreStageMarker(j.DataDir, j.MarkerName); err != nil {
			return err
		}
	}
	return removeRestoreJournal(j.DataDir)
}

func moveRestoreDirectory(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	return syncDirectoryDurable(filepath.Dir(to))
}

// setRestoreTreeAside renames a tree beside the data directory under a name nothing has yet.
func setRestoreTreeAside(j *panelRestoreJournal, from string) error {
	base := restoreFailedPath(*j)
	to := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) {
			return moveRestoreDirectory(from, to)
		} else if err != nil {
			return err
		} else if i > 100 {
			return errors.New("no unused name for the failed restore data")
		}
		to = fmt.Sprintf("%s-%d", base, i)
	}
}

// undoRestore is the rollback of a restore that failed in this same run: the restored tree was live for the seconds of the
// health check at most and is a copy of the archive, so it is not kept.
func undoRestore(j *panelRestoreJournal) error {
	if err := rollbackRestoreJournal(j); err != nil {
		return err
	}
	if aside := restoreFailedPath(*j); hasRestoreStageMarker(aside, j.MarkerName, j.StageName) {
		_ = os.RemoveAll(aside) // what cannot be deleted is only disk space: the panel is to start again either way
	}
	return nil
}

func restoreFailedPath(j panelRestoreJournal) string {
	return j.DataDir + ".restore-failed-" + strings.TrimPrefix(j.StageName, PanelRestoreStagePrefix)
}

// rollbackRestoreJournal puts the previous data back. A tree that has been in the data directory's place is never deleted:
// the panel may have run on it and written to it, so it stays beside as <data>.restore-failed-…; only the staged copy that
// was never live is removed. Every step is one rename, so an interrupted rollback is simply run again.
func rollbackRestoreJournal(j *panelRestoreJournal) error {
	if j.Phase == "rolled-back" {
		return nil
	}
	resumed := j.Phase == "rolling-back"
	if !resumed {
		j.Phase = "rolling-back"
		if err := writeRestoreJournal(*j); err != nil {
			return err
		}
		if err := restoreCheckpoint("rolling-back"); err != nil {
			return err
		}
	}
	parent := filepath.Dir(j.DataDir)
	marked := func(dir string) bool { return hasRestoreStageMarker(dir, j.MarkerName, j.StageName) }
	// the swap's last rename first: from here on the previous data, if it left its place, is at KeptPath
	if marked(j.DataDir) && !isRealDirectory(j.KeptPath) && isRealDirectory(j.StageOutside) {
		if err := moveRestoreDirectory(j.StageOutside, j.KeptPath); err != nil {
			return err
		}
	}
	var err error
	switch {
	case marked(j.KeptPath): // an interrupted rollback exchanged the two: the previous data is live already
		err = setRestoreTreeAside(j, j.KeptPath)
	case isRealDirectory(j.KeptPath) && !isRealDirectory(j.DataDir):
		err = moveRestoreDirectory(j.KeptPath, j.DataDir)
	case isRealDirectory(j.KeptPath):
		if err = restoreRenameExchange(j.KeptPath, j.DataDir); err == nil {
			if err = syncDirectoryDurable(parent); err == nil {
				err = setRestoreTreeAside(j, j.KeptPath)
			}
		} else if renameExchangeUnsupported(err) {
			if err = setRestoreTreeAside(j, j.DataDir); err == nil {
				err = moveRestoreDirectory(j.KeptPath, j.DataDir)
			}
		}
	case !isRealDirectory(j.DataDir):
		err = errors.New("neither the data directory nor the previous one is there")
	}
	if err != nil {
		return err
	}
	if marked(j.StageOutside) {
		if resumed { // a rollback cut short may have put a tree that was live there
			err = setRestoreTreeAside(j, j.StageOutside)
		} else {
			err = os.RemoveAll(j.StageOutside)
		}
		if err != nil {
			return err
		}
	}
	if err := os.RemoveAll(j.StagePath); err != nil {
		return err
	}
	if err := syncDirectoryDurable(parent); err != nil {
		return err
	}
	j.Phase = "rolled-back"
	if err := writeRestoreJournal(*j); err != nil {
		return err
	}
	return restoreCheckpoint("rolled-back")
}

func isRealDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func removeRestoreJournal(dataDir string) error {
	err := os.Remove(restoreJournalPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		if err := syncDirectoryDurable(filepath.Dir(restoreJournalPath(dataDir))); err != nil {
			return err
		}
	}
	return err
}

func syncDirectoryDurable(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return errors.Join(syncErr, closeErr)
}

func systemctlStartAfterRestore(service string, systemctl systemctlFunc) error {
	return startPanelService(service, systemctl)
}
