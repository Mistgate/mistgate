//go:build !js

package app

import (
	"context"
	"time"

	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/httpserver"
	"github.com/mistgate/mistgate/internal/panel/integrations"
	"github.com/mistgate/mistgate/internal/panel/ops"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subhost"
)

// addIntegrationsWiring gives the status of the integrations the rows of the VPS edition and registers its five alerts with the
// health evaluator. wireCore calls it before the own probes and the subscription host exist, so those rows read k.own and k.sub
// when they are asked, not now.
func (k *core) addIntegrationsWiring(hl *health.Service) {
	k.newIntegrations()
	svc, st := k.integ, k.st

	svc.Set("assistant", func(ctx context.Context) integrations.Status {
		enabled, _, _ := st.AssistantAccess(ctx) // a panel that never saved the settings has no row: off
		keys, err := st.AssistantProviderKeys(ctx)
		if err != nil {
			return readFailed
		}
		return integrations.Assistant(enabled, keys)
	})
	svc.Set("mcp_tokens", func(ctx context.Context) integrations.Status {
		tokens, err := st.ListAPITokens(ctx)
		if err != nil {
			return readFailed
		}
		now, active := k.c.Clock(), 0
		for _, t := range tokens {
			if !t.Revoked() && !t.AssistantOnly && (t.ExpiresAt.IsZero() || !t.Expired(now)) {
				active++
			}
		}
		return integrations.MCPTokens(active)
	})
	svc.Set("scheduled_tasks", func(ctx context.Context) integrations.Status {
		all, err := st.ScheduledTasks(ctx)
		if err != nil {
			return readFailed
		}
		failing := 0
		for _, t := range all {
			if t.Enabled && t.FailStreak >= store.ScheduledFailingStreak {
				failing++
			}
		}
		return integrations.Tasks(len(all), failing)
	})
	svc.Set("backups", func(ctx context.Context) integrations.Status {
		s, _ := k.backupRow(ctx)
		return s
	})
	svc.Set("decoy_photos", func(ctx context.Context) integrations.Status {
		if k.fl.DecoyPhotosKeySet(ctx) {
			return integrations.Status{State: integrations.OK}
		}
		return integrations.Status{State: integrations.NotConfigured}
	})
	svc.Set("metrics", func(ctx context.Context) integrations.Status {
		on, token, err := ops.MetricsState(ctx, st)
		switch {
		case err != nil:
			return readFailed
		case !on:
			return integrations.Status{State: integrations.Off}
		case !token:
			return integrations.Status{State: integrations.NeedsAction, Reason: "no_token"}
		}
		return integrations.Status{State: integrations.OK}
	})
	svc.Set("panel_watcher", func(context.Context) integrations.Status {
		return integrations.Watcher(svc.LastWatcher(), k.c.Clock())
	})
	svc.Set("subscription_host", func(context.Context) integrations.Status { return integrations.SubHost(k.subHostState()) })
	svc.Set("reach_tspuprobe", func(ctx context.Context) integrations.Status {
		s := k.cp.State(ctx)
		if s.Unknown {
			return readFailed
		}
		out := integrations.TspuState{On: s.On}
		if s.Run != nil {
			out.Status = s.Run.GetStatus()
			if at := s.Run.GetAtUnix(); at > 0 {
				out.At = time.Unix(at, 0)
			}
		}
		return integrations.TspuProbe(out)
	})
	svc.Set("reach_ownprobe", k.ownProbeRow)

	// The alerts. A restart starts their count again (the debounce is in memory); the backup alert reads the stored result.
	svc.Alert("backup_failed", "backup", 2, func(ctx context.Context) integrations.Cond {
		s, code := k.backupRow(ctx)
		return integrations.BackupCond(s, code)
	})
	svc.Alert("admin_bot_down", "admin_bot", 2, func(ctx context.Context) integrations.Cond {
		s, since := k.adminBot(ctx)
		return integrations.BotCond(s, since)
	})
	svc.Alert("people_bot_down", "people_bot", 2, func(ctx context.Context) integrations.Cond {
		return integrations.BotCond(k.peopleBot(ctx), time.Time{})
	})
	svc.Alert("sub_host_down", "sub_host", 2, func(context.Context) integrations.Cond { return integrations.SubHostCond(k.subHostState()) })
	for _, src := range []string{"cheburcheck", "bsbord", "tspuprobe", "ownprobe"} {
		svc.Alert("reach_source_down", src, 1, func(ctx context.Context) integrations.Cond {
			return integrations.ReachCond(src, svc.Eval(ctx, "reach_"+src))
		})
	}
	hl.AddConditionSource(svc.Conditions)
}

// addIntegrations mounts the IntegrationStatusService behind the session and lets the public listener tell it when the external
// watcher knocks.
func (k *core) addIntegrations(cfg *httpserver.Config) {
	path, handler := k.integ.Handler()
	cfg.AdminHandlers = append(cfg.AdminHandlers, httpserver.AdminHandler{Path: path, Handler: handler})
	cfg.OnWatcher = k.integ.NoteWatcher
}

// backupRow is the row of the backups and the code of the last error ("" after a success).
func (k *core) backupRow(ctx context.Context) (integrations.Status, string) {
	s, err := k.st.PanelBackupSettings(ctx)
	if err != nil {
		return readFailed, ""
	}
	return integrations.Backups(s.AccountID != "" && s.Bucket != "", s.Enabled, s.LastErrorCode, s.LastSuccess), s.LastErrorCode
}

// subHostState is what the readiness pass of the subscription host last saw; the zero value when there is no host service.
func (k *core) subHostState() integrations.SubHostState {
	svc, ok := k.sub.(*subhost.Service)
	if !ok || svc == nil {
		return integrations.SubHostState{}
	}
	h := svc.Health()
	return integrations.SubHostState{State: h.State, Ready: h.Ready, BridgeDownSince: h.BridgeDownSince, CAALost: h.CAALost, CertMissing: h.CertMissing}
}

// ownProbeRow counts the owner's probes that reported within the age a point may have.
func (k *core) ownProbeRow(ctx context.Context) integrations.Status {
	if k.own == nil {
		return integrations.Status{State: integrations.EditionUnavailable}
	}
	on, maxAge, err := k.own.SourceState(ctx)
	if err != nil {
		return readFailed
	}
	out := integrations.OwnProbeState{On: on}
	if on {
		probes, err := k.st.OwnProbes(ctx)
		if err != nil {
			return readFailed
		}
		now := k.c.Clock()
		for _, p := range probes {
			out.Probes++
			if p.State == "active" && !p.LastSeen.IsZero() && now.Sub(p.LastSeen) <= maxAge {
				out.Fresh++
			}
			if p.LastSeen.After(out.Newest) {
				out.Newest = p.LastSeen
			}
		}
	}
	return integrations.OwnProbes(out)
}
