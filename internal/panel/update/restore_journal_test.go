//go:build !js

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The state a restore can be cut in: by the helper being killed or the host restarting. In every one of them, and whether the
// panel runs afterwards or not, nothing that was written is lost: it is live, or it stays beside the data directory.

// panelDown is a systemctl whose unit is not active until something starts it.
func panelDown() func([]string) (string, error) {
	started := false
	return func(args []string) (string, error) {
		switch {
		case args[0] == "start":
			started = true
		case args[0] == "is-active" && !started:
			return "", errors.New("inactive")
		}
		return "", nil
	}
}

func writeData(t *testing.T, dir, value string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "panel.db"), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

// allData reads the database of every directory beside and including the data directory.
func allData(t *testing.T, dataDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(dataDir), e.Name(), "panel.db")); err == nil {
			out = append(out, string(b))
		}
	}
	return out
}

func liveData(dataDir string) string {
	b, _ := os.ReadFile(filepath.Join(dataDir, "panel.db"))
	return string(b)
}

const cutRequested = 1_700_000_000

// cutRestore runs a restore of "restored" over "before" and stops it at phase. healthFails makes the restored panel unhealthy,
// which is the way to the rollback phases. noExchange is what a helper of an earlier version left on a file system without
// renameat2 exchange: it swapped the directories with two renames, and "old-kept" is between them.
func cutRestore(t *testing.T, phase string, noExchange, healthFails bool, inBackup ...string) string {
	t.Helper()
	dataDir, _ := helperEnv(t)
	writeData(t, dataDir, "before")
	writeData(t, filepath.Join(dataDir, restoreStagePrefixForTest), "restored")
	for _, name := range inBackup {
		if err := os.WriteFile(filepath.Join(dataDir, restoreStagePrefixForTest, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exchange, hook := restoreRenameExchange, restoreJournalHook
	t.Cleanup(func() { restoreRenameExchange, restoreJournalHook = exchange, hook })
	at := phase
	if phase == "old-kept" {
		at = "exchange-intent"
	}
	restoreJournalHook = func(p string) error {
		if p == at {
			return errors.New("cut here")
		}
		return nil
	}
	failed := false
	var calls [][]string
	err := applyPanelRestore(dataDir, "mistgate.service", PanelRestoreRequest{StageDir: restoreStagePrefixForTest, Source: "upload",
		FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3", RequestedUnix: cutRequested}, systemctlRecorder(&calls, func(args []string) (string, error) {
		if healthFails && len(args) == 3 && args[0] == "is-active" && !failed {
			failed = true
			return "", errors.New("the restored panel is unhealthy")
		}
		return "", nil
	}))
	if !errors.Is(err, errRestoreJournalInterruption) {
		t.Fatalf("restore was not cut at %s: %v", phase, err)
	}
	restoreJournalHook = nil
	if noExchange {
		restoreRenameExchange = unsupportedExchange
		if j, err := readRestoreJournal(dataDir); err != nil {
			t.Fatal(err)
		} else if phase == "old-kept" {
			j.Phase = phase
			if err := errors.Join(os.Rename(j.DataDir, j.KeptPath), writeRestoreJournal(j)); err != nil {
				t.Fatal(err)
			}
		} else if phase == "swapped" {
			if err := os.Rename(j.StageOutside, j.KeptPath); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dataDir
}

func unsupportedExchange(string, string) error {
	if runtime.GOOS == "linux" {
		return syscall.EINVAL
	}
	return errors.ErrUnsupported
}

// The exchange as one step of the tests' own, for the machines without renameat2.
func init() {
	if runtime.GOOS != "linux" {
		restoreRenameExchange = func(a, b string) error {
			tmp := a + ".swap"
			return errors.Join(os.Rename(a, tmp), os.Rename(b, a), os.Rename(tmp, b))
		}
	}
}

// Without an exchange the helper refuses before it stops the panel, and nothing has moved.
func TestRestoreIsRefusedWithoutExchange(t *testing.T) {
	dataDir, _ := helperEnv(t)
	writeData(t, dataDir, "before")
	writeData(t, filepath.Join(dataDir, restoreStagePrefixForTest), "restored")
	if err := os.MkdirAll(filepath.Join(restoreProbePath(dataDir), "a"), 0o700); err != nil { // of a helper that died
		t.Fatal(err)
	}
	exchange := restoreRenameExchange
	t.Cleanup(func() { restoreRenameExchange = exchange })
	restoreRenameExchange = unsupportedExchange
	var calls [][]string
	err := applyPanelRestore(dataDir, "mistgate.service", PanelRestoreRequest{StageDir: restoreStagePrefixForTest, Source: "upload",
		FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3"}, systemctlRecorder(&calls, nil))
	if !errors.Is(err, ErrRestoreNoExchange) || len(calls) != 0 || liveData(dataDir) != "before" {
		t.Errorf("restore = %v, systemctl %q, live %q; want a refusal that touches nothing", err, calls, liveData(dataDir))
	}
	if result, err := ReadPanelRestoreResult(dataDir); err != nil || result.Outcome != "failed" {
		t.Errorf("result = %+v, %v", result, err)
	}
	for _, path := range []string{restoreJournalPath(dataDir), restoreProbePath(dataDir)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is there: %v", path, err)
		}
	}
}

func TestProbeRestoreExchange(t *testing.T) {
	exchange := restoreRenameExchange
	t.Cleanup(func() { restoreRenameExchange = exchange })
	dataDir := t.TempDir()
	if err := ProbeRestoreExchange(dataDir); err != nil {
		t.Errorf("a server that can: %v", err)
	}
	restoreRenameExchange = func(string, string) error { return errors.New("something else") }
	if err := ProbeRestoreExchange(dataDir); err != nil {
		t.Errorf("not a sure no: %v", err)
	}
	restoreRenameExchange = unsupportedExchange
	if err := ProbeRestoreExchange(dataDir); !errors.Is(err, ErrRestoreNoExchange) {
		t.Errorf("a server that cannot: %v", err)
	}
	if left, err := os.ReadDir(dataDir); err != nil || len(left) != 0 {
		t.Errorf("the probe left %v, %v", left, err)
	}
}

func TestProbeLeavesWhatIsNotItsOwn(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	file := filepath.Join(restoreProbePath(dataDir), "a", "photo")
	if err := errors.Join(os.Mkdir(dataDir, 0o700), os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := probeBesideData(dataDir); err == nil {
		t.Error("the probe used a directory that is not its own")
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("a file of the owner beside the data directory: %v", err)
	}
}

func recoverRestore(t *testing.T, dataDir string, panelRuns bool) {
	t.Helper()
	// a fresh one each run: recovery finds the unit as the host left it
	hook := func() func([]string) (string, error) {
		if panelRuns {
			return nil
		}
		return panelDown()
	}
	var calls [][]string
	if err := recoverPanelRestoreJournal(dataDir, "mistgate.service", systemctlRecorder(&calls, hook())); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, err := os.Lstat(restoreJournalPath(dataDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the journal stayed: %v", err)
	}
	// a second run has nothing to do and moves nothing
	before := allData(t, dataDir)
	if err := recoverPanelRestoreJournal(dataDir, "mistgate.service", systemctlRecorder(&calls, hook())); err != nil {
		t.Fatalf("second recover: %v", err)
	}
	if after := allData(t, dataDir); !slices.Equal(before, after) {
		t.Fatalf("a second recovery changed the data: %q -> %q", before, after)
	}
}

func wantKept(t *testing.T, dataDir string, values ...string) {
	t.Helper()
	got := allData(t, dataDir)
	for _, v := range values {
		if !slices.Contains(got, v) {
			t.Errorf("%q is nowhere; on disk: %q", v, got)
		}
	}
}

func TestRestoreRecoveryOfEveryPhase(t *testing.T) {
	const (
		never = iota // the restored data never reached the data directory
		live         // it is there: finished when the panel runs on it, undone otherwise
		done         // committed
		back         // already rolled back
	)
	for _, c := range []struct {
		phase       string
		noExchange  bool
		healthFails bool
		state       int
	}{
		{"prepared", false, false, never},
		{"stage-moved", false, false, never},
		{"exchange-intent", false, false, never},
		{"swapped", false, false, live},
		{"kept", false, false, live},
		{"health", false, false, live},
		{"committed", false, false, done},
		{"rolling-back", false, true, live},
		{"rolled-back", false, true, back},
		{"prepared", true, false, never},
		{"stage-moved", true, false, never},
		{"exchange-intent", true, false, never},
		{"old-kept", true, false, never},
		{"swapped", true, false, live},
		{"kept", true, false, live},
		{"health", true, false, live},
		{"committed", true, false, done},
		{"rolling-back", true, true, live},
		{"rolled-back", true, true, back},
	} {
		for _, panelRuns := range []bool{true, false} {
			name := c.phase
			if c.noExchange {
				name += " without exchange"
			}
			if panelRuns {
				name += ", panel runs"
			}
			t.Run(name, func(t *testing.T) {
				dataDir := cutRestore(t, c.phase, c.noExchange, c.healthFails)
				// the host starts the panel again and it is used for a while, on whatever the data directory holds; with no
				// data directory at all it starts an empty one
				was := liveData(dataDir)
				if was == "" {
					was = "empty"
				}
				later := was + ", a week later"
				writeData(t, dataDir, later)
				recoverRestore(t, dataDir, panelRuns)

				restored := c.state == done || c.state == live && panelRuns
				got := liveData(dataDir)
				switch {
				case restored && got != later:
					t.Errorf("live = %q, want %q", got, later)
				case !restored && (c.state == never || c.state == back) && c.phase != "old-kept" && got != later:
					t.Errorf("live = %q, want the previous data as it was used, %q", got, later)
				case !restored && !strings.HasPrefix(got, "before"):
					t.Errorf("live = %q, want the previous data", got)
				}
				wantKept(t, dataDir, later)
				if c.state != never {
					wantKept(t, dataDir, map[bool]string{true: "before", false: later}[c.state != back])
				}
				if _, err := os.Lstat(filepath.Join(dataDir, ".mistgate-restore-marker-"+strings.TrimPrefix(restoreStagePrefixForTest, PanelRestoreStagePrefix))); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the marker stayed in the data directory: %v", err)
				}
				if c.state != done {
					want := "failed"
					if restored {
						want = "restored"
					}
					if result, err := ReadPanelRestoreResult(dataDir); c.phase != "health" && (err != nil || result.Outcome != want) {
						t.Errorf("result = %+v (%v), want %s", result, err, want)
					} else if c.phase != "health" && result.CompletedUnix != cutRequested {
						t.Errorf("result dated %d, want the time of the request: the panel knows the attempt by it", result.CompletedUnix)
					}
				}
			})
		}
	}
}

// A rollback cut between its two moves is run again and does not put the restored data back.
func TestRestoreRollbackCutBetweenItsMoves(t *testing.T) {
	for _, panelRuns := range []bool{true, false} {
		t.Run("after the exchange", func(t *testing.T) {
			dataDir := cutRestore(t, "rolling-back", false, true)
			j, err := readRestoreJournal(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := restoreRenameExchange(j.KeptPath, j.DataDir); err != nil {
				t.Fatal(err)
			}
			recoverRestore(t, dataDir, panelRuns)
			if got := liveData(dataDir); got != "before" {
				t.Errorf("live = %q, want the previous data", got)
			}
			wantKept(t, dataDir, "before", "restored")
		})
		t.Run("between the two renames", func(t *testing.T) {
			dataDir := cutRestore(t, "rolling-back", true, true)
			j, err := readRestoreJournal(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if err := setRestoreTreeAside(&j, j.DataDir); err != nil {
				t.Fatal(err)
			}
			writeData(t, dataDir, "empty, used") // the panel started with no data directory
			recoverRestore(t, dataDir, panelRuns)
			if got := liveData(dataDir); got != "before" {
				t.Errorf("live = %q, want the previous data", got)
			}
			wantKept(t, dataDir, "before", "restored", "empty, used")
		})
	}
}

// A journal left by an earlier version has no marker: it removed it before it started the panel.
func TestRestoreRecoveryOfAJournalWithoutMarker(t *testing.T) {
	for _, phase := range []string{"kept", "health", "rolling-back"} {
		for _, panelRuns := range []bool{true, false} {
			t.Run(phase, func(t *testing.T) {
				dataDir := cutRestore(t, "kept", false, false)
				j, err := readRestoreJournal(dataDir)
				if err != nil {
					t.Fatal(err)
				}
				if err := removeRestoreStageMarker(dataDir, j.MarkerName); err != nil {
					t.Fatal(err)
				}
				j.Phase = phase
				if err := writeRestoreJournal(j); err != nil {
					t.Fatal(err)
				}
				writeData(t, dataDir, "restored, a week later")
				recoverRestore(t, dataDir, panelRuns)
				if phase != "rolling-back" && panelRuns && liveData(dataDir) != "restored, a week later" {
					t.Errorf("live = %q, want the restored data as it was used", liveData(dataDir))
				}
				wantKept(t, dataDir, "before", "restored, a week later")
			})
		}
	}
}

// The restored panel does not get healthy: the previous data is back, and the copy of the archive does not stay on the disk.
func TestRestoreThatFailsLeavesNoCopy(t *testing.T) {
	dataDir, _ := helperEnv(t)
	writeData(t, dataDir, "before")
	writeData(t, filepath.Join(dataDir, restoreStagePrefixForTest), "restored")
	failed := false
	var calls [][]string
	err := applyPanelRestore(dataDir, "mistgate.service", PanelRestoreRequest{StageDir: restoreStagePrefixForTest, Source: "upload",
		FileName: "backup.tar.gz.age", MadeByVersion: "v1.2.3"}, systemctlRecorder(&calls, func(args []string) (string, error) {
		if len(args) == 3 && args[0] == "is-active" && !failed {
			failed = true
			return "", errors.New("unhealthy")
		}
		return "", nil
	}))
	if err == nil || liveData(dataDir) != "before" {
		t.Fatalf("restore of an unhealthy panel: %v, live %q", err, liveData(dataDir))
	}
	if got := allData(t, dataDir); !slices.Equal(got, []string{"before"}) {
		t.Errorf("on disk: %q, want the previous data alone", got)
	}
}

// The owner asks for another restore, or an update, after one was cut: the helper closes the old one, and the new request is
// there for it to go on with. With the restored data live the request itself shows that the panel worked on it.
func TestRestoreRecoveryKeepsTheNextRequest(t *testing.T) {
	next := PanelRestoreRequest{StageDir: PanelRestoreStagePrefix + strings.Repeat("b", 32), Source: "upload", FileName: "next.tar.gz.age", RequestedUnix: 1_800_000_000}
	for _, phase := range []string{"prepared", "stage-moved", "exchange-intent", "swapped", "kept", "health", "rolling-back", "rolled-back"} {
		for _, panelRuns := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, panel runs %v", phase, panelRuns), func(t *testing.T) {
				dataDir := cutRestore(t, phase, false, strings.HasPrefix(phase, "roll"))
				was := liveData(dataDir)
				if err := writePanelRestoreRequest(dataDir, next); err != nil {
					t.Fatal(err)
				}
				writeData(t, filepath.Join(dataDir, next.StageDir), "next")
				recoverRestore(t, dataDir, panelRuns)
				if got, err := takePanelRestoreRequest(dataDir); err != nil || got != next {
					t.Errorf("the next request = %+v, %v", got, err)
				}
				if got := liveData(filepath.Join(dataDir, next.StageDir)); got != "next" {
					t.Errorf("the next stage holds %q", got)
				}
				if got := liveData(dataDir); got != was {
					t.Errorf("live = %q, want %q", got, was)
				}
				wantKept(t, dataDir, "before")
			})
		}
	}
}

// The removal of the interrupted restore's own request may not have reached the disk: it is not run a second time.
func TestRestoreRecoveryDropsItsOwnRequest(t *testing.T) {
	dataDir := cutRestore(t, "prepared", false, false)
	j, err := readRestoreJournal(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePanelRestoreRequest(dataDir, j.Request); err != nil {
		t.Fatal(err)
	}
	recoverRestore(t, dataDir, false)
	if regularRequestExists(filepath.Join(dataDir, panelRestoreRequestName)) {
		t.Error("the request of the interrupted restore stayed")
	}
}

// An update or a deletion waits in the restored data: the panel worked there, so the restore stands even with the panel down.
func TestRestoreRecoveryStandsWhenThePanelAskedForMore(t *testing.T) {
	for _, name := range []string{panelUpdateRequestName, panelKeptDeleteRequestName} {
		t.Run(name, func(t *testing.T) {
			dataDir := cutRestore(t, "swapped", false, false)
			if err := os.WriteFile(filepath.Join(dataDir, name), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			recoverRestore(t, dataDir, false)
			if got := liveData(dataDir); got != "restored" {
				t.Errorf("live = %q, want the restored data", got)
			}
			if !regularRequestExists(filepath.Join(dataDir, name)) {
				t.Error("the request is gone")
			}
			wantKept(t, dataDir, "before")
		})
	}
}

// Once the request is taken, a result in the data directory is this restore's.
func TestTakingARestoreRequestDropsAnEarlierResult(t *testing.T) {
	dataDir := t.TempDir()
	if err := WritePanelRestoreResult(dataDir, PanelRestoreResult{Outcome: "restored", Source: "upload", FileName: "backup.tar.gz.age", CompletedUnix: cutRequested}); err != nil {
		t.Fatal(err)
	}
	if err := writePanelRestoreRequest(dataDir, PanelRestoreRequest{StageDir: restoreStagePrefixForTest, Source: "upload", FileName: "backup.tar.gz.age", RequestedUnix: cutRequested + 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := takePanelRestoreRequest(dataDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPanelRestoreResult(dataDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the earlier result stayed: %v", err)
	}
}

// A backup made by an earlier version can hold a request. The panel never ran on the restored data, so the cut restore is undone.
func TestARequestFromTheBackupDoesNotFinishTheRestore(t *testing.T) {
	names := append([]string{PanelRestoreMarkerPrefix + strings.Repeat("c", 32), ".panel-restore-result-123"}, panelHelperFiles...)
	for _, name := range names {
		for _, phase := range []string{"swapped", "kept"} { // at "health" the helper has written a result of its own
			t.Run(name+", "+phase, func(t *testing.T) {
				dataDir := cutRestore(t, phase, false, false, name)
				if _, err := os.Lstat(filepath.Join(dataDir, name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s of the backup is in the live data: %v", name, err)
				}
				recoverRestore(t, dataDir, false)
				if got := liveData(dataDir); got != "before" {
					t.Errorf("live = %q, want the previous data", got)
				}
			})
		}
	}
}

// Every file this package writes in the data directory under a temporary name is known as the helper's.
func TestTemporaryNamesAreKnownAsTheHelpers(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, source := range sources {
		text, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`"(\.panel-[a-z-]+)\*"`).FindAllSubmatch(text, -1) {
			found++
			if name := string(m[1]) + "123"; !IsPanelHelperFile(name) {
				t.Errorf("%s: %s would be backed up", source, name)
			}
		}
	}
	if found < 6 {
		t.Errorf("only %d temporary names found", found)
	}
}
