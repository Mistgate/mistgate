//go:build !js

package app

import (
	"context"
	"sync"
	"time"
)

// backgroundJobs are the loops the VPS process runs next to the listener (cmd/mistgate starts every one of them).
func backgroundJobs(c Config, s jobServices) []BackgroundJob {
	jobs := mcpBackgroundJobs(s.store, s.log, c.Clock)
	jobs = append(jobs, []BackgroundJob{
		{Name: "assistant-retention", Run: func(ctx context.Context) {
			t := time.NewTicker(24 * time.Hour)
			defer t.Stop()
			for ctx.Err() == nil {
				if err := s.assistant.Retention(ctx, c.Clock()); err != nil && ctx.Err() == nil {
					s.log.Warn("assistant retention", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}},
		{Name: "assistant-memory", Run: func(ctx context.Context) { s.assistant.RunMemory(ctx) }},
		{Name: "scheduled-tasks", Run: func(ctx context.Context) {
			if s.tasks != nil {
				s.tasks.Run(ctx)
			}
		}},
		{Name: "fleet", Run: func(ctx context.Context) { _ = s.fleet.Run(ctx) }},
		{Name: "access", Run: s.access.Run},
		{Name: "mirrors", Run: func(ctx context.Context) {
			t := time.NewTicker(10 * time.Minute)
			defer t.Stop()
			for { // the first sweep is at the start: access may have ended while the panel was down
				if err := s.mirror.Sweep(ctx); err != nil && ctx.Err() == nil {
					s.log.Warn("subscription mirror sweep", "code", "subscription_mirror_sweep_failed", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}},
		// the WARP reach check is health work (it ends in the Health alert warp_reach), so it runs with the health loop and is
		// deferred on the edge with it (edgeDeferred)
		{Name: "health", Run: func(ctx context.Context) {
			// The job ends when all three have ended: the caller closes the store after it.
			var wg sync.WaitGroup
			defer wg.Wait()
			wg.Go(func() { s.warp.RunReach(ctx) })
			if s.nodeChecks != nil {
				wg.Go(func() { s.nodeChecks(ctx) }) // the node checks end in Health alerts too (ip_country_mismatch, ip_service_flag_lost)
			}
			s.health.Run(ctx)
		}},
		{Name: "blocklist", Run: s.blocklist.Run},
		{Name: "tspu-probe", Run: s.probe.Run},
		{Name: "cheburcheck", Run: s.cheburcheck.Run},
		{Name: "bsbord", Run: s.bsbord.Run},
		{Name: "updates", Run: s.update.Run},
		{Name: "backups", Run: s.backup.Run},
		{Name: "telegram", Run: s.telegram.Run},
		{Name: "proposals", Run: func(ctx context.Context) { s.proposals.run(ctx, c.Clock) }},
		{Name: "provision", Run: func(ctx context.Context) {
			for ctx.Err() == nil {
				if err := s.provision.Run(ctx); err != nil && ctx.Err() == nil {
					s.log.Error("provision worker stopped; retrying", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}},
	}...)
	return append(jobs, c.BackgroundStarters...)
}
