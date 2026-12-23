//go:build !js

package app

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
)

// The panel closes its store and gives up its data directory once every job has ended, so the health job must not end
// before the node checks it started.
func TestHealthJobWaitsForNodeChecks(t *testing.T) {
	p := buildEdgeTickPanel(t, nil)
	var ended atomic.Bool
	jobs := backgroundJobs(Config{Clock: time.Now}, jobServices{
		health: p.Health, warp: p.Warp, store: p.Store, log: slog.New(slog.DiscardHandler),
		nodeChecks: func(ctx context.Context) {
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond) // the end of a check that was on
			ended.Store(true)
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, job := range jobs {
		if job.Name == "health" {
			job.Run(ctx)
			if !ended.Load() {
				t.Fatal("the health job ended before the node checks")
			}
			return
		}
	}
	t.Fatal("no health job")
}
