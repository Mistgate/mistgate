//go:build !js

package update

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// quietUpdater is the real updater, its status read from the helper's files, without the background check of GitHub.
type quietUpdater struct{ *GitHubPanelUpdater }

func (quietUpdater) Run(ctx context.Context) { <-ctx.Done() }

// The helper starts the new panel, watches it for a while and only then ends its operation, so a panel that has just been updated
// always starts "busy". A helper that rolled the update back leaves the previous panel in the same state.
func TestNodeBundleIsFetchedOnceTheHelperOfThePanelUpdateIsDone(t *testing.T) {
	e := newEnv(t)
	e.defaultBundle()
	dataDir := filepath.Join(t.TempDir(), "mistgate")
	lock, err := acquirePanelOperationLock(dataDir, "update", nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	updater := quietUpdater{NewGitHubPanelUpdater(PanelUpdateConfig{DataDir: dataDir})}
	e.s.cfg.PanelUpdater = updater
	source := &syncCounter{look: func() {
		if updater.Status().Installing {
			t.Error("the bundle was touched while the panel's own update ran")
		}
	}}
	e.s.cfg.NodeBundleSource = source
	e.runWorker()
	time.Sleep(50 * time.Millisecond)
	if n := source.calls.Load(); n != 0 {
		t.Fatalf("%d syncs during the panel update", n)
	}
	lock.release()
	eventually(t, "the bundle was not fetched after the panel update: it waits for the next poll", func() bool { return source.calls.Load() > 0 })
	time.Sleep(50 * time.Millisecond)
	if n := source.calls.Load(); n != 1 {
		t.Fatalf("%d syncs after the panel update, want one", n)
	}
}
