//go:build !js

package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The update of the panel's own binary can be cut at any moment: power, a kill, a full memory. The journal beside the data
// directory says that one is under way. A unit that runs before the panel at boot settles it with the previous binary, the one
// that is known to run here: the new panel stays if it has proved itself, otherwise the previous binary and data come back.
//
// Every file has one fixed name, so whatever a cut leaves is found again and nothing of it outlives the recovery:
//
//	<binary>.prev                             the previous binary, the same file until <binary> is replaced
//	<dir of binary>/.mistgate-update-new      the checked new binary (-link: a name on its way to <binary> or .prev)
//	<data>.panel-update-backup.tar.gz         the data of the stopped panel (".new" while it is written)
//	<data>.panel-update-restore, -failed      the two directories of a rollback

const (
	panelUpdateJournalVersion = 1
	panelUpdateRecoverUnit    = "mistgate-panel-update-recover.service"
)

// Test seams: the end of every durable step, and the boot this process runs in.
var (
	panelUpdateStep = func(string) {}
	currentBootID   = func() string {
		id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
		return strings.TrimSpace(string(id))
	}
)

type panelUpdateJournal struct {
	Version int    `json:"version"`
	DataDir string `json:"data_dir"`
	Service string `json:"service"`
	Target  string `json:"target"`
	OldSHA  string `json:"old_sha256"`
	NewSHA  string `json:"new_sha256"`
	// BackedUp: the backup is of this update. Until then its name holds the copy of an earlier one, and nothing is undone.
	BackedUp bool   `json:"backed_up,omitempty"`
	BootID   string `json:"boot_id"`
}

func panelUpdateJournalPath(dataDir string) string {
	return filepath.Clean(dataDir) + ".mistgate-update-journal"
}
func panelUpdateBackupPath(dataDir string) string { return dataDir + ".panel-update-backup.tar.gz" }
func panelUpdateLink(target string) string {
	return filepath.Join(filepath.Dir(target), ".mistgate-update-link")
}
func panelUpdateNewBinary(target string) string {
	return filepath.Join(filepath.Dir(target), ".mistgate-update-new")
}

func writePanelUpdateJournal(j panelUpdateJournal) error {
	encoded, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeFileDurable(panelUpdateJournalPath(j.DataDir), encoded, 0o600)
}

// writeFileDurable replaces a file in one step; it is on the disk when the call returns.
func writeFileDurable(path string, content []byte, mode os.FileMode) error {
	tmp := path + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(content)
	if err := errors.Join(writeErr, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDirectoryDurable(filepath.Dir(path))
}

func readPanelUpdateJournal(dataDir string) (panelUpdateJournal, error) {
	path := panelUpdateJournalPath(dataDir)
	info, err := os.Lstat(path)
	if err != nil {
		return panelUpdateJournal{}, err
	}
	invalid := errors.New("panel update journal is invalid")
	if !info.Mode().IsRegular() || info.Size() > 8<<10 {
		return panelUpdateJournal{}, invalid
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return panelUpdateJournal{}, err
	}
	var j panelUpdateJournal
	if json.Unmarshal(data, &j) != nil || j.Version != panelUpdateJournalVersion || j.DataDir != filepath.Clean(dataDir) ||
		!unitPattern.MatchString(j.Service) || !filepath.IsAbs(j.Target) || !digestPattern.MatchString(j.OldSHA) || !digestPattern.MatchString(j.NewSHA) {
		return panelUpdateJournal{}, invalid
	}
	return j, nil
}

// closePanelUpdateJournal is the end of an update, whichever way it went. What a cut left behind goes first: some of it is a
// copy of the data with its key. A leftover that cannot be deleted does not stop the panel or the next update.
func closePanelUpdateJournal(j panelUpdateJournal) error {
	left := []string{panelUpdateNewBinary(j.Target), panelUpdateLink(j.Target), panelUpdateBackupPath(j.DataDir) + ".new", j.DataDir + ".panel-update-restore",
		filepath.Join(j.DataDir, "panel-update.new")}
	if isRealDirectory(j.DataDir) {
		left = append(left, j.DataDir+".panel-update-failed")
	}
	for _, path := range left {
		if err := os.RemoveAll(path); err != nil {
			fmt.Fprintf(os.Stderr, "panel update: %s could not be removed: %v\n", path, err)
		}
	}
	syncDirectory(j.DataDir)
	syncDirectory(filepath.Dir(j.Target))
	if err := os.Remove(panelUpdateJournalPath(j.DataDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDirectoryDurable(filepath.Dir(j.DataDir))
}

// placeBinary puts the file src at dst in one step, src stays. dst is never missing, whatever the moment of a cut.
func placeBinary(src, dst string) error {
	tmp := panelUpdateLink(dst)
	_ = os.Remove(tmp)
	defer os.Remove(tmp) // a rename onto another name of the same file does nothing and leaves it
	if err := os.Link(src, tmp); err != nil {
		if err := copyBinary(src, tmp); err != nil { // a file system without hard links
			return err
		}
	}
	panelUpdateStep("binary linked")
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return syncDirectoryDurable(filepath.Dir(dst))
}

func copyBinary(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Chmod(info.Mode().Perm()), out.Sync(), out.Close())
}

// rollbackPanelUpdate brings back the data and then the binary; the panel is stopped. Each step can be repeated from the start,
// and the new binary stays in place until the data is back: the previous one never meets a database it does not know.
func rollbackPanelUpdate(j panelUpdateJournal) error {
	previous := j.Target + ".prev"
	if err := verifyFileSHA256(previous, j.OldSHA); err != nil {
		return fmt.Errorf("previous binary: %w", err)
	}
	if err := restoreDataDirectory(j.DataDir, panelUpdateBackupPath(j.DataDir)); err != nil {
		return fmt.Errorf("previous data: %w", err)
	}
	panelUpdateStep("data restored")
	_ = placeBinary(j.Target, j.Target+".failed") // for whoever wants to look at it
	if err := placeBinary(previous, j.Target); err != nil {
		return fmt.Errorf("put the previous binary back: %w", err)
	}
	panelUpdateStep("binary restored")
	if err := closePanelUpdateJournal(j); err != nil { // the next look at it finds the previous binary and keeps it
		fmt.Fprintf(os.Stderr, "panel update rolled back; its journal could not be removed: %v\n", err)
	}
	return nil
}

// settlePanelUpdate ends an update whose helper died. asked: a panel has asked for this helper run, so the one that is
// installed works and has been in use since, and nothing is moved from under it.
func settlePanelUpdate(dataDir, service string, asked bool, systemctl systemctlFunc) error {
	j, err := readPanelUpdateJournal(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("panel-update-helper: %w", err)
	}
	// The panel may be down since the helper died. Not waited for: its start is ordered after the recovery unit.
	start := func() error {
		_, err := systemctl("start", "--no-block", service)
		return err
	}
	// A panel that asks has been in use: its data stays, whatever lies at the binary's place now.
	if asked {
		return closePanelUpdateJournal(j)
	}
	sum, err := fileSHA256(j.Target) // through a link too, if the owner has put one
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return fmt.Errorf("panel-update-helper: installed binary: %w", err)
	}
	if missing && !j.BackedUp { // the new one never ran, and the data is as it was
		previous := j.Target + ".prev"
		err := verifyFileSHA256(previous, j.OldSHA)
		if err == nil {
			err = placeBinary(previous, j.Target)
		}
		if err != nil {
			return fmt.Errorf("panel-update-helper: put the previous binary back: %w", err)
		}
	}
	// So has one that ran for a minute.
	if regularRequestExists(filepath.Join(j.DataDir, panelUpdateAliveName)) {
		return errors.Join(closePanelUpdateJournal(j), start())
	}
	// Kept: another binary (the new one never got there, is gone again, or the owner has put one), the new one put there by
	// hand, or one that proves itself now. The panel is not started for that: its start would wait for this unit.
	if !j.BackedUp || !missing && (sum != j.NewSHA || watchPanelService(service, systemctl) == nil) {
		return errors.Join(closePanelUpdateJournal(j), start())
	}
	// At boot the panel waits for this unit. A panel that systemd keeps restarting has to stop first.
	if state, err := systemctl("show", "--property=ActiveState", "--value", service); err != nil || state != "inactive" && state != "failed" {
		if _, err := systemctl("stop", service); err != nil {
			return fmt.Errorf("panel-update-helper: stop panel to undo an interrupted update: %w", err)
		}
	}
	if err := rollbackPanelUpdate(j); err != nil {
		return fmt.Errorf("panel-update-helper: undo an interrupted update: %w", err)
	}
	return start()
}

// recoverPanelUpdate is what the recovery unit runs, before the panel at every boot that finds a journal.
func recoverPanelUpdate(dataDir, service string, systemctl systemctlFunc) error {
	j, err := readPanelUpdateJournal(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("panel-update-helper: %w", err)
	}
	if boot := currentBootID(); boot != "" && boot != j.BootID { // the helper that held the lock died with that boot
		if err := os.Remove(panelOperationLockPath(dataDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	lock, err := acquirePanelOperationLock(dataDir, "update", nil, time.Now())
	if err != nil {
		return fmt.Errorf("panel-update-helper: %w", err)
	}
	defer lock.release()
	return settlePanelUpdate(dataDir, service, false, systemctl)
}

var plainUnitPath = regexp.MustCompile(`^/[A-Za-z0-9_./+@:,-]+$`)

// installPanelUpdateRecovery makes sure that the recovery runs before the panel at the next boot. The unit file lies beside the
// binary, where the sandboxed helper can write, and systemd links it. It stays: without a journal its condition is false.
func installPanelUpdateRecovery(j panelUpdateJournal, systemctl systemctlFunc) error {
	journal := panelUpdateJournalPath(j.DataDir)
	for _, path := range []string{filepath.ToSlash(j.Target), filepath.ToSlash(j.DataDir)} {
		if !plainUnitPath.MatchString(path) {
			return fmt.Errorf("%q cannot be written into a unit file", path)
		}
	}
	unit := fmt.Sprintf(`# Written by the Mistgate panel update. Does nothing unless an update was cut short.
[Unit]
Description=Finish or undo a Mistgate panel update that was cut short
Before=%[1]s
RequiresMountsFor=%[2]s %[3]s
ConditionPathExists=%[4]s

[Service]
Type=oneshot
ExecStart=%[2]s.prev panel-update-helper --recover --data-dir %[3]s --service %[1]s
TimeoutStartSec=30min
UMask=0077

[Install]
WantedBy=multi-user.target
`, j.Service, j.Target, j.DataDir, journal)
	path := filepath.Join(filepath.Dir(j.Target), panelUpdateRecoverUnit)
	if err := writeFileDurable(path, []byte(unit), 0o644); err != nil {
		return err
	}
	if _, err := systemctl("enable", path); err != nil {
		return err
	}
	// systemd does not wait for the disk to have its links, and the journal must not be there without them
	syncDirectory("/etc/systemd/system")
	syncDirectory("/etc/systemd/system/multi-user.target.wants")
	return nil
}

// markPanelAlive tells a later recovery that this panel has proved itself: its update is finished then, not undone.
func markPanelAlive(dataDir string) error {
	path := filepath.Join(dataDir, panelUpdateAliveName)
	if regularRequestExists(path) {
		return nil
	}
	return writeFileDurable(path, nil, 0o600)
}
