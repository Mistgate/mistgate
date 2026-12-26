//go:build !js

package backup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
)

// A server that cannot swap the data directory says so before the file is uploaded and before the key is used.
func TestRestoreRefusedWhereTheServerCannotSwap(t *testing.T) {
	s, _, _ := newTestService(t)
	s.stepUp = func(context.Context) error { return nil }
	s.restore.check = func() error { return update.ErrRestoreNoExchange }
	ctx := ownerContext("owner", store.RoleOwner)
	_, err := (rpc{s}).PrepareRestore(ctx, connect.NewRequest(&adminv1.PrepareRestoreRequest{UploadId: "x", Passphrase: "y"}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("check of a backup = %v", err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, auth.BackupUploadProcedure, strings.NewReader("backup")).WithContext(ctx)
	r.Header.Set("Content-Type", "application/octet-stream")
	s.upload(w, r)
	if !strings.Contains(w.Body.String(), "unimplemented") {
		t.Errorf("upload = %d %s", w.Code, w.Body)
	}
	s.restore.check = func() error { return nil }
	_, err = (rpc{s}).PrepareRestore(ctx, connect.NewRequest(&adminv1.PrepareRestoreRequest{UploadId: "x", Passphrase: "y"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("check where the server can = %v", err)
	}
}

// What a probe cut by a crash left does not get into a backup, and the next backup removes it.
func TestBackupSkipsAndRemovesALeftProbe(t *testing.T) {
	s, _, _ := newTestService(t)
	left := filepath.Join(s.dataDir, ".mistgate-backup-probe-1")
	if err := os.MkdirAll(filepath.Join(left, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	work, _, err := s.stageSnapshot(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(work)
	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the probe's directory stayed: %v", err)
	}
}
