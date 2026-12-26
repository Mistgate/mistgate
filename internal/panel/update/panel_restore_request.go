package update

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// What the panel and its root helper tell each other through the data directory. It is about this server's running operation:
// it is not backed up, and it is removed from restored data.
const (
	panelUpdateRequestName        = "panel-update.request"
	panelRestoreRequestName       = "panel-restore.request"
	panelKeptDeleteRequestName    = "panel-kept-delete.request"
	PanelRestoreResultFileName    = "panel-restore.result"
	PanelKeptDeleteResultFileName = "panel-kept-delete.result"
	// The panel writes it once it has run for panelAliveAfter. The helper removes it while the panel is stopped for an update, so
	// after the swap only the new panel can have written it (panel_update_journal.go).
	panelUpdateAliveName = "panel-update.alive"
)

var panelHelperFiles = []string{panelUpdateRequestName, panelRestoreRequestName, panelKeptDeleteRequestName, PanelRestoreResultFileName, PanelKeptDeleteResultFileName,
	"panel-update.new", panelUpdateAliveName, panelUpdateAliveName + ".new"}

// The marker, and the temporary files of the others: a helper cut while it writes one leaves a file of root's.
var panelHelperPrefixes = []string{PanelRestoreMarkerPrefix, ".panel-update-", ".panel-restore-", ".panel-kept-delete-"}

// IsPanelHelperFile says whether a path inside a data directory is one of those files.
func IsPanelHelperFile(name string) bool {
	return slices.Contains(panelHelperFiles, name) ||
		!strings.Contains(name, "/") && slices.ContainsFunc(panelHelperPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// RemovePanelHelperFiles takes them out of restored data: a backup made by an earlier version can hold them.
func RemovePanelHelperFiles(dataDir string) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !IsPanelHelperFile(entry.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(dataDir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// PanelRestoreMarkerPrefix names root's file in a restored data directory, there until the restore is committed.
const PanelRestoreMarkerPrefix = ".mistgate-restore-marker-"

// PanelRestoreRequest is the metadata handed to the privileged helper. It contains no decryption key.
type PanelRestoreRequest struct {
	StageDir      string `json:"stage_dir"`
	Source        string `json:"source"`
	FileName      string `json:"file_name"`
	MadeByVersion string `json:"made_by_version"`
	RequestedUnix int64  `json:"requested_unix,omitempty"`
}
