//go:build !js

package update

import (
	"context"
	"debug/elf"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What restore_order_test.go needs of this package. That test is outside it: it plays the panel's backup service too, which
// imports this one.

// OrderRelease is the signed release the panel of the order check may update to.
type OrderRelease struct {
	Version, Digest string
	Client          *http.Client
}

func NewOrderRelease(t *testing.T) OrderRelease {
	f := newPanelFixture()
	f.binary, f.expires = minimalELF(elf.EM_X86_64), 5_000_000_000
	client, _ := f.client(t)
	return OrderRelease{Version: f.tag, Digest: f.digest(), Client: client}
}

// OrderHost is what the updater and the helper know of the machine.
type OrderHost struct {
	DataDir, Executable string
	Updated             bool // the installed binary is the release already
	Release             OrderRelease
	Runner              func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func (h OrderHost) config() PanelUpdateConfig {
	cfg := PanelUpdateConfig{CurrentBuilt: panelOwnBuilt, Key: panelTestPub, DataDir: h.DataDir, ServiceUnit: "mistgate.service", Executable: h.Executable,
		AllowedChannelFile: h.Executable + ".no-channel-file", Enabled: true, OS: "linux", Arch: "amd64", HTTPClient: h.Release.Client,
		Runner: h.Runner, Now: time.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if h.Updated {
		cfg.CurrentBuilt = panelTestBuilt
	}
	return cfg
}

// NewOrderPanel is the update service of a panel process that has just started.
func NewOrderPanel(st *store.Store, h OrderHost) (*Service, error) {
	return New(st, newFakeFleet(), newFakeHealth(), Config{PanelUpdater: NewGitHubPanelUpdater(h.config()),
		StepUp: func(context.Context) error { return nil }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

// OrderInstall is the owner's «update the panel».
func (s *Service) OrderInstall(ctx context.Context, r OrderRelease) error {
	_, err := rpc{s}.InstallPanelUpdate(ctx, connect.NewRequest(&adminv1.InstallPanelUpdateRequest{ExpectedVersion: r.Version, ExpectedSha256: r.Digest}))
	return err
}

// OrderCut ends the helper at once when its systemctl panics with it, as a kill or a power loss does.
type OrderCut struct{}

// OrderCutInLock is a power loss between the making of the lock file and its content.
const OrderCutInLock = "the lock"

// OrderCutInExchange is one between the exchange of the directories and the journal's word of it.
const OrderCutInExchange = "the exchange"

func OrderLockPath(dataDir string) string { return panelOperationLockPath(dataDir) }

// OrderHelper repeats the steps of RunPanelUpdateHelper --auto, which calls systemctl itself, with the test's systemctl and release server. The helper dies at the journal
// phase cutAt, or in a systemctl call that panics with OrderCut: then its lock stays as it was, and died is true.
func OrderHelper(h OrderHost, systemctl func(args ...string) (string, error), cutAt string, noExchange bool) (died bool, err error) {
	exchange, hook := restoreRenameExchange, restoreJournalHook
	window := panelHealthWindow
	defer func() { restoreRenameExchange, restoreJournalHook, panelHealthWindow = exchange, hook, window }()
	panelHealthWindow = 45 * time.Second // the test's clock does not make anyone wait for it
	if noExchange {
		restoreRenameExchange = func(string, string) error {
			if runtime.GOOS == "linux" {
				return syscall.EINVAL
			}
			return errors.ErrUnsupported
		}
	} else if runtime.GOOS != "linux" {
		restoreRenameExchange = func(a, b string) error {
			tmp := a + ".swap"
			return errors.Join(os.Rename(a, tmp), os.Rename(b, a), os.Rename(tmp, b))
		}
	}
	swap := restoreRenameExchange
	restoreRenameExchange = func(a, b string) error {
		err := swap(a, b)
		if err == nil && cutAt == OrderCutInExchange {
			panic(OrderCut{})
		}
		return err
	}
	restoreJournalHook = func(phase string) error {
		if phase == cutAt {
			panic(OrderCut{})
		}
		return nil
	}

	update := regularRequestExists(requestPath(h.DataDir, panelUpdateRequestName))
	restore := regularRequestExists(requestPath(h.DataDir, panelRestoreRequestName))
	if countTrue(update, restore) != 1 {
		return false, errors.New("panel-update-helper: expected exactly one confirmed request")
	}
	kind := "update"
	var metadata *PanelRestoreRequest
	if restore {
		kind = "restore"
		if request, err := ReadPanelRestoreRequest(h.DataDir); err == nil {
			metadata = &request
		}
	}
	if cutAt == OrderCutInLock {
		return true, os.WriteFile(OrderLockPath(h.DataDir), nil, 0o644)
	}
	lock, err := acquirePanelOperationLock(h.DataDir, kind, metadata, time.Now())
	if err != nil {
		return false, err
	}
	defer func() {
		if r := recover(); r == nil {
			lock.release()
		} else if _, cut := r.(OrderCut); cut {
			lock.once.Do(func() { close(lock.stop); <-lock.done })
			died = true
		} else {
			panic(r)
		}
	}()
	if err := recoverPanelRestoreJournal(h.DataDir, "mistgate.service", systemctl); err != nil {
		return false, err
	}
	if update {
		return false, installLatestPanelUpdate(context.Background(), h.config(), systemctl)
	}
	if err := os.Remove(filepath.Join(h.DataDir, PanelRestoreResultFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	request, err := takePanelRestoreRequest(h.DataDir)
	if err != nil {
		return false, err
	}
	_ = lock.write(func(state *PanelOperationState) { state.RestoreRequest = &request })
	return false, applyPanelRestore(h.DataDir, "mistgate.service", request, systemctl)
}

// OrderJournalPhase is the phase of the restore journal on the disk, empty without one.
func OrderJournalPhase(dataDir string) string {
	j, err := readRestoreJournal(dataDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "unreadable"
	}
	return j.Phase
}
